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
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mrz1836/mage-x/pkg/common/env"
)

const (
	// postgresContainerPort is the port PostgreSQL listens on inside a container.
	postgresContainerPort = "5432"

	// postgresDataDir is the volume root of the postgres images: PostgreSQL 18
	// declares it as the VOLUME and keeps PGDATA in /var/lib/postgresql/18/docker.
	// Older majors declare /var/lib/postgresql/data instead, so postgres:up
	// puts a tmpfs here and on every VOLUME the image declares.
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

	// postgresWaitDelay is how long a canceled command gets to exit after
	// SIGINT before it is killed, matching pkg/exec.
	postgresWaitDelay = 5 * time.Second

	// postgresLogPrefix starts every progress line.
	postgresLogPrefix = "postgres: "

	// postgresConflictInspectAttempts and postgresConflictInspectInterval
	// bound the wait for a container another postgres:up is creating.
	postgresConflictInspectAttempts = 40
	postgresConflictInspectInterval = 250 * time.Millisecond

	// envPostgresTestRunning is set in the environment of the tests
	// postgres:test runs, so a test target that runs postgres:test again fails
	// instead of recursing.
	envPostgresTestRunning = "MAGE_X_POSTGRES_TEST_RUNNING"
)

// Environment variables of the postgres image.
const (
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
	run      func(ctx context.Context, cmd pgCommand) error
	lookPath func(file string) (string, error)
	probe    func(ctx context.Context, address string, timeout time.Duration) error
	sleep    func(ctx context.Context, d time.Duration) error
	magex    func() (string, error)
	getenv   func(string) string
	random   io.Reader

	// loadedFrom reports the env file magex loaded a variable from at startup.
	loadedFrom func(name string) (string, bool)

	// stdout receives only the export line; everything else goes to stderr.
	stdout io.Writer
	stderr io.Writer
}

// newPostgresOps returns operations that run real commands.
func newPostgresOps() *postgresOps {
	return &postgresOps{
		run:        runPostgresCommand,
		lookPath:   exec.LookPath,
		probe:      probePostgres,
		sleep:      sleepContext,
		magex:      magexExecutable,
		getenv:     os.Getenv,
		random:     rand.Reader,
		loadedFrom: env.LoadedFrom,
		stdout:     os.Stdout,
		stderr:     os.Stderr,
	}
}

// postgresContainerState is what postgres:up needs to know about its container.
type postgresContainerState struct {
	exists  bool
	id      string
	running bool
	paused  bool
	status  string
	labels  map[string]string
}

// ownedByMagex reports whether postgres:up created the container.
func (s postgresContainerState) ownedByMagex() bool {
	return s.labels[postgresOwnerLabel] == postgresOwnerValue
}

// usable reports whether the container is a running, unpaused magex
// container created with fingerprint.
func (s postgresContainerState) usable(fingerprint string) bool {
	return s.exists && s.running && !s.paused && s.ownedByMagex() && s.labels[postgresConfigLabel] == fingerprint
}

// ref returns the container id, or name when the id is unknown.
func (s postgresContainerState) ref(name string) string {
	if s.id != "" {
		return s.id
	}
	return name
}

// postgresUpResult says what postgres:up did.
type postgresUpResult struct {
	// created is true when this run created the container, false when it
	// reused one.
	created bool

	// id is the id of the container this run created.
	id string
}

// dockerOptions adjust a docker invocation.
type dockerOptions struct {
	env []string

	// stream copies stderr (and, with streamStdout, stdout) to the progress
	// stream, e.g. for image pulls.
	stream       bool
	streamStdout bool

	timeout time.Duration
}

// up implements postgres:up and the first step of postgres:test.
func (p *postgresOps) up(ctx context.Context, cfg PostgresConfig, export bool) (postgresUpResult, error) {
	if err := p.requireDocker(); err != nil {
		return postgresUpResult{}, err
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
		return postgresUpResult{}, fmt.Errorf("postgres:up: %w", err)
	}

	name := cfg.ContainerName()
	reuse, err := p.reuseOrRemove(ctx, cfg, name, fingerprint)
	if err != nil {
		return postgresUpResult{}, err
	}
	if reuse {
		return postgresUpResult{}, p.setup(ctx, cfg, name, postgresSetupOptions{skipInitSQL: true, export: export})
	}

	id, err := p.startContainer(ctx, cfg, name, fingerprint)
	if errors.Is(err, errPostgresNameConflict) {
		return postgresUpResult{}, p.joinConcurrentContainer(ctx, cfg, name, fingerprint, export)
	}
	if err != nil {
		return postgresUpResult{}, err
	}
	result := postgresUpResult{created: true, id: id}
	if err = p.setup(ctx, cfg, name, postgresSetupOptions{export: export}); err != nil {
		// Leave no half-initialized container behind: a later postgres:up would
		// reuse it and skip the init SQL that failed here.
		p.logf("Removing container %s because setup failed", name)
		return result, errors.Join(err, p.removeContainerDetached(ctx, id))
	}
	return result, nil
}

// reuseOrRemove inspects the container. It reports true when a running
// container with the same settings can be reused, and removes a stopped,
// paused, or outdated one. It refuses to touch a container magex did not create.
func (p *postgresOps) reuseOrRemove(ctx context.Context, cfg PostgresConfig, name, fingerprint string) (bool, error) {
	state, err := p.inspectContainer(ctx, name)
	if err != nil || !state.exists {
		return false, err
	}
	if !state.ownedByMagex() {
		return false, fmt.Errorf("%w: %s; remove it with `docker rm -f %s` if it is not needed", errPostgresForeignContainer, name, name)
	}
	if state.usable(fingerprint) {
		p.logf("Reusing running container %s on %s", name, cfg.Address())
		return true, nil
	}

	var reason string
	switch {
	case state.paused:
		reason = "it is paused"
	case !state.running:
		reason = "it is not running (" + state.status + ")"
	default:
		reason = "its settings changed"
	}
	p.logf("Recreating container %s because %s", name, reason)
	return false, p.removeContainer(ctx, state.ref(name))
}

// joinConcurrentContainer handles a name conflict on docker create: another
// postgres:up created the container after this one looked. A container with
// the same settings is used as it is (its creator runs the init SQL); anything
// else is reported, never removed.
func (p *postgresOps) joinConcurrentContainer(ctx context.Context, cfg PostgresConfig, name, fingerprint string, export bool) error {
	// Docker reserves the name before the other run's container can be
	// inspected, so give it a moment to appear.
	var state postgresContainerState
	for attempt := 1; ; attempt++ {
		var err error
		if state, err = p.inspectContainer(ctx, name); err != nil {
			return err
		}
		if state.exists || attempt == postgresConflictInspectAttempts {
			break
		}
		if err = p.sleep(ctx, postgresConflictInspectInterval); err != nil {
			return fmt.Errorf("wait for container %s: %w", name, err)
		}
	}
	if !state.exists || !state.ownedByMagex() || state.labels[postgresConfigLabel] != fingerprint {
		return fmt.Errorf("%w: %s appeared while postgres:up was starting it, with other settings or not created by magex; run magex postgres:down and try again",
			errPostgresNameConflict, name)
	}
	p.logf("Another magex run just created container %s; using it", name)
	return p.setup(ctx, cfg, name, postgresSetupOptions{skipInitSQL: true, export: export})
}

// startContainer pulls the image if needed, creates the container, and starts
// it, returning its id. A container whose start fails is removed by id.
func (p *postgresOps) startContainer(ctx context.Context, cfg PostgresConfig, name, fingerprint string) (string, error) {
	tmpfs, err := p.tmpfsPaths(ctx, cfg.Image)
	if err != nil {
		return "", err
	}

	p.logf("Starting container %s from %s on %s", name, cfg.Image, cfg.Address())
	stdout, stderr, err := p.docker(ctx, dockerOptions{env: postgresContainerEnv(cfg), stream: true},
		postgresCreateArgs(cfg, name, fingerprint, tmpfs)...)
	if err != nil {
		if isNameConflict(stderr) {
			return "", fmt.Errorf("%w: %s", errPostgresNameConflict, name)
		}
		return "", dockerError("create", err, stderr)
	}
	id := lastLine(stdout)
	if !dockerContainerPattern.MatchString(id) {
		return "", fmt.Errorf("%w: docker create printed %q instead of a container id", errPostgresInspect, id)
	}

	_, stderr, err = p.docker(ctx, dockerOptions{timeout: postgresDockerQuickTimeout}, "start", id)
	if err == nil {
		return id, nil
	}
	startErr := dockerError("start", err, stderr)
	if isPortInUse(stderr) {
		startErr = fmt.Errorf("%w: %s is taken, probably by another PostgreSQL server or container; stop it or set %s to a free port",
			errPostgresPortInUse, cfg.Address(), EnvPostgresPort)
	}
	return "", errors.Join(startErr, p.removeContainerDetached(ctx, id))
}

// tmpfsPaths returns the paths to mount a tmpfs on: postgresDataDir and every
// VOLUME the image declares, which would otherwise get a disk-backed
// anonymous volume. It pulls the image when it is not present yet.
func (p *postgresOps) tmpfsPaths(ctx context.Context, image string) ([]string, error) {
	inspectArgs := []string{"image", "inspect", "--format", "{{json .Config.Volumes}}", image}
	stdout, stderr, err := p.docker(ctx, dockerOptions{timeout: postgresDockerQuickTimeout}, inspectArgs...)
	if err != nil && isNoSuchImage(stderr) {
		p.logf("Pulling %s", image)
		if _, pullStderr, pullErr := p.docker(ctx, dockerOptions{stream: true, streamStdout: true}, "pull", image); pullErr != nil {
			return nil, dockerError("pull "+image, pullErr, pullStderr)
		}
		stdout, stderr, err = p.docker(ctx, dockerOptions{timeout: postgresDockerQuickTimeout}, inspectArgs...)
	}
	if err != nil {
		return nil, dockerError("image inspect "+image, err, stderr)
	}

	var volumes map[string]json.RawMessage
	if err = json.Unmarshal([]byte(strings.TrimSpace(stdout)), &volumes); err != nil {
		return nil, fmt.Errorf("%w: volumes of %s: %w", errPostgresInspect, image, err)
	}
	paths := []string{postgresDataDir}
	for volume := range volumes {
		// The path becomes a --tmpfs argument, where ":" would start mount options.
		if !path.IsAbs(volume) || path.Clean(volume) != volume || strings.ContainsAny(volume, ":,") {
			return nil, fmt.Errorf("%w: %s declares the volume %q, which cannot hold a tmpfs", errPostgresInspect, image, volume)
		}
		paths = append(paths, volume)
	}
	slices.Sort(paths)
	return slices.Compact(paths), nil
}

// postgresCreateArgs returns the docker create arguments for the postgres:up container.
func postgresCreateArgs(cfg PostgresConfig, name, fingerprint string, tmpfs []string) []string {
	args := []string{
		"create",
		"--name", name,
		"--label", postgresOwnerLabel + "=" + postgresOwnerValue,
		"--label", postgresConfigLabel + "=" + fingerprint,
		// Loopback only: the database has a fixed password and must never be
		// reachable from the network.
		"--publish", net.JoinHostPort(PostgresHost, strconv.Itoa(cfg.Port)) + ":" + postgresContainerPort,
	}
	// The data is disposable; keeping it in memory makes tests faster and
	// leaves nothing on disk.
	for _, dir := range tmpfs {
		args = append(args, "--tmpfs", dir)
	}
	// A name-only --env makes docker copy the value from its own environment,
	// so the password never appears in argv.
	args = append(args, "--env", envPostgresImageDB, "--env", envPostgresImageUser, "--env", envPostgresImagePassword)
	if cfg.InitDBArgs != "" {
		args = append(args, "--env", envPostgresImageInitDBArgs)
	}
	return append(args, cfg.Image)
}

// postgresContainerEnv returns the docker CLI environment the name-only
// --env flags of postgresCreateArgs read.
func postgresContainerEnv(cfg PostgresConfig) []string {
	vars := []string{
		envPostgresImageDB + "=" + cfg.Database,
		envPostgresImageUser + "=" + cfg.User,
		envPostgresImagePassword + "=" + cfg.Password,
	}
	if cfg.InitDBArgs != "" {
		vars = append(vars, envPostgresImageInitDBArgs+"="+cfg.InitDBArgs)
	}
	return vars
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
	return p.removeContainer(ctx, state.ref(name))
}

// test implements postgres:test.
func (p *postgresOps) test(ctx context.Context, cfg PostgresConfig, opts postgresTestOptions) (err error) {
	if p.getenv(envPostgresTestRunning) == trueValue {
		return fmt.Errorf("%w: %s is set, so this already runs inside postgres:test", errPostgresTestNested, envPostgresTestRunning)
	}
	if err = p.requireDocker(); err != nil {
		return err
	}
	exe, err := p.magex()
	if err != nil {
		return fmt.Errorf("postgres:test: %w", err)
	}

	started, err := p.up(ctx, cfg, false)
	if err != nil {
		// up removes a container it created when its setup fails.
		return err
	}

	// Remove only a container this run created, on a context the caller's
	// cancel does not reach, whether the tests pass, fail, or are interrupted.
	// A reused container belongs to someone else, e.g. a postgres:up session.
	name := cfg.ContainerName()
	defer func() {
		switch {
		case !started.created:
			p.logf("Leaving container %s running: postgres:test reused it instead of starting it", name)
		case opts.keep:
			p.logf("Leaving container %s running (keep=true); remove it with magex postgres:down", name)
		default:
			p.logf("Removing container %s", name)
			if rmErr := p.removeContainerDetached(ctx, started.id); rmErr != nil {
				err = errors.Join(err, fmt.Errorf("postgres:test cleanup: %w", rmErr))
			}
		}
	}()

	argv := append([]string{opts.target}, opts.args...)
	p.logf("Running magex %s with %s set", strings.Join(argv, " "), cfg.URLEnv)
	err = p.run(ctx, pgCommand{
		name: exe,
		args: argv,
		env: []string{
			cfg.URLEnv + "=" + cfg.URL(),
			// The child magex loads the repository's env files at startup; keep
			// them from replacing the container URL with, e.g., a .env value.
			env.EnvPreserve + "=" + appendToNameList(p.getenv(env.EnvPreserve), cfg.URLEnv),
			envPostgresTestRunning + "=" + trueValue,
		},
		stdout: p.stdout,
		stderr: p.stderr,
	})
	if err != nil {
		return fmt.Errorf("postgres:test: magex %s failed: %w", opts.target, err)
	}
	return nil
}

// appendToNameList adds name to a comma-separated list unless it is listed.
func appendToNameList(list, name string) string {
	names := splitCommaList(list)
	if !slices.Contains(names, name) {
		names = append(names, name)
	}
	return strings.Join(names, ",")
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
		ID    string `json:"Id"`
		State struct {
			Status  string `json:"Status"`
			Running bool   `json:"Running"`
			Paused  bool   `json:"Paused"`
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
		id:      parsed[0].ID,
		running: parsed[0].State.Running,
		paused:  parsed[0].State.Paused,
		status:  parsed[0].State.Status,
		labels:  parsed[0].Config.Labels,
	}, nil
}

// removeContainer force-removes the container ref (an id or a name); a missing
// one is not an error.
func (p *postgresOps) removeContainer(ctx context.Context, ref string) error {
	_, stderr, err := p.docker(ctx, dockerOptions{timeout: postgresDockerQuickTimeout}, "rm", "--force", "--volumes", ref)
	if err != nil && !isNoSuchContainer(stderr) {
		return dockerError("rm "+ref, err, stderr)
	}
	return nil
}

// removeContainerDetached removes the container on a context detached from
// ctx, so cleanup still runs after a cancel.
func (p *postgresOps) removeContainerDetached(ctx context.Context, ref string) error {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), postgresCleanupTimeout)
	defer cancel()
	return p.removeContainer(cleanupCtx, ref)
}

// docker runs docker with args and returns its stdout and stderr.
func (p *postgresOps) docker(ctx context.Context, opts dockerOptions, args ...string) (stdout, stderr string, err error) {
	var outBuf, errBuf bytes.Buffer
	var out, errOut io.Writer = &outBuf, &errBuf
	if opts.stream {
		errOut = io.MultiWriter(p.stderr, &errBuf)
	}
	if opts.streamStdout {
		out = io.MultiWriter(p.stderr, &outBuf)
	}
	err = p.run(ctx, pgCommand{name: CmdDocker, args: args, env: opts.env, stdout: out, stderr: errOut, timeout: opts.timeout})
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

// isNoSuchImage reports whether docker's stderr says the image is not present.
func isNoSuchImage(stderr string) bool {
	return containsAnyFold(stderr, "no such image")
}

// isNameConflict reports whether docker's stderr says the container name is taken.
func isNameConflict(stderr string) bool {
	return containsAnyFold(stderr, "is already in use by container", "conflict. the container name")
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

// lastLine returns the last non-empty line of s, trimmed.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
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
