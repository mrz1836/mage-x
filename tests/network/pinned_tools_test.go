//go:build integration
// +build integration

// Package network holds opt-in tests that reach the internet. Every other test
// package blocks external network access in TestMain to stay hermetic, so tests
// that must download real artifacts live here, behind both the integration
// build tag and the MAGE_X_NETWORK_TESTS=true opt-in.
package network

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mrz1836/mage-x/pkg/mage"
)

// envNetworkTests opts in to tests that download real tools. Auto-discovered
// build tags run the integration tag in every `magex test:*` locally and in CI,
// so the tag alone must not send a test run to the internet.
const envNetworkTests = "MAGE_X_NETWORK_TESTS"

// requireNetworkTests skips the test unless network tests are enabled.
func requireNetworkTests(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping network test in short mode")
	}
	if os.Getenv(envNetworkTests) != "true" {
		t.Skipf("set %s=true to run tests that download real tools", envNetworkTests)
	}
}

// runTool runs bin with args and returns its combined output.
func runTool(t *testing.T, bin string, args ...string) string {
	t.Helper()
	//nolint:gosec // G204: bin is the verified absolute path the installer returned
	out, err := exec.CommandContext(t.Context(), bin, args...).CombinedOutput()
	require.NoErrorf(t, err, "%s %s: %s", bin, strings.Join(args, " "), out)
	return strings.TrimSpace(string(out))
}

// isolateUserCacheDir points os.UserCacheDir at a fresh directory on every
// platform, so the test exercises a real download instead of a warm cache.
func isolateUserCacheDir(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)                                    // darwin, and linux without XDG_CACHE_HOME
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache")) // linux
	t.Setenv("LocalAppData", filepath.Join(home, "AppData"))  // windows
	cacheDir, err := os.UserCacheDir()
	require.NoError(t, err)
	return cacheDir
}

// TestPinnedSquawkDownloadsVerifiesAndRuns downloads the real squawk release
// for this platform into an empty cache, checks it against the compiled pin,
// runs it, and confirms a tampered cache is replaced by a verified download.
func TestPinnedSquawkDownloadsVerifiesAndRuns(t *testing.T) {
	requireNetworkTests(t)

	spec := mage.SquawkBinary()
	platform := runtime.GOOS + "/" + runtime.GOARCH
	if _, ok := spec.Assets[platform]; !ok {
		t.Skipf("squawk publishes no asset for %s", platform)
	}
	t.Setenv(spec.VersionEnv(), "")
	t.Setenv(spec.SHA256Env(runtime.GOOS, runtime.GOARCH), "")
	cacheDir := isolateUserCacheDir(t)

	bin, err := mage.EnsurePinnedBinary(t.Context(), spec)
	require.NoError(t, err)
	binary := "squawk"
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	assert.Equal(t, filepath.Join(cacheDir, "magex", "tools", "squawk", spec.DefaultVersion, binary), bin)
	assert.Contains(t, runTool(t, bin, "--version"), strings.TrimPrefix(spec.DefaultVersion, "v"))

	again, err := mage.EnsurePinnedBinary(t.Context(), spec)
	require.NoError(t, err)
	assert.Equal(t, bin, again)

	require.NoError(t, os.WriteFile(bin, []byte("tampered"), 0o600))
	restored, err := mage.EnsurePinnedBinary(t.Context(), spec)
	require.NoError(t, err)
	assert.Equal(t, bin, restored)
	assert.Contains(t, runTool(t, restored, "--version"), strings.TrimPrefix(spec.DefaultVersion, "v"))
}

// goEnvValue returns `go env name`.
func goEnvValue(t *testing.T, name string) string {
	t.Helper()
	//nolint:gosec // G204: the test chooses every argument
	out, err := exec.CommandContext(t.Context(), "go", "env", name).Output()
	require.NoError(t, err)
	return strings.TrimSpace(string(out))
}

// TestPinnedOasdiffInstallsWithGoInstall installs the pinned oasdiff with
// `go install` and runs it.
func TestPinnedOasdiffInstallsWithGoInstall(t *testing.T) {
	requireNetworkTests(t)

	spec := mage.OasdiffTool()
	t.Setenv(spec.VersionEnv(), "")

	t.Run("a fresh cache installs a host binary while the job cross-compiles with cgo", func(t *testing.T) {
		// Keep the real module and build caches (the module cache is read-only
		// and would break temp dir cleanup) while the tool cache starts empty.
		for _, name := range []string{"GOMODCACHE", "GOCACHE", "GOPATH"} {
			t.Setenv(name, goEnvValue(t, name))
		}
		cacheDir := isolateUserCacheDir(t)
		foreignOS, foreignArch := "linux", "arm64"
		if runtime.GOOS == "linux" {
			foreignOS = "windows"
		}
		if runtime.GOARCH == "arm64" {
			foreignArch = "amd64"
		}
		t.Setenv("GOOS", foreignOS)
		t.Setenv("GOARCH", foreignArch)
		// A cgo cross-compiling job also points CC at a cross compiler and may
		// set GOFLAGS that go install rejects for module@version installs.
		t.Setenv("CC", filepath.Join(t.TempDir(), "aarch64-linux-gnu-gcc"))
		t.Setenv("CGO_ENABLED", "1")
		t.Setenv("GOFLAGS", "-mod=vendor")

		bin, err := mage.EnsureGoTool(t.Context(), spec)
		require.NoError(t, err)
		assert.True(t, strings.HasPrefix(bin, filepath.Join(cacheDir, "magex", "gotools")+string(filepath.Separator)), bin)
		assert.Contains(t, runTool(t, bin, "--help"), "breaking", "the binary runs on this machine")

		again, err := mage.EnsureGoTool(t.Context(), spec)
		require.NoError(t, err)
		assert.Equal(t, bin, again)
	})

	t.Run("the user tool cache serves the verified binary", func(t *testing.T) {
		bin, err := mage.EnsureGoTool(t.Context(), spec)
		require.NoError(t, err)
		assert.True(t, filepath.IsAbs(bin))
		assert.Contains(t, filepath.ToSlash(bin), "/magex/gotools/github.com/oasdiff/oasdiff@"+spec.DefaultVersion+"/")
		assert.Contains(t, runTool(t, bin, "--help"), "breaking")
	})
}
