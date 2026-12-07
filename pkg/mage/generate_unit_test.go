package mage

import (
	"context"
	"os"
	osexec "os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// generateMockRunner mocks command runner for generate tests
type generateMockRunner struct {
	RunCmdErr       error
	RunCmdOutputVal string
	RunCmdOutputErr error
	Commands        []string
}

func (m *generateMockRunner) RunCmd(cmd string, args ...string) error {
	m.Commands = append(m.Commands, cmd+" "+filepath.Join(args...))
	return m.RunCmdErr
}

func (m *generateMockRunner) RunCmdOutput(cmd string, args ...string) (string, error) {
	return m.RunCmdOutputVal, m.RunCmdOutputErr
}

func (m *generateMockRunner) RunCmdInDir(dir, cmd string, args ...string) error {
	return nil
}

// generateDirCall is one command recorded by generateDirRunner.
type generateDirCall struct {
	dir  string
	name string
	args []string
}

// generateDirRunner records commands with the directory they run in.
type generateDirRunner struct {
	calls []generateDirCall
	err   error
}

func (r *generateDirRunner) RunCmd(name string, args ...string) error {
	return r.RunCmdInDir("", name, args...)
}

func (r *generateDirRunner) RunCmdOutput(name string, args ...string) (string, error) {
	return "", r.RunCmdInDir("", name, args...)
}

func (r *generateDirRunner) RunCmdInDir(dir, name string, args ...string) error {
	r.calls = append(r.calls, generateDirCall{dir: dir, name: name, args: args})
	return r.err
}

func (r *generateDirRunner) RunCmdOutputInDir(dir, name string, args ...string) (string, error) {
	return "", r.RunCmdInDir(dir, name, args...)
}

// setupGenerateProject creates a repository layout in a temporary directory,
// makes it the working directory, and installs a recording runner. files maps
// slash paths to contents.
func setupGenerateProject(t *testing.T, files map[string]string) (string, *generateDirRunner) {
	t.Helper()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	for name, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
	}
	t.Chdir(dir)

	t.Setenv("MAGE_X_BUILD_TAGS", "")
	t.Setenv("MAGE_X_TEST_EXCLUDE_MODULES", "")
	t.Setenv("MAGE_X_VERBOSE", "")
	t.Setenv(envGenerateTimeout, "")
	t.Setenv(envGenerateCheckRunning, "")
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	TestResetConfig()
	t.Cleanup(TestResetConfig)

	runner := &generateDirRunner{}
	originalRunner := GetRunner()
	require.NoError(t, SetRunner(runner))
	t.Cleanup(func() {
		require.NoError(t, SetRunner(originalRunner))
	})
	return dir, runner
}

// generateDirective is a Go file with a //go:generate directive.
const generateDirective = "package main\n\n//go:generate echo hello\n\nfunc main() {}\n"

// TestGenerateDefaultUnit tests that Generate.Default covers every module
func TestGenerateDefaultUnit(t *testing.T) {
	t.Run("runs go generate on every package of every module", func(t *testing.T) {
		dir, runner := setupGenerateProject(t, map[string]string{
			"go.mod":               "module example.com/root\n\ngo 1.22\n",
			"main.go":              "package main\n",
			"internal/pkg/pkg.go":  "package pkg\n\n//go:generate echo pkg\n",
			"tools/go.mod":         "module example.com/root/tools\n\ngo 1.22\n",
			"tools/tools.go":       "package tools\n\n//go:generate echo tools\n",
			"magefiles/go.mod":     "module example.com/root/magefiles\n\ngo 1.22\n",
			"magefiles/mage.go":    generateDirective,
			"vendor/x/go.mod":      "module example.com/x\n\ngo 1.22\n",
			"vendor/x/vendor.go":   generateDirective,
			"nodirective/go.mod":   "module example.com/root/nodirective\n\ngo 1.22\n",
			"nodirective/plain.go": "package nodirective\n",
		})
		t.Setenv("MAGE_X_TEST_EXCLUDE_MODULES", "magefiles")
		TestResetConfig()

		require.NoError(t, Generate{}.Default())

		want := []string{"generate", "./..."}
		require.Len(t, runner.calls, 2,
			"root (directive in a subpackage) and tools, not the excluded, vendored, or directive-free ones")
		assert.Equal(t, generateDirCall{dir: dir, name: "go", args: want}, runner.calls[0])
		assert.Equal(t, generateDirCall{dir: filepath.Join(dir, "tools"), name: "go", args: want}, runner.calls[1])
	})

	t.Run("does not scan excluded modules for directives", func(t *testing.T) {
		_, runner := setupGenerateProject(t, map[string]string{
			"go.mod":            "module example.com/root\n\ngo 1.22\n",
			"main.go":           "package main\n",
			"magefiles/go.mod":  "module example.com/root/magefiles\n\ngo 1.22\n",
			"magefiles/mage.go": generateDirective,
		})
		t.Setenv("MAGE_X_TEST_EXCLUDE_MODULES", "magefiles")
		TestResetConfig()

		require.NoError(t, Generate{}.Default())
		assert.Empty(t, runner.calls, "the only directive is in an excluded module")
	})

	t.Run("skips modules in directories Go tooling ignores", func(t *testing.T) {
		dir, runner := setupGenerateProject(t, map[string]string{
			"go.mod":                            "module example.com/root\n\ngo 1.22\n",
			"main.go":                           "package main\n",
			"testdata/fixture/go.mod":           "module example.com/fixture\n\ngo 1.22\n",
			"testdata/fixture/gen.go":           generateDirective,
			"_examples/demo/go.mod":             "module example.com/demo\n\ngo 1.22\n",
			"_examples/demo/gen.go":             generateDirective,
			".github/test-module/go.mod":        "module example.com/test-module\n\ngo 1.22\n",
			".github/test-module/gen.go":        generateDirective,
			"internal/testdata/nested/go.mod":   "module example.com/nested\n\ngo 1.22\n",
			"internal/testdata/nested/gen.go":   generateDirective,
			"services/api/go.mod":               "module example.com/api\n\ngo 1.22\n",
			"services/api/handlers/handlers.go": "package handlers\n",
		})

		require.NoError(t, Generate{}.Default())
		assert.Empty(t, runner.calls, "only ignored directories have directives")

		require.NoError(t, os.WriteFile(filepath.Join(dir, "services", "api", "gen.go"), []byte(generateDirective), 0o600))
		require.NoError(t, Generate{}.Default())
		require.Len(t, runner.calls, 1, "only services/api has a directive")
		assert.Equal(t, filepath.Join(dir, "services", "api"), runner.calls[0].dir)
	})

	t.Run("passes the configured build tags", func(t *testing.T) {
		_, runner := setupGenerateProject(t, map[string]string{
			"go.mod":  "module example.com/root\n\ngo 1.22\n",
			"main.go": generateDirective,
		})
		t.Setenv("MAGE_X_BUILD_TAGS", "integration, e2e")
		TestResetConfig()

		require.NoError(t, Generate{}.Default())

		require.Len(t, runner.calls, 1)
		assert.Equal(t, []string{"generate", "-tags", "integration,e2e", "./..."}, runner.calls[0].args)
	})

	t.Run("lists files in verbose mode", func(t *testing.T) {
		_, runner := setupGenerateProject(t, map[string]string{
			"go.mod":  "module example.com/root\n\ngo 1.22\n",
			"main.go": generateDirective,
		})
		t.Setenv("MAGE_X_VERBOSE", "true")
		TestResetConfig()

		require.NoError(t, Generate{}.Default())

		require.Len(t, runner.calls, 1)
		assert.Equal(t, []string{"generate", "-v", "./..."}, runner.calls[0].args)
	})

	t.Run("runs nothing without generate directives", func(t *testing.T) {
		_, runner := setupGenerateProject(t, map[string]string{
			"go.mod":  "module example.com/root\n\ngo 1.22\n",
			"main.go": "package main\n\nfunc main() {}\n",
		})

		require.NoError(t, Generate{}.Default())
		assert.Empty(t, runner.calls)
	})

	t.Run("runs nothing without a go module", func(t *testing.T) {
		_, runner := setupGenerateProject(t, map[string]string{"main.go": generateDirective})

		require.NoError(t, Generate{}.Default())
		assert.Empty(t, runner.calls)
	})

	t.Run("returns an error naming the failed module", func(t *testing.T) {
		_, runner := setupGenerateProject(t, map[string]string{
			"go.mod":       "module example.com/root\n\ngo 1.22\n",
			"main.go":      generateDirective,
			"tools/go.mod": "module example.com/root/tools\n\ngo 1.22\n",
			"tools/gen.go": generateDirective,
		})
		runner.err = assert.AnError

		err := Generate{}.Default()

		require.ErrorIs(t, err, errMultipleModuleErrors)
		assert.Contains(t, err.Error(), "go generate failed")
		assert.Contains(t, err.Error(), "main module: ")
		assert.Contains(t, err.Error(), "tools: ")
		assert.Contains(t, err.Error(), assert.AnError.Error())
		assert.Len(t, runner.calls, 2, "a failing module does not stop the others")
	})
}

// TestGenerateDefaultFromSubdirectory tests that Generate.Default works on the
// module that contains the current directory.
func TestGenerateDefaultFromSubdirectory(t *testing.T) {
	t.Run("a package directory generates its module", func(t *testing.T) {
		dir, runner := setupGenerateProject(t, map[string]string{
			"go.mod":             "module example.com/root\n\ngo 1.22\n",
			"pkg/version/gen.go": "package version\n\n//go:generate echo version\n",
			"tools/go.mod":       "module example.com/root/tools\n\ngo 1.22\n",
			"tools/gen.go":       generateDirective,
		})
		sub := filepath.Join(dir, "pkg", "version")
		t.Chdir(sub)

		require.NoError(t, Generate{}.Default())

		require.Len(t, runner.calls, 2, "the enclosing root module and the module nested in it")
		assert.Equal(t, dir, runner.calls[0].dir)
		assert.Equal(t, filepath.Join(dir, "tools"), runner.calls[1].dir)
		cwd, err := os.Getwd()
		require.NoError(t, err)
		assert.True(t, sameDirectory(sub, cwd), "the working directory is restored")
	})

	t.Run("a directory inside a nested module generates that module", func(t *testing.T) {
		dir, runner := setupGenerateProject(t, map[string]string{
			"go.mod":             "module example.com/root\n\ngo 1.22\n",
			"main.go":            generateDirective,
			"tools/go.mod":       "module example.com/root/tools\n\ngo 1.22\n",
			"tools/gen/gen.go":   "package gen\n\n//go:generate echo tools\n",
			"tools/gen/other.go": "package gen\n",
		})
		t.Chdir(filepath.Join(dir, "tools", "gen"))

		require.NoError(t, Generate{}.Default())

		require.Len(t, runner.calls, 1)
		assert.Equal(t, filepath.Join(dir, "tools"), runner.calls[0].dir)
	})

	t.Run("outside any module the current directory is used", func(t *testing.T) {
		dir, runner := setupGenerateProject(t, map[string]string{
			"svc/go.mod": "module example.com/svc\n\ngo 1.22\n",
			"svc/gen.go": generateDirective,
		})

		require.NoError(t, Generate{}.Default())

		require.Len(t, runner.calls, 1)
		assert.Equal(t, filepath.Join(dir, "svc"), runner.calls[0].dir)
	})
}

// TestGenerateDefaultNoModulesUnderCheck tests that finding no module to
// generate fails under generate:check and is a no-op otherwise.
func TestGenerateDefaultNoModulesUnderCheck(t *testing.T) {
	t.Run("no module at all", func(t *testing.T) {
		_, runner := setupGenerateProject(t, map[string]string{"main.go": generateDirective})
		require.NoError(t, Generate{}.Default(), "magex generate has nothing to do")

		t.Setenv(envGenerateCheckRunning, trueValue)
		err := Generate{}.Default()

		require.ErrorIs(t, err, errGenerateNoModules)
		assert.Empty(t, runner.calls)
	})

	t.Run("every module excluded", func(t *testing.T) {
		_, runner := setupGenerateProject(t, map[string]string{
			"go.mod":  "module example.com/root\n\ngo 1.22\n",
			"main.go": generateDirective,
		})
		t.Setenv("MAGE_X_TEST_EXCLUDE_MODULES", "root")
		t.Setenv(envGenerateCheckRunning, trueValue)
		TestResetConfig()

		require.ErrorIs(t, Generate{}.Default(), errGenerateNoModules)
		assert.Empty(t, runner.calls)
	})

	t.Run("a module without directives still passes", func(t *testing.T) {
		_, runner := setupGenerateProject(t, map[string]string{
			"go.mod":  "module example.com/root\n\ngo 1.22\n",
			"main.go": "package main\n",
		})
		t.Setenv(envGenerateCheckRunning, trueValue)

		require.NoError(t, Generate{}.Default())
		assert.Empty(t, runner.calls)
	})
}

// TestFormatCanceledErrorWithoutTimeout tests the cancel message of a command
// that had no time limit.
func TestFormatCanceledErrorWithoutTimeout(t *testing.T) {
	err := formatCanceledError(CommandContext{Name: "go"}, context.Canceled)
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, "command 'go' was canceled: context canceled", err.Error())

	err = formatCanceledError(CommandContext{Name: "go", Timeout: time.Minute}, context.Canceled)
	assert.Equal(t, "command 'go' was canceled after 1m0s: context canceled", err.Error())
}

// TestGenerateAllUnit tests that Generate.All matches Generate.Default
func TestGenerateAllUnit(t *testing.T) {
	_, runner := setupGenerateProject(t, map[string]string{
		"go.mod":  "module example.com/root\n\ngo 1.22\n",
		"main.go": generateDirective,
	})

	require.NoError(t, Generate{}.All())

	require.Len(t, runner.calls, 1)
	assert.Equal(t, []string{"generate", "./..."}, runner.calls[0].args)
}

// TestGenerateDefaultRejectsInvalidTimeout tests that an invalid
// MAGE_X_GENERATE_TIMEOUT fails before anything runs.
func TestGenerateDefaultRejectsInvalidTimeout(t *testing.T) {
	_, runner := setupGenerateProject(t, map[string]string{
		"go.mod":  "module example.com/root\n\ngo 1.22\n",
		"main.go": generateDirective,
	})
	t.Setenv(envGenerateTimeout, "soon")

	err := Generate{}.Default()

	require.ErrorIs(t, err, errEnvValueInvalid)
	assert.Contains(t, err.Error(), envGenerateTimeout)
	assert.Empty(t, runner.calls)
}

// TestGoGenerateTimeout tests the command runner's limit for go generate.
func TestGoGenerateTimeout(t *testing.T) {
	runner := &SecureCommandRunner{}
	tests := []struct {
		name  string
		value string
		want  time.Duration
	}{
		{name: "default", value: "", want: 10 * time.Minute},
		{name: "explicit", value: "30m", want: 30 * time.Minute},
		{name: "zero disables the limit", value: "0", want: 0},
		{name: "invalid falls back to the default", value: "soon", want: 10 * time.Minute},
		{name: "negative falls back to the default", value: "-1m", want: 10 * time.Minute},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(envGenerateTimeout, tt.value)

			assert.Equal(t, tt.want, runner.getCommandTimeout("go", []string{"generate", "./..."}))
			assert.Equal(t, 2*time.Minute, runner.getCommandTimeout("go", []string{"env"}),
				"other go commands keep their own limit")
		})
	}
}

// TestWithCommandTimeout tests that a non-positive timeout adds no deadline.
func TestWithCommandTimeout(t *testing.T) {
	unlimited, cancel := withCommandTimeout(t.Context(), 0)
	defer cancel()
	_, hasDeadline := unlimited.Deadline()
	assert.False(t, hasDeadline)

	limited, cancelLimited := withCommandTimeout(t.Context(), time.Minute)
	defer cancelLimited()
	deadline, hasDeadline := limited.Deadline()
	require.True(t, hasDeadline)
	assert.WithinDuration(t, time.Now().Add(time.Minute), deadline, 5*time.Second)
}

// TestGenerateDefaultHonorsTimeout runs a real go generate through the
// default command runner and checks that MAGE_X_GENERATE_TIMEOUT limits it.
func TestGenerateDefaultHonorsTimeout(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go toolchain")
	}
	if _, err := osexec.LookPath("sleep"); err != nil {
		t.Skip("needs a sleep command")
	}
	setupGenerateProject(t, map[string]string{
		"go.mod":  "module example.com/root\n\ngo 1.22\n",
		"main.go": "package main\n\n//go:generate sleep 3\n\nfunc main() {}\n",
	})
	require.NoError(t, SetRunner(NewSecureCommandRunner()))
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")

	t.Setenv(envGenerateTimeout, "1s")
	err := Generate{}.Default()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeded timeout of 1s")

	t.Setenv(envGenerateTimeout, "0")
	require.NoError(t, Generate{}.Default(), "0 removes the limit")
}

// TestGenerateCleanUnit tests Generate.Clean without integration tag
func TestGenerateCleanUnit(t *testing.T) {
	t.Run("removes generated files", func(t *testing.T) {
		tempDir := t.TempDir()
		originalWd, err := os.Getwd()
		require.NoError(t, err)
		require.NoError(t, os.Chdir(tempDir))
		defer func() {
			require.NoError(t, os.Chdir(originalWd))
		}()

		// Create generated files
		require.NoError(t, os.WriteFile("test.pb.go", []byte("// generated"), 0o600))
		require.NoError(t, os.WriteFile("service_gen.go", []byte("// generated"), 0o600))

		g := Generate{}
		err = g.Clean()

		require.NoError(t, err)
		// Files should be removed
		_, err = os.Stat("test.pb.go")
		assert.True(t, os.IsNotExist(err))
		_, err = os.Stat("service_gen.go")
		assert.True(t, os.IsNotExist(err))
	})

	t.Run("handles no generated files", func(t *testing.T) {
		tempDir := t.TempDir()
		originalWd, err := os.Getwd()
		require.NoError(t, err)
		require.NoError(t, os.Chdir(tempDir))
		defer func() {
			require.NoError(t, os.Chdir(originalWd))
		}()

		g := Generate{}
		err = g.Clean()

		require.NoError(t, err)
	})

	t.Run("includes custom patterns from env", func(t *testing.T) {
		tempDir := t.TempDir()
		originalWd, err := os.Getwd()
		require.NoError(t, err)
		require.NoError(t, os.Chdir(tempDir))
		defer func() {
			require.NoError(t, os.Chdir(originalWd))
		}()

		// Set custom patterns
		originalPatterns := os.Getenv("MAGE_X_GENERATED_PATTERNS")
		require.NoError(t, os.Setenv("MAGE_X_GENERATED_PATTERNS", "*_custom.go"))
		defer func() {
			if originalPatterns == "" {
				_ = os.Unsetenv("MAGE_X_GENERATED_PATTERNS") //nolint:errcheck // cleanup
			} else {
				_ = os.Setenv("MAGE_X_GENERATED_PATTERNS", originalPatterns) //nolint:errcheck // cleanup
			}
		}()

		// Create custom generated file
		require.NoError(t, os.WriteFile("test_custom.go", []byte("// custom generated"), 0o600))

		g := Generate{}
		err = g.Clean()

		require.NoError(t, err)
	})
}

// writeTree writes files (slash path to content) under dir.
func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
	}
}

// TestGenerateDirectiveFilesUnit tests generateDirectiveFiles.
func TestGenerateDirectiveFilesUnit(t *testing.T) {
	t.Run("finds directives in the module's packages", func(t *testing.T) {
		dir := t.TempDir()
		writeTree(t, dir, map[string]string{
			"go.mod":          "module example.com/root\n\ngo 1.22\n",
			"main.go":         generateDirective,
			"pkg/real/gen.go": "package real\n\n//go:generate\tstringer -type=Kind\n",
			"pkg/none/x.go":   "package none\n",
			"README.md":       "//go:generate echo not go\n",
		})

		files := generateDirectiveFiles(ModuleInfo{Path: dir, Relative: "."})

		assert.Equal(t, []string{"main.go", filepath.Join("pkg", "real", "gen.go")}, files)
	})

	t.Run("reports paths with the module's relative path", func(t *testing.T) {
		dir := t.TempDir()
		writeTree(t, dir, map[string]string{"api/go.mod": "module example.com/api\n", "api/gen.go": generateDirective})

		files := generateDirectiveFiles(ModuleInfo{Path: filepath.Join(dir, "api"), Relative: "api"})

		assert.Equal(t, []string{filepath.Join("api", "gen.go")}, files)
	})

	t.Run("skips nested modules and directories go generate ignores", func(t *testing.T) {
		dir := t.TempDir()
		writeTree(t, dir, map[string]string{
			"go.mod":                "module example.com/root\n\ngo 1.22\n",
			"vendor/pkg/gen.go":     generateDirective,
			"testdata/gen.go":       generateDirective,
			"pkg/testdata/x/gen.go": generateDirective,
			"_examples/gen.go":      generateDirective,
			".hidden/gen.go":        generateDirective,
			"pkg/_old/gen.go":       generateDirective,
			"nested/go.mod":         "module example.com/nested\n",
			"nested/gen.go":         generateDirective,
			"pkg/real/gen.go":       generateDirective,
		})

		files := generateDirectiveFiles(ModuleInfo{Path: dir, Relative: "."})

		assert.Equal(t, []string{filepath.Join("pkg", "real", "gen.go")}, files)
	})

	t.Run("finds nothing without directives", func(t *testing.T) {
		dir := t.TempDir()
		writeTree(t, dir, map[string]string{"main.go": "package main\n\n// Run //go:generate echo hi to refresh.\n"})

		assert.Empty(t, generateDirectiveFiles(ModuleInfo{Path: dir, Relative: "."}))
	})
}

// TestHasGenerateDirective tests that directives are recognized the way go
// generate recognizes them.
func TestHasGenerateDirective(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    bool
	}{
		{name: "directive with a space", content: "package a\n//go:generate stringer -type=Kind\n", want: true},
		{name: "directive with a tab", content: "package a\n//go:generate\tstringer\n", want: true},
		{name: "directive on the last line without a newline", content: "package a\n//go:generate echo", want: true},
		{name: "directive with CRLF line endings", content: "package a\r\n//go:generate echo\r\n", want: true},
		{name: "line in a raw string at column 1, as go generate also sees it", content: "var s = `\n//go:generate echo\n`\n", want: true},
		{name: "indented directive", content: "package a\n  //go:generate echo\n", want: false},
		{name: "tab-indented directive", content: "package a\n\t//go:generate echo\n", want: false},
		{name: "space after the slashes", content: "package a\n// go:generate echo\n", want: false},
		{name: "mention inside a comment", content: "package a\n// Run //go:generate echo to refresh.\n", want: false},
		{name: "mention inside a string", content: "package a\nvar s = \"//go:generate echo\"\n", want: false},
		{name: "mention inside a block comment", content: "package a\n/* //go:generate echo */\n", want: false},
		{name: "directive without a command", content: "package a\n//go:generate\n", want: false},
		{name: "longer directive name", content: "package a\n//go:generatex echo\n", want: false},
		{name: "empty file", content: "", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, hasGenerateDirective([]byte(tt.content)))
		})
	}
}

// TestIsIgnoredGoDir tests isIgnoredGoDir.
func TestIsIgnoredGoDir(t *testing.T) {
	for _, name := range []string{"testdata", "vendor", "_examples", ".github", "_"} {
		assert.True(t, isIgnoredGoDir(name), name)
	}
	for _, name := range []string{".", "..", "pkg", "test_data", "data_", "tools"} {
		assert.False(t, isIgnoredGoDir(name), name)
	}
}

// TestFindInterfacesUnit tests findInterfaces function
func TestFindInterfacesUnit(t *testing.T) {
	t.Run("returns empty slice for simplified implementation", func(t *testing.T) {
		tempDir := t.TempDir()
		originalWd, err := os.Getwd()
		require.NoError(t, err)
		require.NoError(t, os.Chdir(tempDir))
		defer func() {
			require.NoError(t, os.Chdir(originalWd))
		}()

		// Create file with interface
		content := `package main

type Reader interface {
    Read(p []byte) (n int, err error)
}
`
		require.NoError(t, os.WriteFile("reader.go", []byte(content), 0o600))

		interfaces := findInterfaces()

		// Current implementation returns empty (simplified)
		assert.Empty(t, interfaces)
	})
}

// TestCheckForGRPCServiceUnit tests checkForGRPCService function
func TestCheckForGRPCServiceUnit(t *testing.T) {
	t.Run("returns true when service definition found", func(t *testing.T) {
		tempDir := t.TempDir()
		originalWd, err := os.Getwd()
		require.NoError(t, err)
		require.NoError(t, os.Chdir(tempDir))
		defer func() {
			require.NoError(t, os.Chdir(originalWd))
		}()

		// Create proto file with service
		content := `syntax = "proto3";

package test;

service UserService {
    rpc GetUser(GetUserRequest) returns (GetUserResponse);
}
`
		require.NoError(t, os.WriteFile("user.proto", []byte(content), 0o600))

		hasService := checkForGRPCService()

		assert.True(t, hasService)
	})

	t.Run("returns false when no service definition", func(t *testing.T) {
		tempDir := t.TempDir()
		originalWd, err := os.Getwd()
		require.NoError(t, err)
		require.NoError(t, os.Chdir(tempDir))
		defer func() {
			require.NoError(t, os.Chdir(originalWd))
		}()

		// Create proto file without service
		content := `syntax = "proto3";

package test;

message User {
    string id = 1;
    string name = 2;
}
`
		require.NoError(t, os.WriteFile("user.proto", []byte(content), 0o600))

		hasService := checkForGRPCService()

		assert.False(t, hasService)
	})

	t.Run("returns false when no proto files", func(t *testing.T) {
		tempDir := t.TempDir()
		originalWd, err := os.Getwd()
		require.NoError(t, err)
		require.NoError(t, os.Chdir(tempDir))
		defer func() {
			require.NoError(t, os.Chdir(originalWd))
		}()

		hasService := checkForGRPCService()

		assert.False(t, hasService)
	})
}

// TestGenerateCodeUnit tests Generate.Code
func TestGenerateCodeUnit(t *testing.T) {
	t.Run("runs go generate", func(t *testing.T) {
		mock := &generateMockRunner{}
		originalRunner := GetRunner()
		_ = SetRunner(mock) //nolint:errcheck // test cleanup
		defer func() {
			_ = SetRunner(originalRunner) //nolint:errcheck // cleanup
		}()

		g := Generate{}
		err := g.Code()

		require.NoError(t, err)
		require.Len(t, mock.Commands, 1)
	})
}

// TestGenerateDocsUnit tests Generate.Docs
func TestGenerateDocsUnit(t *testing.T) {
	t.Run("runs echo command", func(t *testing.T) {
		mock := &generateMockRunner{}
		originalRunner := GetRunner()
		_ = SetRunner(mock) //nolint:errcheck // test cleanup
		defer func() {
			_ = SetRunner(originalRunner) //nolint:errcheck // cleanup
		}()

		g := Generate{}
		err := g.Docs()

		require.NoError(t, err)
	})
}

// TestGenerateSwaggerUnit tests Generate.Swagger
func TestGenerateSwaggerUnit(t *testing.T) {
	t.Run("runs echo command", func(t *testing.T) {
		mock := &generateMockRunner{}
		originalRunner := GetRunner()
		_ = SetRunner(mock) //nolint:errcheck // test cleanup
		defer func() {
			_ = SetRunner(originalRunner) //nolint:errcheck // cleanup
		}()

		g := Generate{}
		err := g.Swagger()

		require.NoError(t, err)
	})
}

// TestGenerateOpenAPIUnit tests Generate.OpenAPI
func TestGenerateOpenAPIUnit(t *testing.T) {
	t.Run("runs echo command", func(t *testing.T) {
		mock := &generateMockRunner{}
		originalRunner := GetRunner()
		_ = SetRunner(mock) //nolint:errcheck // test cleanup
		defer func() {
			_ = SetRunner(originalRunner) //nolint:errcheck // cleanup
		}()

		g := Generate{}
		err := g.OpenAPI()

		require.NoError(t, err)
	})
}

// TestGenerateGraphQLUnit tests Generate.GraphQL
func TestGenerateGraphQLUnit(t *testing.T) {
	t.Run("runs echo command", func(t *testing.T) {
		mock := &generateMockRunner{}
		originalRunner := GetRunner()
		_ = SetRunner(mock) //nolint:errcheck // test cleanup
		defer func() {
			_ = SetRunner(originalRunner) //nolint:errcheck // cleanup
		}()

		g := Generate{}
		err := g.GraphQL()

		require.NoError(t, err)
	})
}

// TestGenerateSQLUnit tests Generate.SQL
func TestGenerateSQLUnit(t *testing.T) {
	t.Run("runs echo command", func(t *testing.T) {
		mock := &generateMockRunner{}
		originalRunner := GetRunner()
		_ = SetRunner(mock) //nolint:errcheck // test cleanup
		defer func() {
			_ = SetRunner(originalRunner) //nolint:errcheck // cleanup
		}()

		g := Generate{}
		err := g.SQL()

		require.NoError(t, err)
	})
}

// TestGenerateWireUnit tests Generate.Wire
func TestGenerateWireUnit(t *testing.T) {
	t.Run("runs echo command", func(t *testing.T) {
		mock := &generateMockRunner{}
		originalRunner := GetRunner()
		_ = SetRunner(mock) //nolint:errcheck // test cleanup
		defer func() {
			_ = SetRunner(originalRunner) //nolint:errcheck // cleanup
		}()

		g := Generate{}
		err := g.Wire()

		require.NoError(t, err)
	})
}

// TestGenerateConfigUnit tests Generate.Config
func TestGenerateConfigUnit(t *testing.T) {
	t.Run("runs echo command", func(t *testing.T) {
		mock := &generateMockRunner{}
		originalRunner := GetRunner()
		_ = SetRunner(mock) //nolint:errcheck // test cleanup
		defer func() {
			_ = SetRunner(originalRunner) //nolint:errcheck // cleanup
		}()

		g := Generate{}
		err := g.Config()

		require.NoError(t, err)
	})
}

// TestGenerateMocksUnit tests Generate.Mocks
func TestGenerateMocksUnit(t *testing.T) {
	t.Run("returns early when no interfaces found", func(t *testing.T) {
		tempDir := t.TempDir()
		originalWd, err := os.Getwd()
		require.NoError(t, err)
		require.NoError(t, os.Chdir(tempDir))
		defer func() {
			require.NoError(t, os.Chdir(originalWd))
		}()

		mock := &generateMockRunner{}
		originalRunner := GetRunner()
		_ = SetRunner(mock) //nolint:errcheck // test cleanup
		defer func() {
			_ = SetRunner(originalRunner) //nolint:errcheck // cleanup
		}()

		g := Generate{}
		err = g.Mocks()

		// Should return nil because no interfaces found
		require.NoError(t, err)
	})
}

// TestGenerateProtoUnit tests Generate.Proto
func TestGenerateProtoUnit(t *testing.T) {
	t.Run("returns early when no proto files", func(t *testing.T) {
		tempDir := t.TempDir()
		originalWd, err := os.Getwd()
		require.NoError(t, err)
		require.NoError(t, os.Chdir(tempDir))
		defer func() {
			require.NoError(t, os.Chdir(originalWd))
		}()

		mock := &generateMockRunner{}
		originalRunner := GetRunner()
		_ = SetRunner(mock) //nolint:errcheck // test cleanup
		defer func() {
			_ = SetRunner(originalRunner) //nolint:errcheck // cleanup
		}()

		g := Generate{}
		err = g.Proto()
		// Should return ErrProtocNotFound if protoc not installed
		// or nil if no proto files found
		if err != nil {
			assert.ErrorIs(t, err, ErrProtocNotFound)
		}
	})
}
