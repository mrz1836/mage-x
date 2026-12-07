package mage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

const (
	// postgresHealthGrace is added to a readiness check's own timeout before the
	// process is stopped, so pg_isready can report its result first.
	postgresHealthGrace = 2 * time.Second

	// postgresConnectTimeoutSeconds bounds a host psql connection attempt.
	postgresConnectTimeoutSeconds = "10"

	// postgresLogTailLines is how many container log lines a readiness
	// failure includes.
	postgresLogTailLines = "20"

	// postgresSSLRequest is the PostgreSQL SSLRequest message: length 8 and
	// code 80877103. A server answers with the single byte 'S' or 'N'; a port
	// proxy with nothing behind it does not.
	postgresSSLRequest = "\x00\x00\x00\x08\x04\xd2\x16\x2f"
)

// Environment variables of PostgreSQL's client tools.
const (
	envPGPassword       = "PGPASSWORD"
	envPGConnectTimeout = "PGCONNECT_TIMEOUT"
)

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
}

// setupStandalone implements postgres:setup. Without MAGE_X_POSTGRES_CONTAINER
// it may work on the postgres:up container, so it holds that container's lock
// while it does, like postgres:up.
func (p *postgresOps) setupStandalone(ctx context.Context, cfg PostgresConfig) (err error) {
	if cfg.Container == "" && p.hasCommand(CmdDocker) {
		unlock, lockErr := p.lockContainer(ctx, cfg.ContainerName())
		if lockErr != nil {
			return lockErr
		}
		defer func() {
			err = errors.Join(err, unlock())
		}()
	}

	container, err := p.resolveContainer(ctx, cfg)
	if err != nil {
		return err
	}
	if err = p.setup(ctx, cfg, container, postgresSetupOptions{}); err != nil {
		return err
	}
	return p.exportURL(cfg)
}

// setup waits for the server, creates the extensions, and runs the init SQL.
// container is a container id or name, or empty when none is known.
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
	return nil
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

// runInitSQL feeds one init SQL file to psql. ReadRegularFile keeps the read
// inside the repository and follows no symlink.
func (p *postgresOps) runInitSQL(ctx context.Context, cfg PostgresConfig, client postgresSQLClient, rel string) error {
	p.logf("Running %s", rel)
	data, err := ReadRegularFile(cfg.RepoRoot, rel)
	if err != nil {
		return fmt.Errorf("init SQL %s: %w", rel, err)
	}
	if err = p.execSQL(ctx, cfg, client, cfg.Database, bytes.NewReader(data)); err != nil {
		return fmt.Errorf("init SQL %s: %w", rel, err)
	}
	return nil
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
	// Hide the "does not exist, skipping" notice for a database that is already gone.
	sql := "SET client_min_messages = warning;\nDROP DATABASE IF EXISTS " + quotePostgresIdentifier(name) + " WITH (FORCE);\n"
	if err := p.execSQLAuto(ctx, cfg, cfg.Database, strings.NewReader(sql)); err != nil {
		return fmt.Errorf("drop database %s: %w", name, err)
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

// execSQL runs the psql script in r against db with ON_ERROR_STOP=1 and
// without ~/.psqlrc. The script goes to psql's stdin, which keeps it out of
// argv (no quoting or length limits); psql still runs its meta-commands, so
// the script must be trusted. psql's output goes to the progress stream.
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
	if psql, err := p.lookPath(CmdPsql); err == nil {
		return postgresSQLClient{psql: psql}, true
	}
	return postgresSQLClient{}, false
}

// resolveContainer returns the container to docker exec into:
// MAGE_X_POSTGRES_CONTAINER, else the running postgres:up container when it
// matches the current settings, else "".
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
	if err != nil {
		// Docker is installed but unusable, e.g. the daemon is stopped: the
		// server may still be reachable with the host's client tools.
		p.logf("Not using docker (%v); trying the PostgreSQL client on PATH", err)
		return "", nil
	}
	if !state.exists || !state.ownedByMagex() || !state.running || state.paused {
		return "", nil
	}
	fingerprint, fpErr := cfg.fingerprint()
	if fpErr == nil && state.usable(fingerprint, cfg.Password) {
		return state.ref(name), nil
	}
	p.warn(fmt.Sprintf("Container %s was started with other settings (run magex postgres:up to recreate it); not using it, trying the PostgreSQL client on PATH", name))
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
			return fmt.Errorf("%w\nlast lines of `docker logs %s`:\n%s", notReady, shortContainerRef(container), logs)
		}
	}
	return notReady
}

// readinessCheck returns the readiness check to use and a description of it.
// Every check talks TCP: while the image's entrypoint initializes a new
// database it runs a temporary server on the Unix socket only, which a socket
// check would report as ready too early.
func (p *postgresOps) readinessCheck(cfg PostgresConfig, container string) (func(context.Context) (string, error), string) {
	timeout := cfg.HealthTimeout + postgresHealthGrace
	pgArgs := []string{"-h", PostgresHost, "-U", cfg.User, "-d", cfg.Database, "-t", healthTimeoutSeconds(cfg.HealthTimeout)}

	if container != "" {
		// Inside the container PostgreSQL always listens on 5432. Once it is
		// ready there, also check the published port from this machine, which
		// catches a missing ports mapping or a Docker daemon on another host.
		args := append([]string{"exec", container, CmdPgIsReady, "-p", postgresContainerPort}, pgArgs...)
		inContainer := p.commandCheck(CmdDocker, args, timeout)
		shown := shortContainerRef(container)
		return func(ctx context.Context) (string, error) {
			output, err := inContainer(ctx)
			if err != nil {
				return output, err
			}
			if probeErr := p.probe(ctx, cfg.Address(), cfg.HealthTimeout); probeErr != nil {
				return fmt.Sprintf("PostgreSQL is ready inside %s, but %s does not answer from this machine (%v); check that the container publishes port 5432 on %s (its ports mapping and %s) and that Docker runs on this machine",
					shown, cfg.Address(), probeErr, cfg.Address(), EnvPostgresPort), probeErr
			}
			return output, nil
		}, "docker exec " + shown + " pg_isready, then " + cfg.Address()
	}
	if pgIsReady, err := p.lookPath(CmdPgIsReady); err == nil {
		args := append([]string{"-p", strconv.Itoa(cfg.Port)}, pgArgs...)
		return p.commandCheck(pgIsReady, args, timeout), "pg_isready"
	}
	return func(ctx context.Context) (string, error) {
		return "", p.probe(ctx, cfg.Address(), cfg.HealthTimeout)
	}, "PostgreSQL SSLRequest probe"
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
// Actions, else as an export line on stdout. It warns when an env file magex
// loads at startup sets the same variable to something else, because that
// value replaces the exported one in every later `magex test`.
func (p *postgresOps) exportURL(cfg PostgresConfig) error {
	url := cfg.URL()
	out := actionsOutput{out: p.stdout, getenv: p.getenv, random: p.random}
	if err := out.exportEnv(cfg.URLEnv, url); err != nil {
		return fmt.Errorf("export %s: %w", cfg.URLEnv, err)
	}
	if p.getenv(envGitHubEnv) != "" {
		p.logf("Exported %s for later steps through GITHUB_ENV", cfg.URLEnv)
	} else {
		p.logf("Printed `export %s=...` on stdout; eval this command's output to set it in a POSIX shell", cfg.URLEnv)
	}

	if file, ok := p.loadedFrom(cfg.URLEnv); ok && p.getenv(cfg.URLEnv) != url {
		p.warn(fmt.Sprintf("%s is also set in %s, which magex loads at startup, so tests run with magex test will see that value instead; "+
			"use magex postgres:test, list %s in MAGE_X_ENV_PRESERVE, or remove it from the file", cfg.URLEnv, file, cfg.URLEnv))
	}
	return nil
}

// probePostgres reports whether a PostgreSQL server answers at address: it
// sends an SSLRequest and requires the one-byte 'S' or 'N' reply. A bare TCP
// connect is not enough, because Docker's port proxy accepts connections
// before the server listens.
func probePostgres(ctx context.Context, address string, timeout time.Duration) (err error) {
	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, conn.Close())
	}()

	if err = conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	if _, err = io.WriteString(conn, postgresSSLRequest); err != nil {
		return fmt.Errorf("%w: send SSLRequest: %w", errPostgresProbe, err)
	}
	reply := make([]byte, 1)
	if _, err = io.ReadFull(conn, reply); err != nil {
		return fmt.Errorf("%w: no reply to an SSLRequest: %w", errPostgresProbe, err)
	}
	if reply[0] != 'S' && reply[0] != 'N' {
		return fmt.Errorf("%w: unexpected reply %q to an SSLRequest", errPostgresProbe, reply[0])
	}
	return nil
}
