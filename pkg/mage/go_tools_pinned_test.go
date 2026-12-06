package mage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// errFakeGoInstall is returned by the fake go command in failure tests.
var errFakeGoInstall = errors.New("fake go install failed")

// goInstallCall records one invocation of the fake go command.
type goInstallCall struct {
	dir  string
	env  []string
	args []string
}

// fakeGoInstall returns a runGo replacement that records calls and, when
// create is true, writes the binary go install would produce into GOBIN.
func fakeGoInstall(t *testing.T, goos string, create bool, calls *[]goInstallCall) func(context.Context, string, []string, ...string) error {
	t.Helper()
	return func(_ context.Context, dir string, env []string, args ...string) error {
		*calls = append(*calls, goInstallCall{dir: dir, env: env, args: args})
		if !create {
			return nil
		}
		var gobin string
		for _, entry := range env {
			if value, ok := strings.CutPrefix(entry, "GOBIN="); ok {
				gobin = value
			}
		}
		require.NotEmpty(t, gobin, "GOBIN must be set")
		pkg, _, _ := strings.Cut(args[len(args)-1], "@")
		return os.WriteFile(filepath.Join(gobin, executableName(goBinaryName(pkg), goos)), []byte("bin"), 0o600)
	}
}

func TestGoToolSpecs(t *testing.T) {
	oasdiff := OasdiffTool()
	require.NoError(t, oasdiff.validate())
	assert.Equal(t, "github.com/oasdiff/oasdiff", oasdiff.Package)
	assert.Equal(t, "oasdiff", oasdiff.Binary)
	assert.Equal(t, "v1.42.0", oasdiff.DefaultVersion)
	assert.Equal(t, "MAGE_X_OASDIFF_VERSION", oasdiff.VersionEnv())

	vacuum := VacuumTool()
	require.NoError(t, vacuum.validate())
	assert.Equal(t, "github.com/daveshanley/vacuum", vacuum.Package)
	assert.Equal(t, "vacuum", vacuum.Binary)
	assert.Equal(t, "v0.43.0", vacuum.DefaultVersion)
	assert.Equal(t, "MAGE_X_VACUUM_VERSION", vacuum.VersionEnv())
}

func TestGoToolValidate(t *testing.T) {
	tests := []struct {
		name string
		tool GoTool
	}{
		{name: "bad name", tool: GoTool{Name: "Bad", Package: "github.com/a/b", Binary: "b", DefaultVersion: "v1.0.0"}},
		{name: "bad package", tool: GoTool{Name: "b", Package: "b", Binary: "b", DefaultVersion: "v1.0.0"}},
		{name: "bad binary", tool: GoTool{Name: "b", Package: "github.com/a/b", Binary: "../b", DefaultVersion: "v1.0.0"}},
		{name: "bad version", tool: GoTool{Name: "b", Package: "github.com/a/b", Binary: "b", DefaultVersion: "latest"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.ErrorIs(t, tt.tool.validate(), errToolSpecInvalid)
		})
	}
}

func TestEnsureGoToolInstallsOnceIntoVersionedGOBIN(t *testing.T) {
	installer, logs := newTestToolInstaller(t, nil)
	var calls []goInstallCall
	installer.runGo = fakeGoInstall(t, installer.goos, true, &calls)

	binPath, err := installer.ensureGoTool(t.Context(), OasdiffTool())
	require.NoError(t, err)

	wantDir := filepath.Join(installer.cacheRoot, "gotools", "github.com", "oasdiff", "oasdiff@v1.42.0")
	assert.Equal(t, filepath.Join(wantDir, "oasdiff"), binPath)
	require.Len(t, calls, 1)
	assert.Equal(t, []string{"install", "github.com/oasdiff/oasdiff@v1.42.0"}, calls[0].args)
	assert.Equal(t, wantDir, calls[0].dir)
	assert.Contains(t, calls[0].env, "GOBIN="+wantDir)
	assert.Contains(t, calls[0].env, "GOWORK=off")
	assert.Contains(t, strings.Join(*logs, "\n"), "Installing github.com/oasdiff/oasdiff@v1.42.0")
	assert.NotContains(t, strings.Join(*logs, "\n"), "warn:")

	again, err := installer.ensureGoTool(t.Context(), OasdiffTool())
	require.NoError(t, err)
	assert.Equal(t, binPath, again)
	assert.Len(t, calls, 1, "an installed tool is not installed again")
}

func TestEnsureGoToolVersionOverride(t *testing.T) {
	t.Run("an exact version is installed side by side", func(t *testing.T) {
		installer, _ := newTestToolInstaller(t, map[string]string{"MAGE_X_VACUUM_VERSION": "v0.44.1"})
		var calls []goInstallCall
		installer.runGo = fakeGoInstall(t, installer.goos, true, &calls)

		binPath, err := installer.ensureGoTool(t.Context(), VacuumTool())
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(installer.cacheRoot, "gotools", "github.com", "daveshanley", "vacuum@v0.44.1", "vacuum"), binPath)
		require.Len(t, calls, 1)
		assert.Equal(t, []string{"install", "github.com/daveshanley/vacuum@v0.44.1"}, calls[0].args)
	})

	for _, version := range []string{"latest", "master", "0.44.1", "v0.44", "v0.44.1-rc.1", ">=v0.44.0"} {
		t.Run("rejects "+version, func(t *testing.T) {
			installer, _ := newTestToolInstaller(t, map[string]string{"MAGE_X_VACUUM_VERSION": version})
			_, err := installer.ensureGoTool(t.Context(), VacuumTool())
			require.ErrorIs(t, err, errToolVersionInvalid)
			assert.Contains(t, err.Error(), "MAGE_X_VACUUM_VERSION")
		})
	}
}

func TestEnsureGoToolReportsInstallFailures(t *testing.T) {
	t.Run("go install fails", func(t *testing.T) {
		installer, _ := newTestToolInstaller(t, nil)
		installer.runGo = func(context.Context, string, []string, ...string) error { return errFakeGoInstall }

		_, err := installer.ensureGoTool(t.Context(), OasdiffTool())
		require.ErrorIs(t, err, errFakeGoInstall)
		assert.Contains(t, err.Error(), "install oasdiff v1.42.0")
	})

	t.Run("go install produces no binary", func(t *testing.T) {
		installer, _ := newTestToolInstaller(t, nil)
		var calls []goInstallCall
		installer.runGo = fakeGoInstall(t, installer.goos, false, &calls)

		_, err := installer.ensureGoTool(t.Context(), OasdiffTool())
		require.ErrorIs(t, err, errGoToolNotInstalled)
	})

	t.Run("canceled context", func(t *testing.T) {
		installer, _ := newTestToolInstaller(t, nil)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		_, err := installer.ensureGoTool(ctx, OasdiffTool())
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("invalid spec", func(t *testing.T) {
		installer, _ := newTestToolInstaller(t, nil)
		_, err := installer.ensureGoTool(t.Context(), GoTool{})
		require.ErrorIs(t, err, errToolSpecInvalid)
	})
}

func TestEnsureGoToolWarnsWhenChecksumDatabaseIsBypassed(t *testing.T) {
	tests := []struct {
		name     string
		goEnv    map[string]string
		envErr   error
		wantWarn string
	}{
		{name: "defaults", goEnv: map[string]string{"GOSUMDB": "sum.golang.org"}},
		{name: "GOSUMDB off", goEnv: map[string]string{"GOSUMDB": "off"}, wantWarn: "GOSUMDB=off"},
		{name: "GONOSUMDB covers the module", goEnv: map[string]string{"GONOSUMDB": "github.com/oasdiff"}, wantWarn: "GONOSUMDB="},
		{name: "GONOSUMDB glob covers the module", goEnv: map[string]string{"GONOSUMDB": "example.com,github.com/*"}, wantWarn: "GONOSUMDB="},
		{name: "GONOSUMCHECK covers the module", goEnv: map[string]string{"GONOSUMCHECK": "github.com"}, wantWarn: "GONOSUMCHECK="},
		{name: "GOINSECURE covers the module", goEnv: map[string]string{"GOINSECURE": "github.com/oasdiff/oasdiff"}, wantWarn: "GOINSECURE="},
		{name: "GOPRIVATE covers the module", goEnv: map[string]string{"GOPRIVATE": "github.com/oasdiff/*"}, wantWarn: "GOPRIVATE="},
		{
			name:  "GOPRIVATE is ignored when GONOSUMDB is set",
			goEnv: map[string]string{"GOPRIVATE": "github.com/oasdiff/*", "GONOSUMDB": "example.com"},
		},
		{name: "unrelated patterns", goEnv: map[string]string{"GONOSUMDB": "github.com/other,gitlab.com"}},
		{name: "go env fails", envErr: errFakeGoInstall, wantWarn: "Could not read the go environment"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			installer, logs := newTestToolInstaller(t, nil)
			var calls []goInstallCall
			installer.runGo = fakeGoInstall(t, installer.goos, true, &calls)
			installer.goEnv = func(context.Context, ...string) (map[string]string, error) {
				return tt.goEnv, tt.envErr
			}

			_, err := installer.ensureGoTool(t.Context(), OasdiffTool())
			require.NoError(t, err, "a bypassed checksum database warns but does not fail")

			var warnings []string
			for _, line := range *logs {
				if strings.HasPrefix(line, "warn: ") {
					warnings = append(warnings, line)
				}
			}
			if tt.wantWarn == "" {
				assert.Empty(t, warnings)
				return
			}
			require.Len(t, warnings, 1)
			assert.Contains(t, warnings[0], tt.wantWarn)
		})
	}
}

func TestParseGoToolList(t *testing.T) {
	tests := []struct {
		name    string
		list    string
		want    []goToolRef
		wantErr string
	}{
		{name: "empty", list: "", want: []goToolRef{}},
		{name: "blank", list: " ,\n\t, ", want: []goToolRef{}},
		{
			name: "commas, spaces, and newlines",
			list: "golang.org/x/tools/cmd/stringer@v0.30.0, github.com/a/b/cmd/c@v1.2.3\n github.com/d/e/v2@v2.0.0-rc.1",
			want: []goToolRef{
				{pkg: "golang.org/x/tools/cmd/stringer", version: "v0.30.0"},
				{pkg: "github.com/a/b/cmd/c", version: "v1.2.3"},
				{pkg: "github.com/d/e/v2", version: "v2.0.0-rc.1"},
			},
		},
		{
			name: "pseudo-version and incompatible",
			list: "github.com/a/b@v0.0.0-20240101120000-abcdef123456 github.com/c/d@v3.1.0+incompatible",
			want: []goToolRef{
				{pkg: "github.com/a/b", version: "v0.0.0-20240101120000-abcdef123456"},
				{pkg: "github.com/c/d", version: "v3.1.0+incompatible"},
			},
		},
		{
			name: "exact duplicate is dropped",
			list: "github.com/a/b@v1.0.0,github.com/a/b@v1.0.0",
			want: []goToolRef{{pkg: "github.com/a/b", version: "v1.0.0"}},
		},
		{name: "conflicting versions", list: "github.com/a/b@v1.0.0 github.com/a/b@v1.1.0", wantErr: "listed at both"},
		{name: "missing version", list: "github.com/a/b", wantErr: "package@vX.Y.Z"},
		{name: "missing package", list: "@v1.0.0", wantErr: "package@vX.Y.Z"},
		{name: "latest", list: "github.com/a/b@latest", wantErr: "exact version"},
		{name: "branch", list: "github.com/a/b@master", wantErr: "exact version"},
		{name: "partial version", list: "github.com/a/b@v1.2", wantErr: "exact version"},
		{name: "range", list: "github.com/a/b@>=v1.2.0", wantErr: "exact version"},
		{name: "version without v", list: "github.com/a/b@1.2.0", wantErr: "exact version"},
		{name: "host without dot", list: "localhost/a@v1.0.0", wantErr: "host name"},
		{name: "uppercase host", list: "GitHub.com/a/b@v1.0.0", wantErr: "host name"},
		{name: "option injection", list: "-toolexec=x@v1.0.0", wantErr: "host name"},
		{name: "parent element", list: "github.com/a/../b@v1.0.0", wantErr: "invalid element"},
		{name: "empty element", list: "github.com/a//b@v1.0.0", wantErr: "invalid element"},
		{name: "shell metacharacter", list: "github.com/a/b;rm@v1.0.0", wantErr: "invalid element"},
		{name: "trailing slash", list: "github.com/a/b/@v1.0.0", wantErr: "invalid element"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseGoToolList(tt.list)
			if tt.wantErr != "" {
				require.ErrorIs(t, err, errGoToolListInvalid)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestInstallGoToolRefsReturnsVersionedDirs(t *testing.T) {
	installer, _ := newTestToolInstaller(t, nil)
	var calls []goInstallCall
	installer.runGo = fakeGoInstall(t, installer.goos, true, &calls)

	refs, err := parseGoToolList("github.com/BurntSushi/toml/cmd/tomlv@v1.4.0, github.com/a/tool/v2@v2.1.0")
	require.NoError(t, err)

	dirs, err := installer.installGoToolRefs(t.Context(), refs)
	require.NoError(t, err)
	require.Len(t, dirs, 2)
	assert.Equal(t, filepath.Join(installer.cacheRoot, "gotools", "github.com", "!burnt!sushi", "toml", "cmd", "tomlv@v1.4.0"), dirs[0])
	assert.Equal(t, filepath.Join(installer.cacheRoot, "gotools", "github.com", "a", "tool", "v2@v2.1.0"), dirs[1])
	assert.FileExists(t, filepath.Join(dirs[1], "tool"), "a /v2 suffix is not the binary name")
	assert.Len(t, calls, 2)

	again, err := installer.installGoToolRefs(t.Context(), refs)
	require.NoError(t, err)
	assert.Equal(t, dirs, again)
	assert.Len(t, calls, 2, "installed tools are not installed again")
}

func TestInstallGoToolRefsStopsAtFirstFailure(t *testing.T) {
	installer, _ := newTestToolInstaller(t, nil)
	installer.runGo = func(context.Context, string, []string, ...string) error { return errFakeGoInstall }

	refs, err := parseGoToolList("github.com/a/b@v1.0.0")
	require.NoError(t, err)

	_, err = installer.installGoToolRefs(t.Context(), refs)
	require.ErrorIs(t, err, errFakeGoInstall)
	assert.Contains(t, err.Error(), "github.com/a/b@v1.0.0")
}

func TestInstallGoToolListValidatesBeforeInstalling(t *testing.T) {
	dirs, err := InstallGoToolList(t.Context(), "  ")
	require.NoError(t, err)
	assert.Nil(t, dirs)

	_, err = InstallGoToolList(t.Context(), "github.com/a/b@latest")
	require.ErrorIs(t, err, errGoToolListInvalid)
}

func TestEnsureGoToolRejectsLatestFromEnvironment(t *testing.T) {
	t.Setenv("MAGE_X_OASDIFF_VERSION", "latest")
	_, err := EnsureGoTool(t.Context(), OasdiffTool())
	require.ErrorIs(t, err, errToolVersionInvalid)
}

func TestGoBinaryName(t *testing.T) {
	tests := map[string]string{
		"github.com/a/b":             "b",
		"github.com/a/b/v2":          "b",
		"github.com/a/b/v10":         "b",
		"github.com/a/b/v1":          "v1",
		"github.com/a/b/v0":          "v0",
		"github.com/a/b/v02":         "v02",
		"github.com/a/b/cmd/tool":    "tool",
		"gopkg.in/yaml.v3":           "yaml.v3",
		"golang.org/x/tools/cmd/vet": "vet",
	}
	for pkg, want := range tests {
		t.Run(pkg, func(t *testing.T) {
			assert.Equal(t, want, goBinaryName(pkg))
		})
	}
}

func TestEscapeGoPath(t *testing.T) {
	assert.Equal(t, "github.com/!burnt!sushi/toml", escapeGoPath("github.com/BurntSushi/toml"))
	assert.Equal(t, "github.com/a/b", escapeGoPath("github.com/a/b"))
}

func TestMatchGoPrefixPatterns(t *testing.T) {
	tests := []struct {
		patterns string
		target   string
		want     bool
	}{
		{patterns: "", target: "github.com/a/b", want: false},
		{patterns: "github.com", target: "github.com/a/b", want: true},
		{patterns: "github.com/a", target: "github.com/a/b", want: true},
		{patterns: "github.com/a/", target: "github.com/a/b", want: true},
		{patterns: "github.com/*", target: "github.com/a/b", want: true},
		{patterns: "*.com", target: "github.com/a/b", want: true},
		{patterns: "github.com/b", target: "github.com/a/b", want: false},
		{patterns: "github.com/a/b/c", target: "github.com/a/b", want: false},
		{patterns: "gitlab.com, github.com/a", target: "github.com/a/b", want: true},
		{patterns: "[", target: "github.com/a/b", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.patterns+" "+tt.target, func(t *testing.T) {
			assert.Equal(t, tt.want, matchGoPrefixPatterns(tt.patterns, tt.target))
		})
	}
}

func TestReadGoEnvReportsGoVariables(t *testing.T) {
	values, err := readGoEnv(t.Context(), "GOOS", "GOARCH")
	require.NoError(t, err)
	assert.Equal(t, runtime.GOOS, values["GOOS"])
	assert.Equal(t, runtime.GOARCH, values["GOARCH"])
}

func TestRunGoCommandRunsInDirWithEnv(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, runGoCommand(t.Context(), dir, []string{"GOFLAGS=-mod=mod"}, "env", "GOFLAGS"))
	require.Error(t, runGoCommand(t.Context(), dir, nil, "definitely-not-a-go-subcommand"))
}

func TestRegularFileExists(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	exists, err := regularFileExists(file)
	require.NoError(t, err)
	assert.True(t, exists)

	exists, err = regularFileExists(filepath.Join(dir, "missing"))
	require.NoError(t, err)
	assert.False(t, exists)

	_, err = regularFileExists(dir)
	require.ErrorIs(t, err, errGoToolNotRegularBin)
}
