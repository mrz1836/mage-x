//go:build integration
// +build integration

// Package docker holds opt-in tests that start real Docker containers.
// Auto-discovered build tags run the integration tag in every `magex test:*`
// locally and in CI, so these tests also require MAGE_X_DOCKER_TESTS=true and
// a running Docker daemon. The first run pulls the pinned PostgreSQL image.
package docker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mrz1836/mage-x/pkg/mage"
)

const (
	// envDockerTests opts in to tests that start Docker containers.
	envDockerTests = "MAGE_X_DOCKER_TESTS"

	// envDockerTestImage optionally replaces the default PostgreSQL image.
	envDockerTestImage = "MAGE_X_DOCKER_TEST_POSTGRES_IMAGE"
)

// requireDockerTests skips the test unless Docker tests are enabled and the
// docker command is available.
func requireDockerTests(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping Docker test in short mode")
	}
	if os.Getenv(envDockerTests) != "true" {
		t.Skipf("set %s=true to run tests that start Docker containers", envDockerTests)
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker is not on PATH")
	}
}

// freePort returns a loopback TCP port that was free a moment ago.
func freePort(t *testing.T) int {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr, ok := listener.Addr().(*net.TCPAddr)
	require.True(t, ok)
	require.NoError(t, listener.Close())
	return addr.Port
}

// docker runs the docker CLI and returns its trimmed combined output.
func docker(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "docker", args...).CombinedOutput() //nolint:gosec // G204: fixed docker command with test-controlled arguments
	require.NoErrorf(t, err, "docker %s: %s", strings.Join(args, " "), out)
	return strings.TrimSpace(string(out))
}

// psqlInContainer runs one query with psql inside container and returns the
// unaligned, tuples-only result.
func psqlInContainer(t *testing.T, container, db, query string) string {
	t.Helper()
	return docker(t, "exec", container, "psql", "-X", "-At", "-v", "ON_ERROR_STOP=1", "-U", "test", "-d", db, "-c", query)
}

// TestPostgresUpSetupDownWithRealDocker runs postgres:up against the real
// daemon, connects to the database it starts, checks the extension, init SQL,
// export, and SQL helpers, then removes it with postgres:down.
func TestPostgresUpSetupDownWithRealDocker(t *testing.T) {
	requireDockerTests(t)

	repo := t.TempDir()
	t.Chdir(repo)
	initSQL := "CREATE TABLE widgets (id int PRIMARY KEY, name text NOT NULL);\nINSERT INTO widgets VALUES (1, 'gear');\n"
	require.NoError(t, os.WriteFile(filepath.Join(repo, "init.sql"), []byte(initSQL), 0o600))
	githubEnv := filepath.Join(t.TempDir(), "github_env")
	port := strconv.Itoa(freePort(t))

	settings := map[string]string{
		// MAGE_X_DOCKER_TEST_POSTGRES_IMAGE runs the test against another image,
		// e.g. postgres:17, which declares VOLUME /var/lib/postgresql/data.
		mage.EnvPostgresImage:         os.Getenv(envDockerTestImage),
		mage.EnvPostgresDB:            "",
		mage.EnvPostgresUser:          "",
		mage.EnvPostgresPassword:      "",
		mage.EnvPostgresPort:          port,
		mage.EnvPostgresExtensions:    "pgcrypto",
		mage.EnvPostgresInitSQL:       "init.sql",
		mage.EnvPostgresInitDBArgs:    "",
		mage.EnvPostgresURLEnv:        "",
		mage.EnvPostgresHealthRetries: "60",
		// Plain seconds, as in the .github/env files magex loads at startup.
		mage.EnvPostgresHealthInterval: "1",
		mage.EnvPostgresHealthTimeout:  "5",
		mage.EnvPostgresContainer:      "",
		// Export to a file, as in GitHub Actions, rather than the test's stdout.
		"GITHUB_ACTIONS": "true",
		"GITHUB_ENV":     githubEnv,
	}
	for name, value := range settings {
		t.Setenv(name, value)
	}

	cfg, err := mage.LoadPostgresConfig()
	require.NoError(t, err)
	name := cfg.ContainerName()
	t.Cleanup(func() {
		// Remove the container even when an assertion stops the test midway.
		// t.Context() is already canceled when cleanups run.
		cleanup := exec.CommandContext(context.Background(), "docker", "rm", "--force", "--volumes", name) //nolint:gosec // G204: fixed docker command with a magex container name
		if out, rmErr := cleanup.CombinedOutput(); rmErr != nil {
			t.Logf("docker rm %s: %v: %s", name, rmErr, out)
		}
	})

	require.NoError(t, mage.Postgres{}.Up())

	// Published on loopback only, data on tmpfs mounts with no disk-backed
	// volume for any VOLUME the image declares, owned by magex.
	assert.Equal(t, "127.0.0.1:"+port, docker(t, "port", name, "5432/tcp"))
	assert.Contains(t, docker(t, "container", "inspect", "--format", "{{json .HostConfig.Tmpfs}}", name), `"/var/lib/postgresql"`)
	volumes := docker(t, "image", "inspect", "--format", "{{range $path, $_ := .Config.Volumes}}{{$path}} {{end}}", cfg.Image)
	for _, volume := range strings.Fields(volumes) {
		assert.Contains(t, docker(t, "container", "inspect", "--format", "{{json .HostConfig.Tmpfs}}", name), `"`+volume+`"`)
	}
	assert.NotContains(t, docker(t, "container", "inspect", "--format", "{{json .Mounts}}", name), `"Type":"volume"`)
	assert.Equal(t, "magex", docker(t, "container", "inspect", "--format", `{{index .Config.Labels "magex.owner"}}`, name))

	// The extension exists and works, and the init SQL ran.
	assert.Equal(t, "pgcrypto", psqlInContainer(t, name, "test", "SELECT extname FROM pg_extension WHERE extname = 'pgcrypto'"))
	sum := sha256.Sum256([]byte("magex"))
	assert.Equal(t, hex.EncodeToString(sum[:]), psqlInContainer(t, name, "test", "SELECT encode(digest('magex', 'sha256'), 'hex')"))
	assert.Equal(t, "gear", psqlInContainer(t, name, "test", "SELECT name FROM widgets WHERE id = 1"))

	// The URL went to GITHUB_ENV.
	exported, err := os.ReadFile(githubEnv) //nolint:gosec // G304: test temp file
	require.NoError(t, err)
	assert.Contains(t, string(exported), "DATABASE_URL<<MAGEX_EOF_")
	assert.Contains(t, string(exported), "\n"+cfg.URL()+"\n")

	// The URL works from the host when a psql client is installed.
	if psql, lookErr := exec.LookPath("psql"); lookErr == nil {
		out, runErr := exec.CommandContext(t.Context(), psql, "-X", "-At", "-d", cfg.URL(), "-c", "SELECT current_user").CombinedOutput() //nolint:gosec // G204: psql from PATH with a test URL
		require.NoErrorf(t, runErr, "psql: %s", out)
		assert.Equal(t, "test", strings.TrimSpace(string(out)))
	}

	// The SQL helpers find the running container on their own.
	require.NoError(t, mage.CreateDatabase(t.Context(), cfg, "magex_scratch"))
	require.NoError(t, mage.ExecSQL(t.Context(), cfg, "magex_scratch", strings.NewReader("CREATE TABLE t (id int);\nINSERT INTO t VALUES (42);\n")))
	assert.Equal(t, "42", psqlInContainer(t, name, "magex_scratch", "SELECT id FROM t"))
	require.NoError(t, mage.DropDatabase(t.Context(), cfg, "magex_scratch"))
	assert.Empty(t, psqlInContainer(t, name, "test", "SELECT datname FROM pg_database WHERE datname = 'magex_scratch'"))
	err = mage.ExecSQL(t.Context(), cfg, "", strings.NewReader("SELEC broken;"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "syntax error")

	// A second postgres:up reuses the running container.
	id := docker(t, "container", "inspect", "--format", "{{.Id}}", name)
	require.NoError(t, mage.Postgres{}.Up())
	assert.Equal(t, id, docker(t, "container", "inspect", "--format", "{{.Id}}", name))
	assert.Equal(t, "1", psqlInContainer(t, name, "test", "SELECT count(*) FROM widgets"), "init SQL does not run twice")

	require.NoError(t, mage.Postgres{}.Down())
	out, err := exec.CommandContext(t.Context(), "docker", "container", "inspect", name).CombinedOutput() //nolint:gosec // G204: fixed docker command with a magex container name
	require.Error(t, err)
	assert.Contains(t, string(out), "No such container")
	require.NoError(t, mage.Postgres{}.Down(), "postgres:down succeeds when the container is already gone")
}
