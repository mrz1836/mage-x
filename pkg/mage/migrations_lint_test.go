package mage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// errLintTestFake is returned by fakes that simulate a failing dependency.
var errLintTestFake = errors.New("fake failure")

const (
	// lintTestRoot is the repository root the fake linter reports paths against.
	lintTestRoot = "/repo"

	// lintTestFenceToken is the ::stop-commands:: token zeroReader produces.
	lintTestFenceToken = "MAGEX_EOF_00000000000000000000000000000000" //nolint:gosec // G101: a fixed fence token for tests, not a credential
)

// zeroReader is an endless source of zero bytes, so fence tokens in tests
// are predictable.
type zeroReader struct{}

// Read fills p with zeros.
func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// lintTestEnv is a migrationsLinter wired to fakes, and what they recorded.
type lintTestEnv struct {
	linter *migrationsLinter
	out    *strings.Builder

	// Inputs the fakes return.
	matched    []string
	sources    map[string]string
	prefix     string
	prefixErr  error
	base       BaseRef
	hasBase    bool
	changes    []FileChange
	squawkRun  capturedRun
	squawkErr  error
	installErr error

	// What the fakes saw.
	baseResolved bool
	squawkCalls  int
	squawkDir    string
	squawkArgs   []string
}

// newLintTestEnv returns a linter whose globs match two migrations, whose
// base is a known commit with one added migration, and whose squawk finds
// nothing. GitHub Actions output is off unless the test enables it.
func newLintTestEnv(t *testing.T) *lintTestEnv {
	t.Helper()
	t.Setenv(envGitHubActions, "")
	t.Setenv(envGitHubStepSummary, "")

	env := &lintTestEnv{
		out:       &strings.Builder{},
		matched:   []string{"db/migrations/001_init.sql", "db/migrations/002_add_index.sql"},
		sources:   map[string]string{},
		base:      BaseRef{Commit: strings.Repeat("a", 40), Ref: "origin/main", Source: BaseRefFromPullRequest},
		hasBase:   true,
		changes:   []FileChange{{Path: "db/migrations/002_add_index.sql", Status: ChangeAdded}},
		squawkRun: capturedRun{stdout: "[]\n"},
	}
	env.linter = &migrationsLinter{
		root:       lintTestRoot,
		pathPrefix: func(context.Context) (string, error) { return env.prefix, env.prefixErr },
		resolveBase: func(context.Context) (BaseRef, bool, error) {
			env.baseResolved = true
			return env.base, env.hasBase, nil
		},
		changedFiles: func(_ context.Context, base string, patterns []string) ([]FileChange, error) {
			assert.Equal(t, env.base.Commit, base)
			assert.Nil(t, patterns, "the linter filters by its own globs after mapping the prefix")
			return env.changes, nil
		},
		expandGlobs: func(root string, patterns []string) ([]string, error) {
			assert.Equal(t, lintTestRoot, root)
			assert.NotEmpty(t, patterns)
			return env.matched, nil
		},
		readFile: func(rel string) ([]byte, error) {
			if source, ok := env.sources[rel]; ok {
				return []byte(source), nil
			}
			return []byte("SELECT 1;\n"), nil
		},
		ensureSquawk: func(context.Context) (string, error) {
			return "/cache/magex/tools/squawk/v2.74.0/squawk", env.installErr
		},
		runTool: func(_ context.Context, dir, name string, args []string) (capturedRun, error) {
			env.squawkCalls++
			env.squawkDir, env.squawkArgs = dir, args
			assert.Equal(t, "/cache/magex/tools/squawk/v2.74.0/squawk", name)
			return env.squawkRun, env.squawkErr
		},
		out: actionsOutput{out: env.out, getenv: os.Getenv, random: zeroReader{}},
	}
	return env
}

// lintTestConfig returns the default lint settings with a pg version.
func lintTestConfig() migrationsLintConfig {
	return migrationsLintConfig{
		paths:       DefaultMigrationPaths,
		patterns:    []string{DefaultMigrationPaths},
		changedOnly: true,
		pgVersion:   squawkPGVersion{value: "18.7", source: "the MAGE_X_POSTGRES_IMAGE tag"},
	}
}

// squawkSample reads a real squawk v2.74.0 --reporter=json output from
// testdata/squawk; the .sql file of the same name produced it.
func squawkSample(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "squawk", name)) //nolint:gosec // G304: fixed test fixture path
	require.NoError(t, err)
	return string(data)
}

// enableGitHubOutput turns on GitHub Actions output and returns the step
// summary file.
func enableGitHubOutput(t *testing.T) string {
	t.Helper()
	summary := filepath.Join(t.TempDir(), "summary.md")
	t.Setenv(envGitHubActions, trueValue)
	t.Setenv(envGitHubStepSummary, summary)
	return summary
}

// readSummary returns the step summary file's contents.
func readSummary(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // G304: test temp file
	require.NoError(t, err)
	return string(data)
}

// squawkFiles returns the file arguments of a recorded squawk run.
func squawkFiles(t *testing.T, args []string) []string {
	t.Helper()
	for i, arg := range args {
		if arg == "--" {
			return args[i+1:]
		}
	}
	require.Fail(t, "squawk arguments have no -- separator", "%v", args)
	return nil
}

// fenced returns text as fenceRepoText prints it in GitHub Actions with
// zeroReader's token.
func fenced(text string) string {
	return "::stop-commands::" + lintTestFenceToken + "\n" + text + "::" + lintTestFenceToken + "::\n"
}

func TestMigrationsLintNoMatchingFilesIsConfigError(t *testing.T) {
	env := newLintTestEnv(t)
	env.matched = nil
	cfg := lintTestConfig()
	cfg.paths = "sql/*.sql"

	err := env.linter.lint(t.Context(), cfg, migrationsLintOptions{})
	require.ErrorIs(t, err, errMigrationsNoFiles)
	assert.Contains(t, err.Error(), `MAGE_X_MIGRATION_PATHS="sql/*.sql" matches no files under /repo`)
	assert.Contains(t, err.Error(), "default db/migrations/**/*.sql")
	assert.Zero(t, env.squawkCalls)
}

func TestMigrationsLintGlobErrorNamesSetting(t *testing.T) {
	env := newLintTestEnv(t)
	env.linter.expandGlobs = func(string, []string) ([]string, error) { return nil, errLintTestFake }

	err := env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{})
	require.ErrorIs(t, err, errLintTestFake)
	assert.Contains(t, err.Error(), EnvMigrationPaths)
}

func TestMigrationsLintChangedOnlyKeepsAddedAndModified(t *testing.T) {
	env := newLintTestEnv(t)
	env.matched = []string{"db/migrations/001_init.sql", "db/migrations/002_add_index.sql", "db/migrations/003_alter.sql"}
	env.changes = []FileChange{
		{Path: "README.md", Status: ChangeModified},
		{Path: "db/migrations/000_dropped.sql", Status: ChangeDeleted},
		{Path: "db/migrations/002_add_index.sql", Status: ChangeAdded},
		{Path: "db/migrations/003_alter.sql", Status: ChangeModified},
		{Path: "db/migrations/notes.txt", Status: ChangeAdded},
	}

	require.NoError(t, env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{}))
	assert.True(t, env.baseResolved)
	assert.Equal(t, []string{"db/migrations/002_add_index.sql", "db/migrations/003_alter.sql"}, squawkFiles(t, env.squawkArgs))

	out := env.out.String()
	assert.Contains(t, out, "migrations:lint: checking migration files added or modified since aaaaaaaaaaaa (origin/main via pull_request)\n")
	assert.Contains(t, out, "Linting 2 migration file(s):\n  db/migrations/002_add_index.sql\n  db/migrations/003_alter.sql\n")
	assert.NotContains(t, out, "001_init.sql")
	assert.NotContains(t, out, "000_dropped.sql")
	assert.NotContains(t, out, "::stop-commands::", "fences are only for GitHub Actions")
}

func TestMigrationsLintChangedOnlyDropsDeletedMigrations(t *testing.T) {
	env := newLintTestEnv(t)
	env.changes = []FileChange{
		{Path: "db/migrations/001_init.sql", Status: ChangeDeleted},
		{Path: "db/migrations/002_add_index.sql", Status: ChangeModified},
	}

	require.NoError(t, env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{}))
	assert.Equal(t, []string{"db/migrations/002_add_index.sql"}, squawkFiles(t, env.squawkArgs))
}

func TestMigrationsLintChangedOnlyMapsSubdirectoryPaths(t *testing.T) {
	env := newLintTestEnv(t)
	env.prefix = "services/api/"
	env.changes = []FileChange{
		{Path: "services/api/db/migrations/002_add_index.sql", Status: ChangeAdded},
		{Path: "services/web/db/migrations/001_init.sql", Status: ChangeAdded},
	}

	require.NoError(t, env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{}))
	assert.Equal(t, []string{"db/migrations/002_add_index.sql"}, squawkFiles(t, env.squawkArgs))
}

func TestMigrationsLintChangedOnlyNeedsTheRepositoryPrefix(t *testing.T) {
	env := newLintTestEnv(t)
	env.prefixErr = errLintTestFake

	err := env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{})
	require.ErrorIs(t, err, errLintTestFake, "comparing against a base without the prefix would silently select nothing")
	assert.Zero(t, env.squawkCalls)
}

func TestMigrationsLintWithoutBaseLintsEverything(t *testing.T) {
	env := newLintTestEnv(t)
	env.hasBase = false
	env.linter.changedFiles = func(context.Context, string, []string) ([]FileChange, error) {
		require.Fail(t, "changed files are not needed without a base")
		return nil, nil
	}

	require.NoError(t, env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{}))
	assert.Equal(t, env.matched, squawkFiles(t, env.squawkArgs))
	assert.Contains(t, env.out.String(), "migrations:lint: no comparison base found (set MAGE_X_BASE_REF to choose one); linting every migration file\n")
	assert.Contains(t, env.out.String(), "Linting 2 migration file(s):\n")
}

func TestMigrationsLintEverythingWithoutComparing(t *testing.T) {
	tests := []struct {
		name    string
		opts    migrationsLintOptions
		changed bool
		message string
	}{
		{name: "all=true", opts: migrationsLintOptions{all: true}, changed: true, message: "migrations:lint: all=true: linting every migration file\n"},
		{name: "changed-only off", changed: false, message: "migrations:lint: MAGE_X_MIGRATION_LINT_CHANGED_ONLY=false: linting every migration file\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newLintTestEnv(t)
			cfg := lintTestConfig()
			cfg.changedOnly = tt.changed

			require.NoError(t, env.linter.lint(t.Context(), cfg, tt.opts))
			assert.False(t, env.baseResolved, "no base is needed to lint everything")
			assert.Equal(t, env.matched, squawkFiles(t, env.squawkArgs))
			assert.Contains(t, env.out.String(), tt.message)
		})
	}
}

func TestMigrationsLintOutsideGitStillLintsEverything(t *testing.T) {
	env := newLintTestEnv(t)
	env.prefixErr = errLintTestFake

	require.NoError(t, env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{all: true}))
	assert.Equal(t, env.matched, squawkFiles(t, env.squawkArgs))
}

func TestMigrationsLintNothingChangedPassesWithNotice(t *testing.T) {
	t.Run("local", func(t *testing.T) {
		env := newLintTestEnv(t)
		env.changes = []FileChange{{Path: "README.md", Status: ChangeModified}}

		require.NoError(t, env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{}))
		assert.Zero(t, env.squawkCalls)
		assert.Contains(t, env.out.String(),
			"notice: migrations:lint: no migration files were added or modified since aaaaaaaaaaaa (origin/main via pull_request); skipped squawk (all=true lints every migration file)\n")
		assert.NotContains(t, env.out.String(), "Linting")
	})

	t.Run("github actions", func(t *testing.T) {
		env := newLintTestEnv(t)
		summary := enableGitHubOutput(t)
		env.changes = nil

		require.NoError(t, env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{}))
		assert.Contains(t, env.out.String(), "::notice::migrations:lint: no migration files were added or modified since aaaaaaaaaaaa")
		assert.Equal(t, "### Migration lint (squawk)\n\nSkipped: no migration files were added or modified since aaaaaaaaaaaa (origin/main via pull_request).\n",
			readSummary(t, summary))
	})
}

func TestMigrationsLintBaseErrors(t *testing.T) {
	t.Run("invalid base setting", func(t *testing.T) {
		env := newLintTestEnv(t)
		env.linter.resolveBase = func(context.Context) (BaseRef, bool, error) { return BaseRef{}, false, errLintTestFake }

		err := env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{})
		require.ErrorIs(t, err, errLintTestFake)
		assert.Zero(t, env.squawkCalls)
	})

	t.Run("diff fails", func(t *testing.T) {
		env := newLintTestEnv(t)
		env.linter.changedFiles = func(context.Context, string, []string) ([]FileChange, error) { return nil, errLintTestFake }

		err := env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{})
		require.ErrorIs(t, err, errLintTestFake)
		assert.Zero(t, env.squawkCalls)
	})
}

func TestMigrationsLintRunsSquawkWithJSONConfigAndPGVersion(t *testing.T) {
	env := newLintTestEnv(t)
	cfg := lintTestConfig()
	cfg.squawkConfig = "/repo/config/.squawk.toml"

	require.NoError(t, env.linter.lint(t.Context(), cfg, migrationsLintOptions{}))
	assert.Equal(t, lintTestRoot, env.squawkDir)
	assert.Equal(t, []string{
		"--reporter=json", "--no-error-on-unmatched-pattern", "--verbose", "--config=/repo/config/.squawk.toml", "--pg-version=18.7",
		"--", "db/migrations/002_add_index.sql",
	}, env.squawkArgs)
	assert.Contains(t, env.out.String(),
		"migrations:lint: running squawk --reporter=json --no-error-on-unmatched-pattern --verbose --config=/repo/config/.squawk.toml --pg-version=18.7 (PostgreSQL version from the MAGE_X_POSTGRES_IMAGE tag)\n")
}

func TestMigrationsLintPGVersionFromConfigPassesNoFlag(t *testing.T) {
	env := newLintTestEnv(t)
	cfg := lintTestConfig()
	cfg.pgVersion = squawkPGVersion{source: "pg_version in /repo/.squawk.toml"}

	require.NoError(t, env.linter.lint(t.Context(), cfg, migrationsLintOptions{}))
	assert.Equal(t, []string{"--reporter=json", "--no-error-on-unmatched-pattern", "--verbose", "--", "db/migrations/002_add_index.sql"}, env.squawkArgs)
	assert.Contains(t, env.out.String(),
		"migrations:lint: running squawk --reporter=json --no-error-on-unmatched-pattern --verbose (PostgreSQL version from pg_version in /repo/.squawk.toml)\n")
}

func TestMigrationsLintOmitsUnsetFlagsAndPrintsWarnings(t *testing.T) {
	env := newLintTestEnv(t)
	cfg := lintTestConfig()
	cfg.pgVersion = squawkPGVersion{}
	cfg.warnings = []string{"MAGE_X_POSTGRES_IMAGE=postgres:latest has no PostgreSQL version in its tag"}

	require.NoError(t, env.linter.lint(t.Context(), cfg, migrationsLintOptions{}))
	assert.Equal(t, []string{"--reporter=json", "--no-error-on-unmatched-pattern", "--verbose", "--", "db/migrations/002_add_index.sql"}, env.squawkArgs)
	out := env.out.String()
	assert.Contains(t, out, "warning: [migrations:lint] MAGE_X_POSTGRES_IMAGE=postgres:latest has no PostgreSQL version in its tag\n")
	assert.Contains(t, out, "migrations:lint: running squawk --reporter=json --no-error-on-unmatched-pattern --verbose\n")
}

func TestMigrationsLintEscapesGlobCharactersInPaths(t *testing.T) {
	env := newLintTestEnv(t)
	env.matched = []string{"db/migrations/0003_[x]_bracket.sql", "db/migrations/0004_what?*.sql"}

	require.NoError(t, env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{all: true}))
	assert.Equal(t, []string{"db/migrations/0003_[[]x[]]_bracket.sql", "db/migrations/0004_what[?][*].sql"}, squawkFiles(t, env.squawkArgs),
		"squawk expands its path arguments as globs")
	assert.Contains(t, env.out.String(), "  db/migrations/0003_[x]_bracket.sql\n", "the list shows the real names")
}

func TestSquawkPathPattern(t *testing.T) {
	assert.Equal(t, "db/plain-name_1.sql", squawkPathPattern("db/plain-name_1.sql"))
	assert.Equal(t, "db/[[]a[]][*][?]{b,c}!.sql", squawkPathPattern("db/[a]*?{b,c}!.sql"), "squawk treats braces and ! literally")
}

func TestMigrationsLintRejectsUnusableFiles(t *testing.T) {
	tests := []struct {
		name    string
		file    string
		source  string
		wantErr string
	}{
		{name: "newline in name", file: "db/migrations/002\n::error::x.sql", wantErr: `"db/migrations/002\n::error::x.sql" contains control characters`},
		{name: "not UTF-8", file: "db/migrations/002_latin1.sql", source: "SELECT 'caf\xe9';\n", wantErr: "db/migrations/002_latin1.sql is not valid UTF-8"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newLintTestEnv(t)
			env.matched = []string{tt.file}
			if tt.source != "" {
				env.sources[tt.file] = tt.source
			}

			err := env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{all: true})
			require.ErrorIs(t, err, errMigrationsFileInvalid)
			assert.Contains(t, err.Error(), tt.wantErr)
			assert.Zero(t, env.squawkCalls)
			assert.NotContains(t, env.out.String(), "Linting")
		})
	}

	t.Run("shell metacharacters are fine", func(t *testing.T) {
		env := newLintTestEnv(t)
		env.matched = []string{"db/migrations/0004_a>b;c|d&e.sql"}

		require.NoError(t, env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{all: true}),
			"squawk runs without a shell, so a released file named like this must not break the check")
		assert.Equal(t, []string{"db/migrations/0004_a>b;c|d&e.sql"}, squawkFiles(t, env.squawkArgs))
	})

	t.Run("unreadable file", func(t *testing.T) {
		env := newLintTestEnv(t)
		env.linter.readFile = func(string) ([]byte, error) { return nil, errLintTestFake }

		err := env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{all: true})
		require.ErrorIs(t, err, errLintTestFake)
		require.ErrorIs(t, err, errMigrationsFileInvalid)
	})
}

func TestMigrationsLintSafeMigrationPasses(t *testing.T) {
	env := newLintTestEnv(t)
	summary := enableGitHubOutput(t)
	env.squawkRun = capturedRun{stdout: squawkSample(t, "safe.json")}

	require.NoError(t, env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{}))
	assert.Contains(t, env.out.String(), fenced("Linting 1 migration file(s):\n  db/migrations/002_add_index.sql\n"))
	assert.Contains(t, env.out.String(), "migrations:lint: squawk found no problems in 1 migration file(s)\n")
	assert.NotContains(t, env.out.String(), "::error")
	assert.Equal(t,
		"### Migration lint (squawk)\n\nNo problems in 1 migration file(s) added or modified since aaaaaaaaaaaa (origin/main via pull_request).\n",
		readSummary(t, summary))
}

func TestMigrationsLintReportsWhenTheConfigExcludesEveryFile(t *testing.T) {
	env := newLintTestEnv(t)
	summary := enableGitHubOutput(t)
	env.squawkRun = capturedRun{
		stdout: "[]\n",
		stderr: `Failed to find files for provided patterns: ["db/migrations/002_add_index.sql"]` + "\n",
	}

	require.NoError(t, env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{}))
	assert.Contains(t, env.out.String(),
		"::notice::migrations:lint: squawk linted none of the 1 selected migration file(s): excluded_paths in the squawk config covers them all\n")
	assert.NotContains(t, env.out.String(), "no problems")
	assert.Equal(t,
		"### Migration lint (squawk)\n\nSkipped: squawk linted none of the 1 selected migration file(s): excluded_paths in the squawk config covers them all.\n",
		readSummary(t, summary))
}

// squawkVerboseLog is squawk v2.74.0's --verbose stderr, colors included, for
// two files of which excluded_paths skips the first.
const squawkVerboseLog = "01:50:51 \x1b[0m\x1b[34m[INFO] \x1b[0musing config file path: /repo/.squawk.toml\n" +
	"01:50:51 \x1b[0m\x1b[34m[INFO] \x1b[0mexcluded paths: [\"db/migrations/001_init.sql\"]\n" +
	"01:50:51 \x1b[0m\x1b[34m[INFO] \x1b[0mskipping excluded file path: db/migrations/001_init.sql. pattern: db/migrations/001_init.sql\n" +
	"01:50:51 \x1b[0m\x1b[34m[INFO] \x1b[0mchecking file path: db/migrations/002_add_index.sql\n" +
	"[]\n"

func TestMigrationsLintReportsPartlyExcludedFiles(t *testing.T) {
	t.Run("no problems", func(t *testing.T) {
		env := newLintTestEnv(t)
		summary := enableGitHubOutput(t)
		env.squawkRun = capturedRun{stdout: "[]\n", stderr: squawkVerboseLog}

		require.NoError(t, env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{all: true}))
		out := env.out.String()
		assert.Contains(t, out, "migrations:lint: squawk checked 1 of 2 migration file(s); 1 excluded by excluded_paths in the squawk config\n")
		assert.Contains(t, out, "migrations:lint: squawk found no problems in 1 migration file(s)\n")
		assert.Equal(t, "### Migration lint (squawk)\n\nNo problems in 1 of 2 migration file(s) (1 excluded by the squawk config).\n", readSummary(t, summary))
	})

	t.Run("problems", func(t *testing.T) {
		env := newLintTestEnv(t)
		summary := enableGitHubOutput(t)
		env.squawkRun = capturedRun{
			stdout:   `[{"file":"db/migrations/002_add_index.sql","line":0,"column":0,"message":"m","rule_name":"prefer-robust-stmts"}]`,
			stderr:   squawkVerboseLog,
			exitCode: 1,
		}

		require.ErrorIs(t, env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{all: true}), errMigrationsViolations)
		assert.Contains(t, env.out.String(), "squawk checked 1 of 2 migration file(s); 1 excluded")
		assert.Contains(t, readSummary(t, summary), "1 problem(s) in 1 of 2 migration file(s) (1 excluded by the squawk config).")
	})

	t.Run("an unrecognized log reports every file", func(t *testing.T) {
		env := newLintTestEnv(t)
		env.squawkRun = capturedRun{stdout: "[]\n", stderr: "some other log format\n"}

		require.NoError(t, env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{all: true}))
		assert.NotContains(t, env.out.String(), "checked 1 of")
		assert.Contains(t, env.out.String(), "squawk found no problems in 2 migration file(s)")
	})
}

func TestSplitSquawkLog(t *testing.T) {
	checked, excluded, messages := splitSquawkLog(squawkVerboseLog + "Configuration error: oops\n")
	assert.Equal(t, 1, checked)
	assert.Equal(t, 1, excluded)
	assert.Equal(t, "Configuration error: oops", messages, "log lines and the echoed report are dropped")
}

func TestMigrationsLintReportsViolationsAsAnnotations(t *testing.T) {
	env := newLintTestEnv(t)
	summary := enableGitHubOutput(t)
	env.matched = []string{"db/migrations/002_unsafe.sql"}
	env.changes = []FileChange{{Path: "db/migrations/002_unsafe.sql", Status: ChangeAdded}}
	env.sources["db/migrations/002_unsafe.sql"] = squawkSample(t, "unsafe.sql")
	env.squawkRun = capturedRun{stdout: squawkSample(t, "unsafe.json"), exitCode: 1}

	err := env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{})
	require.ErrorIs(t, err, errMigrationsViolations)
	assert.Contains(t, err.Error(), "migrations:lint: squawk found problems in the migrations: 7 problem(s) in 1 file(s)")

	out := env.out.String()
	// squawk's 0-based line 1, column 0 is line 2, column 1 of the file.
	assert.Contains(t, out, "::error file=db/migrations/002_unsafe.sql,line=2,col=1,title=squawk/require-concurrent-index-creation::"+
		"during normal index creation, table updates are blocked, but reads are still allowed"+
		"%0Ahelp: use `concurrently` to avoid blocking writes"+
		"%0Adocs: https://squawkhq.com/docs/require-concurrent-index-creation\n")
	assert.Contains(t, out, "::error file=db/migrations/002_unsafe.sql,line=4,col=39,title=squawk/changing-column-type::"+
		"changing a column type rewrites the table under an `access exclusive` lock"+
		"%0Anote: the lock blocks reads and writes while the table is rewritten, and the new type may break other clients reading from the table"+
		"%0Adocs: https://squawkhq.com/docs/changing-column-type\n")
	assert.Equal(t, 7, strings.Count(out, "::error "))

	// The readable list is printed in CI too, fenced, before the annotations.
	readable := "db/migrations/002_unsafe.sql:2:1: error: [squawk/require-concurrent-index-creation] during normal index creation"
	assert.Contains(t, out, readable)
	assert.Equal(t, 2, strings.Count(out, "::stop-commands::"+lintTestFenceToken+"\n"), "the file list and the violations are fenced")
	assert.Less(t, strings.Index(out, readable), strings.LastIndex(out, "::"+lintTestFenceToken+"::"))
	assert.Greater(t, strings.Index(out, "::error "), strings.LastIndex(out, "::"+lintTestFenceToken+"::"), "annotations come after the fence")
	assert.Contains(t, out, "migrations:lint: squawk found 7 problem(s) in 1 migration file(s)\n")

	table := readSummary(t, summary)
	assert.Contains(t, table, "7 problem(s) in 1 migration file(s) added or modified since aaaaaaaaaaaa (origin/main via pull_request).\n")
	assert.Contains(t, table, "| File | Line | Rule | Message |\n| --- | --- | --- | --- |\n")
	assert.Contains(t, table, "| db/migrations/002_unsafe.sql | 2 | require-concurrent-index-creation | "+
		"during normal index creation, table updates are blocked, but reads are still allowed<br>help: use `concurrently` to avoid blocking writes |\n")
	assert.Contains(t, table, "| db/migrations/002_unsafe.sql | 4 | changing-column-type | changing a column type rewrites the table under an `access exclusive` lock"+
		"<br>note: the lock blocks reads and writes while the table is rewritten, and the new type may break other clients reading from the table |\n",
		"the summary carries squawk's note as well as its help")
}

func TestMigrationsLintFencesCraftedFileNames(t *testing.T) {
	env := newLintTestEnv(t)
	enableGitHubOutput(t)
	env.matched = []string{"::error::owned.sql"}

	require.NoError(t, env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{all: true}))
	assert.Contains(t, env.out.String(), fenced("Linting 1 migration file(s):\n  ::error::owned.sql\n"),
		"a file name that looks like a workflow command is printed only inside a ::stop-commands:: fence")
}

func TestMigrationsLintPrintsReadableViolationsLocally(t *testing.T) {
	env := newLintTestEnv(t)
	env.matched = []string{"db/migrations/005_broken.sql"}
	env.changes = []FileChange{{Path: "db/migrations/005_broken.sql", Status: ChangeAdded}}
	env.squawkRun = capturedRun{stdout: squawkSample(t, "syntax_error.json"), exitCode: 1}

	err := env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{})
	require.ErrorIs(t, err, errMigrationsViolations)

	out := env.out.String()
	assert.NotContains(t, out, "::", "workflow commands and fences are only for GitHub Actions")
	assert.Contains(t, out, "db/migrations/005_broken.sql:1:14: error: [squawk/syntax-error] expected path name\n"+
		"    docs: https://squawkhq.com/docs/syntax-error\n")
	assert.Contains(t, out, "migrations:lint: squawk found 3 problem(s) in 1 migration file(s)\n")
}

func TestMigrationsLintReportsCharacterColumns(t *testing.T) {
	env := newLintTestEnv(t)
	enableGitHubOutput(t)
	env.matched = []string{"db/migrations/002_utf8.sql"}
	env.changes = []FileChange{{Path: "db/migrations/002_utf8.sql", Status: ChangeAdded}}
	// "é" is two bytes, so squawk's byte column 18 is character column 17.
	env.sources["db/migrations/002_utf8.sql"] = "-- é\nSELECT 'héllo';  CREATE INDEX u_idx ON u (y);\n"
	env.squawkRun = capturedRun{
		stdout:   `[{"file":"db/migrations/002_utf8.sql","line":1,"column":18,"level":"Warning","message":"m","rule_name":"require-concurrent-index-creation"}]`,
		exitCode: 1,
	}

	require.ErrorIs(t, env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{}), errMigrationsViolations)
	assert.Contains(t, env.out.String(), "db/migrations/002_utf8.sql:2:18: error:")
	assert.Contains(t, env.out.String(), "::error file=db/migrations/002_utf8.sql,line=2,col=18,")
}

func TestCharacterColumn(t *testing.T) {
	source := []byte("ab\nhéllo world\r\nlast")
	assert.Equal(t, 0, characterColumn(source, 0, 0))
	assert.Equal(t, 6, characterColumn(source, 1, 7), "é is two bytes")
	assert.Equal(t, 4, characterColumn(source, 2, 4))
	assert.Equal(t, 99, characterColumn(source, 1, 99), "out of range is returned unchanged")
	assert.Equal(t, 3, characterColumn(source, 7, 3), "a missing line is returned unchanged")
	assert.Equal(t, 5, characterColumn(nil, 0, 5), "an unknown file is returned unchanged")
	assert.Equal(t, -1, characterColumn(source, 0, -1))
}

func TestMigrationsLintAnnotationPathsIncludeSubdirectory(t *testing.T) {
	env := newLintTestEnv(t)
	summary := enableGitHubOutput(t)
	env.prefix = "services/api/"
	env.matched = []string{"db/migrations/002_unsafe.sql"}
	env.changes = []FileChange{{Path: "services/api/db/migrations/002_unsafe.sql", Status: ChangeAdded}}
	env.squawkRun = capturedRun{stdout: squawkSample(t, "unsafe.json"), exitCode: 1}

	require.ErrorIs(t, env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{}), errMigrationsViolations)
	assert.Contains(t, env.out.String(), "::error file=services/api/db/migrations/002_unsafe.sql,line=2,col=1,")
	assert.Contains(t, env.out.String(), "\ndb/migrations/002_unsafe.sql:2:1: error:", "local paths stay relative to the working directory")
	assert.Contains(t, readSummary(t, summary), "| services/api/db/migrations/002_unsafe.sql | 2 |", "the summary uses repository paths like the annotations")
}

func TestMigrationsLintSummaryIsCapped(t *testing.T) {
	violations := make([]squawkViolation, maxLintSummaryRows+5)
	for i := range violations {
		violations[i] = squawkViolation{File: "db/m.sql", Line: i, RuleName: "prefer-robust-stmts", Message: "m"}
	}

	summary := migrationsLintSummary(migrationSelection{files: []string{"db/m.sql"}}, squawkResult{violations: violations}, "")
	assert.Equal(t, maxLintSummaryRows, strings.Count(summary, "| db/m.sql |"))
	assert.Contains(t, summary, "\n…and 5 more; see the job log for every problem.\n")
	assert.Contains(t, summary, "205 problem(s) in 1 migration file(s).")
}

func TestMigrationsLintSquawkErrors(t *testing.T) {
	t.Run("unsupported platform", func(t *testing.T) {
		env := newLintTestEnv(t)
		env.installErr = fmt.Errorf("%w: squawk publishes no asset for plan9/386", ErrUnsupportedToolPlatform)

		err := env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{})
		require.ErrorIs(t, err, ErrUnsupportedToolPlatform)
		assert.Contains(t, err.Error(), "squawk cannot run on this machine")
		assert.Contains(t, err.Error(), "plan9/386")
		assert.Zero(t, env.squawkCalls)
	})

	t.Run("download fails", func(t *testing.T) {
		env := newLintTestEnv(t)
		env.installErr = errLintTestFake

		err := env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{})
		require.ErrorIs(t, err, errLintTestFake)
		assert.Contains(t, err.Error(), "install squawk")
	})

	t.Run("squawk does not run", func(t *testing.T) {
		env := newLintTestEnv(t)
		env.squawkErr = context.Canceled

		err := env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{})
		require.ErrorIs(t, err, errMigrationsSquawkFailed)
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("tool error is not a violation", func(t *testing.T) {
		env := newLintTestEnv(t)
		env.squawkRun = capturedRun{stderr: "Configuration error: No such file or directory (os error 2)\n", exitCode: 1}

		err := env.linter.lint(t.Context(), lintTestConfig(), migrationsLintOptions{})
		require.ErrorIs(t, err, errMigrationsSquawkFailed)
		require.NotErrorIs(t, err, errMigrationsViolations)
		assert.Contains(t, err.Error(), "squawk exited with status 1: Configuration error")
	})
}

func TestParseSquawkRun(t *testing.T) {
	unsafe := squawkSample(t, "unsafe.json")
	tests := []struct {
		name        string
		run         capturedRun
		wantRules   []string
		wantNothing bool
		wantErr     string
	}{
		{name: "safe migration", run: capturedRun{stdout: squawkSample(t, "safe.json")}},
		{
			name: "violations",
			run:  capturedRun{stdout: unsafe, exitCode: 1},
			wantRules: []string{
				"prefer-robust-stmts", "require-concurrent-index-creation", "require-lock-timeout", "require-statement-timeout",
				"prefer-robust-stmts", "changing-column-type", "prefer-text-field",
			},
		},
		{
			name:      "syntax errors",
			run:       capturedRun{stdout: squawkSample(t, "syntax_error.json"), exitCode: 1},
			wantRules: []string{"syntax-error", "syntax-error", "syntax-error"},
		},
		{
			name:        "every file excluded by the config",
			run:         capturedRun{stdout: "[]\n", stderr: `Failed to find files for provided patterns: ["db/a.sql"]` + "\n"},
			wantNothing: true,
		},
		{
			name:    "missing file without the unmatched-pattern flag",
			run:     capturedRun{stderr: `Failed to find files for provided patterns: ["db/migrations/nope.sql"]` + "\n", exitCode: 1},
			wantErr: `squawk exited with status 1: Failed to find files for provided patterns`,
		},
		{
			name:    "invalid option",
			run:     capturedRun{stderr: "error: invalid value 'abc' for '--pg-version <PG_VERSION>'\n", exitCode: 2},
			wantErr: "squawk exited with status 2: error: invalid value 'abc'",
		},
		{
			name:    "not UTF-8",
			run:     capturedRun{stderr: "Error: stream did not contain valid UTF-8\n", exitCode: 1},
			wantErr: "squawk exited with status 1: Error: stream did not contain valid UTF-8",
		},
		{name: "violations exit code with no violations", run: capturedRun{stdout: "[]", exitCode: 1}, wantErr: "squawk exited with status 1: []"},
		{name: "violations with an unexpected exit code", run: capturedRun{stdout: unsafe, exitCode: 3}, wantErr: "squawk exited with status 3"},
		{name: "success without JSON", run: capturedRun{stdout: "all good\n"}, wantErr: "unreadable JSON output"},
		{name: "silent failure", run: capturedRun{exitCode: 101}, wantErr: "squawk exited with status 101: no output"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := parseSquawkRun(tt.run)
			if tt.wantErr != "" {
				require.ErrorIs(t, err, errMigrationsSquawkFailed)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantNothing, result.nothingLinted)
			rules := make([]string, 0, len(result.violations))
			for _, v := range result.violations {
				rules = append(rules, v.RuleName)
			}
			if len(tt.wantRules) == 0 {
				assert.Empty(t, rules)
				return
			}
			assert.Equal(t, tt.wantRules, rules)
		})
	}
}

func TestSquawkAnnotationUsesOneBasedPositionsAndDetails(t *testing.T) {
	v := squawkViolation{
		File: "db/m.sql", Line: 0, Column: 0, RuleName: "ban-drop-column",
		Message: "dropping a column may break clients", Note: " ", Help: "deploy code first",
	}
	assert.Equal(t, Annotation{
		File:    "db/m.sql",
		Line:    1,
		Col:     1,
		Title:   "squawk/ban-drop-column",
		Message: "dropping a column may break clients\nhelp: deploy code first\ndocs: https://squawkhq.com/docs/ban-drop-column",
	}, squawkAnnotation(v))

	// A rule name that is not a plain slug never becomes a link.
	v.RuleName = "../../evil"
	assert.NotContains(t, squawkAnnotation(v).Message, "docs:")
}

func TestMarkdownTableCell(t *testing.T) {
	assert.Equal(t, `a \| b<br>c<br>d`, markdownTableCell(" a | b\r\nc\rd\n"))
}

func TestRunCapturedToolReportsExitStatusAndOutput(t *testing.T) {
	repo, initial := newGitTestRepo(t)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "b.txt"), []byte("two\n"), 0o600))

	run, err := runCapturedTool(t.Context(), repo, CmdGit, []string{"rev-parse", "--verify", initial})
	require.NoError(t, err)
	assert.Equal(t, capturedRun{stdout: initial + "\n"}, run)

	// git diff --no-index exits 1 with the diff on stdout: like squawk with
	// violations, a non-zero exit with output is a result, not an error.
	run, err = runCapturedTool(t.Context(), dir, CmdGit, []string{"diff", "--no-index", "--no-color", "a.txt", "b.txt"})
	require.NoError(t, err)
	assert.Equal(t, 1, run.exitCode)
	assert.Contains(t, run.stdout, "-one\n+two\n")

	run, err = runCapturedTool(t.Context(), repo, CmdGit, []string{"rev-parse", "--verify", "no-such-ref"})
	require.NoError(t, err)
	assert.Equal(t, 128, run.exitCode)
	assert.Contains(t, run.stderr, "fatal")
}

func TestRunCapturedToolErrors(t *testing.T) {
	_, err := runCapturedTool(t.Context(), t.TempDir(), filepath.Join(t.TempDir(), "missing-tool"), nil)
	require.Error(t, err)

	// Without a shell, metacharacters reach the tool as written.
	run, err := runCapturedTool(t.Context(), t.TempDir(), CmdGit, []string{"check-ref-format", "--normalize", "--allow-onelevel", "a;b>c"})
	require.NoError(t, err)
	assert.Equal(t, "a;b>c\n", run.stdout)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = runCapturedTool(ctx, t.TempDir(), CmdGit, []string{"--version"})
	require.ErrorIs(t, err, context.Canceled)
}

func TestGitPathPrefix(t *testing.T) {
	dir, _ := newGitTestRepo(t)

	prefix, err := gitPathPrefix(t.Context())
	require.NoError(t, err)
	assert.Empty(t, prefix)

	sub := filepath.Join(dir, "services", "api")
	require.NoError(t, os.MkdirAll(sub, 0o750))
	t.Chdir(sub)
	prefix, err = gitPathPrefix(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "services/api/", prefix)

	t.Chdir(t.TempDir())
	_, err = gitPathPrefix(t.Context())
	require.Error(t, err)
}

func TestNewMigrationsLinterWiresRealDependencies(t *testing.T) {
	root := t.TempDir()
	pgWriteFile(t, root, "db/migrations/001.sql", "SELECT 1;\n")

	linter := newMigrationsLinter(root)
	assert.Equal(t, root, linter.root)
	assert.NotNil(t, linter.pathPrefix)
	assert.NotNil(t, linter.resolveBase)
	assert.NotNil(t, linter.changedFiles)
	assert.NotNil(t, linter.expandGlobs)
	assert.NotNil(t, linter.ensureSquawk)
	assert.NotNil(t, linter.runTool)
	assert.Equal(t, os.Stdout, linter.out.out)

	data, err := linter.readFile("db/migrations/001.sql")
	require.NoError(t, err)
	assert.Equal(t, "SELECT 1;\n", string(data), "files are read relative to the root")

	if runtime.GOOS == OSWindows {
		return
	}
	outside := filepath.Join(t.TempDir(), "secret.txt")
	require.NoError(t, os.WriteFile(outside, []byte("token"), 0o600))
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "db", "migrations", "002.sql")))
	_, err = linter.readFile("db/migrations/002.sql")
	require.ErrorIs(t, err, ErrNotRegularFile, "a symlink is never followed")
}
