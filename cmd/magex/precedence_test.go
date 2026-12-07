package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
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
// Metrics.LOC for metrics:loc, Build.Default for build:default, whose alias is
// build), a top-level target named like a built-in alias (Generate for
// generate, an alias of generate:default), one named like a built-in namespace
// (Aws for aws), and a target no built-in shares (Deploy). Discovery only
// parses it, so the mg import needn't resolve.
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

// Build groups the repo's build targets.
type Build mg.Namespace

// Default builds the repo's way.
func (Build) Default() error { return nil }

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
// check, no verbose discovery, and no precedence override or running repo
// target left in the process environment by an earlier test.
func quietRunEnv(t *testing.T) {
	t.Helper()
	t.Setenv("MAGEX_DISABLE_UPDATE_CHECK", trueValue)
	t.Setenv("MAGE_X_VERBOSE", "")
	t.Setenv("MAGEX_VERBOSE", "")
	t.Setenv(EnvPreferBuiltins, "")
	t.Setenv(EnvRepoTargetActive, "")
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

// discoverIn changes into dir and returns the built-in registry with a
// discovery that has run there, as run sets them up.
func discoverIn(t *testing.T, dir string) (*registry.Registry, *CommandDiscovery) {
	t.Helper()
	t.Setenv("MAGE_X_VERBOSE", "")
	t.Setenv("MAGEX_VERBOSE", "")
	t.Chdir(dir)
	reg := builtinRegistry()
	discovery := NewCommandDiscovery(reg)
	require.NoError(t, discovery.Discover())
	return reg, discovery
}

// TestRepoOverride checks which repo target, if any, runs in place of a
// built-in command; wantTarget is empty when the built-in runs.
func TestRepoOverride(t *testing.T) {
	tests := []struct {
		name       string
		layout     magefileLayout
		prefer     string
		command    string
		wantTarget string
	}{
		{name: "namespace target overrides built-in", layout: layoutFile, command: "deps:update", wantTarget: "deps:update"},
		{name: "mage-style dotted name", layout: layoutFile, command: "Deps.Update", wantTarget: "deps:update"},
		{name: "dashed name", layout: layoutFile, command: "deps-update", wantTarget: "deps:update"},
		{name: "upper case name", layout: layoutFile, command: "DEPS:UPDATE", wantTarget: "deps:update"},
		{name: "top-level target overrides built-in alias", layout: layoutFile, command: "generate", wantTarget: "generate"},
		{name: "full name of a command whose alias a top-level target overrides", layout: layoutFile, command: "generate:default", wantTarget: "generate"},
		{name: "namespace target overrides built-in full name", layout: layoutFile, command: "build:default", wantTarget: "build:default"},
		{name: "alias of a command a namespace target overrides", layout: layoutFile, command: "build", wantTarget: "build:default"},
		{name: "top-level target overrides built-in namespace", layout: layoutFile, command: "aws", wantTarget: "aws"},
		{name: "magefiles directory", layout: layoutDir, command: "deps:update", wantTarget: "deps:update"},
		{name: "built-in without repo target", layout: layoutFile, command: "deps:tidy"},
		{name: "alias of a command without repo target", layout: layoutFile, command: "tidy"},
		{name: "repo target that is not a built-in", layout: layoutFile, command: "deploy"},
		{name: "unknown command", layout: layoutFile, command: "no-such-command"},
		{name: "prefer builtins true", layout: layoutFile, prefer: "true", command: "deps:update"},
		{name: "prefer builtins 1", layout: layoutFile, prefer: "1", command: "generate"},
		{name: "prefer builtins yes", layout: layoutFile, prefer: "yes", command: "build"},
		{name: "prefer builtins false", layout: layoutFile, prefer: "false", command: "deps:update", wantTarget: "deps:update"},
		{name: "prefer builtins garbage", layout: layoutFile, prefer: "maybe", command: "deps:update", wantTarget: "deps:update"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(EnvPreferBuiltins, tt.prefer)
			dir := t.TempDir()
			writeOverrideFixture(t, dir, tt.layout)
			reg, discovery := discoverIn(t, dir)

			target, overridden := repoOverride(reg, discovery, nil, normalizeCommandName(tt.command))
			if tt.wantTarget == "" {
				assert.False(t, overridden, "the built-in should run")
				return
			}
			require.True(t, overridden, "a repo target should run")
			assert.Equal(t, tt.wantTarget, target.Name)
		})
	}
}

// TestRepoOverrideFollowsMageFileSelection checks that a target overrides a
// built-in only when it is in a file mage builds, so magex never warns about a
// target mage then can't find, nor runs the built-in over one mage would run.
// mage selects files for the host platform, whatever GOOS and GOARCH say, so
// the platform cases are relative to runtime.GOOS.
func TestRepoOverrideFollowsMageFileSelection(t *testing.T) {
	const tag = "/" + "/go:build "
	deploy := "package main\n\n// Deploy deploys.\nfunc Deploy() error { return nil }\n"
	generate := "package main\n\n// Generate generates.\nfunc Generate() error { return nil }\n"
	host, foreign := runtime.GOOS, "windows"
	if host == foreign {
		foreign = "linux"
	}
	foreignFile := "magefiles/gen_" + foreign + ".go"

	tests := []struct {
		name  string
		env   map[string]string
		files map[string]string
		want  bool
	}{
		{
			name:  "mage-tagged root file next to magefile.go",
			files: map[string]string{"magefile.go": tag + "mage\n\n" + deploy, "gen_mage.go": tag + "mage\n\n" + generate},
			want:  true,
		},
		{
			name:  "untagged root magefile.go",
			files: map[string]string{"magefile.go": generate},
		},
		{
			name:  "ignored root file",
			files: map[string]string{"magefile.go": tag + "mage\n\n" + deploy, "gen.go": tag + "ignore\n\n" + generate},
		},
		{
			name:  "magefiles file for another GOOS",
			files: map[string]string{"magefiles/magefile.go": deploy, foreignFile: tag + foreign + "\n\n" + generate},
		},
		{
			name:  "magefiles file for another GOOS, with that GOOS in the environment",
			env:   map[string]string{"GOOS": foreign},
			files: map[string]string{"magefiles/magefile.go": deploy, foreignFile: tag + foreign + "\n\n" + generate},
		},
		{
			name:  "magefiles file for the host GOOS",
			files: map[string]string{"magefiles/magefile.go": deploy, "magefiles/gen.go": tag + host + "\n\n" + generate},
			want:  true,
		},
		{
			name:  "magefiles file for the host GOOS, with another GOOS in the environment",
			env:   map[string]string{"GOOS": foreign},
			files: map[string]string{"magefiles/magefile.go": deploy, "magefiles/gen.go": tag + host + "\n\n" + generate},
			want:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(EnvPreferBuiltins, "")
			for key, value := range tt.env {
				t.Setenv(key, value)
			}
			dir := t.TempDir()
			for name, content := range tt.files {
				path := filepath.Join(dir, name)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
				require.NoError(t, os.WriteFile(path, []byte(content), secureFilePerm))
			}
			reg, discovery := discoverIn(t, dir)

			_, overridden := repoOverride(reg, discovery, nil, "generate")
			assert.Equal(t, tt.want, overridden)
		})
	}
}

// TestRepoOverrideThroughBuiltinAliases checks that a top-level repo target
// named like a built-in's alias overrides the built-in under its full name too,
// which the behavior-change notes call out.
func TestRepoOverrideThroughBuiltinAliases(t *testing.T) {
	t.Setenv(EnvPreferBuiltins, "")
	dir := t.TempDir()
	t.Chdir(dir)
	require.NoError(t, os.WriteFile(filepath.Join(dir, magefileFilename), []byte("//go:build mage\n\npackage main\n"), secureFilePerm))
	discovery := newTestDiscovery([]DiscoveredCommand{
		{Name: "install", OriginalName: "Install"},
		{Name: "clean", OriginalName: "Clean"},
		{Name: "tidy", OriginalName: "Tidy"},
	})
	reg := builtinRegistry()

	for command, want := range map[string]string{
		"build:install": "install",
		"build:clean":   "clean",
		"deps:tidy":     "tidy",
		"install":       "install",
		"tidy":          "tidy",
	} {
		t.Run(command, func(t *testing.T) {
			target, overridden := repoOverride(reg, discovery, nil, command)
			require.True(t, overridden)
			assert.Equal(t, want, target.Name)
		})
	}
}

// TestRepoOverrideNoMagefile checks that without a magefile nothing is
// overridden, even when discovery holds a matching target, so a repository
// with only built-in commands never consults discovery.
func TestRepoOverrideNoMagefile(t *testing.T) {
	t.Setenv(EnvPreferBuiltins, "")
	t.Chdir(t.TempDir())

	discovery := newTestDiscovery([]DiscoveredCommand{
		{Name: "deps:update", OriginalName: "Deps:Update", IsNamespace: true, Namespace: "Deps", Method: "Update"},
	})

	_, overridden := repoOverride(builtinRegistry(), discovery, nil, "deps:update")
	assert.False(t, overridden)
}

// TestDiscoverAnnouncesOverridesOnStderr checks that verbose discovery, which
// runs before every command, announces overrides on stderr, leaving stdout to
// the command.
func TestDiscoverAnnouncesOverridesOnStderr(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	writeOverrideFixture(t, dir, layoutFile)
	t.Setenv(EnvPreferBuiltins, "")

	discovery := NewCommandDiscovery(builtinRegistry())
	discovery.verbose = true
	var err error
	stdout, stderr := captureOutput(t, func() {
		err = discovery.Discover()
	})

	require.NoError(t, err)
	assert.Contains(t, stderr, "Repo target 'deps:update' overrides the built-in command")
	assert.NotContains(t, stdout, "overrides the built-in command")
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
	const customGo = "/opt/go-custom/bin/go"
	preferHint := []string{
		"Or run the built-in instead: set MAGE_X_PREFER_BUILTINS=true in .github/env/90-project.env",
		".github/env/99-local.env for this machine only, skipped in CI",
		"prefixing the command (MAGE_X_PREFER_BUILTINS=true magex deps:update) works only when no env file sets MAGE_X_PREFER_BUILTINS",
	}

	tests := []struct {
		name     string
		gocmd    string
		missing  []string
		wantErr  error
		contains []string
	}{
		{name: "all tools found"},
		{
			name:    "mage missing",
			missing: []string{"mage"},
			wantErr: ErrMageNotFound,
			contains: append([]string{
				`repo target "deps:update" overrides the built-in command but cannot run`,
				"Install mage: go install github.com/magefile/mage@latest",
			}, preferHint...),
		},
		{
			name:     "go missing",
			missing:  []string{"go"},
			wantErr:  ErrGoCommandNotFound,
			contains: append([]string{"Install go: https://go.dev/doc/install"}, preferHint...),
		},
		{
			name:    "MAGEFILE_GOCMD found, go not on PATH",
			gocmd:   customGo,
			missing: []string{"go"},
		},
		{
			name:    "MAGEFILE_GOCMD missing",
			gocmd:   customGo,
			missing: []string{customGo},
			wantErr: ErrGoCommandNotFound,
			contains: []string{
				"Install " + customGo + ": https://go.dev/doc/install, or point MAGEFILE_GOCMD at an installed go",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("MAGEFILE_GOCMD", tt.gocmd)
			lookPath := func(file string) (string, error) {
				if slices.Contains(tt.missing, file) {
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

// TestRunRepoTargetOverridesBuiltinAlias checks end to end that every
// spelling of a built-in command runs the repo target overriding it: the
// fixture's Build.Default overrides build:default, whose alias is build.
func TestRunRepoTargetOverridesBuiltinAlias(t *testing.T) {
	for _, command := range []string{"build", "build:default", "Build.Default"} {
		t.Run(command, func(t *testing.T) {
			dir := useOverrideFixture(t)
			quietRunEnv(t)

			var exitCode int
			stdout, stderr := captureOutput(t, func() {
				exitCode = run(t.Context(), []string{"magex", command})
			})

			require.Equal(t, 0, exitCode, "stderr: %s", stderr)
			record, err := os.ReadFile(filepath.Join(dir, fakeMageRecordFile)) //nolint:gosec // test-controlled path
			require.NoError(t, err, "mage should run the repo target")
			assert.Equal(t, "build:default\n\n", string(record))
			assert.Equal(t, 1, strings.Count(stderr, overrideWarning("build:default")), "exactly one warning on stderr, got: %q", stderr)
			assert.Equal(t, "repo target build:default ran\n", stdout)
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
	t.Setenv("MAGEFILE_GOCMD", "")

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
	assert.Contains(t, stderr, "set MAGE_X_PREFER_BUILTINS=true in .github/env/90-project.env")
	assert.Contains(t, stderr, "MAGE_X_PREFER_BUILTINS=true magex metrics:loc")
	assert.Empty(t, stdout, "the built-in must not run in place of the repo target")
}

// TestRunListMarksOverriddenBuiltins checks that listings and command help say
// which built-in commands a repo target overrides, and that command help says
// so before the built-in help, which describes a command that won't run.
func TestRunListMarksOverriddenBuiltins(t *testing.T) {
	const listNote = "Repo targets override these built-in commands: aws, build:default, deps:update, generate, metrics:loc"
	// The built-in help starts with "Command Help: <name>" or "Namespace Help: <name>"
	const builtinHelp = "Help: "

	tests := []struct {
		name   string
		args   []string
		prefer string
		want   string
		help   bool
	}{
		{name: "simple list", args: []string{"-l"}, want: listNote},
		{name: "verbose list", args: []string{"--list"}, want: listNote},
		{name: "namespace list", args: []string{"-n"}, want: listNote},
		{name: "command help", args: []string{"-h", "deps:update"}, want: overrideWarning("deps:update"), help: true},
		{name: "help command", args: []string{"help", "deps:update"}, want: overrideWarning("deps:update"), help: true},
		{name: "help flag after command", args: []string{"deps:update", "--help"}, want: overrideWarning("deps:update"), help: true},
		{name: "help for an alias", args: []string{"-h", "build"}, want: overrideWarning("build:default"), help: true},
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
			require.Contains(t, stdout, tt.want)
			if tt.help {
				help := strings.Index(stdout, builtinHelp)
				require.GreaterOrEqual(t, help, 0, "the built-in help is still shown")
				assert.Less(t, strings.Index(stdout, tt.want), help, "the override notice comes before the built-in help")
				assert.Contains(t, stdout, "The help below describes the built-in command, which does not run")
			}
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
