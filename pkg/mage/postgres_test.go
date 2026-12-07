package mage

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pgHelperEnv makes TestPostgresHelperProcess act as a child process for the
// runPostgresCommand tests.
const pgHelperEnv = "MAGE_X_PG_TEST_HELPER"

// clearPostgresEnv blanks every MAGE_X_POSTGRES_* setting so the developer's
// environment cannot leak into a test.
func clearPostgresEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		EnvPostgresImage, EnvPostgresDB, EnvPostgresUser, EnvPostgresPassword, EnvPostgresPort,
		EnvPostgresExtensions, EnvPostgresInitSQL, EnvPostgresInitDBArgs, EnvPostgresURLEnv,
		EnvPostgresHealthRetries, EnvPostgresHealthInterval, EnvPostgresHealthTimeout, EnvPostgresContainer,
	} {
		t.Setenv(name, "")
	}
}

// pgWriteFile writes content to root/rel, creating parent directories.
func pgWriteFile(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func TestLoadPostgresConfigDefaults(t *testing.T) {
	clearPostgresEnv(t)

	cfg, err := loadPostgresConfig(t.TempDir())
	require.NoError(t, err)

	assert.Equal(t, "postgres:18.7@sha256:64c8b0d31e4ab6ea665e8426ea406a94bf52de3c05b3a4a8bf713704eefa9328", cfg.Image)
	assert.Equal(t, "test", cfg.Database)
	assert.Equal(t, "test", cfg.User)
	assert.Equal(t, "test", cfg.Password)
	assert.Equal(t, 5432, cfg.Port)
	assert.Empty(t, cfg.Extensions)
	assert.Empty(t, cfg.InitSQL)
	assert.Empty(t, cfg.InitDBArgs)
	assert.Equal(t, "DATABASE_URL", cfg.URLEnv)
	assert.Equal(t, 10, cfg.HealthRetries)
	assert.Equal(t, 2*time.Second, cfg.HealthInterval)
	assert.Equal(t, 5*time.Second, cfg.HealthTimeout)
	assert.Empty(t, cfg.Container)
	assert.True(t, filepath.IsAbs(cfg.RepoRoot))
	assert.Equal(t, "postgres://test:test@127.0.0.1:5432/test?sslmode=disable", cfg.URL())
	assert.Equal(t, "127.0.0.1:5432", cfg.Address())
}

func TestLoadPostgresConfigReadsEverySetting(t *testing.T) {
	clearPostgresEnv(t)
	root := t.TempDir()
	pgWriteFile(t, root, "db/schema.sql", "CREATE TABLE a (id int);")
	pgWriteFile(t, root, "db/seed.sql", "INSERT INTO a VALUES (1);")

	t.Setenv(EnvPostgresImage, "ghcr.io/acme/postgres:17-alpine")
	t.Setenv(EnvPostgresDB, "app_test")
	t.Setenv(EnvPostgresUser, "app-user")
	t.Setenv(EnvPostgresPassword, "s3cret")
	t.Setenv(EnvPostgresPort, " 55432 ")
	t.Setenv(EnvPostgresExtensions, " pgcrypto, uuid-ossp ,pgcrypto,, ")
	t.Setenv(EnvPostgresInitSQL, "db/schema.sql, ./db/seed.sql")
	t.Setenv(EnvPostgresInitDBArgs, " --encoding=UTF8 --locale=C ")
	t.Setenv(EnvPostgresURLEnv, "TEST_DATABASE_URL")
	t.Setenv(EnvPostgresHealthRetries, "30")
	t.Setenv(EnvPostgresHealthInterval, "500ms")
	t.Setenv(EnvPostgresHealthTimeout, "3s")
	t.Setenv(EnvPostgresContainer, "0123abcd")

	cfg, err := loadPostgresConfig(root)
	require.NoError(t, err)

	assert.Equal(t, "ghcr.io/acme/postgres:17-alpine", cfg.Image)
	assert.Equal(t, "app_test", cfg.Database)
	assert.Equal(t, "app-user", cfg.User)
	assert.Equal(t, "s3cret", cfg.Password)
	assert.Equal(t, 55432, cfg.Port)
	assert.Equal(t, []string{"pgcrypto", "uuid-ossp"}, cfg.Extensions)
	assert.Equal(t, []string{"db/schema.sql", "db/seed.sql"}, cfg.InitSQL)
	assert.Equal(t, "--encoding=UTF8 --locale=C", cfg.InitDBArgs)
	assert.Equal(t, "TEST_DATABASE_URL", cfg.URLEnv)
	assert.Equal(t, 30, cfg.HealthRetries)
	assert.Equal(t, 500*time.Millisecond, cfg.HealthInterval)
	assert.Equal(t, 3*time.Second, cfg.HealthTimeout)
	assert.Equal(t, "0123abcd", cfg.Container)
	assert.Equal(t, "postgres://app-user:s3cret@127.0.0.1:55432/app_test?sslmode=disable", cfg.URL())
}

func TestLoadPostgresConfigUsesWorkingDirectory(t *testing.T) {
	clearPostgresEnv(t)
	root := t.TempDir()
	t.Chdir(root)

	cfg, err := LoadPostgresConfig()
	require.NoError(t, err)

	want, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)
	assert.Equal(t, want, cfg.RepoRoot)
}

func TestLoadPostgresConfigRejectsInvalidSettings(t *testing.T) {
	tests := []struct {
		name     string
		setting  string
		value    string
		contains string
	}{
		{"image with shell characters", EnvPostgresImage, "postgres:18;rm -rf /", EnvPostgresImage},
		{"image starting with a dash", EnvPostgresImage, "--privileged", EnvPostgresImage},
		{"image with uppercase path", EnvPostgresImage, "Postgres:18", EnvPostgresImage},
		{"image with short digest", EnvPostgresImage, "postgres@sha256:abc", EnvPostgresImage},
		{"database with space", EnvPostgresDB, "my db", EnvPostgresDB},
		{"database starting with a dash", EnvPostgresDB, "-test", EnvPostgresDB},
		{"database too long", EnvPostgresDB, strings.Repeat("a", 64), EnvPostgresDB},
		{"user with quote", EnvPostgresUser, `te"st`, EnvPostgresUser},
		{"port zero", EnvPostgresPort, "0", EnvPostgresPort},
		{"port too high", EnvPostgresPort, "65536", EnvPostgresPort},
		{"port not a number", EnvPostgresPort, "54x", EnvPostgresPort},
		{"extension with uppercase", EnvPostgresExtensions, "PgCrypto", EnvPostgresExtensions},
		{"extension with quote", EnvPostgresExtensions, `pg"crypto`, EnvPostgresExtensions},
		{"extension with semicolon", EnvPostgresExtensions, "pgcrypto;drop", EnvPostgresExtensions},
		{"url env reserved", EnvPostgresURLEnv, "PATH", EnvPostgresURLEnv},
		{"url env invalid", EnvPostgresURLEnv, "1DATABASE", EnvPostgresURLEnv},
		{"url env github prefix", EnvPostgresURLEnv, "GITHUB_DATABASE_URL", EnvPostgresURLEnv},
		{"health retries zero", EnvPostgresHealthRetries, "0", EnvPostgresHealthRetries},
		{"health retries too many", EnvPostgresHealthRetries, "1001", EnvPostgresHealthRetries},
		{"health interval not a duration", EnvPostgresHealthInterval, "2x", "or a whole number of seconds"},
		{"health interval too many seconds", EnvPostgresHealthInterval, "86401", "at most 86400 seconds"},
		{"health interval negative seconds", EnvPostgresHealthInterval, "-2", EnvPostgresHealthInterval},
		{"health timeout zero", EnvPostgresHealthTimeout, "0s", EnvPostgresHealthTimeout},
		{"health timeout zero seconds", EnvPostgresHealthTimeout, "0", "greater than zero"},
		{"health timeout negative", EnvPostgresHealthTimeout, "-1s", EnvPostgresHealthTimeout},
		{"health timeout fractional seconds", EnvPostgresHealthTimeout, "1.5", EnvPostgresHealthTimeout},
		{"container starting with a dash", EnvPostgresContainer, "--rm", EnvPostgresContainer},
		{"container with slash", EnvPostgresContainer, "a/b", EnvPostgresContainer},
		{"init sql missing", EnvPostgresInitSQL, "db/missing.sql", "does not exist"},
		{"init sql absolute", EnvPostgresInitSQL, "/etc/passwd", "inside the repository"},
		{"init sql parent", EnvPostgresInitSQL, "../outside.sql", "inside the repository"},
		{"init sql directory", EnvPostgresInitSQL, "db", "not a regular file"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearPostgresEnv(t)
			root := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(root, "db"), 0o750))
			t.Setenv(tt.setting, tt.value)

			_, err := loadPostgresConfig(root)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.contains)
		})
	}
}

func TestLoadPostgresConfigHealthDurationsAcceptSecondsOrGoDurations(t *testing.T) {
	tests := []struct {
		name         string
		interval     string
		timeout      string
		wantInterval time.Duration
		wantTimeout  time.Duration
	}{
		{name: "bare seconds as in .github/env files", interval: "2", timeout: "5", wantInterval: 2 * time.Second, wantTimeout: 5 * time.Second},
		{name: "bare seconds with spaces", interval: " 3 ", timeout: " 10 ", wantInterval: 3 * time.Second, wantTimeout: 10 * time.Second},
		{name: "zero interval in seconds", interval: "0", timeout: "1", wantInterval: 0, wantTimeout: time.Second},
		{name: "go durations", interval: "2s", timeout: "1m", wantInterval: 2 * time.Second, wantTimeout: time.Minute},
		{name: "sub-second go durations", interval: "250ms", timeout: "1500ms", wantInterval: 250 * time.Millisecond, wantTimeout: 1500 * time.Millisecond},
		{name: "defaults", wantInterval: 2 * time.Second, wantTimeout: 5 * time.Second},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearPostgresEnv(t)
			t.Setenv(EnvPostgresHealthInterval, tt.interval)
			t.Setenv(EnvPostgresHealthTimeout, tt.timeout)

			cfg, err := loadPostgresConfig(t.TempDir())
			require.NoError(t, err)
			assert.Equal(t, tt.wantInterval, cfg.HealthInterval)
			assert.Equal(t, tt.wantTimeout, cfg.HealthTimeout)
		})
	}
}

func TestLoadPostgresConfigExtensionNames(t *testing.T) {
	for _, value := range []string{"pgcrypto", "uuid-ossp", "pg_trgm", "_custom", "btree_gist,uuid-ossp"} {
		t.Run(value, func(t *testing.T) {
			clearPostgresEnv(t)
			t.Setenv(EnvPostgresExtensions, value)

			cfg, err := loadPostgresConfig(t.TempDir())
			require.NoError(t, err)
			assert.Equal(t, strings.Split(value, ","), cfg.Extensions)
		})
	}
	for _, value := range []string{"UUID-OSSP", "-uuid", "1ext", "uuid ossp", `uuid"ossp`, "uuid;ossp", strings.Repeat("a", 64)} {
		t.Run("reject "+value, func(t *testing.T) {
			clearPostgresEnv(t)
			t.Setenv(EnvPostgresExtensions, value)

			_, err := loadPostgresConfig(t.TempDir())
			require.ErrorIs(t, err, errEnvValueInvalid)
			assert.Contains(t, err.Error(), EnvPostgresExtensions)
		})
	}
	assert.Equal(t, "SET client_min_messages = warning;\nCREATE EXTENSION IF NOT EXISTS \"uuid-ossp\";\n",
		createExtensionsSQL([]string{"uuid-ossp"}))
}

func TestLoadPostgresConfigReportsEveryInvalidSetting(t *testing.T) {
	clearPostgresEnv(t)
	t.Setenv(EnvPostgresPort, "0")
	t.Setenv(EnvPostgresExtensions, "Bad")
	t.Setenv(EnvPostgresHealthRetries, "x")

	_, err := loadPostgresConfig(t.TempDir())
	require.ErrorIs(t, err, errEnvValueInvalid)
	assert.Contains(t, err.Error(), EnvPostgresPort)
	assert.Contains(t, err.Error(), EnvPostgresExtensions)
	assert.Contains(t, err.Error(), EnvPostgresHealthRetries)
}

func TestLoadPostgresConfigRejectsInitSQLSymlinkOutsideRepo(t *testing.T) {
	if runtime.GOOS == OSWindows {
		t.Skip("symlinks need extra privileges on Windows")
	}
	clearPostgresEnv(t)
	outside := t.TempDir()
	pgWriteFile(t, outside, "secret.sql", "SELECT 1;")
	root := t.TempDir()
	require.NoError(t, os.Symlink(filepath.Join(outside, "secret.sql"), filepath.Join(root, "link.sql")))
	t.Setenv(EnvPostgresInitSQL, "link.sql")

	_, err := loadPostgresConfig(root)
	require.ErrorIs(t, err, errEnvValueInvalid)
	assert.Contains(t, err.Error(), "link.sql")
}

func TestPostgresInitSQLNeverFollowsSymlinks(t *testing.T) {
	if runtime.GOOS == OSWindows {
		t.Skip("symlinks need extra privileges on Windows")
	}
	clearPostgresEnv(t)
	root := t.TempDir()
	pgWriteFile(t, root, "db/real.sql", "SELECT 1;")
	require.NoError(t, os.Symlink("real.sql", filepath.Join(root, "db", "link.sql")))
	require.NoError(t, os.Symlink("db", filepath.Join(root, "linkdir")))

	for _, setting := range []string{"db/link.sql", "linkdir/real.sql"} {
		t.Setenv(EnvPostgresInitSQL, setting)
		_, err := loadPostgresConfig(root)
		require.ErrorIs(t, err, ErrNotRegularFile, setting)
		assert.Contains(t, err.Error(), "symlinks are not followed")
	}

	// A file swapped for a symlink after loading is refused when it runs too.
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	cfg.RepoRoot = root
	cfg.Container = "svc123"
	cfg.InitSQL = []string{"db/link.sql"}
	err := e.ops.setupStandalone(t.Context(), cfg)
	require.ErrorIs(t, err, ErrNotRegularFile)
	assert.NotContains(t, e.docker.kinds(), CmdPsql)
}

func TestPostgresImageReferences(t *testing.T) {
	valid := []string{
		DefaultPostgresImage,
		"postgres",
		"postgres:18",
		"postgres:18.7-bookworm",
		"postgis/postgis:17-3.5",
		"ghcr.io/acme/db/postgres:16-alpine",
		"localhost:5000/postgres:16",
		"registry:5000/postgres",
		"docker.io/library/postgres@sha256:" + strings.Repeat("0", 64),
	}
	for _, image := range valid {
		assert.True(t, postgresImagePattern.MatchString(image), "want %q accepted", image)
	}

	invalid := []string{
		"", "-it", "postgres:", "postgres::18", "postgres 18", "Postgres", "postgres:18|cat",
		"postgres@sha256:" + strings.Repeat("0", 63), "postgres@sha512:" + strings.Repeat("0", 64),
		"postgres:$(id)", "/postgres", "postgres/",
	}
	for _, image := range invalid {
		assert.False(t, postgresImagePattern.MatchString(image), "want %q rejected", image)
	}
}

func TestPostgresURLEscapesCredentials(t *testing.T) {
	cfg := PostgresConfig{User: "app@corp", Password: "p@ss:w/rd?#%'", Port: 6543, Database: "app_test"} //nolint:gosec // G101: fake credential exercising URL escaping

	raw := cfg.URL()
	assert.Equal(t, "postgres://app%40corp:p%40ss%3Aw%2Frd%3F%23%25%27@127.0.0.1:6543/app_test?sslmode=disable", raw)

	parsed, err := url.Parse(raw)
	require.NoError(t, err)
	assert.Equal(t, "app@corp", parsed.User.Username())
	password, ok := parsed.User.Password()
	assert.True(t, ok)
	assert.Equal(t, "p@ss:w/rd?#%'", password)
	assert.Equal(t, "127.0.0.1:6543", parsed.Host)
	assert.Equal(t, "/app_test", parsed.Path)
	assert.Equal(t, "disable", parsed.Query().Get("sslmode"))

	assert.Equal(t, "postgres://app%40corp:p%40ss%3Aw%2Frd%3F%23%25%27@127.0.0.1:6543/scratch_1?sslmode=disable",
		cfg.URLForDB("scratch_1"))
	assert.Equal(t, "postgres://app%40corp@127.0.0.1:6543/app_test?sslmode=disable", cfg.connectionURL("app_test", false))
}

func TestPostgresContainerNameIsStablePerRepository(t *testing.T) {
	a := PostgresConfig{RepoRoot: "/work/repo-a"}
	b := PostgresConfig{RepoRoot: "/work/repo-b"}

	assert.Regexp(t, `^magex-pg-[0-9a-f]{12}$`, a.ContainerName())
	assert.Equal(t, a.ContainerName(), PostgresConfig{RepoRoot: "/work/repo-a", Port: 1}.ContainerName())
	assert.NotEqual(t, a.ContainerName(), b.ContainerName())
}

func TestPostgresContainerNameResolvesSymlinks(t *testing.T) {
	if runtime.GOOS == OSWindows {
		t.Skip("symlinks need extra privileges on Windows")
	}
	clearPostgresEnv(t)
	target := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(target, link))

	viaReal, err := loadPostgresConfig(target)
	require.NoError(t, err)
	viaLink, err := loadPostgresConfig(link)
	require.NoError(t, err)
	assert.Equal(t, viaReal.ContainerName(), viaLink.ContainerName())
}

func TestPostgresFingerprintTracksSettingsAndInitSQL(t *testing.T) {
	root := t.TempDir()
	pgWriteFile(t, root, "init.sql", "CREATE TABLE a (id int);")
	cfg := pgTestConfig(t)
	cfg.RepoRoot = root
	cfg.InitSQL = []string{"init.sql"}

	base, err := cfg.fingerprint()
	require.NoError(t, err)
	assert.Len(t, base, postgresFingerprintLength)

	same, err := cfg.fingerprint()
	require.NoError(t, err)
	assert.Equal(t, base, same)

	changed := cfg
	changed.Port = 5433
	changedFP, err := changed.fingerprint()
	require.NoError(t, err)
	assert.NotEqual(t, base, changedFP)

	// The password is never hashed; postgres:up compares it with the
	// container's POSTGRES_PASSWORD instead.
	otherPassword := cfg
	otherPassword.Password = "another-password"
	passwordFP, err := otherPassword.fingerprint()
	require.NoError(t, err)
	assert.Equal(t, base, passwordFP, "the fingerprint does not depend on the password")

	withExtension := cfg
	withExtension.Extensions = []string{"pgcrypto"}
	extensionFP, err := withExtension.fingerprint()
	require.NoError(t, err)
	assert.NotEqual(t, base, extensionFP)

	pgWriteFile(t, root, "init.sql", "CREATE TABLE b (id int);")
	editedFP, err := cfg.fingerprint()
	require.NoError(t, err)
	assert.NotEqual(t, base, editedFP)

	require.NoError(t, os.Remove(filepath.Join(root, "init.sql")))
	_, err = cfg.fingerprint()
	require.Error(t, err)
}

func TestPostgresIdentifierQuotingAndValidation(t *testing.T) {
	assert.Equal(t, `"pgcrypto"`, quotePostgresIdentifier("pgcrypto"))
	assert.Equal(t, `"uuid-ossp"`, quotePostgresIdentifier("uuid-ossp"))
	assert.Equal(t, `"a""b"`, quotePostgresIdentifier(`a"b`))
	assert.Equal(t, "SET client_min_messages = warning;\nCREATE EXTENSION IF NOT EXISTS \"pgcrypto\";\nCREATE EXTENSION IF NOT EXISTS \"uuid-ossp\";\n",
		createExtensionsSQL([]string{"pgcrypto", "uuid-ossp"}))

	for _, name := range []string{"scratch", "_tmp", "migrate_check_1", strings.Repeat("a", 63)} {
		require.NoError(t, validatePostgresIdentifier(name), name)
	}
	for _, name := range []string{"", "Scratch", "1db", "a-b", `a"b`, "a b", "a;b", strings.Repeat("a", 64)} {
		require.ErrorIs(t, validatePostgresIdentifier(name), errPostgresIdentifier, name)
	}
}

func TestParsePostgresTestArgs(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    postgresTestOptions
		wantErr bool
	}{
		{name: "defaults", args: nil, want: postgresTestOptions{target: "test"}},
		{name: "race target", args: []string{"target=test:race"}, want: postgresTestOptions{target: "test:race"}},
		{name: "mixed case target", args: []string{"target=test:fuzzShort"}, want: postgresTestOptions{target: "test:fuzzShort"}},
		{name: "bare keep", args: []string{"keep"}, want: postgresTestOptions{target: "test", keep: true}},
		{name: "keep true", args: []string{"keep=true"}, want: postgresTestOptions{target: "test", keep: true}},
		{name: "keep false", args: []string{"keep=false"}, want: postgresTestOptions{target: "test"}},
		{
			name: "passthrough in order",
			args: []string{"target=test:run", "name=TestStore", "keep=yes", "pkg=./internal/store", "-v"},
			want: postgresTestOptions{target: "test:run", keep: true, args: []string{"name=TestStore", "pkg=./internal/store", "-v"}},
		},
		{name: "non-test target", args: []string{"target=release"}, wantErr: true},
		{name: "recursive target", args: []string{"target=postgres:test"}, wantErr: true},
		{name: "target with shell characters", args: []string{"target=test;rm"}, wantErr: true},
		{name: "empty target", args: []string{"target="}, wantErr: true},
		{name: "keep not a boolean", args: []string{"keep=maybe"}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parsePostgresTestArgs(tt.args)
			if tt.wantErr {
				require.ErrorIs(t, err, errPostgresTestArg)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestPsqlErrorLine(t *testing.T) {
	stderr := "NOTICE:  extension \"pgcrypto\" already exists, skipping\n" +
		"psql:<stdin>:3: ERROR:  syntax error at or near \"SELEC\"\nLINE 1: SELEC broken;\n        ^\n"
	assert.Equal(t, `psql:<stdin>:3: ERROR:  syntax error at or near "SELEC"`, psqlErrorLine(stderr))
	assert.Equal(t, "could not translate host name", psqlErrorLine("warning\ncould not translate host name\n"))
	assert.Empty(t, psqlErrorLine(""))
}

func TestHealthTimeoutSeconds(t *testing.T) {
	assert.Equal(t, "1", healthTimeoutSeconds(0))
	assert.Equal(t, "1", healthTimeoutSeconds(300*time.Millisecond))
	assert.Equal(t, "5", healthTimeoutSeconds(5*time.Second))
	assert.Equal(t, "6", healthTimeoutSeconds(5*time.Second+time.Millisecond))
}

func TestPostgresNamespaceRejectsInvalidSettingsBeforeRunningAnything(t *testing.T) {
	clearPostgresEnv(t)
	t.Chdir(t.TempDir())
	t.Setenv(EnvPostgresPort, "0")

	require.ErrorIs(t, Postgres{}.Up(), errEnvValueInvalid)
	require.ErrorIs(t, Postgres{}.Down(), errEnvValueInvalid)
	require.ErrorIs(t, Postgres{}.Setup(), errEnvValueInvalid)
	require.ErrorIs(t, Postgres{}.Test(), errEnvValueInvalid)
	require.ErrorIs(t, Postgres{}.Test("target=deploy"), errPostgresTestArg)
}

func TestPostgresSQLHelpersValidateInputBeforeRunningAnything(t *testing.T) {
	cfg := pgTestConfig(t)

	require.ErrorIs(t, ExecSQL(t.Context(), cfg, "", nil), errPostgresSQLReaderNil)
	require.ErrorIs(t, ExecSQL(t.Context(), cfg, "bad name", strings.NewReader("SELECT 1;")), errPostgresIdentifier)
	require.ErrorIs(t, CreateDatabase(t.Context(), cfg, "Scratch"), errPostgresIdentifier)
	require.ErrorIs(t, DropDatabase(t.Context(), cfg, "scratch-1"), errPostgresIdentifier)
	for _, name := range []string{cfg.Database, "postgres", "template0", "template1"} {
		require.ErrorIs(t, DropDatabase(t.Context(), cfg, name), errPostgresProtectedDB, name)
	}
}

// TestPostgresHelperProcess is the child process of the runPostgresCommand
// tests. It does nothing unless MAGE_X_PG_TEST_HELPER=1.
func TestPostgresHelperProcess(t *testing.T) {
	if os.Getenv(pgHelperEnv) != "1" {
		return
	}
	stdin, err := io.ReadAll(os.Stdin)
	require.NoError(t, err)
	var extra []string
	for i, arg := range os.Args {
		if arg == "--" {
			extra = os.Args[i+1:]
			break
		}
	}
	_, err = fmt.Fprintf(os.Stdout, "stdin=%s|value=%s|args=%s\n", stdin, os.Getenv("PG_HELPER_VALUE"), strings.Join(extra, ","))
	require.NoError(t, err)
}

func TestRunPostgresCommandPassesStdinEnvAndArgsWithoutShell(t *testing.T) {
	var out strings.Builder
	err := runPostgresCommand(t.Context(), pgCommand{
		name:   os.Args[0],
		args:   []string{"-test.run=^TestPostgresHelperProcess$", "--", "a b", "*", "$HOME"},
		env:    []string{pgHelperEnv + "=1", "PG_HELPER_VALUE=x y"},
		stdin:  strings.NewReader("SELECT 'it''s';"),
		stdout: &out,
		stderr: &out,
	})
	require.NoError(t, err)
	assert.Contains(t, out.String(), "stdin=SELECT 'it''s';|value=x y|args=a b,*,$HOME")
}

func TestRunPostgresCommandRejectsUnsafeInput(t *testing.T) {
	err := runPostgresCommand(t.Context(), pgCommand{name: "never-run", args: []string{"ok", "a;b"}})
	require.ErrorIs(t, err, errPostgresArgRejected)
	assert.Contains(t, err.Error(), "argument 2")

	err = runPostgresCommand(t.Context(), pgCommand{name: "never-run", env: []string{"1BAD=x"}})
	require.ErrorIs(t, err, errCommandEnvInvalid)
}

func TestRunPostgresCommandReportsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	err := runPostgresCommand(ctx, pgCommand{
		name: os.Args[0],
		args: []string{"-test.run=^TestPostgresHelperProcess$"},
		env:  []string{pgHelperEnv + "=1"},
	})
	require.ErrorIs(t, err, context.Canceled)
}

// pgProbeServer starts a loopback server that reads one SSLRequest per
// connection and answers with reply; an empty reply closes the connection
// without answering, like Docker's port proxy with nothing behind it.
func pgProbeServer(t *testing.T, reply string) (string, <-chan string) {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, listener.Close()) })

	received := make(chan string, 8)
	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			pgProbeServe(conn, reply, received)
		}
	}()
	return listener.Addr().String(), received
}

// pgProbeServe answers one probe connection. Write and close errors only
// change what the probe under test sees, which the tests assert on.
func pgProbeServe(conn net.Conn, reply string, received chan<- string) {
	defer func() {
		if closeErr := conn.Close(); closeErr != nil {
			return
		}
	}()
	request := make([]byte, len(postgresSSLRequest))
	if _, err := io.ReadFull(conn, request); err != nil {
		return
	}
	received <- string(request)
	if reply == "" {
		return
	}
	if _, err := io.WriteString(conn, reply); err != nil {
		return
	}
}

func TestProbePostgres(t *testing.T) {
	for _, reply := range []string{"N", "S"} {
		t.Run("server answers "+reply, func(t *testing.T) {
			address, received := pgProbeServer(t, reply)

			require.NoError(t, probePostgres(t.Context(), address, time.Second))
			assert.Equal(t, "\x00\x00\x00\x08\x04\xd2\x16\x2f", <-received, "sends an SSLRequest")
		})
	}

	t.Run("proxy accepts and closes", func(t *testing.T) {
		address, _ := pgProbeServer(t, "")

		err := probePostgres(t.Context(), address, time.Second)
		require.ErrorIs(t, err, errPostgresProbe)
		assert.Contains(t, err.Error(), "no reply to an SSLRequest")
	})

	t.Run("not postgres", func(t *testing.T) {
		address, _ := pgProbeServer(t, "HTTP/1.1 400 Bad Request\r\n")

		err := probePostgres(t.Context(), address, time.Second)
		require.ErrorIs(t, err, errPostgresProbe)
		assert.Contains(t, err.Error(), "unexpected reply 'H'")
	})

	t.Run("nothing listening", func(t *testing.T) {
		listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
		require.NoError(t, err)
		address := listener.Addr().String()
		require.NoError(t, listener.Close())

		require.Error(t, probePostgres(t.Context(), address, time.Second))
	})
}

func TestSleepContext(t *testing.T) {
	require.NoError(t, sleepContext(t.Context(), time.Millisecond))
	require.NoError(t, sleepContext(t.Context(), 0))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, sleepContext(ctx, time.Hour), context.Canceled)
	require.ErrorIs(t, sleepContext(ctx, 0), context.Canceled)
}
