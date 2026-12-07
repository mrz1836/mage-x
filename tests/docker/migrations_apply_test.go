//go:build integration
// +build integration

package docker

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mrz1836/mage-x/pkg/common/env"
	"github.com/mrz1836/mage-x/pkg/mage"
)

// Environment of the migrate runner helper process. The runner is this test
// binary: MAGE_X_MIGRATE_COMMAND runs it with -test.run selecting
// TestMigrateRunnerHelperProcess, and it inherits these from the test.
const (
	envMigrateRunner          = "MAGE_X_MIGRATE_RUNNER"
	envMigrateRunnerContainer = "MAGE_X_MIGRATE_RUNNER_CONTAINER"
	envMigrateRunnerLog       = "MAGE_X_MIGRATE_RUNNER_LOG"

	// envMigrateRunnerNoop makes the runner exit successfully without doing
	// anything, like a command that ignores DATABASE_URL; set to "release",
	// it does so only in the release worktree.
	envMigrateRunnerNoop = "MAGE_X_MIGRATE_RUNNER_NOOP"

	// envMigrateRunnerOldBookkeeping makes the runner in the release worktree
	// create its schema_migrations table with an extra column, like an older
	// version of a migration tool.
	envMigrateRunnerOldBookkeeping = "MAGE_X_MIGRATE_RUNNER_OLD_BOOKKEEPING"

	// releaseWorktreeName is the base name of the directory WithWorktree
	// checks a release out into.
	releaseWorktreeName = "tree"
)

// TestMigrateRunnerHelperProcess is a tiny migration tool: it applies the
// pending db/migrations/*.sql files of its working directory, in name order,
// to the database in DATABASE_URL, recording each in schema_migrations. It
// runs psql inside the postgres:up container and appends one line per run to
// the log file, including the base name of $PWD so the test can check that
// PWD follows the working directory. It does nothing unless
// MAGE_X_MIGRATE_RUNNER=1.
func TestMigrateRunnerHelperProcess(t *testing.T) {
	if os.Getenv(envMigrateRunner) != "1" {
		return
	}
	wd, err := os.Getwd()
	require.NoError(t, err)
	inRelease := filepath.Base(wd) == releaseWorktreeName
	if noop := os.Getenv(envMigrateRunnerNoop); noop == "1" || (noop == "release" && inRelease) {
		return
	}
	require.NoError(t, env.LoadEnvFiles(), "load the repository's .env like a nested magex")
	dsn, err := url.Parse(os.Getenv("DATABASE_URL"))
	require.NoError(t, err)
	db := strings.TrimPrefix(dsn.Path, "/")
	container := os.Getenv(envMigrateRunnerContainer)

	bookkeeping := "CREATE TABLE IF NOT EXISTS schema_migrations (version text PRIMARY KEY);\n"
	if inRelease && os.Getenv(envMigrateRunnerOldBookkeeping) == "1" {
		bookkeeping = "CREATE TABLE IF NOT EXISTS schema_migrations (version text PRIMARY KEY, applied_by text);\n"
	}
	runnerPsql(t, container, db, bookkeeping)
	applied := make(map[string]bool)
	for _, version := range strings.Fields(runnerPsql(t, container, db, "SELECT version FROM schema_migrations;\n", "-At")) {
		applied[version] = true
	}

	files, err := filepath.Glob(filepath.Join("db", "migrations", "*.sql"))
	require.NoError(t, err)
	sort.Strings(files)
	var ran []string
	for _, file := range files {
		version := filepath.Base(file)
		if applied[version] {
			continue
		}
		body, readErr := os.ReadFile(file) //nolint:gosec // G304: a migration file of the test repository
		require.NoError(t, readErr)
		runnerPsql(t, container, db, "BEGIN;\n"+string(body)+
			"\nINSERT INTO schema_migrations (version) VALUES ('"+version+"');\nCOMMIT;\n")
		ran = append(ran, version)
	}

	logLine := fmt.Sprintf("dir=%s pwd=%s db=%s applied=%s\n", filepath.Base(wd), filepath.Base(os.Getenv("PWD")), db, strings.Join(ran, ","))
	logFile, err := os.OpenFile(os.Getenv(envMigrateRunnerLog), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // G304: test temp file
	require.NoError(t, err)
	_, err = logFile.WriteString(logLine)
	require.NoError(t, err)
	require.NoError(t, logFile.Close())
}

// runnerPsql pipes sql to psql in container against db and returns stdout.
// psql's errors go to stderr, so magex streams them like a real tool's.
func runnerPsql(t *testing.T, container, db, sql string, extra ...string) string {
	t.Helper()
	args := append([]string{"exec", "-i", container, "psql", "-X", "-q", "-v", "ON_ERROR_STOP=1", "-U", "test", "-d", db}, extra...)
	cmd := exec.CommandContext(t.Context(), "docker", args...) //nolint:gosec // G204: fixed docker command with test-controlled arguments
	cmd.Stdin = strings.NewReader(sql)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	require.NoError(t, err, "psql in %s against %s failed", container, db)
	return string(out)
}

// migrateRepo is a temporary git repository with migrations.
type migrateRepo struct {
	dir string
}

// git runs git in the repository and returns its trimmed output.
func (r migrateRepo) git(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // G204: the test chooses every argument
	cmd.Dir = r.dir
	out, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "git %s: %s", strings.Join(args, " "), out)
	return strings.TrimSpace(string(out))
}

// dropLastCommit resets the repository to the previous commit. It runs from
// t.Cleanup.
func (r migrateRepo) dropLastCommit(t *testing.T) {
	t.Helper()
	r.gitDetached(t, "reset", "-q", "--hard", "HEAD~1")
}

// gitDetached runs git like git, on a context that is not canceled, for use
// in t.Cleanup, where t.Context() is already done.
func (r migrateRepo) gitDetached(t *testing.T, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "git", args...) //nolint:gosec // G204: the test chooses every argument
	cmd.Dir = r.dir
	out, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "git %s: %s", strings.Join(args, " "), out)
}

// commit writes the migrations and commits them.
func (r migrateRepo) commit(t *testing.T, message string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(r.dir, "db", "migrations", name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}
	r.git(t, "add", "--all")
	r.git(t, "commit", "-q", "-m", message)
}

// readLines returns the non-empty lines of the file at path, or nil when it
// does not exist yet.
func readLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // G304: test temp file
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	return strings.Fields(strings.ReplaceAll(string(data), " ", "|"))
}

// TestMigrationsApplyWithRealPostgres runs migrations:apply against a real
// PostgreSQL started by postgres:up, with a tiny migration runner, in a git
// repository whose v0.1.0 release has one migration. It checks a passing fresh
// and upgrade run, a broken migration, and an edited released migration that
// only the upgrade check catches; scratch databases never outlive a run.
func TestMigrationsApplyWithRealPostgres(t *testing.T) {
	requireDockerTests(t)

	isolateGit(t)
	repo := migrateRepo{dir: t.TempDir()}
	repo.git(t, "init", "-q")
	// A committed .env that points elsewhere, as many services have. The
	// runner loads env files like a nested magex would; MAGE_X_ENV_PRESERVE,
	// which migrations:apply sets, must keep the scratch URL.
	require.NoError(t, os.WriteFile(filepath.Join(repo.dir, ".env"),
		[]byte("DATABASE_URL=postgres://test:test@127.0.0.1:1/not_the_scratch_db?sslmode=disable\n"), 0o600))
	// v0.0.1 predates the migrations.
	require.NoError(t, os.WriteFile(filepath.Join(repo.dir, "README.md"), []byte("service\n"), 0o600))
	repo.git(t, "add", "--all")
	repo.git(t, "commit", "-q", "-m", "initial")
	repo.git(t, "tag", "v0.0.1")
	repo.commit(t, "create widgets", map[string]string{
		"001_create_widgets.sql": "CREATE TABLE widgets (id bigint PRIMARY KEY, name text NOT NULL);\n",
	})
	repo.git(t, "tag", "v0.1.0")
	repo.commit(t, "add color", map[string]string{
		"002_add_color.sql": "ALTER TABLE widgets ADD COLUMN color text;\n",
	})
	t.Chdir(repo.dir)

	runnerLog := filepath.Join(t.TempDir(), "runner.log")
	summary := filepath.Join(t.TempDir(), "summary.md")
	exe, err := os.Executable()
	require.NoError(t, err)
	settings := map[string]string{
		mage.EnvPostgresImage: "", mage.EnvPostgresDB: "", mage.EnvPostgresUser: "", mage.EnvPostgresPassword: "",
		mage.EnvPostgresPort: strconv.Itoa(freePort(t)), mage.EnvPostgresExtensions: "pgcrypto", mage.EnvPostgresInitSQL: "",
		mage.EnvPostgresInitDBArgs: "", mage.EnvPostgresURLEnv: "", mage.EnvPostgresHealthRetries: "60",
		mage.EnvPostgresHealthInterval: "1", mage.EnvPostgresHealthTimeout: "5", mage.EnvPostgresContainer: "",
		mage.EnvMigrateCommand: "'" + exe + "' -test.run=^TestMigrateRunnerHelperProcess$",
		mage.EnvMigrateBaseRef: "", mage.EnvMigrateTimeout: "2m",
		mage.EnvBaseRef: "", "GITHUB_BASE_REF": "", "GITHUB_EVENT_NAME": "", "GITHUB_EVENT_PATH": "",
		"GITHUB_ACTIONS": "true", "GITHUB_ENV": filepath.Join(t.TempDir(), "github_env"), "GITHUB_STEP_SUMMARY": summary,
		envMigrateRunner: "1", envMigrateRunnerLog: runnerLog,
	}
	for name, value := range settings {
		t.Setenv(name, value)
	}
	// Unset, not empty: an empty list would exclude no table.
	t.Setenv(mage.EnvMigrateSchemaExclude, "")
	require.NoError(t, os.Unsetenv(mage.EnvMigrateSchemaExclude))

	cfg, err := mage.LoadPostgresConfig()
	require.NoError(t, err)
	container := cfg.ContainerName()
	t.Setenv(envMigrateRunnerContainer, container)
	t.Cleanup(func() {
		cleanup := exec.CommandContext(context.Background(), "docker", "rm", "--force", "--volumes", container) //nolint:gosec // G204: fixed docker command with a magex container name
		if out, rmErr := cleanup.CombinedOutput(); rmErr != nil {
			t.Logf("docker rm %s: %v: %s", container, rmErr, out)
		}
	})
	require.NoError(t, mage.Postgres{}.Up())

	scratchDatabases := func() string {
		return psqlInContainer(t, container, "test", "SELECT string_agg(datname, ',') FROM pg_database WHERE datname LIKE 'magex_migrate%'")
	}
	repoName := filepath.Base(cfg.RepoRoot)

	inRepo := "dir=" + repoName + "|pwd=" + repoName
	inWorktree := "dir=tree|pwd=tree"

	t.Run("fresh, upgrade from v0.1.0, and schema comparison pass", func(t *testing.T) {
		require.NoError(t, os.WriteFile(runnerLog, nil, 0o600))
		require.NoError(t, mage.Migrations{}.Apply())

		assert.Equal(t, []string{
			inRepo + "|db=magex_migrate_fresh|applied=001_create_widgets.sql,002_add_color.sql",
			inWorktree + "|db=magex_migrate_upgrade|applied=001_create_widgets.sql",
			inRepo + "|db=magex_migrate_upgrade|applied=002_add_color.sql",
		}, readLines(t, runnerLog), "the upgrade applies v0.1.0's migrations from a worktree, with PWD there too, then HEAD's on top")
		assert.Empty(t, scratchDatabases())
		assert.Len(t, strings.Split(repo.git(t, "worktree", "list"), "\n"), 1, "the worktree is removed")

		data, readErr := os.ReadFile(summary) //nolint:gosec // G304: test temp file
		require.NoError(t, readErr)
		assert.Contains(t, string(data), "| fresh | passed |")
		assert.Contains(t, string(data), "| upgrade from v0.1.0 | passed |")
		assert.Contains(t, string(data), "| schema comparison | passed |")
	})

	t.Run("a broken migration fails the fresh phase", func(t *testing.T) {
		require.NoError(t, os.WriteFile(runnerLog, nil, 0o600))
		repo.commit(t, "broken", map[string]string{"003_broken.sql": "ALTER TABLE no_such_table ADD COLUMN x int;\n"})
		t.Cleanup(func() { repo.dropLastCommit(t) })

		err := mage.Migrations{}.Apply()
		require.Error(t, err)
		assert.Equal(t, "migrations:apply: fresh failed while running MAGE_X_MIGRATE_COMMAND: exit status 1", err.Error())
		assert.Empty(t, readLines(t, runnerLog), "the failing run logs nothing")
		assert.Empty(t, scratchDatabases())
	})

	t.Run("a released migration edited with a dependent migration fails the upgrade", func(t *testing.T) {
		require.NoError(t, os.WriteFile(runnerLog, nil, 0o600))
		repo.commit(t, "edit released migration", map[string]string{
			"001_create_widgets.sql": "CREATE TABLE widgets (id bigint PRIMARY KEY, name text NOT NULL, size int);\n",
			"003_index_size.sql":     "CREATE INDEX widgets_size_idx ON widgets (size);\n",
		})
		t.Cleanup(func() { repo.dropLastCommit(t) })

		err := mage.Migrations{}.Apply()
		require.Error(t, err)
		assert.Equal(t, "migrations:apply: upgrade from v0.1.0 failed while applying HEAD's migrations on top of v0.1.0: exit status 1", err.Error())
		assert.Equal(t, []string{
			inRepo + "|db=magex_migrate_fresh|applied=001_create_widgets.sql,002_add_color.sql,003_index_size.sql",
			inWorktree + "|db=magex_migrate_upgrade|applied=001_create_widgets.sql",
		}, readLines(t, runnerLog))
		assert.Empty(t, scratchDatabases())
	})

	t.Run("a released migration edited on its own fails the schema comparison", func(t *testing.T) {
		require.NoError(t, os.WriteFile(runnerLog, nil, 0o600))
		repo.commit(t, "edit released migration", map[string]string{
			"001_create_widgets.sql": "CREATE TABLE widgets (id bigint PRIMARY KEY, name text NOT NULL, size int);\n",
		})
		t.Cleanup(func() { repo.dropLastCommit(t) })

		err := mage.Migrations{}.Apply()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "migrations:apply: schema comparison failed: fresh and upgraded schemas differ: a released migration was edited")
		assert.Equal(t, []string{
			inRepo + "|db=magex_migrate_fresh|applied=001_create_widgets.sql,002_add_color.sql",
			inWorktree + "|db=magex_migrate_upgrade|applied=001_create_widgets.sql",
			inRepo + "|db=magex_migrate_upgrade|applied=002_add_color.sql",
		}, readLines(t, runnerLog), "the migrate tool skips the edited 001 on the upgraded database")
		data, readErr := os.ReadFile(summary) //nolint:gosec // G304: test temp file
		require.NoError(t, readErr)
		assert.Contains(t, string(data), "\n-    size integer,\n", "the step summary shows the column only the fresh schema has")
		assert.Empty(t, scratchDatabases())
	})

	t.Run("a command that ignores DATABASE_URL fails", func(t *testing.T) {
		t.Setenv(envMigrateRunnerNoop, "1")

		err := mage.Migrations{}.Apply()
		require.Error(t, err)
		assert.Equal(t, "migrations:apply: fresh failed while checking the scratch database: the migrate command created no tables in magex_migrate_fresh; "+
			"MAGE_X_MIGRATE_COMMAND must apply the migrations to the database whose URL is in $DATABASE_URL", err.Error())
		assert.Empty(t, scratchDatabases())
	})

	t.Run("the release's command must create tables too", func(t *testing.T) {
		t.Setenv(envMigrateRunnerNoop, "release")

		err := mage.Migrations{}.Apply()
		require.Error(t, err)
		assert.Equal(t, "migrations:apply: upgrade from v0.1.0 failed while checking the scratch database after v0.1.0: "+
			"the migrate command created no tables in magex_migrate_upgrade when run at v0.1.0; "+
			"MAGE_X_MIGRATE_COMMAND must apply the migrations to the database whose URL is in $DATABASE_URL, at v0.1.0 too", err.Error())
		assert.Empty(t, scratchDatabases())
	})

	t.Run("a release without migrations is skipped", func(t *testing.T) {
		t.Setenv(mage.EnvMigrateBaseRef, "v0.0.1")

		require.NoError(t, mage.Migrations{}.Apply())
		data, readErr := os.ReadFile(summary) //nolint:gosec // G304: test temp file
		require.NoError(t, readErr)
		assert.Contains(t, string(data), "| upgrade from v0.0.1 | skipped: v0.0.1 has no migrations | - |")
		assert.Empty(t, scratchDatabases())
	})

	t.Run("MAGE_X_POSTGRES_EXTENSIONS exist in the scratch databases", func(t *testing.T) {
		repo.commit(t, "hash with pgcrypto", map[string]string{
			"003_hashes.sql": "CREATE TABLE hashes (id bigint PRIMARY KEY, h text NOT NULL DEFAULT encode(digest('x', 'sha256'), 'hex'));\n",
		})
		t.Cleanup(func() { repo.dropLastCommit(t) })

		require.NoError(t, mage.Migrations{}.Apply(), "digest() comes from pgcrypto")
	})

	t.Run("a migration tool's bookkeeping table is not compared", func(t *testing.T) {
		t.Setenv(envMigrateRunnerOldBookkeeping, "1")
		require.NoError(t, mage.Migrations{}.Apply(), "schema_migrations is excluded by default")

		t.Setenv(mage.EnvMigrateSchemaExclude, "")
		err := mage.Migrations{}.Apply()
		require.Error(t, err, "with nothing excluded, the old bookkeeping table's extra column differs")
		assert.Contains(t, err.Error(), "schema comparison failed: fresh and upgraded schemas differ")
	})

	t.Run("a release tag on HEAD is not its own upgrade base", func(t *testing.T) {
		require.NoError(t, os.WriteFile(runnerLog, nil, 0o600))
		repo.git(t, "tag", "v0.2.0")
		t.Cleanup(func() { repo.gitDetached(t, "tag", "--delete", "v0.2.0") })

		require.NoError(t, mage.Migrations{}.Apply())
		assert.Equal(t, inWorktree+"|db=magex_migrate_upgrade|applied=001_create_widgets.sql", readLines(t, runnerLog)[1],
			"the upgrade starts from v0.1.0, below HEAD")
	})

	require.NoError(t, mage.Postgres{}.Down())
}

// isolateGit points git at a throwaway global config and unsets variables
// that could redirect it.
func isolateGit(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "GIT_") {
			t.Setenv(name, "")
			require.NoError(t, os.Unsetenv(name))
		}
	}
	gitconfig := filepath.Join(t.TempDir(), "gitconfig")
	require.NoError(t, os.WriteFile(gitconfig, []byte(
		"[user]\n\tname = Test User\n\temail = test@example.com\n[init]\n\tdefaultBranch = master\n"+
			"[commit]\n\tgpgsign = false\n[tag]\n\tgpgsign = false\n[advice]\n\tdetachedHead = false\n",
	), 0o600))
	t.Setenv("GIT_CONFIG_GLOBAL", gitconfig)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}
