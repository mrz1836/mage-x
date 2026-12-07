package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseRunningRepoTargets(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  runningRepoTargets
	}{
		{name: "unset", value: "", want: nil},
		{name: "one name", value: "build:dev", want: runningRepoTargets{"build:dev"}},
		{name: "several names", value: "build:dev,test", want: runningRepoTargets{"build:dev", "test"}},
		{name: "spaces, case, blanks and repeats", value: " Build:Dev ,, TEST,build:dev, ", want: runningRepoTargets{"build:dev", "test"}},
		{name: "only separators", value: " , ,", want: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, parseRunningRepoTargets(tt.value))
		})
	}
}

func TestInheritedRepoTargets(t *testing.T) {
	t.Setenv(EnvRepoTargetActive, "deps:update, Test")
	assert.Equal(t, runningRepoTargets{"deps:update", "test"}, inheritedRepoTargets())
}

func TestRunningRepoTargetsWith(t *testing.T) {
	tests := []struct {
		name    string
		running runningRepoTargets
		names   []string
		want    string
	}{
		{name: "nothing running", names: []string{"build", "build:default"}, want: "build,build:default"},
		{name: "appended after the inherited names", running: runningRepoTargets{"generate"}, names: []string{"metrics:loc"}, want: "generate,metrics:loc"},
		{name: "names already running are not repeated", running: runningRepoTargets{"build"}, names: []string{"build", "build:default"}, want: "build,build:default"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.running.with(tt.names))
		})
	}
}

// TestRepoOverrideSkipsRunningRepoTargets checks that a command whose
// overriding repo target is already running in an ancestor magex runs the
// built-in, in any spelling, while other commands keep the normal precedence.
func TestRepoOverrideSkipsRunningRepoTargets(t *testing.T) {
	t.Setenv(EnvPreferBuiltins, "")
	dir := t.TempDir()
	t.Chdir(dir)
	require.NoError(t, os.WriteFile(filepath.Join(dir, magefileFilename), []byte("//go:build mage\n\npackage main\n"), secureFilePerm))
	discovery := newTestDiscovery([]DiscoveredCommand{
		{Name: "build:dev", OriginalName: "Build:Dev", IsNamespace: true, Namespace: "Build", Method: "Dev"},
		{Name: "build:default", OriginalName: "Build:Default", IsNamespace: true, Namespace: "Build", Method: "Default"},
		{Name: "test", OriginalName: "Test"},
		{Name: "deps:update", OriginalName: "Deps:Update", IsNamespace: true, Namespace: "Deps", Method: "Update"},
	})
	reg := builtinRegistry()

	tests := []struct {
		name       string
		running    string
		command    string
		wantTarget string
	}{
		{name: "nothing running", command: "build:dev", wantTarget: "build:dev"},
		{name: "a target calls its own command", running: "build:dev", command: "build:dev"},
		{name: "matched case-insensitively among other names", running: " deps:update , BUILD:DEV ", command: "Build.Dev"},
		{name: "a top-level target calls its own command", running: "test", command: "test"},
		{name: "a target calls another spelling of its command", running: "test", command: "test:default"},
		{name: "an alias of the running target's command", running: "build:default", command: "build"},
		{name: "another command keeps the precedence", running: "build:dev", command: "build", wantTarget: "build:default"},
		{name: "only other commands running", running: "deps:update,lint", command: "test", wantTarget: "test"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target, overridden := repoOverride(reg, discovery, parseRunningRepoTargets(tt.running), normalizeCommandName(tt.command))
			if tt.wantTarget == "" {
				assert.False(t, overridden, "the built-in should run")
				return
			}
			require.True(t, overridden, "the repo target should run")
			assert.Equal(t, tt.wantTarget, target.Name)
		})
	}
}

func TestNoteRunningRepoTarget(t *testing.T) {
	tests := []struct {
		name    string
		verbose string
		running runningRepoTargets
		want    bool
	}{
		{name: "verbose, command running", verbose: "true", running: runningRepoTargets{"generate"}, want: true},
		{name: "verbose, other command running", verbose: "true", running: runningRepoTargets{"lint"}},
		{name: "not verbose", running: runningRepoTargets{"generate"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("MAGEX_VERBOSE", tt.verbose)
			t.Setenv("MAGE_X_VERBOSE", "")
			stdout, stderr := captureOutput(t, func() {
				noteRunningRepoTarget(builtinRegistry(), tt.running, "generate:default")
			})

			assert.Empty(t, stdout)
			if tt.want {
				assert.Contains(t, stderr, `running the built-in "generate:default" for the repo target that overrides it`)
			} else {
				assert.Empty(t, stderr)
			}
		})
	}
}

// TestDiscoverAnnouncesRunningRepoTargets checks that verbose discovery in a
// magex started by a running repo target says the built-in runs, not that the
// target overrides it.
func TestDiscoverAnnouncesRunningRepoTargets(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	writeOverrideFixture(t, dir, layoutFile)
	t.Setenv(EnvPreferBuiltins, "")

	discovery := NewCommandDiscovery(builtinRegistry())
	discovery.verbose = true
	discovery.running = runningRepoTargets{"generate", "generate:default"}
	var err error
	_, stderr := captureOutput(t, func() {
		err = discovery.Discover()
	})

	require.NoError(t, err)
	assert.Contains(t, stderr, "Repo target 'generate' is running and called magex, which runs the built-in command")
	assert.NotContains(t, stderr, "Repo target 'generate' overrides")
	assert.Contains(t, stderr, "Repo target 'deps:update' overrides the built-in command", "other targets still override")
}

func TestWithDelegateEnv(t *testing.T) {
	assert.Nil(t, delegateEnvFrom(t.Context()))

	first := withDelegateEnv(t.Context(), "A=1")
	second := withDelegateEnv(first, "B=2")
	sibling := withDelegateEnv(first, "C=3")

	assert.Equal(t, []string{"A=1"}, delegateEnvFrom(first))
	assert.Equal(t, []string{"A=1", "B=2"}, delegateEnvFrom(second))
	assert.Equal(t, []string{"A=1", "C=3"}, delegateEnvFrom(sibling), "adding to one context leaves its siblings alone")
}

// buildMagex builds this package's magex binary into a temp dir and returns
// its path. pkgDir is the package directory, where tests start.
func buildMagex(t *testing.T, pkgDir string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "magex")
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", bin, ".") //nolint:gosec // builds this package into a temp dir the test owns
	cmd.Dir = pkgDir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "building magex: %s", out)
	return bin
}

// wrapperRecordFile is where the wrapping fake mage, and the real-mage
// fixture, record each run of a repo target: the target, then the
// EnvRepoTargetActive value it saw.
const wrapperRecordFile = "repo-target-calls.txt"

// TestRunRepoTargetWrapsBuiltin runs magex end to end in a fixture repo whose
// repo targets wrap the built-ins they override: each calls the magex binary
// with its own command, as a target that adds steps around the built-in does.
// The built-in must run exactly once, with no loop, and a magex a target starts
// for another command must still follow the precedence. The fake mage stops
// after three runs, so a broken guard fails instead of recursing forever.
func TestRunRepoTargetWrapsBuiltin(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the magex binary")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the fake mage is a POSIX shell script")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go command not available")
	}
	pkgDir, err := os.Getwd()
	require.NoError(t, err)
	magexBin := buildMagex(t, pkgDir)

	const (
		wrapSame = `exec "$MAGEX_WRAP_BIN" "$1" $MAGE_ARGS`
		callsLOC = `if [ "$1" = generate ]; then exec "$MAGEX_WRAP_BIN" metrics:loc json; fi` + "\n" + wrapSame
		genOut   = "Running Code Generation"
		locOut   = `"total_loc"`
	)

	tests := []struct {
		name         string
		args         []string
		call         string
		envFile      string
		wantCalls    string
		wantOutput   string
		notOutput    string
		wantWarnings int
	}{
		{
			name:         "namespace target wraps its built-in",
			args:         []string{"metrics:loc", "json"},
			call:         wrapSame,
			wantCalls:    "metrics:loc|metrics:loc\n",
			wantOutput:   locOut,
			wantWarnings: 1,
		},
		{
			name:         "top-level target wraps the built-in alias",
			args:         []string{"generate"},
			call:         wrapSame,
			wantCalls:    "generate|generate,generate:default\n",
			wantOutput:   genOut,
			wantWarnings: 1,
		},
		{
			name:         "another spelling of the same command",
			args:         []string{"generate:default"},
			call:         wrapSame,
			wantCalls:    "generate|generate:default,generate\n",
			wantOutput:   genOut,
			wantWarnings: 1,
		},
		{
			name:         "an env file clearing the variable does not break the guard",
			args:         []string{"generate"},
			call:         wrapSame,
			envFile:      EnvRepoTargetActive + "=\n",
			wantCalls:    "generate|generate,generate:default\n",
			wantOutput:   genOut,
			wantWarnings: 1,
		},
		{
			name:         "an env file setting the variable does not stop the override",
			args:         []string{"generate"},
			call:         wrapSame,
			envFile:      EnvRepoTargetActive + "=generate\n",
			wantCalls:    "generate|generate,generate:default\n",
			wantOutput:   genOut,
			wantWarnings: 1,
		},
		{
			name:         "other commands inside a target keep the precedence",
			args:         []string{"generate"},
			call:         callsLOC,
			wantCalls:    "generate|generate,generate:default\nmetrics:loc|generate,generate:default,metrics:loc\n",
			wantOutput:   locOut,
			notOutput:    genOut,
			wantWarnings: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			script := `calls=0
if [ -f ` + wrapperRecordFile + ` ]; then calls=$(grep -c '' ` + wrapperRecordFile + `); fi
if [ "$calls" -ge 3 ]; then echo "fake mage: repo target loop" >&2; exit 99; fi
printf '%s|%s\n' "$1" "$` + EnvRepoTargetActive + `" >> ` + wrapperRecordFile + `
` + tt.call + "\n"
			dir := useFakeMage(t, script)
			writeOverrideFixture(t, dir, layoutFile)
			require.NoError(t, os.WriteFile("go.mod", []byte("module fixture\n\ngo 1.21\n"), secureFilePerm))
			if tt.envFile != "" {
				require.NoError(t, os.WriteFile(".env", []byte(tt.envFile), secureFilePerm))
			}
			quietRunEnv(t)
			t.Setenv("MAGEX_WRAP_BIN", magexBin)
			t.Setenv("GOPROXY", "off")

			var exitCode int
			stdout, stderr := captureOutput(t, func() {
				exitCode = run(t.Context(), append([]string{"magex"}, tt.args...))
			})

			require.Equal(t, 0, exitCode, "stderr: %s", stderr)
			calls, err := os.ReadFile(filepath.Join(dir, wrapperRecordFile)) //nolint:gosec // test-controlled path
			require.NoError(t, err)
			assert.Equal(t, tt.wantCalls, string(calls), "each repo target runs once, and sees the overridden command")
			assert.Equal(t, 1, strings.Count(stdout, tt.wantOutput), "the built-in runs exactly once; stdout: %s", stdout)
			if tt.notOutput != "" {
				assert.NotContains(t, stdout, tt.notOutput)
			}
			assert.Equal(t, tt.wantWarnings, strings.Count(stderr, "overrides the built-in command"), "stderr: %s", stderr)
		})
	}

	t.Run("real mage", func(t *testing.T) {
		if _, err := exec.LookPath("mage"); err != nil {
			t.Skip("mage binary not available")
		}
		dir := t.TempDir()
		t.Chdir(dir)
		quietRunEnv(t)
		t.Setenv("MAGEX_WRAP_BIN", magexBin)
		t.Setenv("MAGEFILE_CACHE", t.TempDir())
		t.Setenv("GOPROXY", "off")
		require.NoError(t, os.WriteFile("go.mod", []byte("module fixture\n\ngo 1.21\n"), secureFilePerm))
		require.NoError(t, os.WriteFile(magefileFilename, []byte(`/`+`/go:build mage

package main

import (
	"errors"
	"os"
	"os/exec"
	"strings"
)

// Generate wraps the built-in generate: the repo's own steps would go here,
// then it runs magex generate.
func Generate() error {
	calls, _ := os.ReadFile("`+wrapperRecordFile+`")
	if strings.Count(string(calls), "\n") >= 3 {
		return errors.New("repo target loop")
	}
	f, err := os.OpenFile("`+wrapperRecordFile+`", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString("generate|" + os.Getenv("`+EnvRepoTargetActive+`") + "\n"); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	cmd := exec.Command(os.Getenv("MAGEX_WRAP_BIN"), "generate")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}
`), secureFilePerm))

		var exitCode int
		stdout, stderr := captureOutput(t, func() {
			exitCode = run(t.Context(), []string{"magex", "generate"})
		})

		require.Equal(t, 0, exitCode, "stderr: %s", stderr)
		calls, err := os.ReadFile(filepath.Join(dir, wrapperRecordFile)) //nolint:gosec // test-controlled path
		require.NoError(t, err)
		assert.Equal(t, "generate|generate,generate:default\n", string(calls))
		assert.Equal(t, 1, strings.Count(stdout, "Running Code Generation"), "the built-in runs exactly once; stdout: %s", stdout)
		assert.Equal(t, 1, strings.Count(stderr, "overrides the built-in command"), "stderr: %s", stderr)
	})
}
