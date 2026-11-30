package mage

import (
	"bufio"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/magefile/mage/mg"

	"github.com/mrz1836/mage-x/pkg/mage/runtimectx"
	"github.com/mrz1836/mage-x/pkg/utils"
)

// Static errors for dependency management
var (
	errDependencyNameRequired  = errors.New("dependency name required: mage deps:why github.com/pkg/errors")
	errModuleNameRequired      = errors.New("module name required: mage deps:init github.com/user/project")
	errGoModAlreadyExists      = errors.New("go.mod already exists")
	errNoGoModFound            = errors.New("no go.mod file found - govulncheck requires a Go module. Run 'go mod init <module-name>' to initialize a module, or navigate to a directory with a go.mod file")
	errNoGoModFoundSimple      = errors.New("no go.mod file found - govulncheck requires a Go module. Run 'go mod init <module-name>' to initialize a module")
	errVulnerabilitiesFound    = errors.New("vulnerabilities found after exclusions")
	errUnknownUpdateParam      = errors.New("unknown deps:update parameter")
	errInvalidUpdateParamValue = errors.New("invalid deps:update parameter value")
)

// Deps namespace for dependency management tasks
type Deps mg.Namespace

// Default manages default dependencies
func (Deps) Default() error {
	utils.Header("Managing Dependencies")
	runner := GetRunner()
	return runner.RunCmd("go", "mod", "download")
}

// Download downloads all dependencies
func (Deps) Download() error {
	utils.Header("Downloading Dependencies")

	start := time.Now()
	if err := GetRunner().RunCmd("go", "mod", "download"); err != nil {
		return fmt.Errorf("failed to download dependencies: %w", err)
	}

	utils.Success("Dependencies downloaded in %s", utils.FormatDuration(time.Since(start)))
	return nil
}

// Tidy cleans up go.mod and go.sum
func (Deps) Tidy() error {
	utils.Header("Tidying Dependencies")

	if err := GetRunner().RunCmd("go", "mod", "tidy"); err != nil {
		return fmt.Errorf("failed to tidy dependencies: %w", err)
	}

	utils.Success("Dependencies tidied")
	return nil
}

// Update updates all dependencies
func (Deps) Update() error {
	return (Deps{}).UpdateWithArgs()
}

// UpdateWithArgs updates all dependencies with optional parameters
// Supports:
//   - all-modules: Update dependencies in all Go modules found in subdirectories (default: false)
//   - dry-run: Preview the updates without changing go.mod or go.sum (default: false).
//     It only runs read-only `go list` queries and reports, for each direct dependency,
//     the version a real run would move it to and any major update it would skip.
//     Combine it with any other parameter, e.g. "allow-major dry-run" or "all-modules dry-run".
//   - fail-fast: Stop on first module error instead of continuing (default: false, continues all)
//   - allow-major: Allow major version updates (default: false)
//   - stable-only: Force downgrade from pre-release to stable versions (default: false)
//   - verbose: Show detailed output for all package updates (default: false)
//
// Parameters are bare names or name=value pairs, with no leading dashes
// ("dry-run", not "--dry-run"). Any other parameter, or a value that is not
// true or false, is an error and nothing runs.
func (Deps) UpdateWithArgs(argsList ...string) error {
	// Parse command-line parameters
	params := utils.ParseParams(argsList)
	if err := validateUpdateParams(params); err != nil {
		return err
	}
	allModules := utils.IsParamTrue(params, "all-modules")
	dryRun := utils.IsParamTrue(params, "dry-run")
	failFast := utils.IsParamTrue(params, "fail-fast")

	if allModules {
		return updateAllModules(params, dryRun, failFast)
	}

	return updateSingleModule(params, dryRun)
}

// validateUpdateParams rejects a parameter deps:update does not know, so a
// mistyped one fails instead of being ignored. "--dry-run" used to be ignored,
// and a real update ran.
func validateUpdateParams(params map[string]string) error {
	known := []string{"all-modules", "allow-major", "dry-run", "fail-fast", "stable-only", "verbose"}

	for _, key := range slices.Sorted(maps.Keys(params)) {
		if !slices.Contains(known, key) {
			name := strings.TrimLeft(key, "-")
			switch {
			case name != key && slices.Contains(known, name):
				return fmt.Errorf("%w %q: parameters take no leading dashes, use %q", errUnknownUpdateParam, key, name)
			case name != key:
				return fmt.Errorf("%w %q: parameters take no leading dashes; valid parameters are %s",
					errUnknownUpdateParam, key, strings.Join(known, ", "))
			default:
				return fmt.Errorf("%w %q; valid parameters are %s", errUnknownUpdateParam, key, strings.Join(known, ", "))
			}
		}

		if !utils.IsParamTrue(params, key) && !utils.IsParamFalse(params, key) {
			return fmt.Errorf("%w: %s=%q (use true or false)", errInvalidUpdateParamValue, key, params[key])
		}
	}

	return nil
}

// updateAllModules updates dependencies in all Go modules found in the workspace.
// In a dry run it previews each module's updates instead.
func updateAllModules(params map[string]string, dryRun, failFast bool) error {
	operation := "Updating dependencies in"
	if dryRun {
		utils.Header("Previewing Dependency Updates (All Modules)")
		operation = "Previewing dependency updates in"
	} else {
		utils.Header("Updating Dependencies (All Modules)")
	}

	// Find all modules
	modules, err := findAllModules()
	if err != nil {
		return fmt.Errorf("failed to find modules: %w", err)
	}

	if len(modules) == 0 {
		utils.Info("No Go modules found in current directory")
		return nil
	}

	// Build module path map for dependency analysis
	allModulePaths := make(map[string]bool)
	for _, m := range modules {
		allModulePaths[m.Module] = true
	}

	// Parse dependencies for each module (for display)
	moduleDeps := make(map[string][]string)
	for _, m := range modules {
		deps, parseErr := parseModuleDependencies(m, allModulePaths)
		if parseErr != nil {
			utils.Warn("Failed to parse dependencies for %s: %v", m.Module, parseErr)
			deps = []string{}
		}
		moduleDeps[m.Module] = deps
	}

	// Sort modules by dependency order
	sortedModules, err := sortModulesByDependency(modules)
	if err != nil {
		utils.Warn("Failed to sort modules by dependency: %v", err)
		sortedModules = modules
	}

	// Display summary
	displayModuleSummary(sortedModules, moduleDeps)

	// Process each module
	var moduleErrors []moduleError
	for _, module := range sortedModules {
		if err := runtimectx.CheckCanceled(); err != nil {
			return fmt.Errorf("deps update canceled: %w", err)
		}
		displayModuleHeader(module, operation)

		// Save current directory
		originalDir, dirErr := os.Getwd()
		if dirErr != nil {
			err := fmt.Errorf("failed to get current directory: %w", dirErr)
			if failFast {
				return fmt.Errorf("failed to save current directory for module %s: %w", module.Relative, err)
			}
			moduleErrors = append(moduleErrors, moduleError{Module: module, Error: err})
			continue
		}

		// Change to module directory
		if chErr := os.Chdir(module.Path); chErr != nil {
			err := fmt.Errorf("failed to change to directory %s: %w", module.Path, chErr)
			if failFast {
				return fmt.Errorf("failed to change to module directory %s: %w", module.Relative, err)
			}
			moduleErrors = append(moduleErrors, moduleError{Module: module, Error: err})
			continue
		}

		// Update (or preview) the module
		updateErr := updateSingleModule(params, dryRun)

		// Change back to original directory
		if chErr := os.Chdir(originalDir); chErr != nil {
			utils.Error("Failed to change back to original directory: %v", chErr)
		}

		if updateErr != nil {
			if failFast {
				return fmt.Errorf("failed to update %s: %w", module.Relative, updateErr)
			}
			moduleErrors = append(moduleErrors, moduleError{Module: module, Error: updateErr})
		}
	}

	// Report summary
	if len(moduleErrors) > 0 {
		return formatModuleErrors(moduleErrors)
	}

	if dryRun {
		utils.Success("\nDry run complete: previewed dependency updates in %d module(s); go.mod and go.sum were not changed",
			len(sortedModules))
		return nil
	}

	utils.Success("\nSuccessfully updated dependencies in %d module(s)", len(sortedModules))
	return nil
}

// directDependencyTemplate makes `go list -m -f` print the path of each
// direct dependency, and an empty line for every other module. The main
// module (each one, in workspace mode) is not a dependency, so it is skipped.
const directDependencyTemplate = "{{if not (or .Main .Indirect)}}{{.Path}}{{end}}"

// updateOptions holds the deps:update parameters that shape each module's run.
type updateOptions struct {
	allowMajor bool
	stableOnly bool
	verbose    bool
}

// directDependency is a direct dependency of the current module, read by
// listDirectDependencies.
type directDependency struct {
	path     string
	current  string   // required version; empty if go list printed none
	versions []string // published versions, oldest first
	warning  string   // why current or versions could not be read
}

// dependencyPlan is what deps:update does with one direct dependency.
type dependencyPlan struct {
	target       string // version to move to; empty means the dependency stays
	latest       string // newest version deps:update considered
	skippedMajor bool   // latest is a major update and allow-major is off
	major        bool   // target is a major update (allow-major is on)
	downgrade    bool   // target is older than current (stable-only)
	keptNewer    bool   // current is newer than latest and is kept
}

// updateSingleModule updates dependencies in the current module. In a dry run
// it previews the updates instead and changes nothing.
func updateSingleModule(params map[string]string, dryRun bool) error {
	opts := updateOptions{
		allowMajor: utils.IsParamTrue(params, "allow-major"),
		stableOnly: utils.IsParamTrue(params, "stable-only"),
		verbose:    utils.IsParamTrue(params, "verbose"),
	}

	if dryRun {
		return previewSingleModule(opts)
	}

	utils.Header("Updating Dependencies")

	// Ensure module is in a consistent state before capturing dependencies
	// This handles modules with replace directives that may have drifted out of sync
	if tidyErr := GetRunner().RunCmd("go", "mod", "tidy"); tidyErr != nil {
		utils.Warn("Failed to pre-tidy module: %v", tidyErr)
		// Continue anyway - captureAllDependencies may still work
	}

	showUpdateModes(opts)

	// Capture initial state of all dependencies
	initialDeps, err := captureAllDependencies()
	if err != nil {
		return fmt.Errorf("failed to capture initial dependencies: %w", err)
	}

	deps, err := listDirectDependencies(false)
	if err != nil {
		return err
	}
	pins := heldBackPins(deps, opts)

	updatedCount := 0
	var skippedMajorUpdates []string

	for _, dep := range deps {
		utils.Info("Checking %s...", dep.path)
		if dep.warning != "" {
			utils.Warn("%s", dep.warning)
			continue
		}
		if dep.current == "" || len(dep.versions) == 0 {
			continue
		}

		// Re-read the current version: updating an earlier dependency may have
		// moved this one.
		currentVersion, currentErr := readCurrentVersion(dep.path, false)
		if currentErr != nil {
			utils.Warn("Failed to get current version for %s: %v", dep.path, currentErr)
			continue
		}
		if currentVersion == "" {
			continue
		}

		plan := planDependencyUpdate(currentVersion, dep.versions, opts.allowMajor, opts.stableOnly)
		logDependencyPlan(dep.path, currentVersion, plan, false)
		if plan.skippedMajor {
			skippedMajorUpdates = append(skippedMajorUpdates, fmt.Sprintf("%s %s → %s", dep.path, currentVersion, plan.latest))
		}

		if plan.target != "" {
			getArgs := append([]string{"get", "-u", dep.path + "@" + plan.target}, pinsExcept(pins, dep.path)...)
			if updateErr := GetRunner().RunCmd("go", getArgs...); updateErr != nil {
				utils.Warn("Failed to update %s: %v", dep.path, updateErr)
			} else {
				currentVersion = plan.target
			}
		}

		// Report the change from the version the run started with, so a
		// dependency moved while updating an earlier one (a pinned major, or
		// one that -u upgraded) counts as updated, as the dry run counts it.
		if currentVersion != dep.current {
			utils.Info("Updated %s: %s → %s", dep.path, dep.current, currentVersion)
			updatedCount++
		}
	}

	// Update indirect dependencies, keeping held-back majors where they are
	utils.Info("Updating indirect dependencies...")
	if err = GetRunner().RunCmd("go", append([]string{"get", "-u", "./..."}, pins...)...); err != nil {
		utils.Warn("Failed to update indirect dependencies: %v", err)
	}

	// Tidy after updates
	if tidyErr := (Deps{}).Tidy(); tidyErr != nil {
		return tidyErr
	}

	// Capture final state and show comprehensive summary
	checkedCount := len(deps)
	finalDeps, err := captureAllDependencies()
	if err != nil {
		utils.Warn("Failed to capture final dependencies for detailed summary: %v", err)
		// Fall back to simple summary
		if updatedCount == 0 && len(skippedMajorUpdates) == 0 {
			utils.Success("Checked %d dependencies - all are up to date", checkedCount)
		} else if updatedCount > 0 {
			utils.Success("Checked %d dependencies, updated %d", checkedCount, updatedCount)
		}
	} else {
		// Show detailed summary with all changes
		showUpdateSummary(initialDeps, finalDeps, updatedCount, checkedCount, opts.verbose)
	}

	showSkippedMajorUpdates(skippedMajorUpdates, false)

	return nil
}

// previewSingleModule reports what updateSingleModule would change in the
// current module. It runs only read-only `go list` queries, so go.mod and
// go.sum are never written. It skips the real run's initial `go mod tidy`.
func previewSingleModule(opts updateOptions) error {
	utils.Header("Previewing Dependency Updates")
	utils.Info("Dry-run mode: go.mod and go.sum will not be modified")
	showUpdateModes(opts)

	deps, err := listDirectDependencies(true)
	if err != nil {
		return err
	}

	var plannedUpdates, skippedMajorUpdates []string
	for _, dep := range deps {
		utils.Info("Checking %s...", dep.path)
		if dep.warning != "" {
			utils.Warn("%s", dep.warning)
			continue
		}
		if dep.current == "" || len(dep.versions) == 0 {
			continue
		}

		plan := planDependencyUpdate(dep.current, dep.versions, opts.allowMajor, opts.stableOnly)
		logDependencyPlan(dep.path, dep.current, plan, true)
		if plan.skippedMajor {
			skippedMajorUpdates = append(skippedMajorUpdates, fmt.Sprintf("%s %s → %s", dep.path, dep.current, plan.latest))
		}
		if plan.target != "" && plan.target != dep.current {
			plannedUpdates = append(plannedUpdates, fmt.Sprintf("%s: %s → %s", dep.path, dep.current, plan.target))
		}
	}

	showDryRunSummary(plannedUpdates, len(deps), len(skippedMajorUpdates), heldBackPins(deps, opts))
	showSkippedMajorUpdates(skippedMajorUpdates, true)

	return nil
}

// showUpdateModes prints whether major updates and pre-releases are allowed.
func showUpdateModes(opts updateOptions) {
	if opts.allowMajor {
		utils.Info("Major version updates are ENABLED")
	} else {
		utils.Info("Major version updates are DISABLED (use 'allow-major' to enable)")
	}

	if opts.stableOnly {
		utils.Info("Stable-only mode ENABLED - will downgrade pre-release versions to stable")
	} else {
		utils.Info("Pre-release versions will be preserved (use 'stable-only' to force downgrade to stable)")
	}
}

// goListArgs returns the arguments for a `go list` query. A dry run adds
// -mod=readonly, so go fails rather than write go.mod or go.sum. The flag on
// the command line overrides GOFLAGS=-mod=mod. "list" stays first so the
// runner still applies its `go list` timeout.
func goListArgs(dryRun bool, args ...string) []string {
	if dryRun {
		return append([]string{"list", "-mod=readonly"}, args...)
	}
	return append([]string{"list"}, args...)
}

// listDirectDependencies reads each direct dependency's current version and
// published versions. It runs only `go list`. A dependency whose versions
// can't be read keeps the reason in its warning, for the caller to print.
func listDirectDependencies(dryRun bool) ([]directDependency, error) {
	output, err := GetRunner().RunCmdOutput("go", goListArgs(dryRun, "-m", "-f", directDependencyTemplate, "all")...)
	if err != nil {
		if dryRun {
			// Without the real run's initial tidy, a go.mod or go.sum that is
			// out of sync makes a read-only go list fail.
			return nil, fmt.Errorf("failed to list dependencies (if go.mod or go.sum is out of sync, run 'magex deps:tidy' first): %w", err)
		}
		return nil, fmt.Errorf("failed to list dependencies: %w", err)
	}

	paths := parseDirectDependencyPaths(output)
	deps := make([]directDependency, 0, len(paths))
	for _, path := range paths {
		dep := directDependency{path: path}

		current, currentErr := readCurrentVersion(path, dryRun)
		if currentErr != nil {
			dep.warning = fmt.Sprintf("Failed to get current version for %s: %v", path, currentErr)
			deps = append(deps, dep)
			continue
		}
		dep.current = current
		if current == "" {
			deps = append(deps, dep)
			continue
		}

		versions, versionsErr := readPublishedVersions(path, dryRun)
		if versionsErr != nil {
			dep.warning = fmt.Sprintf("Failed to check %s: %v", path, versionsErr)
		}
		dep.versions = versions
		deps = append(deps, dep)
	}

	return deps, nil
}

// parseDirectDependencyPaths returns the module paths in the output of
// `go list -m -f directDependencyTemplate all`. The runner returns stderr
// with stdout, so the output can include notices such as
// "go: downloading go1.x (darwin/arm64)". A module path has no spaces, so only
// lines that are a single word are paths.
func parseDirectDependencyPaths(output string) []string {
	var paths []string
	for _, line := range strings.Split(output, "\n") {
		if fields := strings.Fields(line); len(fields) == 1 {
			paths = append(paths, fields[0])
		}
	}
	return paths
}

// moduleFields returns the fields of the line in `go list -m` output that
// describes the module at path, skipping go's notices on stderr. It returns
// nil if there is no such line.
func moduleFields(output, path string) []string {
	for _, line := range strings.Split(output, "\n") {
		if fields := strings.Fields(line); len(fields) > 0 && fields[0] == path {
			return fields
		}
	}
	return nil
}

// readCurrentVersion returns the version of path that the module requires, or
// an empty string when `go list -m` prints no version.
func readCurrentVersion(path string, dryRun bool) (string, error) {
	output, err := GetRunner().RunCmdOutput("go", goListArgs(dryRun, "-m", path)...)
	if err != nil {
		return "", err
	}

	fields := moduleFields(output, path)
	if len(fields) < 2 {
		return "", nil
	}
	return fields[1], nil
}

// readPublishedVersions returns the versions published for path, oldest first.
func readPublishedVersions(path string, dryRun bool) ([]string, error) {
	output, err := GetRunner().RunCmdOutput("go", goListArgs(dryRun, "-m", "-versions", path)...)
	if err != nil {
		return nil, err
	}

	fields := moduleFields(output, path)
	if len(fields) < 2 {
		return nil, nil
	}
	return fields[1:], nil
}

// planDependencyUpdate decides what deps:update does with a direct dependency
// at version current, given its published versions (oldest first). The real
// run and the dry run both use it, so they make the same decisions.
func planDependencyUpdate(current string, versions []string, allowMajor, stableOnly bool) dependencyPlan {
	candidates := updateCandidates(versions, current, stableOnly)
	if len(candidates) == 0 {
		return dependencyPlan{}
	}

	plan := dependencyPlan{latest: candidates[len(candidates)-1]}

	if isMajorVersionUpdate(current, plan.latest) {
		if !allowMajor {
			// Hold the major update back, but still move to the newest
			// version in the current major.
			plan.skippedMajor = true
			if newest := newestInMajor(candidates, current); newest != "" && isVersionNewer(newest, current) {
				plan.target = newest
			}
			return plan
		}
		plan.major = true
	}

	// Keep a pre-release that is newer than the latest version, unless
	// stable-only asks for a downgrade.
	if isVersionNewer(current, plan.latest) {
		if !stableOnly {
			plan.keptNewer = true
			return plan
		}
		plan.downgrade = true
	}

	plan.target = plan.latest
	return plan
}

// updateCandidates returns the versions deps:update may move a dependency to,
// oldest first, as `go get dep@latest` would choose them. `go list -m
// -versions` already sorts the versions and leaves out pseudo-versions and
// retracted ones. Of those, the candidates are the releases, or the
// pre-releases if there is no release (never in stable-only mode). A
// +incompatible version is a candidate only if current is +incompatible too.
func updateCandidates(versions []string, current string, stableOnly bool) []string {
	allowIncompatible := isIncompatibleVersion(current)

	var releases, prereleases []string
	for _, version := range versions {
		switch {
		case isIncompatibleVersion(version) && !allowIncompatible:
			continue
		case isPrereleaseVersion(version):
			prereleases = append(prereleases, version)
		default:
			releases = append(releases, version)
		}
	}

	if len(releases) > 0 || stableOnly {
		return releases
	}
	return prereleases
}

// newestInMajor returns the newest of candidates (oldest first) in the same
// major version as current, or an empty string if there is none.
func newestInMajor(candidates []string, current string) string {
	major := extractMajorVersion(strings.TrimPrefix(current, "v"))
	for i := len(candidates) - 1; i >= 0; i-- {
		if extractMajorVersion(strings.TrimPrefix(candidates[i], "v")) == major {
			return candidates[i]
		}
	}
	return ""
}

// heldBackPins returns a path@version query for each dependency whose major
// update is held back, at the version its plan leaves it on. `go get -u` has
// no major-version limit for a v0 module moving to v1, or for a +incompatible
// module moving to a later major, so a real run passes these queries to every
// `go get -u`: go applies an explicit query for a module instead of -u.
func heldBackPins(deps []directDependency, opts updateOptions) []string {
	var pins []string
	for _, dep := range deps {
		if dep.warning != "" || dep.current == "" || len(dep.versions) == 0 {
			continue
		}

		plan := planDependencyUpdate(dep.current, dep.versions, opts.allowMajor, opts.stableOnly)
		if !plan.skippedMajor {
			continue
		}

		version := plan.target
		if version == "" {
			version = dep.current
		}
		pins = append(pins, dep.path+"@"+version)
	}
	return pins
}

// pinsExcept returns pins without the query for the module at path.
func pinsExcept(pins []string, path string) []string {
	others := make([]string, 0, len(pins))
	for _, pin := range pins {
		if !strings.HasPrefix(pin, path+"@") {
			others = append(others, pin)
		}
	}
	return others
}

// isIncompatibleVersion reports whether version is a +incompatible version: a
// v2 or later tag of a repository with no go.mod file at that tag, which go
// can use only without a /vN suffix on the module path.
func isIncompatibleVersion(version string) bool {
	return strings.HasSuffix(version, "+incompatible")
}

// isPrereleaseVersion reports whether version is a pre-release, ignoring any
// build metadata such as +incompatible.
func isPrereleaseVersion(version string) bool {
	version, _, _ = strings.Cut(version, "+")
	return strings.Contains(version, "-")
}

// logDependencyPlan prints the decisions in plan for the dependency at path.
// A real run reports the update itself once `go get` succeeds; a dry run
// reports it here.
func logDependencyPlan(path, current string, plan dependencyPlan, dryRun bool) {
	if plan.skippedMajor {
		utils.Warn("Skipping major version update: %s %s → %s (use 'allow-major' to update)", path, current, plan.latest)
	}
	if plan.keptNewer {
		utils.Info("Skipping %s: current version %s is newer than latest stable %s", path, current, plan.latest)
	}

	switch {
	case plan.downgrade && dryRun:
		utils.Warn("Would downgrade %s: %s → %s (stable-only mode)", path, current, plan.target)
	case plan.downgrade:
		utils.Warn("Downgrading %s: %s → %s (stable-only mode)", path, current, plan.target)
	case dryRun && plan.target != "" && plan.target != current:
		suffix := ""
		if plan.major {
			suffix = " (major version update)"
		}
		utils.Info("Would update %s: %s → %s%s", path, current, plan.target, suffix)
	}
}

// showDryRunSummary reports the updates a real run would make and the
// commands it would run after them. pins are the held-back majors a real run
// passes to `go get -u ./...`.
func showDryRunSummary(plannedUpdates []string, checkedCount, skippedMajorCount int, pins []string) {
	if len(plannedUpdates) == 0 && skippedMajorCount == 0 {
		utils.Success("Checked %d dependencies - all are up to date", checkedCount)
	} else {
		utils.Success("Checked %d dependencies, %d would be updated", checkedCount, len(plannedUpdates))
	}

	if len(plannedUpdates) > 0 {
		utils.Info("\nPlanned updates:")
		for _, update := range plannedUpdates {
			utils.Info("  • %s", update)
		}
	}

	utils.Info("\nA real run would also run (these can update indirect dependencies too):")
	utils.Info("  %s", strings.Join(append([]string{"go", "get", "-u", "./..."}, pins...), " "))
	utils.Info("  go mod tidy")
	utils.Success("Dry run complete: go.mod and go.sum were not changed")
}

// showSkippedMajorUpdates lists the major updates that were skipped because
// allow-major is off, and how to include them.
func showSkippedMajorUpdates(skipped []string, dryRun bool) {
	if len(skipped) == 0 {
		return
	}

	utils.Info("\nSkipped %d major version updates:", len(skipped))
	for _, update := range skipped {
		utils.Info("  - %s", update)
	}

	if dryRun {
		utils.Info("\nTo preview major version updates, run: magex deps:update allow-major dry-run")
		return
	}
	utils.Info("\nTo allow major version updates, run: magex deps:update allow-major")
}

// Clean cleans the module cache
func (Deps) Clean() error {
	utils.Header("Cleaning Module Cache")

	if err := GetRunner().RunCmd("go", "clean", "-modcache"); err != nil {
		return fmt.Errorf("failed to clean module cache: %w", err)
	}

	utils.Success("Module cache cleaned")
	return nil
}

// Graph shows the dependency graph
func (Deps) Graph() error {
	utils.Header("Dependency Graph")

	return GetRunner().RunCmd("go", "mod", "graph")
}

// Why shows why a dependency is needed
func (Deps) Why(dep string) error {
	if dep == "" {
		return errDependencyNameRequired
	}

	utils.Header(fmt.Sprintf("Why %s?", dep))

	return GetRunner().RunCmd("go", "mod", "why", dep)
}

// Verify verifies dependencies
func (Deps) Verify() error {
	utils.Header("Verifying Dependencies")

	if err := GetRunner().RunCmd("go", "mod", "verify"); err != nil {
		return fmt.Errorf("dependency verification failed: %w", err)
	}

	utils.Success("All dependencies verified")
	return nil
}

// VulnCheck checks for known vulnerabilities
func (Deps) VulnCheck() error {
	// Delegate to tools:vulncheck
	return Tools{}.VulnCheck()
}

// List lists all dependencies
func (Deps) List() error {
	utils.Header("Dependencies")

	// Direct dependencies
	utils.Info("Direct dependencies:")
	if err := GetRunner().RunCmd("go", "list", "-m", "-f", "{{if not .Indirect}}{{.Path}} {{.Version}}{{end}}", "all"); err != nil {
		return fmt.Errorf("failed to list direct dependencies: %w", err)
	}

	// Show count of indirect dependencies
	output, err := GetRunner().RunCmdOutput("go", "list", "-m", "-f", "{{if .Indirect}}1{{end}}", "all")
	if err == nil {
		count := strings.Count(output, "1")
		utils.Info("(%d indirect dependencies)", count)
	}

	return nil
}

// Outdated shows outdated dependencies
func (Deps) Outdated() error {
	utils.Header("Checking for Outdated Dependencies")

	// Get all direct dependencies
	output, err := GetRunner().RunCmdOutput("go", "list", "-m", "-u", "-f", "{{if and (not .Indirect) .Update}}{{.Path}} {{.Version}} → {{.Update.Version}}{{end}}", "all")
	if err != nil {
		return fmt.Errorf("failed to check outdated dependencies: %w", err)
	}

	lines := strings.Split(strings.TrimSpace(output), "\n")
	outdated := []string{}

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" {
			outdated = append(outdated, line)
		}
	}

	if len(outdated) == 0 {
		utils.Success("All dependencies are up to date!")
	} else {
		utils.Info("Found %d outdated dependencies:\n", len(outdated))
		for _, dep := range outdated {
			utils.Info("  %s", dep)
		}
		utils.Info("Run 'magex deps:update' to update all dependencies")
	}

	return nil
}

// Vendor vendors all dependencies
func (Deps) Vendor() error {
	utils.Header("Vendoring Dependencies")

	if err := GetRunner().RunCmd("go", "mod", "vendor"); err != nil {
		return fmt.Errorf("failed to vendor dependencies: %w", err)
	}

	utils.Success("Dependencies vendored to vendor/")
	return nil
}

// Init initializes a new go module
func (Deps) Init(module string) error {
	if module == "" {
		return errModuleNameRequired
	}

	utils.Header("Initializing Go Module")

	if utils.FileExists("go.mod") {
		return errGoModAlreadyExists
	}

	if err := GetRunner().RunCmd("go", "mod", "init", module); err != nil {
		return fmt.Errorf("failed to initialize module: %w", err)
	}

	utils.Success("Module initialized: %s", module)
	return nil
}

// Licenses shows dependency licenses
func (Deps) Licenses() error {
	utils.Header("Checking Dependency Licenses")
	runner := GetRunner()
	return runner.RunCmd("echo", "Checking dependency licenses")
}

// Check checks for updates
func (Deps) Check() error {
	utils.Header("Checking Dependencies")
	runner := GetRunner()
	return runner.RunCmd("go", "list", "-m", "-u", "all")
}

// isMajorVersionUpdate checks if updating from currentVersion to latestVersion
// would be a major version update (v1 to v2, v2 to v3, etc.)
func isMajorVersionUpdate(currentVersion, latestVersion string) bool {
	// Handle common Go version formats

	// Remove common prefixes
	current := strings.TrimPrefix(currentVersion, "v")
	latest := strings.TrimPrefix(latestVersion, "v")

	// Split by dots to get major.minor.patch
	currentParts := strings.Split(current, ".")
	latestParts := strings.Split(latest, ".")

	// Need at least major version in both
	if len(currentParts) == 0 || len(latestParts) == 0 {
		return false
	}

	// Extract major versions (first part before any non-digit)
	currentMajor := extractMajorVersion(currentParts[0])
	latestMajor := extractMajorVersion(latestParts[0])

	// Compare major versions
	return latestMajor > currentMajor
}

// extractMajorVersion extracts the major version number from a version string part
func extractMajorVersion(versionPart string) int {
	// Find the first non-digit character and extract everything before it
	majorStr := ""
	for _, r := range versionPart {
		if r >= '0' && r <= '9' {
			majorStr += string(r)
		} else {
			break
		}
	}

	if majorStr == "" {
		return 0
	}

	// Convert to integer
	major := 0
	for _, r := range majorStr {
		major = major*10 + int(r-'0')
	}

	return major
}

// compareVersions compares two version strings and returns:
// -1 if v1 < v2
//
//	0 if v1 == v2
//	1 if v1 > v2
//
// Handles pre-release versions according to semantic versioning rules
func compareVersions(v1, v2 string) int {
	// Normalize versions by removing 'v' prefix
	v1 = strings.TrimPrefix(v1, "v")
	v2 = strings.TrimPrefix(v2, "v")

	if v1 == v2 {
		return 0
	}

	// Split version into parts (major.minor.patch-prerelease)
	parts1 := parseVersion(v1)
	parts2 := parseVersion(v2)

	// Compare major.minor.patch
	for i := 0; i < 3; i++ {
		if parts1.numbers[i] > parts2.numbers[i] {
			return 1
		} else if parts1.numbers[i] < parts2.numbers[i] {
			return -1
		}
	}

	// If major.minor.patch are equal, compare pre-release
	// According to semver: pre-release versions have lower precedence than normal versions
	if parts1.prerelease == "" && parts2.prerelease != "" {
		return 1 // v1.2.3 > v1.2.3-alpha
	}
	if parts1.prerelease != "" && parts2.prerelease == "" {
		return -1 // v1.2.3-alpha < v1.2.3
	}
	if parts1.prerelease != "" && parts2.prerelease != "" {
		// Both have pre-release: compare each dot-separated identifier, numbers
		// numerically (so rc.10 > rc.9)
		return comparePrerelease(parts1.prerelease, parts2.prerelease)
	}

	return 0
}

// versionParts represents parsed version components
type versionParts struct {
	numbers    [3]int // major, minor, patch
	prerelease string // everything after the first dash, without build metadata
}

// parseVersion parses a version string into components
func parseVersion(version string) versionParts {
	var parts versionParts

	// Build metadata such as +incompatible does not affect precedence
	version, _, _ = strings.Cut(version, "+")

	// Split at first dash to separate version from pre-release
	mainPart := version
	if dashIndex := strings.Index(version, "-"); dashIndex != -1 {
		mainPart = version[:dashIndex]
		parts.prerelease = version[dashIndex+1:]
	}

	// Parse major.minor.patch
	numberParts := strings.Split(mainPart, ".")
	for i := 0; i < 3 && i < len(numberParts); i++ {
		if num, err := strconv.Atoi(numberParts[i]); err == nil {
			parts.numbers[i] = num
		}
	}

	return parts
}

// isVersionNewer checks if version v1 is newer than version v2
func isVersionNewer(v1, v2 string) bool {
	return compareVersions(v1, v2) > 0
}

// dependencyInfo holds information about a dependency
type dependencyInfo struct {
	Path    string
	Version string
}

// captureAllDependencies captures the current state of all dependencies (direct and indirect)
func captureAllDependencies() (map[string]dependencyInfo, error) {
	output, err := GetRunner().RunCmdOutput("go", "list", "-m", "-f", "{{.Path}} {{.Version}}", "all")
	if err != nil {
		return nil, fmt.Errorf("failed to capture dependencies: %w", err)
	}

	deps := make(map[string]dependencyInfo)
	lines := strings.Split(strings.TrimSpace(output), "\n")

	for _, line := range lines {
		// Each module prints "path version"; the main module prints only its
		// path. A line with any other number of fields is a notice from go on
		// stderr, such as "go: downloading example.com/mod v1.2.3".
		parts := strings.Fields(line)
		if len(parts) == 2 {
			deps[parts[0]] = dependencyInfo{
				Path:    parts[0],
				Version: parts[1],
			}
		}
	}

	return deps, nil
}

// packageGroup represents a group of related packages
type packageGroup struct {
	Name    string
	Updates []dependencyInfo
	IsGroup bool
}

// groupRelatedPackages groups packages by common prefixes (e.g., AWS SDK packages)
func groupRelatedPackages(changes []dependencyInfo) []packageGroup {
	// Common package prefixes that should be grouped
	commonPrefixes := []string{
		"github.com/aws/aws-sdk-go-v2",
		"github.com/aws/smithy-go",
		"google.golang.org/genproto",
		"golang.org/x",
	}

	groups := make(map[string][]dependencyInfo)
	ungrouped := []dependencyInfo{}

	// Sort changes into groups
	for _, change := range changes {
		grouped := false
		for _, prefix := range commonPrefixes {
			if strings.HasPrefix(change.Path, prefix) {
				groups[prefix] = append(groups[prefix], change)
				grouped = true
				break
			}
		}
		if !grouped {
			ungrouped = append(ungrouped, change)
		}
	}

	result := []packageGroup{}

	// Add grouped packages, in the order of commonPrefixes so the output is
	// the same on every run
	for _, prefix := range commonPrefixes {
		packageList := groups[prefix]
		switch {
		case len(packageList) > 1:
			// Multiple packages in group - show as a group
			result = append(result, packageGroup{
				Name:    prefix,
				Updates: packageList,
				IsGroup: true,
			})
		case len(packageList) == 1:
			// Single package - show ungrouped
			ungrouped = append(ungrouped, packageList...)
		}
	}

	// Add ungrouped packages, sorted by path
	slices.SortFunc(ungrouped, compareDependencyPaths)
	for _, pkg := range ungrouped {
		result = append(result, packageGroup{
			Name:    pkg.Path,
			Updates: []dependencyInfo{pkg},
			IsGroup: false,
		})
	}

	return result
}

// compareDependencyPaths orders dependencies by module path.
func compareDependencyPaths(a, b dependencyInfo) int {
	return strings.Compare(a.Path, b.Path)
}

// showUpdateSummary displays a comprehensive summary of all dependency changes
func showUpdateSummary(initial, final map[string]dependencyInfo, directUpdates, checkedCount int, verbose bool) {
	// Find all changes
	changes := []dependencyInfo{}

	for path, finalDep := range final {
		if initialDep, exists := initial[path]; exists {
			if initialDep.Version != finalDep.Version {
				changes = append(changes, dependencyInfo{
					Path:    path,
					Version: fmt.Sprintf("%s → %s", initialDep.Version, finalDep.Version),
				})
			}
		}
	}

	// final is a map, so sort the changes to print them in the same order
	// on every run
	slices.SortFunc(changes, compareDependencyPaths)
	totalChanges := len(changes)

	if totalChanges == 0 {
		utils.Success("Checked %d dependencies - all are up to date", checkedCount)
		return
	}

	// Show summary
	if directUpdates == totalChanges {
		utils.Success("Checked %d dependencies, updated %d", checkedCount, totalChanges)
	} else {
		utils.Success("Checked %d dependencies, updated %d direct dependencies (%d total packages affected)",
			checkedCount, directUpdates, totalChanges)
	}

	if verbose {
		// Verbose mode: show all changes
		utils.Info("\nDetailed changes:")
		for _, change := range changes {
			utils.Info("  • %s: %s", change.Path, change.Version)
		}
	} else {
		// Compact mode: group related packages
		groups := groupRelatedPackages(changes)

		if len(groups) > 0 {
			utils.Info("\nUpdated packages:")
			for _, group := range groups {
				if group.IsGroup {
					utils.Info("  • %s (%d packages)", group.Name, len(group.Updates))
					for _, update := range group.Updates {
						utils.Info("    - %s: %s",
							strings.TrimPrefix(update.Path, group.Name+"/"),
							update.Version)
					}
				} else {
					utils.Info("  • %s: %s", group.Updates[0].Path, group.Updates[0].Version)
				}
			}
		}
	}
}

// Audit performs comprehensive dependency audit with optional CVE/OSV exclusions.
// Supports exclusions via CVE ID or OSV ID (e.g., GO-2026-4514):
//   - Environment variable: MAGE_X_CVE_EXCLUDES (comma-separated)
//   - Parameter: exclude=CVE-2024-38513,GO-2026-4514
//
// Example: magex deps:audit exclude=CVE-2024-38513
func (Deps) Audit(args ...string) error {
	utils.Header("Auditing Dependencies for Vulnerabilities")

	// Parse parameters for CVE exclusions
	params := utils.ParseParams(args)
	cveExclusions := ParseCVEExclusions(params)

	if len(cveExclusions) > 0 {
		utils.Info("CVE exclusions configured: %s", strings.Join(cveExclusions, ", "))
	}

	config, err := GetConfig()
	if err != nil {
		return fmt.Errorf("failed to get configuration: %w", err)
	}

	// Ensure govulncheck is installed
	if !commandExists("govulncheck") {
		utils.Info("Installing govulncheck...")

		vulnVersion := config.Tools.GoVulnCheck
		if vulnVersion == "" || vulnVersion == VersionLatest {
			vulnVersion = VersionAtLatest
		} else if !strings.HasPrefix(vulnVersion, "@") {
			vulnVersion = "@" + vulnVersion
		}

		if installErr := GetRunner().RunCmd("go", "install", "golang.org/x/vuln/cmd/govulncheck"+vulnVersion); installErr != nil {
			return fmt.Errorf("failed to install govulncheck: %w", installErr)
		}
	}

	// Discover all modules
	modules, err := findAllModules()
	if err != nil {
		return fmt.Errorf("failed to find modules: %w", err)
	}

	if len(modules) == 0 {
		// Fall back to single-module check
		if _, statErr := os.Stat("go.mod"); os.IsNotExist(statErr) {
			return errNoGoModFound
		}
		modules = []ModuleInfo{{Path: ".", Relative: ".", Name: "."}}
	}

	// Filter modules based on exclusion configuration
	modules = filterModulesForProcessing(modules, config, "vulnerability scan")
	if len(modules) == 0 {
		utils.Warn("No modules to audit after exclusions")
		return nil
	}

	// Run vulnerability check on dependencies
	utils.Info("Scanning dependencies for known vulnerabilities...")

	// Try to use govulncheck from PATH first, then fall back to GOPATH/bin
	govulncheckCmd := findGovulncheckCommand()

	totalStart := time.Now()
	var moduleErrors []moduleError
	totalExcluded := 0
	totalRemaining := 0

	// Run govulncheck for each module
	for _, module := range modules {
		if err := runtimectx.CheckCanceled(); err != nil {
			return fmt.Errorf("deps audit canceled: %w", err)
		}
		displayModuleHeader(module, "Auditing")

		moduleStart := time.Now()

		// List and display module dependencies before scanning
		deps, depsErr := listModuleDependencies(module)
		if depsErr != nil {
			utils.Warn("Could not list dependencies: %v", depsErr)
		} else {
			DisplayScannedModules(deps)
		}

		// Run govulncheck with JSON output for parsing
		jsonOutput, runErr := runCommandInModuleOutput(module, govulncheckCmd, "-format", "json", "./...")

		// Note: govulncheck in JSON mode returns exit code 0 even when vulnerabilities are found
		if runErr != nil {
			// Check for common non-vulnerability errors
			errMsg := runErr.Error()
			if strings.Contains(errMsg, "no go.mod file") {
				moduleErrors = append(moduleErrors, moduleError{Module: module, Error: errNoGoModFoundSimple})
				continue
			} else if strings.Contains(errMsg, "no packages") {
				utils.Warn("No packages found in %s, skipping", module.Relative)
				continue
			}
			// For other errors, try to parse any JSON output we got
		}

		// Parse JSON output
		scanResult, parseErr := ParseGovulncheckJSON(jsonOutput)
		if parseErr != nil {
			moduleErrors = append(moduleErrors, moduleError{Module: module, Error: fmt.Errorf("failed to parse govulncheck output: %w", parseErr)})
			continue
		}

		// Display scan configuration (scanner version, DB info, etc.)
		DisplayScanConfig(scanResult.Config)

		// Filter excluded CVEs
		filterResult := FilterExcludedVulns(scanResult, cveExclusions)

		// Report excluded CVEs
		if len(filterResult.ExcludedCVEs) > 0 {
			utils.Warn("Excluded %d known vulnerabilities: %s", len(filterResult.ExcludedCVEs), strings.Join(filterResult.ExcludedCVEs, ", "))
			totalExcluded += len(filterResult.ExcludedCVEs)
		}

		// Check for remaining vulnerabilities
		if len(filterResult.RemainingFindings) > 0 {
			// Count unique vulnerabilities (not findings)
			uniqueVulns := make(map[string]bool)
			for _, f := range filterResult.RemainingFindings {
				uniqueVulns[f.OSV] = true
			}
			vulnCount := len(uniqueVulns)
			totalRemaining += vulnCount

			utils.Error("Found %d vulnerabilities in %s:", vulnCount, module.Relative)
			ReportVulnerabilities(filterResult, scanResult.OSVEntries)
			moduleErrors = append(moduleErrors, moduleError{
				Module: module,
				Error:  fmt.Errorf("%w: %d in module", errVulnerabilitiesFound, vulnCount),
			})
		} else {
			utils.Success("Vulnerability scan passed for %s in %s", module.Relative, utils.FormatDuration(time.Since(moduleStart)))
		}
	}

	// Report overall results
	if len(moduleErrors) > 0 {
		utils.Error("Vulnerability scan failed in %d/%d modules (%d excluded, %d remaining)",
			len(moduleErrors), len(modules), totalExcluded, totalRemaining)
		return formatModuleErrors(moduleErrors)
	}

	if totalExcluded > 0 {
		utils.Success("Dependency audit completed in %s (%d excluded, 0 remaining)",
			utils.FormatDuration(time.Since(totalStart)), totalExcluded)
	} else {
		utils.Success("Dependency audit completed in %s", utils.FormatDuration(time.Since(totalStart)))
	}
	return nil
}

// findGovulncheckCommand finds the govulncheck command, trying PATH first, then GOPATH/bin
func findGovulncheckCommand() string {
	if commandExists("govulncheck") {
		return "govulncheck"
	}

	// Check if it's in GOPATH/bin
	gopath := os.Getenv("GOPATH")
	if gopath == "" {
		// Default GOPATH
		home, err := os.UserHomeDir()
		if err == nil {
			gopath = filepath.Join(home, "go")
		}
	}

	govulncheckPath := filepath.Join(gopath, "bin", "govulncheck")
	if _, err := os.Stat(govulncheckPath); err == nil { // #nosec G703 -- govulncheckPath is from known gopath + fixed binary name
		return govulncheckPath
	}

	return "govulncheck" // Fall back to default
}

// ModuleDep represents a module dependency with its version.
type ModuleDep struct {
	Path    string
	Version string
}

// listModuleDependencies runs `go list -m all` in the given module directory
// and returns all module dependencies.
func listModuleDependencies(module ModuleInfo) ([]ModuleDep, error) {
	output, err := runCommandInModuleOutput(module, "go", "list", "-m", "all")
	if err != nil {
		return nil, fmt.Errorf("failed to list module dependencies: %w", err)
	}

	var deps []ModuleDep
	scanner := bufio.NewScanner(strings.NewReader(output))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		// Format: "module/path version" or just "module/path" for main module
		parts := strings.Fields(line)
		if len(parts) >= 1 {
			dep := ModuleDep{Path: parts[0]}
			if len(parts) >= 2 {
				dep.Version = parts[1]
			}
			deps = append(deps, dep)
		}
	}

	return deps, scanner.Err()
}
