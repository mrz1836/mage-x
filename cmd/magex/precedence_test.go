package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mrz1836/mage-x/pkg/mage/embed"
	"github.com/mrz1836/mage-x/pkg/mage/registry"
)

// overrideFixtureMagefile is a magefile whose targets share names with
// built-in commands: namespace methods (Deps.Update for deps:update,
// Metrics.LOC for metrics:loc), a top-level target named like a built-in alias
// (Generate for generate), one named like a built-in namespace (Aws for aws),
// and a target no built-in shares (Deploy). Discovery only parses it, so the mg
// import needn't resolve.
const overrideFixtureMagefile = `/` + `/go:build mage

package main

import "github.com/magefile/mage/mg"

// Deps groups the repo's dependency targets.
type Deps mg.Namespace

// Update updates dependencies the repo's way.
func (Deps) Update() error { return nil }

// Metrics groups the repo's metrics targets.
type Metrics mg.Namespace

// LOC counts lines of code the repo's way.
func (Metrics) LOC() error { return nil }

// Generate runs the repo's code generation.
func Generate() error { return nil }

// Aws runs the repo's AWS tasks.
func Aws() error { return nil }

// Deploy deploys the application.
func Deploy() error { return nil }
`

// fakeMageRecordFile is where the fake mage of useOverrideFixture records how
// it was invoked: its arguments, then MAGE_ARGS.
const fakeMageRecordFile = "mage-invocation.txt"

// fakeMageScript records the invocation and prints a line on stdout, standing
// in for mage running the repo target.
const fakeMageScript = `printf '%s\n%s\n' "$*" "$MAGE_ARGS" > ` + fakeMageRecordFile + `
echo "repo target $1 ran"
`

// magefileLayout says where an override fixture puts its magefile.
type magefileLayout int

const (
	// layoutNone writes no magefile.
	layoutNone magefileLayout = iota
	// layoutFile writes magefile.go at the root.
	layoutFile
	// layoutDir writes magefiles/magefile.go.
	layoutDir
)

// writeOverrideFixture writes overrideFixtureMagefile into dir in the given layout.
func writeOverrideFixture(t *testing.T, dir string, layout magefileLayout) {
	t.Helper()
	switch layout {
	case layoutNone:
		return
	case layoutFile:
		require.NoError(t, os.WriteFile(filepath.Join(dir, magefileFilename), []byte(overrideFixtureMagefile), secureFilePerm))
	case layoutDir:
		magefiles := filepath.Join(dir, magefilesDirname)
		require.NoError(t, os.Mkdir(magefiles, 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(magefiles, magefileFilename), []byte(overrideFixtureMagefile), secureFilePerm))
	}
}

// builtinRegistry returns a fresh registry holding every built-in command,
// without touching the global one.
func builtinRegistry() *registry.Registry {
	reg := registry.NewRegistry()
	embed.RegisterAll(reg)
	return reg
}

// quietRunEnv keeps run from adding output a test doesn't expect: no update
// check, no verbose discovery, and no precedence override left in the process
// environment by an earlier test that loaded the repository's env files.
func quietRunEnv(t *testing.T) {
	t.Helper()
	t.Setenv("MAGEX_DISABLE_UPDATE_CHECK", trueValue)
	t.Setenv("MAGE_X_VERBOSE", "")
	t.Setenv("MAGEX_VERBOSE", "")
	t.Setenv(EnvPreferBuiltins, "")
}

// captureOutput redirects os.Stdout and os.Stderr while fn runs, and returns
// what was written to each.
func captureOutput(t *testing.T, fn func()) (stdout, stderr string) {
	t.Helper()

	oldStdout, oldStderr := os.Stdout, os.Stderr
	// Restore the real streams even if fn stops the test early
	t.Cleanup(func() { os.Stdout, os.Stderr = oldStdout, oldStderr })

	outR, outW, err := os.Pipe()
	require.NoError(t, err)
	errR, errW, err := os.Pipe()
	require.NoError(t, err)
	os.Stdout, os.Stderr = outW, errW

	var outBuf, errBuf strings.Builder
	var wg sync.WaitGroup
	wg.Go(func() {
		_, _ = io.Copy(&outBuf, outR) //nolint:errcheck // test helper; a short read shows up as a failed assertion
	})
	wg.Go(func() {
		_, _ = io.Copy(&errBuf, errR) //nolint:errcheck // test helper; a short read shows up as a failed assertion
	})

	fn()

	// Stop writing, and wait for the copies to finish before reading the buffers
	os.Stdout, os.Stderr = oldStdout, oldStderr
	require.NoError(t, outW.Close())
	require.NoError(t, errW.Close())
	wg.Wait()
	require.NoError(t, outR.Close())
	require.NoError(t, errR.Close())
	return outBuf.String(), errBuf.String()
}

// useOverrideFixture changes into a new temp dir holding overrideFixtureMagefile
// as magefile.go, with a fake mage running fakeMageScript at the front of PATH.
// Returns the dir.
func useOverrideFixture(t *testing.T) string {
	t.Helper()
	dir := useFakeMage(t, fakeMageScript)
	writeOverrideFixture(t, dir, layoutFile)
	return dir
}

func TestPreferBuiltins(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  bool
	}{
		{name: "unset", value: "", want: false},
		{name: "true", value: "true", want: true},
		{name: "upper case TRUE", value: "TRUE", want: true},
		{name: "one", value: "1", want: true},
		{name: "yes", value: "yes", want: true},
		{name: "on", value: "on", want: true},
		{name: "padded true", value: "  true  ", want: true},
		{name: "false", value: "false", want: false},
		{name: "zero", value: "0", want: false},
		{name: "no", value: "no", want: false},
		{name: "garbage", value: "sure-why-not", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(EnvPreferBuiltins, tt.value)
			assert.Equal(t, tt.want, preferBuiltins())
		})
	}
}

func TestOverridesBuiltin(t *testing.T) {
	tests := []struct {
		name    string
		layout  magefileLayout
		prefer  string
		command string
		want    bool
	}{
		{name: "namespace target overrides built-in", layout: layoutFile, command: "deps:update", want: true},
		{name: "mage-style dotted name", layout: layoutFile, command: "Deps.Update", want: true},
		{name: "dashed name", layout: layoutFile, command: "deps-update", want: true},
		{name: "upper case name", layout: layoutFile, command: "DEPS:UPDATE", want: true},
		{name: "top-level target overrides built-in alias", layout: layoutFile, command: "generate", want: true},
		{name: "top-level target overrides built-in namespace", layout: layoutFile, command: "aws", want: true},
		{name: "magefiles directory", layout: layoutDir, command: "deps:update", want: true},
		{name: "built-in without repo target", layout: layoutFile, command: "deps:tidy", want: false},
		{name: "alias resolves to an overridden name but is not one", layout: layoutFile, command: "tidy", want: false},
		{name: "repo target that is not a built-in", layout: layoutFile, command: "deploy", want: false},
		{name: "unknown command", layout: layoutFile, command: "no-such-command", want: false},
		{name: "prefer builtins true", layout: layoutFile, prefer: "true", command: "deps:update", want: false},
		{name: "prefer builtins 1", layout: layoutFile, prefer: "1", command: "generate", want: false},
		{name: "prefer builtins yes", layout: layoutFile, prefer: "yes", command: "deps:update", want: false},
		{name: "prefer builtins false", layout: layoutFile, prefer: "false", command: "deps:update", want: true},
		{name: "prefer builtins garbage", layout: layoutFile, prefer: "maybe", command: "deps:update", want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(EnvPreferBuiltins, tt.prefer)
			t.Setenv("MAGE_X_VERBOSE", "")
			t.Setenv("MAGEX_VERBOSE", "")
			dir := t.TempDir()
			t.Chdir(dir)
			writeOverrideFixture(t, dir, tt.layout)

			reg := builtinRegistry()
			discovery := NewCommandDiscovery(reg)
			require.NoError(t, discovery.Discover())

			assert.Equal(t, tt.want, overridesBuiltin(reg, discovery, normalizeCommandName(tt.command)))
		})
	}
}

// TestOverridesBuiltinNoMagefile checks that without a magefile nothing is
// overridden, even when discovery holds a matching target, so a repository
// with only built-in commands never consults discovery.
func TestOverridesBuiltinNoMagefile(t *testing.T) {
	t.Setenv(EnvPreferBuiltins, "")
	t.Chdir(t.TempDir())

	discovery := newTestDiscovery([]DiscoveredCommand{
		{Name: "deps:update", OriginalName: "Deps:Update", IsNamespace: true, Namespace: "Deps", Method: "Update"},
	})

	assert.False(t, overridesBuiltin(builtinRegistry(), discovery, "deps:update"))
}

func TestOverriddenBuiltins(t *testing.T) {
	fixture := []DiscoveredCommand{
		{Name: "metrics:loc"},
		{Name: "deploy"},
		{Name: "deps:update"},
		{Name: "aws"},
		{Name: "generate"},
	}

	tests := []struct {
		name     string
		prefer   string
		commands []DiscoveredCommand
		want     []string
	}{
		{name: "sorted overridden built-ins", commands: fixture, want: []string{"aws", "deps:update", "generate", "metrics:loc"}},
		{name: "prefer builtins", prefer: "true", commands: fixture, want: nil},
		{name: "no built-in shares a name", commands: []DiscoveredCommand{{Name: "deploy"}}, want: nil},
		{name: "no custom commands", commands: nil, want: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(EnvPreferBuiltins, tt.prefer)
			assert.Equal(t, tt.want, overriddenBuiltins(builtinRegistry(), tt.commands))
		})
	}
}

func TestOverrideWarning(t *testing.T) {
	assert.Equal(t,
		`⚠️  magex: repo target "deps:update" overrides the built-in command (set MAGE_X_PREFER_BUILTINS=true to run the built-in)`,
		overrideWarning("deps:update"))
}

func TestCheckOverrideTools(t *testing.T) {
	tests := []struct {
		name     string
		missing  string
		wantErr  error
		contains []string
	}{
		{name: "all tools found"},
		{
			name:    "mage missing",
			missing: "mage",
			wantErr: ErrMageNotFound,
			contains: []string{
				`repo target "deps:update" overrides the built-in command but cannot run`,
				"Install mage: go install github.com/magefile/mage@latest",
				"Or run the built-in instead: MAGE_X_PREFER_BUILTINS=true magex deps:update",
			},
		},
		{
			name:    "go missing",
			missing: "go",
			wantErr: ErrGoCommandNotFound,
			contains: []string{
				"Install go: https://go.dev/doc/install",
				"MAGE_X_PREFER_BUILTINS=true magex deps:update",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lookPath := func(file string) (string, error) {
				if file == tt.missing {
					return "", exec.ErrNotFound
				}
				return "/usr/local/bin/" + file, nil
			}

			err := checkOverrideTools("deps:update", lookPath)
			if tt.wantErr == nil {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, tt.wantErr)
			for _, want := range tt.contains {
				assert.Contains(t, err.Error(), want)
			}
		})
	}
}

// TestRunRepoTargetOverridesBuiltin runs magex end to end in a fixture repo
// whose magefile defines Metrics.LOC, which shadows the built-in metrics:loc.
// A fake mage stands in for the real one, recording how it was invoked.
func TestRunRepoTargetOverridesBuiltin(t *testing.T) {
	tests := []struct {
		name     string
		prefer   string
		wantRepo bool
	}{
		{name: "repo target runs in place of the built-in", wantRepo: true},
		{name: "unrecognized MAGE_X_PREFER_BUILTINS keeps the default", prefer: "please", wantRepo: true},
		{name: "MAGE_X_PREFER_BUILTINS=false keeps the default", prefer: "false", wantRepo: true},
		{name: "MAGE_X_PREFER_BUILTINS=true runs the built-in", prefer: "true", wantRepo: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := useOverrideFixture(t)
			quietRunEnv(t)
			t.Setenv(EnvPreferBuiltins, tt.prefer)

			var exitCode int
			stdout, stderr := captureOutput(t, func() {
				exitCode = run(t.Context(), []string{"magex", "metrics:loc", "json"})
			})

			require.Equal(t, 0, exitCode, "stderr: %s", stderr)
			warning := overrideWarning("metrics:loc")
			if !tt.wantRepo {
				assert.NoFileExists(t, filepath.Join(dir, fakeMageRecordFile), "mage must not run")
				assert.NotContains(t, stderr, "overrides the built-in command")
				assert.Contains(t, stdout, `"total_loc"`, "the built-in prints its JSON report")
				return
			}

			record, err := os.ReadFile(filepath.Join(dir, fakeMageRecordFile)) //nolint:gosec // test-controlled path
			require.NoError(t, err, "mage should run the repo target")
			assert.Equal(t, "metrics:loc\njson\n", string(record), "mage gets the target, and the arguments in MAGE_ARGS")
			assert.Equal(t, 1, strings.Count(stderr, warning), "exactly one warning on stderr, got: %q", stderr)
			assert.Equal(t, "repo target metrics:loc ran\n", stdout, "stdout carries only the target's output")
		})
	}
}

// TestRunRepoTargetOverrideWithoutMage checks that an override fails with an
// actionable error, rather than running the built-in, when mage is missing.
func TestRunRepoTargetOverrideWithoutMage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stub go is a POSIX shell script")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	writeOverrideFixture(t, dir, layoutFile)
	quietRunEnv(t)

	// PATH holds a go but no mage; nothing is executed before the check fails
	binDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "go"), []byte("#!/bin/sh\nexit 1\n"), 0o700)) //nolint:gosec // the stub go must be executable
	t.Setenv("PATH", binDir)

	var exitCode int
	stdout, stderr := captureOutput(t, func() {
		exitCode = run(t.Context(), []string{"magex", "metrics:loc", "json"})
	})

	assert.Equal(t, 1, exitCode)
	assert.Contains(t, stderr, ErrMageNotFound.Error())
	assert.Contains(t, stderr, mageInstallHint)
	assert.Contains(t, stderr, "MAGE_X_PREFER_BUILTINS=true magex metrics:loc")
	assert.Empty(t, stdout, "the built-in must not run in place of the repo target")
}

// TestRunListMarksOverriddenBuiltins checks that listings and command help say
// which built-in commands a repo target overrides.
func TestRunListMarksOverriddenBuiltins(t *testing.T) {
	const listNote = "Repo targets override these built-in commands: aws, deps:update, generate, metrics:loc"

	tests := []struct {
		name   string
		args   []string
		prefer string
		want   string
	}{
		{name: "simple list", args: []string{"-l"}, want: listNote},
		{name: "verbose list", args: []string{"--list"}, want: listNote},
		{name: "namespace list", args: []string{"-n"}, want: listNote},
		{name: "command help", args: []string{"-h", "deps:update"}, want: overrideWarning("deps:update")},
		{name: "help command", args: []string{"help", "deps:update"}, want: overrideWarning("deps:update")},
		{name: "help flag after command", args: []string{"deps:update", "--help"}, want: overrideWarning("deps:update")},
		{name: "simple list preferring builtins", args: []string{"-l"}, prefer: "true"},
		{name: "command help preferring builtins", args: []string{"-h", "deps:update"}, prefer: "true"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			writeOverrideFixture(t, dir, layoutFile)
			quietRunEnv(t)
			t.Setenv(EnvPreferBuiltins, tt.prefer)

			var exitCode int
			stdout, _ := captureOutput(t, func() {
				exitCode = run(t.Context(), append([]string{"magex"}, tt.args...))
			})

			require.Equal(t, 0, exitCode)
			if tt.want == "" {
				assert.NotContains(t, stdout, "Repo targets override")
				assert.NotContains(t, stdout, "magex: repo target")
				return
			}
			assert.Contains(t, stdout, tt.want)
		})
	}
}

// TestRunRepoTargetOverridesBuiltinWithMage runs a real mage on a fixture repo
// whose top-level Generate target shadows the built-in generate, checking that
// the repo target itself runs, with the arguments and -t, and that the warning
// goes to stderr only.
func TestRunRepoTargetOverridesBuiltinWithMage(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles a magefile with mage")
	}
	if _, err := exec.LookPath("mage"); err != nil {
		t.Skip("mage binary not available")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go command not available")
	}

	dir := t.TempDir()
	t.Chdir(dir)
	quietRunEnv(t)
	// Build the magefile from scratch, offline, without touching the user's cache
	t.Setenv("MAGEFILE_CACHE", t.TempDir())
	t.Setenv("GOPROXY", "off")
	require.NoError(t, os.WriteFile("go.mod", []byte("module fixture\n\ngo 1.21\n"), secureFilePerm))
	require.NoError(t, os.WriteFile(magefileFilename, []byte(`/`+`/go:build mage

package main

import (
	"fmt"
	"os"
)

// Generate is the repo's own code generation, shadowing the built-in generate.
func Generate() error {
	fmt.Println("repo generate ran")
	return os.WriteFile("repo-generate.ran", []byte(os.Getenv("MAGE_ARGS")), 0o600)
}
`), secureFilePerm))

	var exitCode int
	stdout, stderr := captureOutput(t, func() {
		exitCode = run(t.Context(), []string{"magex", "-t", "5m", "generate", "pkg=./..."})
	})

	require.Equal(t, 0, exitCode, "stderr: %s", stderr)
	ran, err := os.ReadFile(filepath.Join(dir, "repo-generate.ran")) //nolint:gosec // test-controlled path
	require.NoError(t, err, "the repo target should run")
	assert.Equal(t, "pkg=./...", string(ran))
	assert.Equal(t, "repo generate ran\n", stdout)
	assert.Equal(t, 1, strings.Count(stderr, overrideWarning("generate")), "exactly one warning on stderr, got: %q", stderr)
}
