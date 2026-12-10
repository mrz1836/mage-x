package mage

import (
	"context"
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/mrz1836/mage-x/pkg/common/fileops"
	"github.com/mrz1836/mage-x/pkg/exec"
)

// goToolInstallTimeout bounds one `go install`, which may download and
// compile a large dependency tree on a cold cache.
const goToolInstallTimeout = 10 * time.Minute

// maxGoPackagePathLength caps the package paths accepted in tool lists.
const maxGoPackagePathLength = 512

// Static errors for Go tool installation.
var (
	errGoToolListInvalid   = errors.New("invalid go tool list")
	errGoPackagePath       = errors.New("invalid go package path")
	errGoToolNotInstalled  = errors.New("go install did not produce the expected binary")
	errGoToolNotRegularBin = errors.New("installed go tool path is not a regular file")
	errGoToolBuildMismatch = errors.New("go tool binary does not match its pinned package and version")
	errGoToolUnverifiable  = errors.New("could not read the build info of the go tool binary")
	errGoHostUnknown       = errors.New("go env did not report GOHOSTOS and GOHOSTARCH")
)

var (
	// goModuleVersionPattern matches an exact module version: vMAJOR.MINOR.PATCH
	// with an optional prerelease (which covers pseudo-versions) and an optional
	// +incompatible suffix. Queries such as "latest", branches, and ranges fail.
	goModuleVersionPattern = regexp.MustCompile(
		`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+incompatible)?$`,
	)

	// goPathHostPattern matches the first element of a package path: a
	// lowercase, dotted host name.
	goPathHostPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

	// goPathElementPattern matches the remaining elements of a package path.
	goPathElementPattern = regexp.MustCompile(`^[A-Za-z0-9_~]([A-Za-z0-9._~-]*[A-Za-z0-9_~-])?$`)
)

// goToolRef is one package@version entry of a tool list.
type goToolRef struct {
	pkg     string
	version string
}

// EnsureGoTool returns the absolute path of the Go command described by spec,
// running `go install` the first time a version is needed.
//
// This function performs the following steps:
// - Resolves the version from MAGE_X_<NAME>_VERSION, else spec.DefaultVersion;
// it must be strict vMAJOR.MINOR.PATCH (no "latest")
// - Reuses <UserCacheDir>/magex/gotools/<escaped package>@<escaped version>/<binary>
// when its embedded build info (read with debug/buildinfo, or `go version -m`
// as a fallback) names the package at that version; a binary built from
// anything else, or a symlink or directory there, is removed and reinstalled,
// and a binary whose build info cannot be read is reported, not removed
// - Otherwise runs `go install <package>@<version>` into a temporary GOBIN
// beside that directory, checks the result the same way, and renames it into
// place, after warning when GOSUMDB=off or GONOSUMDB (or GOPRIVATE, its
// default) patterns cover the package. The install uses GOWORK=off, GOOS and
// GOARCH from `go env GOHOSTOS GOHOSTARCH`, and clears a job's
// cross-compilation settings (CC, CXX, CGO_*, GOFLAGS, GOAMD64, GOARM, ...),
// so a cross-compiling job still installs a tool this machine can run
//
// Parameters:
// - ctx: Cancels the install
// - spec: The tool to install, e.g. OasdiffTool()
//
// Returns:
// - The absolute path of the installed binary; callers must execute it directly
// - An error naming the invalid setting or describing the failed install
//
// Side Effects:
// - Creates directories under the user cache directory and runs the go command,
// which may download modules
//
// Notes:
// - Integrity comes from the Go checksum database, which `go install` consults
// for every module it downloads; this function never disables it
// - A binary is only ever moved into the cache after a complete install, so a
// killed `go install` cannot leave a partial binary to be reused. The build-info
// check on reuse catches corrupted or mismatched cache restores; it is not a
// signature and does not detect a binary forged to report the right build info.
func EnsureGoTool(ctx context.Context, spec GoTool) (string, error) {
	installer, err := newToolInstaller()
	if err != nil {
		return "", err
	}
	return installer.ensureGoTool(ctx, spec)
}

// ensureGoTool implements EnsureGoTool with the installer's dependencies.
func (in *toolInstaller) ensureGoTool(ctx context.Context, spec GoTool) (string, error) {
	if err := spec.validate(); err != nil {
		return "", err
	}
	version, err := toolVersion(in.getenv, spec.VersionEnv(), spec.DefaultVersion)
	if err != nil {
		return "", err
	}

	host, err := in.goHost(ctx)
	if err != nil {
		return "", fmt.Errorf("install %s %s: %w", spec.Name, version, err)
	}
	dir := in.goToolDir(spec.Package, version)
	binPath := filepath.Join(dir, executableName(spec.Binary, host.goos))
	if err := in.installGoPackage(ctx, host, spec.Package, version, dir, binPath); err != nil {
		return "", fmt.Errorf("install %s %s: %w", spec.Name, version, err)
	}
	return binPath, nil
}

// goHostPlatform is the platform the go command builds for when nothing
// overrides it: the machine the installed tools run on.
type goHostPlatform struct {
	goos   string
	goarch string
}

// goHost returns GOHOSTOS and GOHOSTARCH as the go command reports them. They
// can differ from magex's own runtime.GOARCH, e.g. an amd64 magex under
// Rosetta with an arm64 toolchain, and installing for any other platform with
// GOBIN set fails.
func (in *toolInstaller) goHost(ctx context.Context) (goHostPlatform, error) {
	values, err := in.goEnv(ctx, "GOHOSTOS", "GOHOSTARCH")
	if err != nil {
		return goHostPlatform{}, fmt.Errorf("read the go command's host platform: %w", err)
	}
	host := goHostPlatform{goos: strings.TrimSpace(values["GOHOSTOS"]), goarch: strings.TrimSpace(values["GOHOSTARCH"])}
	if host.goos == "" || host.goarch == "" {
		return goHostPlatform{}, errGoHostUnknown
	}
	return host, nil
}

// InstallGoToolList installs every package@version entry of list, each into
// its own versioned GOBIN, and returns those directories so the caller can
// prepend them to PATH. It backs MAGE_X_GENERATE_TOOLS.
//
// This function performs the following steps:
// - Parses list, separated by commas and/or whitespace, into package@version entries
// - Rejects anything but exact versions (vX.Y.Z, prereleases and pseudo-versions
// included; "latest", branches, and ranges fail) and conservatively validates
// package paths
// - Installs each entry like EnsureGoTool, skipping entries already installed
//
// Parameters:
// - ctx: Cancels the installs
// - list: The tool list, e.g. "golang.org/x/tools/cmd/stringer@v0.30.0, github.com/a/b/cmd/c@v1.2.3"
//
// Returns:
// - The installed GOBIN directories in list order, without duplicates; nil for
// an empty list
// - An error naming the first invalid entry or failed install
//
// Side Effects:
// - Creates directories under the user cache directory and runs the go command
//
// Notes:
// - Listing the same package twice at different versions, or two packages
// whose binaries have the same name, is an error, because only one of them
// could win on PATH
func InstallGoToolList(ctx context.Context, list string) ([]string, error) {
	refs, err := parseGoToolList(list)
	if err != nil {
		return nil, err
	}
	if len(refs) == 0 {
		return nil, nil
	}
	installer, err := newToolInstaller()
	if err != nil {
		return nil, err
	}
	return installer.installGoToolRefs(ctx, refs)
}

// installGoToolRefs installs each parsed entry and returns its GOBIN directory.
func (in *toolInstaller) installGoToolRefs(ctx context.Context, refs []goToolRef) ([]string, error) {
	host, err := in.goHost(ctx)
	if err != nil {
		return nil, err
	}
	dirs := make([]string, 0, len(refs))
	for _, ref := range refs {
		dir := in.goToolDir(ref.pkg, ref.version)
		binPath := filepath.Join(dir, executableName(goBinaryName(ref.pkg), host.goos))
		if err := in.installGoPackage(ctx, host, ref.pkg, ref.version, dir, binPath); err != nil {
			return nil, fmt.Errorf("install %s@%s: %w", ref.pkg, ref.version, err)
		}
		dirs = append(dirs, dir)
	}
	return dirs, nil
}

// goToolDir returns the versioned GOBIN for pkg at version. The package path
// and the version are escaped like the module cache does (uppercase letters
// become "!" plus the lowercase letter) so distinct entries never collide on
// case-insensitive file systems, and "@" cannot occur in a package path, so no
// two entries share a directory.
func (in *toolInstaller) goToolDir(pkg, version string) string {
	return filepath.Join(in.cacheRoot, goToolsDir, filepath.FromSlash(escapeGoPath(pkg))+"@"+escapeGoPath(version))
}

// installGoPackage makes binPath, in dir, hold pkg@version built by go install
// for the go command's host platform.
//
// A binary already at binPath is reused only when its build info names pkg at
// version. Otherwise go install runs into a temporary GOBIN beside dir, the
// result is checked the same way, and it is renamed into place, so binPath
// only ever holds a complete binary.
func (in *toolInstaller) installGoPackage(ctx context.Context, host goHostPlatform, pkg, version, dir, binPath string) (err error) {
	reuse, err := in.reusableGoTool(ctx, pkg, version, binPath)
	if err != nil || reuse {
		return err
	}
	if err = ctx.Err(); err != nil {
		return fmt.Errorf("go install %s@%s: %w", pkg, version, err)
	}

	in.warnIfChecksumDBBypassed(ctx, pkg)

	parent := filepath.Dir(dir)
	if err = os.MkdirAll(parent, fileops.PermDir); err != nil { //nolint:gosec // G301: per-user tool cache directory that holds installed binaries, which must stay traversable
		return fmt.Errorf("create %s: %w", parent, err)
	}
	stagingPrefix := "." + filepath.Base(dir) + ".install-"
	in.removeStaleTemps(parent, stagingPrefix)
	staging, err := os.MkdirTemp(parent, stagingPrefix+"*")
	if err != nil {
		return fmt.Errorf("create staging GOBIN in %s: %w", parent, err)
	}
	defer func() {
		if removeErr := os.RemoveAll(staging); removeErr != nil {
			err = errors.Join(err, fmt.Errorf("remove %s: %w", staging, removeErr))
		}
	}()

	in.infof("Installing %s@%s", pkg, version)
	if err = in.runGo(ctx, staging, goToolInstallEnv(staging, host), CmdGoInstall, pkg+"@"+version); err != nil {
		return fmt.Errorf("go install %s@%s: %w", pkg, version, err)
	}

	built := filepath.Join(staging, filepath.Base(binPath))
	installed, err := regularFileExists(built)
	if err != nil {
		return err
	}
	if !installed {
		return fmt.Errorf("%w: %s", errGoToolNotInstalled, built)
	}
	if err = in.checkGoToolBuild(ctx, built, pkg, version); err != nil {
		return err
	}

	if err = os.MkdirAll(dir, fileops.PermDir); err != nil { //nolint:gosec // G301: per-user tool cache directory that holds installed binaries, which must stay traversable
		return fmt.Errorf("create %s: %w", dir, err)
	}
	if err = os.Rename(built, binPath); err != nil {
		return fmt.Errorf("move %s into place: %w", binPath, err)
	}
	return nil
}

// goToolInstallEnv returns the entries go install gets on top of the
// inherited environment.
//
// GOBIN is the staging directory and GOWORK=off keeps a go.work file in the
// caller's tree out of the install. GOOS/GOARCH are the go command's host, and
// the settings that only make sense for a job's own cross-compiled build are
// cleared: a C cross compiler (CC=aarch64-linux-gnu-gcc), cgo flags, GOFLAGS,
// and architecture levels such as GOAMD64. Left in place they would build the
// tool for the wrong machine or fail the build; go install also refuses to
// cross-compile into GOBIN. An empty value means "use the default" to the go
// command.
func goToolInstallEnv(gobin string, host goHostPlatform) []string {
	cleared := []string{
		"CC", "CXX", EnvCGOEnabled, "CGO_CFLAGS", "CGO_CPPFLAGS", "CGO_CXXFLAGS", "CGO_FFLAGS", "CGO_LDFLAGS",
		"GOFLAGS", "GOAMD64", "GOARM", "GOARM64", "GO386", "GOMIPS", "GOMIPS64", "GOPPC64", "GORISCV64", "GOWASM",
	}
	env := make([]string, 0, 4+len(cleared))
	env = append(env, EnvGOBIN+"="+gobin, "GOWORK=off", EnvGOOS+"="+host.goos, EnvGOARCH+"="+host.goarch)
	for _, name := range cleared {
		env = append(env, name+"=")
	}
	return env
}

// reusableGoTool reports whether binPath holds pkg at version.
//
// A binary whose build info names another package or version, and a symlink
// or directory in its place, are removed with a warning so they are
// reinstalled. A binary whose build info cannot be read at all is kept and
// reported instead: removing it would turn a temporary problem with the go
// command (e.g. an offline toolchain download) into a lost cache.
func (in *toolInstaller) reusableGoTool(ctx context.Context, pkg, version, binPath string) (bool, error) {
	info, err := os.Lstat(binPath)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("stat %s: %w", binPath, err)
	}

	if !info.Mode().IsRegular() {
		err = fmt.Errorf("%w: %s", errGoToolNotRegularBin, binPath)
	} else {
		err = in.checkGoToolBuild(ctx, binPath, pkg, version)
		if errors.Is(err, errGoToolUnverifiable) {
			return false, fmt.Errorf("%w; remove %s to reinstall it", err, binPath)
		}
	}
	if err == nil {
		return true, nil
	}

	in.warnf("Reinstalling %s@%s: %v", pkg, version, err)
	if removeErr := os.RemoveAll(binPath); removeErr != nil {
		return false, fmt.Errorf("remove %s: %w", binPath, removeErr)
	}
	return false, nil
}

// checkGoToolBuild returns an error wrapping errGoToolBuildMismatch unless
// bin's build info reports pkg as the main package and version as the version
// of its module, or wrapping errGoToolUnverifiable when the build info cannot
// be read.
func (in *toolInstaller) checkGoToolBuild(ctx context.Context, bin, pkg, version string) error {
	mainPath, modPath, modVersion, err := in.goToolBuildInfo(ctx, bin)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", errGoToolUnverifiable, bin, err)
	}
	if mainPath != pkg || modVersion != version || (pkg != modPath && !strings.HasPrefix(pkg, modPath+"/")) {
		return fmt.Errorf("%w: %s reports %s in %s@%s, want %s@%s",
			errGoToolBuildMismatch, bin, mainPath, modPath, modVersion, pkg, version)
	}
	return nil
}

// goToolBuildInfo returns the main package path and the main module's path
// and version embedded in bin. It reads them in-process with debug/buildinfo,
// which needs no go command; only when that fails, e.g. for a binary from a
// newer toolchain with a format this magex cannot parse, it asks
// `go version -m`.
func (in *toolInstaller) goToolBuildInfo(ctx context.Context, bin string) (mainPath, modPath, modVersion string, err error) {
	if info, readErr := buildinfo.ReadFile(bin); readErr == nil {
		return info.Path, info.Main.Path, info.Main.Version, nil
	}
	out, err := in.goBuildInfo(ctx, bin)
	if err != nil {
		return "", "", "", err
	}
	mainPath, modPath, modVersion = parseGoBuildInfo(out)
	return mainPath, modPath, modVersion, nil
}

// parseGoBuildInfo extracts the main package path and the main module's path
// and version from `go version -m` output.
func parseGoBuildInfo(out string) (mainPath, modPath, modVersion string) {
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		switch {
		case len(fields) >= 2 && fields[0] == "path":
			mainPath = fields[1]
		case len(fields) >= 3 && fields[0] == "mod":
			modPath, modVersion = fields[1], fields[2]
		}
	}
	return mainPath, modPath, modVersion
}

// warnIfChecksumDBBypassed warns when the go environment exempts pkg from the
// Go checksum database, which is what makes a go-installed tool trustworthy:
// GOSUMDB=off, or a GONOSUMDB pattern (GOPRIVATE when GONOSUMDB is unset) that
// covers the package.
func (in *toolInstaller) warnIfChecksumDBBypassed(ctx context.Context, pkg string) {
	values, err := in.goEnv(ctx, "GOSUMDB", "GONOSUMDB", "GOPRIVATE")
	if err != nil {
		in.warnf("Could not read the go environment to confirm checksum database use for %s: %v", pkg, err)
		return
	}

	if strings.EqualFold(strings.TrimSpace(values["GOSUMDB"]), "off") {
		in.warnf("GOSUMDB=off: %s will not be verified against the Go checksum database", pkg)
	}
	name := "GONOSUMDB"
	if strings.TrimSpace(values[name]) == "" {
		name = "GOPRIVATE"
	}
	if matchGoPrefixPatterns(values[name], pkg) {
		in.warnf("%s=%q covers %s: it will not be verified against the Go checksum database", name, values[name], pkg)
	}
}

// parseGoToolList parses a comma and/or whitespace separated list of
// package@version entries, dropping exact duplicates. Two packages whose
// binaries have the same name are an error.
func parseGoToolList(list string) ([]goToolRef, error) {
	fields := strings.FieldsFunc(list, func(r rune) bool {
		return r == ',' || unicode.IsSpace(r)
	})

	refs := make([]goToolRef, 0, len(fields))
	seen := make(map[string]string, len(fields))
	binaries := make(map[string]string, len(fields))
	for _, field := range fields {
		at := strings.LastIndex(field, "@")
		if at <= 0 {
			return nil, fmt.Errorf("%w: %q must be package@vX.Y.Z", errGoToolListInvalid, field)
		}
		pkg, version := field[:at], field[at+1:]
		if err := validateGoPackagePath(pkg); err != nil {
			return nil, fmt.Errorf("%w: %q: %w", errGoToolListInvalid, field, err)
		}
		if !goModuleVersionPattern.MatchString(version) {
			return nil, fmt.Errorf("%w: %q must pin an exact version such as v1.2.3, not %q",
				errGoToolListInvalid, field, version)
		}
		if previous, ok := seen[pkg]; ok {
			if previous != version {
				return nil, fmt.Errorf("%w: %s is listed at both %s and %s", errGoToolListInvalid, pkg, previous, version)
			}
			continue
		}
		binary := goBinaryName(pkg)
		if other, ok := binaries[binary]; ok {
			return nil, fmt.Errorf("%w: %s and %s both install a binary named %s", errGoToolListInvalid, other, pkg, binary)
		}
		seen[pkg] = version
		binaries[binary] = pkg
		refs = append(refs, goToolRef{pkg: pkg, version: version})
	}
	return refs, nil
}

// validateGoPackagePath conservatively validates an import path for
// `go install`: a dotted lowercase host followed by plain path elements.
func validateGoPackagePath(pkg string) error {
	if pkg == "" || len(pkg) > maxGoPackagePathLength {
		return fmt.Errorf("%w: %q must be 1 to %d characters", errGoPackagePath, pkg, maxGoPackagePathLength)
	}
	elements := strings.Split(pkg, "/")
	if !goPathHostPattern.MatchString(elements[0]) {
		return fmt.Errorf("%w: %q must start with a lowercase host name such as github.com", errGoPackagePath, pkg)
	}
	for _, element := range elements[1:] {
		if !goPathElementPattern.MatchString(element) {
			return fmt.Errorf("%w: %q has an invalid element %q", errGoPackagePath, pkg, element)
		}
	}
	if err := exec.ValidateCommandArg(pkg); err != nil {
		return fmt.Errorf("%w: %q: %w", errGoPackagePath, pkg, err)
	}
	return nil
}

// goBinaryName returns the executable name `go install` gives pkg: its last
// element, or the one before it when the last is a major version suffix (v2+).
func goBinaryName(pkg string) string {
	dir, elem := path.Split(pkg)
	if dir != "" && isGoMajorVersionElement(elem) {
		return path.Base(path.Clean(dir))
	}
	return elem
}

// isGoMajorVersionElement mirrors the go command: "v2", "v3", ... but not
// "v0", "v1", or "v01".
func isGoMajorVersionElement(s string) bool {
	if len(s) < 2 || s[0] != 'v' || s[1] == '0' || (s[1] == '1' && len(s) == 2) {
		return false
	}
	for i := 1; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// escapeGoPath escapes uppercase letters the way the module cache does.
func escapeGoPath(p string) string {
	var b strings.Builder
	for _, r := range p {
		if r >= 'A' && r <= 'Z' {
			b.WriteByte('!')
			b.WriteRune(unicode.ToLower(r))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// matchGoPrefixPatterns reports whether any comma-separated glob in patterns
// matches a leading prefix of target, mirroring how the go command applies
// GOPRIVATE, GONOSUMDB, and GOINSECURE.
func matchGoPrefixPatterns(patterns, target string) bool {
	for _, pattern := range strings.Split(patterns, ",") {
		pattern = strings.TrimSuffix(strings.TrimSpace(pattern), "/")
		if pattern == "" {
			continue
		}
		n := strings.Count(pattern, "/")
		prefix := target
		for i := 0; i < len(target); i++ {
			if target[i] != '/' {
				continue
			}
			if n == 0 {
				prefix = target[:i]
				break
			}
			n--
		}
		if n > 0 {
			continue
		}
		if matched, err := path.Match(pattern, prefix); err == nil && matched {
			return true
		}
	}
	return false
}

// regularFileExists reports whether path is an existing regular file.
func regularFileExists(p string) (bool, error) {
	info, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("stat %s: %w", p, err)
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("%w: %s", errGoToolNotRegularBin, p)
	}
	return true, nil
}

// runGoCommand runs the go command in dir with env appended to the inherited
// environment, streaming its output, under goToolInstallTimeout.
func runGoCommand(ctx context.Context, dir string, env []string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, goToolInstallTimeout)
	defer cancel()

	executor := exec.NewValidatingExecutor(exec.NewBase(exec.WithWorkingDir(dir), exec.WithEnv(env)))
	err := executor.ExecuteStreaming(ctx, os.Stdout, os.Stderr, CmdGo, args...)
	return wrapTimeoutError(err, ctx, CommandContext{Name: CmdGo, Dir: dir, Timeout: goToolInstallTimeout})
}

// readGoBuildInfo returns `go version -m bin`: the module and package build
// information the go command embedded in a binary. It reads the file without
// running it.
func readGoBuildInfo(ctx context.Context, bin string) (string, error) {
	return captureCommand(ctx, CmdGo, "version", "-m", bin)
}

// readGoEnv returns the effective values of the named go environment
// variables, including those set with `go env -w`.
func readGoEnv(ctx context.Context, names ...string) (map[string]string, error) {
	out, err := captureCommand(ctx, CmdGo, append([]string{"env", "-json"}, names...)...)
	if err != nil {
		return nil, err
	}
	values := make(map[string]string, len(names))
	if err := json.Unmarshal([]byte(out), &values); err != nil {
		return nil, fmt.Errorf("parse go env output: %w", err)
	}
	return values, nil
}
