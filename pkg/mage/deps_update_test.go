package mage

import (
	"archive/zip"
	"bytes"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/mrz1836/mage-x/pkg/mage/testutil"
)

// Static test errors to satisfy err113 linter
var (
	errDepsListOutOfSync = errors.New("go: updates to go.mod needed; to update it:\n\tgo mod tidy")
	errDepsLookupFailed  = errors.New("module lookup failed")
)

// directDepsTemplate is the -f template deps:update lists direct dependencies with.
const directDepsTemplate = "{{if not (or .Main .Indirect)}}{{.Path}}{{end}}"

// pseudoVersion is a pre-release pseudo-version newer than v1.1.15.
const pseudoVersion = "v1.1.16-0.20250601040535-ed473510065e"

// fakeDependency is a direct dependency as the mocked go list reports it.
type fakeDependency struct {
	path     string
	current  string
	versions []string
}

// newDepsUpdateEnv changes into a new module and installs a strict mock
// runner for the rest of the test. Every RunCmd call (the only way deps:update
// writes) succeeds and is recorded; RunCmdOutput calls must be scripted.
func newDepsUpdateEnv(t *testing.T) *testutil.TestEnvironment {
	t.Helper()
	env := testutil.NewTestEnvironment(t)
	t.Cleanup(env.Cleanup)
	env.CreateGoMod("test/module")
	env.Runner.Test(t)
	env.Runner.On("RunCmd", mock.Anything, mock.Anything).Return(nil).Maybe()

	original := GetRunner()
	require.NoError(t, SetRunner(env.Runner))
	t.Cleanup(func() { require.NoError(t, SetRunner(original)) })
	return env
}

// goListQuery returns the arguments of a go list query, in its dry-run
// (-mod=readonly) form when readonly is set.
func goListQuery(readonly bool, args ...string) []string {
	if readonly {
		return append([]string{"list", "-mod=readonly"}, args...)
	}
	return append([]string{"list"}, args...)
}

// scriptDependencies scripts the go list queries that read deps.
func scriptDependencies(env *testutil.TestEnvironment, readonly bool, deps ...fakeDependency) {
	paths := make([]string, 0, len(deps))
	for _, dep := range deps {
		paths = append(paths, dep.path)
	}
	env.Runner.On("RunCmdOutput", "go", goListQuery(readonly, "-m", "-f", directDepsTemplate, "all")).
		Return(strings.Join(paths, "\n"), nil)

	for _, dep := range deps {
		env.Runner.On("RunCmdOutput", "go", goListQuery(readonly, "-m", dep.path)).
			Return(dep.path+" "+dep.current, nil)
		env.Runner.On("RunCmdOutput", "go", goListQuery(readonly, "-m", "-versions", dep.path)).
			Return(strings.Join(append([]string{dep.path}, dep.versions...), " "), nil)
	}
}

// captureQuery is the query a real run captures every module's version with.
const captureQuery = "{{.Path}} {{.Version}}"

// scriptCapture scripts the real run's captures of every module's version.
func scriptCapture(env *testutil.TestEnvironment, output string) {
	env.Runner.On("RunCmdOutput", "go", []string{"list", "-m", "-f", captureQuery, "all"}).Return(output, nil)
}

// scriptCaptures scripts the real run's capture before the update and the one
// after it.
func scriptCaptures(env *testutil.TestEnvironment, initial, final string) {
	args := []string{"list", "-m", "-f", captureQuery, "all"}
	env.Runner.On("RunCmdOutput", "go", args).Return(initial, nil).Once()
	env.Runner.On("RunCmdOutput", "go", args).Return(final, nil).Once()
}

// runCmdCalls returns each RunCmd call as a command line, in order.
func runCmdCalls(t *testing.T, env *testutil.TestEnvironment) []string {
	t.Helper()
	var calls []string
	for _, call := range env.Runner.Calls {
		if call.Method != "RunCmd" {
			continue
		}
		args, ok := call.Arguments.Get(1).([]string)
		require.True(t, ok, "RunCmd args should be a []string")
		calls = append(calls, strings.Join(append([]string{call.Arguments.String(0)}, args...), " "))
	}
	return calls
}

// runDepsUpdate runs deps:update with args and returns its error and log.
func runDepsUpdate(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var err error
	output := captureCLILog(t, func() {
		err = Deps{}.UpdateWithArgs(args...)
	})
	return output, err
}

// assertNoWrites fails the test if deps:update ran a command that can write
// go.mod or go.sum: go mod tidy and go get both run through RunCmd.
func assertNoWrites(t *testing.T, env *testutil.TestEnvironment) {
	t.Helper()
	env.Runner.AssertNotCalled(t, "RunCmd", mock.Anything, mock.Anything)
}

// requireGoCommand skips a test that runs the go command in -short mode, or
// when go is not on PATH.
func requireGoCommand(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("runs the go command")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go is not on PATH")
	}
}

// writeDepsFile writes content to path, creating its directory.
func writeDepsFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

// Fixtures shared by the dry-run and real-run tests.
var (
	minorDep   = fakeDependency{"example.com/minor", "v1.0.0", []string{"v1.0.0", "v1.1.0"}}
	currentDep = fakeDependency{"example.com/current", "v1.2.0", []string{"v1.1.0", "v1.2.0"}}
	zeroDep    = fakeDependency{"example.com/zero", "v0.1.0", []string{"v0.1.0", "v1.0.0"}}
	newerDep   = fakeDependency{"example.com/newer", pseudoVersion, []string{"v1.1.14", "v1.1.15"}}

	// zeroWithMinorDep is zeroDep with a newer v0 version.
	zeroWithMinorDep = fakeDependency{"example.com/zero", "v0.1.0", []string{"v0.1.0", "v0.2.0", "v1.0.0"}}

	// grpcDep lists development builds after its latest release.
	grpcDep = fakeDependency{
		"google.golang.org/grpc", "v1.84.0",
		[]string{"v1.83.0", "v1.84.0", "v1.85.0", "v1.86.0-dev", "v1.87.0-dev"},
	}
)

func TestPlanDependencyUpdate(t *testing.T) {
	tests := []struct {
		name       string
		current    string
		versions   []string
		allowMajor bool
		stableOnly bool
		want       dependencyPlan
	}{
		{
			name:     "minor update",
			current:  "v1.0.0",
			versions: []string{"v1.0.0", "v1.1.0"},
			want:     dependencyPlan{target: "v1.1.0", latest: "v1.1.0"},
		},
		{
			name:     "already up to date",
			current:  "v1.1.0",
			versions: []string{"v1.0.0", "v1.1.0"},
			want:     dependencyPlan{target: "v1.1.0", latest: "v1.1.0"},
		},
		{
			name:     "no published versions",
			current:  "v1.0.0",
			versions: nil,
			want:     dependencyPlan{},
		},
		{
			name:     "major update skipped",
			current:  "v0.1.0",
			versions: []string{"v0.1.0", "v1.0.0"},
			want:     dependencyPlan{latest: "v1.0.0", skippedMajor: true},
		},
		{
			name:     "major update skipped, newest v0 version applied",
			current:  "v0.1.0",
			versions: []string{"v0.1.0", "v0.2.0", "v1.0.0"},
			want:     dependencyPlan{target: "v0.2.0", latest: "v1.0.0", skippedMajor: true},
		},
		{
			name:     "major update skipped, newest version in the current major applied",
			current:  "v4.0.0+incompatible",
			versions: []string{"v4.0.0+incompatible", "v4.1.2+incompatible", "v5.0.0+incompatible"},
			want:     dependencyPlan{target: "v4.1.2+incompatible", latest: "v5.0.0+incompatible", skippedMajor: true},
		},
		{
			name:     "major update skipped, newest +incompatible patch applied",
			current:  "v4.1.0+incompatible",
			versions: []string{"v4.1.0+incompatible", "v4.1.2+incompatible", "v5.0.0+incompatible"},
			want:     dependencyPlan{target: "v4.1.2+incompatible", latest: "v5.0.0+incompatible", skippedMajor: true},
		},
		{
			name:     "major update skipped, older majors ignored",
			current:  "v1.5.0",
			versions: []string{"v0.9.0", "v1.5.0", "v2.0.0"},
			want:     dependencyPlan{latest: "v2.0.0", skippedMajor: true},
		},
		{
			name:       "major update with allow-major",
			current:    "v0.1.0",
			versions:   []string{"v0.1.0", "v1.0.0"},
			allowMajor: true,
			want:       dependencyPlan{target: "v1.0.0", latest: "v1.0.0", major: true},
		},
		{
			name:     "newer pre-release kept",
			current:  pseudoVersion,
			versions: []string{"v1.1.14", "v1.1.15"},
			want:     dependencyPlan{latest: "v1.1.15", keptNewer: true},
		},
		{
			name:       "newer pre-release downgraded with stable-only",
			current:    pseudoVersion,
			versions:   []string{"v1.1.14", "v1.1.15"},
			stableOnly: true,
			want:       dependencyPlan{target: "v1.1.15", latest: "v1.1.15", downgrade: true},
		},
		{
			name:     "pseudo-version updated to a newer release",
			current:  pseudoVersion,
			versions: []string{"v1.1.15", "v1.2.0"},
			want:     dependencyPlan{target: "v1.2.0", latest: "v1.2.0"},
		},
		{
			name:     "trailing -dev versions after a release",
			current:  "v1.84.0",
			versions: []string{"v1.84.0", "v1.85.0", "v1.86.0-dev", "v1.87.0-dev"},
			want:     dependencyPlan{target: "v1.85.0", latest: "v1.85.0"},
		},
		{
			name:     "trailing release candidate",
			current:  "v1.0.0",
			versions: []string{"v1.0.0", "v1.1.0", "v1.2.0-rc.1"},
			want:     dependencyPlan{target: "v1.1.0", latest: "v1.1.0"},
		},
		{
			name:     "current pre-release newer than every release is kept",
			current:  "v1.86.0-dev",
			versions: []string{"v1.85.0", "v1.86.0-dev", "v1.87.0-dev"},
			want:     dependencyPlan{latest: "v1.85.0", keptNewer: true},
		},
		{
			name:     "pre-releases only",
			current:  "v0.1.0-alpha",
			versions: []string{"v0.1.0-alpha", "v0.2.0-beta"},
			want:     dependencyPlan{target: "v0.2.0-beta", latest: "v0.2.0-beta"},
		},
		{
			name:     "pre-releases only, numeric identifiers",
			current:  "v0.1.0-rc.9",
			versions: []string{"v0.1.0-rc.9", "v0.1.0-rc.10"},
			want:     dependencyPlan{target: "v0.1.0-rc.10", latest: "v0.1.0-rc.10"},
		},
		{
			name:       "pre-releases only with stable-only",
			current:    "v0.1.0-alpha",
			versions:   []string{"v0.1.0-alpha", "v0.2.0-beta"},
			stableOnly: true,
			want:       dependencyPlan{},
		},
		{
			name:     "+incompatible ignored for a module with a go.mod",
			current:  "v1.5.0",
			versions: []string{"v1.5.0", "v1.5.4", "v3.3.2+incompatible", "v4.1.2+incompatible"},
			want:     dependencyPlan{target: "v1.5.4", latest: "v1.5.4"},
		},
		{
			name:     "+incompatible considered for a +incompatible current",
			current:  "v4.0.0+incompatible",
			versions: []string{"v1.5.4", "v4.0.0+incompatible", "v4.1.2+incompatible"},
			want:     dependencyPlan{target: "v4.1.2+incompatible", latest: "v4.1.2+incompatible"},
		},
		{
			name:       "+incompatible major update with allow-major",
			current:    "v4.1.2+incompatible",
			versions:   []string{"v4.1.2+incompatible", "v5.0.0+incompatible"},
			allowMajor: true,
			want:       dependencyPlan{target: "v5.0.0+incompatible", latest: "v5.0.0+incompatible", major: true},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := planDependencyUpdate(tt.current, tt.versions, tt.allowMajor, tt.stableOnly)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestDepsUpdateDryRunPreviewsWithoutWriting(t *testing.T) {
	env := newDepsUpdateEnv(t)
	goModBefore := env.ReadFile("go.mod")
	scriptDependencies(env, true, minorDep, currentDep, zeroDep, newerDep)

	output, err := runDepsUpdate(t, "dry-run")
	require.NoError(t, err)
	assertNoWrites(t, env)
	assert.Equal(t, goModBefore, env.ReadFile("go.mod"))

	assert.Contains(t, output, "Previewing Dependency Updates")
	assert.Contains(t, output, "Dry-run mode: go.mod and go.sum will not be modified")
	assert.Contains(t, output, "Major version updates are DISABLED")
	assert.Contains(t, output, "Checking example.com/minor...")
	assert.Contains(t, output, "Would update example.com/minor: v1.0.0 → v1.1.0")
	assert.NotContains(t, output, "Would update example.com/current")
	assert.Contains(t, output, "Skipping major version update: example.com/zero v0.1.0 → v1.0.0 (use 'allow-major' to update)")
	assert.Contains(t, output, "Skipping example.com/newer: current version "+pseudoVersion+" is newer than latest stable v1.1.15")
	assert.Contains(t, output, "Checked 4 dependencies, 1 would be updated")
	assert.Contains(t, output, "Planned updates:")
	assert.Contains(t, output, "  • example.com/minor: v1.0.0 → v1.1.0")
	assert.Contains(t, output, "A real run would also run")
	assert.Contains(t, output, "  go get -u ./... example.com/zero@v0.1.0\n")
	assert.Contains(t, output, "  go mod tidy")
	assert.Contains(t, output, "Dry run complete: go.mod and go.sum were not changed")

	// The hint for skipped majors keeps dry-run, so copying it can't write.
	assert.Contains(t, output, "\nSkipped 1 major version updates:")
	assert.Contains(t, output, "  - example.com/zero v0.1.0 → v1.0.0")
	assert.Contains(t, output, "To preview major version updates, run: magex deps:update allow-major dry-run")
	assert.NotContains(t, output, "To allow major version updates")

	assert.NotContains(t, output, "Updating Dependencies")
	assert.NotContains(t, output, "Updated example.com")
}

func TestDepsUpdateDryRunAllowMajor(t *testing.T) {
	env := newDepsUpdateEnv(t)
	scriptDependencies(env, true, minorDep, zeroDep)

	output, err := runDepsUpdate(t, "allow-major", "dry-run")
	require.NoError(t, err)
	assertNoWrites(t, env)

	assert.Contains(t, output, "Major version updates are ENABLED")
	assert.Contains(t, output, "Would update example.com/minor: v1.0.0 → v1.1.0\n")
	assert.Contains(t, output, "Would update example.com/zero: v0.1.0 → v1.0.0 (major version update)")
	assert.Contains(t, output, "Checked 2 dependencies, 2 would be updated")
	assert.NotContains(t, output, "Skipping major version update")
	assert.NotContains(t, output, "Skipped")
}

func TestDepsUpdateDryRunStableOnlyDowngrade(t *testing.T) {
	env := newDepsUpdateEnv(t)
	scriptDependencies(env, true, newerDep)

	output, err := runDepsUpdate(t, "stable-only", "dry-run")
	require.NoError(t, err)
	assertNoWrites(t, env)

	assert.Contains(t, output, "Stable-only mode ENABLED")
	assert.Contains(t, output, "Would downgrade example.com/newer: "+pseudoVersion+" → v1.1.15 (stable-only mode)")
	assert.Contains(t, output, "Checked 1 dependencies, 1 would be updated")
	assert.Contains(t, output, "  • example.com/newer: "+pseudoVersion+" → v1.1.15")
}

func TestDepsUpdateDryRunSummary(t *testing.T) {
	t.Run("all up to date", func(t *testing.T) {
		env := newDepsUpdateEnv(t)
		scriptDependencies(env, true, currentDep)

		output, err := runDepsUpdate(t, "dry-run")
		require.NoError(t, err)
		assertNoWrites(t, env)
		assert.Contains(t, output, "Checked 1 dependencies - all are up to date")
		assert.NotContains(t, output, "Planned updates:")
	})

	t.Run("held-back major is not up to date", func(t *testing.T) {
		env := newDepsUpdateEnv(t)
		scriptDependencies(env, true, zeroDep)

		output, err := runDepsUpdate(t, "dry-run")
		require.NoError(t, err)
		assertNoWrites(t, env)
		assert.Contains(t, output, "Checked 1 dependencies, 0 would be updated")
		assert.NotContains(t, output, "all are up to date")
	})

	t.Run("no direct dependencies", func(t *testing.T) {
		env := newDepsUpdateEnv(t)
		scriptDependencies(env, true)

		output, err := runDepsUpdate(t, "dry-run")
		require.NoError(t, err)
		assertNoWrites(t, env)
		assert.Contains(t, output, "Checked 0 dependencies - all are up to date")
	})
}

func TestDepsUpdateDryRunSpellings(t *testing.T) {
	for _, arg := range []string{"dry-run", "dry-run=true", "dry-run=1", "dry-run=yes", "dry-run=on", "dry-run=TRUE"} {
		t.Run(arg, func(t *testing.T) {
			env := newDepsUpdateEnv(t)
			scriptDependencies(env, true, minorDep)

			output, err := runDepsUpdate(t, arg)
			require.NoError(t, err)
			assertNoWrites(t, env)
			assert.Contains(t, output, "Would update example.com/minor: v1.0.0 → v1.1.0")
		})
	}
}

func TestDepsUpdateDryRunListFailure(t *testing.T) {
	env := newDepsUpdateEnv(t)
	env.Runner.On("RunCmdOutput", "go", goListQuery(true, "-m", "-f", directDepsTemplate, "all")).Return("", errDepsListOutOfSync)

	_, err := runDepsUpdate(t, "dry-run")
	require.ErrorIs(t, err, errDepsListOutOfSync)
	require.ErrorContains(t, err, "run 'magex deps:tidy' first")
	assertNoWrites(t, env)
}

func TestDepsUpdateDryRunReadFailures(t *testing.T) {
	env := newDepsUpdateEnv(t)
	env.Runner.On("RunCmdOutput", "go", goListQuery(true, "-m", "-f", directDepsTemplate, "all")).
		Return("example.com/nocurrent\nexample.com/noversions\nexample.com/minor", nil)
	env.Runner.On("RunCmdOutput", "go", goListQuery(true, "-m", "example.com/nocurrent")).Return("", errDepsLookupFailed)
	env.Runner.On("RunCmdOutput", "go", goListQuery(true, "-m", "example.com/noversions")).Return("example.com/noversions v1.0.0", nil)
	env.Runner.On("RunCmdOutput", "go", goListQuery(true, "-m", "-versions", "example.com/noversions")).Return("", errDepsLookupFailed)
	env.Runner.On("RunCmdOutput", "go", goListQuery(true, "-m", "example.com/minor")).Return("example.com/minor v1.0.0", nil)
	env.Runner.On("RunCmdOutput", "go", goListQuery(true, "-m", "-versions", "example.com/minor")).Return("example.com/minor v1.0.0 v1.1.0", nil)

	output, err := runDepsUpdate(t, "dry-run")
	require.NoError(t, err)
	assertNoWrites(t, env)

	assert.Contains(t, output, "Failed to get current version for example.com/nocurrent: module lookup failed")
	assert.Contains(t, output, "Failed to check example.com/noversions: module lookup failed")
	assert.Contains(t, output, "Would update example.com/minor: v1.0.0 → v1.1.0")
	assert.Contains(t, output, "Checked 3 dependencies, 1 would be updated")
	env.Runner.AssertNotCalled(t, "RunCmdOutput", "go", goListQuery(true, "-m", "-versions", "example.com/nocurrent"))
}

func TestDepsUpdateDryRunFalseUpdates(t *testing.T) {
	env := newDepsUpdateEnv(t)
	scriptCapture(env, "example.com/minor v1.0.0")
	scriptDependencies(env, false, minorDep)

	output, err := runDepsUpdate(t, "dry-run=false")
	require.NoError(t, err)

	assert.Equal(t, []string{
		"go mod tidy",
		"go get -u example.com/minor@v1.1.0",
		"go get -u ./...",
		"go mod tidy",
	}, runCmdCalls(t, env))
	assert.Contains(t, output, "Updating Dependencies")
	assert.Contains(t, output, "Updated example.com/minor: v1.0.0 → v1.1.0")
	assert.NotContains(t, output, "Previewing")
}

func TestDepsUpdateRealRunCommands(t *testing.T) {
	env := newDepsUpdateEnv(t)
	scriptCapture(env, "example.com/minor v1.0.0\nexample.com/current v1.2.0\nexample.com/zero v0.1.0")
	scriptDependencies(env, false, minorDep, currentDep, zeroDep, newerDep)

	output, err := runDepsUpdate(t)
	require.NoError(t, err)

	// example.com/zero has no newer v0 version, so every go get -u pins it
	// where it is.
	assert.Equal(t, []string{
		"go mod tidy",
		"go get -u example.com/minor@v1.1.0 example.com/zero@v0.1.0",
		"go get -u example.com/current@v1.2.0 example.com/zero@v0.1.0",
		"go get -u ./... example.com/zero@v0.1.0",
		"go mod tidy",
	}, runCmdCalls(t, env))

	assert.Contains(t, output, "Updated example.com/minor: v1.0.0 → v1.1.0")
	assert.NotContains(t, output, "Updated example.com/current")
	assert.Contains(t, output, "Skipping major version update: example.com/zero v0.1.0 → v1.0.0 (use 'allow-major' to update)")
	assert.Contains(t, output, "Skipping example.com/newer: current version "+pseudoVersion+" is newer than latest stable v1.1.15")
	assert.Contains(t, output, "\nSkipped 1 major version updates:")
	assert.Contains(t, output, "To allow major version updates, run: magex deps:update allow-major\n")
	assert.NotContains(t, output, "Would ")
}

func TestDepsUpdateAllModulesDryRun(t *testing.T) {
	env := newDepsUpdateEnv(t)
	env.CreateFile(filepath.Join("sub", "go.mod"), "module test/module/sub\n\ngo 1.24\n")
	// The mock runner does not see the working directory, so both modules
	// report the same dependency.
	scriptDependencies(env, true, minorDep)

	output, err := runDepsUpdate(t, "all-modules", "dry-run")
	require.NoError(t, err)
	assertNoWrites(t, env)

	assert.Contains(t, output, "Previewing Dependency Updates (All Modules)")
	assert.Contains(t, output, "Previewing dependency updates in main module...")
	assert.Contains(t, output, "Previewing dependency updates in module in sub...")
	assert.Equal(t, 2, strings.Count(output, "Would update example.com/minor: v1.0.0 → v1.1.0"))
	assert.Contains(t, output, "Dry run complete: previewed dependency updates in 2 module(s); go.mod and go.sum were not changed")
	assert.NotContains(t, output, "Successfully updated")
	assert.NotContains(t, output, "No updates will be performed")

	// Each module is previewed from its own directory, and the original
	// directory is restored afterwards.
	cwd, err := os.Getwd()
	require.NoError(t, err)
	wantDir, err := filepath.EvalSymlinks(env.TempDir)
	require.NoError(t, err)
	gotDir, err := filepath.EvalSymlinks(cwd)
	require.NoError(t, err)
	assert.Equal(t, wantDir, gotDir)
}

func TestDepsUpdateRejectsUnknownParams(t *testing.T) {
	const validParams = "valid parameters are all-modules, allow-major, dry-run, fail-fast, stable-only, verbose"

	tests := []struct {
		name    string
		args    []string
		wantErr error
		message string
	}{
		{"double-dash dry-run", []string{"--dry-run"}, errUnknownUpdateParam, `"--dry-run": parameters take no leading dashes, use "dry-run"`},
		{"double-dash dry-run with a value", []string{"--dry-run=true"}, errUnknownUpdateParam, `use "dry-run"`},
		{"single-dash allow-major", []string{"-allow-major"}, errUnknownUpdateParam, `"-allow-major": parameters take no leading dashes, use "allow-major"`},
		{"dashed flag with no match", []string{"-v"}, errUnknownUpdateParam, `"-v": parameters take no leading dashes; ` + validParams},
		{"misspelled", []string{"dryrun"}, errUnknownUpdateParam, `"dryrun"; ` + validParams},
		{"dashed after all-modules", []string{"all-modules", "--dry-run"}, errUnknownUpdateParam, `use "dry-run"`},
		{"first bad key in sorted order", []string{"zzz", "--dry-run"}, errUnknownUpdateParam, `"--dry-run"`},
		{"value that is not a boolean", []string{"dry-run=y"}, errInvalidUpdateParamValue, `dry-run="y" (use true or false)`},
		{"empty value", []string{"dry-run="}, errInvalidUpdateParamValue, `dry-run="" (use true or false)`},
		{"bad value on another key", []string{"dry-run", "allow-major=maybe"}, errInvalidUpdateParamValue, `allow-major="maybe"`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newDepsUpdateEnv(t)

			output, err := runDepsUpdate(t, tt.args...)
			require.ErrorIs(t, err, tt.wantErr)
			require.ErrorContains(t, err, tt.message)

			// The parameters are checked before anything is printed or run.
			assert.Empty(t, env.Runner.Calls)
			assert.Empty(t, output)
		})
	}
}

func TestDepsUpdateAcceptsValidParams(t *testing.T) {
	t.Run("false spellings run a real update", func(t *testing.T) {
		for _, value := range []string{"false", "0", "no", "off", "FALSE"} {
			t.Run(value, func(t *testing.T) {
				env := newDepsUpdateEnv(t)
				scriptCapture(env, "example.com/minor v1.0.0")
				scriptDependencies(env, false, minorDep)

				_, err := runDepsUpdate(t, "dry-run="+value)
				require.NoError(t, err)
				assert.Contains(t, runCmdCalls(t, env), "go get -u example.com/minor@v1.1.0")
			})
		}
	})

	t.Run("every parameter with a valid value", func(t *testing.T) {
		env := newDepsUpdateEnv(t)
		scriptDependencies(env, true, minorDep)

		_, err := runDepsUpdate(t, "all-modules=0", "allow-major=no", "fail-fast=off", "stable-only=false", "verbose=1", "dry-run=yes")
		require.NoError(t, err)
		assertNoWrites(t, env)
	})
}

func TestDirectDependencyTemplateSkipsMainModule(t *testing.T) {
	requireGoCommand(t)

	// A local replacement needs neither the network nor go.sum.
	dir := t.TempDir()
	writeDepsFile(t, filepath.Join(dir, "go.mod"),
		"module example.com/app\n\ngo 1.21\n\nrequire example.com/local v0.0.0\n\nreplace example.com/local => ./local\n")
	writeDepsFile(t, filepath.Join(dir, "local", "go.mod"), "module example.com/local\n\ngo 1.21\n")

	cmd := exec.CommandContext(t.Context(), "go", "list", "-mod=readonly", "-m", "-f", directDependencyTemplate, "all")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOFLAGS=", "GOWORK=off", "GOPROXY=off", "GOTOOLCHAIN=local", "GOENV=off")
	output, err := cmd.Output()
	require.NoError(t, err)

	assert.Equal(t, []string{"example.com/local"}, parseDirectDependencyPaths(string(output)))
}

// goDownloadNotice is a notice go prints on stderr, which the runner returns
// along with stdout.
const goDownloadNotice = "go: downloading go1.27.4 (darwin/arm64)"

func TestParseDirectDependencyPaths(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   []string
	}{
		{"paths", "example.com/a\nexample.com/b", []string{"example.com/a", "example.com/b"}},
		{"blank lines for other modules", "\nexample.com/a\n\n\nexample.com/b\n", []string{"example.com/a", "example.com/b"}},
		{"surrounding spaces", "  example.com/a \r\n", []string{"example.com/a"}},
		{"toolchain notice", goDownloadNotice + "\nexample.com/a", []string{"example.com/a"}},
		{"module download notice", "go: downloading example.com/a v1.2.3\nexample.com/a", []string{"example.com/a"}},
		{"empty", "", nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, parseDirectDependencyPaths(tt.output))
		})
	}
}

func TestModuleFields(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   []string
	}{
		{"single line", "example.com/a v1.0.0", []string{"example.com/a", "v1.0.0"}},
		{"versions", "example.com/a v1.0.0 v1.1.0", []string{"example.com/a", "v1.0.0", "v1.1.0"}},
		{"after a notice", goDownloadNotice + "\nexample.com/a v1.0.0", []string{"example.com/a", "v1.0.0"}},
		{"notice naming the module", "go: downloading example.com/a v1.1.0\nexample.com/a v1.0.0", []string{"example.com/a", "v1.0.0"}},
		{"replacement", "example.com/a v1.0.0 => ../a", []string{"example.com/a", "v1.0.0", "=>", "../a"}},
		{"another module only", "example.com/ab v1.0.0", nil},
		{"notice only", goDownloadNotice, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, moduleFields(tt.output, "example.com/a"))
		})
	}
}

func TestCaptureAllDependenciesIgnoresNotices(t *testing.T) {
	env := newDepsUpdateEnv(t)
	scriptCapture(env, goDownloadNotice+"\ngo: downloading example.com/a v1.2.3\ntest/module\nexample.com/a v1.2.3")

	deps, err := captureAllDependencies()
	require.NoError(t, err)
	assert.Equal(t, map[string]dependencyInfo{
		"example.com/a": {Path: "example.com/a", Version: "v1.2.3"},
	}, deps)
}

func TestDepsUpdateDryRunIgnoresGoNotices(t *testing.T) {
	env := newDepsUpdateEnv(t)
	env.Runner.On("RunCmdOutput", "go", goListQuery(true, "-m", "-f", directDepsTemplate, "all")).
		Return(goDownloadNotice+"\nexample.com/minor", nil)
	env.Runner.On("RunCmdOutput", "go", goListQuery(true, "-m", "example.com/minor")).
		Return("go: downloading example.com/minor v1.0.0\nexample.com/minor v1.0.0", nil)
	env.Runner.On("RunCmdOutput", "go", goListQuery(true, "-m", "-versions", "example.com/minor")).
		Return(goDownloadNotice+"\nexample.com/minor v1.0.0 v1.1.0", nil)

	output, err := runDepsUpdate(t, "dry-run")
	require.NoError(t, err)
	assertNoWrites(t, env)

	assert.NotContains(t, output, "Checking go:")
	assert.Contains(t, output, "Would update example.com/minor: v1.0.0 → v1.1.0")
	assert.Contains(t, output, "Checked 1 dependencies, 1 would be updated")
}

func TestUpdateCandidates(t *testing.T) {
	tests := []struct {
		name       string
		versions   []string
		current    string
		stableOnly bool
		want       []string
	}{
		{"releases", []string{"v1.0.0", "v1.1.0"}, "v1.0.0", false, []string{"v1.0.0", "v1.1.0"}},
		{"pre-releases dropped", []string{"v1.0.0", "v1.1.0-rc.1", "v1.1.0", "v1.2.0-dev"}, "v1.0.0", false, []string{"v1.0.0", "v1.1.0"}},
		{"pre-releases when there is no release", []string{"v0.1.0-alpha", "v0.2.0-beta"}, "v0.1.0-alpha", false, []string{"v0.1.0-alpha", "v0.2.0-beta"}},
		{"no pre-releases in stable-only mode", []string{"v0.1.0-alpha", "v0.2.0-beta"}, "v0.1.0-alpha", true, nil},
		{"+incompatible dropped", []string{"v1.5.4", "v4.1.2+incompatible"}, "v1.5.0", false, []string{"v1.5.4"}},
		{"+incompatible kept", []string{"v1.5.4", "v4.1.2+incompatible"}, "v4.0.0+incompatible", false, []string{"v1.5.4", "v4.1.2+incompatible"}},
		{"+incompatible pre-release", []string{"v2.0.0-beta+incompatible", "v2.0.0+incompatible"}, "v2.0.0-alpha+incompatible", false, []string{"v2.0.0+incompatible"}},
		{"only +incompatible versions", []string{"v2.0.0+incompatible"}, "v1.0.0", false, nil},
		{"none", nil, "v1.0.0", false, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, updateCandidates(tt.versions, tt.current, tt.stableOnly))
		})
	}
}

func TestDepsUpdateTargetsNewestRelease(t *testing.T) {
	t.Run("dry run", func(t *testing.T) {
		env := newDepsUpdateEnv(t)
		scriptDependencies(env, true, grpcDep)

		output, err := runDepsUpdate(t, "dry-run")
		require.NoError(t, err)
		assertNoWrites(t, env)
		assert.Contains(t, output, "Would update google.golang.org/grpc: v1.84.0 → v1.85.0\n")
		assert.NotContains(t, output, "-dev")
	})

	t.Run("real run", func(t *testing.T) {
		env := newDepsUpdateEnv(t)
		scriptCapture(env, "google.golang.org/grpc v1.84.0")
		scriptDependencies(env, false, grpcDep)

		_, err := runDepsUpdate(t)
		require.NoError(t, err)
		assert.Equal(t, []string{
			"go mod tidy",
			"go get -u google.golang.org/grpc@v1.85.0",
			"go get -u ./...",
			"go mod tidy",
		}, runCmdCalls(t, env))
	})
}

func TestNewestInMajor(t *testing.T) {
	candidates := []string{"v0.1.0", "v0.2.0", "v1.0.0", "v1.1.0", "v3.0.0+incompatible"}

	assert.Equal(t, "v0.2.0", newestInMajor(candidates, "v0.1.0"))
	assert.Equal(t, "v1.1.0", newestInMajor(candidates, "v1.0.0"))
	assert.Equal(t, "v3.0.0+incompatible", newestInMajor(candidates, "v3.0.0+incompatible"))
	assert.Empty(t, newestInMajor(candidates, "v2.0.0+incompatible"))
	assert.Empty(t, newestInMajor(nil, "v1.0.0"))
}

func TestPinsExcept(t *testing.T) {
	pins := []string{"example.com/a@v0.2.0", "example.com/ab@v0.3.0"}

	assert.Equal(t, []string{"example.com/ab@v0.3.0"}, pinsExcept(pins, "example.com/a"))
	assert.Equal(t, pins, pinsExcept(pins, "example.com/other"))
	assert.Empty(t, pinsExcept(nil, "example.com/a"))
}

func TestDepsUpdateHoldsBackMajorUpdates(t *testing.T) {
	t.Run("dry run previews the newest v0 version and the pin", func(t *testing.T) {
		env := newDepsUpdateEnv(t)
		scriptDependencies(env, true, minorDep, zeroWithMinorDep)

		output, err := runDepsUpdate(t, "dry-run")
		require.NoError(t, err)
		assertNoWrites(t, env)

		assert.Contains(t, output, "Skipping major version update: example.com/zero v0.1.0 → v1.0.0 (use 'allow-major' to update)")
		assert.Contains(t, output, "Would update example.com/zero: v0.1.0 → v0.2.0\n")
		assert.Contains(t, output, "Checked 2 dependencies, 2 would be updated")
		assert.Contains(t, output, "  • example.com/zero: v0.1.0 → v0.2.0")
		assert.Contains(t, output, "  go get -u ./... example.com/zero@v0.2.0\n")
		assert.Contains(t, output, "  - example.com/zero v0.1.0 → v1.0.0")
	})

	t.Run("real run pins it in every go get -u", func(t *testing.T) {
		env := newDepsUpdateEnv(t)
		scriptCapture(env, "example.com/minor v1.0.0\nexample.com/zero v0.1.0")
		scriptDependencies(env, false, minorDep, zeroWithMinorDep)

		output, err := runDepsUpdate(t)
		require.NoError(t, err)

		assert.Equal(t, []string{
			"go mod tidy",
			"go get -u example.com/minor@v1.1.0 example.com/zero@v0.2.0",
			"go get -u example.com/zero@v0.2.0",
			"go get -u ./... example.com/zero@v0.2.0",
			"go mod tidy",
		}, runCmdCalls(t, env))
		assert.Contains(t, output, "Updated example.com/zero: v0.1.0 → v0.2.0")
		assert.Contains(t, output, "\nSkipped 1 major version updates:")
	})

	t.Run("real run reports a dependency the pin already moved", func(t *testing.T) {
		env := newDepsUpdateEnv(t)
		scriptCapture(env, "example.com/minor v1.0.0\nexample.com/zero v0.1.0")
		// The first read is before any update; by the second, updating
		// example.com/minor has moved example.com/zero to its pin.
		env.Runner.On("RunCmdOutput", "go", goListQuery(false, "-m", "example.com/zero")).Return("example.com/zero v0.1.0", nil).Once()
		env.Runner.On("RunCmdOutput", "go", goListQuery(false, "-m", "example.com/zero")).Return("example.com/zero v0.2.0", nil).Once()
		scriptDependencies(env, false, minorDep, zeroWithMinorDep)

		output, err := runDepsUpdate(t)
		require.NoError(t, err)

		assert.Equal(t, []string{
			"go mod tidy",
			"go get -u example.com/minor@v1.1.0 example.com/zero@v0.2.0",
			"go get -u ./... example.com/zero@v0.2.0",
			"go mod tidy",
		}, runCmdCalls(t, env))
		assert.Contains(t, output, "Skipping major version update: example.com/zero v0.2.0 → v1.0.0")
		assert.Contains(t, output, "Updated example.com/zero: v0.1.0 → v0.2.0")
	})

	t.Run("allow-major applies it without pins", func(t *testing.T) {
		env := newDepsUpdateEnv(t)
		scriptCapture(env, "example.com/minor v1.0.0\nexample.com/zero v0.1.0")
		scriptDependencies(env, false, minorDep, zeroWithMinorDep)

		output, err := runDepsUpdate(t, "allow-major")
		require.NoError(t, err)

		assert.Equal(t, []string{
			"go mod tidy",
			"go get -u example.com/minor@v1.1.0",
			"go get -u example.com/zero@v1.0.0",
			"go get -u ./...",
			"go mod tidy",
		}, runCmdCalls(t, env))
		assert.Contains(t, output, "Updated example.com/zero: v0.1.0 → v1.0.0")
		assert.NotContains(t, output, "Skipped")
	})

	t.Run("allow-major dry run lists no pins", func(t *testing.T) {
		env := newDepsUpdateEnv(t)
		scriptDependencies(env, true, zeroWithMinorDep)

		output, err := runDepsUpdate(t, "allow-major", "dry-run")
		require.NoError(t, err)
		assertNoWrites(t, env)
		assert.Contains(t, output, "Would update example.com/zero: v0.1.0 → v1.0.0 (major version update)")
		assert.Contains(t, output, "  go get -u ./...\n")
	})
}

// summaryLines returns the package lines of an update summary in output, in
// order, without the log prefix.
func summaryLines(output string) []string {
	var lines []string
	for _, line := range strings.Split(output, "\n") {
		for _, bullet := range []string{"  • ", "    - "} {
			if i := strings.Index(line, bullet); i >= 0 {
				lines = append(lines, line[i:])
				break
			}
		}
	}
	return lines
}

// Module versions before and after an update, listed out of order.
const (
	summaryInitialDeps = "example.com/zeta v1.0.0\ngolang.org/x/text v0.1.0\nexample.com/alpha v1.0.0\n" +
		"github.com/aws/smithy-go v1.0.0\ngolang.org/x/sys v0.1.0\nexample.com/mid v1.0.0\nexample.com/same v1.0.0"
	summaryFinalDeps = "golang.org/x/sys v0.2.0\nexample.com/mid v1.1.0\nexample.com/same v1.0.0\nexample.com/zeta v1.1.0\n" +
		"github.com/aws/smithy-go v1.1.0\nexample.com/alpha v1.1.0\ngolang.org/x/text v0.2.0"
)

func TestDepsUpdateSummaryIsSorted(t *testing.T) {
	compact := []string{
		"  • golang.org/x (2 packages)",
		"    - sys: v0.1.0 → v0.2.0",
		"    - text: v0.1.0 → v0.2.0",
		"  • example.com/alpha: v1.0.0 → v1.1.0",
		"  • example.com/mid: v1.0.0 → v1.1.0",
		"  • example.com/zeta: v1.0.0 → v1.1.0",
		"  • github.com/aws/smithy-go: v1.0.0 → v1.1.0",
	}
	verbose := []string{
		"  • example.com/alpha: v1.0.0 → v1.1.0",
		"  • example.com/mid: v1.0.0 → v1.1.0",
		"  • example.com/zeta: v1.0.0 → v1.1.0",
		"  • github.com/aws/smithy-go: v1.0.0 → v1.1.0",
		"  • golang.org/x/sys: v0.1.0 → v0.2.0",
		"  • golang.org/x/text: v0.1.0 → v0.2.0",
	}

	t.Run("real run", func(t *testing.T) {
		env := newDepsUpdateEnv(t)
		scriptCaptures(env, summaryInitialDeps, summaryFinalDeps)
		scriptDependencies(env, false)

		output, err := runDepsUpdate(t)
		require.NoError(t, err)
		assert.Contains(t, output, "Updated packages:")
		assert.Equal(t, compact, summaryLines(output))
	})

	// Map iteration order changes from run to run, so check several runs.
	t.Run("every run", func(t *testing.T) {
		env := newDepsUpdateEnv(t)
		scriptCaptures(env, summaryInitialDeps, summaryFinalDeps)
		initial, err := captureAllDependencies()
		require.NoError(t, err)
		final, err := captureAllDependencies()
		require.NoError(t, err)

		for range 20 {
			output := captureCLILog(t, func() { showUpdateSummary(initial, final, 0, 0, false) })
			require.Equal(t, compact, summaryLines(output))

			output = captureCLILog(t, func() { showUpdateSummary(initial, final, 0, 0, true) })
			require.Equal(t, verbose, summaryLines(output))
		}
	})
}

// proxyModule is a module that writeModuleProxy publishes.
type proxyModule struct {
	path     string
	versions []string
}

// writeModuleProxy writes a module proxy to dir in the layout GOPROXY reads
// from a file URL, and returns that URL. Each version of each module has a
// go.mod and one package, named after the last element of the module path,
// that declares a Version constant.
func writeModuleProxy(t *testing.T, dir string, modules ...proxyModule) string {
	t.Helper()
	for _, module := range modules {
		versionDir := filepath.Join(dir, filepath.FromSlash(module.path), "@v")
		writeDepsFile(t, filepath.Join(versionDir, "list"), strings.Join(module.versions, "\n")+"\n")

		goMod := "module " + module.path + "\n\ngo 1.21\n"
		pkg := path.Base(module.path)
		for _, version := range module.versions {
			writeDepsFile(t, filepath.Join(versionDir, version+".info"), `{"Version":"`+version+`","Time":"2024-01-01T00:00:00Z"}`)
			writeDepsFile(t, filepath.Join(versionDir, version+".mod"), goMod)

			// Every file in a module zip is under module@version/.
			var buf bytes.Buffer
			archive := zip.NewWriter(&buf)
			prefix := module.path + "@" + version + "/"
			files := []struct{ name, content string }{
				{"go.mod", goMod},
				{pkg + ".go", "package " + pkg + "\n\n// Version is this module's version.\nconst Version = \"" + version + "\"\n"},
			}
			for _, file := range files {
				entry, err := archive.Create(prefix + file.name)
				require.NoError(t, err)
				_, err = entry.Write([]byte(file.content))
				require.NoError(t, err)
			}
			require.NoError(t, archive.Close())
			require.NoError(t, os.WriteFile(filepath.Join(versionDir, version+".zip"), buf.Bytes(), 0o600))
		}
	}

	slashed := filepath.ToSlash(dir)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed // a Windows drive path
	}
	return (&url.URL{Scheme: "file", Path: slashed}).String()
}

// useLocalModuleProxy makes go read modules only from a new local proxy, into
// a new module cache, for the rest of the test, and installs the real command
// runner. The proxy has example.com/dep (v1.0.0, v1.1.0, v1.2.0-rc.1) and
// example.com/zero (v0.1.0, v0.2.0, v1.0.0).
func useLocalModuleProxy(t *testing.T) {
	t.Helper()
	requireGoCommand(t)

	root := t.TempDir()
	proxyURL := writeModuleProxy(t, filepath.Join(root, "proxy"),
		proxyModule{"example.com/dep", []string{"v1.0.0", "v1.1.0", "v1.2.0-rc.1"}},
		proxyModule{"example.com/zero", []string{"v0.1.0", "v0.2.0", "v1.0.0"}},
	)

	t.Setenv("GOPROXY", proxyURL)
	t.Setenv("GOSUMDB", "off")
	t.Setenv("GOENV", "off")
	t.Setenv("GOMODCACHE", filepath.Join(root, "modcache"))
	t.Setenv("GOFLAGS", "-modcacherw") // lets t.TempDir remove the module cache
	t.Setenv("GOWORK", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	for _, key := range []string{"GOPRIVATE", "GONOPROXY", "GONOSUMDB", "GOINSECURE"} {
		t.Setenv(key, "")
	}

	original := GetRunner()
	require.NoError(t, SetRunner(NewSecureCommandRunner()))
	t.Cleanup(func() { require.NoError(t, SetRunner(original)) })
}

// newProxyApp writes a module that requires example.com/dep v1.0.0 and
// example.com/zero v0.1.0 and imports both, tidies it, and changes into it.
func newProxyApp(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeDepsFile(t, filepath.Join(dir, "go.mod"),
		"module example.com/app\n\ngo 1.21\n\nrequire (\n\texample.com/dep v1.0.0\n\texample.com/zero v0.1.0\n)\n")
	writeDepsFile(t, filepath.Join(dir, "main.go"),
		"package main\n\nimport (\n\t\"fmt\"\n\n\t\"example.com/dep\"\n\t\"example.com/zero\"\n)\n\n"+
			"func main() { fmt.Println(dep.Version, zero.Version) }\n")

	cmd := exec.CommandContext(t.Context(), "go", "mod", "tidy")
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, string(output))

	t.Chdir(dir)
	return dir
}

// readDepsFile returns the contents of path.
func readDepsFile(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Clean(path))
	require.NoError(t, err)
	return string(content)
}

func TestDepsUpdateWithGo(t *testing.T) {
	useLocalModuleProxy(t)

	t.Run("dry run changes nothing", func(t *testing.T) {
		dir := newProxyApp(t)
		goMod := readDepsFile(t, filepath.Join(dir, "go.mod"))
		goSum := readDepsFile(t, filepath.Join(dir, "go.sum"))

		output, err := runDepsUpdate(t, "dry-run")
		require.NoError(t, err)

		assert.Equal(t, goMod, readDepsFile(t, filepath.Join(dir, "go.mod")))
		assert.Equal(t, goSum, readDepsFile(t, filepath.Join(dir, "go.sum")))
		assert.Contains(t, output, "Would update example.com/dep: v1.0.0 → v1.1.0\n")
		assert.Contains(t, output, "Skipping major version update: example.com/zero v0.1.0 → v1.0.0")
		assert.Contains(t, output, "Would update example.com/zero: v0.1.0 → v0.2.0\n")
		assert.Contains(t, output, "Checked 2 dependencies, 2 would be updated")
		assert.Contains(t, output, "  go get -u ./... example.com/zero@v0.2.0\n")
		assert.NotContains(t, output, "v1.2.0-rc.1")
	})

	t.Run("dry run fails rather than write go.sum", func(t *testing.T) {
		dir := newProxyApp(t)
		goMod := readDepsFile(t, filepath.Join(dir, "go.mod"))
		require.NoError(t, os.Remove(filepath.Join(dir, "go.sum")))
		// -mod=mod would let go list write go.mod and go.sum.
		t.Setenv("GOFLAGS", "-modcacherw -mod=mod")

		_, err := runDepsUpdate(t, "dry-run")
		require.ErrorContains(t, err, "run 'magex deps:tidy' first")

		assert.NoFileExists(t, filepath.Join(dir, "go.sum"))
		assert.Equal(t, goMod, readDepsFile(t, filepath.Join(dir, "go.mod")))
	})

	t.Run("real run stays within major versions", func(t *testing.T) {
		dir := newProxyApp(t)

		output, err := runDepsUpdate(t)
		require.NoError(t, err)

		goMod := readDepsFile(t, filepath.Join(dir, "go.mod"))
		assert.Contains(t, goMod, "example.com/dep v1.1.0\n")
		assert.Contains(t, goMod, "example.com/zero v0.2.0\n")
		assert.NotContains(t, readDepsFile(t, filepath.Join(dir, "go.sum")), "example.com/zero v1.0.0")
		assert.Contains(t, output, "Updated example.com/dep: v1.0.0 → v1.1.0")
		assert.Contains(t, output, "Updated example.com/zero: v0.1.0 → v0.2.0")
		assert.Contains(t, output, "Checked 2 dependencies, updated 2\n")
		assert.Contains(t, output, "  - example.com/zero v0.2.0 → v1.0.0")
	})

	t.Run("allow-major applies the major update", func(t *testing.T) {
		dir := newProxyApp(t)

		_, err := runDepsUpdate(t, "allow-major")
		require.NoError(t, err)

		goMod := readDepsFile(t, filepath.Join(dir, "go.mod"))
		assert.Contains(t, goMod, "example.com/dep v1.1.0\n")
		assert.Contains(t, goMod, "example.com/zero v1.0.0\n")
	})
}
