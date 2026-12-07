package mage

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// errFakeGit is returned by fakeGenerateRepo for git commands it does not expect.
var errFakeGit = errors.New("unexpected git command")

// fakeGenerateRepo stands in for git, the tool installer, the running binary,
// and the generation command of a generateChecker.
type fakeGenerateRepo struct {
	t *testing.T

	// statuses are the successive `git status` outputs.
	statuses []string

	// stat and patch are the `git diff --stat` and `git diff` outputs.
	stat  string
	patch string

	// top is the repository root and prefix the current directory inside it,
	// as git rev-parse reports them.
	top    string
	prefix string

	// gitCalls records every git invocation; addedPathspecs the paths given
	// to `git add --intent-to-add`.
	gitCalls       []fakeGitCall
	addedPathspecs []string

	// magex is the magex binary found; magexErr fails its lookup.
	magex    string
	magexErr error

	// installedLists records installTools calls; toolDirs and installErr are
	// what it returns.
	installedLists []string
	toolDirs       []string
	installErr     error

	// commands records the generation commands; runErr fails them.
	commands []ConfiguredCommand
	runErr   error

	// env is the fake environment of the actions output.
	env map[string]string

	out bytes.Buffer
}

// fakeGitCall is one recorded git invocation.
type fakeGitCall struct {
	dir  string
	env  []string
	args []string
}

// clearGenerateCheckSettings resets every generate:check setting to its default.
func clearGenerateCheckSettings(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		envGenerateCommand, envGenerateTools, envGenerateDiffLines, envGenerateTimeout, envGenerateCheckRunning,
	} {
		t.Setenv(name, "")
	}
}

// newFakeGenerateRepo returns a fake with a clean tree before and after
// generation, and clears every generate:check setting.
func newFakeGenerateRepo(t *testing.T) *fakeGenerateRepo {
	t.Helper()
	clearGenerateCheckSettings(t)
	return &fakeGenerateRepo{
		t:        t,
		statuses: []string{"", ""},
		top:      t.TempDir(),
		magex:    "/usr/local/bin/magex",
		env:      map[string]string{},
	}
}

// inActions makes the fake environment look like GitHub Actions and returns
// the step summary path.
func (f *fakeGenerateRepo) inActions() string {
	summary := filepath.Join(f.t.TempDir(), "summary.md")
	f.env[envGitHubActions] = trueValue
	f.env[envGitHubStepSummary] = summary
	return summary
}

// gitSubcommand returns args without leading `-c name=value` options.
func gitSubcommand(args []string) []string {
	for len(args) >= 2 && args[0] == "-c" {
		args = args[2:]
	}
	return args
}

// git implements generateChecker.git.
func (f *fakeGenerateRepo) git(_ context.Context, dir string, env []string, stdout io.Writer, args ...string) error {
	f.gitCalls = append(f.gitCalls, fakeGitCall{dir: dir, env: env, args: args})
	out := ""
	sub := gitSubcommand(args)
	switch {
	case sub[0] == "status":
		require.NotEmpty(f.t, f.statuses, "git status called more often than expected")
		out = f.statuses[0]
		f.statuses = f.statuses[1:]
	case sub[0] == "rev-parse" && sub[1] == "--show-toplevel":
		out = f.top + "\n"
	case sub[0] == "rev-parse" && sub[1] == "--git-path":
		out = ".git/index\n"
	case sub[0] == "rev-parse" && sub[1] == "--show-prefix":
		out = f.prefix + "\n"
	case sub[0] == "add":
		for _, arg := range sub {
			if file, ok := strings.CutPrefix(arg, "--pathspec-from-file="); ok {
				data, err := os.ReadFile(file) //nolint:gosec // G304: the checker's own temporary file
				require.NoError(f.t, err)
				f.addedPathspecs = strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
			}
		}
	case sub[0] == "diff" && slices.Contains(sub, "--stat"):
		out = f.stat
	case sub[0] == "diff":
		out = f.patch
	default:
		return fmt.Errorf("%w: %v", errFakeGit, args)
	}
	if stdout != nil {
		_, err := io.WriteString(stdout, out)
		require.NoError(f.t, err)
	}
	return nil
}

// checker returns a generateChecker wired to the fake.
func (f *fakeGenerateRepo) checker() *generateChecker {
	return &generateChecker{
		magexPath: func() (string, error) { return f.magex, f.magexErr },
		installTools: func(_ context.Context, list string) ([]string, error) {
			f.installedLists = append(f.installedLists, list)
			return f.toolDirs, f.installErr
		},
		runCommand: func(_ context.Context, cmd ConfiguredCommand) error {
			f.commands = append(f.commands, cmd)
			return f.runErr
		},
		git:    f.git,
		stdout: &f.out,
		stderr: &f.out,
		actions: actionsOutput{
			out:    &f.out,
			getenv: func(name string) string { return f.env[name] },
			random: rand.Reader,
		},
	}
}

// run runs the check against the fake.
func (f *fakeGenerateRepo) run() error {
	return f.checker().run(f.t.Context())
}

// argv returns the parsed command line of the only generation command run.
func (f *fakeGenerateRepo) argv() []string {
	require.Len(f.t, f.commands, 1)
	argv, err := ParseCommandLine(f.commands[0].Line)
	require.NoError(f.t, err)
	return argv
}

// statusCalls counts the git status invocations.
func (f *fakeGenerateRepo) statusCalls() int {
	n := 0
	for _, call := range f.gitCalls {
		if gitSubcommand(call.args)[0] == "status" {
			n++
		}
	}
	return n
}

// TestGenerateCheckCleanTreePasses tests that unchanged output passes.
func TestGenerateCheckCleanTreePasses(t *testing.T) {
	t.Run("local", func(t *testing.T) {
		f := newFakeGenerateRepo(t)

		require.NoError(t, f.run())

		require.Len(t, f.commands, 1)
		assert.Equal(t, envGenerateCommand, f.commands[0].Setting)
		assert.Equal(t, f.top, f.commands[0].Dir, "the command runs at the repository root")
		assert.Equal(t, defaultGenerateTimeout, f.commands[0].Timeout)
		assert.Contains(t, f.commands[0].Env, envGenerateCheckRunning+"="+trueValue)
		assert.Equal(t, 2, f.statusCalls())
		assert.Empty(t, f.installedLists, "no tools are installed by default")
		assert.NotContains(t, f.out.String(), "error")
	})

	t.Run("github actions writes a one-line summary", func(t *testing.T) {
		f := newFakeGenerateRepo(t)
		summary := f.inActions()

		require.NoError(t, f.run())

		data, err := os.ReadFile(summary) //nolint:gosec // G304: test temp file
		require.NoError(t, err)
		assert.Equal(t, "**generate:check** passed: `magex generate` changed no files.\n", string(data))
	})
}

// TestGenerateCheckDirtyTreeRefused tests the clean-tree precondition.
func TestGenerateCheckDirtyTreeRefused(t *testing.T) {
	f := newFakeGenerateRepo(t)
	f.statuses = []string{" M README.md\x00?? scratch.txt\x00"}

	err := f.run()

	require.ErrorIs(t, err, errGenerateTreeDirty)
	assert.Contains(t, err.Error(), "commit, stash, or discard 2 files")
	assert.Empty(t, f.commands, "generation must not run on a dirty tree")
	assert.Contains(t, f.out.String(), "   M README.md\n")
	assert.Contains(t, f.out.String(), "  ?? scratch.txt\n")
}

// TestGenerateCheckToolsOnChildPath tests that generator tools are installed
// and put first on the PATH of the generation command only.
func TestGenerateCheckToolsOnChildPath(t *testing.T) {
	const tools = "golang.org/x/tools/cmd/stringer@v0.30.0, github.com/sqlc-dev/sqlc/cmd/sqlc@v1.27.0"

	setup := func(t *testing.T) (*fakeGenerateRepo, string) {
		t.Helper()
		f := newFakeGenerateRepo(t)
		t.Setenv(envGenerateTools, tools)
		t.Setenv(EnvPath, "/usr/bin")

		stringerDir, sqlcDir := t.TempDir(), t.TempDir()
		sqlcBin := filepath.Join(sqlcDir, executableName("sqlc", runtime.GOOS))
		require.NoError(t, os.WriteFile(sqlcBin, []byte("#!/bin/sh\n"), 0o600))
		f.toolDirs = []string{stringerDir, sqlcDir}
		return f, sqlcBin
	}

	t.Run("prepends tool dirs to the child PATH", func(t *testing.T) {
		f, _ := setup(t)

		require.NoError(t, f.run())

		assert.Equal(t, []string{tools}, f.installedLists)
		wantPath := EnvPath + "=" + strings.Join(append(append([]string{}, f.toolDirs...), "/usr/bin"),
			string(os.PathListSeparator))
		assert.Contains(t, f.commands[0].Env, wantPath)
		assert.Equal(t, "/usr/bin", os.Getenv(EnvPath), "the magex process PATH is unchanged")
		assert.Equal(t, []string{"/usr/local/bin/magex", "generate"}, f.argv(),
			"magex still runs the running binary, not a tool")
	})

	t.Run("resolves a command installed as a tool", func(t *testing.T) {
		f, sqlcBin := setup(t)
		t.Setenv(envGenerateCommand, "sqlc generate --file sqlc.yaml")

		require.NoError(t, f.run())

		assert.Equal(t, []string{sqlcBin, "generate", "--file", "sqlc.yaml"}, f.argv())
	})

	t.Run("leaves other commands to PATH lookup", func(t *testing.T) {
		f, _ := setup(t)
		t.Setenv(envGenerateCommand, "go generate ./...")

		require.NoError(t, f.run())

		assert.Equal(t, []string{"go", "generate", "./..."}, f.argv())
	})

	t.Run("install failure stops the check", func(t *testing.T) {
		f, _ := setup(t)
		f.installErr = assert.AnError

		err := f.run()

		require.ErrorIs(t, err, assert.AnError)
		assert.Contains(t, err.Error(), envGenerateTools)
		assert.Empty(t, f.commands)
	})
}

// TestGenerateCheckRunsCurrentMagex tests that a leading "magex" runs the
// binary magexExecutable finds.
func TestGenerateCheckRunsCurrentMagex(t *testing.T) {
	tests := []struct {
		name    string
		command string
		magex   string
		want    []string
	}{
		{
			name:  "default command",
			magex: "/usr/local/bin/magex",
			want:  []string{"/usr/local/bin/magex", "generate"},
		},
		{
			name:    "path with spaces and quotes survives the command line",
			command: "magex generate:all",
			magex:   "/opt/it's my tools/magex",
			want:    []string{"/opt/it's my tools/magex", "generate:all"},
		},
		{
			name:    "other commands are not rewritten",
			command: "go generate -tags tools ./...",
			magex:   "/usr/local/bin/magex",
			want:    []string{"go", "generate", "-tags", "tools", "./..."},
		},
		{
			name:    "a name that only starts with magex is not rewritten",
			command: "magex-gen run",
			magex:   "/usr/local/bin/magex",
			want:    []string{"magex-gen", "run"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeGenerateRepo(t)
			t.Setenv(envGenerateCommand, tt.command)
			f.magex = tt.magex

			require.NoError(t, f.run())

			assert.Equal(t, tt.want, f.argv())
		})
	}

	t.Run("missing magex fails before tools are installed", func(t *testing.T) {
		f := newFakeGenerateRepo(t)
		t.Setenv(envGenerateTools, "golang.org/x/tools/cmd/stringer@v0.30.0")
		f.magexErr = fmt.Errorf("%w: the running program is not magex", errMagexNotFound)

		err := f.run()

		require.ErrorIs(t, err, errMagexNotFound)
		assert.Contains(t, err.Error(), envGenerateCommand+" starts with magex")
		assert.Contains(t, err.Error(), "install magex or set "+envGenerateCommand)
		assert.Empty(t, f.installedLists, "nothing is installed for a command that cannot run")
		assert.Empty(t, f.commands)
	})
}

// TestGenerateCheckExpandsVariables tests that MAGE_X_GENERATE_COMMAND follows
// the command-setting rules: variables expand once, before the magex and tool
// lookups, and shell syntax reaches the program as written.
func TestGenerateCheckExpandsVariables(t *testing.T) {
	tests := []struct {
		name    string
		command string
		env     map[string]string
		want    []string
	}{
		{
			name:    "a variable naming magex runs the magex binary",
			command: "${GEN_TOOL} generate -o $OUT_DIR",
			env:     map[string]string{"GEN_TOOL": "magex", "OUT_DIR": "gen dir"},
			want:    []string{"/usr/local/bin/magex", "generate", "-o", "gen dir"},
		},
		{
			name:    "an expanded value is not expanded again",
			command: "tool -p $PATTERN",
			env:     map[string]string{"PATTERN": `$HOME\*.go`},
			want:    []string{"tool", "-p", `$HOME\*.go`},
		},
		{
			name:    "the check's own settings are visible",
			command: "tool --timeout ${MAGE_X_GENERATE_TIMEOUT}",
			env:     map[string]string{envGenerateTimeout: "90s"},
			want:    []string{"tool", "--timeout", "1m30s"},
		},
		{
			name:    "shell syntax is passed through",
			command: "go generate ./... && echo done; true",
			want:    []string{"go", "generate", "./...", "&&", "echo", "done;", "true"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeGenerateRepo(t)
			t.Setenv(envGenerateCommand, tt.command)
			for name, value := range tt.env {
				t.Setenv(name, value)
			}

			require.NoError(t, f.run())

			require.Len(t, f.commands, 1)
			got, err := ExpandCommandLine(f.commands[0].Line, envLookup(append(os.Environ(), f.commands[0].Env...)))
			require.NoError(t, err)
			assert.Equal(t, tt.want, got, "RunConfiguredCommand sees the expanded argv")
		})
	}

	t.Run("an unset variable fails before anything runs", func(t *testing.T) {
		f := newFakeGenerateRepo(t)
		require.NoError(t, os.Unsetenv("MAGE_X_TEST_UNSET_GENERATOR"))
		t.Setenv(envGenerateCommand, "$MAGE_X_TEST_UNSET_GENERATOR generate")

		err := f.run()

		require.Error(t, err)
		assert.Contains(t, err.Error(), envGenerateCommand)
		assert.Contains(t, err.Error(), "MAGE_X_TEST_UNSET_GENERATOR")
		assert.Empty(t, f.gitCalls)
		assert.Empty(t, f.commands)
	})
}

// TestFindMagexExecutable tests how magexExecutable picks the binary.
func TestFindMagexExecutable(t *testing.T) {
	buildInfo := func(path string, ok bool) func() (*debug.BuildInfo, bool) {
		return func() (*debug.BuildInfo, bool) { return &debug.BuildInfo{Path: path}, ok }
	}
	running := func(path string, err error) func() (string, error) {
		return func() (string, error) { return path, err }
	}
	onPath := func(path string, err error) func(string) (string, error) {
		return func(name string) (string, error) {
			assert.Equal(t, magexCommandName, name)
			return path, err
		}
	}

	tests := []struct {
		name       string
		buildInfo  func() (*debug.BuildInfo, bool)
		executable func() (string, error)
		lookPath   func(string) (string, error)
		want       string
		wantErr    string
	}{
		{
			name:       "the running magex binary",
			buildInfo:  buildInfo(magexMainPackage, true),
			executable: running("/opt/bin/../bin/magex", nil),
			lookPath:   onPath("/usr/bin/magex", nil),
			want:       filepath.Clean("/opt/bin/../bin/magex"),
		},
		{
			name:       "a magefile binary uses magex from PATH",
			buildInfo:  buildInfo("command-line-arguments", true),
			executable: running("/home/me/.magefile/abc123", nil),
			lookPath:   onPath("/usr/bin/magex", nil),
			want:       "/usr/bin/magex",
		},
		{
			name:       "no build info uses magex from PATH",
			buildInfo:  buildInfo("", false),
			executable: running("/tmp/prog", nil),
			lookPath:   onPath("/usr/bin/magex", nil),
			want:       "/usr/bin/magex",
		},
		{
			name:       "an unlocatable magex binary uses magex from PATH",
			buildInfo:  buildInfo(magexMainPackage, true),
			executable: running("", assert.AnError),
			lookPath:   onPath("/usr/bin/magex", nil),
			want:       "/usr/bin/magex",
		},
		{
			name:       "not magex and nothing on PATH",
			buildInfo:  buildInfo("example.com/tool", true),
			executable: running("/tmp/tool", nil),
			lookPath:   onPath("", exec.ErrNotFound),
			wantErr:    "the running program is not magex, and magex is not on PATH",
		},
		{
			name:       "unlocatable magex and nothing on PATH",
			buildInfo:  buildInfo(magexMainPackage, true),
			executable: running("", assert.AnError),
			lookPath:   onPath("", exec.ErrNotFound),
			wantErr:    "the running magex binary cannot be located",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := findMagexExecutable(tt.buildInfo, tt.executable, tt.lookPath)
			if tt.wantErr != "" {
				require.ErrorIs(t, err, errMagexNotFound)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestGenerateCheckTimeout tests the timeout setting.
func TestGenerateCheckTimeout(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  time.Duration
	}{
		{name: "default", value: "", want: 10 * time.Minute},
		{name: "explicit", value: "90s", want: 90 * time.Second},
		{name: "zero disables the limit", value: "0", want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeGenerateRepo(t)
			t.Setenv(envGenerateTimeout, tt.value)

			require.NoError(t, f.run())

			require.Len(t, f.commands, 1)
			assert.Equal(t, tt.want, f.commands[0].Timeout)
			assert.Contains(t, f.commands[0].Env, envGenerateTimeout+"="+tt.want.String(),
				"a child magex limits its go generate runs with the same value")
		})
	}
}

// TestGenerateCheckInvalidSettings tests that invalid settings fail before
// anything runs.
func TestGenerateCheckInvalidSettings(t *testing.T) {
	tests := []struct {
		name    string
		setting string
		value   string
		want    string
	}{
		{name: "bad duration", setting: envGenerateTimeout, value: "soon", want: "is not a duration"},
		{name: "negative duration", setting: envGenerateTimeout, value: "-1m", want: "must not be negative"},
		{name: "non-numeric diff lines", setting: envGenerateDiffLines, value: "many", want: "whole number"},
		{name: "negative diff lines", setting: envGenerateDiffLines, value: "-5", want: "whole number"},
		{name: "tool without version", setting: envGenerateTools, value: "golang.org/x/tools/cmd/stringer", want: "package@vX.Y.Z"},
		{name: "tool at latest", setting: envGenerateTools, value: "golang.org/x/tools/cmd/stringer@latest", want: "exact version"},
		{name: "empty command name", setting: envGenerateCommand, value: "'' generate", want: "command name must not be empty"},
		{name: "unterminated quote", setting: envGenerateCommand, value: "go generate 'x", want: "unterminated"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeGenerateRepo(t)
			t.Setenv(tt.setting, tt.value)

			err := f.run()

			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.setting)
			assert.Contains(t, err.Error(), tt.want)
			assert.Empty(t, f.gitCalls, "settings are validated before git runs")
			assert.Empty(t, f.installedLists)
			assert.Empty(t, f.commands)
		})
	}
}

// TestGenerateCheckNestedRefused tests that a generation command cannot run
// generate:check again.
func TestGenerateCheckNestedRefused(t *testing.T) {
	f := newFakeGenerateRepo(t)
	t.Setenv(envGenerateCheckRunning, trueValue)

	err := f.run()

	require.ErrorIs(t, err, errGenerateCheckNested)
	assert.Empty(t, f.commands)
}

// TestGenerateCheckCommandFailure tests that a failing generation command fails the check.
func TestGenerateCheckCommandFailure(t *testing.T) {
	f := newFakeGenerateRepo(t)
	f.runErr = assert.AnError

	err := f.run()

	require.ErrorIs(t, err, assert.AnError)
	assert.Contains(t, err.Error(), "code generation failed")
	assert.Equal(t, 2, f.statusCalls(), "the tree is inspected for leftovers, not for drift")
	assert.NotContains(t, f.out.String(), "git restore", "nothing to discard")
}

// TestGenerateCheckFailureLeftovers tests the cleanup hint after a failed
// generation that left files behind.
func TestGenerateCheckFailureLeftovers(t *testing.T) {
	tests := []struct {
		name   string
		prefix string
		want   []string
	}{
		{
			name: "from the repository root",
			want: []string{
				"  git restore --source=HEAD --staged --worktree -- pkg/a_gen.go pkg/old_gen.go\n",
				"  git clean -f -- 'pkg/new gen.go'\n",
			},
		},
		{
			name:   "from a subdirectory",
			prefix: "cmd/app/",
			want: []string{
				"  git restore --source=HEAD --staged --worktree -- ../../pkg/a_gen.go ../../pkg/old_gen.go\n",
				"  git clean -f -- '../../pkg/new gen.go'\n",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeGenerateRepo(t)
			f.prefix = tt.prefix
			f.statuses = []string{"", " M pkg/a_gen.go\x00?? pkg/new gen.go\x00 D pkg/old_gen.go\x00"}
			f.runErr = assert.AnError

			err := f.run()

			require.ErrorIs(t, err, assert.AnError)
			out := f.out.String()
			assert.Contains(t, out, "   M pkg/a_gen.go\n  ?? pkg/new gen.go\n   D pkg/old_gen.go\n")
			for _, want := range tt.want {
				assert.Contains(t, out, want)
			}
		})
	}
}

// TestCleanupCommands tests that cleanup commands always name exact paths.
func TestCleanupCommands(t *testing.T) {
	t.Run("long lists are split, never widened", func(t *testing.T) {
		many := make([]worktreeChange, maxCleanupPaths+1)
		for i := range many {
			many[i] = worktreeChange{Path: fmt.Sprintf("gen/f%02d.go", i), Code: "??", Status: ChangeAdded}
		}

		commands := cleanupCommands(many, "")

		require.Len(t, commands, 2)
		assert.Equal(t, maxCleanupPaths, strings.Count(commands[0], "gen/f"))
		assert.Equal(t, "git clean -f -- gen/f25.go", commands[1])
		for _, command := range commands {
			assert.NotContains(t, command, ":/")
		}
	})

	t.Run("paths git would read as globs or magic are literal", func(t *testing.T) {
		changes := []worktreeChange{
			{Path: "gen/[x].go", Code: " M", Status: ChangeModified},
			{Path: "gen/*.go", Code: " M", Status: ChangeModified},
			{Path: ":odd.go", Code: " M", Status: ChangeModified},
			{Path: "=cmd.go", Code: " M", Status: ChangeModified},
		}

		assert.Equal(t, []string{
			"git restore --source=HEAD --staged --worktree -- ':(literal)gen/[x].go' ':(literal)gen/*.go' ':(literal):odd.go' '=cmd.go'",
		}, cleanupCommands(changes, ""))
	})

	t.Run("an unknown current directory uses root-relative literal pathspecs", func(t *testing.T) {
		tracked := []worktreeChange{{Path: "a.go", Code: " M", Status: ChangeModified}}

		assert.Equal(t, []string{"git restore --source=HEAD --staged --worktree -- ':(top,literal)a.go'"},
			cleanupCommands(tracked, topPathspecPrefix))
	})

	assert.Empty(t, cleanupCommands(nil, ""))
}

// TestCleanupCommandsRealRepository runs the suggested commands with real git
// from a subdirectory and checks that they discard exactly the listed files:
// the tree is clean afterwards, and an edit hidden by assume-unchanged, in a
// file whose name a glob for another path would match, survives.
func TestCleanupCommandsRealRepository(t *testing.T) {
	dir, _ := newGitTestRepo(t)
	commitFiles(t, dir, "seed", map[string]string{
		"sub/keep.txt": "keep\n", "gone.txt": "gone\n", "a1.txt": "one\n", "a[1].txt": "bracket\n",
	})
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("changed\n"), 0o600))
	require.NoError(t, os.Remove(filepath.Join(dir, "gone.txt")))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "staged.txt"), []byte("staged\n"), 0o600))
	runGit(t, dir, "add", "staged.txt")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a[1].txt"), []byte("changed\n"), 0o600))
	for i := range maxCleanupPaths + 3 {
		name := filepath.Join(dir, "gen dir", fmt.Sprintf("new file %02d.txt", i))
		require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o750))
		require.NoError(t, os.WriteFile(name, []byte("new\n"), 0o600))
	}
	// A local edit that git status does not report.
	runGit(t, dir, "update-index", "--assume-unchanged", "a1.txt")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a1.txt"), []byte("local edit\n"), 0o600))

	sub := filepath.Join(dir, "sub")
	t.Chdir(sub)
	c := newGenerateChecker()
	changes, err := c.status(t.Context())
	require.NoError(t, err)
	require.Len(t, changes, 4+maxCleanupPaths+3)
	prefix, err := c.gitOutput(t.Context(), "", nil, "rev-parse", "--show-prefix")
	require.NoError(t, err)

	for _, command := range cleanupCommands(changes, strings.TrimSpace(prefix)) {
		argv, parseErr := ParseCommandLine(command)
		require.NoError(t, parseErr)
		runGit(t, sub, argv[1:]...)
	}

	assert.Empty(t, runGit(t, dir, "status", "--porcelain", "--untracked-files=all"))
	data, err := os.ReadFile(filepath.Join(dir, "a1.txt")) //nolint:gosec // G304: test temp file
	require.NoError(t, err)
	assert.Equal(t, "local edit\n", string(data), "files the check did not list are left alone")
}

// driftStatus is a git status with a modified, an untracked, and a deleted file.
const driftStatus = " M pkg/a_gen.go\x00?? pkg/new_gen.go\x00 D pkg/old_gen.go\x00"

// TestGenerateCheckDriftLocal tests the drift report outside GitHub Actions.
func TestGenerateCheckDriftLocal(t *testing.T) {
	f := newFakeGenerateRepo(t)
	f.statuses = []string{"", driftStatus}
	f.stat = " pkg/a_gen.go   | 2 +-\n pkg/new_gen.go | 1 +\n pkg/old_gen.go | 1 -\n 3 files changed\n"
	f.patch = "diff --git a/pkg/a_gen.go b/pkg/a_gen.go\n-old\n+new\n"

	err := f.run()

	require.ErrorIs(t, err, ErrGeneratedFilesNeedRegen)
	assert.Equal(t, "generated files need to be regenerated: `magex generate` changed 3 files; "+
		"run `magex generate` and commit the result", err.Error())

	out := f.out.String()
	for _, want := range []string{
		"pkg/a_gen.go: error: [generated code drift] modified by `magex generate`\n",
		"pkg/new_gen.go: error: [generated code drift] added (untracked) by `magex generate`\n",
		"pkg/old_gen.go: error: [generated code drift] deleted by `magex generate`\n",
		f.stat,
		f.patch,
	} {
		assert.Contains(t, out, want)
	}
	assert.NotContains(t, out, "::", "no workflow commands outside GitHub Actions")

	assert.Equal(t, []string{"pkg/new_gen.go"}, f.addedPathspecs, "only untracked files are marked intent-to-add")
	diffs := 0
	for _, call := range f.gitCalls {
		sub := gitSubcommand(call.args)
		if sub[0] != "add" && sub[0] != "diff" {
			continue
		}
		assert.Equal(t, f.top, call.dir)
		require.NotEmpty(t, call.env)
		assert.True(t, strings.HasPrefix(call.env[0], "GIT_INDEX_FILE="), "git %v must use a temporary index", call.args)
		assert.NotEqual(t, "GIT_INDEX_FILE="+filepath.Join(f.top, ".git", "index"), call.env[0])
		assert.Equal(t, []string{"-c", "core.splitIndex=false"}, call.args[:2], "no sharedindex file is written")
		if sub[0] == "diff" {
			diffs++
			assert.Contains(t, strings.Join(call.args, " "), "-c core.quotePath=false", "non-ASCII paths are not escaped")
			assert.Equal(t, "HEAD", sub[1], "staged changes are included")
			assert.Equal(t, "--", sub[len(sub)-1], "a file named HEAD is not read as a revision")
			if slices.Contains(sub, "--stat") {
				assert.Contains(t, sub, "--stat-count=200")
			}
		}
	}
	assert.Equal(t, 2, diffs, "git diff --stat and git diff")
}

// TestGenerateCheckListCaps tests that long file lists are capped in the log.
func TestGenerateCheckListCaps(t *testing.T) {
	var status strings.Builder
	for i := range maxListedChanges + 5 {
		fmt.Fprintf(&status, "?? gen/f%03d.go\x00", i)
	}

	t.Run("drift annotations", func(t *testing.T) {
		f := newFakeGenerateRepo(t)
		f.statuses = []string{"", status.String()}

		require.ErrorIs(t, f.run(), ErrGeneratedFilesNeedRegen)

		out := f.out.String()
		assert.Equal(t, maxListedChanges, strings.Count(out, "error: [generated code drift] added (untracked)"))
		assert.Contains(t, out, "error: [generated code drift] ... and 5 more files changed by `magex generate`\n")
		assert.NotContains(t, out, fmt.Sprintf("gen/f%03d.go: error", maxListedChanges))
	})

	t.Run("dirty tree", func(t *testing.T) {
		f := newFakeGenerateRepo(t)
		f.statuses = []string{status.String()}

		require.ErrorIs(t, f.run(), errGenerateTreeDirty)

		out := f.out.String()
		assert.Equal(t, maxListedChanges, strings.Count(out, "  ?? gen/f"))
		assert.Contains(t, out, "  ... and 5 more files\n")
	})
}

// TestGenerateCheckDriftInGitHubActions tests annotations, log fencing, and
// the step summary.
func TestGenerateCheckDriftInGitHubActions(t *testing.T) {
	f := newFakeGenerateRepo(t)
	summary := f.inActions()
	f.statuses = []string{"", driftStatus}
	f.stat = " pkg/a_gen.go | 2 +-\n"
	f.patch = "diff --git a/pkg/a_gen.go b/pkg/a_gen.go\n ::error::not a command\n-old\n+new\n"

	err := f.run()
	require.ErrorIs(t, err, ErrGeneratedFilesNeedRegen)

	out := f.out.String()
	assert.Contains(t, out, "::error file=pkg/a_gen.go,title=generated code drift::modified by `magex generate`\n")
	assert.Contains(t, out, "::error file=pkg/new_gen.go,title=generated code drift::added (untracked) by `magex generate`\n")
	assert.Contains(t, out, "::error file=pkg/old_gen.go,title=generated code drift::deleted by `magex generate`\n")
	assert.Contains(t, out, "::group::git diff (4 lines)\n")
	assert.Contains(t, out, "::endgroup::\n")

	// Repository text is fenced so a diff line cannot run a workflow command.
	beforeDiff, afterDiff, found := strings.Cut(out, f.patch)
	require.True(t, found)
	lines := strings.Split(strings.TrimSuffix(beforeDiff, "\n"), "\n")
	token, found := strings.CutPrefix(lines[len(lines)-1], "::stop-commands::")
	require.True(t, found, "the diff is preceded by ::stop-commands::")
	require.NotEmpty(t, token)
	assert.True(t, strings.HasPrefix(afterDiff, "::"+token+"::\n"), "commands resume right after the diff")

	data, err := os.ReadFile(summary) //nolint:gosec // G304: test temp file
	require.NoError(t, err)
	md := string(data)
	assert.Contains(t, md, "### Generated code is out of date\n")
	assert.Contains(t, md, "`magex generate` changed 3 files:\n")
	assert.Contains(t, md, "- `pkg/a_gen.go` (modified)\n- `pkg/new_gen.go` (added (untracked))\n- `pkg/old_gen.go` (deleted)\n")
	assert.Contains(t, md, "Run `magex generate` and commit the result.\n")
	assert.Contains(t, md, "<details>\n<summary>Diff (4 lines)</summary>\n\n```diff\n"+f.patch+"```\n")
}

// TestGenerateCheckDiffLineCap tests MAGE_X_GENERATE_DIFF_LINES.
func TestGenerateCheckDiffLineCap(t *testing.T) {
	lines := make([]string, 10)
	for i := range lines {
		lines[i] = fmt.Sprintf("+line %d", i+1)
	}
	patch := strings.Join(lines, "\n") + "\n"

	t.Run("caps the printed diff and counts the rest", func(t *testing.T) {
		f := newFakeGenerateRepo(t)
		summary := f.inActions()
		t.Setenv(envGenerateDiffLines, "3")
		f.statuses = []string{"", " M a_gen.go\x00"}
		f.patch = patch

		require.ErrorIs(t, f.run(), ErrGeneratedFilesNeedRegen)

		out := f.out.String()
		assert.Contains(t, out, "::group::git diff (first 3 of 10 lines)\n")
		assert.Contains(t, out, "+line 3\n")
		assert.NotContains(t, out, "+line 4")
		assert.Contains(t, out, "... 7 more diff lines omitted; raise MAGE_X_GENERATE_DIFF_LINES (now 3) to see more\n")

		data, err := os.ReadFile(summary) //nolint:gosec // G304: test temp file
		require.NoError(t, err)
		assert.Contains(t, string(data), "<summary>Diff (first 3 of 10 lines)</summary>")
		assert.NotContains(t, string(data), "+line 4")
		assert.Contains(t, string(data), "... 7 more diff lines omitted")
	})

	t.Run("zero prints no diff lines", func(t *testing.T) {
		f := newFakeGenerateRepo(t)
		t.Setenv(envGenerateDiffLines, "0")
		f.statuses = []string{"", " M a_gen.go\x00"}
		f.patch = patch

		require.ErrorIs(t, f.run(), ErrGeneratedFilesNeedRegen)

		assert.NotContains(t, f.out.String(), "+line")
		assert.Contains(t, f.out.String(), "... 10 more diff lines omitted")
	})
}

// TestCapDiff tests capDiff.
func TestCapDiff(t *testing.T) {
	tests := []struct {
		name  string
		patch string
		limit int
		want  cappedDiff
	}{
		{name: "empty", patch: "", limit: 5, want: cappedDiff{}},
		{name: "under the limit", patch: "a\nb\n", limit: 5, want: cappedDiff{text: "a\nb\n", shown: 2, total: 2}},
		{name: "at the limit", patch: "a\nb", limit: 2, want: cappedDiff{text: "a\nb\n", shown: 2, total: 2}},
		{name: "over the limit", patch: "a\nb\nc\n", limit: 1, want: cappedDiff{text: "a\n", shown: 1, total: 3}},
		{name: "zero limit", patch: "a\nb\n", limit: 0, want: cappedDiff{shown: 0, total: 2}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := capDiff(tt.patch, tt.limit)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.want.total-tt.want.shown, got.omitted())
		})
	}
}

// TestParsePorcelainStatus tests parsePorcelainStatus.
func TestParsePorcelainStatus(t *testing.T) {
	t.Run("parses entries", func(t *testing.T) {
		out := " M mod.go\x00?? dir/new file.go\x00 D gone.go\x00A  staged.go\x00R  renamed.go\x00orig.go\x00MM both.go\x00"

		got, err := parsePorcelainStatus(out)

		require.NoError(t, err)
		assert.Equal(t, []worktreeChange{
			{Path: "mod.go", Code: " M", Status: ChangeModified},
			{Path: "dir/new file.go", Code: "??", Status: ChangeAdded},
			{Path: "gone.go", Code: " D", Status: ChangeDeleted},
			{Path: "staged.go", Code: "A ", Status: ChangeAdded},
			{Path: "renamed.go", Code: "R ", Status: ChangeModified},
			{Path: "both.go", Code: "MM", Status: ChangeModified},
		}, got)
	})

	t.Run("empty output is a clean tree", func(t *testing.T) {
		got, err := parsePorcelainStatus("")
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	for _, bad := range []string{"M\x00", "XYZpath\x00", "R  renamed.go\x00"} {
		t.Run("rejects "+strings.TrimSuffix(bad, "\x00"), func(t *testing.T) {
			_, err := parsePorcelainStatus(bad)
			require.ErrorIs(t, err, errGitStatusUnparseable)
		})
	}
}

// TestJoinCommandLineRoundTrip tests that joinCommandLine output parses back
// into the same argv.
func TestJoinCommandLineRoundTrip(t *testing.T) {
	tests := [][]string{
		{"magex", "generate"},
		{"/opt/my tools/magex", "generate"},
		{"/opt/it's/magex", "generate:all"},
		{`C:\Program Files\magex\magex.exe`, "generate"},
		{"go", "generate", "-tags", "a,b", "./..."},
		{"tool", "", "--name=a b", `quote"inside`, "ünïcödé"},
		{"tool", "$HOME/x", "${SET}", "$$", `C:\tools\gen.exe`, `back\slash\`, "a;b", "x|y"},
	}
	// A lookup that knows every name proves nothing is expanded again.
	expandAll := func(string) (string, bool) { return "EXPANDED", true }
	for _, argv := range tests {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			line := joinCommandLine(argv)
			got, err := ParseCommandLine(line)
			require.NoError(t, err)
			assert.Equal(t, argv, got)
			got, err = ExpandCommandLine(line, expandAll)
			require.NoError(t, err)
			assert.Equal(t, argv, got)
		})
	}
	assert.Equal(t, "go generate ./...", joinCommandLine([]string{"go", "generate", "./..."}),
		"plain arguments are not quoted")
	assert.Equal(t, "rm -- '=name' a=b", joinCommandLine([]string{"rm", "--", "=name", "a=b"}),
		"a leading = is quoted so zsh does not expand it to a command path")
}

// TestDriftSummaryMarkdown tests the escaping and limits of the step summary.
func TestDriftSummaryMarkdown(t *testing.T) {
	t.Run("fences outlast backticks in the content", func(t *testing.T) {
		drift := []worktreeChange{{Path: "odd`name.go", Code: " M", Status: ChangeModified}}
		diff := capDiff("+```go\n+x := 1\n", 10)

		md := driftSummary("magex generate", drift, diff)

		assert.Contains(t, md, "- ``odd`name.go`` (modified)\n")
		assert.Contains(t, md, "````diff\n+```go\n+x := 1\n````\n")
	})

	t.Run("caps the file list", func(t *testing.T) {
		drift := make([]worktreeChange, maxSummaryFiles+2)
		for i := range drift {
			drift[i] = worktreeChange{Path: fmt.Sprintf("f%04d.go", i), Code: "??", Status: ChangeAdded}
		}

		md := driftSummary("magex generate", drift, cappedDiff{})

		assert.Contains(t, md, fmt.Sprintf("`f%04d.go`", maxSummaryFiles-1))
		assert.NotContains(t, md, fmt.Sprintf("`f%04d.go`", maxSummaryFiles))
		assert.Contains(t, md, "- ... and 2 more files\n")
		assert.NotContains(t, md, "<details>")
	})

	t.Run("caps the file list by size", func(t *testing.T) {
		drift := make([]worktreeChange, 200)
		for i := range drift {
			drift[i] = worktreeChange{Path: fmt.Sprintf("%04d/%s.go", i, strings.Repeat("d", 1000)), Code: "??", Status: ChangeAdded}
		}

		md := driftSummary("magex generate", drift, cappedDiff{})

		assert.Less(t, len(md), maxSummaryListBytes+1024)
		assert.Contains(t, md, " more files\n")
	})

	t.Run("stays under the GitHub limit with the largest diff", func(t *testing.T) {
		line := "+" + strings.Repeat("x", 1023) + "\n"
		diff := capDiff(strings.Repeat(line, 2*maxDiffBytes/len(line)), 1_000_000)
		drift := make([]worktreeChange, maxSummaryFiles+10)
		for i := range drift {
			drift[i] = worktreeChange{Path: strings.Repeat("p", 4000) + strconv.Itoa(i), Code: " M", Status: ChangeModified}
		}

		md := driftSummary("magex generate", drift, diff)

		assert.Less(t, len(md), 1<<20)
		assert.Contains(t, md, "the printed diff is limited to 256 KiB")
	})
}

// TestDiffCapper tests the streaming line and byte caps.
func TestDiffCapper(t *testing.T) {
	t.Run("counts every line while keeping the first", func(t *testing.T) {
		w := newDiffCapper(2, 1<<10)
		for _, chunk := range []string{"a\nb", "\nc\n", "d\n", "e"} {
			n, err := w.Write([]byte(chunk))
			require.NoError(t, err)
			assert.Equal(t, len(chunk), n)
		}

		got := w.result()

		assert.Equal(t, cappedDiff{text: "a\nb\n", shown: 2, total: 5}, got)
		assert.Contains(t, got.omittedNote(), "3 more diff lines omitted; raise "+envGenerateDiffLines)
	})

	t.Run("stops at the byte limit on a line boundary", func(t *testing.T) {
		w := newDiffCapper(100, 10)
		w.add([]byte("1234\n5678\nabcdefgh\nx\n"))

		got := w.result()

		assert.Equal(t, cappedDiff{text: "1234\n5678\n", shown: 2, total: 4, byteCapped: true}, got)
		assert.Equal(t, "... 2 more diff lines omitted; the printed diff is limited to 256 KiB", got.omittedNote())
	})

	t.Run("a huge single line is counted without being kept", func(t *testing.T) {
		w := newDiffCapper(100, 16)
		w.add([]byte(strings.Repeat("y", 1<<20)))

		got := w.result()

		assert.Equal(t, cappedDiff{shown: 0, total: 1, byteCapped: true}, got)
		assert.Less(t, cap(w.line), 64, "the long line is not buffered")
	})
}

// TestRenderDiffRealRepository runs renderDiff against real git: staged,
// unstaged, and untracked changes all appear, non-ASCII paths are printed as
// they are, and the real index does not change.
func TestRenderDiffRealRepository(t *testing.T) {
	dir, _ := newGitTestRepo(t)
	commitFiles(t, dir, "seed", map[string]string{"staged.go": "package a\n", "modified.go": "package a\n"})
	require.NoError(t, os.WriteFile(filepath.Join(dir, "staged.go"), []byte("package a\n\nvar Staged = 1\n"), 0o600))
	runGit(t, dir, "add", "staged.go")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "modified.go"), []byte("package a\n\nvar Modified = 1\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ünï_gen.go"), []byte("package a\n\nvar New = 1\n"), 0o600))
	// With a split index, updating a copy of the index must not write a
	// sharedindex file into the repository.
	runGit(t, dir, "config", "core.splitIndex", "true")
	runGit(t, dir, "update-index", "--split-index")
	statusBefore := runGit(t, dir, "status", "--porcelain")

	c := newGenerateChecker()
	drift, err := c.status(t.Context())
	require.NoError(t, err)
	require.Len(t, drift, 3)
	top, err := c.gitOutput(t.Context(), "", nil, "rev-parse", "--show-toplevel")
	require.NoError(t, err)
	sharedIndexes := filepath.Join(dir, ".git", "sharedindex.*")
	sharedBefore, err := filepath.Glob(sharedIndexes)
	require.NoError(t, err)
	require.NotEmpty(t, sharedBefore)

	stat, diff, err := c.renderDiff(t.Context(), strings.TrimSpace(top), drift, 1000)
	require.NoError(t, err)

	sharedAfter, err := filepath.Glob(sharedIndexes)
	require.NoError(t, err)
	assert.Equal(t, sharedBefore, sharedAfter, "no sharedindex file is written for the temporary index")
	for _, name := range []string{"staged.go", "modified.go", "ünï_gen.go"} {
		assert.Contains(t, stat, " "+name+" ")
	}
	assert.NotContains(t, stat, `\303`, "paths are not octal-escaped")
	assert.Contains(t, diff.text, "+var Staged = 1\n", "a file the generator staged is in the diff")
	assert.Contains(t, diff.text, "+var Modified = 1\n")
	assert.Contains(t, diff.text, "+++ b/ünï_gen.go\n")
	assert.Equal(t, diff.shown, diff.total)
	assert.Equal(t, statusBefore, runGit(t, dir, "status", "--porcelain"), "the real index is unchanged")
}

// TestMarkdownCode tests markdownCode.
func TestMarkdownCode(t *testing.T) {
	assert.Equal(t, "`plain`", markdownCode("plain"))
	assert.Equal(t, "``a`b``", markdownCode("a`b"))
	assert.Equal(t, "`` `edge ``", markdownCode("`edge"))
}

// TestEnvNonNegativeInt tests envNonNegativeInt.
func TestEnvNonNegativeInt(t *testing.T) {
	const name = "MAGE_X_TEST_NON_NEGATIVE_INT"

	t.Setenv(name, "")
	got, err := envNonNegativeInt(name, 7)
	require.NoError(t, err)
	assert.Equal(t, 7, got)

	t.Setenv(name, " 12 ")
	got, err = envNonNegativeInt(name, 7)
	require.NoError(t, err)
	assert.Equal(t, 12, got)

	for _, bad := range []string{"-1", "1.5", "ten"} {
		t.Setenv(name, bad)
		_, err = envNonNegativeInt(name, 7)
		require.ErrorIs(t, err, errEnvValueInvalid)
		assert.Contains(t, err.Error(), name)
	}
}

// TestLookPathIn tests lookPathIn.
func TestLookPathIn(t *testing.T) {
	empty, withTool := t.TempDir(), t.TempDir()
	tool := filepath.Join(withTool, executableName("gen", runtime.GOOS))
	require.NoError(t, os.WriteFile(tool, []byte("bin"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(withTool, executableName("dir", runtime.GOOS)), 0o750))

	assert.Equal(t, tool, lookPathIn("gen", []string{empty, withTool}))
	assert.Equal(t, "other", lookPathIn("other", []string{empty, withTool}))
	assert.Equal(t, "dir", lookPathIn("dir", []string{withTool}), "directories are not executables")
	assert.Equal(t, "./gen", lookPathIn("./gen", []string{withTool}), "paths are used as given")
}

// genGenerator is a tiny generator for TestGenerateCheckRealRepository: it
// writes version_gen.go from version.txt and deletes obsolete_gen.go.
const genGenerator = `package main

import (
	"errors"
	"io/fs"
	"os"
	"strings"
)

func main() {
	version, err := os.ReadFile("version.txt")
	if err != nil {
		panic(err)
	}
	out := "// Code generated by gen; DO NOT EDIT.\n\npackage version\n\n" +
		"// Version is the generated version.\nconst Version = \"" + strings.TrimSpace(string(version)) + "\"\n"
	if err := os.WriteFile("version_gen.go", []byte(out), 0o644); err != nil {
		panic(err)
	}
	if err := os.Remove("obsolete_gen.go"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		panic(err)
	}
}
`

// generatedVersion is what genGenerator writes for version v.
func generatedVersion(v string) string {
	return "// Code generated by gen; DO NOT EDIT.\n\npackage version\n\n" +
		"// Version is the generated version.\nconst Version = \"" + v + "\"\n"
}

// TestGenerateCheckRealRepository runs generate:check end to end with real git
// and a real `go run` generator, without network access.
func TestGenerateCheckRealRepository(t *testing.T) {
	if testing.Short() {
		t.Skip("runs git and compiles a generator")
	}
	isolateGitTestEnv(t)
	clearGenerateCheckSettings(t)
	t.Setenv(envGenerateCommand, "go generate ./...")
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")

	dir := t.TempDir()
	runGit(t, dir, "init", "-q")
	commitFiles(t, dir, "stale generated code", map[string]string{
		"go.mod":                      "module example.com/gencheck\n\ngo 1.22\n",
		"tools/gen/main.go":           genGenerator,
		"pkg/version/version.go":      "package version\n\n//go:generate go run example.com/gencheck/tools/gen\n",
		"pkg/version/version.txt":     "1.1.0\n",
		"pkg/version/version_gen.go":  generatedVersion("1.0.0"),
		"pkg/version/obsolete_gen.go": "package version\n",
	})
	t.Chdir(dir)

	check := func() (string, error) {
		var out bytes.Buffer
		c := newGenerateChecker()
		c.stdout, c.stderr = &out, &out
		c.actions = actionsOutput{out: &out, getenv: func(string) string { return "" }, random: rand.Reader}
		err := c.run(t.Context())
		return out.String(), err
	}

	// A stale generated file and a file the generator removes fail the check.
	out, err := check()
	require.ErrorIs(t, err, ErrGeneratedFilesNeedRegen, out)
	assert.Contains(t, out, "pkg/version/version_gen.go: error: [generated code drift] modified by `go generate ./...`\n")
	assert.Contains(t, out, "pkg/version/obsolete_gen.go: error: [generated code drift] deleted by `go generate ./...`\n")
	assert.Contains(t, out, `-const Version = "1.0.0"`)
	assert.Contains(t, out, `+const Version = "1.1.0"`)
	assert.Contains(t, err.Error(), "run `go generate ./...` and commit the result")

	// The regenerated code stays in place, ready to commit.
	data, err := os.ReadFile(filepath.Join(dir, "pkg", "version", "version_gen.go")) //nolint:gosec // G304: test temp file
	require.NoError(t, err)
	assert.Equal(t, generatedVersion("1.1.0"), string(data))
	assert.Equal(t, "D pkg/version/obsolete_gen.go\n M pkg/version/version_gen.go", runGit(t, dir, "status", "--porcelain"))

	// The uncommitted result makes the next run refuse to start.
	_, err = check()
	require.ErrorIs(t, err, errGenerateTreeDirty)

	// Committing the regenerated code makes the check pass.
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-q", "-m", "regenerate")
	out, err = check()
	require.NoError(t, err, out)

	// A generated file missing from the repository is reported as untracked
	// and shown as a new file, without changing the real index.
	runGit(t, dir, "rm", "-q", "pkg/version/version_gen.go")
	runGit(t, dir, "commit", "-q", "-m", "drop the generated file")
	out, err = check()
	require.ErrorIs(t, err, ErrGeneratedFilesNeedRegen, out)
	assert.Contains(t, out, "pkg/version/version_gen.go: error: [generated code drift] added (untracked) by `go generate ./...`\n")
	assert.Contains(t, out, "pkg/version/version_gen.go | 6 ++++++\n")
	assert.Contains(t, out, "new file mode")
	assert.Equal(t, "?? pkg/version/version_gen.go", runGit(t, dir, "status", "--porcelain"))
}
