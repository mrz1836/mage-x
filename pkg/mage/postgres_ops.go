package mage

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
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
	"github.com/mrz1836/mage-x/pkg/common/fileops"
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

	// postgresLockTimeout bounds the wait for another magex run that is setting
	// up the same container, which may include a cold image pull and init SQL.
	postgresLockTimeout = 15 * time.Minute

	// postgresLockDir is the directory under <user cache dir>/magex that holds
	// the container lock files.
	postgresLockDir = "locks"

	// postgresWaitDelay is how long a canceled command gets to exit after
	// SIGINT before it is killed, matching pkg/exec.
	postgresWaitDelay = 5 * time.Second

	// postgresLogPrefix starts every progress line.
	postgresLogPrefix = "postgres: "

	// dockerShortIDLength is how much of a container id messages show.
	dockerShortIDLength = 12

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

	// passThrough marks args the user passed through to a magex target. They
	// are checked like configured commands (valid text, no control
	// characters) rather than with the stricter checks for magex's own argv,
	// so test patterns such as -run 'Test/a>b' work.
	passThrough bool

	// env holds NAME=value entries appended to the inherited environment.
	env []string

	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer

	// timeout bounds the run. Zero selects the tool's default from
	// checkToolTimeout, or no limit beyond ctx for other commands.
	timeout time.Duration
}

// unlocker releases a lock.
type unlocker interface {
	Unlock() error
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

	// lock takes the cross-process lock at path, waiting up to timeout and
	// calling onWait once if another process holds it.
	lock func(ctx context.Context, path string, timeout time.Duration, onWait func(holder string)) (unlocker, error)

	// loadedFrom reports the env file magex loaded a variable from at startup.
	loadedFrom func(name string) (string, bool)

	// stateDir holds the container lock files and setup markers.
	stateDir string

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
		lock:       lockFileUnlocker,
		loadedFrom: env.LoadedFrom,
		stateDir:   postgresStateDir(),
		stdout:     os.Stdout,
		stderr:     os.Stderr,
	}
}

// lockFileUnlocker adapts lockFile to postgresOps.lock.
func lockFileUnlocker(ctx context.Context, path string, timeout time.Duration, onWait func(holder string)) (unlocker, error) {
	l, err := lockFile(ctx, path, timeout, onWait)
	if err != nil {
		return nil, err
	}
	return l, nil
}

// postgresContainerState is what postgres:up needs to know about its container.
type postgresContainerState struct {
	exists  bool
	id      string
	running bool
	paused  bool
	status  string
	labels  map[string]string

	// password is the container's POSTGRES_PASSWORD, which the fingerprint
	// leaves out; hasPassword is false when the container does not set it.
	password    string
	hasPassword bool
}

// ownedByMagex reports whether postgres:up created the container.
func (s postgresContainerState) ownedByMagex() bool {
	return s.labels[postgresOwnerLabel] == postgresOwnerValue
}

// usable reports whether the container is a running, unpaused magex
// container created with fingerprint and password.
func (s postgresContainerState) usable(fingerprint, password string) bool {
	return s.exists && s.running && !s.paused && s.ownedByMagex() &&
		s.labels[postgresConfigLabel] == fingerprint && s.passwordMatches(password)
}

// passwordMatches compares password with the container's POSTGRES_PASSWORD
// in constant time.
func (s postgresContainerState) passwordMatches(password string) bool {
	return s.hasPassword && subtle.ConstantTimeCompare([]byte(s.password), []byte(password)) == 1
}

// containerEnvValue returns the value of name in a container's Config.Env.
func containerEnvValue(vars []string, name string) (string, bool) {
	for _, entry := range vars {
		if key, value, ok := strings.Cut(entry, "="); ok && key == name {
			return value, true
		}
	}
	return "", false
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

	// id is the id of the container this run created or reused.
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

// postgresStateDir returns the directory of the container lock files and setup
// markers: <user cache dir>/magex/locks, or the same under the system temp
// directory when there is no user cache directory.
func postgresStateDir() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		dir = os.TempDir()
	}
	return filepath.Join(dir, toolCacheAppDir, postgresLockDir)
}

// lockContainer takes the cross-process lock of container name. Every magex
// run that creates, sets up, or removes the postgres:up container holds it,
// so no two runs ever work on the container at once.
func (p *postgresOps) lockContainer(ctx context.Context, name string) (func() error, error) {
	lock, err := p.lock(ctx, filepath.Join(p.stateDir, name+".lock"), postgresLockTimeout, func(holder string) {
		p.logf("Waiting for another magex run (%s) to finish setting up %s", holder, name)
	})
	if err != nil {
		return nil, fmt.Errorf("lock container %s: %w", name, err)
	}
	return func() error {
		if unlockErr := lock.Unlock(); unlockErr != nil {
			return fmt.Errorf("release the lock of container %s: %w", name, unlockErr)
		}
		return nil
	}, nil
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
	unlock, err := p.lockContainer(ctx, name)
	if err != nil {
		return postgresUpResult{}, err
	}
	result, err := p.upLocked(ctx, cfg, name, fingerprint)
	err = errors.Join(err, unlock())
	if err != nil || !export {
		return result, err
	}
	return result, p.exportURL(cfg)
}

// upLocked does the work of up while holding the container lock: it reuses a
// running container with the same settings, or replaces whatever else is
// there with a new, fully set up container. Every step after docker create
// addresses the container by id.
func (p *postgresOps) upLocked(ctx context.Context, cfg PostgresConfig, name, fingerprint string) (postgresUpResult, error) {
	state, err := p.inspectContainer(ctx, name)
	if err != nil {
		return postgresUpResult{}, err
	}
	if state.exists {
		reused, done, existingErr := p.reuseOrRemove(ctx, cfg, name, fingerprint, state)
		if existingErr != nil || done {
			return reused, existingErr
		}
	}

	id, err := p.startContainer(ctx, cfg, name, fingerprint)
	if err != nil {
		return postgresUpResult{}, err
	}
	result := postgresUpResult{created: true, id: id}
	err = p.setup(ctx, cfg, id, postgresSetupOptions{})
	if err == nil {
		err = p.verifyContainer(ctx, name, id)
	}
	if err != nil {
		// Leave no half-initialized container behind: a later postgres:up would
		// reuse it and skip the init SQL that failed here.
		p.logf("Removing container %s because setup failed", name)
		return result, errors.Join(err, p.removeContainerDetached(ctx, id))
	}
	p.markSetupFinished(name, id)
	return result, nil
}

// reuseOrRemove handles an existing container while the lock is held. It
// reuses a running container with the same settings whose setup finished
// (done is true), removes any other magex container so a fresh one can be
// created (done is false), and refuses to touch a container magex did not
// create.
func (p *postgresOps) reuseOrRemove(ctx context.Context, cfg PostgresConfig, name, fingerprint string,
	state postgresContainerState,
) (result postgresUpResult, done bool, err error) {
	if !state.ownedByMagex() {
		return postgresUpResult{}, false,
			fmt.Errorf("%w: %s; remove it with `docker rm -f %s` if it is not needed", errPostgresForeignContainer, name, name)
	}
	usable := state.usable(fingerprint, cfg.Password)
	if usable && p.setupFinished(name, state.id) {
		// The run that created the container recorded that its setup, including
		// the init SQL, finished.
		p.logf("Reusing running container %s on %s", name, cfg.Address())
		id := state.ref(name)
		if err = p.setup(ctx, cfg, id, postgresSetupOptions{skipInitSQL: true}); err != nil {
			return postgresUpResult{}, false, err
		}
		return postgresUpResult{id: id}, true, p.verifyContainer(ctx, name, id)
	}

	// A changed password falls under "its settings changed"; the message never
	// says which setting, so it cannot hint at the password.
	reason := staleContainerReason(state)
	if usable {
		reason = "its setup never finished (a magex run was probably killed)"
	}
	p.logf("Recreating container %s because %s", name, reason)
	return postgresUpResult{}, false, p.removeContainer(ctx, state.ref(name))
}

// setupFinished reports whether the run that created container id recorded
// that its setup finished. A run killed before that leaves a running
// container whose init SQL may be incomplete, which must not be reused.
func (p *postgresOps) setupFinished(name, id string) bool {
	data, err := os.ReadFile(filepath.Join(p.stateDir, name+".ready")) //nolint:gosec // G304: the magex state directory and a validated container name
	return err == nil && id != "" && strings.TrimSpace(string(data)) == id
}

// markSetupFinished records that container id is fully set up. When the
// record cannot be written, the next postgres:up recreates the container
// instead of reusing it, so a failure only costs time.
func (p *postgresOps) markSetupFinished(name, id string) {
	err := os.MkdirAll(p.stateDir, fileops.PermDir) //nolint:gosec // G301: per-user cache directory, created with the same mode as the other cache directories; the files inside are owner-only
	if err == nil {
		err = os.WriteFile(filepath.Join(p.stateDir, name+".ready"), []byte(id+"\n"), fileops.PermFileSensitive)
	}
	if err != nil {
		p.warn(fmt.Sprintf("could not record that container %s is set up (%v); the next postgres:up will recreate it", name, err))
	}
}

// staleContainerReason says why a magex container cannot be reused. Under the
// lock, a container that is not running (created, exited, dead) is what a
// crashed or stopped run left behind.
func staleContainerReason(state postgresContainerState) string {
	switch {
	case state.paused:
		return "it is paused"
	case !state.running:
		return "it is not running (" + state.status + ")"
	default:
		return "its settings changed"
	}
}

// verifyContainer checks that name still points at the container id, so no
// process that ignores the lock replaced it while this run worked on it.
func (p *postgresOps) verifyContainer(ctx context.Context, name, id string) error {
	state, err := p.inspectContainer(ctx, name)
	if err != nil {
		return err
	}
	if !state.exists || state.id != id {
		return fmt.Errorf("%w: %s no longer names container %s", errPostgresContainerReplaced, name, shortContainerRef(id))
	}
	return nil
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
			return "", fmt.Errorf("%w: %s appeared while postgres:up held its lock, so something other than magex created it; run magex postgres:down and try again",
				errPostgresNameConflict, name)
		}
		return "", dockerError("create", err, stderr)
	}
	id := lastLine(stdout)
	if !dockerContainerPattern.MatchString(id) {
		// The container exists but its id is unknown; under the lock the name is
		// this run's, so remove it by name.
		parseErr := fmt.Errorf("%w: docker create printed %q instead of a container id", errPostgresInspect, id)
		return "", errors.Join(parseErr, p.removeContainerDetached(ctx, name))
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

// down implements postgres:down. It waits for a run that is setting the
// container up, then removes it.
func (p *postgresOps) down(ctx context.Context, cfg PostgresConfig) (err error) {
	if err = p.requireDocker(); err != nil {
		return err
	}
	name := cfg.ContainerName()
	unlock, err := p.lockContainer(ctx, name)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, unlock())
	}()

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
			if rmErr := p.removeCreatedContainer(ctx, name, started.id); rmErr != nil {
				err = errors.Join(err, fmt.Errorf("postgres:test cleanup: %w", rmErr))
			}
		}
	}()

	argv := append([]string{opts.target}, opts.args...)
	p.logf("Running magex %s with %s set", strings.Join(argv, " "), cfg.URLEnv)
	err = p.run(ctx, pgCommand{
		name:        exe,
		args:        argv,
		passThrough: true,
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

// removeCreatedContainer removes the container id that postgres:test created,
// under the container lock and on a context detached from ctx. When the lock
// cannot be taken, it removes the container anyway and reports why.
func (p *postgresOps) removeCreatedContainer(ctx context.Context, name, id string) error {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), postgresCleanupTimeout)
	defer cancel()

	unlock, lockErr := p.lockContainer(cleanupCtx, name)
	err := p.removeContainer(cleanupCtx, id)
	if lockErr != nil {
		return errors.Join(err, lockErr)
	}
	return errors.Join(err, unlock())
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
			Env    []string          `json:"Env"`
		} `json:"Config"`
	}
	if err = json.Unmarshal([]byte(stdout), &parsed); err != nil {
		return postgresContainerState{}, fmt.Errorf("%w for %s: %w", errPostgresInspect, name, err)
	}
	if len(parsed) != 1 {
		return postgresContainerState{}, fmt.Errorf("%w for %s: %d entries", errPostgresInspect, name, len(parsed))
	}
	password, hasPassword := containerEnvValue(parsed[0].Config.Env, envPostgresImagePassword)
	return postgresContainerState{
		exists:      true,
		id:          parsed[0].ID,
		running:     parsed[0].State.Running,
		paused:      parsed[0].State.Paused,
		status:      parsed[0].State.Status,
		labels:      parsed[0].Config.Labels,
		password:    password,
		hasPassword: hasPassword,
	}, nil
}

// removeContainer force-removes the container ref (an id or a name); a missing
// one is not an error.
func (p *postgresOps) removeContainer(ctx context.Context, ref string) error {
	_, stderr, err := p.docker(ctx, dockerOptions{timeout: postgresDockerQuickTimeout}, "rm", "--force", "--volumes", ref)
	if err != nil && !isNoSuchContainer(stderr) {
		return dockerError("rm "+shortContainerRef(ref), err, stderr)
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

// shortContainerRef shortens a full container id for messages and leaves
// names alone.
func shortContainerRef(ref string) string {
	if len(ref) == 64 && strings.Trim(ref, "0123456789abcdef") == "" {
		return ref[:dockerShortIDLength]
	}
	return ref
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
// It validates the arguments (strictly for magex's own argv, like configured
// commands for pass-through arguments), appends cmd.env to the inherited
// environment, connects cmd's stdio (stdin carries SQL for psql), and applies
// cmd.timeout or the tool's default. On cancellation the child gets SIGINT and
// is killed after postgresWaitDelay, like commands run through pkg/exec, whose
// executors have no stdin.
func runPostgresCommand(ctx context.Context, cmd pgCommand) error {
	if err := validatePgCommandArgs(cmd); err != nil {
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

// validatePgCommandArgs checks cmd's arguments: pass-through arguments like a
// configured command's, magex's own argv with the stricter shared validator.
func validatePgCommandArgs(cmd pgCommand) error {
	if !cmd.passThrough {
		return validateCommandArgs(cmd.name, cmd.args)
	}
	for i, arg := range cmd.args {
		if err := validateConfiguredArg(arg); err != nil {
			return fmt.Errorf("%w: %s argument %d: %w", errPostgresArgRejected, filepath.Base(cmd.name), i+1, err)
		}
	}
	return nil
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
