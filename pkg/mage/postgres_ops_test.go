package mage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Static errors for the postgres tests.
var (
	errPgTestExit     = errors.New("exit status 1")
	errPgTestNotFound = errors.New("executable file not found in $PATH")
	errPgTestRefused  = errors.New("dial tcp 127.0.0.1:5432: connect: connection refused")
)

// pgExportLine is the stdout of a successful local export with the test config.
const pgExportLine = "export DATABASE_URL='postgres://test:test@127.0.0.1:5432/test?sslmode=disable'\n"

// pgCall records one command the fake runner received.
type pgCall struct {
	name    string
	args    []string
	env     []string
	stdin   string
	timeout time.Duration
	ctxErr  error
}

// kind names a call for assertions: inspect, run, rm, logs, pg_isready, psql,
// or the base name of any other command (magex for the test child).
func (c pgCall) kind() string {
	if c.name != CmdDocker {
		return filepath.Base(c.name)
	}
	switch c.args[0] {
	case "container":
		return "inspect"
	case "exec":
		for _, arg := range c.args {
			if arg == CmdPgIsReady || arg == CmdPsql {
				return arg
			}
		}
	}
	return c.args[0]
}

// pgResponse is what a fake command writes and returns.
type pgResponse struct {
	stdout string
	stderr string
	err    error
}

// pgFakeDocker simulates docker (one container), psql, pg_isready, and the
// magex test child. fail overrides the simulation by call kind; respond, when
// set, is consulted first and falls through when it returns false.
type pgFakeDocker struct {
	t       *testing.T
	mu      sync.Mutex
	calls   []pgCall
	exists  bool
	running bool
	status  string
	labels  map[string]string
	fail    map[string]pgResponse
	respond func(call pgCall) (pgResponse, bool)
}

// run implements postgresOps.run.
func (d *pgFakeDocker) run(ctx context.Context, cmd pgCommand) error {
	call := pgCall{
		name: cmd.name, args: slices.Clone(cmd.args), env: slices.Clone(cmd.env),
		timeout: cmd.timeout, ctxErr: ctx.Err(),
	}
	if cmd.stdin != nil {
		data, err := io.ReadAll(cmd.stdin)
		require.NoError(d.t, err)
		call.stdin = string(data)
	}

	d.mu.Lock()
	d.calls = append(d.calls, call)
	resp := d.simulate(call)
	d.mu.Unlock()

	d.write(cmd.stdout, resp.stdout)
	d.write(cmd.stderr, resp.stderr)
	return resp.err
}

// simulate answers a call and updates the container state.
func (d *pgFakeDocker) simulate(call pgCall) pgResponse {
	if d.respond != nil {
		if resp, ok := d.respond(call); ok {
			return resp
		}
	}
	kind := call.kind()
	if resp, ok := d.fail[kind]; ok {
		return resp
	}
	switch kind {
	case "inspect":
		if !d.exists {
			return pgNoSuchContainer(call.args[len(call.args)-1])
		}
		return d.inspectResponse()
	case "run":
		d.exists, d.running, d.status = true, true, "running"
		d.labels = pgRunLabels(call.args)
		return pgResponse{stdout: "0123456789ab\n"}
	case "rm":
		d.exists, d.running, d.labels = false, false, nil
	case CmdPgIsReady:
		return pgResponse{stdout: "127.0.0.1:5432 - accepting connections\n"}
	}
	return pgResponse{}
}

// inspectResponse renders docker container inspect output for the container.
func (d *pgFakeDocker) inspectResponse() pgResponse {
	out, err := json.Marshal([]map[string]any{{
		"State":  map[string]any{"Status": d.status, "Running": d.running},
		"Config": map[string]any{"Labels": d.labels},
	}})
	require.NoError(d.t, err)
	return pgResponse{stdout: string(out) + "\n"}
}

// write copies s to w when both are set.
func (d *pgFakeDocker) write(w io.Writer, s string) {
	if w == nil || s == "" {
		return
	}
	_, err := io.WriteString(w, s)
	assert.NoError(d.t, err)
}

// kinds returns the kind of every call, in order.
func (d *pgFakeDocker) kinds() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	kinds := make([]string, 0, len(d.calls))
	for _, call := range d.calls {
		kinds = append(kinds, call.kind())
	}
	return kinds
}

// callsOf returns the calls of one kind, in order.
func (d *pgFakeDocker) callsOf(kind string) []pgCall {
	d.mu.Lock()
	defer d.mu.Unlock()
	var calls []pgCall
	for _, call := range d.calls {
		if call.kind() == kind {
			calls = append(calls, call)
		}
	}
	return calls
}

// pgNoSuchContainer is docker's answer for a missing container.
func pgNoSuchContainer(name string) pgResponse {
	return pgResponse{stdout: "[]\n", stderr: "Error response from daemon: No such container: " + name + "\n", err: errPgTestExit}
}

// pgRunLabels collects the --label pairs of docker run arguments.
func pgRunLabels(args []string) map[string]string {
	labels := map[string]string{}
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--label" {
			key, value, _ := strings.Cut(args[i+1], "=")
			labels[key] = value
		}
	}
	return labels
}

// pgTestEnv is a postgresOps wired to fakes.
type pgTestEnv struct {
	ops     *postgresOps
	docker  *pgFakeDocker
	stdout  *bytes.Buffer
	stderr  *bytes.Buffer
	env     map[string]string
	paths   map[string]string
	sleeps  []time.Duration
	dials   []string
	dialErr error
}

// newPgTestEnv returns fakes with docker on PATH and nothing else.
func newPgTestEnv(t *testing.T) *pgTestEnv {
	t.Helper()
	e := &pgTestEnv{
		docker: &pgFakeDocker{t: t, fail: map[string]pgResponse{}},
		stdout: &bytes.Buffer{},
		stderr: &bytes.Buffer{},
		env:    map[string]string{},
		paths:  map[string]string{CmdDocker: "/usr/bin/docker"},
	}
	e.ops = &postgresOps{
		run: e.docker.run,
		lookPath: func(file string) (string, error) {
			if path, ok := e.paths[file]; ok {
				return path, nil
			}
			return "", errPgTestNotFound
		},
		dial: func(_ context.Context, address string, _ time.Duration) error {
			e.dials = append(e.dials, address)
			return e.dialErr
		},
		sleep: func(_ context.Context, d time.Duration) error {
			e.sleeps = append(e.sleeps, d)
			return nil
		},
		executable: func() (string, error) { return "/opt/bin/magex", nil },
		getenv:     func(name string) string { return e.env[name] },
		random:     bytes.NewReader(bytes.Repeat([]byte{0xab}, 64)),
		stdout:     e.stdout,
		stderr:     e.stderr,
	}
	return e
}

// pgTestConfig returns a valid config with the defaults, three health checks
// one second apart, and a temp repository root.
func pgTestConfig(t *testing.T) PostgresConfig {
	t.Helper()
	return PostgresConfig{
		Image:          DefaultPostgresImage,
		Database:       DefaultPostgresDB,
		User:           DefaultPostgresUser,
		Password:       DefaultPostgresPassword,
		Port:           DefaultPostgresPort,
		URLEnv:         DefaultPostgresURLEnv,
		HealthRetries:  3,
		HealthInterval: time.Second,
		HealthTimeout:  DefaultPostgresHealthTimeout,
		RepoRoot:       t.TempDir(),
	}
}

// pgPsqlInContainer is the psql argv for running SQL in container against db.
func pgPsqlInContainer(container, db string) []string {
	return []string{
		"exec", "--interactive", "--env", "PGPASSWORD", container,
		"psql", "-X", "--quiet", "-v", "ON_ERROR_STOP=1", "-U", "test", "-d", db,
	}
}

func TestPostgresUpStartsLoopbackTmpfsContainer(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	cfg.Extensions = []string{"pgcrypto", "uuid-ossp"}
	pgWriteFile(t, cfg.RepoRoot, "db/init.sql", "CREATE TABLE widgets (id int);\n")
	cfg.InitSQL = []string{"db/init.sql"}
	name := cfg.ContainerName()
	fingerprint, err := cfg.fingerprint()
	require.NoError(t, err)

	require.NoError(t, e.ops.up(t.Context(), cfg, true))

	assert.Equal(t, []string{"inspect", "run", CmdPgIsReady, CmdPsql, CmdPsql}, e.docker.kinds())
	calls := e.docker.calls

	assert.Equal(t, []string{"container", "inspect", name}, calls[0].args)

	run := calls[1]
	assert.Equal(t, []string{
		"run", "--detach", "--name", name,
		"--label", "magex.owner=magex",
		"--label", "magex.postgres.config=" + fingerprint,
		"--publish", "127.0.0.1:5432:5432",
		"--tmpfs", "/var/lib/postgresql",
		"--env", "POSTGRES_DB", "--env", "POSTGRES_USER", "--env", "POSTGRES_PASSWORD",
		DefaultPostgresImage,
	}, run.args)
	assert.Equal(t, []string{"POSTGRES_DB=test", "POSTGRES_USER=test", "POSTGRES_PASSWORD=test"}, run.env)
	assert.Zero(t, run.timeout, "docker run keeps docker's long default timeout for image pulls")

	ready := calls[2]
	assert.Equal(t, []string{"exec", name, "pg_isready", "-p", "5432", "-h", "127.0.0.1", "-U", "test", "-d", "test", "-t", "5"}, ready.args)
	assert.Equal(t, 7*time.Second, ready.timeout)

	extensions := calls[3]
	assert.Equal(t, pgPsqlInContainer(name, "test"), extensions.args)
	assert.Equal(t, []string{"PGPASSWORD=test"}, extensions.env)
	assert.Equal(t, "SET client_min_messages = warning;\nCREATE EXTENSION IF NOT EXISTS \"pgcrypto\";\nCREATE EXTENSION IF NOT EXISTS \"uuid-ossp\";\n", extensions.stdin)

	initSQL := calls[4]
	assert.Equal(t, pgPsqlInContainer(name, "test"), initSQL.args)
	assert.Equal(t, "CREATE TABLE widgets (id int);\n", initSQL.stdin)

	for _, call := range calls {
		argv := strings.Join(call.args, " ")
		assert.NotContains(t, argv, "PASSWORD=", "credentials must stay out of argv")
		assert.NotContains(t, argv, "CREATE", "SQL must go through stdin")
	}
	assert.Equal(t, pgExportLine, e.stdout.String(), "stdout holds only the export line")
	assert.Contains(t, e.stderr.String(), "postgres: Starting container "+name)
	assert.NotContains(t, e.stderr.String(), "warning", "the default image is pinned by digest")
}

func TestPostgresUpPassesInitDBArgsAndCustomPort(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	cfg.Port = 55432
	cfg.InitDBArgs = "--encoding=UTF8 --locale=C"

	require.NoError(t, e.ops.up(t.Context(), cfg, true))

	run := e.docker.callsOf("run")
	require.Len(t, run, 1)
	assert.Contains(t, strings.Join(run[0].args, " "), "--publish 127.0.0.1:55432:5432")
	assert.Equal(t, []string{"--env", "POSTGRES_INITDB_ARGS", DefaultPostgresImage}, run[0].args[len(run[0].args)-3:])
	assert.Contains(t, run[0].env, "POSTGRES_INITDB_ARGS=--encoding=UTF8 --locale=C")
	assert.Equal(t, []string{"exec", cfg.ContainerName(), "pg_isready", "-p", "5432", "-h", "127.0.0.1", "-U", "test", "-d", "test", "-t", "5"},
		e.docker.callsOf(CmdPgIsReady)[0].args, "inside the container the check is over TCP on port 5432 whatever the host port")
	assert.Equal(t, "export DATABASE_URL='postgres://test:test@127.0.0.1:55432/test?sslmode=disable'\n", e.stdout.String())
}

func TestPostgresUpReusesMatchingContainer(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	cfg.Extensions = []string{"pgcrypto"}
	pgWriteFile(t, cfg.RepoRoot, "init.sql", "CREATE TABLE widgets (id int);\n")
	cfg.InitSQL = []string{"init.sql"}
	fingerprint, err := cfg.fingerprint()
	require.NoError(t, err)
	e.docker.exists, e.docker.running, e.docker.status = true, true, "running"
	e.docker.labels = map[string]string{postgresOwnerLabel: postgresOwnerValue, postgresConfigLabel: fingerprint}

	require.NoError(t, e.ops.up(t.Context(), cfg, true))

	assert.Equal(t, []string{"inspect", CmdPgIsReady, CmdPsql}, e.docker.kinds(), "no new container, and the init SQL does not run twice")
	assert.Equal(t, "SET client_min_messages = warning;\nCREATE EXTENSION IF NOT EXISTS \"pgcrypto\";\n", e.docker.callsOf(CmdPsql)[0].stdin)
	assert.Contains(t, e.stderr.String(), "Reusing running container "+cfg.ContainerName())
	assert.Contains(t, e.stderr.String(), "Skipping MAGE_X_POSTGRES_INIT_SQL")
	assert.Equal(t, pgExportLine, e.stdout.String())
}

func TestPostgresUpRecreatesOutdatedContainer(t *testing.T) {
	tests := []struct {
		name    string
		running bool
		status  string
		config  string
		reason  string
	}{
		{name: "settings changed", running: true, status: "running", config: "0000000000000000", reason: "its settings changed"},
		{name: "stopped", running: false, status: "exited", config: "", reason: "it is not running (exited)"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newPgTestEnv(t)
			cfg := pgTestConfig(t)
			fingerprint, err := cfg.fingerprint()
			require.NoError(t, err)
			if tt.config == "" {
				tt.config = fingerprint
			}
			e.docker.exists, e.docker.running, e.docker.status = true, tt.running, tt.status
			e.docker.labels = map[string]string{postgresOwnerLabel: postgresOwnerValue, postgresConfigLabel: tt.config}

			require.NoError(t, e.ops.up(t.Context(), cfg, true))

			assert.Equal(t, []string{"inspect", "rm", "run", CmdPgIsReady}, e.docker.kinds())
			assert.Equal(t, []string{"rm", "--force", "--volumes", cfg.ContainerName()}, e.docker.callsOf("rm")[0].args)
			assert.Contains(t, e.stderr.String(), "Recreating container "+cfg.ContainerName()+" because "+tt.reason)
			assert.Equal(t, fingerprint, e.docker.labels[postgresConfigLabel])
		})
	}
}

func TestPostgresUpRefusesForeignContainer(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	e.docker.exists, e.docker.running, e.docker.status = true, true, "running"
	e.docker.labels = map[string]string{"com.example.app": "db"}

	err := e.ops.up(t.Context(), cfg, true)

	require.ErrorIs(t, err, errPostgresForeignContainer)
	assert.Contains(t, err.Error(), "docker rm -f "+cfg.ContainerName())
	assert.Equal(t, []string{"inspect"}, e.docker.kinds())
	assert.Empty(t, e.stdout.String())
}

func TestPostgresUpReportsBusyPortAndRemovesCreatedContainer(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	e.docker.fail["run"] = pgResponse{
		stderr: "docker: Error response from daemon: failed to set up container networking: Bind for 127.0.0.1:5432 failed: port is already allocated\n",
		err:    errPgTestExit,
	}

	err := e.ops.up(t.Context(), cfg, true)

	require.ErrorIs(t, err, errPostgresPortInUse)
	assert.Contains(t, err.Error(), "127.0.0.1:5432 is taken")
	assert.Contains(t, err.Error(), EnvPostgresPort)
	assert.Equal(t, []string{"inspect", "run", "rm"}, e.docker.kinds())
	assert.Contains(t, e.stderr.String(), "port is already allocated", "docker run's stderr is streamed")
	assert.Empty(t, e.stdout.String())
}

func TestPostgresUpReportsStoppedDaemon(t *testing.T) {
	e := newPgTestEnv(t)
	e.docker.fail["inspect"] = pgResponse{
		stderr: "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?\n",
		err:    errPgTestExit,
	}

	err := e.ops.up(t.Context(), pgTestConfig(t), true)

	require.ErrorIs(t, err, errPostgresDockerDaemon)
	assert.Contains(t, err.Error(), "start Docker")
	assert.Equal(t, []string{"inspect"}, e.docker.kinds())
}

func TestPostgresUpRemovesContainerWhenNeverReady(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	e.docker.fail[CmdPgIsReady] = pgResponse{stdout: "127.0.0.1:5432 - no response\n", err: errPgTestExit}
	e.docker.fail["logs"] = pgResponse{stderr: "FATAL:  could not create shared memory segment\n"}

	err := e.ops.up(t.Context(), cfg, true)

	require.ErrorIs(t, err, errPostgresNotReady)
	msg := err.Error()
	assert.Contains(t, msg, "127.0.0.1:5432 after 3 checks 1s apart")
	assert.Contains(t, msg, "last docker exec "+cfg.ContainerName()+" pg_isready output: 127.0.0.1:5432 - no response")
	assert.Contains(t, msg, "FATAL:  could not create shared memory segment")
	assert.Contains(t, msg, EnvPostgresHealthRetries)
	assert.Equal(t, []string{"inspect", "run", CmdPgIsReady, CmdPgIsReady, CmdPgIsReady, "logs", "rm"}, e.docker.kinds())
	assert.Equal(t, []time.Duration{time.Second, time.Second}, e.sleeps)
	assert.Equal(t, []string{"logs", "--tail", "20", cfg.ContainerName()}, e.docker.callsOf("logs")[0].args)
	assert.Empty(t, e.stdout.String(), "nothing is exported after a failure")
}

func TestPostgresUpWarnings(t *testing.T) {
	t.Run("image without digest locally", func(t *testing.T) {
		e := newPgTestEnv(t)
		cfg := pgTestConfig(t)
		cfg.Image = "postgres:18"

		require.NoError(t, e.ops.up(t.Context(), cfg, true))
		assert.Contains(t, e.stderr.String(), "warning: [postgres] MAGE_X_POSTGRES_IMAGE=postgres:18 has no @sha256: digest")
		assert.Equal(t, pgExportLine, e.stdout.String(), "warnings stay off stdout")
	})

	t.Run("image without digest in GitHub Actions", func(t *testing.T) {
		e := newPgTestEnv(t)
		e.env[envGitHubActions] = trueValue
		e.env[envGitHubEnv] = filepath.Join(t.TempDir(), "github_env")
		cfg := pgTestConfig(t)
		cfg.Image = "postgres:18"

		require.NoError(t, e.ops.up(t.Context(), cfg, true))
		assert.Contains(t, e.stderr.String(), "::warning title=postgres::MAGE_X_POSTGRES_IMAGE=postgres:18 has no @sha256: digest")
		assert.Empty(t, e.stdout.String())
	})

	t.Run("configured container is ignored", func(t *testing.T) {
		e := newPgTestEnv(t)
		cfg := pgTestConfig(t)
		cfg.Container = "svc123"

		require.NoError(t, e.ops.up(t.Context(), cfg, true))
		assert.Contains(t, e.stderr.String(), "MAGE_X_POSTGRES_CONTAINER is set, but postgres:up ignores it")
		assert.Equal(t, cfg.ContainerName(), e.docker.callsOf(CmdPgIsReady)[0].args[1])
	})
}

func TestPostgresCommandsRequireDocker(t *testing.T) {
	e := newPgTestEnv(t)
	delete(e.paths, CmdDocker)
	cfg := pgTestConfig(t)

	require.ErrorIs(t, e.ops.up(t.Context(), cfg, true), errPostgresDockerMissing)
	require.ErrorIs(t, e.ops.down(t.Context(), cfg), errPostgresDockerMissing)
	require.ErrorIs(t, e.ops.test(t.Context(), cfg, postgresTestOptions{target: "test"}), errPostgresDockerMissing)

	cfg.Container = "svc123"
	err := e.ops.setupStandalone(t.Context(), cfg)
	require.ErrorIs(t, err, errPostgresDockerMissing)
	assert.Contains(t, err.Error(), "MAGE_X_POSTGRES_CONTAINER=svc123")
	assert.Empty(t, e.docker.kinds())
}

func TestPostgresSetupRetriesUntilReady(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	cfg.Container = "svc123"
	cfg.HealthRetries = 5
	cfg.HealthInterval = 250 * time.Millisecond
	attempts := 0
	e.docker.respond = func(call pgCall) (pgResponse, bool) {
		if call.kind() != CmdPgIsReady {
			return pgResponse{}, false
		}
		attempts++
		if attempts < 3 {
			return pgResponse{stdout: "127.0.0.1:5432 - rejecting connections\n", err: errPgTestExit}, true
		}
		return pgResponse{}, false
	}

	require.NoError(t, e.ops.setupStandalone(t.Context(), cfg))

	assert.Equal(t, 3, attempts)
	assert.Equal(t, []time.Duration{250 * time.Millisecond, 250 * time.Millisecond}, e.sleeps)
	assert.Equal(t, []string{CmdPgIsReady, CmdPgIsReady, CmdPgIsReady}, e.docker.kinds(), "a configured container needs no inspect")
	for _, call := range e.docker.calls {
		assert.Equal(t, "svc123", call.args[1])
	}
	assert.Equal(t, pgExportLine, e.stdout.String())
}

func TestPostgresSetupStopsWaitingWhenCanceled(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	cfg.Container = "svc123"
	ctx, cancel := context.WithCancel(t.Context())
	e.docker.respond = func(pgCall) (pgResponse, bool) {
		cancel()
		return pgResponse{err: context.Canceled}, true
	}

	err := e.ops.setupStandalone(ctx, cfg)

	require.ErrorIs(t, err, context.Canceled)
	assert.Len(t, e.docker.kinds(), 1)
	assert.Empty(t, e.sleeps)
}

func TestPostgresSetupUsesHostTools(t *testing.T) {
	e := newPgTestEnv(t)
	e.paths = map[string]string{CmdPgIsReady: "/usr/lib/pg/pg_isready", CmdPsql: "/usr/lib/pg/psql"}
	cfg := pgTestConfig(t)
	cfg.Extensions = []string{"pgcrypto"}

	require.NoError(t, e.ops.setupStandalone(t.Context(), cfg))

	calls := e.docker.calls
	require.Len(t, calls, 2)
	assert.Equal(t, "/usr/lib/pg/pg_isready", calls[0].name)
	assert.Equal(t, []string{"-p", "5432", "-h", "127.0.0.1", "-U", "test", "-d", "test", "-t", "5"}, calls[0].args)
	assert.Equal(t, "/usr/lib/pg/psql", calls[1].name)
	assert.Equal(t, []string{"-X", "--quiet", "-v", "ON_ERROR_STOP=1", "-d", "postgres://test@127.0.0.1:5432/test?sslmode=disable"}, calls[1].args)
	assert.Equal(t, []string{"PGPASSWORD=test", "PGCONNECT_TIMEOUT=10"}, calls[1].env)
	assert.Equal(t, "SET client_min_messages = warning;\nCREATE EXTENSION IF NOT EXISTS \"pgcrypto\";\n", calls[1].stdin)
	assert.Empty(t, e.dials)
	assert.Equal(t, pgExportLine, e.stdout.String())
}

func TestPostgresSetupHostPgIsReadyUsesConfiguredPort(t *testing.T) {
	e := newPgTestEnv(t)
	e.paths = map[string]string{CmdPgIsReady: "/usr/lib/pg/pg_isready"}
	cfg := pgTestConfig(t)
	cfg.Port = 55432
	cfg.HealthTimeout = 2 * time.Second

	require.NoError(t, e.ops.setupStandalone(t.Context(), cfg))

	calls := e.docker.callsOf(CmdPgIsReady)
	require.Len(t, calls, 1)
	assert.Equal(t, []string{"-p", "55432", "-h", "127.0.0.1", "-U", "test", "-d", "test", "-t", "2"}, calls[0].args)
	assert.Equal(t, 4*time.Second, calls[0].timeout)
}

func TestPostgresSetupFallsBackToTCP(t *testing.T) {
	t.Run("ready", func(t *testing.T) {
		e := newPgTestEnv(t)
		e.paths = map[string]string{}

		require.NoError(t, e.ops.setupStandalone(t.Context(), pgTestConfig(t)))

		assert.Equal(t, []string{"127.0.0.1:5432"}, e.dials)
		assert.Empty(t, e.docker.kinds())
		assert.Equal(t, pgExportLine, e.stdout.String())
	})

	t.Run("never ready", func(t *testing.T) {
		e := newPgTestEnv(t)
		e.paths = map[string]string{}
		e.dialErr = errPgTestRefused

		err := e.ops.setupStandalone(t.Context(), pgTestConfig(t))

		require.ErrorIs(t, err, errPostgresNotReady)
		assert.Contains(t, err.Error(), "last TCP connect output: dial tcp 127.0.0.1:5432: connect: connection refused")
		assert.Len(t, e.dials, 3)
		assert.Empty(t, e.stdout.String())
	})
}

func TestPostgresSetupNeedsSQLClientForSQLWork(t *testing.T) {
	e := newPgTestEnv(t)
	e.paths = map[string]string{}
	cfg := pgTestConfig(t)
	cfg.Extensions = []string{"pgcrypto"}

	err := e.ops.setupStandalone(t.Context(), cfg)

	require.ErrorIs(t, err, errPostgresNoSQLClient)
	assert.Contains(t, err.Error(), EnvPostgresContainer)
	assert.Contains(t, err.Error(), "psql is on PATH")
	assert.Empty(t, e.dials, "fails before waiting")
}

func TestPostgresSetupFindsRunningUpContainer(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	cfg.Extensions = []string{"pgcrypto"}
	e.docker.exists, e.docker.running, e.docker.status = true, true, "running"
	e.docker.labels = map[string]string{postgresOwnerLabel: postgresOwnerValue}

	require.NoError(t, e.ops.setupStandalone(t.Context(), cfg))

	assert.Equal(t, []string{"inspect", CmdPgIsReady, CmdPsql}, e.docker.kinds())
	assert.Equal(t, pgPsqlInContainer(cfg.ContainerName(), "test"), e.docker.callsOf(CmdPsql)[0].args)
}

func TestPostgresSetupFallsBackToHostToolsWhenDockerIsUnusable(t *testing.T) {
	e := newPgTestEnv(t)
	e.paths[CmdPgIsReady] = "/usr/lib/pg/pg_isready"
	e.paths[CmdPsql] = "/usr/lib/pg/psql"
	e.docker.fail["inspect"] = pgResponse{stderr: "error during connect: daemon not reachable\n", err: errPgTestExit}
	cfg := pgTestConfig(t)
	cfg.Extensions = []string{"pgcrypto"}

	require.NoError(t, e.ops.setupStandalone(t.Context(), cfg))

	assert.Equal(t, []string{"inspect", CmdPgIsReady, CmdPsql}, e.docker.kinds())
	assert.Equal(t, "/usr/lib/pg/psql", e.docker.callsOf(CmdPsql)[0].name)
	assert.Contains(t, e.stderr.String(), "Not using docker")
}

func TestPostgresSetupExportsToGitHubEnv(t *testing.T) {
	e := newPgTestEnv(t)
	githubEnv := filepath.Join(t.TempDir(), "github_env")
	e.env[envGitHubActions] = trueValue
	e.env[envGitHubEnv] = githubEnv
	cfg := pgTestConfig(t)
	cfg.Container = "svc123"

	require.NoError(t, e.ops.setupStandalone(t.Context(), cfg))

	assert.Empty(t, e.stdout.String(), "GitHub Actions gets the URL through GITHUB_ENV")
	data, err := os.ReadFile(githubEnv) //nolint:gosec // G304: test temp file
	require.NoError(t, err)
	assert.Regexp(t, `^DATABASE_URL<<(MAGEX_EOF_[0-9a-f]{32})\npostgres://test:test@127\.0\.0\.1:5432/test\?sslmode=disable\n(MAGEX_EOF_[0-9a-f]{32})\n$`,
		string(data))
	assert.Contains(t, e.stderr.String(), "Exported DATABASE_URL for later steps through GITHUB_ENV")
}

func TestPostgresSetupReportsFailingSQL(t *testing.T) {
	t.Run("extension", func(t *testing.T) {
		e := newPgTestEnv(t)
		e.docker.fail[CmdPsql] = pgResponse{stderr: "psql:<stdin>:1: ERROR:  extension \"nope\" is not available\n", err: errPgTestExit}
		cfg := pgTestConfig(t)
		cfg.Container = "svc123"
		cfg.Extensions = []string{"nope"}

		err := e.ops.setupStandalone(t.Context(), cfg)

		require.ErrorIs(t, err, errPgTestExit)
		assert.Contains(t, err.Error(), `create extensions: psql: exit status 1: psql:<stdin>:1: ERROR:  extension "nope" is not available`)
		assert.Contains(t, e.stderr.String(), `extension "nope" is not available`, "psql's stderr is streamed too")
		assert.Empty(t, e.stdout.String())
	})

	t.Run("init SQL", func(t *testing.T) {
		e := newPgTestEnv(t)
		e.docker.fail[CmdPsql] = pgResponse{stderr: "psql:<stdin>:2: ERROR:  relation \"a\" already exists\n", err: errPgTestExit}
		cfg := pgTestConfig(t)
		cfg.Container = "svc123"
		pgWriteFile(t, cfg.RepoRoot, "db/init.sql", "SELECT 1;\nCREATE TABLE a (id int);\n")
		cfg.InitSQL = []string{"db/init.sql"}

		err := e.ops.setupStandalone(t.Context(), cfg)

		require.Error(t, err)
		assert.Contains(t, err.Error(), `init SQL db/init.sql: psql: exit status 1: psql:<stdin>:2: ERROR:  relation "a" already exists`)
	})

	t.Run("init SQL removed after loading", func(t *testing.T) {
		e := newPgTestEnv(t)
		cfg := pgTestConfig(t)
		cfg.Container = "svc123"
		cfg.InitSQL = []string{"db/gone.sql"}

		err := e.ops.setupStandalone(t.Context(), cfg)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "init SQL db/gone.sql")
		assert.NotContains(t, e.docker.kinds(), CmdPsql)
	})
}

func TestPostgresDown(t *testing.T) {
	tests := []struct {
		name    string
		exists  bool
		labels  map[string]string
		rm      *pgResponse
		wantErr error
		kinds   []string
		stderr  string
	}{
		{name: "missing container", kinds: []string{"inspect"}, stderr: "nothing to remove"},
		{
			name: "owned container", exists: true, labels: map[string]string{postgresOwnerLabel: postgresOwnerValue},
			kinds: []string{"inspect", "rm"}, stderr: "Removing container",
		},
		{
			name: "removed meanwhile", exists: true, labels: map[string]string{postgresOwnerLabel: postgresOwnerValue},
			rm:    &pgResponse{stderr: "Error response from daemon: No such container: x\n", err: errPgTestExit},
			kinds: []string{"inspect", "rm"},
		},
		{
			name: "rm fails", exists: true, labels: map[string]string{postgresOwnerLabel: postgresOwnerValue},
			rm:      &pgResponse{stderr: "Error response from daemon: removal already in progress\n", err: errPgTestExit},
			wantErr: errPgTestExit, kinds: []string{"inspect", "rm"},
		},
		{name: "foreign container", exists: true, labels: map[string]string{}, wantErr: errPostgresForeignContainer, kinds: []string{"inspect"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newPgTestEnv(t)
			cfg := pgTestConfig(t)
			e.docker.exists, e.docker.running, e.docker.status, e.docker.labels = tt.exists, tt.exists, "running", tt.labels
			if tt.rm != nil {
				e.docker.fail["rm"] = *tt.rm
			}

			err := e.ops.down(t.Context(), cfg)

			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tt.kinds, e.docker.kinds())
			if slices.Contains(tt.kinds, "rm") {
				assert.Equal(t, []string{"rm", "--force", "--volumes", cfg.ContainerName()}, e.docker.callsOf("rm")[0].args)
			}
			assert.Contains(t, e.stderr.String(), tt.stderr)
		})
	}
}

func TestPostgresInspectRejectsUnexpectedOutput(t *testing.T) {
	for _, out := range []string{"not json", "[]", "[{},{}]"} {
		t.Run(out, func(t *testing.T) {
			e := newPgTestEnv(t)
			e.docker.fail["inspect"] = pgResponse{stdout: out}

			err := e.ops.down(t.Context(), pgTestConfig(t))

			require.ErrorIs(t, err, errPostgresInspect)
			assert.Equal(t, []string{"inspect"}, e.docker.kinds())
		})
	}
}

func TestPostgresDockerErrorWithoutStderr(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	e.docker.exists, e.docker.running, e.docker.status = true, true, "running"
	e.docker.labels = map[string]string{postgresOwnerLabel: postgresOwnerValue}
	e.docker.fail["rm"] = pgResponse{err: errPgTestExit}

	err := e.ops.down(t.Context(), cfg)

	require.ErrorIs(t, err, errPgTestExit)
	assert.Equal(t, "docker rm "+cfg.ContainerName()+" failed: exit status 1", err.Error())
}

func TestPostgresSetupReportsExportFailure(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	cfg.Container = "svc123"
	cfg.URLEnv = "PATH"

	err := e.ops.setupStandalone(t.Context(), cfg)

	require.ErrorIs(t, err, errExportNameReserved)
	assert.Contains(t, err.Error(), "export PATH")
	assert.Empty(t, e.stdout.String())
}

func TestPostgresTestRunsTargetWithURLThenRemovesContainer(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)

	err := e.ops.test(t.Context(), cfg, postgresTestOptions{target: "test:race", args: []string{"-v"}})

	require.NoError(t, err)
	assert.Equal(t, []string{"inspect", "run", CmdPgIsReady, "magex", "inspect", "rm"}, e.docker.kinds())
	child := e.docker.callsOf("magex")[0]
	assert.Equal(t, "/opt/bin/magex", child.name)
	assert.Equal(t, []string{"test:race", "-v"}, child.args)
	assert.Equal(t, []string{"DATABASE_URL=postgres://test:test@127.0.0.1:5432/test?sslmode=disable"}, child.env)
	assert.Zero(t, child.timeout, "the test target has no timeout of its own")
	assert.False(t, e.docker.exists)
	assert.Empty(t, e.stdout.String(), "postgres:test passes the URL to the tests instead of exporting it")
}

func TestPostgresTestRemovesContainerWhenTestsFail(t *testing.T) {
	e := newPgTestEnv(t)
	e.docker.fail["magex"] = pgResponse{err: errPgTestExit}

	err := e.ops.test(t.Context(), pgTestConfig(t), postgresTestOptions{target: "test"})

	require.ErrorIs(t, err, errPgTestExit)
	assert.Contains(t, err.Error(), "postgres:test: magex test failed")
	assert.Equal(t, []string{"inspect", "run", CmdPgIsReady, "magex", "inspect", "rm"}, e.docker.kinds())
	assert.False(t, e.docker.exists)
}

func TestPostgresTestRemovesContainerWhenCanceled(t *testing.T) {
	e := newPgTestEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	e.docker.respond = func(call pgCall) (pgResponse, bool) {
		if call.kind() != "magex" {
			return pgResponse{}, false
		}
		cancel()
		return pgResponse{err: context.Canceled}, true
	}

	err := e.ops.test(ctx, pgTestConfig(t), postgresTestOptions{target: "test"})

	require.ErrorIs(t, err, context.Canceled)
	rm := e.docker.callsOf("rm")
	require.Len(t, rm, 1)
	require.NoError(t, rm[0].ctxErr, "cleanup runs on a context the cancel does not reach")
	assert.False(t, e.docker.exists)
}

func TestPostgresTestRemovesContainerWhenUpFails(t *testing.T) {
	e := newPgTestEnv(t)
	e.docker.fail[CmdPgIsReady] = pgResponse{stdout: "no response\n", err: errPgTestExit}

	err := e.ops.test(t.Context(), pgTestConfig(t), postgresTestOptions{target: "test"})

	require.ErrorIs(t, err, errPostgresNotReady)
	assert.NotContains(t, e.docker.kinds(), "magex")
	assert.False(t, e.docker.exists)
	assert.Equal(t, "inspect", e.docker.kinds()[len(e.docker.kinds())-1], "down still checks for a container")
}

func TestPostgresTestKeepLeavesContainerRunning(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)

	require.NoError(t, e.ops.test(t.Context(), cfg, postgresTestOptions{target: "test", keep: true}))

	assert.Equal(t, []string{"inspect", "run", CmdPgIsReady, "magex"}, e.docker.kinds())
	assert.True(t, e.docker.exists)
	assert.Contains(t, e.stderr.String(), "Leaving container "+cfg.ContainerName()+" running (keep=true)")
}

func TestPostgresTestReportsMissingExecutable(t *testing.T) {
	e := newPgTestEnv(t)
	e.ops.executable = func() (string, error) { return "", errPgTestNotFound }

	err := e.ops.test(t.Context(), pgTestConfig(t), postgresTestOptions{target: "test"})

	require.ErrorIs(t, err, errPgTestNotFound)
	assert.Empty(t, e.docker.kinds(), "nothing starts without the executable")
}

func TestPostgresExecSQLStreamsScriptThroughStdin(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	cfg.Container = "svc123"
	script := "CREATE TABLE \"weird; name\" (id int);\nINSERT INTO \"weird; name\" VALUES (1);\n"

	require.NoError(t, e.ops.execSQLAuto(t.Context(), cfg, "scratch_1", strings.NewReader(script)))
	require.NoError(t, e.ops.execSQLAuto(t.Context(), cfg, "", strings.NewReader("SELECT 1;")))

	calls := e.docker.callsOf(CmdPsql)
	require.Len(t, calls, 2)
	assert.Equal(t, pgPsqlInContainer("svc123", "scratch_1"), calls[0].args)
	assert.Equal(t, script, calls[0].stdin)
	assert.Equal(t, pgPsqlInContainer("svc123", "test"), calls[1].args, "an empty database name means the configured one")
}

func TestPostgresExecSQLNeedsClient(t *testing.T) {
	e := newPgTestEnv(t)
	e.paths = map[string]string{}

	err := e.ops.execSQLAuto(t.Context(), pgTestConfig(t), "", strings.NewReader("SELECT 1;"))

	require.ErrorIs(t, err, errPostgresNoSQLClient)
	assert.Contains(t, err.Error(), "magex postgres:up")
}

func TestPostgresCreateAndDropDatabase(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	cfg.Container = "svc123"

	require.NoError(t, e.ops.createDatabase(t.Context(), cfg, "migrate_check"))
	require.NoError(t, e.ops.dropDatabase(t.Context(), cfg, "migrate_check"))

	calls := e.docker.callsOf(CmdPsql)
	require.Len(t, calls, 2)
	assert.Equal(t, pgPsqlInContainer("svc123", "test"), calls[0].args, "connects to the configured database")
	assert.Equal(t, "CREATE DATABASE \"migrate_check\";\n", calls[0].stdin)
	assert.Equal(t, "DROP DATABASE IF EXISTS \"migrate_check\" WITH (FORCE);\n", calls[1].stdin)

	e.docker.fail[CmdPsql] = pgResponse{stderr: "ERROR:  database \"migrate_check\" already exists\n", err: errPgTestExit}
	err := e.ops.createDatabase(t.Context(), cfg, "migrate_check")
	require.ErrorIs(t, err, errPgTestExit)
	assert.Contains(t, err.Error(), `create database migrate_check: psql: exit status 1: ERROR:  database "migrate_check" already exists`)
}
