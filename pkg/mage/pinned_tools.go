package mage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/mrz1836/mage-x/pkg/common/fileops"
	"github.com/mrz1836/mage-x/pkg/utils"
)

// Pinned tool versions. Every tool pin magex ships lives in this file so a bump
// touches one place: the version constant here and, for prebuilt binaries, the
// per-platform sha256 digests in the matching spec function below. The digests
// are only valid for these exact versions.
const (
	squawkDefaultVersion  = "v2.74.0"
	oasdiffDefaultVersion = "v1.42.0"
	vacuumDefaultVersion  = "v0.43.0"
)

// PinnedVersionPlaceholder and PinnedAssetPlaceholder are the placeholders a
// PinnedBinary URLTemplate must contain. They are replaced with the resolved
// version and the platform's asset file name.
const (
	PinnedVersionPlaceholder = "{version}"
	PinnedAssetPlaceholder   = "{asset}"
)

const (
	// toolCacheAppDir is the directory under os.UserCacheDir that holds every
	// tool magex installs. CI workflows cache it between runs.
	toolCacheAppDir = "magex"

	// pinnedToolsDir holds prebuilt binaries as tools/<name>/<version>/<binary>.
	pinnedToolsDir = "tools"

	// goToolsDir holds go-installed tools as gotools/<escaped package>@<version>/<binary>.
	goToolsDir = "gotools"

	// pinnedDownloadTimeout bounds a single download attempt of a release asset.
	pinnedDownloadTimeout = 5 * time.Minute

	// windowsExecutableSuffix is appended to binary names on Windows.
	windowsExecutableSuffix = ".exe"

	// maxToolRedirects matches the http.Client default redirect limit.
	maxToolRedirects = 10

	// staleTempAge is how old a leftover temporary download or install must be
	// before it is removed; younger ones may belong to a concurrent run.
	staleTempAge = time.Hour
)

// ErrUnsupportedToolPlatform is returned when a pinned tool publishes no release
// asset for the current GOOS/GOARCH. Callers can test for it with errors.Is to
// skip a check with a notice instead of failing.
var ErrUnsupportedToolPlatform = errors.New("tool has no release asset for this platform")

// Static errors for pinned tool installation.
var (
	errToolSpecInvalid      = errors.New("invalid tool spec")
	errToolVersionInvalid   = errors.New("invalid tool version")
	errToolPinMissing       = errors.New("no sha256 pin for tool version")
	errToolChecksumInvalid  = errors.New("invalid sha256 pin")
	errToolURLInsecure      = errors.New("tool download URL must use https")
	errToolTooManyRedirects = errors.New("too many redirects downloading tool")
	errToolChecksumMismatch = errors.New("tool binary does not match its sha256 pin")
)

var (
	// strictSemverPattern matches vMAJOR.MINOR.PATCH with no prerelease or
	// build suffix and no leading zeros.
	strictSemverPattern = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

	// sha256HexPattern matches a lowercase hex sha256 digest.
	sha256HexPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

	// toolNamePattern restricts tool names to characters that are safe in a
	// path element and map cleanly onto an environment variable name.
	toolNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

	// fileNamePattern restricts asset and binary names to a single, safe path element.
	fileNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)

	// platformKeyPattern matches the "GOOS/GOARCH" keys of PinnedBinary.Assets.
	platformKeyPattern = regexp.MustCompile(`^[a-z0-9]+/[a-z0-9]+$`)
)

// PinnedAsset is one platform's release asset of a PinnedBinary.
type PinnedAsset struct {
	// File is the release asset file name substituted for {asset} in the URL
	// template. The asset must be the executable itself: archives are not
	// unpacked.
	File string

	// SHA256 is the lowercase hex sha256 digest of File at the spec's
	// DefaultVersion. It is never used for any other version.
	SHA256 string
}

// PinnedBinary describes a prebuilt release binary that magex downloads over
// HTTPS, verifies against a sha256 pin, and caches per version.
//
// The version comes from MAGE_X_<NAME>_VERSION (see VersionEnv) and defaults to
// DefaultVersion. The sha256 comes from MAGE_X_<NAME>_SHA256_<OS>_<ARCH> (see
// SHA256Env) and defaults to the compiled pin in Assets, which is only valid
// for DefaultVersion.
type PinnedBinary struct {
	// Name is the tool name (lowercase letters, digits, and dashes). It names
	// the cache directory and the installed binary, and forms the env var names.
	Name string

	// DefaultVersion is the pinned release, in strict vMAJOR.MINOR.PATCH form.
	DefaultVersion string

	// URLTemplate is the HTTPS download URL with the {version} and {asset}
	// placeholders, e.g. https://github.com/o/r/releases/download/{version}/{asset}.
	URLTemplate string

	// Assets maps "GOOS/GOARCH" (e.g. "linux/amd64") to that platform's asset.
	Assets map[string]PinnedAsset
}

// VersionEnv returns the environment variable that overrides the version,
// e.g. MAGE_X_SQUAWK_VERSION.
func (p PinnedBinary) VersionEnv() string {
	return toolEnvName(p.Name, "VERSION")
}

// SHA256Env returns the environment variable that supplies the sha256 of the
// asset for goos/goarch, e.g. MAGE_X_SQUAWK_SHA256_LINUX_AMD64.
func (p PinnedBinary) SHA256Env(goos, goarch string) string {
	return toolEnvName(p.Name, "SHA256_"+strings.ToUpper(goos)+"_"+strings.ToUpper(goarch))
}

// Platforms returns the sorted "GOOS/GOARCH" keys the spec publishes assets for.
func (p PinnedBinary) Platforms() []string {
	platforms := make([]string, 0, len(p.Assets))
	for platform := range p.Assets {
		platforms = append(platforms, platform)
	}
	sort.Strings(platforms)
	return platforms
}

// validate reports whether the spec is complete and safe to use.
func (p PinnedBinary) validate() error {
	if !toolNamePattern.MatchString(p.Name) {
		return fmt.Errorf("%w: name %q must be lowercase letters, digits, and dashes", errToolSpecInvalid, p.Name)
	}
	if !strictSemverPattern.MatchString(p.DefaultVersion) {
		return fmt.Errorf("%w: %s default version %q is not vMAJOR.MINOR.PATCH", errToolSpecInvalid, p.Name, p.DefaultVersion)
	}
	if !strings.Contains(p.URLTemplate, PinnedVersionPlaceholder) || !strings.Contains(p.URLTemplate, PinnedAssetPlaceholder) {
		return fmt.Errorf("%w: %s URL template must contain %s and %s", errToolSpecInvalid, p.Name,
			PinnedVersionPlaceholder, PinnedAssetPlaceholder)
	}
	if err := requireHTTPSURL(p.assetURL(p.DefaultVersion, "asset")); err != nil {
		return fmt.Errorf("%w: %s: %w", errToolSpecInvalid, p.Name, err)
	}
	if len(p.Assets) == 0 {
		return fmt.Errorf("%w: %s has no assets", errToolSpecInvalid, p.Name)
	}
	for platform, asset := range p.Assets {
		if !platformKeyPattern.MatchString(platform) {
			return fmt.Errorf("%w: %s platform key %q is not GOOS/GOARCH", errToolSpecInvalid, p.Name, platform)
		}
		if !fileNamePattern.MatchString(asset.File) {
			return fmt.Errorf("%w: %s asset %q for %s is not a plain file name", errToolSpecInvalid, p.Name, asset.File, platform)
		}
		if !sha256HexPattern.MatchString(asset.SHA256) {
			return fmt.Errorf("%w: %s sha256 for %s must be 64 lowercase hex characters", errToolSpecInvalid, p.Name, platform)
		}
	}
	return nil
}

// assetURL expands the URL template for version and asset file name.
func (p PinnedBinary) assetURL(version, asset string) string {
	return strings.NewReplacer(
		PinnedVersionPlaceholder, url.PathEscape(version),
		PinnedAssetPlaceholder, url.PathEscape(asset),
	).Replace(p.URLTemplate)
}

// GoTool describes a Go command that magex installs with `go install` at an
// exact version into a version-specific directory of its tool cache.
//
// The version comes from MAGE_X_<NAME>_VERSION (see VersionEnv) and defaults to
// DefaultVersion. Integrity comes from the Go checksum database, which
// `go install` consults for every module it downloads.
type GoTool struct {
	// Name is the tool name (lowercase letters, digits, and dashes). It forms
	// the env var name.
	Name string

	// Package is the import path passed to `go install`: the module root or a
	// command package inside the module, e.g. github.com/oasdiff/oasdiff.
	Package string

	// Binary is the executable name `go install` produces, without ".exe".
	Binary string

	// DefaultVersion is the pinned module version, in strict vMAJOR.MINOR.PATCH form.
	DefaultVersion string
}

// VersionEnv returns the environment variable that overrides the version,
// e.g. MAGE_X_OASDIFF_VERSION.
func (g GoTool) VersionEnv() string {
	return toolEnvName(g.Name, "VERSION")
}

// validate reports whether the spec is complete and safe to use.
func (g GoTool) validate() error {
	if !toolNamePattern.MatchString(g.Name) {
		return fmt.Errorf("%w: name %q must be lowercase letters, digits, and dashes", errToolSpecInvalid, g.Name)
	}
	if err := validateGoPackagePath(g.Package); err != nil {
		return fmt.Errorf("%w: %s: %w", errToolSpecInvalid, g.Name, err)
	}
	if !fileNamePattern.MatchString(g.Binary) {
		return fmt.Errorf("%w: %s binary %q is not a plain file name", errToolSpecInvalid, g.Name, g.Binary)
	}
	if !strictSemverPattern.MatchString(g.DefaultVersion) {
		return fmt.Errorf("%w: %s default version %q is not vMAJOR.MINOR.PATCH", errToolSpecInvalid, g.Name, g.DefaultVersion)
	}
	return nil
}

// SquawkBinary returns the pinned spec for squawk, the PostgreSQL migration
// linter (https://github.com/sbdchd/squawk). The digests are GitHub's release
// asset digests for squawkDefaultVersion.
func SquawkBinary() PinnedBinary {
	return PinnedBinary{
		Name:           "squawk",
		DefaultVersion: squawkDefaultVersion,
		URLTemplate:    "https://github.com/sbdchd/squawk/releases/download/{version}/{asset}",
		Assets: map[string]PinnedAsset{
			"linux/amd64": {
				File:   "squawk-linux-x64",
				SHA256: "62e2df12169cfdc77bb5f151261cdce419db9b72c49816d6fbcc421314bf1083",
			},
			"linux/arm64": {
				File:   "squawk-linux-arm64",
				SHA256: "89aacf30e03ab578b4c750a111fbfc9eb9077ea5a485b22cc5d8f8be03aa815d",
			},
			"darwin/amd64": {
				File:   "squawk-darwin-x64",
				SHA256: "3f296928f6e33b1c0384fa5e34600b6e35f3f571d336b15e040dd50305d15fd7",
			},
			"darwin/arm64": {
				File:   "squawk-darwin-arm64",
				SHA256: "026890261715b55cd5bbc591ce763b485d72fff5252a5bf2bd035b9f8ea54f09",
			},
			"windows/amd64": {
				File:   "squawk-windows-x64.exe",
				SHA256: "70af7e77b585c5bceff9aa3d96725779f78f3c85345087134bba5d7201e3bb1b",
			},
		},
	}
}

// OasdiffTool returns the pinned spec for oasdiff, the OpenAPI diff and
// breaking-change checker (https://github.com/oasdiff/oasdiff).
func OasdiffTool() GoTool {
	return GoTool{
		Name:           "oasdiff",
		Package:        "github.com/oasdiff/oasdiff",
		Binary:         "oasdiff",
		DefaultVersion: oasdiffDefaultVersion,
	}
}

// VacuumTool returns the pinned spec for vacuum, the OpenAPI linter
// (https://github.com/daveshanley/vacuum).
func VacuumTool() GoTool {
	return GoTool{
		Name:           "vacuum",
		Package:        "github.com/daveshanley/vacuum",
		Binary:         "vacuum",
		DefaultVersion: vacuumDefaultVersion,
	}
}

// toolInstaller carries the side-effecting dependencies of the tool installers.
// EnsurePinnedBinary, EnsureGoTool, and InstallGoToolList build one with
// newToolInstaller; tests construct it directly with fakes, so the installers
// need no package-level state.
type toolInstaller struct {
	// cacheRoot is the absolute directory holding tools/ and gotools/.
	cacheRoot string
	goos      string
	goarch    string
	getenv    func(string) string

	// httpClient downloads release assets; nil selects the shared utils client.
	// Its idle connections are closed after each download.
	httpClient *http.Client
	retries    int
	retryDelay time.Duration

	// runGo runs the go command in dir with env appended to the environment.
	runGo func(ctx context.Context, dir string, env []string, args ...string) error

	// goEnv returns the effective values of the named go environment variables.
	goEnv func(ctx context.Context, names ...string) (map[string]string, error)

	// goBuildInfo returns `go version -m` output for a binary.
	goBuildInfo func(ctx context.Context, bin string) (string, error)

	// now returns the current time; stale temporary files are judged by it.
	now func() time.Time

	infof func(format string, args ...any)
	warnf func(format string, args ...any)
}

// newToolInstaller returns an installer rooted at os.UserCacheDir()/magex.
func newToolInstaller() (*toolInstaller, error) {
	userCache, err := os.UserCacheDir()
	if err != nil {
		return nil, fmt.Errorf("locate user cache directory for tools: %w", err)
	}
	root, err := filepath.Abs(filepath.Join(userCache, toolCacheAppDir))
	if err != nil {
		return nil, fmt.Errorf("resolve tool cache directory: %w", err)
	}

	defaults := utils.DefaultDownloadConfig()
	return &toolInstaller{
		cacheRoot:   root,
		goos:        runtime.GOOS,
		goarch:      runtime.GOARCH,
		getenv:      os.Getenv,
		httpClient:  newToolDownloadClient(),
		retries:     defaults.MaxRetries,
		retryDelay:  defaults.InitialDelay,
		runGo:       runGoCommand,
		goEnv:       readGoEnv,
		goBuildInfo: readGoBuildInfo,
		now:         time.Now,
		infof:       utils.Info,
		warnf:       utils.Warn,
	}, nil
}

// newToolDownloadClient returns the HTTP client for release downloads. Unlike
// the shared utils client it has no whole-request timeout, which a multi-megabyte
// binary on a slow link can exceed; each attempt is bounded by
// pinnedDownloadTimeout through its context instead. The transport is a clone
// of http.DefaultTransport, so proxy settings and connect/TLS timeouts apply,
// and redirects must stay on https.
func newToolDownloadClient() *http.Client {
	client := &http.Client{CheckRedirect: rejectInsecureRedirect}
	if transport, ok := http.DefaultTransport.(*http.Transport); ok {
		client.Transport = transport.Clone()
	}
	return client
}

// rejectInsecureRedirect is an http.Client CheckRedirect that refuses
// redirects to anything but https and stops after maxToolRedirects, like the
// default policy.
func rejectInsecureRedirect(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" {
		return fmt.Errorf("%w: redirect to %s", errToolURLInsecure, req.URL.Redacted())
	}
	if len(via) >= maxToolRedirects {
		return fmt.Errorf("%w: stopped after %d redirects", errToolTooManyRedirects, maxToolRedirects)
	}
	return nil
}

// removeStaleTemps removes entries of dir whose names start with prefix and
// that were last modified more than staleTempAge ago: temporary files and
// directories left by an interrupted download or install. Recent ones may
// belong to a concurrent run and are kept. Failures only warn.
func (in *toolInstaller) removeStaleTemps(dir, prefix string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		info, err := entry.Info()
		if err != nil || in.now().Sub(info.ModTime()) < staleTempAge {
			continue
		}
		stale := filepath.Join(dir, entry.Name())
		if err := os.RemoveAll(stale); err != nil {
			in.warnf("Could not remove stale temporary file %s: %v", stale, err)
		}
	}
}

// EnsurePinnedBinary returns the absolute path of a verified copy of the
// prebuilt binary described by spec, downloading it on first use.
//
// This function performs the following steps:
// - Resolves the version from MAGE_X_<NAME>_VERSION, else spec.DefaultVersion;
// it must be strict vMAJOR.MINOR.PATCH (no "latest", ranges, or missing "v")
// - Resolves the sha256 from MAGE_X_<NAME>_SHA256_<OS>_<ARCH>, else the compiled
// pin when the version is the default; an overridden version without a sha256
// is an error naming the variable to set
// - Verifies the cached copy at <UserCacheDir>/magex/tools/<name>/<version>/<binary>
// on every call; a copy that does not match is removed and downloaded again once
// - Downloads over HTTPS only into a temp file beside the target, verifies the
// sha256, marks it executable (0o755), and renames it into place atomically
//
// Parameters:
// - ctx: Cancels the download
// - spec: The tool to install, e.g. SquawkBinary()
//
// Returns:
// - The absolute path of the verified binary. Callers must execute this path
// directly, never a name looked up on PATH.
// - An error wrapping ErrUnsupportedToolPlatform when the spec has no asset for
// runtime.GOOS/runtime.GOARCH, or describing the invalid setting, failed
// download, or checksum mismatch otherwise
//
// Side Effects:
// - Creates directories and files under the user cache directory
// - Performs HTTPS requests to the spec's download host
//
// Notes:
// - The sha256 pin is the trust root: the file is accepted only when its digest
// matches, wherever it came from (download or a restored CI cache)
// - Safe for concurrent use by several processes: writers rename complete,
// verified files into place
func EnsurePinnedBinary(ctx context.Context, spec PinnedBinary) (string, error) {
	installer, err := newToolInstaller()
	if err != nil {
		return "", err
	}
	return installer.ensurePinnedBinary(ctx, spec)
}

// ensurePinnedBinary implements EnsurePinnedBinary with the installer's dependencies.
func (in *toolInstaller) ensurePinnedBinary(ctx context.Context, spec PinnedBinary) (string, error) {
	if err := spec.validate(); err != nil {
		return "", err
	}

	platform := in.goos + "/" + in.goarch
	asset, ok := spec.Assets[platform]
	if !ok {
		return "", fmt.Errorf("%w: %s publishes no asset for %s (supported: %s)",
			ErrUnsupportedToolPlatform, spec.Name, platform, strings.Join(spec.Platforms(), ", "))
	}

	version, err := toolVersion(in.getenv, spec.VersionEnv(), spec.DefaultVersion)
	if err != nil {
		return "", err
	}
	sum, err := in.pinnedSHA256(spec, version, asset)
	if err != nil {
		return "", err
	}

	dir := filepath.Join(in.cacheRoot, pinnedToolsDir, spec.Name, version)
	binPath := filepath.Join(dir, executableName(spec.Name, in.goos))

	cached, err := in.verifyCachedBinary(binPath, sum)
	if err != nil {
		return "", fmt.Errorf("check cached %s %s: %w", spec.Name, version, err)
	}
	if cached {
		return binPath, nil
	}

	in.infof("Downloading %s %s for %s", spec.Name, version, platform)
	if err := in.downloadVerified(ctx, spec.assetURL(version, asset.File), binPath, sum); err != nil {
		return "", fmt.Errorf("install %s %s: %w", spec.Name, version, err)
	}

	// Check the installed file once more before handing it out: the pin is the
	// trust root, and this also catches a concurrent writer that replaced the
	// file between the rename and this return.
	if err := verifyFileSHA256(binPath, sum); err != nil {
		return "", errors.Join(fmt.Errorf("install %s %s: %w", spec.Name, version, err), removeIfExists(binPath))
	}
	return binPath, nil
}

// pinnedSHA256 resolves the expected sha256 of asset for version.
func (in *toolInstaller) pinnedSHA256(spec PinnedBinary, version string, asset PinnedAsset) (string, error) {
	envName := spec.SHA256Env(in.goos, in.goarch)
	if raw := strings.TrimSpace(in.getenv(envName)); raw != "" {
		sum := strings.ToLower(raw)
		if !sha256HexPattern.MatchString(sum) {
			return "", fmt.Errorf("%w: %s must be 64 hex characters", errToolChecksumInvalid, envName)
		}
		return sum, nil
	}
	if version != spec.DefaultVersion {
		return "", fmt.Errorf("%w: %s %s is not the pinned %s; set %s to the sha256 of %s for %s",
			errToolPinMissing, spec.Name, version, spec.DefaultVersion, envName, asset.File, version)
	}
	return asset.SHA256, nil
}

// verifyCachedBinary reports whether binPath holds a binary matching sum. A
// file that does not match, or a symlink or directory in its place, is removed
// so the caller downloads it again.
func (in *toolInstaller) verifyCachedBinary(binPath, sum string) (bool, error) {
	info, err := os.Lstat(binPath)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("stat %s: %w", binPath, err)
	}
	if !info.Mode().IsRegular() {
		in.warnf("Cached %s is not a regular file; downloading it again", binPath)
		if err = os.RemoveAll(binPath); err != nil {
			return false, fmt.Errorf("remove %s: %w", binPath, err)
		}
		return false, nil
	}

	err = verifyFileSHA256(binPath, sum)
	if errors.Is(err, errToolChecksumMismatch) {
		in.warnf("Cached %s does not match its sha256 pin; downloading it again", binPath)
		return false, removeIfExists(binPath)
	}
	if err != nil {
		return false, err
	}

	// A restored cache may drop the executable bit; restore it rather than
	// failing later with a confusing permission error.
	if info.Mode().Perm()&0o111 == 0 && in.goos != OSWindows {
		if err := os.Chmod(binPath, fileops.PermFileExecutable); err != nil { //nolint:gosec // G302: a cached tool binary must be executable
			return false, fmt.Errorf("mark %s executable: %w", binPath, err)
		}
	}
	return true, nil
}

// downloadVerified downloads rawURL into dest through a temp file in dest's
// directory, verifying sum before the file is made executable and renamed
// into place.
func (in *toolInstaller) downloadVerified(ctx context.Context, rawURL, dest, sum string) (err error) {
	if err = requireHTTPSURL(rawURL); err != nil {
		return err
	}

	dir := filepath.Dir(dest)
	if err = os.MkdirAll(dir, fileops.PermDir); err != nil { //nolint:gosec // G301: per-user tool cache directory that holds downloaded binaries, which must stay traversable
		return fmt.Errorf("create %s: %w", dir, err)
	}

	tempPrefix := "." + filepath.Base(dest) + ".download-"
	in.removeStaleTemps(dir, tempPrefix)
	tmp, err := os.CreateTemp(dir, tempPrefix+"*")
	if err != nil {
		return fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	if err = tmp.Close(); err != nil {
		return errors.Join(fmt.Errorf("close temp file %s: %w", tmpPath, err), removeIfExists(tmpPath))
	}
	defer func() {
		// After a successful rename the temp file no longer exists.
		if removeErr := removeIfExists(tmpPath); removeErr != nil {
			err = errors.Join(err, removeErr)
		}
	}()

	cfg := utils.DefaultDownloadConfig()
	cfg.MaxRetries = in.retries
	cfg.InitialDelay = in.retryDelay
	cfg.Timeout = pinnedDownloadTimeout
	cfg.ChecksumSHA256 = sum
	cfg.HTTPClient = in.httpClient
	if in.httpClient != nil {
		defer in.httpClient.CloseIdleConnections()
	}
	if err = utils.DownloadWithRetry(ctx, rawURL, tmpPath, cfg); err != nil {
		return fmt.Errorf("download %s: %w", rawURL, err)
	}

	if err = os.Chmod(tmpPath, fileops.PermFileExecutable); err != nil { //nolint:gosec // G302: a downloaded tool binary must be executable once its checksum is verified
		return fmt.Errorf("mark %s executable: %w", tmpPath, err)
	}
	if err = os.Rename(tmpPath, dest); err != nil {
		return fmt.Errorf("move %s into place: %w", dest, err)
	}
	return nil
}

// toolVersion returns the version from envName, or def when it is unset. The
// value must be strict vMAJOR.MINOR.PATCH.
func toolVersion(getenv func(string) string, envName, def string) (string, error) {
	version := strings.TrimSpace(getenv(envName))
	if version == "" {
		return def, nil
	}
	if !strictSemverPattern.MatchString(version) {
		return "", fmt.Errorf("%w: %s=%q must be an exact version such as %s (no \"latest\", ranges, or missing \"v\")",
			errToolVersionInvalid, envName, version, def)
	}
	return version, nil
}

// toolEnvName returns MAGE_X_<NAME>_<suffix> for a tool name, mapping dashes
// to underscores.
func toolEnvName(name, suffix string) string {
	return EnvPrefix + strings.ToUpper(strings.ReplaceAll(name, "-", "_")) + "_" + suffix
}

// executableName returns name with the platform's executable suffix.
func executableName(name, goos string) string {
	if goos == OSWindows {
		return name + windowsExecutableSuffix
	}
	return name
}

// requireHTTPSURL reports an error unless rawURL is an absolute https URL with a host.
func requireHTTPSURL(rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("%w: %q: %w", errToolURLInsecure, rawURL, err)
	}
	if parsed.Scheme != "https" || parsed.Host == "" {
		return fmt.Errorf("%w: %q", errToolURLInsecure, rawURL)
	}
	return nil
}

// verifyFileSHA256 returns an error wrapping errToolChecksumMismatch when the
// file at path does not hash to want.
func verifyFileSHA256(path, want string) error {
	got, err := fileSHA256(path)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("%w: %s has sha256 %s, want %s", errToolChecksumMismatch, path, got, want)
	}
	return nil
}

// fileSHA256 returns the lowercase hex sha256 of the file at path.
func fileSHA256(path string) (sum string, err error) {
	f, err := os.Open(path) //nolint:gosec // G304: path is a tool cache file built from validated components
	if err != nil {
		return "", fmt.Errorf("open %s: %w", path, err)
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("close %s: %w", path, closeErr)
		}
	}()

	hash := sha256.New()
	if _, err = io.Copy(hash, f); err != nil {
		return "", fmt.Errorf("hash %s: %w", path, err)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// removeIfExists removes path, treating a missing file as success.
func removeIfExists(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", path, err)
	}
	return nil
}
