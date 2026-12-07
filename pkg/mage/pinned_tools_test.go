package mage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mrz1836/mage-x/pkg/utils"
)

// assetServer is an HTTPS release server for pinned binary tests. It serves
// configured bodies by path and counts requests.
type assetServer struct {
	server *httptest.Server
	mu     sync.Mutex
	bodies map[string][]byte
	hits   map[string]int
}

// newAssetServer starts a TLS server that is closed when the test ends.
func newAssetServer(t *testing.T) *assetServer {
	t.Helper()
	s := &assetServer{bodies: map[string][]byte{}, hits: map[string]int{}}
	s.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.hits[r.URL.Path]++
		body, ok := s.bodies[r.URL.Path]
		s.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, err := w.Write(body)
		assert.NoError(t, err)
	}))
	t.Cleanup(s.server.Close)
	return s
}

// set serves body at path.
func (s *assetServer) set(path string, body []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bodies[path] = body
}

// count returns how many requests path received.
func (s *assetServer) count(path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits[path]
}

// sha256Hex returns the lowercase hex sha256 of b.
func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// testPinnedSpec returns a spec for a fake tool served from baseURL whose
// default-version assets hash to content.
func testPinnedSpec(baseURL string, content []byte) PinnedBinary {
	sum := sha256Hex(content)
	return PinnedBinary{
		Name:           "toolx",
		DefaultVersion: "v1.2.3",
		URLTemplate:    baseURL + "/releases/{version}/{asset}",
		Assets: map[string]PinnedAsset{
			"linux/amd64":   {File: "toolx-linux-x64", SHA256: sum},
			"windows/amd64": {File: "toolx-windows-x64.exe", SHA256: sum},
		},
	}
}

// newTestToolInstaller returns an installer for linux/amd64 rooted in a temp
// dir, reading env from the given map and collecting log lines.
func newTestToolInstaller(t *testing.T, env map[string]string) (*toolInstaller, *[]string) {
	t.Helper()
	var logs []string
	installer := &toolInstaller{
		cacheRoot:  t.TempDir(),
		goos:       OSLinux,
		goarch:     ArchAMD64,
		getenv:     func(name string) string { return env[name] },
		retries:    0,
		retryDelay: time.Millisecond,
		runGo: func(context.Context, string, []string, ...string) error {
			t.Error("unexpected go command")
			return nil
		},
		goEnv: func(context.Context, ...string) (map[string]string, error) {
			return map[string]string{"GOSUMDB": "sum.golang.org", "GOHOSTOS": OSLinux, "GOHOSTARCH": ArchAMD64}, nil
		},
		goBuildInfo: fakeGoBuildInfo,
		now:         time.Now,
		infof:       func(format string, args ...any) { logs = append(logs, "info: "+fmt.Sprintf(format, args...)) },
		warnf:       func(format string, args ...any) { logs = append(logs, "warn: "+fmt.Sprintf(format, args...)) },
	}
	return installer, &logs
}

// dirEntries returns the names in dir.
func dirEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func TestSquawkBinarySpec(t *testing.T) {
	spec := SquawkBinary()

	require.NoError(t, spec.validate())
	assert.Equal(t, "squawk", spec.Name)
	assert.Equal(t, "v2.74.0", spec.DefaultVersion)
	assert.Equal(t, []string{"darwin/amd64", "darwin/arm64", "linux/amd64", "linux/arm64", "windows/amd64"}, spec.Platforms())
	assert.Equal(t, "MAGE_X_SQUAWK_VERSION", spec.VersionEnv())
	assert.Equal(t, "MAGE_X_SQUAWK_SHA256_LINUX_AMD64", spec.SHA256Env("linux", "amd64"))
	assert.Equal(t,
		"https://github.com/sbdchd/squawk/releases/download/v2.74.0/squawk-linux-x64",
		spec.assetURL(spec.DefaultVersion, spec.Assets["linux/amd64"].File))
}

func TestPinnedBinaryValidate(t *testing.T) {
	valid := func() PinnedBinary {
		return testPinnedSpec("https://example.com", []byte("x"))
	}

	tests := []struct {
		name   string
		mutate func(*PinnedBinary)
		want   string
	}{
		{name: "valid spec", mutate: func(*PinnedBinary) {}},
		{name: "empty name", mutate: func(p *PinnedBinary) { p.Name = "" }, want: "name"},
		{name: "uppercase name", mutate: func(p *PinnedBinary) { p.Name = "Tool" }, want: "name"},
		{name: "path in name", mutate: func(p *PinnedBinary) { p.Name = "../tool" }, want: "name"},
		{name: "default version without v", mutate: func(p *PinnedBinary) { p.DefaultVersion = "1.2.3" }, want: "default version"},
		{name: "latest default version", mutate: func(p *PinnedBinary) { p.DefaultVersion = "latest" }, want: "default version"},
		{
			name:   "template without version",
			mutate: func(p *PinnedBinary) { p.URLTemplate = "https://example.com/{asset}" },
			want:   "must contain {version} and {asset}",
		},
		{
			name:   "template without asset",
			mutate: func(p *PinnedBinary) { p.URLTemplate = "https://example.com/{version}" },
			want:   "must contain {version} and {asset}",
		},
		{
			name:   "plain http template",
			mutate: func(p *PinnedBinary) { p.URLTemplate = "http://example.com/{version}/{asset}" },
			want:   "https",
		},
		{name: "no assets", mutate: func(p *PinnedBinary) { p.Assets = nil }, want: "no assets"},
		{
			name:   "bad platform key",
			mutate: func(p *PinnedBinary) { p.Assets["linux"] = PinnedAsset{File: "a", SHA256: sha256Hex(nil)} },
			want:   "GOOS/GOARCH",
		},
		{
			name:   "asset with path separator",
			mutate: func(p *PinnedBinary) { p.Assets["linux/arm64"] = PinnedAsset{File: "../a", SHA256: sha256Hex(nil)} },
			want:   "plain file name",
		},
		{
			name: "uppercase sha256",
			mutate: func(p *PinnedBinary) {
				p.Assets["linux/arm64"] = PinnedAsset{File: "a", SHA256: strings.ToUpper(sha256Hex(nil))}
			},
			want: "64 lowercase hex",
		},
		{
			name:   "short sha256",
			mutate: func(p *PinnedBinary) { p.Assets["linux/arm64"] = PinnedAsset{File: "a", SHA256: "abc"} },
			want:   "64 lowercase hex",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := valid()
			tt.mutate(&spec)
			err := spec.validate()
			if tt.want == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, errToolSpecInvalid)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

func TestRequireHTTPSURL(t *testing.T) {
	tests := []struct {
		name    string
		url     string
		wantErr bool
	}{
		{name: "https with host", url: "https://github.com/a/b", wantErr: false},
		{name: "plain http", url: "http://github.com/a/b", wantErr: true},
		{name: "ftp", url: "ftp://github.com/a/b", wantErr: true},
		{name: "file", url: "file:///etc/passwd", wantErr: true},
		{name: "https without host", url: "https:///a/b", wantErr: true},
		{name: "relative", url: "/a/b", wantErr: true},
		{name: "unparseable", url: "https://[::1", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := requireHTTPSURL(tt.url)
			if tt.wantErr {
				require.ErrorIs(t, err, errToolURLInsecure)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestEnsurePinnedBinaryDownloadsOnceThenUsesCache(t *testing.T) {
	content := []byte("#!/bin/sh\necho toolx\n")
	srv := newAssetServer(t)
	srv.set("/releases/v1.2.3/toolx-linux-x64", content)
	spec := testPinnedSpec(srv.server.URL, content)

	installer, logs := newTestToolInstaller(t, nil)
	installer.httpClient = srv.server.Client()

	binPath, err := installer.ensurePinnedBinary(t.Context(), spec)
	require.NoError(t, err)

	assert.True(t, filepath.IsAbs(binPath))
	assert.Equal(t, filepath.Join(installer.cacheRoot, "tools", "toolx", "v1.2.3", "toolx"), binPath)
	got, err := os.ReadFile(binPath) //nolint:gosec // G304: path is inside the test's temp dir
	require.NoError(t, err)
	assert.Equal(t, content, got)
	if runtime.GOOS != OSWindows {
		info, statErr := os.Stat(binPath)
		require.NoError(t, statErr)
		assert.Equal(t, os.FileMode(0o755), info.Mode().Perm())
	}
	assert.Equal(t, 1, srv.count("/releases/v1.2.3/toolx-linux-x64"))
	assert.Contains(t, strings.Join(*logs, "\n"), "Downloading toolx v1.2.3 for linux/amd64")

	again, err := installer.ensurePinnedBinary(t.Context(), spec)
	require.NoError(t, err)
	assert.Equal(t, binPath, again)
	assert.Equal(t, 1, srv.count("/releases/v1.2.3/toolx-linux-x64"), "a verified cache must not be downloaded again")
	assert.Equal(t, []string{"toolx"}, dirEntries(t, filepath.Dir(binPath)), "no temp files are left behind")
}

func TestEnsurePinnedBinaryRedownloadsTamperedCache(t *testing.T) {
	content := []byte("genuine tool")
	srv := newAssetServer(t)
	srv.set("/releases/v1.2.3/toolx-linux-x64", content)
	spec := testPinnedSpec(srv.server.URL, content)

	installer, logs := newTestToolInstaller(t, nil)
	installer.httpClient = srv.server.Client()

	binPath, err := installer.ensurePinnedBinary(t.Context(), spec)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(binPath, []byte("tampered"), 0o600))

	again, err := installer.ensurePinnedBinary(t.Context(), spec)
	require.NoError(t, err)
	assert.Equal(t, binPath, again)

	got, err := os.ReadFile(binPath) //nolint:gosec // G304: path is inside the test's temp dir
	require.NoError(t, err)
	assert.Equal(t, content, got, "the tampered copy is replaced by a verified download")
	assert.Equal(t, 2, srv.count("/releases/v1.2.3/toolx-linux-x64"))
	assert.Contains(t, strings.Join(*logs, "\n"), "does not match its sha256 pin")
}

func TestEnsurePinnedBinaryRejectsDownloadThatDoesNotMatchPin(t *testing.T) {
	srv := newAssetServer(t)
	srv.set("/releases/v1.2.3/toolx-linux-x64", []byte("malicious"))
	spec := testPinnedSpec(srv.server.URL, []byte("genuine"))

	installer, _ := newTestToolInstaller(t, nil)
	installer.httpClient = srv.server.Client()

	_, err := installer.ensurePinnedBinary(t.Context(), spec)
	require.Error(t, err)
	require.ErrorIs(t, err, utils.ErrChecksumMismatch)

	dir := filepath.Join(installer.cacheRoot, "tools", "toolx", "v1.2.3")
	assert.NoFileExists(t, filepath.Join(dir, "toolx"))
	assert.Empty(t, dirEntries(t, dir), "the rejected download and its temp file are removed")
}

func TestEnsurePinnedBinaryFailsWhenRedownloadStillMismatches(t *testing.T) {
	content := []byte("genuine")
	srv := newAssetServer(t)
	srv.set("/releases/v1.2.3/toolx-linux-x64", content)
	spec := testPinnedSpec(srv.server.URL, content)

	installer, _ := newTestToolInstaller(t, nil)
	installer.httpClient = srv.server.Client()

	binPath, err := installer.ensurePinnedBinary(t.Context(), spec)
	require.NoError(t, err)

	// The cached copy is tampered with and the server now serves other bytes.
	require.NoError(t, os.WriteFile(binPath, []byte("tampered"), 0o600))
	srv.set("/releases/v1.2.3/toolx-linux-x64", []byte("also wrong"))

	_, err = installer.ensurePinnedBinary(t.Context(), spec)
	require.ErrorIs(t, err, utils.ErrChecksumMismatch)
	assert.NoFileExists(t, binPath)
	assert.Equal(t, 2, srv.count("/releases/v1.2.3/toolx-linux-x64"), "it re-downloads exactly once")
}

func TestEnsurePinnedBinaryVersionOverride(t *testing.T) {
	defaultContent := []byte("v1.2.3 build")
	newContent := []byte("v1.3.0 build")
	srv := newAssetServer(t)
	srv.set("/releases/v1.2.3/toolx-linux-x64", defaultContent)
	srv.set("/releases/v1.3.0/toolx-linux-x64", newContent)
	spec := testPinnedSpec(srv.server.URL, defaultContent)

	t.Run("an overridden version without a sha256 names the variable to set", func(t *testing.T) {
		installer, _ := newTestToolInstaller(t, map[string]string{"MAGE_X_TOOLX_VERSION": "v1.3.0"})
		installer.httpClient = srv.server.Client()

		_, err := installer.ensurePinnedBinary(t.Context(), spec)
		require.ErrorIs(t, err, errToolPinMissing)
		assert.Contains(t, err.Error(), "set MAGE_X_TOOLX_SHA256_LINUX_AMD64")
		assert.Equal(t, 0, srv.count("/releases/v1.3.0/toolx-linux-x64"))
	})

	t.Run("an overridden version with its sha256 installs side by side", func(t *testing.T) {
		installer, _ := newTestToolInstaller(t, map[string]string{
			"MAGE_X_TOOLX_VERSION":            "v1.3.0",
			"MAGE_X_TOOLX_SHA256_LINUX_AMD64": "  " + strings.ToUpper(sha256Hex(newContent)) + " ",
		})
		installer.httpClient = srv.server.Client()

		binPath, err := installer.ensurePinnedBinary(t.Context(), spec)
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(installer.cacheRoot, "tools", "toolx", "v1.3.0", "toolx"), binPath)
		got, err := os.ReadFile(binPath) //nolint:gosec // G304: path is inside the test's temp dir
		require.NoError(t, err)
		assert.Equal(t, newContent, got)
	})

	t.Run("a sha256 override applies to the default version too", func(t *testing.T) {
		installer, _ := newTestToolInstaller(t, map[string]string{
			"MAGE_X_TOOLX_SHA256_LINUX_AMD64": sha256Hex([]byte("something else")),
		})
		installer.httpClient = srv.server.Client()

		_, err := installer.ensurePinnedBinary(t.Context(), spec)
		require.ErrorIs(t, err, utils.ErrChecksumMismatch)
	})
}

func TestEnsurePinnedBinaryRejectsInvalidVersions(t *testing.T) {
	versions := []string{
		"latest", "1.2.3", "v1.2", "v1", "v1.2.3-rc.1", "v1.2.3+meta", "^v1.2.3", "~v1.2.3",
		">=v1.2.3", "v1.x", "v01.2.3", "v1.2.3,v1.2.4", "V1.2.3",
	}
	spec := testPinnedSpec("https://example.com", []byte("x"))

	for _, version := range versions {
		t.Run(version, func(t *testing.T) {
			installer, _ := newTestToolInstaller(t, map[string]string{"MAGE_X_TOOLX_VERSION": version})
			_, err := installer.ensurePinnedBinary(t.Context(), spec)
			require.ErrorIs(t, err, errToolVersionInvalid)
			assert.Contains(t, err.Error(), "MAGE_X_TOOLX_VERSION")
		})
	}
}

func TestEnsurePinnedBinaryRejectsInvalidSHA256Override(t *testing.T) {
	sums := map[string]string{
		"too short":     "abc",
		"63 characters": strings.Repeat("a", 63),
		"65 characters": strings.Repeat("a", 65),
		"not hex":       strings.Repeat("g", 64),
	}
	spec := testPinnedSpec("https://example.com", []byte("x"))

	for name, sum := range sums {
		t.Run(name, func(t *testing.T) {
			installer, _ := newTestToolInstaller(t, map[string]string{"MAGE_X_TOOLX_SHA256_LINUX_AMD64": sum})
			_, err := installer.ensurePinnedBinary(t.Context(), spec)
			require.ErrorIs(t, err, errToolChecksumInvalid)
			assert.Contains(t, err.Error(), "MAGE_X_TOOLX_SHA256_LINUX_AMD64")
		})
	}
}

func TestEnsurePinnedBinaryUnsupportedPlatform(t *testing.T) {
	spec := testPinnedSpec("https://example.com", []byte("x"))
	installer, _ := newTestToolInstaller(t, nil)
	installer.goos, installer.goarch = "plan9", ArchARM64

	_, err := installer.ensurePinnedBinary(t.Context(), spec)
	require.ErrorIs(t, err, ErrUnsupportedToolPlatform)
	assert.Contains(t, err.Error(), "plan9/arm64")
	assert.Contains(t, err.Error(), "linux/amd64, windows/amd64")
}

func TestEnsurePinnedBinaryWindowsExecutableName(t *testing.T) {
	content := []byte("MZ windows build")
	srv := newAssetServer(t)
	srv.set("/releases/v1.2.3/toolx-windows-x64.exe", content)
	spec := testPinnedSpec(srv.server.URL, content)

	installer, _ := newTestToolInstaller(t, nil)
	installer.goos = OSWindows
	installer.httpClient = srv.server.Client()

	binPath, err := installer.ensurePinnedBinary(t.Context(), spec)
	require.NoError(t, err)
	assert.Equal(t, "toolx.exe", filepath.Base(binPath))
}

func TestEnsurePinnedBinaryRestoresExecutableBit(t *testing.T) {
	if runtime.GOOS == OSWindows {
		t.Skip("file modes do not carry the executable bit on Windows")
	}
	content := []byte("tool")
	srv := newAssetServer(t)
	srv.set("/releases/v1.2.3/toolx-linux-x64", content)
	spec := testPinnedSpec(srv.server.URL, content)

	installer, _ := newTestToolInstaller(t, nil)
	installer.httpClient = srv.server.Client()

	binPath, err := installer.ensurePinnedBinary(t.Context(), spec)
	require.NoError(t, err)
	require.NoError(t, os.Chmod(binPath, 0o600))

	_, err = installer.ensurePinnedBinary(t.Context(), spec)
	require.NoError(t, err)
	info, err := os.Stat(binPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), info.Mode().Perm())
	assert.Equal(t, 1, srv.count("/releases/v1.2.3/toolx-linux-x64"))
}

func TestEnsurePinnedBinaryReplacesNonRegularCacheEntries(t *testing.T) {
	content := []byte("tool")
	srv := newAssetServer(t)
	srv.set("/releases/v1.2.3/toolx-linux-x64", content)
	spec := testPinnedSpec(srv.server.URL, content)

	setups := map[string]func(t *testing.T, binPath string){
		"a directory": func(t *testing.T, binPath string) {
			require.NoError(t, os.MkdirAll(filepath.Join(binPath, "nested"), 0o750))
		},
		"a symlink": func(t *testing.T, binPath string) {
			if runtime.GOOS == OSWindows {
				t.Skip("symlinks need extra privileges on Windows")
			}
			target := filepath.Join(t.TempDir(), "elsewhere")
			require.NoError(t, os.WriteFile(target, content, 0o600))
			require.NoError(t, os.MkdirAll(filepath.Dir(binPath), 0o750))
			require.NoError(t, os.Symlink(target, binPath))
		},
	}
	for name, setup := range setups {
		t.Run(name, func(t *testing.T) {
			installer, logs := newTestToolInstaller(t, nil)
			installer.httpClient = srv.server.Client()
			binPath := filepath.Join(installer.cacheRoot, "tools", "toolx", "v1.2.3", "toolx")
			setup(t, binPath)

			got, err := installer.ensurePinnedBinary(t.Context(), spec)
			require.NoError(t, err)
			assert.Equal(t, binPath, got)
			info, err := os.Lstat(binPath)
			require.NoError(t, err)
			assert.True(t, info.Mode().IsRegular(), "the entry is replaced by a downloaded file")
			assert.Contains(t, strings.Join(*logs, "\n"), "is not a regular file")
		})
	}
}

func TestEnsurePinnedBinaryRemovesStaleTempFiles(t *testing.T) {
	content := []byte("tool")
	srv := newAssetServer(t)
	srv.set("/releases/v1.2.3/toolx-linux-x64", content)
	spec := testPinnedSpec(srv.server.URL, content)

	installer, _ := newTestToolInstaller(t, nil)
	installer.httpClient = srv.server.Client()
	dir := filepath.Join(installer.cacheRoot, "tools", "toolx", "v1.2.3")
	require.NoError(t, os.MkdirAll(dir, 0o750))
	stale := filepath.Join(dir, ".toolx.download-111")
	recent := filepath.Join(dir, ".toolx.download-222")
	unrelated := filepath.Join(dir, "notes.txt")
	for _, file := range []string{stale, recent, unrelated} {
		require.NoError(t, os.WriteFile(file, []byte("partial"), 0o600))
	}
	old := time.Now().Add(-2 * time.Hour)
	require.NoError(t, os.Chtimes(stale, old, old))

	_, err := installer.ensurePinnedBinary(t.Context(), spec)
	require.NoError(t, err)
	assert.NoFileExists(t, stale, "a leftover from an interrupted download is removed")
	assert.FileExists(t, recent, "a recent temp file may belong to a concurrent download")
	assert.FileExists(t, unrelated)
}

func TestEnsurePinnedBinaryRejectsInsecureRedirect(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:1/asset", http.StatusFound)
	}))
	t.Cleanup(server.Close)
	spec := testPinnedSpec(server.URL, []byte("tool"))

	client := server.Client()
	client.CheckRedirect = rejectInsecureRedirect
	installer, _ := newTestToolInstaller(t, nil)
	installer.httpClient = client

	_, err := installer.ensurePinnedBinary(t.Context(), spec)
	require.ErrorIs(t, err, errToolURLInsecure)
}

func TestRejectInsecureRedirect(t *testing.T) {
	request := func(rawURL string) *http.Request {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, rawURL, nil)
		require.NoError(t, err)
		return req
	}
	via := []*http.Request{request("https://github.com/a")}

	require.NoError(t, rejectInsecureRedirect(request("https://objects.example.com/a"), via))
	require.ErrorIs(t, rejectInsecureRedirect(request("http://objects.example.com/a"), via), errToolURLInsecure)

	many := make([]*http.Request, maxToolRedirects)
	for i := range many {
		many[i] = request("https://github.com/a")
	}
	require.ErrorIs(t, rejectInsecureRedirect(request("https://objects.example.com/a"), many), errToolTooManyRedirects)
}

func TestEnsurePinnedBinaryHonorsCanceledContext(t *testing.T) {
	content := []byte("tool")
	srv := newAssetServer(t)
	srv.set("/releases/v1.2.3/toolx-linux-x64", content)
	spec := testPinnedSpec(srv.server.URL, content)

	installer, _ := newTestToolInstaller(t, nil)
	installer.httpClient = srv.server.Client()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := installer.ensurePinnedBinary(ctx, spec)
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 0, srv.count("/releases/v1.2.3/toolx-linux-x64"))
}

func TestEnsurePinnedBinaryValidatesSettingsBeforeDownloading(t *testing.T) {
	spec := SquawkBinary()
	platform := runtime.GOOS + "/" + runtime.GOARCH
	t.Setenv(spec.SHA256Env(runtime.GOOS, runtime.GOARCH), "")

	t.Run("an invalid spec", func(t *testing.T) {
		t.Setenv(spec.VersionEnv(), "")
		_, err := EnsurePinnedBinary(t.Context(), PinnedBinary{})
		require.ErrorIs(t, err, errToolSpecInvalid)
	})

	t.Run("latest is rejected", func(t *testing.T) {
		t.Setenv(spec.VersionEnv(), "latest")
		_, err := EnsurePinnedBinary(t.Context(), spec)
		if _, supported := spec.Assets[platform]; !supported {
			require.ErrorIs(t, err, ErrUnsupportedToolPlatform)
			return
		}
		require.ErrorIs(t, err, errToolVersionInvalid)
	})

	t.Run("a new version needs its sha256", func(t *testing.T) {
		t.Setenv(spec.VersionEnv(), "v2.75.0")
		_, err := EnsurePinnedBinary(t.Context(), spec)
		if _, supported := spec.Assets[platform]; !supported {
			require.ErrorIs(t, err, ErrUnsupportedToolPlatform)
			return
		}
		require.ErrorIs(t, err, errToolPinMissing)
		assert.Contains(t, err.Error(), spec.SHA256Env(runtime.GOOS, runtime.GOARCH))
	})
}

func TestNewToolInstallerUsesUserCacheDir(t *testing.T) {
	userCache, err := os.UserCacheDir()
	if err != nil {
		t.Skipf("no user cache dir: %v", err)
	}

	installer, err := newToolInstaller()
	require.NoError(t, err)

	want, err := filepath.Abs(filepath.Join(userCache, "magex"))
	require.NoError(t, err)
	assert.Equal(t, want, installer.cacheRoot)
	assert.Equal(t, runtime.GOOS, installer.goos)
	assert.Equal(t, runtime.GOARCH, installer.goarch)
	require.NotNil(t, installer.httpClient)
}

func TestNewToolDownloadClientHasNoWholeRequestTimeout(t *testing.T) {
	client := newToolDownloadClient()

	assert.Zero(t, client.Timeout, "each attempt is bounded by its context, not a whole-request timeout")
	transport, ok := client.Transport.(*http.Transport)
	require.True(t, ok)
	assert.NotNil(t, transport.Proxy, "proxy settings are honored")
	assert.NotSame(t, http.DefaultTransport, transport, "the shared default transport is not modified")
	assert.NotNil(t, client.CheckRedirect, "redirects must stay on https")
}

func TestToolEnvName(t *testing.T) {
	assert.Equal(t, "MAGE_X_SQUAWK_VERSION", toolEnvName("squawk", "VERSION"))
	assert.Equal(t, "MAGE_X_GOLANGCI_LINT_VERSION", toolEnvName("golangci-lint", "VERSION"))
	assert.Equal(t, "MAGE_X_TOOLX_SHA256_DARWIN_ARM64", testPinnedSpec("https://x", nil).SHA256Env("darwin", "arm64"))
}

func TestFileSHA256(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	require.NoError(t, os.WriteFile(path, []byte("abc"), 0o600))

	sum, err := fileSHA256(path)
	require.NoError(t, err)
	assert.Equal(t, "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad", sum)

	_, err = fileSHA256(filepath.Join(t.TempDir(), "missing"))
	require.Error(t, err)

	require.ErrorIs(t, verifyFileSHA256(path, strings.Repeat("0", 64)), errToolChecksumMismatch)
	require.NoError(t, verifyFileSHA256(path, sum))
}
