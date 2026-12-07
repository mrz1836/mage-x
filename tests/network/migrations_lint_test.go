//go:build integration
// +build integration

package network

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mrz1836/mage-x/pkg/mage"
)

// Migrations used by the squawk tests. The safe one passes squawk's default
// rules; the unsafe one builds an index without CONCURRENTLY and changes a
// column type.
const (
	safeMigration = "CREATE TABLE IF NOT EXISTS widgets (\n    id bigint PRIMARY KEY,\n    name text NOT NULL\n);\n"

	unsafeMigration = "-- add an index and widen a column\n" +
		"CREATE INDEX widgets_name_idx ON widgets (name);\n\n" +
		"ALTER TABLE widgets ALTER COLUMN name TYPE varchar(255);\n"
)

// lintRepo is a temporary git repository for the migrations:lint tests.
type lintRepo struct {
	dir string
}

// newLintRepo creates an isolated git repository, makes it the working
// directory, and clears every setting that could change what is linted.
func newLintRepo(t *testing.T) lintRepo {
	t.Helper()
	gitconfig := filepath.Join(t.TempDir(), "gitconfig")
	require.NoError(t, os.WriteFile(gitconfig, []byte(
		"[user]\n\tname = Test User\n\temail = test@example.com\n[init]\n\tdefaultBranch = master\n[commit]\n\tgpgsign = false\n",
	), 0o600))
	// A hook can export GIT_DIR and friends; git treats an empty value as an
	// error, so they are unset (t.Setenv first, so they are restored).
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "GIT_") {
			t.Setenv(name, "")
			require.NoError(t, os.Unsetenv(name))
		}
	}
	t.Setenv("GIT_CONFIG_GLOBAL", gitconfig)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, name := range []string{
		"GITHUB_BASE_REF", "GITHUB_EVENT_NAME", "GITHUB_EVENT_PATH",
		mage.EnvBaseRef, mage.EnvMigrationPaths, mage.EnvMigrationLintChangedOnly, mage.EnvSquawkConfig,
		mage.EnvSquawkPGVersion, mage.EnvPostgresImage,
	} {
		t.Setenv(name, "")
	}

	repo := lintRepo{dir: t.TempDir()}
	repo.git(t, "init", "-q")
	t.Chdir(repo.dir)
	return repo
}

// git runs git in the repository and returns its trimmed output.
func (r lintRepo) git(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // G204: the test chooses every argument
	cmd.Dir = r.dir
	out, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "git %s: %s", strings.Join(args, " "), out)
	return strings.TrimSpace(string(out))
}

// commit writes files (slash path to content) and commits them, returning the commit.
func (r lintRepo) commit(t *testing.T, files map[string]string) string {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(r.dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		r.git(t, "add", "--", name)
	}
	r.git(t, "commit", "-q", "-m", "migrations")
	return r.git(t, "rev-parse", "HEAD")
}

// lintWithOutput runs migrations:lint with stdout redirected to a file and
// returns what it printed, so the test sees exactly what CI would.
func lintWithOutput(t *testing.T, args ...string) (string, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stdout")
	file, err := os.Create(path) //nolint:gosec // G304: test temp file
	require.NoError(t, err)

	stdout := os.Stdout
	os.Stdout = file
	lintErr := mage.Migrations{}.Lint(args...)
	os.Stdout = stdout
	require.NoError(t, file.Close())

	out, err := os.ReadFile(path) //nolint:gosec // G304: test temp file
	require.NoError(t, err)
	return string(out), lintErr
}

// writeSquawkConfig writes the repository's .squawk.toml for one subtest.
func writeSquawkConfig(t *testing.T, repo lintRepo, content string) {
	t.Helper()
	path := filepath.Join(repo.dir, ".squawk.toml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	t.Cleanup(func() { assert.NoError(t, os.Remove(path)) })
}

// requireSquawkPlatform skips the test where squawk publishes no binary.
func requireSquawkPlatform(t *testing.T) {
	t.Helper()
	if _, ok := mage.SquawkBinary().Assets[runtime.GOOS+"/"+runtime.GOARCH]; !ok {
		t.Skipf("squawk publishes no asset for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
}

// TestMigrationsLintWithRealSquawk runs migrations:lint with the pinned squawk
// on a repository whose base holds a safe migration and whose HEAD adds an
// unsafe one, as a pull request would.
func TestMigrationsLintWithRealSquawk(t *testing.T) {
	requireNetworkTests(t)
	requireSquawkPlatform(t)
	t.Setenv(mage.SquawkBinary().VersionEnv(), "")
	t.Setenv(mage.SquawkBinary().SHA256Env(runtime.GOOS, runtime.GOARCH), "")

	repo := newLintRepo(t)
	base := repo.commit(t, map[string]string{"db/migrations/001_create_widgets.sql": safeMigration})
	repo.commit(t, map[string]string{"db/migrations/002_index_and_type.sql": unsafeMigration})
	summary := filepath.Join(t.TempDir(), "summary.md")
	t.Setenv("GITHUB_ACTIONS", "true")
	t.Setenv("GITHUB_STEP_SUMMARY", summary)
	t.Setenv(mage.EnvBaseRef, base)

	t.Run("changed-only lints only the new unsafe migration", func(t *testing.T) {
		out, err := lintWithOutput(t)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "squawk found problems in the migrations")

		assert.Contains(t, out, "Linting 1 migration file(s):\n  db/migrations/002_index_and_type.sql\n")
		assert.NotContains(t, out, "001_create_widgets.sql")
		assert.Contains(t, out, "--pg-version=18.7 (PostgreSQL version from the MAGE_X_POSTGRES_IMAGE tag)")
		assert.Contains(t, out,
			"::error file=db/migrations/002_index_and_type.sql,line=2,col=1,title=squawk/require-concurrent-index-creation::during normal index creation")
		assert.Contains(t, out, "title=squawk/changing-column-type::changing a column type rewrites the table")
		assert.Contains(t, out, "db/migrations/002_index_and_type.sql:4:39: error: [squawk/changing-column-type]")

		data, readErr := os.ReadFile(summary) //nolint:gosec // G304: test temp file
		require.NoError(t, readErr)
		assert.Contains(t, string(data), "| db/migrations/002_index_and_type.sql | 2 | require-concurrent-index-creation |")
		assert.Contains(t, string(data), "| db/migrations/002_index_and_type.sql | 4 | changing-column-type |")
	})

	t.Run("the safe migration passes on its own", func(t *testing.T) {
		t.Setenv(mage.EnvMigrationPaths, "db/migrations/001_*.sql")

		out, err := lintWithOutput(t, "all=true")
		require.NoError(t, err)
		assert.Contains(t, out, "Linting 1 migration file(s):\n  db/migrations/001_create_widgets.sql\n")
		assert.Contains(t, out, "migrations:lint: squawk found no problems in 1 migration file(s)\n")
		assert.NotContains(t, out, "::error")
	})

	t.Run("nothing changed passes with a notice", func(t *testing.T) {
		t.Setenv(mage.EnvBaseRef, "HEAD")

		out, err := lintWithOutput(t)
		require.NoError(t, err)
		assert.Contains(t, out, "::notice::migrations:lint: no migration files were added or modified since")
		assert.NotContains(t, out, "Linting")
	})

	t.Run("squawk config and pg version reach squawk", func(t *testing.T) {
		config := filepath.Join(repo.dir, "squawk.toml")
		require.NoError(t, os.WriteFile(config, []byte(
			"excluded_rules = [\"require-concurrent-index-creation\", \"changing-column-type\", \"prefer-robust-stmts\",\n"+
				"  \"require-lock-timeout\", \"require-statement-timeout\", \"prefer-text-field\"]\n",
		), 0o600))
		t.Setenv(mage.EnvSquawkConfig, "squawk.toml")
		t.Setenv(mage.EnvSquawkPGVersion, "17")

		out, err := lintWithOutput(t)
		require.NoError(t, err)
		assert.Contains(t, out, "--config="+config)
		assert.Contains(t, out, "--pg-version=17 (PostgreSQL version from MAGE_X_SQUAWK_PG_VERSION)")
		assert.Contains(t, out, "squawk found no problems in 1 migration file(s)")
	})

	t.Run("excluded_paths covering every file is reported, not passed as clean", func(t *testing.T) {
		writeSquawkConfig(t, repo, "excluded_paths = [\"db/migrations/002_index_and_type.sql\"]\n")

		out, err := lintWithOutput(t)
		require.NoError(t, err)
		assert.Contains(t, out, "::notice::migrations:lint: squawk linted none of the 1 selected migration file(s): excluded_paths in the squawk config covers them all")
		assert.NotContains(t, out, "no problems")
	})

	t.Run("excluded_paths covering some files is counted", func(t *testing.T) {
		writeSquawkConfig(t, repo, "excluded_paths = [\"db/migrations/002_index_and_type.sql\"]\n")

		out, err := lintWithOutput(t, "all=true")
		require.NoError(t, err)
		assert.Contains(t, out, "migrations:lint: squawk checked 1 of 2 migration file(s); 1 excluded by excluded_paths in the squawk config\n")
		assert.Contains(t, out, "migrations:lint: squawk found no problems in 1 migration file(s)\n")
	})

	// The subtests below commit more migrations, so they run last and select
	// their files with MAGE_X_MIGRATION_PATHS and all=true.
	t.Run("pg_version in .squawk.toml wins over the image tag", func(t *testing.T) {
		writeSquawkConfig(t, repo, "pg_version = \"10.0\"\n")
		t.Setenv(mage.EnvMigrationPaths, "db/migrations/9*.sql")
		repo.commit(t, map[string]string{"db/migrations/900_default.sql": "SET lock_timeout = '2s';\nSET statement_timeout = '5s';\n" +
			"ALTER TABLE widgets ADD COLUMN IF NOT EXISTS created_at timestamptz DEFAULT now();\n"})

		out, err := lintWithOutput(t, "all=true")
		require.Error(t, err, "adding a column with a default rewrites the table before PostgreSQL 11")
		assert.Contains(t, out, "(PostgreSQL version from pg_version in "+filepath.Join(repo.dir, ".squawk.toml")+")")
		assert.NotContains(t, out, "--pg-version=")
		assert.Contains(t, out, "[squawk/adding-field-with-default]")
	})

	t.Run("glob characters in file names lint the named file", func(t *testing.T) {
		t.Setenv(mage.EnvMigrationPaths, "db/migrations/0003_*.sql")
		repo.commit(t, map[string]string{
			"db/migrations/0003_[x].sql":   unsafeMigration,
			"db/migrations/0003_x.sql":     safeMigration,
			"db/migrations/0003_a>b;c.sql": safeMigration,
		})

		out, err := lintWithOutput(t, "all=true")
		require.Error(t, err)
		assert.Contains(t, out, "db/migrations/0003_[x].sql:2:1: error: [squawk/require-concurrent-index-creation]",
			"without escaping, squawk would read 0003_[x].sql as a pattern and lint 0003_x.sql instead")
		assert.Contains(t, out, "  db/migrations/0003_a>b;c.sql\n", "shell metacharacters in a name are passed to squawk as written")
		assert.Contains(t, out, "squawk found 7 problem(s) in 1 migration file(s)", "only the unsafe file has problems")
	})
}
