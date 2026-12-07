package mage

import (
	"context"
	"errors"
	"fmt"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// errApplyTestFake is returned by fakes that simulate a failing dependency.
var errApplyTestFake = errors.New("fake failure")

const (
	// applyTestRoot is the repository root of the fake applier.
	applyTestRoot = "/repo"

	// applyTestWorktree is the directory the fake WithWorktree hands out.
	applyTestWorktree = "/tmp/magex-worktree-1/tree"

	// applyTestHelperEnv makes TestMigrationsApplyHelperProcess act as a
	// migrate command for the real RunConfiguredCommand test.
	applyTestHelperEnv = "MAGE_X_MIGRATE_TEST_HELPER"

	// applyTestSchema is a schema dump both fake databases return by default.
	applyTestSchema = "--\n-- PostgreSQL database dump\n--\n\n\\restrict KEY\nSET lock_timeout = 0;\n" +
		"CREATE TABLE public.widgets (\n    id bigint NOT NULL\n);\n\n\\unrestrict KEY\n"
)

// Commits the fake resolveCommit returns.
var (
	applyTestHead   = strings.Repeat("h", 40)
	applyTestParent = strings.Repeat("p", 40)
	applyTestOther  = strings.Repeat("c", 40)
)

// applyTestEnv is a migrationsApplier wired to fakes, and what they recorded.
type applyTestEnv struct {
	applier *migrationsApplier
	out     *strings.Builder
	cfg     migrateApplyConfig

	// Inputs the fakes return.
	prefix  string
	base    BaseRef
	hasBase bool
	tag     string
	tables  map[string]int
	schemas map[string]string

	// failRun fails the run with this 1-based index; failDrop fails every
	// drop after the first run.
	failRun      int
	failDrop     bool
	failCheckout bool
	failRemove   bool

	// What the fakes saw, in order: "dial", "drop <db>", "create <db>",
	// "worktree <ref>", "run <dir> <db>", "tables <db>", and "dump <db>".
	calls    []string
	commands []ConfiguredCommand
	tagFrom  string
	runs     int
}

// newApplyTestEnv returns an applier whose server is reachable, whose latest
// release tag below HEAD is v0.1.0, whose migrate command succeeds and
// creates tables, and whose fresh and upgraded schemas match.
func newApplyTestEnv(t *testing.T) *applyTestEnv {
	t.Helper()
	t.Setenv(envGitHubActions, "")
	t.Setenv(envGitHubStepSummary, "")

	env := &applyTestEnv{
		out:     &strings.Builder{},
		cfg:     migrateApplyConfig{command: "go run ./cmd/migrate up", timeout: 3 * time.Minute, schemaCompare: true},
		tag:     "v0.1.0",
		tables:  map[string]int{MigrateFreshDatabase: 2, MigrateUpgradeDatabase: 2},
		schemas: map[string]string{MigrateFreshDatabase: applyTestSchema, MigrateUpgradeDatabase: applyTestSchema},
	}
	pg := PostgresConfig{
		Database: "test", User: "test", Password: "test", Port: 5432, URLEnv: DefaultPostgresURLEnv,
		HealthTimeout: DefaultPostgresHealthTimeout, RepoRoot: applyTestRoot,
	}

	clock := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	env.applier = &migrationsApplier{
		loadPostgres: func() (PostgresConfig, error) { return pg, nil },
		dial: func(_ context.Context, address string, timeout time.Duration) error {
			assert.Equal(t, "127.0.0.1:5432", address)
			assert.Equal(t, DefaultPostgresHealthTimeout, timeout)
			env.calls = append(env.calls, "dial")
			return nil
		},
		createDB: func(_ context.Context, _ PostgresConfig, name string) error {
			env.calls = append(env.calls, "create "+name)
			return nil
		},
		dropDB: func(ctx context.Context, _ PostgresConfig, name string) error {
			// Cleanup runs on a context detached from a canceled caller.
			require.NoError(t, ctx.Err(), "drop %s ran on a done context", name)
			env.calls = append(env.calls, "drop "+name)
			if env.failDrop && env.runs > 0 {
				return errApplyTestFake
			}
			return nil
		},
		countTables: func(_ context.Context, _ PostgresConfig, db string) (int, error) {
			env.calls = append(env.calls, "tables "+db)
			return env.tables[db], nil
		},
		dumpSchema: func(_ context.Context, _ PostgresConfig, db string) (string, error) {
			env.calls = append(env.calls, "dump "+db)
			return env.schemas[db], nil
		},
		runCommand: func(_ context.Context, cmd ConfiguredCommand) error {
			env.runs++
			env.commands = append(env.commands, cmd)
			db := cmd.Env[0][strings.LastIndex(cmd.Env[0], "/")+1 : strings.Index(cmd.Env[0], "?")]
			env.calls = append(env.calls, "run "+cmd.Dir+" "+db)
			if env.runs == env.failRun {
				return fmt.Errorf("%s command %q failed: %w", cmd.Setting, "go", errApplyTestFake)
			}
			return nil
		},
		pathPrefix:  func(context.Context) (string, error) { return env.prefix, nil },
		resolveBase: func(context.Context) (BaseRef, bool, error) { return env.base, env.hasBase, nil },
		resolveCommit: func(_ context.Context, ref string) (string, error) {
			switch ref {
			case migrateHEAD:
				return applyTestHead, nil
			case migrateHEAD + "^":
				return applyTestParent, nil
			}
			return applyTestOther, nil
		},
		latestTag: func(_ context.Context, ref string) (string, bool, error) {
			env.tagFrom = ref
			return env.tag, env.tag != "", nil
		},
		withWorktree: func(_ context.Context, ref string, fn func(dir string) error) error {
			env.calls = append(env.calls, "worktree "+ref)
			if env.failCheckout {
				return errApplyTestFake
			}
			err := fn(applyTestWorktree)
			if env.failRemove {
				return errors.Join(err, errApplyTestFake)
			}
			return err
		},
		now: func() time.Time {
			clock = clock.Add(1500 * time.Millisecond)
			return clock
		},
		out:    actionsOutput{out: env.out, getenv: os.Getenv, random: zeroReader{}},
		stderr: env.out,
	}
	return env
}

// run applies the migrations with the env's settings.
func (e *applyTestEnv) run(ctx context.Context) error {
	return e.applier.apply(ctx, e.cfg)
}

// applyTestSuccessCalls are the calls of a run in which every phase passes.
func applyTestSuccessCalls() []string {
	return []string{
		"dial",
		"drop magex_migrate_fresh", "create magex_migrate_fresh",
		"run /repo magex_migrate_fresh", "tables magex_migrate_fresh",
		"drop magex_migrate_upgrade", "create magex_migrate_upgrade",
		"worktree v0.1.0",
		"run /tmp/magex-worktree-1/tree magex_migrate_upgrade",
		"run /repo magex_migrate_upgrade", "tables magex_migrate_upgrade",
		"dump magex_migrate_fresh", "dump magex_migrate_upgrade",
		"drop magex_migrate_fresh", "drop magex_migrate_upgrade",
	}
}

func TestMigrationsApplyFreshUpgradeAndSchemaSucceed(t *testing.T) {
	env := newApplyTestEnv(t)
	summary := enableGitHubOutput(t)

	require.NoError(t, env.run(t.Context()))
	assert.Equal(t, applyTestSuccessCalls(), env.calls)

	out := env.out.String()
	assert.Contains(t, out, "migrations:apply: upgrade check starts from v0.1.0, the latest release tag reachable from HEAD\n")
	assert.Contains(t, out, "migrations:apply: === fresh: every migration on an empty database (magex_migrate_fresh) ===\n")
	assert.Contains(t, out, "migrations:apply: running `go run ./cmd/migrate up` at HEAD in /repo with DATABASE_URL set to database magex_migrate_fresh\n")
	assert.Contains(t, out, "migrations:apply: fresh passed in 1.5s\n")
	assert.Contains(t, out, "migrations:apply: === upgrade from v0.1.0: the migrations of v0.1.0, then HEAD's, on one database (magex_migrate_upgrade) ===\n")
	assert.Contains(t, out, "migrations:apply: step 1/2: the migrations of v0.1.0, from a temporary worktree\n")
	assert.Contains(t, out, "migrations:apply: running `go run ./cmd/migrate up` at v0.1.0 in /tmp/magex-worktree-1/tree with DATABASE_URL set to database magex_migrate_upgrade\n")
	assert.Contains(t, out, "migrations:apply: step 2/2: HEAD's migrations on top of v0.1.0\n")
	assert.Contains(t, out, "migrations:apply: upgrade from v0.1.0 passed in 1.5s\n")
	assert.Contains(t, out, "migrations:apply: === schema comparison: the fresh and upgraded schemas must match ===\n")
	assert.Contains(t, out, "migrations:apply: schema comparison passed in 1.5s\n")
	assert.Contains(t, out, "migrations:apply: Phase                Result    Duration\n"+
		"migrations:apply: fresh                passed    1.5s\n"+
		"migrations:apply: upgrade from v0.1.0  passed    1.5s\n"+
		"migrations:apply: schema comparison    passed    1.5s\n")
	assert.Contains(t, out, "migrations:apply: dropped scratch database(s) magex_migrate_fresh, magex_migrate_upgrade\n")

	assert.Equal(t, "### Migration apply\n\n| Phase | Result | Duration |\n| --- | --- | --- |\n"+
		"| fresh | passed | 1.5s |\n| upgrade from v0.1.0 | passed | 1.5s |\n| schema comparison | passed | 1.5s |\n", readSummary(t, summary))
}

func TestMigrationsApplySetsDatabaseURLOnlyForTheCommand(t *testing.T) {
	env := newApplyTestEnv(t)
	t.Setenv(DefaultPostgresURLEnv, "postgres://outer@127.0.0.1:5432/app")
	t.Setenv("MAGE_X_ENV_PRESERVE", "")

	require.NoError(t, env.run(t.Context()))
	require.Len(t, env.commands, 3)
	for i, db := range []string{MigrateFreshDatabase, MigrateUpgradeDatabase, MigrateUpgradeDatabase} {
		cmd := env.commands[i]
		assert.Equal(t, EnvMigrateCommand, cmd.Setting)
		assert.Equal(t, "go run ./cmd/migrate up", cmd.Line)
		assert.Equal(t, 3*time.Minute, cmd.Timeout)
		assert.Equal(t, []string{
			"DATABASE_URL=postgres://test:test@127.0.0.1:5432/" + db + "?sslmode=disable",
			"MAGE_X_ENV_PRESERVE=DATABASE_URL",
		}, cmd.Env, "env files a nested loader reads cannot replace the scratch URL")
	}
	assert.Equal(t, "postgres://outer@127.0.0.1:5432/app", os.Getenv(DefaultPostgresURLEnv), "magex's own environment is unchanged")
}

func TestMigrationsApplyKeepsTheExistingEnvPreserveList(t *testing.T) {
	for existing, want := range map[string]string{
		"MAGE_X_POSTGRES_PORT":               "MAGE_X_POSTGRES_PORT,DATABASE_URL",
		"DATABASE_URL, MAGE_X_POSTGRES_PORT": "DATABASE_URL,MAGE_X_POSTGRES_PORT",
	} {
		env := newApplyTestEnv(t)
		env.cfg.freshOnly = true
		t.Setenv("MAGE_X_ENV_PRESERVE", existing)

		require.NoError(t, env.run(t.Context()))
		require.Len(t, env.commands, 1)
		assert.Equal(t, "MAGE_X_ENV_PRESERVE="+want, env.commands[0].Env[1], existing)
	}
}

// TestMigrationsApplyHelperProcess is the migrate command of
// TestMigrationsApplyPassesURLToRealCommand. It does nothing unless
// MAGE_X_MIGRATE_TEST_HELPER=1.
func TestMigrationsApplyHelperProcess(t *testing.T) {
	if os.Getenv(applyTestHelperEnv) != "1" {
		return
	}
	wd, err := os.Getwd()
	require.NoError(t, err)
	_, err = fmt.Fprintf(os.Stdout, "helper url=%s dir=%s preserve=%s\n",
		os.Getenv("MIGRATE_TEST_URL"), filepath.Base(wd), os.Getenv("MAGE_X_ENV_PRESERVE"))
	require.NoError(t, err)
}

func TestMigrationsApplyPassesURLToRealCommand(t *testing.T) {
	env := newApplyTestEnv(t)
	repo := t.TempDir()
	pg := PostgresConfig{
		Database: "test", User: "test", Password: "test", Port: 5432, URLEnv: "MIGRATE_TEST_URL",
		HealthTimeout: DefaultPostgresHealthTimeout, RepoRoot: repo,
	}
	env.applier.loadPostgres = func() (PostgresConfig, error) { return pg, nil }
	env.applier.runCommand = RunConfiguredCommand
	env.cfg = migrateApplyConfig{
		command:   "'" + os.Args[0] + "' -test.run=^TestMigrationsApplyHelperProcess$",
		timeout:   time.Minute,
		freshOnly: true,
	}
	t.Setenv(applyTestHelperEnv, "1")
	t.Setenv("MIGRATE_TEST_URL", "")
	t.Setenv("MAGE_X_ENV_PRESERVE", "")

	require.NoError(t, env.run(t.Context()))
	assert.Contains(t, env.out.String(),
		"helper url=postgres://test:test@127.0.0.1:5432/magex_migrate_fresh?sslmode=disable dir="+filepath.Base(repo)+" preserve=MIGRATE_TEST_URL\n")
	assert.Empty(t, os.Getenv("MIGRATE_TEST_URL"))
	assert.Empty(t, os.Getenv("MAGE_X_ENV_PRESERVE"))
}

func TestMigrationsApplyFreshFailureStopsAndCleansUp(t *testing.T) {
	env := newApplyTestEnv(t)
	summary := enableGitHubOutput(t)
	env.failRun = 1

	err := env.run(t.Context())
	require.ErrorIs(t, err, errMigratePhaseFailed)
	require.ErrorIs(t, err, errApplyTestFake)
	assert.Equal(t, `migrations:apply: fresh failed while running MAGE_X_MIGRATE_COMMAND: MAGE_X_MIGRATE_COMMAND command "go" failed: fake failure`,
		err.Error())
	assert.Equal(t, []string{
		"dial", "drop magex_migrate_fresh", "create magex_migrate_fresh", "run /repo magex_migrate_fresh",
		"drop magex_migrate_fresh",
	}, env.calls)

	out := env.out.String()
	assert.Contains(t, out, "migrations:apply: fresh failed while running MAGE_X_MIGRATE_COMMAND: ")
	assert.Contains(t, out, "(after 1.5s)\n")
	assert.Contains(t, out, "migrations:apply: upgrade            not run   -\n")
	assert.Contains(t, out, "migrations:apply: schema comparison  not run   -\n")
	assert.Contains(t, readSummary(t, summary), "| upgrade | not run: the fresh phase failed | - |\n| schema comparison | not run: an earlier phase failed | - |\n")
}

func TestMigrationsApplyFailureMessagesAreOneSentence(t *testing.T) {
	env := newApplyTestEnv(t)
	commandErr := fmt.Errorf("MAGE_X_MIGRATE_COMMAND command %q failed: %w", "go", exitError(t, 1))
	env.applier.runCommand = func(context.Context, ConfiguredCommand) error { return commandErr }

	err := env.run(t.Context())
	require.ErrorIs(t, err, errMigratePhaseFailed)
	assert.Equal(t, "migrations:apply: fresh failed while running MAGE_X_MIGRATE_COMMAND: exit status 1", err.Error())
	var exitErr *osexec.ExitError
	require.ErrorAs(t, err, &exitErr, "the command's error stays reachable")
}

// exitError returns a real *exec.ExitError with the given exit status.
func exitError(t *testing.T, code int) error {
	t.Helper()
	isolateGitTestEnv(t)
	cmd := osexec.CommandContext(t.Context(), "git", "rev-parse", "--verify", "--quiet", "no-such-ref-for-exit-status") //nolint:gosec // G204: fixed git command
	cmd.Dir = t.TempDir()
	err := cmd.Run()
	var exitErr *osexec.ExitError
	require.ErrorAs(t, err, &exitErr)
	if exitErr.ExitCode() != code {
		t.Skipf("git exited %d, not %d", exitErr.ExitCode(), code)
	}
	return err
}

func TestMigrateFailureReason(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "timeout", err: fmt.Errorf("x: %w", context.DeadlineExceeded), want: "timed out after 2m0s (raise MAGE_X_MIGRATE_TIMEOUT)"},
		{name: "canceled", err: fmt.Errorf("x: %w", context.Canceled), want: "canceled"},
		{name: "missing executable", err: fmt.Errorf("x: %w", &osexec.Error{Name: "goo", Err: osexec.ErrNotFound}), want: "executable not found"},
		{name: "other", err: errApplyTestFake, want: "fake failure"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, migrateFailureReason(tt.err, 2*time.Minute))
		})
	}
}

func TestMigrationsApplyUpgradeFailures(t *testing.T) {
	tests := []struct {
		name      string
		setup     func(env *applyTestEnv)
		wantErr   string
		wantCalls int
	}{
		{
			name:      "old migrations fail",
			setup:     func(env *applyTestEnv) { env.failRun = 2 },
			wantErr:   "migrations:apply: upgrade from v0.1.0 failed while applying the migrations of v0.1.0: ",
			wantCalls: 9,
		},
		{
			name:      "HEAD migrations fail on the old schema",
			setup:     func(env *applyTestEnv) { env.failRun = 3 },
			wantErr:   "migrations:apply: upgrade from v0.1.0 failed while applying HEAD's migrations on top of v0.1.0: ",
			wantCalls: 10,
		},
		{
			name:      "checkout fails",
			setup:     func(env *applyTestEnv) { env.failCheckout = true },
			wantErr:   "migrations:apply: upgrade from v0.1.0 failed while checking out v0.1.0: fake failure",
			wantCalls: 8,
		},
		{
			name:      "worktree removal fails after both steps ran",
			setup:     func(env *applyTestEnv) { env.failRemove = true },
			wantErr:   "migrations:apply: upgrade from v0.1.0 failed while removing the worktree of v0.1.0: fake failure",
			wantCalls: 11,
		},
		{
			name:      "upgrade creates no tables",
			setup:     func(env *applyTestEnv) { env.tables[MigrateUpgradeDatabase] = 0 },
			wantErr:   "migrations:apply: upgrade from v0.1.0 failed while checking the scratch database: ",
			wantCalls: 11,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newApplyTestEnv(t)
			tt.setup(env)

			err := env.run(t.Context())
			require.ErrorIs(t, err, errMigratePhaseFailed)
			assert.Contains(t, err.Error(), tt.wantErr)
			require.Len(t, env.calls, tt.wantCalls+2)
			assert.Equal(t, applyTestSuccessCalls()[:tt.wantCalls], env.calls[:tt.wantCalls])
			assert.Equal(t, []string{"drop magex_migrate_fresh", "drop magex_migrate_upgrade"}, env.calls[tt.wantCalls:],
				"both scratch databases are dropped after a failure")
			assert.NotContains(t, env.calls, "dump magex_migrate_fresh", "schemas are compared only after both phases pass")
		})
	}
}

func TestMigrationsApplyCommandThatIgnoresTheURLFails(t *testing.T) {
	env := newApplyTestEnv(t)
	env.tables[MigrateFreshDatabase] = 0

	err := env.run(t.Context())
	require.ErrorIs(t, err, errMigratePhaseFailed)
	require.ErrorIs(t, err, errMigrateNoTables)
	assert.Equal(t, "migrations:apply: fresh failed while checking the scratch database: the migrate command created no tables in magex_migrate_fresh; "+
		"MAGE_X_MIGRATE_COMMAND must apply the migrations to the database whose URL is in $DATABASE_URL", err.Error())
	assert.NotContains(t, env.calls, "worktree v0.1.0")
}

func TestMigrationsApplyDetectsEditedReleasedMigrations(t *testing.T) {
	env := newApplyTestEnv(t)
	summary := enableGitHubOutput(t)
	env.schemas[MigrateFreshDatabase] = strings.Replace(applyTestSchema, "id bigint NOT NULL\n", "id bigint NOT NULL,\n    size integer\n", 1)

	err := env.run(t.Context())
	require.ErrorIs(t, err, errMigratePhaseFailed)
	require.ErrorIs(t, err, errMigrateSchemaDiffers)
	assert.Equal(t, "migrations:apply: schema comparison failed: fresh and upgraded schemas differ: a released migration was probably edited, "+
		"which the upgrade does not apply (see the diff above)", err.Error())

	diff := "--- magex_migrate_fresh\n+++ magex_migrate_upgrade\n@@ -1,4 +1,3 @@\n CREATE TABLE public.widgets (\n" +
		"-    id bigint NOT NULL,\n-    size integer\n+    id bigint NOT NULL\n );\n"
	out := env.out.String()
	assert.Contains(t, out, fenced(diff), "the diff is printed inside a ::stop-commands:: fence")
	assert.Contains(t, out, "migrations:apply: schema comparison    failed    1.5s\n")
	assert.Contains(t, readSummary(t, summary), "| schema comparison | failed: fresh and upgraded schemas differ: a released migration was probably edited, "+
		"which the upgrade does not apply (see the diff above) | 1.5s |\n\n<details><summary>Schema differences (fresh vs upgraded)</summary>\n\n```diff\n"+diff+"```\n\n</details>\n")
	assert.Equal(t, "drop magex_migrate_upgrade", env.calls[len(env.calls)-1], "scratch databases are still dropped")
}

func TestMigrationsApplySchemaComparisonSkips(t *testing.T) {
	t.Run("turned off", func(t *testing.T) {
		env := newApplyTestEnv(t)
		env.cfg.schemaCompare = false

		require.NoError(t, env.run(t.Context()))
		assert.NotContains(t, env.calls, "dump magex_migrate_fresh")
		assert.Contains(t, env.out.String(), "migrations:apply: schema comparison    skipped   -\n")
	})

	t.Run("pg_dump unavailable", func(t *testing.T) {
		env := newApplyTestEnv(t)
		summary := enableGitHubOutput(t)
		env.applier.dumpSchema = func(context.Context, PostgresConfig, string) (string, error) {
			return "", fmt.Errorf("%w: no PostgreSQL container is known and pg_dump is not on PATH", errSchemaDumpUnavailable)
		}

		require.NoError(t, env.run(t.Context()))
		assert.Contains(t, env.out.String(), "::notice::migrations:apply: skipping the schema comparison: pg_dump is not available: ")
		assert.Contains(t, readSummary(t, summary), "| schema comparison | skipped: pg_dump is not available | - |\n")
	})

	t.Run("dump fails", func(t *testing.T) {
		env := newApplyTestEnv(t)
		env.applier.dumpSchema = func(context.Context, PostgresConfig, string) (string, error) { return "", errApplyTestFake }

		err := env.run(t.Context())
		require.ErrorIs(t, err, errApplyTestFake)
		assert.Equal(t, "migrations:apply: schema comparison failed while dumping the schemas: fake failure", err.Error())
	})

	t.Run("no upgrade to compare", func(t *testing.T) {
		env := newApplyTestEnv(t)
		env.tag = ""

		require.NoError(t, env.run(t.Context()))
		assert.NotContains(t, env.calls, "dump magex_migrate_fresh")
		assert.Contains(t, env.out.String(), "migrations:apply: schema comparison  skipped   -\n")
	})
}

func TestMigrationsApplyWithoutReleaseTagSkipsUpgrade(t *testing.T) {
	env := newApplyTestEnv(t)
	summary := enableGitHubOutput(t)
	env.tag = ""

	require.NoError(t, env.run(t.Context()))
	assert.Equal(t, []string{
		"dial", "drop magex_migrate_fresh", "create magex_migrate_fresh", "run /repo magex_migrate_fresh", "tables magex_migrate_fresh",
		"drop magex_migrate_fresh",
	}, env.calls)
	assert.Contains(t, env.out.String(),
		"::notice::migrations:apply: no release tag found; skipping upgrade check (no vX.Y.Z tag below HEAD is reachable from HEAD; set MAGE_X_MIGRATE_BASE_REF to choose a starting point)\n")
	assert.Contains(t, readSummary(t, summary), "| upgrade | skipped: no release tag found | - |\n")
}

func TestMigrationsApplyIgnoresTagsOnHEAD(t *testing.T) {
	t.Run("without a base the search starts below HEAD", func(t *testing.T) {
		env := newApplyTestEnv(t)

		require.NoError(t, env.run(t.Context()))
		assert.Equal(t, applyTestParent, env.tagFrom, "a tag on HEAD would apply HEAD's migrations twice")
	})

	t.Run("a base at HEAD starts below HEAD too", func(t *testing.T) {
		env := newApplyTestEnv(t)
		env.hasBase = true
		env.base = BaseRef{Commit: applyTestHead, Ref: "origin/main", Source: BaseRefFromOriginHEAD}

		require.NoError(t, env.run(t.Context()))
		assert.Equal(t, applyTestParent, env.tagFrom)
	})

	t.Run("a root commit has no tag below it", func(t *testing.T) {
		env := newApplyTestEnv(t)
		resolve := env.applier.resolveCommit
		env.applier.resolveCommit = func(ctx context.Context, ref string) (string, error) {
			if ref == migrateHEAD+"^" {
				return "", errApplyTestFake
			}
			return resolve(ctx, ref)
		}
		env.applier.latestTag = func(context.Context, string) (string, bool, error) {
			require.Fail(t, "a root commit needs no tag search")
			return "", false, nil
		}

		require.NoError(t, env.run(t.Context()))
		assert.Contains(t, env.out.String(), "notice: migrations:apply: no release tag found; skipping upgrade check")
	})

	t.Run("an explicit starting point at HEAD is skipped", func(t *testing.T) {
		env := newApplyTestEnv(t)
		env.cfg.baseRef, env.cfg.baseRefSetting = "v0.2.0", EnvMigrateBaseRef
		env.applier.resolveCommit = func(context.Context, string) (string, error) { return applyTestHead, nil }

		require.NoError(t, env.run(t.Context()))
		assert.NotContains(t, env.calls, "worktree v0.2.0")
		assert.Contains(t, env.out.String(),
			"notice: migrations:apply: MAGE_X_MIGRATE_BASE_REF=v0.2.0 is HEAD itself, so there is nothing to upgrade from; skipping upgrade check\n")
		assert.Contains(t, env.out.String(), "migrations:apply: upgrade            skipped   -\n")
	})
}

func TestMigrationsApplySearchesTagsFromTheComparisonBase(t *testing.T) {
	env := newApplyTestEnv(t)
	env.hasBase = true
	env.base = BaseRef{Commit: strings.Repeat("b", 40), Ref: "origin/main", Source: BaseRefFromOriginHEAD}

	require.NoError(t, env.run(t.Context()))
	assert.Equal(t, env.base.Commit, env.tagFrom)
	assert.Contains(t, env.out.String(), "the latest release tag reachable from bbbbbbbbbbbb (origin/main via origin/HEAD)\n")
}

func TestMigrationsApplyExplicitBaseRef(t *testing.T) {
	t.Run("used as the starting point", func(t *testing.T) {
		env := newApplyTestEnv(t)
		env.cfg.baseRef, env.cfg.baseRefSetting = "release-1", EnvMigrateBaseRef
		env.applier.latestTag = func(context.Context, string) (string, bool, error) {
			require.Fail(t, "an explicit starting point needs no tag search")
			return "", false, nil
		}

		require.NoError(t, env.run(t.Context()))
		assert.Contains(t, env.calls, "worktree release-1")
		assert.Contains(t, env.out.String(), "migrations:apply: upgrade check starts from release-1 (MAGE_X_MIGRATE_BASE_REF)\n")
		assert.Contains(t, env.out.String(), "upgrade from release-1 passed")
	})

	t.Run("unknown ref fails before any database work", func(t *testing.T) {
		env := newApplyTestEnv(t)
		env.cfg.baseRef, env.cfg.baseRefSetting = "v9.9.9", "base"
		resolve := env.applier.resolveCommit
		env.applier.resolveCommit = func(ctx context.Context, ref string) (string, error) {
			if ref == "v9.9.9" {
				return "", errApplyTestFake
			}
			return resolve(ctx, ref)
		}

		err := env.run(t.Context())
		require.ErrorIs(t, err, errMigrateBaseRefNotFound)
		assert.Contains(t, err.Error(), `base="v9.9.9"`)
		assert.Empty(t, env.calls)
	})
}

func TestMigrationsApplyFreshOnly(t *testing.T) {
	env := newApplyTestEnv(t)
	env.cfg.freshOnly = true
	env.applier.pathPrefix = func(context.Context) (string, error) {
		require.Fail(t, "fresh-only needs no git repository")
		return "", nil
	}

	require.NoError(t, env.run(t.Context()))
	assert.Equal(t, []string{
		"dial", "drop magex_migrate_fresh", "create magex_migrate_fresh", "run /repo magex_migrate_fresh", "tables magex_migrate_fresh",
		"drop magex_migrate_fresh",
	}, env.calls)
	assert.Contains(t, env.out.String(), "migrations:apply: upgrade            skipped   -\n")
}

func TestMigrationsApplyRunsInTheSameSubdirectoryOfTheWorktree(t *testing.T) {
	env := newApplyTestEnv(t)
	env.prefix = "services/api/"

	require.NoError(t, env.run(t.Context()))
	assert.Contains(t, env.calls, "run "+filepath.Join(applyTestWorktree, "services", "api")+" magex_migrate_upgrade")
}

func TestMigrationsApplyUnreachableServerFailsFast(t *testing.T) {
	env := newApplyTestEnv(t)
	env.applier.dial = func(context.Context, string, time.Duration) error { return errApplyTestFake }

	err := env.run(t.Context())
	require.ErrorIs(t, err, errMigratePostgresDown)
	require.ErrorIs(t, err, errApplyTestFake)
	assert.Contains(t, err.Error(), "PostgreSQL is not reachable at 127.0.0.1:5432")
	assert.Contains(t, err.Error(), "`magex postgres:up` locally, or enable the PostgreSQL service container in CI")
	assert.Empty(t, env.calls)
}

func TestMigrationsApplyCleansUpAfterCancellation(t *testing.T) {
	env := newApplyTestEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	env.applier.runCommand = func(ctx context.Context, _ ConfiguredCommand) error {
		env.calls = append(env.calls, "run")
		cancel()
		return ctx.Err()
	}

	err := env.run(ctx)
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorIs(t, err, errMigratePhaseFailed)
	assert.Equal(t, "migrations:apply: fresh failed while running MAGE_X_MIGRATE_COMMAND: canceled", err.Error())
	assert.Equal(t, "drop magex_migrate_fresh", env.calls[len(env.calls)-1], "the scratch database is dropped on a live context")
}

func TestMigrationsApplyReportsCleanupFailure(t *testing.T) {
	env := newApplyTestEnv(t)
	env.cfg.freshOnly = true
	env.failDrop = true

	err := env.run(t.Context())
	require.ErrorIs(t, err, errApplyTestFake)
	assert.Contains(t, err.Error(), "migrations:apply: cleanup: ")
	assert.NotContains(t, env.out.String(), "dropped scratch database(s)")
}

func TestMigrationsApplyDatabaseSetupFailure(t *testing.T) {
	env := newApplyTestEnv(t)
	env.applier.createDB = func(context.Context, PostgresConfig, string) error { return errApplyTestFake }

	err := env.run(t.Context())
	require.ErrorIs(t, err, errApplyTestFake)
	assert.Equal(t, "migrations:apply: fresh failed while preparing magex_migrate_fresh: fake failure", err.Error())
	assert.Equal(t, "drop magex_migrate_fresh", env.calls[len(env.calls)-1])
}

func TestMigrationsApplyTableCountFailure(t *testing.T) {
	env := newApplyTestEnv(t)
	env.applier.countTables = func(context.Context, PostgresConfig, string) (int, error) { return 0, errApplyTestFake }

	err := env.run(t.Context())
	require.ErrorIs(t, err, errApplyTestFake)
	assert.Equal(t, "migrations:apply: fresh failed while checking the scratch database: fake failure", err.Error())
}

func TestMigrationsApplyPlanErrors(t *testing.T) {
	tests := []struct {
		name    string
		setup   func(a *migrationsApplier)
		wantErr string
	}{
		{
			name: "postgres settings",
			setup: func(a *migrationsApplier) {
				a.loadPostgres = func() (PostgresConfig, error) { return PostgresConfig{}, errApplyTestFake }
			},
			wantErr: "migrations:apply: fake failure",
		},
		{
			name: "not a git repository",
			setup: func(a *migrationsApplier) {
				a.pathPrefix = func(context.Context) (string, error) { return "", errApplyTestFake }
			},
			wantErr: "the upgrade check needs a git repository (fresh-only=true skips it)",
		},
		{
			name: "no HEAD",
			setup: func(a *migrationsApplier) {
				a.resolveCommit = func(context.Context, string) (string, error) { return "", errApplyTestFake }
			},
			wantErr: "migrations:apply: resolve HEAD: fake failure",
		},
		{
			name: "invalid comparison base",
			setup: func(a *migrationsApplier) {
				a.resolveBase = func(context.Context) (BaseRef, bool, error) { return BaseRef{}, false, errApplyTestFake }
			},
			wantErr: "migrations:apply: fake failure",
		},
		{
			name: "tag search fails",
			setup: func(a *migrationsApplier) {
				a.latestTag = func(context.Context, string) (string, bool, error) { return "", false, errApplyTestFake }
			},
			wantErr: "find the latest release tag",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newApplyTestEnv(t)
			tt.setup(env.applier)

			err := env.run(t.Context())
			require.ErrorIs(t, err, errApplyTestFake)
			assert.Contains(t, err.Error(), tt.wantErr)
			assert.Empty(t, env.calls, "nothing touches the database before the plan is known")
		})
	}
}

func TestNewMigrationsApplierWiresRealDependencies(t *testing.T) {
	applier := newMigrationsApplier()
	assert.NotNil(t, applier.loadPostgres)
	assert.NotNil(t, applier.dial)
	assert.NotNil(t, applier.createDB)
	assert.NotNil(t, applier.dropDB)
	assert.NotNil(t, applier.countTables)
	assert.NotNil(t, applier.dumpSchema)
	assert.NotNil(t, applier.runCommand)
	assert.NotNil(t, applier.pathPrefix)
	assert.NotNil(t, applier.resolveBase)
	assert.NotNil(t, applier.resolveCommit)
	assert.NotNil(t, applier.latestTag)
	assert.NotNil(t, applier.withWorktree)
	assert.NotNil(t, applier.now)
	assert.Equal(t, os.Stdout, applier.out.out)
	assert.Equal(t, os.Stderr, applier.stderr)
}
