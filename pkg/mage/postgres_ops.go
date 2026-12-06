package mage

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	// postgresContainerPort is the port PostgreSQL listens on inside a container.
	postgresContainerPort = "5432"

	// postgresDataDir is the image's VOLUME. The 18.x image keeps PGDATA in
	// /var/lib/postgresql/18/docker and older majors in /var/lib/postgresql/data,
	// so a tmpfs here holds the data of every major version.
	postgresDataDir = "/var/lib/postgresql"

	// postgresOwnerLabel marks containers postgres:up created; postgres:down and
	// postgres:up never remove a container without it.
	postgresOwnerLabel = "magex.owner"
	postgresOwnerValue = "magex"

	// postgresConfigLabel records the settings fingerprint the container was
	// created with, so postgres:up can tell whether it may be reused.
	postgresConfigLabel = "magex.postgres.config"

	// postgresDockerQuickTimeout bounds docker commands that do not pull images.
	postgresDockerQuickTimeout = time.Minute

	// postgresCleanupTimeout bounds container removal, which runs on a context
	// detached from the caller's so it still happens after a cancel.
	postgresCleanupTimeout = 2 * time.Minute

	// postgresHealthGrace is added to a readiness check's own timeout before the
	// process is stopped, so pg_isready can report its result first.
	postgresHealthGrace = 2 * time.Second

	// postgresWaitDelay is how long a canceled command gets to exit after
	// SIGINT before it is killed, matching pkg/exec.
	postgresWaitDelay = 5 * time.Second

	// postgresConnectTimeoutSeconds bounds a host psql connection attempt.
	postgresConnectTimeoutSeconds = "10"

	// postgresLogTailLines is how many container log lines a readiness
	// failure includes.
	postgresLogTailLines = "20"

	// postgresLogPrefix starts every progress line.
	postgresLogPrefix = "postgres: "
)

// Environment variables of PostgreSQL's client tools and the postgres image.
const (
	envPGPassword              = "PGPASSWORD"
	envPGConnectTimeout        = "PGCONNECT_TIMEOUT"
	envPostgresImageDB         = "POSTGRES_DB"
	envPostgresImageUser       = "POSTGRES_USER"
	envPostgresImagePassword   = "POSTGRES_PASSWORD" //nolint:gosec // G101: an environment variable name, not a credential
	envPostgresImageInitDBArgs = "POSTGRES_INITDB_ARGS"
)

// pgCommand is one external command run by the postgres helpers: argv, extra
// environment, and stdio. It never goes through a shell.
type pgCommand struct {
	name string
	args []string

	// env holds NAME=value entries appended to the inherited environment.
	env []string

	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer

	// timeout bounds the run. Zero selects the tool's default from
	// checkToolTimeout, or no limit beyond ctx for other commands.
	timeout time.Duration
}

// postgresOps carries the side-effecting dependencies of the postgres
// commands. newPostgresOps wires the real ones; tests construct it with
// fakes, so the commands need no package-level state.
type postgresOps struct {
	run        func(ctx context.Context, cmd pgCommand) error
	lookPath   func(file string) (string, error)
	dial       func(ctx context.Context, address string, timeout time.Duration) error
	sleep      func(ctx context.Context, d time.Duration) error
	executable func() (string, error)
	getenv     func(string) string
	random     io.Reader

	// stdout receives only the export line; everything else goes to stderr.
	stdout io.Writer
	stderr io.Writer
}

// newPostgresOps returns operations that run real commands.
func newPostgresOps() *postgresOps {
	return &postgresOps{
		run:        runPostgresCommand,
		lookPath:   exec.LookPath,
		dial:       dialTCP,
		sleep:      sleepContext,
		executable: os.Executable,
		getenv:     os.Getenv,
		random:     rand.Reader,
		stdout:     os.Stdout,
		stderr:     os.Stderr,
	}
}

// postgresContainerState is what postgres:up needs to know about its container.
type postgresContainerState struct {
	exists  bool
	running bool
	status  string
	labels  map[string]string
}

// ownedByMagex reports whether postgres:up created the container.
func (s postgresContainerState) ownedByMagex() bool {
	return s.labels[postgresOwnerLabel] == postgresOwnerValue
}

// postgresSQLClient says where psql runs: inside container, or the host's psql.
type postgresSQLClient struct {
	container string
	psql      string
}

// postgresSetupOptions adjust the setup steps.
type postgresSetupOptions struct {
	// skipInitSQL skips the init SQL files, which already ran when a reused
	// container was created.
	skipInitSQL bool

	// export exports the URL; postgres:test passes it to the tests directly.
	export bool
}

// dockerOptions adjust a docker invocation.
type dockerOptions struct {
	env     []string
	stream  bool
	timeout time.Duration
}

// up implements postgres:up and the first step of postgres:test.
func (p *postgresOps) up(ctx context.Context, cfg PostgresConfig, export bool) error {
	if err := p.requireDocker(); err != nil {
		return err
	}
	if cfg.Container != "" {
		p.warn(EnvPostgresContainer + " is set, but postgres:up ignores it and manages its own container")
	}
	if !strings.Contains(cfg.Image, "@sha256:") {
		p.warn(fmt.Sprintf("%s=%s has no @sha256: digest, so the image behind the tag can change; pin it as name:tag@sha256:<digest>",
			EnvPostgresImage, cfg.Image))
	}
	fingerprint, err := cfg.fingerprint()
	if err != nil {
		return fmt.Errorf("postgres:up: %w", err)
	}

	name := cfg.ContainerName()
	reuse, err := p.reuseOrRemove(ctx, cfg, name, fingerprint)
	if err != nil {
		return err
	}
	if reuse {
		return p.setup(ctx, cfg, name, postgresSetupOptions{skipInitSQL: true, export: export})
	}

	if err = p.startContainer(ctx, cfg, name, fingerprint); err != nil {
		return err
	}
	if err = p.setup(ctx, cfg, name, postgresSetupOptions{export: export}); err != nil {
		// Leave no half-initialized container behind: a later postgres:up would
		// reuse it and skip the init SQL that failed here.
		p.logf("Removing container %s because setup failed", name)
		return errors.Join(err, p.removeContainerDetached(ctx, name))
	}
	return nil
}

// reuseOrRemove inspects the container. It reports true when a running
// container with the same settings can be reused, and removes a stopped or
// outdated one. It refuses to touch a container magex did not create.
func (p *postgresOps) reuseOrRemove(ctx context.Context, cfg PostgresConfig, name, fingerprint string) (bool, error) {
	state, err := p.inspectContainer(ctx, name)
	if err != nil || !state.exists {
		return false, err
	}
	if !state.ownedByMagex() {
		return false, fmt.Errorf("%w: %s; remove it with `docker rm -f %s` if it is not needed", errPostgresForeignContainer, name, name)
	}
	if state.running && state.labels[postgresConfigLabel] == fingerprint {
		p.logf("Reusing running container %s on %s", name, cfg.Address())
		return true, nil
	}

	reason := "its settings changed"
	if !state.running {
		reason = "it is not running (" + state.status + ")"
	}
	p.logf("Recreating container %s because %s", name, reason)
	return false, p.removeContainer(ctx, name)
}

// startContainer runs the postgres:up container.
func (p *postgresOps) startContainer(ctx context.Context, cfg PostgresConfig, name, fingerprint string) error {
	p.logf("Starting container %s from %s on %s", name, cfg.Image, cfg.Address())
	_, stderr, err := p.docker(ctx, dockerOptions{env: postgresContainerEnv(cfg), stream: true}, postgresRunArgs(cfg, name, fingerprint)...)
	if err == nil {
		return nil
	}

	runErr := dockerError("run", err, stderr)
	if errors.Is(runErr, errPostgresDockerDaemon) {
		return runErr
	}
	if isPortInUse(stderr) {
		runErr = fmt.Errorf("%w: %s is taken, probably by another PostgreSQL server or container; stop it or set %s to a free port",
			errPostgresPortInUse, cfg.Address(), EnvPostgresPort)
	}
	// docker run creates the container before starting it, so a failed start
	// (a busy port, for example) leaves a stopped container behind.
	return errors.Join(runErr, p.removeContainerDetached(ctx, name))
}

// postgresRunArgs returns the docker run arguments for the postgres:up container.
func postgresRunArgs(cfg PostgresConfig, name, fingerprint string) []string {
	args := []string{
		"run", "--detach",
		"--name", name,
		"--label", postgresOwnerLabel + "=" + postgresOwnerValue,
		"--label", postgresConfigLabel + "=" + fingerprint,
		// Loopback only: the database has a fixed password and must never be
		// reachable from the network.
		"--publish", net.JoinHostPort(PostgresHost, strconv.Itoa(cfg.Port)) + ":" + postgresContainerPort,
		// The data is disposable; keeping it in memory makes tests faster and
		// leaves nothing on disk.
		"--tmpfs", postgresDataDir,
		// A name-only --env makes docker copy the value from its own
		// environment, so the password never appears in argv.
		"--env", envPostgresImageDB,
		"--env", envPostgresImageUser,
		"--env", envPostgresImagePassword,
	}
	if cfg.InitDBArgs != "" {
		args = append(args, "--env", envPostgresImageInitDBArgs)
	}
	return append(args, cfg.Image)
}

// postgresContainerEnv returns the docker CLI environment the name-only
// --env flags of postgresRunArgs read.
func postgresContainerEnv(cfg PostgresConfig) []string {
	env := []string{
		envPostgresImageDB + "=" + cfg.Database,
		envPostgresImageUser + "=" + cfg.User,
		envPostgresImagePassword + "=" + cfg.Password,
	}
	if cfg.InitDBArgs != "" {
		env = append(env, envPostgresImageInitDBArgs+"="+cfg.InitDBArgs)
	}
	return env
}

// down implements postgres:down.
func (p *postgresOps) down(ctx context.Context, cfg PostgresConfig) error {
	if err := p.requireDocker(); err != nil {
		return err
	}
	name := cfg.ContainerName()
	state, err := p.inspectContainer(ctx, name)
	if err != nil {
		return err
	}
	if !state.exists {
		p.logf("Container %s does not exist; nothing to remove", name)
		return nil
	}
	if !state.ownedByMagex() {
		return fmt.Errorf("%w: %s; remove it with `docker rm -f %s` if it is not needed", errPostgresForeignContainer, name, name)
	}
	p.logf("Removing container %s", name)
	return p.removeContainer(ctx, name)
}

// setupStandalone implements postgres:setup.
func (p *postgresOps) setupStandalone(ctx context.Context, cfg PostgresConfig) error {
	container, err := p.resolveContainer(ctx, cfg)
	if err != nil {
		return err
	}
	return p.setup(ctx, cfg, container, postgresSetupOptions{export: true})
}

// setup waits for the server, creates the extensions, runs the init SQL, and
// exports the URL. container may be empty when none is known.
func (p *postgresOps) setup(ctx context.Context, cfg PostgresConfig, container string, opts postgresSetupOptions) error {
	initSQL := cfg.InitSQL
	if opts.skipInitSQL {
		initSQL = nil
	}

	// Check for a SQL client before waiting, so a missing one fails fast.
	client, hasClient := p.sqlClient(container)
	if (len(cfg.Extensions) > 0 || len(initSQL) > 0) && !hasClient {
		return fmt.Errorf("%w: %s and %s need psql; set %s to the PostgreSQL container so magex can run psql in it with docker exec, or install the PostgreSQL client so psql is on PATH",
			errPostgresNoSQLClient, EnvPostgresExtensions, EnvPostgresInitSQL, EnvPostgresContainer)
	}

	if err := p.waitReady(ctx, cfg, container); err != nil {
		return err
	}

	if len(cfg.Extensions) > 0 {
		p.logf("Creating extensions: %s", strings.Join(cfg.Extensions, ", "))
		if err := p.execSQL(ctx, cfg, client, cfg.Database, strings.NewReader(createExtensionsSQL(cfg.Extensions))); err != nil {
			return fmt.Errorf("create extensions: %w", err)
		}
	}
	for _, rel := range initSQL {
		if err := p.runInitSQL(ctx, cfg, client, rel); err != nil {
			return err
		}
	}
	if opts.skipInitSQL && len(cfg.InitSQL) > 0 {
		p.logf("Skipping %s: it ran when the container was created", EnvPostgresInitSQL)
	}

	if !opts.export {
		return nil
	}
	return p.exportURL(cfg)
}

// createExtensionsSQL returns one CREATE EXTENSION IF NOT EXISTS statement per
// extension, with each name double-quoted. It first hides the "already
// exists, skipping" notices of a reused database.
func createExtensionsSQL(extensions []string) string {
	var b strings.Builder
	b.WriteString("SET client_min_messages = warning;\n")
	for _, name := range extensions {
		b.WriteString("CREATE EXTENSION IF NOT EXISTS " + quotePostgresIdentifier(name) + ";\n")
	}
	return b.String()
}

// runInitSQL streams one init SQL file to psql.
func (p *postgresOps) runInitSQL(ctx context.Context, cfg PostgresConfig, client postgresSQLClient, rel string) (err error) {
	p.logf("Running %s", rel)
	// OpenInRoot keeps the read inside the repository, symlinks included.
	f, err := os.OpenInRoot(cfg.RepoRoot, filepath.FromSlash(rel))
	if err != nil {
		return fmt.Errorf("init SQL %s: %w", rel, err)
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("init SQL %s: close: %w", rel, closeErr)
		}
	}()

	if err = p.execSQL(ctx, cfg, client, cfg.Database, f); err != nil {
		return fmt.Errorf("init SQL %s: %w", rel, err)
	}
	return nil
}

// execSQLAuto implements ExecSQL: it validates the input and picks the client.
func (p *postgresOps) execSQLAuto(ctx context.Context, cfg PostgresConfig, db string, r io.Reader) error {
	if r == nil {
		return errPostgresSQLReaderNil
	}
	if db == "" {
		db = cfg.Database
	}
	if err := validatePostgresName(db); err != nil {
		return fmt.Errorf("exec SQL: %w", err)
	}

	container, err := p.resolveContainer(ctx, cfg)
	if err != nil {
		return err
	}
	client, ok := p.sqlClient(container)
	if !ok {
		return fmt.Errorf("%w: set %s to the PostgreSQL container so magex can run psql in it with docker exec, start one with magex postgres:up, or install the PostgreSQL client so psql is on PATH",
			errPostgresNoSQLClient, EnvPostgresContainer)
	}
	return p.execSQL(ctx, cfg, client, db, r)
}

// createDatabase implements CreateDatabase.
func (p *postgresOps) createDatabase(ctx context.Context, cfg PostgresConfig, name string) error {
	if err := validatePostgresIdentifier(name); err != nil {
		return fmt.Errorf("create database: %w", err)
	}
	sql := "CREATE DATABASE " + quotePostgresIdentifier(name) + ";\n"
	if err := p.execSQLAuto(ctx, cfg, cfg.Database, strings.NewReader(sql)); err != nil {
		return fmt.Errorf("create database %s: %w", name, err)
	}
	return nil
}

// dropDatabase implements DropDatabase.
func (p *postgresOps) dropDatabase(ctx context.Context, cfg PostgresConfig, name string) error {
	if err := validatePostgresIdentifier(name); err != nil {
		return fmt.Errorf("drop database: %w", err)
	}
	switch name {
	case cfg.Database, "postgres", "template0", "template1":
		return fmt.Errorf("drop database: %w: %s", errPostgresProtectedDB, name)
	}
	sql := "DROP DATABASE IF EXISTS " + quotePostgresIdentifier(name) + " WITH (FORCE);\n"
	if err := p.execSQLAuto(ctx, cfg, cfg.Database, strings.NewReader(sql)); err != nil {
		return fmt.Errorf("drop database %s: %w", name, err)
	}
	return nil
}

// execSQL runs the SQL in r with psql against db: ON_ERROR_STOP=1, no
// ~/.psqlrc, SQL on stdin. psql's output goes to the progress stream.
func (p *postgresOps) execSQL(ctx context.Context, cfg PostgresConfig, client postgresSQLClient, db string, r io.Reader) error {
	var errOut bytes.Buffer
	cmd := pgCommand{stdin: r, stdout: p.stderr, stderr: io.MultiWriter(p.stderr, &errOut)}
	psqlArgs := []string{"-X", "--quiet", "-v", "ON_ERROR_STOP=1"}

	if client.container != "" {
		cmd.name = CmdDocker
		cmd.args = append([]string{"exec", "--interactive", "--env", envPGPassword, client.container, CmdPsql}, psqlArgs...)
		cmd.args = append(cmd.args, "-U", cfg.User, "-d", db)
		cmd.env = []string{envPGPassword + "=" + cfg.Password}
	} else {
		// The password goes through PGPASSWORD rather than the URL, so it
		// stays out of argv.
		cmd.name = client.psql
		cmd.args = append(psqlArgs, "-d", cfg.connectionURL(db, false))
		cmd.env = []string{envPGPassword + "=" + cfg.Password, envPGConnectTimeout + "=" + postgresConnectTimeoutSeconds}
	}

	if err := p.run(ctx, cmd); err != nil {
		if line := psqlErrorLine(errOut.String()); line != "" {
			return fmt.Errorf("psql: %w: %s", err, line)
		}
		return fmt.Errorf("psql: %w", err)
	}
	return nil
}

// psqlErrorLine picks the most useful line of psql's stderr for an error
// message: the last ERROR or FATAL line, else the last line.
func psqlErrorLine(stderr string) string {
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if strings.Contains(line, "ERROR:") || strings.Contains(line, "FATAL:") {
			return line
		}
	}
	return strings.TrimSpace(lines[len(lines)-1])
}

// sqlClient picks where psql runs: in container when one is known, else the
// host's psql. It reports false when neither is available.
func (p *postgresOps) sqlClient(container string) (postgresSQLClient, bool) {
	if container != "" {
		return postgresSQLClient{container: container}, true
	}
	if path, err := p.lookPath(CmdPsql); err == nil {
		return postgresSQLClient{psql: path}, true
	}
	return postgresSQLClient{}, false
}

// resolveContainer returns the container to docker exec into:
// MAGE_X_POSTGRES_CONTAINER, else the running postgres:up container, else "".
func (p *postgresOps) resolveContainer(ctx context.Context, cfg PostgresConfig) (string, error) {
	if cfg.Container != "" {
		if err := p.requireDocker(); err != nil {
			return "", fmt.Errorf("%s=%s: %w", EnvPostgresContainer, cfg.Container, err)
		}
		return cfg.Container, nil
	}
	if !p.hasCommand(CmdDocker) {
		return "", nil
	}

	name := cfg.ContainerName()
	state, err := p.inspectContainer(ctx, name)
	switch {
	case err != nil:
		// Docker is installed but unusable, e.g. the daemon is stopped: the
		// server may still be reachable with the host's client tools.
		p.logf("Not using docker (%v); trying the PostgreSQL client on PATH", err)
	case state.exists && state.running && state.ownedByMagex():
		return name, nil
	}
	return "", nil
}

// waitReady checks readiness up to cfg.HealthRetries times, cfg.HealthInterval
// apart. The error names the last check's output and, for a container, the
// tail of its logs.
func (p *postgresOps) waitReady(ctx context.Context, cfg PostgresConfig, container string) error {
	check, method := p.readinessCheck(cfg, container)
	p.logf("Waiting for PostgreSQL on %s (%s; up to %d checks, %s apart)", cfg.Address(), method, cfg.HealthRetries, cfg.HealthInterval)

	var last string
	for attempt := 1; attempt <= cfg.HealthRetries; attempt++ {
		output, err := check(ctx)
		if err == nil {
			p.logf("PostgreSQL is ready")
			return nil
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("wait for PostgreSQL: %w", ctxErr)
		}
		last = output
		if last == "" {
			last = err.Error()
		}
		if attempt < cfg.HealthRetries {
			if sleepErr := p.sleep(ctx, cfg.HealthInterval); sleepErr != nil {
				return fmt.Errorf("wait for PostgreSQL: %w", sleepErr)
			}
		}
	}

	notReady := fmt.Errorf("%w: %s after %d checks %s apart; last %s output: %s; if the server needs longer to start, raise %s or %s",
		errPostgresNotReady, cfg.Address(), cfg.HealthRetries, cfg.HealthInterval, method, last,
		EnvPostgresHealthRetries, EnvPostgresHealthInterval)
	if container != "" {
		if logs := p.containerLogs(ctx, container); logs != "" {
			return fmt.Errorf("%w\nlast lines of `docker logs %s`:\n%s", notReady, container, logs)
		}
	}
	return notReady
}

// readinessCheck returns the readiness check to use and a description of it.
func (p *postgresOps) readinessCheck(cfg PostgresConfig, container string) (func(context.Context) (string, error), string) {
	timeout := cfg.HealthTimeout + postgresHealthGrace
	pgArgs := []string{"-h", PostgresHost, "-U", cfg.User, "-d", cfg.Database, "-t", healthTimeoutSeconds(cfg.HealthTimeout)}

	if container != "" {
		// Check over TCP inside the container: while the image's entrypoint
		// initializes the database it runs a temporary socket-only server,
		// which a socket check would report as ready too early.
		args := append([]string{"exec", container, CmdPgIsReady, "-p", postgresContainerPort}, pgArgs...)
		return p.commandCheck(CmdDocker, args, timeout), "docker exec " + container + " pg_isready"
	}
	if path, err := p.lookPath(CmdPgIsReady); err == nil {
		args := append([]string{"-p", strconv.Itoa(cfg.Port)}, pgArgs...)
		return p.commandCheck(path, args, timeout), "pg_isready"
	}
	return func(ctx context.Context) (string, error) {
		return "", p.dial(ctx, cfg.Address(), cfg.HealthTimeout)
	}, "TCP connect"
}

// commandCheck returns a readiness check that runs name with args and
// returns its combined output.
func (p *postgresOps) commandCheck(name string, args []string, timeout time.Duration) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		var out bytes.Buffer
		err := p.run(ctx, pgCommand{name: name, args: args, stdout: &out, stderr: &out, timeout: timeout})
		return strings.TrimSpace(out.String()), err
	}
}

// healthTimeoutSeconds converts a check timeout to pg_isready's whole seconds,
// rounding up, at least 1.
func healthTimeoutSeconds(d time.Duration) string {
	return strconv.Itoa(max(1, int((d+time.Second-1)/time.Second)))
}

// containerLogs returns the last lines of the container's logs, or "" when
// they cannot be read.
func (p *postgresOps) containerLogs(ctx context.Context, container string) string {
	logCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), postgresDockerQuickTimeout)
	defer cancel()
	var out bytes.Buffer
	cmd := pgCommand{name: CmdDocker, args: []string{"logs", "--tail", postgresLogTailLines, container}, stdout: &out, stderr: &out}
	if err := p.run(logCtx, cmd); err != nil {
		return ""
	}
	return strings.TrimSpace(out.String())
}

// exportURL exports the database URL with ExportEnv: to GITHUB_ENV in GitHub
// Actions, else as an export line on stdout.
func (p *postgresOps) exportURL(cfg PostgresConfig) error {
	out := actionsOutput{out: p.stdout, getenv: p.getenv, random: p.random}
	if err := out.exportEnv(cfg.URLEnv, cfg.URL()); err != nil {
		return fmt.Errorf("export %s: %w", cfg.URLEnv, err)
	}
	if p.getenv(envGitHubEnv) != "" {
		p.logf("Exported %s for later steps through GITHUB_ENV", cfg.URLEnv)
	} else {
		p.logf("Printed `export %s=...` on stdout; eval this command's output to set it in your shell", cfg.URLEnv)
	}
	return nil
}

// test implements postgres:test.
func (p *postgresOps) test(ctx context.Context, cfg PostgresConfig, opts postgresTestOptions) (err error) {
	if err = p.requireDocker(); err != nil {
		return err
	}
	exe, err := p.executable()
	if err != nil {
		return fmt.Errorf("postgres:test: locate the magex executable: %w", err)
	}

	// Registered before up, so a container that up leaves behind is removed
	// too, whether the tests pass, fail, or are canceled.
	defer func() {
		if opts.keep {
			p.logf("Leaving container %s running (keep=true); remove it with magex postgres:down", cfg.ContainerName())
			return
		}
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), postgresCleanupTimeout)
		defer cancel()
		if downErr := p.down(cleanupCtx, cfg); downErr != nil {
			err = errors.Join(err, fmt.Errorf("postgres:test cleanup: %w", downErr))
		}
	}()

	if err = p.up(ctx, cfg, false); err != nil {
		return err
	}

	argv := append([]string{opts.target}, opts.args...)
	p.logf("Running magex %s with %s set", strings.Join(argv, " "), cfg.URLEnv)
	err = p.run(ctx, pgCommand{
		name:   exe,
		args:   argv,
		env:    []string{cfg.URLEnv + "=" + cfg.URL()},
		stdout: p.stdout,
		stderr: p.stderr,
	})
	if err != nil {
		return fmt.Errorf("postgres:test: magex %s failed: %w", opts.target, err)
	}
	return nil
}

// inspectContainer reports the container's state; a missing container is not
// an error.
func (p *postgresOps) inspectContainer(ctx context.Context, name string) (postgresContainerState, error) {
	stdout, stderr, err := p.docker(ctx, dockerOptions{timeout: postgresDockerQuickTimeout}, "container", "inspect", name)
	if err != nil {
		if isNoSuchContainer(stderr) {
			return postgresContainerState{}, nil
		}
		return postgresContainerState{}, dockerError("inspect "+name, err, stderr)
	}

	var parsed []struct {
		State struct {
			Status  string `json:"Status"`
			Running bool   `json:"Running"`
		} `json:"State"`
		Config struct {
			Labels map[string]string `json:"Labels"`
		} `json:"Config"`
	}
	if err = json.Unmarshal([]byte(stdout), &parsed); err != nil {
		return postgresContainerState{}, fmt.Errorf("%w for %s: %w", errPostgresInspect, name, err)
	}
	if len(parsed) != 1 {
		return postgresContainerState{}, fmt.Errorf("%w for %s: %d entries", errPostgresInspect, name, len(parsed))
	}
	return postgresContainerState{
		exists:  true,
		running: parsed[0].State.Running,
		status:  parsed[0].State.Status,
		labels:  parsed[0].Config.Labels,
	}, nil
}

// removeContainer force-removes the container; a missing one is not an error.
func (p *postgresOps) removeContainer(ctx context.Context, name string) error {
	_, stderr, err := p.docker(ctx, dockerOptions{timeout: postgresDockerQuickTimeout}, "rm", "--force", "--volumes", name)
	if err != nil && !isNoSuchContainer(stderr) {
		return dockerError("rm "+name, err, stderr)
	}
	return nil
}

// removeContainerDetached removes the container on a context detached from
// ctx, so cleanup still runs after a cancel.
func (p *postgresOps) removeContainerDetached(ctx context.Context, name string) error {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), postgresCleanupTimeout)
	defer cancel()
	return p.removeContainer(cleanupCtx, name)
}

// docker runs docker with args and returns its stdout and stderr. With
// opts.stream, stderr is also copied to the progress stream (image pulls).
func (p *postgresOps) docker(ctx context.Context, opts dockerOptions, args ...string) (stdout, stderr string, err error) {
	var outBuf, errBuf bytes.Buffer
	var errOut io.Writer = &errBuf
	if opts.stream {
		errOut = io.MultiWriter(p.stderr, &errBuf)
	}
	err = p.run(ctx, pgCommand{name: CmdDocker, args: args, env: opts.env, stdout: &outBuf, stderr: errOut, timeout: opts.timeout})
	return outBuf.String(), errBuf.String(), err
}

// requireDocker reports a clear error when docker is not on PATH.
func (p *postgresOps) requireDocker() error {
	if p.hasCommand(CmdDocker) {
		return nil
	}
	return fmt.Errorf("%w: install Docker (https://docs.docker.com/get-docker/) and make sure the docker command is on PATH",
		errPostgresDockerMissing)
}

// hasCommand reports whether name is on PATH.
func (p *postgresOps) hasCommand(name string) bool {
	_, err := p.lookPath(name)
	return err == nil
}

// logf writes one progress line to stderr.
func (p *postgresOps) logf(format string, args ...any) {
	if _, err := fmt.Fprintf(p.stderr, postgresLogPrefix+format+"\n", args...); err != nil {
		// Progress output is best effort; a closed stderr must not fail the command.
		return
	}
}

// warn writes a warning to stderr, as a workflow command in GitHub Actions.
func (p *postgresOps) warn(msg string) {
	out := actionsOutput{out: p.stderr, getenv: p.getenv, random: p.random}
	if err := out.emitAnnotation(AnnotationWarning, Annotation{Title: "postgres", Message: msg}); err != nil {
		p.logf("warning: %s", msg)
	}
}

// dockerError describes a failed docker command, recognizing a daemon that is
// not running.
func dockerError(what string, err error, stderr string) error {
	msg := strings.TrimSpace(stderr)
	if isDockerDaemonDown(msg) {
		return fmt.Errorf("%w: start Docker (for example Docker Desktop or the docker service) and try again: %s",
			errPostgresDockerDaemon, msg)
	}
	if msg != "" {
		return fmt.Errorf("docker %s failed: %w: %s", what, err, msg)
	}
	return fmt.Errorf("docker %s failed: %w", what, err)
}

// isDockerDaemonDown reports whether docker's stderr says the daemon is unreachable.
func isDockerDaemonDown(stderr string) bool {
	return containsAnyFold(stderr, "cannot connect to the docker daemon", "is the docker daemon running",
		"docker daemon is not running", "error during connect")
}

// isNoSuchContainer reports whether docker's stderr says the container does not exist.
func isNoSuchContainer(stderr string) bool {
	return containsAnyFold(stderr, "no such container", "no such object")
}

// isPortInUse reports whether docker's stderr says the host port is taken.
func isPortInUse(stderr string) bool {
	return containsAnyFold(stderr, "port is already allocated", "address already in use")
}

// containsAnyFold reports whether s contains any of the lowercase needles,
// ignoring case.
func containsAnyFold(s string, needles ...string) bool {
	lower := strings.ToLower(s)
	for _, needle := range needles {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

// runPostgresCommand runs cmd directly, without a shell.
//
// It validates every argument with the shared command validator, appends
// cmd.env to the inherited environment, connects cmd's stdio (stdin carries
// SQL for psql), and applies cmd.timeout or the tool's default. On
// cancellation the child gets SIGINT and is killed after postgresWaitDelay,
// like commands run through pkg/exec, whose executors have no stdin.
func runPostgresCommand(ctx context.Context, cmd pgCommand) error {
	if err := validateCommandArgs(cmd.name, cmd.args); err != nil {
		return err
	}
	if err := validateEnvEntries(cmd.env); err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(cmd.name), err)
	}

	timeout := cmd.timeout
	if timeout == 0 {
		timeout, _ = checkToolTimeout(cmd.name)
	}
	runCtx, cancel := ctx, context.CancelFunc(func() {})
	if timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, timeout)
	}
	defer cancel()

	c := exec.CommandContext(runCtx, cmd.name, cmd.args...) //nolint:gosec // G204: argv is built from validated settings and never passes through a shell
	c.Env = append(os.Environ(), cmd.env...)
	c.Stdin = cmd.stdin
	c.Stdout = cmd.stdout
	c.Stderr = cmd.stderr
	c.Cancel = func() error {
		return c.Process.Signal(os.Interrupt)
	}
	c.WaitDelay = postgresWaitDelay

	err := c.Run()
	if err == nil {
		return nil
	}
	base := filepath.Base(cmd.name)
	err = fmt.Errorf("%s: %w", base, err)
	if timeout > 0 {
		return wrapTimeoutError(err, runCtx, CommandContext{Name: base, Timeout: timeout})
	}
	if ctxErr := runCtx.Err(); ctxErr != nil && !errors.Is(err, ctxErr) {
		return fmt.Errorf("%w (%w)", ctxErr, err)
	}
	return err
}

// dialTCP reports whether a TCP connection to address succeeds within timeout.
func dialTCP(ctx context.Context, address string, timeout time.Duration) error {
	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return err
	}
	return conn.Close()
}

// sleepContext waits for d or until ctx is done.
func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
