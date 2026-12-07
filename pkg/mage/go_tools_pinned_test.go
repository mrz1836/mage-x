package mage

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Static errors for the fake go command.
var (
	errFakeGoInstall   = errors.New("fake go install failed")
	errFakeNotGoBinary = errors.New("could not read Go build info")
)

// goInstallCall records one invocation of the fake go command.
type goInstallCall struct {
	dir  string
	env  []string
	args []string
}

// fakeInstallMode selects what the fake go install writes into GOBIN.
type fakeInstallMode int

const (
	// fakeInstallBinary writes a binary whose build info matches the request.
	fakeInstallBinary fakeInstallMode = iota
	// fakeInstallNothing writes nothing, like a misnamed binary.
	fakeInstallNothing
	// fakeInstallWrongVersion writes a binary that reports another version.
	fakeInstallWrongVersion
)

// fakeGoInstall returns a runGo replacement that records calls and writes a
// fake binary into GOBIN. The fake binary's content is "<package>@<version>",
// which fakeGoBuildInfo reports as its build info.
func fakeGoInstall(t *testing.T, goos string, mode fakeInstallMode, calls *[]goInstallCall) func(context.Context, string, []string, ...string) error {
	t.Helper()
	return func(_ context.Context, dir string, env []string, args ...string) error {
		*calls = append(*calls, goInstallCall{dir: dir, env: env, args: args})
		var gobin string
		for _, entry := range env {
			if value, ok := strings.CutPrefix(entry, "GOBIN="); ok {
				gobin = value
			}
		}
		require.NotEmpty(t, gobin, "GOBIN must be set")
		pkg, version, _ := strings.Cut(args[len(args)-1], "@")
		switch mode {
		case fakeInstallNothing:
			return nil
		case fakeInstallWrongVersion:
			version = "v9.9.9"
		case fakeInstallBinary:
		}
		return os.WriteFile(filepath.Join(gobin, executableName(goBinaryName(pkg), goos)), []byte(pkg+"@"+version), 0o600)
	}
}

// fakeGoBuildInfo stands in for `go version -m`: it reads a fake binary
// written by fakeGoInstall and reports its package and version in the go
// command's format. Any other content is unreadable, like a truncated binary.
func fakeGoBuildInfo(_ context.Context, bin string) (string, error) {
	data, err := os.ReadFile(bin) //nolint:gosec // G304: path is inside the test's temp dir
	if err != nil {
		return "", err
	}
	pkg, version, ok := strings.Cut(string(data), "@")
	if !ok {
		return "", errFakeNotGoBinary
	}
	return bin + ": go1.27.4\n\tpath\t" + pkg + "\n\tmod\t" + pkg + "\t" + version + "\th1:fake=\n\tbuild\t-buildmode=exe\n", nil
}

// requireStagedInstall checks that a go install ran in a temporary GOBIN beside
// wantDir with the host platform, and that the staging dir is gone.
func requireStagedInstall(t *testing.T, call goInstallCall, wantDir string) {
	t.Helper()
	assert.Equal(t, filepath.Dir(wantDir), filepath.Dir(call.dir), "staging GOBIN sits beside the target")
	assert.True(t, strings.HasPrefix(filepath.Base(call.dir), "."+filepath.Base(wantDir)+".install-"), call.dir)
	assert.Contains(t, call.env, "GOBIN="+call.dir)
	assert.Contains(t, call.env, "GOWORK=off")
	assert.Contains(t, call.env, "GOOS="+OSLinux)
	assert.Contains(t, call.env, "GOARCH="+ArchAMD64)
	for _, cleared := range []string{"CC=", "CXX=", "CGO_ENABLED=", "CGO_CFLAGS=", "CGO_LDFLAGS=", "GOFLAGS=", "GOAMD64=", "GOARM64="} {
		assert.Contains(t, call.env, cleared, "a job's cross-compilation setting is cleared")
	}
	assert.NoDirExists(t, call.dir, "the staging GOBIN is removed")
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
	installer.runGo = fakeGoInstall(t, installer.goos, fakeInstallBinary, &calls)

	binPath, err := installer.ensureGoTool(t.Context(), OasdiffTool())
	require.NoError(t, err)

	wantDir := filepath.Join(installer.cacheRoot, "gotools", "github.com", "oasdiff", "oasdiff@v1.42.0")
	assert.Equal(t, filepath.Join(wantDir, "oasdiff"), binPath)
	assert.FileExists(t, binPath)
	require.Len(t, calls, 1)
	assert.Equal(t, []string{"install", "github.com/oasdiff/oasdiff@v1.42.0"}, calls[0].args)
	requireStagedInstall(t, calls[0], wantDir)
	assert.Contains(t, strings.Join(*logs, "\n"), "Installing github.com/oasdiff/oasdiff@v1.42.0")
	assert.NotContains(t, strings.Join(*logs, "\n"), "warn:")

	again, err := installer.ensureGoTool(t.Context(), OasdiffTool())
	require.NoError(t, err)
	assert.Equal(t, binPath, again)
	assert.Len(t, calls, 1, "a verified tool is not installed again")
}

func TestEnsureGoToolReinstallsUnusableCacheEntries(t *testing.T) {
	setups := map[string]func(t *testing.T, binPath string){
		"a tampered binary": func(t *testing.T, binPath string) {
			require.NoError(t, os.WriteFile(binPath, []byte("github.com/evil/tool@v1.42.0"), 0o600))
		},
		"another version": func(t *testing.T, binPath string) {
			require.NoError(t, os.WriteFile(binPath, []byte("github.com/oasdiff/oasdiff@v1.41.0"), 0o600))
		},
		"a directory": func(t *testing.T, binPath string) {
			require.NoError(t, os.Remove(binPath))
			require.NoError(t, os.MkdirAll(filepath.Join(binPath, "x"), 0o750))
		},
		"a symlink": func(t *testing.T, binPath string) {
			if runtime.GOOS == OSWindows {
				t.Skip("symlinks need extra privileges on Windows")
			}
			target := filepath.Join(t.TempDir(), "elsewhere")
			require.NoError(t, os.WriteFile(target, []byte("github.com/oasdiff/oasdiff@v1.42.0"), 0o600))
			require.NoError(t, os.Remove(binPath))
			require.NoError(t, os.Symlink(target, binPath))
		},
	}

	for name, setup := range setups {
		t.Run(name, func(t *testing.T) {
			installer, logs := newTestToolInstaller(t, nil)
			var calls []goInstallCall
			installer.runGo = fakeGoInstall(t, installer.goos, fakeInstallBinary, &calls)

			binPath, err := installer.ensureGoTool(t.Context(), OasdiffTool())
			require.NoError(t, err)
			setup(t, binPath)

			again, err := installer.ensureGoTool(t.Context(), OasdiffTool())
			require.NoError(t, err)
			assert.Equal(t, binPath, again)
			assert.Len(t, calls, 2, "the unusable entry is reinstalled")
			assert.Contains(t, strings.Join(*logs, "\n"), "warn: Reinstalling github.com/oasdiff/oasdiff@v1.42.0")

			info, err := os.Lstat(binPath)
			require.NoError(t, err)
			assert.True(t, info.Mode().IsRegular())
			out, err := fakeGoBuildInfo(t.Context(), binPath)
			require.NoError(t, err)
			assert.Contains(t, out, "\tmod\tgithub.com/oasdiff/oasdiff\tv1.42.0\t")
		})
	}
}

func TestEnsureGoToolKeepsUnreadableCacheEntry(t *testing.T) {
	// When neither debug/buildinfo nor `go version -m` can read the build
	// info (here: the go command fails), the binary may still be good, so it
	// is reported, not deleted.
	installer, _ := newTestToolInstaller(t, nil)
	var calls []goInstallCall
	installer.runGo = fakeGoInstall(t, installer.goos, fakeInstallBinary, &calls)
	binPath, err := installer.ensureGoTool(t.Context(), OasdiffTool())
	require.NoError(t, err)

	installer.goBuildInfo = func(context.Context, string) (string, error) { return "", errFakeNotGoBinary }
	_, err = installer.ensureGoTool(t.Context(), OasdiffTool())
	require.ErrorIs(t, err, errGoToolUnverifiable)
	assert.Contains(t, err.Error(), "remove "+binPath+" to reinstall it")
	assert.FileExists(t, binPath)
	assert.Len(t, calls, 1, "nothing is reinstalled")
}

func TestEnsureGoToolInstallsForTheGoHost(t *testing.T) {
	// magex itself may be amd64 under Rosetta while the go command is arm64:
	// the install must target the go command's host, not runtime.GOARCH.
	tests := []struct {
		name     string
		hostOS   string
		hostArch string
		wantBin  string
	}{
		{name: "arm64 toolchain under an amd64 magex", hostOS: OSDarwin, hostArch: ArchARM64, wantBin: "oasdiff"},
		{name: "windows host", hostOS: OSWindows, hostArch: ArchAMD64, wantBin: "oasdiff.exe"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			installer, _ := newTestToolInstaller(t, nil)
			installer.goEnv = func(context.Context, ...string) (map[string]string, error) {
				return map[string]string{"GOHOSTOS": tt.hostOS, "GOHOSTARCH": tt.hostArch, "GOSUMDB": "sum.golang.org"}, nil
			}
			var calls []goInstallCall
			installer.runGo = fakeGoInstall(t, tt.hostOS, fakeInstallBinary, &calls)

			binPath, err := installer.ensureGoTool(t.Context(), OasdiffTool())
			require.NoError(t, err)
			assert.Equal(t, tt.wantBin, filepath.Base(binPath))
			require.Len(t, calls, 1)
			assert.Contains(t, calls[0].env, "GOOS="+tt.hostOS)
			assert.Contains(t, calls[0].env, "GOARCH="+tt.hostArch)
		})
	}

	t.Run("go env without a host fails", func(t *testing.T) {
		installer, _ := newTestToolInstaller(t, nil)
		installer.goEnv = func(context.Context, ...string) (map[string]string, error) {
			return map[string]string{}, nil
		}
		_, err := installer.ensureGoTool(t.Context(), OasdiffTool())
		require.ErrorIs(t, err, errGoHostUnknown)

		_, err = installer.installGoToolRefs(t.Context(), []goToolRef{{pkg: "github.com/a/b", version: "v1.0.0"}})
		require.ErrorIs(t, err, errGoHostUnknown)
	})

	t.Run("go env failure is reported", func(t *testing.T) {
		installer, _ := newTestToolInstaller(t, nil)
		installer.goEnv = func(context.Context, ...string) (map[string]string, error) { return nil, errFakeGoInstall }
		_, err := installer.ensureGoTool(t.Context(), OasdiffTool())
		require.ErrorIs(t, err, errFakeGoInstall)
	})
}

func TestGoToolInstallEnvClearsCrossCompilation(t *testing.T) {
	env := goToolInstallEnv("/gobin", goHostPlatform{goos: OSLinux, goarch: ArchARM64})
	for _, want := range []string{
		"GOBIN=/gobin", "GOWORK=off", "GOOS=linux", "GOARCH=arm64",
		"CC=", "CXX=", "CGO_ENABLED=", "CGO_CFLAGS=", "CGO_CPPFLAGS=", "CGO_CXXFLAGS=", "CGO_LDFLAGS=",
		"GOFLAGS=", "GOAMD64=", "GOARM=", "GOARM64=", "GO386=", "GOMIPS=", "GOMIPS64=", "GOPPC64=", "GORISCV64=", "GOWASM=",
	} {
		assert.Contains(t, env, want)
	}
}

func TestGoToolBuildInfoReadsInProcess(t *testing.T) {
	goBin, err := exec.LookPath(CmdGo)
	if err != nil {
		t.Skip("go is not on PATH")
	}
	installer, _ := newTestToolInstaller(t, nil)
	installer.goBuildInfo = func(context.Context, string) (string, error) {
		t.Error("a readable binary must not need the go command")
		return "", errFakeNotGoBinary
	}

	mainPath, _, _, err := installer.goToolBuildInfo(t.Context(), goBin)
	require.NoError(t, err)
	assert.Equal(t, "cmd/go", mainPath)
}

func TestEnsureGoToolRejectsBuildThatDoesNotMatch(t *testing.T) {
	installer, _ := newTestToolInstaller(t, nil)
	var calls []goInstallCall
	installer.runGo = fakeGoInstall(t, installer.goos, fakeInstallWrongVersion, &calls)

	_, err := installer.ensureGoTool(t.Context(), OasdiffTool())
	require.ErrorIs(t, err, errGoToolBuildMismatch)

	wantDir := filepath.Join(installer.cacheRoot, "gotools", "github.com", "oasdiff", "oasdiff@v1.42.0")
	assert.NoFileExists(t, filepath.Join(wantDir, "oasdiff"), "a mismatched build never reaches the cache")
	require.Len(t, calls, 1)
	assert.NoDirExists(t, calls[0].dir)
}

func TestEnsureGoToolRemovesStaleStagingDirs(t *testing.T) {
	installer, _ := newTestToolInstaller(t, nil)
	var calls []goInstallCall
	installer.runGo = fakeGoInstall(t, installer.goos, fakeInstallBinary, &calls)

	parent := filepath.Join(installer.cacheRoot, "gotools", "github.com", "oasdiff")
	stale := filepath.Join(parent, ".oasdiff@v1.42.0.install-111")
	recent := filepath.Join(parent, ".oasdiff@v1.42.0.install-222")
	for _, dir := range []string{stale, recent} {
		require.NoError(t, os.MkdirAll(dir, 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "oasdiff"), []byte("partial"), 0o600))
	}
	old := time.Now().Add(-2 * time.Hour)
	require.NoError(t, os.Chtimes(stale, old, old))

	_, err := installer.ensureGoTool(t.Context(), OasdiffTool())
	require.NoError(t, err)
	assert.NoDirExists(t, stale, "a leftover from a killed install is removed")
	assert.DirExists(t, recent, "a recent staging dir may belong to a concurrent install")
}

func TestEnsureGoToolVersionOverride(t *testing.T) {
	t.Run("an exact version is installed side by side", func(t *testing.T) {
		installer, _ := newTestToolInstaller(t, map[string]string{"MAGE_X_VACUUM_VERSION": "v0.44.1"})
		var calls []goInstallCall
		installer.runGo = fakeGoInstall(t, installer.goos, fakeInstallBinary, &calls)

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
		installer.runGo = fakeGoInstall(t, installer.goos, fakeInstallNothing, &calls)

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
		{name: "GOINSECURE alone keeps checksum verification", goEnv: map[string]string{"GOINSECURE": "github.com/oasdiff/oasdiff"}},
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
			installer.runGo = fakeGoInstall(t, installer.goos, fakeInstallBinary, &calls)
			installer.goEnv = func(_ context.Context, names ...string) (map[string]string, error) {
				if names[0] == "GOHOSTOS" {
					return map[string]string{"GOHOSTOS": OSLinux, "GOHOSTARCH": ArchAMD64}, nil
				}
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
		{name: "same binary name", list: "github.com/a/tool@v1.0.0 github.com/b/tool@v1.0.0", wantErr: "both install a binary named tool"},
		{name: "same binary name across a major version", list: "github.com/a/tool/v2@v2.0.0,github.com/a/tool@v1.0.0", wantErr: "both install a binary named tool"},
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
	installer.runGo = fakeGoInstall(t, installer.goos, fakeInstallBinary, &calls)

	refs, err := parseGoToolList("github.com/BurntSushi/toml/cmd/tomlv@v1.4.0, github.com/a/tool/v2@v2.1.0, github.com/c/gen@v1.0.0-RC1")
	require.NoError(t, err)

	dirs, err := installer.installGoToolRefs(t.Context(), refs)
	require.NoError(t, err)
	require.Len(t, dirs, 3)
	assert.Equal(t, filepath.Join(installer.cacheRoot, "gotools", "github.com", "!burnt!sushi", "toml", "cmd", "tomlv@v1.4.0"), dirs[0])
	assert.Equal(t, filepath.Join(installer.cacheRoot, "gotools", "github.com", "a", "tool", "v2@v2.1.0"), dirs[1])
	assert.Equal(t, filepath.Join(installer.cacheRoot, "gotools", "github.com", "c", "gen@v1.0.0-!r!c1"), dirs[2],
		"versions are escaped so v1.0.0-RC1 and v1.0.0-rc1 cannot collide")
	assert.FileExists(t, filepath.Join(dirs[1], "tool"), "a /v2 suffix is not the binary name")
	assert.Len(t, calls, 3)

	again, err := installer.installGoToolRefs(t.Context(), refs)
	require.NoError(t, err)
	assert.Equal(t, dirs, again)
	assert.Len(t, calls, 3, "installed tools are not installed again")
}

func TestParseGoBuildInfo(t *testing.T) {
	out := "/cache/gotools/x/tomlv: go1.27.4\n" +
		"\tpath\tgithub.com/BurntSushi/toml/cmd/tomlv\n" +
		"\tmod\tgithub.com/BurntSushi/toml\tv1.4.0\th1:abc=\n" +
		"\tdep\tgolang.org/x/text\tv0.1.0\th1:def=\n" +
		"\tbuild\t-buildmode=exe\n"
	mainPath, modPath, modVersion := parseGoBuildInfo(out)
	assert.Equal(t, "github.com/BurntSushi/toml/cmd/tomlv", mainPath)
	assert.Equal(t, "github.com/BurntSushi/toml", modPath)
	assert.Equal(t, "v1.4.0", modVersion)

	mainPath, modPath, modVersion = parseGoBuildInfo("not a go binary")
	assert.Empty(t, mainPath+modPath+modVersion)
}

func TestCheckGoToolBuildRequiresPackageInsideModule(t *testing.T) {
	installer, _ := newTestToolInstaller(t, nil)
	installer.goBuildInfo = func(context.Context, string) (string, error) {
		return "x: go1.27.4\n\tpath\tgithub.com/a/bcd\n\tmod\tgithub.com/a/b\tv1.0.0\th1:x=\n", nil
	}
	require.ErrorIs(t, installer.checkGoToolBuild(t.Context(), "x", "github.com/a/bcd", "v1.0.0"), errGoToolBuildMismatch,
		"github.com/a/bcd is not a package of module github.com/a/b")

	installer.goBuildInfo = func(context.Context, string) (string, error) {
		return "x: go1.27.4\n\tpath\tgithub.com/a/b/cmd/c\n\tmod\tgithub.com/a/b\tv1.0.0\th1:x=\n", nil
	}
	require.NoError(t, installer.checkGoToolBuild(t.Context(), "x", "github.com/a/b/cmd/c", "v1.0.0"))
}

func TestReadGoBuildInfoReadsRealBinaries(t *testing.T) {
	goBin, err := exec.LookPath(CmdGo)
	if err != nil {
		t.Skip("go is not on PATH")
	}
	out, err := readGoBuildInfo(t.Context(), goBin)
	require.NoError(t, err)
	mainPath, _, _ := parseGoBuildInfo(out)
	assert.Equal(t, "cmd/go", mainPath)

	notGo := filepath.Join(t.TempDir(), "not-go")
	require.NoError(t, os.WriteFile(notGo, []byte("plain text"), 0o600))
	_, err = readGoBuildInfo(t.Context(), notGo)
	require.Error(t, err)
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
