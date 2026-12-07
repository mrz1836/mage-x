package mage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

const (
	// pgExportLine is the stdout of a successful local export with the test config.
	pgExportLine = "export DATABASE_URL='postgres://test:test@127.0.0.1:5432/test?sslmode=disable'\n"

	// pgTestURL is the URL of the test config.
	pgTestURL = "postgres://test:test@127.0.0.1:5432/test?sslmode=disable" //nolint:gosec // G101: the fixed test credential, not a secret

	// pgTestContainerID is the id the fake docker gives a created container.
	pgTestContainerID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

// pgCall records one command the fake runner received.
type pgCall struct {
	name    string
	args    []string
	env     []string
	stdin   string
	timeout time.Duration
	ctxErr  error
}

// kind names a call for assertions: inspect, image, pull, create, start, rm,
// logs, pg_isready, psql, or the base name of any other command (magex for the
// test child).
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

// pgFakeDocker simulates docker (one container and one image), psql,
// pg_isready, and the magex test child. fail overrides the simulation by call
// kind; respond, when set, is consulted first and falls through when it
// returns false. respond runs with the fake locked and may change its state.
type pgFakeDocker struct {
	t            *testing.T
	mu           sync.Mutex
	calls        []pgCall
	exists       bool
	id           string
	running      bool
	paused       bool
	status       string
	labels       map[string]string
	containerEnv []string
	imageMissing bool
	volumes      string
	fail         map[string]pgResponse
	respond      func(call pgCall) (pgResponse, bool)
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

// simulate answers a call and updates the state.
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
	case "image":
		if d.imageMissing {
			return pgResponse{stderr: "Error response from daemon: No such image: " + call.args[len(call.args)-1] + "\n", err: errPgTestExit}
		}
		return pgResponse{stdout: d.volumes + "\n"}
	case "pull":
		d.imageMissing = false
		return pgResponse{stdout: "18.7: Pulling from library/postgres\nStatus: Downloaded newer image\n"}
	case "create":
		d.exists, d.id, d.running, d.paused, d.status = true, pgTestContainerID, false, false, "created"
		d.labels = pgRunLabels(call.args)
		// The name-only --env flags copy these from the docker CLI environment.
		d.containerEnv = append([]string{"PATH=/usr/local/bin:/usr/bin"}, call.env...)
		return pgResponse{stdout: pgTestContainerID + "\n"}
	case "start":
		d.running, d.status = true, "running"
	case "rm":
		d.exists, d.id, d.running, d.paused, d.labels = false, "", false, false, nil
	case CmdPgIsReady:
		return pgResponse{stdout: "127.0.0.1:5432 - accepting connections\n"}
	}
	return pgResponse{}
}

// inspectResponse renders docker container inspect output for the container.
func (d *pgFakeDocker) inspectResponse() pgResponse {
	out, err := json.Marshal([]map[string]any{{
		"Id":     d.id,
		"State":  map[string]any{"Status": d.status, "Running": d.running, "Paused": d.paused},
		"Config": map[string]any{"Labels": d.labels, "Env": d.containerEnv},
	}})
	require.NoError(d.t, err)
	return pgResponse{stdout: string(out) + "\n"}
}

// setContainer makes the fake hold an existing container.
func (d *pgFakeDocker) setContainer(running bool, status string, labels map[string]string) {
	d.exists, d.id, d.running, d.status, d.labels = true, pgTestContainerID, running, status, labels
	d.containerEnv = []string{"PATH=/usr/local/bin:/usr/bin", "POSTGRES_USER=test", "POSTGRES_PASSWORD=" + DefaultPostgresPassword}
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

// pgRunLabels collects the --label pairs of docker create arguments.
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

// pgOwnedLabels returns the labels of a magex container created with fingerprint.
func pgOwnedLabels(fingerprint string) map[string]string {
	return map[string]string{postgresOwnerLabel: postgresOwnerValue, postgresConfigLabel: fingerprint}
}

// pgTestEnv is a postgresOps wired to fakes.
type pgTestEnv struct {
	ops      *postgresOps
	docker   *pgFakeDocker
	stdout   *bytes.Buffer
	stderr   *bytes.Buffer
	env      map[string]string
	paths    map[string]string
	loaded   map[string]string
	sleeps   []time.Duration
	probes   []string
	probeErr error

	// locks records lock events as "lock <file>@<calls so far>" and
	// "unlock <file>@<calls so far>"; lockBusy makes the fake report a holder
	// before granting the lock, and lockErr makes it fail.
	locks    []string
	lockBusy bool
	lockErr  error
}

// pgFakeUnlocker records the release of a fake lock.
type pgFakeUnlocker struct {
	e    *pgTestEnv
	file string
}

// Unlock implements unlocker.
func (u pgFakeUnlocker) Unlock() error {
	u.e.locks = append(u.e.locks, fmt.Sprintf("unlock %s@%d", u.file, len(u.e.docker.kinds())))
	return nil
}

// lock implements postgresOps.lock.
func (e *pgTestEnv) lock(_ context.Context, path string, timeout time.Duration, onWait func(holder string)) (unlocker, error) {
	if timeout != postgresLockTimeout {
		return nil, fmt.Errorf("%w: unexpected lock timeout %s", errPgTestExit, timeout)
	}
	if e.lockBusy {
		onWait("pid 4242 since 2026-12-06T20:30:00Z")
	}
	if e.lockErr != nil {
		return nil, e.lockErr
	}
	file := filepath.Base(path)
	e.locks = append(e.locks, fmt.Sprintf("lock %s@%d", file, len(e.docker.kinds())))
	return pgFakeUnlocker{e: e, file: file}, nil
}

// newPgTestEnv returns fakes with docker on PATH and nothing else.
func newPgTestEnv(t *testing.T) *pgTestEnv {
	t.Helper()
	e := &pgTestEnv{
		docker: &pgFakeDocker{t: t, fail: map[string]pgResponse{}, volumes: `{"/var/lib/postgresql":{}}`},
		stdout: &bytes.Buffer{},
		stderr: &bytes.Buffer{},
		env:    map[string]string{},
		paths:  map[string]string{CmdDocker: "/usr/bin/docker"},
		loaded: map[string]string{},
	}
	e.ops = &postgresOps{
		run: e.docker.run,
		lookPath: func(file string) (string, error) {
			if path, ok := e.paths[file]; ok {
				return path, nil
			}
			return "", errPgTestNotFound
		},
		probe: func(_ context.Context, address string, _ time.Duration) error {
			e.probes = append(e.probes, address)
			return e.probeErr
		},
		sleep: func(_ context.Context, d time.Duration) error {
			e.sleeps = append(e.sleeps, d)
			return nil
		},
		magex:  func() (string, error) { return "/opt/bin/magex", nil },
		getenv: func(name string) string { return e.env[name] },
		random: bytes.NewReader(bytes.Repeat([]byte{0xab}, 64)),
		lock:   e.lock,
		loadedFrom: func(name string) (string, bool) {
			file, ok := e.loaded[name]
			return file, ok
		},
		stateDir: filepath.Join(t.TempDir(), "locks"),
		stdout:   e.stdout,
		stderr:   e.stderr,
	}
	return e
}

// markSetupFinished records, like a completed postgres:up, that the fake
// container finished its setup.
func (e *pgTestEnv) markSetupFinished(t *testing.T, cfg PostgresConfig) {
	t.Helper()
	require.NoError(t, os.MkdirAll(e.ops.stateDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(e.ops.stateDir, cfg.ContainerName()+".ready"), []byte(pgTestContainerID+"\n"), 0o600))
}

// setupMarker returns the recorded setup marker, or "" when there is none.
func (e *pgTestEnv) setupMarker(cfg PostgresConfig) string {
	data, err := os.ReadFile(filepath.Join(e.ops.stateDir, cfg.ContainerName()+".ready"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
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

// pgFingerprint returns cfg's fingerprint.
func pgFingerprint(t *testing.T, cfg PostgresConfig) string {
	t.Helper()
	fingerprint, err := cfg.fingerprint()
	require.NoError(t, err)
	return fingerprint
}

// pgPsqlInContainer is the psql argv for running SQL in container against db.
func pgPsqlInContainer(container, db string) []string {
	return []string{
		"exec", "--interactive", "--env", "PGPASSWORD", container,
		"psql", "-X", "--quiet", "-v", "ON_ERROR_STOP=1", "-U", "test", "-d", db,
	}
}

func TestPostgresUpCreatesLoopbackTmpfsContainer(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	cfg.Extensions = []string{"pgcrypto", "uuid-ossp"}
	pgWriteFile(t, cfg.RepoRoot, "db/init.sql", "CREATE TABLE widgets (id int);\n")
	cfg.InitSQL = []string{"db/init.sql"}
	name := cfg.ContainerName()
	fingerprint := pgFingerprint(t, cfg)

	result, err := e.ops.up(t.Context(), cfg, true)

	require.NoError(t, err)
	assert.Equal(t, postgresUpResult{created: true, id: pgTestContainerID}, result)
	assert.Equal(t, []string{"inspect", "image", "create", "start", CmdPgIsReady, CmdPsql, CmdPsql, "inspect"}, e.docker.kinds())
	assert.Equal(t, []string{"lock " + name + ".lock@0", "unlock " + name + ".lock@8"}, e.locks,
		"the lock covers every step from the first inspect to the final check")
	calls := e.docker.calls

	assert.Equal(t, []string{"container", "inspect", name}, calls[0].args)
	assert.Equal(t, []string{"container", "inspect", name}, calls[7].args, "the name still points at this run's container")
	assert.Equal(t, []string{"image", "inspect", "--format", "{{json .Config.Volumes}}", DefaultPostgresImage}, calls[1].args)

	create := calls[2]
	assert.Equal(t, []string{
		"create", "--name", name,
		"--label", "magex.owner=magex",
		"--label", "magex.postgres.config=" + fingerprint,
		"--publish", "127.0.0.1:5432:5432",
		"--tmpfs", "/var/lib/postgresql",
		"--env", "POSTGRES_DB", "--env", "POSTGRES_USER", "--env", "POSTGRES_PASSWORD",
		DefaultPostgresImage,
	}, create.args)
	assert.Equal(t, []string{"POSTGRES_DB=test", "POSTGRES_USER=test", "POSTGRES_PASSWORD=test"}, create.env)
	assert.Zero(t, create.timeout, "docker create keeps docker's long default timeout")
	assert.Equal(t, []string{"start", pgTestContainerID}, calls[3].args, "the container is started by id")

	ready := calls[4]
	assert.Equal(t, []string{"exec", pgTestContainerID, "pg_isready", "-p", "5432", "-h", "127.0.0.1", "-U", "test", "-d", "test", "-t", "5"}, ready.args,
		"after docker create every step addresses the container by id")
	assert.Equal(t, 7*time.Second, ready.timeout)
	assert.Equal(t, []string{"127.0.0.1:5432"}, e.probes, "the published port is probed from this machine")

	extensions := calls[5]
	assert.Equal(t, pgPsqlInContainer(pgTestContainerID, "test"), extensions.args)
	assert.Equal(t, []string{"PGPASSWORD=test"}, extensions.env)
	assert.Equal(t, "SET client_min_messages = warning;\nCREATE EXTENSION IF NOT EXISTS \"pgcrypto\";\nCREATE EXTENSION IF NOT EXISTS \"uuid-ossp\";\n", extensions.stdin)

	initSQL := calls[6]
	assert.Equal(t, pgPsqlInContainer(pgTestContainerID, "test"), initSQL.args)
	assert.Equal(t, "CREATE TABLE widgets (id int);\n", initSQL.stdin)

	for _, call := range calls {
		argv := strings.Join(call.args, " ")
		assert.NotContains(t, argv, "PASSWORD=", "credentials stay out of argv")
		assert.NotContains(t, argv, "CREATE", "SQL goes through stdin")
	}
	assert.Equal(t, pgExportLine, e.stdout.String(), "stdout holds only the export line")
	assert.Contains(t, e.stderr.String(), "postgres: Starting container "+name)
	assert.NotContains(t, e.stderr.String(), "warning", "the default image is pinned by digest")
}

func TestPostgresUpMountsTmpfsOnEveryImageVolume(t *testing.T) {
	tests := []struct {
		name    string
		volumes string
		want    []string
	}{
		{name: "postgres 18", volumes: `{"/var/lib/postgresql":{}}`, want: []string{"/var/lib/postgresql"}},
		{name: "postgres 17 and older", volumes: `{"/var/lib/postgresql/data":{}}`, want: []string{"/var/lib/postgresql", "/var/lib/postgresql/data"}},
		{name: "several volumes", volumes: `{"/srv/b":{},"/srv/a":{}}`, want: []string{"/srv/a", "/srv/b", "/var/lib/postgresql"}},
		{name: "no volumes", volumes: "null", want: []string{"/var/lib/postgresql"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newPgTestEnv(t)
			e.docker.volumes = tt.volumes

			_, err := e.ops.up(t.Context(), pgTestConfig(t), true)

			require.NoError(t, err)
			args := e.docker.callsOf("create")[0].args
			var tmpfs []string
			for i := 0; i+1 < len(args); i++ {
				if args[i] == "--tmpfs" {
					tmpfs = append(tmpfs, args[i+1])
				}
			}
			assert.Equal(t, tt.want, tmpfs)
		})
	}
}

func TestPostgresUpRejectsVolumeThatCannotHoldTmpfs(t *testing.T) {
	e := newPgTestEnv(t)
	e.docker.volumes = `{"/data:rw":{}}`

	_, err := e.ops.up(t.Context(), pgTestConfig(t), true)

	require.ErrorIs(t, err, errPostgresInspect)
	assert.Contains(t, err.Error(), `"/data:rw"`)
	assert.NotContains(t, e.docker.kinds(), "create")
}

func TestPostgresUpPullsMissingImageWithProgressOnStderr(t *testing.T) {
	e := newPgTestEnv(t)
	e.docker.imageMissing = true

	_, err := e.ops.up(t.Context(), pgTestConfig(t), true)

	require.NoError(t, err)
	assert.Equal(t, []string{"inspect", "image", "pull", "image", "create", "start", CmdPgIsReady, "inspect"}, e.docker.kinds())
	assert.Equal(t, []string{"pull", DefaultPostgresImage}, e.docker.callsOf("pull")[0].args)
	assert.Contains(t, e.stderr.String(), "Pulling from library/postgres")
	assert.Equal(t, pgExportLine, e.stdout.String(), "pull progress stays off stdout")
}

func TestPostgresUpPassesInitDBArgsAndCustomPort(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	cfg.Port = 55432
	cfg.InitDBArgs = "--encoding=UTF8 --locale=C"

	_, err := e.ops.up(t.Context(), cfg, true)

	require.NoError(t, err)
	create := e.docker.callsOf("create")[0]
	assert.Contains(t, strings.Join(create.args, " "), "--publish 127.0.0.1:55432:5432")
	assert.Equal(t, []string{"--env", "POSTGRES_INITDB_ARGS", DefaultPostgresImage}, create.args[len(create.args)-3:])
	assert.Contains(t, create.env, "POSTGRES_INITDB_ARGS=--encoding=UTF8 --locale=C")
	assert.Equal(t, []string{"exec", pgTestContainerID, "pg_isready", "-p", "5432", "-h", "127.0.0.1", "-U", "test", "-d", "test", "-t", "5"},
		e.docker.callsOf(CmdPgIsReady)[0].args, "inside the container the check is over TCP on port 5432 whatever the host port")
	assert.Equal(t, []string{"127.0.0.1:55432"}, e.probes, "the host probe uses the published port")
	assert.Equal(t, "export DATABASE_URL='postgres://test:test@127.0.0.1:55432/test?sslmode=disable'\n", e.stdout.String())
}

func TestPostgresUpReusesMatchingContainer(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	cfg.Extensions = []string{"pgcrypto"}
	pgWriteFile(t, cfg.RepoRoot, "init.sql", "CREATE TABLE widgets (id int);\n")
	cfg.InitSQL = []string{"init.sql"}
	e.docker.setContainer(true, "running", pgOwnedLabels(pgFingerprint(t, cfg)))
	e.markSetupFinished(t, cfg)

	result, err := e.ops.up(t.Context(), cfg, true)

	require.NoError(t, err)
	assert.Equal(t, postgresUpResult{id: pgTestContainerID}, result)
	assert.Equal(t, []string{"inspect", CmdPgIsReady, CmdPsql, "inspect"}, e.docker.kinds(), "no new container, and the init SQL does not run twice")
	assert.Equal(t, []string{"lock " + cfg.ContainerName() + ".lock@0", "unlock " + cfg.ContainerName() + ".lock@4"}, e.locks)
	assert.Equal(t, pgPsqlInContainer(pgTestContainerID, "test"), e.docker.callsOf(CmdPsql)[0].args, "the reused container is addressed by id")
	assert.Equal(t, "SET client_min_messages = warning;\nCREATE EXTENSION IF NOT EXISTS \"pgcrypto\";\n", e.docker.callsOf(CmdPsql)[0].stdin)
	assert.Contains(t, e.stderr.String(), "Reusing running container "+cfg.ContainerName())
	assert.Contains(t, e.stderr.String(), "Skipping MAGE_X_POSTGRES_INIT_SQL")
	assert.Equal(t, pgExportLine, e.stdout.String())
}

func TestPostgresUpRecreatesOutdatedContainer(t *testing.T) {
	tests := []struct {
		name    string
		running bool
		paused  bool
		status  string
		config  string
		reason  string
	}{
		{name: "settings changed", running: true, status: "running", config: "0000000000000000", reason: "its settings changed"},
		{name: "stopped", running: false, status: "exited", reason: "it is not running (exited)"},
		{name: "created by a run that crashed", running: false, status: "created", reason: "it is not running (created)"},
		{name: "dead", running: false, status: "dead", reason: "it is not running (dead)"},
		{name: "paused", running: true, paused: true, status: "paused", reason: "it is paused"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newPgTestEnv(t)
			cfg := pgTestConfig(t)
			fingerprint := pgFingerprint(t, cfg)
			if tt.config == "" {
				tt.config = fingerprint
			}
			e.docker.setContainer(tt.running, tt.status, pgOwnedLabels(tt.config))
			e.docker.paused = tt.paused

			result, err := e.ops.up(t.Context(), cfg, true)

			require.NoError(t, err)
			assert.True(t, result.created)
			assert.Equal(t, []string{"inspect", "rm", "image", "create", "start", CmdPgIsReady, "inspect"}, e.docker.kinds())
			assert.Equal(t, []string{"lock " + cfg.ContainerName() + ".lock@0", "unlock " + cfg.ContainerName() + ".lock@7"}, e.locks)
			assert.Equal(t, []string{"rm", "--force", "--volumes", pgTestContainerID}, e.docker.callsOf("rm")[0].args, "removed by id")
			assert.Contains(t, e.stderr.String(), "Recreating container "+cfg.ContainerName()+" because "+tt.reason)
			assert.Equal(t, fingerprint, e.docker.labels[postgresConfigLabel])
		})
	}
}

func TestPostgresUpRecreatesContainerWhosePasswordChanged(t *testing.T) {
	tests := []struct {
		name string
		env  []string
	}{
		{name: "other password", env: []string{"POSTGRES_USER=test", "POSTGRES_PASSWORD=0ld-p4ss"}},
		{name: "no password", env: []string{"POSTGRES_USER=test"}},
		{name: "password with a different case", env: []string{"POSTGRES_PASSWORD=TEST"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newPgTestEnv(t)
			cfg := pgTestConfig(t)
			// Everything else matches, including the finished-setup record.
			e.docker.setContainer(true, "running", pgOwnedLabels(pgFingerprint(t, cfg)))
			e.docker.containerEnv = tt.env
			e.markSetupFinished(t, cfg)

			result, err := e.ops.up(t.Context(), cfg, true)

			require.NoError(t, err)
			assert.True(t, result.created)
			assert.Equal(t, []string{"inspect", "rm", "image", "create", "start", CmdPgIsReady, "inspect"}, e.docker.kinds())
			assert.Contains(t, e.stderr.String(), "because its settings changed")
			assert.NotContains(t, e.stderr.String(), "0ld-p4ss", "the password never appears in output")
			assert.Contains(t, e.docker.containerEnv, "POSTGRES_PASSWORD=test", "the new container has the configured password")
		})
	}
}

func TestPostgresUpReusesContainerWithTheSamePassword(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	cfg.Password = "s3cret-but-fixed"
	e.docker.setContainer(true, "running", pgOwnedLabels(pgFingerprint(t, cfg)))
	e.docker.containerEnv = []string{"PATH=/usr/bin", "POSTGRES_PASSWORD=s3cret-but-fixed"}
	e.markSetupFinished(t, cfg)

	result, err := e.ops.up(t.Context(), cfg, true)

	require.NoError(t, err)
	assert.False(t, result.created)
	assert.Equal(t, []string{"inspect", CmdPgIsReady, "inspect"}, e.docker.kinds())
	for _, call := range e.docker.calls {
		assert.NotContains(t, strings.Join(call.args, " "), "s3cret-but-fixed", "the password never appears in argv")
	}
	assert.NotContains(t, e.stderr.String(), "s3cret-but-fixed")
}

func TestPostgresUpRefusesForeignContainer(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	e.docker.setContainer(true, "running", map[string]string{"com.example.app": "db"})

	_, err := e.ops.up(t.Context(), cfg, true)

	require.ErrorIs(t, err, errPostgresForeignContainer)
	assert.Contains(t, err.Error(), "docker rm -f "+cfg.ContainerName())
	assert.Equal(t, []string{"inspect"}, e.docker.kinds())
	assert.Empty(t, e.stdout.String())
}

func TestPostgresUpRecordsFinishedSetupOnlyOnSuccess(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)

	_, err := e.ops.up(t.Context(), cfg, true)
	require.NoError(t, err)
	assert.Equal(t, pgTestContainerID, e.setupMarker(cfg), "a finished setup is recorded with the container id")

	failing := newPgTestEnv(t)
	failing.docker.fail[CmdPgIsReady] = pgResponse{stdout: "no response\n", err: errPgTestExit}
	_, err = failing.ops.up(t.Context(), cfg, true)
	require.ErrorIs(t, err, errPostgresNotReady)
	assert.Empty(t, failing.setupMarker(cfg), "a failed setup records nothing")
}

func TestPostgresUpRecreatesContainerWhoseSetupNeverFinished(t *testing.T) {
	for _, marker := range []string{"", "a-container-id-from-an-earlier-run"} {
		e := newPgTestEnv(t)
		cfg := pgTestConfig(t)
		pgWriteFile(t, cfg.RepoRoot, "init.sql", "CREATE TABLE seeded (id int);\n")
		cfg.InitSQL = []string{"init.sql"}
		// A run created and started the container, then was killed during its
		// init SQL: the container runs with matching settings, unfinished.
		e.docker.setContainer(true, "running", pgOwnedLabels(pgFingerprint(t, cfg)))
		if marker != "" {
			require.NoError(t, os.MkdirAll(e.ops.stateDir, 0o750))
			require.NoError(t, os.WriteFile(filepath.Join(e.ops.stateDir, cfg.ContainerName()+".ready"), []byte(marker), 0o600))
		}

		result, err := e.ops.up(t.Context(), cfg, true)

		require.NoError(t, err)
		assert.True(t, result.created)
		assert.Equal(t, []string{"inspect", "rm", "image", "create", "start", CmdPgIsReady, CmdPsql, "inspect"}, e.docker.kinds())
		assert.Contains(t, e.stderr.String(), "because its setup never finished")
		assert.Equal(t, "CREATE TABLE seeded (id int);\n", e.docker.callsOf(CmdPsql)[0].stdin, "the init SQL runs on the new container")
		assert.Equal(t, pgTestContainerID, e.setupMarker(cfg))
	}
}

func TestPostgresUpWarnsWhenItCannotRecordFinishedSetup(t *testing.T) {
	e := newPgTestEnv(t)
	blocker := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(blocker, nil, 0o600))
	e.ops.stateDir = filepath.Join(blocker, "locks")

	_, err := e.ops.up(t.Context(), pgTestConfig(t), true)

	require.NoError(t, err, "the container is usable; only its reuse is lost")
	assert.Contains(t, e.stderr.String(), "the next postgres:up will recreate it")
	assert.Equal(t, pgExportLine, e.stdout.String())
}

func TestPostgresUpWaitsForAnotherRunHoldingTheLock(t *testing.T) {
	e := newPgTestEnv(t)
	e.lockBusy = true
	cfg := pgTestConfig(t)

	_, err := e.ops.up(t.Context(), cfg, true)

	require.NoError(t, err)
	assert.Contains(t, e.stderr.String(),
		"postgres: Waiting for another magex run (pid 4242 since 2026-12-06T20:30:00Z) to finish setting up "+cfg.ContainerName())
	assert.Equal(t, pgExportLine, e.stdout.String())
}

func TestPostgresUpReportsLockFailure(t *testing.T) {
	e := newPgTestEnv(t)
	e.lockErr = errFileLockTimeout

	_, err := e.ops.up(t.Context(), pgTestConfig(t), true)

	require.ErrorIs(t, err, errFileLockTimeout)
	assert.Contains(t, err.Error(), "lock container magex-pg-")
	assert.Empty(t, e.docker.kinds(), "nothing runs without the lock")
	assert.Empty(t, e.stdout.String())
}

func TestPostgresUpReportsNameConflictUnderTheLock(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	e.docker.respond = func(call pgCall) (pgResponse, bool) {
		if call.kind() != "create" {
			return pgResponse{}, false
		}
		// Something that ignores magex's lock created the container.
		e.docker.setContainer(true, "running", pgOwnedLabels(pgFingerprint(t, cfg)))
		return pgResponse{stderr: "Error response from daemon: Conflict. The container name is already in use by container \"x\".\n", err: errPgTestExit}, true
	}

	_, err := e.ops.up(t.Context(), cfg, true)

	require.ErrorIs(t, err, errPostgresNameConflict)
	assert.Contains(t, err.Error(), "run magex postgres:down and try again")
	assert.Equal(t, []string{"inspect", "image", "create"}, e.docker.kinds(), "the other container is never removed")
	assert.Equal(t, []string{"lock " + cfg.ContainerName() + ".lock@0", "unlock " + cfg.ContainerName() + ".lock@3"}, e.locks,
		"the lock is released on failure")
}

func TestPostgresUpFailsWhenItsContainerIsReplaced(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	const otherID = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	inspections := 0
	e.docker.respond = func(call pgCall) (pgResponse, bool) {
		if call.kind() == "inspect" {
			inspections++
			if inspections == 2 {
				// Something that ignores magex's lock replaced the container.
				e.docker.id = otherID
			}
		}
		return pgResponse{}, false
	}

	_, err := e.ops.up(t.Context(), cfg, true)

	require.ErrorIs(t, err, errPostgresContainerReplaced)
	assert.Contains(t, err.Error(), "no longer names container "+pgTestContainerID[:12])
	assert.Equal(t, []string{"inspect", "image", "create", "start", CmdPgIsReady, "inspect", "rm"}, e.docker.kinds())
	assert.Equal(t, []string{"rm", "--force", "--volumes", pgTestContainerID}, e.docker.callsOf("rm")[0].args, "only this run's container is removed")
	assert.Empty(t, e.stdout.String(), "nothing is exported")
}

func TestPostgresUpRemovesContainerWhoseIDIsUnreadable(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	e.docker.fail["create"] = pgResponse{stdout: "WARNING: the image's platform does not match\n"}

	_, err := e.ops.up(t.Context(), cfg, true)

	require.ErrorIs(t, err, errPostgresInspect)
	assert.Contains(t, err.Error(), "instead of a container id")
	assert.Equal(t, []string{"inspect", "image", "create", "rm"}, e.docker.kinds())
	assert.Equal(t, []string{"rm", "--force", "--volumes", cfg.ContainerName()}, e.docker.callsOf("rm")[0].args,
		"under the lock the name is this run's, so it is removed by name")
}

func TestPostgresUpReportsBusyPortAndRemovesCreatedContainerByID(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	e.docker.fail["start"] = pgResponse{
		stderr: "Error response from daemon: failed to set up container networking: Bind for 127.0.0.1:5432 failed: port is already allocated\n",
		err:    errPgTestExit,
	}

	_, err := e.ops.up(t.Context(), cfg, true)

	require.ErrorIs(t, err, errPostgresPortInUse)
	assert.Contains(t, err.Error(), "127.0.0.1:5432 is taken")
	assert.Contains(t, err.Error(), EnvPostgresPort)
	assert.Equal(t, []string{"inspect", "image", "create", "start", "rm"}, e.docker.kinds())
	assert.Equal(t, []string{"rm", "--force", "--volumes", pgTestContainerID}, e.docker.callsOf("rm")[0].args)
	assert.Empty(t, e.stdout.String())
}

func TestPostgresUpReportsStoppedDaemon(t *testing.T) {
	e := newPgTestEnv(t)
	e.docker.fail["inspect"] = pgResponse{
		stderr: "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?\n",
		err:    errPgTestExit,
	}

	_, err := e.ops.up(t.Context(), pgTestConfig(t), true)

	require.ErrorIs(t, err, errPostgresDockerDaemon)
	assert.Contains(t, err.Error(), "start Docker")
	assert.Equal(t, []string{"inspect"}, e.docker.kinds())
}

func TestPostgresUpReportsCreateFailure(t *testing.T) {
	e := newPgTestEnv(t)
	e.docker.fail["create"] = pgResponse{stderr: "Error response from daemon: invalid mount config\n", err: errPgTestExit}

	_, err := e.ops.up(t.Context(), pgTestConfig(t), true)

	require.ErrorIs(t, err, errPgTestExit)
	assert.Contains(t, err.Error(), "docker create failed")
	assert.NotContains(t, e.docker.kinds(), "rm", "nothing was created")
}

func TestPostgresUpRemovesContainerWhenNeverReady(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	e.docker.fail[CmdPgIsReady] = pgResponse{stdout: "127.0.0.1:5432 - no response\n", err: errPgTestExit}
	e.docker.fail["logs"] = pgResponse{stderr: "FATAL:  could not create shared memory segment\n"}

	_, err := e.ops.up(t.Context(), cfg, true)

	require.ErrorIs(t, err, errPostgresNotReady)
	msg := err.Error()
	assert.Contains(t, msg, "127.0.0.1:5432 after 3 checks 1s apart")
	assert.Contains(t, msg, "last docker exec 0123456789ab pg_isready, then 127.0.0.1:5432 output: 127.0.0.1:5432 - no response")
	assert.Contains(t, msg, "last lines of `docker logs 0123456789ab`")
	assert.Contains(t, msg, "FATAL:  could not create shared memory segment")
	assert.Contains(t, msg, EnvPostgresHealthRetries)
	assert.Equal(t, []string{"inspect", "image", "create", "start", CmdPgIsReady, CmdPgIsReady, CmdPgIsReady, "logs", "rm"}, e.docker.kinds())
	assert.Equal(t, []time.Duration{time.Second, time.Second}, e.sleeps)
	assert.Empty(t, e.probes, "the host is probed only once the container is ready")
	assert.Equal(t, []string{"logs", "--tail", "20", pgTestContainerID}, e.docker.callsOf("logs")[0].args)
	assert.Equal(t, []string{"rm", "--force", "--volumes", pgTestContainerID}, e.docker.callsOf("rm")[0].args)
	assert.Empty(t, e.stdout.String(), "nothing is exported after a failure")
}

func TestPostgresUpReportsUnreachablePublishedPort(t *testing.T) {
	e := newPgTestEnv(t)
	e.probeErr = errPgTestRefused

	_, err := e.ops.up(t.Context(), pgTestConfig(t), true)

	require.ErrorIs(t, err, errPostgresNotReady)
	assert.Contains(t, err.Error(), "does not answer from this machine")
	assert.Contains(t, err.Error(), "connection refused")
	assert.Contains(t, err.Error(), EnvPostgresPort)
	assert.Len(t, e.probes, 3)
}

func TestPostgresUpWarnings(t *testing.T) {
	t.Run("image without digest locally", func(t *testing.T) {
		e := newPgTestEnv(t)
		cfg := pgTestConfig(t)
		cfg.Image = "postgres:18"

		_, err := e.ops.up(t.Context(), cfg, true)

		require.NoError(t, err)
		assert.Contains(t, e.stderr.String(), "warning: [postgres] MAGE_X_POSTGRES_IMAGE=postgres:18 has no @sha256: digest")
		assert.Equal(t, pgExportLine, e.stdout.String(), "warnings stay off stdout")
	})

	t.Run("image without digest in GitHub Actions", func(t *testing.T) {
		e := newPgTestEnv(t)
		e.env[envGitHubActions] = trueValue
		e.env[envGitHubEnv] = filepath.Join(t.TempDir(), "github_env")
		cfg := pgTestConfig(t)
		cfg.Image = "postgres:18"

		_, err := e.ops.up(t.Context(), cfg, true)

		require.NoError(t, err)
		assert.Contains(t, e.stderr.String(), "::warning title=postgres::MAGE_X_POSTGRES_IMAGE=postgres:18 has no @sha256: digest")
		assert.Empty(t, e.stdout.String())
	})

	t.Run("configured container is ignored", func(t *testing.T) {
		e := newPgTestEnv(t)
		cfg := pgTestConfig(t)
		cfg.Container = "svc123"

		_, err := e.ops.up(t.Context(), cfg, true)

		require.NoError(t, err)
		assert.Contains(t, e.stderr.String(), "MAGE_X_POSTGRES_CONTAINER is set, but postgres:up ignores it")
		assert.Equal(t, pgTestContainerID, e.docker.callsOf(CmdPgIsReady)[0].args[1], "postgres:up's own container, not svc123")
	})

	t.Run("env file sets the URL variable", func(t *testing.T) {
		e := newPgTestEnv(t)
		e.loaded["DATABASE_URL"] = "/repo/.env"
		e.env["DATABASE_URL"] = "postgres://dev:devpass@localhost:5432/myapp_dev"

		_, err := e.ops.up(t.Context(), pgTestConfig(t), true)

		require.NoError(t, err)
		assert.Contains(t, e.stderr.String(), "DATABASE_URL is also set in /repo/.env, which magex loads at startup")
		assert.Contains(t, e.stderr.String(), "MAGE_X_ENV_PRESERVE")
		assert.Equal(t, pgExportLine, e.stdout.String())
	})

	t.Run("env file sets the same URL", func(t *testing.T) {
		e := newPgTestEnv(t)
		e.loaded["DATABASE_URL"] = "/repo/.env"
		e.env["DATABASE_URL"] = pgTestURL

		_, err := e.ops.up(t.Context(), pgTestConfig(t), true)

		require.NoError(t, err)
		assert.NotContains(t, e.stderr.String(), "also set in")
	})
}

func TestPostgresCommandsRequireDocker(t *testing.T) {
	e := newPgTestEnv(t)
	delete(e.paths, CmdDocker)
	cfg := pgTestConfig(t)

	_, err := e.ops.up(t.Context(), cfg, true)
	require.ErrorIs(t, err, errPostgresDockerMissing)
	require.ErrorIs(t, e.ops.down(t.Context(), cfg), errPostgresDockerMissing)
	require.ErrorIs(t, e.ops.test(t.Context(), cfg, postgresTestOptions{target: "test"}), errPostgresDockerMissing)

	cfg.Container = "svc123"
	err = e.ops.setupStandalone(t.Context(), cfg)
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
	assert.Equal(t, []string{"127.0.0.1:5432"}, e.probes)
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
	assert.Empty(t, e.probes)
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

func TestPostgresSetupFallsBackToSSLRequestProbe(t *testing.T) {
	t.Run("ready", func(t *testing.T) {
		e := newPgTestEnv(t)
		e.paths = map[string]string{}

		require.NoError(t, e.ops.setupStandalone(t.Context(), pgTestConfig(t)))

		assert.Equal(t, []string{"127.0.0.1:5432"}, e.probes)
		assert.Empty(t, e.docker.kinds())
		assert.Equal(t, pgExportLine, e.stdout.String())
	})

	t.Run("never ready", func(t *testing.T) {
		e := newPgTestEnv(t)
		e.paths = map[string]string{}
		e.probeErr = errPgTestRefused

		err := e.ops.setupStandalone(t.Context(), pgTestConfig(t))

		require.ErrorIs(t, err, errPostgresNotReady)
		assert.Contains(t, err.Error(), "last PostgreSQL SSLRequest probe output: dial tcp 127.0.0.1:5432: connect: connection refused")
		assert.Len(t, e.probes, 3)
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
	assert.Empty(t, e.probes, "fails before waiting")
}

func TestPostgresSetupFindsMatchingUpContainer(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	cfg.Extensions = []string{"pgcrypto"}
	e.docker.setContainer(true, "running", pgOwnedLabels(pgFingerprint(t, cfg)))

	require.NoError(t, e.ops.setupStandalone(t.Context(), cfg))

	assert.Equal(t, []string{"inspect", CmdPgIsReady, CmdPsql}, e.docker.kinds())
	assert.Equal(t, pgPsqlInContainer(pgTestContainerID, "test"), e.docker.callsOf(CmdPsql)[0].args, "addressed by id")
	assert.Equal(t, []string{"lock " + cfg.ContainerName() + ".lock@0", "unlock " + cfg.ContainerName() + ".lock@3"}, e.locks,
		"postgres:setup holds the postgres:up lock while it works on that container")
}

func TestPostgresSetupWithConfiguredContainerTakesNoLock(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	cfg.Container = "svc123"

	require.NoError(t, e.ops.setupStandalone(t.Context(), cfg))

	assert.Empty(t, e.locks)
}

func TestPostgresSetupReportsLockFailure(t *testing.T) {
	e := newPgTestEnv(t)
	e.lockErr = errFileLockTimeout

	err := e.ops.setupStandalone(t.Context(), pgTestConfig(t))

	require.ErrorIs(t, err, errFileLockTimeout)
	assert.Empty(t, e.docker.kinds())
}

func TestPostgresSetupSkipsUpContainerWithOtherSettings(t *testing.T) {
	e := newPgTestEnv(t)
	e.paths[CmdPgIsReady] = "/usr/lib/pg/pg_isready"
	e.paths[CmdPsql] = "/usr/lib/pg/psql"
	cfg := pgTestConfig(t)
	cfg.Extensions = []string{"pgcrypto"}
	e.docker.setContainer(true, "running", pgOwnedLabels("0000000000000000"))

	require.NoError(t, e.ops.setupStandalone(t.Context(), cfg))

	assert.Equal(t, []string{"inspect", CmdPgIsReady, CmdPsql}, e.docker.kinds())
	assert.Equal(t, "/usr/lib/pg/psql", e.docker.callsOf(CmdPsql)[0].name)
	assert.Contains(t, e.stderr.String(), "was started with other settings")
}

func TestPostgresSetupSkipsUpContainerWithOtherPassword(t *testing.T) {
	e := newPgTestEnv(t)
	e.paths[CmdPgIsReady] = "/usr/lib/pg/pg_isready"
	cfg := pgTestConfig(t)
	e.docker.setContainer(true, "running", pgOwnedLabels(pgFingerprint(t, cfg)))
	e.docker.containerEnv = []string{"POSTGRES_PASSWORD=0ld-p4ss"}

	require.NoError(t, e.ops.setupStandalone(t.Context(), cfg))

	assert.Equal(t, []string{"inspect", CmdPgIsReady}, e.docker.kinds())
	assert.Equal(t, "/usr/lib/pg/pg_isready", e.docker.callsOf(CmdPgIsReady)[0].name, "falls back to the host tools")
	assert.Contains(t, e.stderr.String(), "was started with other settings")
	assert.NotContains(t, e.stderr.String(), "0ld-p4ss")
}

func TestContainerEnvValue(t *testing.T) {
	vars := []string{"PATH=/bin", "POSTGRES_PASSWORD=a=b", "EMPTY=", "NOEQUALS"}

	value, ok := containerEnvValue(vars, "POSTGRES_PASSWORD")
	assert.True(t, ok)
	assert.Equal(t, "a=b", value, "only the first = separates the name")
	value, ok = containerEnvValue(vars, "EMPTY")
	assert.True(t, ok)
	assert.Empty(t, value)
	_, ok = containerEnvValue(vars, "NOEQUALS")
	assert.False(t, ok)
	_, ok = containerEnvValue(vars, "MISSING")
	assert.False(t, ok)

	state := postgresContainerState{password: "", hasPassword: true}
	assert.True(t, state.passwordMatches(""), "an empty password set in the container matches an empty one")
	assert.False(t, postgresContainerState{}.passwordMatches(""), "no POSTGRES_PASSWORD never matches")
}

func TestPostgresSetupIgnoresPausedOrStoppedUpContainer(t *testing.T) {
	for _, paused := range []bool{true, false} {
		e := newPgTestEnv(t)
		e.paths[CmdPgIsReady] = "/usr/lib/pg/pg_isready"
		cfg := pgTestConfig(t)
		e.docker.setContainer(paused, "exited", pgOwnedLabels(pgFingerprint(t, cfg)))
		e.docker.paused = paused

		require.NoError(t, e.ops.setupStandalone(t.Context(), cfg))

		assert.Equal(t, []string{"inspect", CmdPgIsReady}, e.docker.kinds())
		assert.Equal(t, "/usr/lib/pg/pg_isready", e.docker.callsOf(CmdPgIsReady)[0].name)
	}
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
	assert.Regexp(t,
		`^DATABASE_URL<<(MAGEX_EOF_[0-9a-f]{32})\npostgres://test:test@127\.0\.0\.1:5432/test\?sslmode=disable\n(MAGEX_EOF_[0-9a-f]{32})\n$`,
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
			if tt.exists {
				e.docker.setContainer(true, "running", tt.labels)
			}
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
				assert.Equal(t, []string{"rm", "--force", "--volumes", pgTestContainerID}, e.docker.callsOf("rm")[0].args)
			}
			assert.Contains(t, e.stderr.String(), tt.stderr)
		})
	}
}

func TestPostgresDownHoldsTheLock(t *testing.T) {
	e := newPgTestEnv(t)
	e.lockBusy = true
	cfg := pgTestConfig(t)
	e.docker.setContainer(true, "running", pgOwnedLabels("x"))

	require.NoError(t, e.ops.down(t.Context(), cfg))

	assert.Equal(t, []string{"lock " + cfg.ContainerName() + ".lock@0", "unlock " + cfg.ContainerName() + ".lock@2"}, e.locks)
	assert.Contains(t, e.stderr.String(), "Waiting for another magex run (pid 4242")

	e2 := newPgTestEnv(t)
	e2.lockErr = errFileLockTimeout
	require.ErrorIs(t, e2.ops.down(t.Context(), cfg), errFileLockTimeout)
	assert.Empty(t, e2.docker.kinds())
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
	e.docker.setContainer(true, "running", map[string]string{postgresOwnerLabel: postgresOwnerValue})
	e.docker.fail["rm"] = pgResponse{err: errPgTestExit}

	err := e.ops.down(t.Context(), cfg)

	require.ErrorIs(t, err, errPgTestExit)
	assert.Equal(t, "docker rm 0123456789ab failed: exit status 1", err.Error(), "ids are shortened in messages")
}

func TestPostgresTestRunsTargetWithPreservedURLThenRemovesItsContainer(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)

	err := e.ops.test(t.Context(), cfg, postgresTestOptions{target: "test:race", args: []string{"-v"}})

	require.NoError(t, err)
	assert.Equal(t, []string{"inspect", "image", "create", "start", CmdPgIsReady, "inspect", "magex", "rm"}, e.docker.kinds())
	lockFile := cfg.ContainerName() + ".lock"
	assert.Equal(t, []string{"lock " + lockFile + "@0", "unlock " + lockFile + "@6", "lock " + lockFile + "@7", "unlock " + lockFile + "@8"}, e.locks,
		"the lock is held while setting up and while removing, not while the tests run")
	child := e.docker.callsOf("magex")[0]
	assert.Equal(t, "/opt/bin/magex", child.name)
	assert.Equal(t, []string{"test:race", "-v"}, child.args)
	assert.Equal(t, []string{
		"DATABASE_URL=" + pgTestURL,
		"MAGE_X_ENV_PRESERVE=DATABASE_URL",
		"MAGE_X_POSTGRES_TEST_RUNNING=true",
	}, child.env)
	assert.Zero(t, child.timeout, "the test target has no timeout of its own")
	assert.Equal(t, []string{"rm", "--force", "--volumes", pgTestContainerID}, e.docker.callsOf("rm")[0].args, "removed by id")
	assert.False(t, e.docker.exists)
	assert.Empty(t, e.stdout.String(), "postgres:test passes the URL to the tests instead of exporting it")
}

func TestPostgresTestMergesExistingPreserveList(t *testing.T) {
	for existing, want := range map[string]string{
		"FOO, BAR":         "FOO,BAR,DATABASE_URL",
		"DATABASE_URL":     "DATABASE_URL",
		"FOO,DATABASE_URL": "FOO,DATABASE_URL",
	} {
		e := newPgTestEnv(t)
		e.env["MAGE_X_ENV_PRESERVE"] = existing

		require.NoError(t, e.ops.test(t.Context(), pgTestConfig(t), postgresTestOptions{target: "test"}))

		assert.Contains(t, e.docker.callsOf("magex")[0].env, "MAGE_X_ENV_PRESERVE="+want, existing)
	}
}

func TestPostgresTestRemovesContainerWhenTestsFail(t *testing.T) {
	e := newPgTestEnv(t)
	e.docker.fail["magex"] = pgResponse{err: errPgTestExit}

	err := e.ops.test(t.Context(), pgTestConfig(t), postgresTestOptions{target: "test"})

	require.ErrorIs(t, err, errPgTestExit)
	assert.Contains(t, err.Error(), "postgres:test: magex test failed")
	assert.Equal(t, []string{"inspect", "image", "create", "start", CmdPgIsReady, "inspect", "magex", "rm"}, e.docker.kinds())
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

func TestPostgresTestWhenUpFails(t *testing.T) {
	e := newPgTestEnv(t)
	e.docker.fail[CmdPgIsReady] = pgResponse{stdout: "no response\n", err: errPgTestExit}
	cfg := pgTestConfig(t)

	err := e.ops.test(t.Context(), cfg, postgresTestOptions{target: "test", keep: true})

	require.ErrorIs(t, err, errPostgresNotReady)
	assert.NotContains(t, e.docker.kinds(), "magex")
	assert.Equal(t, "rm", e.docker.kinds()[len(e.docker.kinds())-1], "up removed the container it created")
	assert.False(t, e.docker.exists)
	assert.NotContains(t, e.stderr.String(), "Leaving container", "nothing is left running")
}

func TestPostgresTestKeepLeavesContainerRunning(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)

	require.NoError(t, e.ops.test(t.Context(), cfg, postgresTestOptions{target: "test", keep: true}))

	assert.Equal(t, []string{"inspect", "image", "create", "start", CmdPgIsReady, "inspect", "magex"}, e.docker.kinds())
	assert.True(t, e.docker.exists)
	assert.Contains(t, e.stderr.String(), "Leaving container "+cfg.ContainerName()+" running (keep=true)")
}

func TestPostgresTestLeavesReusedContainerRunning(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	e.docker.setContainer(true, "running", pgOwnedLabels(pgFingerprint(t, cfg)))
	e.markSetupFinished(t, cfg)
	e.docker.fail["magex"] = pgResponse{err: errPgTestExit}

	err := e.ops.test(t.Context(), cfg, postgresTestOptions{target: "test"})

	require.ErrorIs(t, err, errPgTestExit)
	assert.Equal(t, []string{"inspect", CmdPgIsReady, "inspect", "magex"}, e.docker.kinds(), "a reused container is not removed")
	assert.True(t, e.docker.exists)
	assert.Contains(t, e.stderr.String(), "Leaving container "+cfg.ContainerName()+" running: postgres:test reused it")
}

func TestPostgresTestRemovesItsContainerEvenWhenTheLockFails(t *testing.T) {
	e := newPgTestEnv(t)
	e.docker.respond = func(call pgCall) (pgResponse, bool) {
		if call.kind() == "magex" {
			e.lockErr = errFileLockTimeout
		}
		return pgResponse{}, false
	}

	err := e.ops.test(t.Context(), pgTestConfig(t), postgresTestOptions{target: "test"})

	require.ErrorIs(t, err, errFileLockTimeout)
	assert.Contains(t, err.Error(), "postgres:test cleanup")
	assert.Equal(t, []string{"rm", "--force", "--volumes", pgTestContainerID}, e.docker.callsOf("rm")[0].args)
	assert.False(t, e.docker.exists)
}

func TestValidatePgCommandArgs(t *testing.T) {
	passThrough := pgCommand{name: "/opt/bin/magex", passThrough: true, args: []string{"test:run", "name=Test/a>b", "-run", "Test|Other;x"}}
	require.NoError(t, validatePgCommandArgs(passThrough), "pass-through arguments may hold shell syntax")

	passThrough.args = []string{"test", "bad\x00arg"}
	err := validatePgCommandArgs(passThrough)
	require.ErrorIs(t, err, errPostgresArgRejected)
	assert.Contains(t, err.Error(), "magex argument 2")

	own := pgCommand{name: CmdDocker, args: []string{"exec", "a>b"}}
	require.ErrorIs(t, validatePgCommandArgs(own), errPostgresArgRejected, "magex's own argv keeps the strict check")
}

func TestPostgresTestRefusesToRunInsideItself(t *testing.T) {
	e := newPgTestEnv(t)
	e.env[envPostgresTestRunning] = trueValue

	err := e.ops.test(t.Context(), pgTestConfig(t), postgresTestOptions{target: "test"})

	require.ErrorIs(t, err, errPostgresTestNested)
	assert.Empty(t, e.docker.kinds())
}

func TestPostgresTestReportsMissingMagex(t *testing.T) {
	e := newPgTestEnv(t)
	e.ops.magex = func() (string, error) { return "", errMagexNotFound }

	err := e.ops.test(t.Context(), pgTestConfig(t), postgresTestOptions{target: "test"})

	require.ErrorIs(t, err, errMagexNotFound)
	assert.Empty(t, e.docker.kinds(), "nothing starts without magex")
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
	assert.Equal(t, "SET client_min_messages = warning;\nDROP DATABASE IF EXISTS \"migrate_check\" WITH (FORCE);\n", calls[1].stdin,
		"the drop hides the notice for a database that is already gone")

	e.docker.fail[CmdPsql] = pgResponse{stderr: "ERROR:  database \"migrate_check\" already exists\n", err: errPgTestExit}
	err := e.ops.createDatabase(t.Context(), cfg, "migrate_check")
	require.ErrorIs(t, err, errPgTestExit)
	assert.Contains(t, err.Error(), `create database migrate_check: psql: exit status 1: ERROR:  database "migrate_check" already exists`)
}
