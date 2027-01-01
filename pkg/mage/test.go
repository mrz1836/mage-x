package mage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/magefile/mage/mg"

	"github.com/mrz1836/mage-x/pkg/common/fileops"
	"github.com/mrz1836/mage-x/pkg/mage/runtimectx"
	"github.com/mrz1836/mage-x/pkg/utils"
)

// Static errors to satisfy err113 linter
var (
	errNoCoverageFile         = errors.New("no coverage file found. Run 'magex test:cover' first")
	errNoCoverageFilesToMerge = errors.New("no coverage files to merge")
	errFlagNotAllowed         = errors.New("flag not allowed for security reasons")
	errFuzzTestFailed         = errors.New("fuzz test(s) failed")
	errConfigNil              = errors.New("config cannot be nil")
)

// fuzzTestResult captures the result of a single fuzz test run
type fuzzTestResult struct {
	Package           string
	Test              string
	Duration          time.Duration
	Error             error
	Output            string // Captured stdout output for text parsing
	SeedCount         int    // Number of seeds detected for this test
	BaselineDuration  time.Duration
	FuzzingDuration   time.Duration
	DeadlineTolerated bool // true if context deadline was at fuzztime boundary (not a real failure)
}

// testRunnerOptions configures the common test runner setup.
// This struct enables consolidation of the Unit, Short, Race, Cover, and CoverRace methods
// which all follow the same pattern with minor variations.
type testRunnerOptions struct {
	testType   string // "unit", "short", "race", "coverage", or "coverage+race"
	race       bool   // whether to enable race detection
	isCoverage bool   // whether this is a coverage test (uses different underlying function)
}

// benchmarkOptions configures the common benchmark runner setup.
// This struct enables consolidation of the Bench and BenchShort methods
// which follow the same pattern with minor variations.
type benchmarkOptions struct {
	testType         string // "benchmark" or "benchmark-short"
	defaultBenchTime string // default benchmark time ("10s" or "1s")
	logPrefix        string // prefix for log messages
}

// fuzzOptions configures fuzz test execution
type fuzzOptions struct {
	headerName     string // "fuzz" or "fuzz-short" for displayTestHeader
	headerText     string // header text for duration-based methods (e.g., "Running Fuzz Tests")
	defaultTime    string // default fuzz time ("10s" or "5s")
	successMessage string // message to display on success
}

// getCIParams extracts CI-related parameters from args and returns the remaining args
func getCIParams(args []string) (params map[string]string, remainingArgs []string) {
	params = make(map[string]string)
	for _, arg := range args {
		// Check for ci parameter (ci=true, ci=false, etc.)
		if strings.HasPrefix(arg, "ci=") {
			params["ci"] = strings.TrimPrefix(arg, "ci=")
		} else if arg == "ci" {
			params["ci"] = trueValue
		} else {
			remainingArgs = append(remainingArgs, arg)
		}
	}
	return params, remainingArgs
}

// getTestRunner returns a CI-wrapped runner if CI mode is enabled, otherwise the standard runner
func getTestRunner(params map[string]string, config *Config) CommandRunner {
	return GetCIRunner(GetRunner(), params, config)
}

// generateCIReport generates the final CI report if using a CI runner
func generateCIReport(runner CommandRunner) {
	if ciRunner, ok := runner.(CIRunner); ok {
		if err := ciRunner.GenerateReport(); err != nil {
			utils.Warn("Failed to generate CI report: %v", err)
		}
	}
}

// runWithStandardSetup executes the common test runner setup pattern used by
// Unit, Short, Race, Cover, and CoverRace methods. This consolidates the
// duplicated boilerplate into a single function.
func runWithStandardSetup(opts testRunnerOptions, args ...string) error {
	// Extract CI params from args
	ciParams, remainingArgs := getCIParams(args)

	config, err := GetConfig()
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}

	// Reject an invalid run limit before anything runs
	if _, _, err = testRunTimeout(config); err != nil {
		return err
	}

	// Get CI-aware runner
	runner := getTestRunner(ciParams, config)
	defer generateCIReport(runner)

	// Display header with build tag information
	discoveredTags := displayTestHeader(opts.testType, config)

	// Discover all modules
	modules, err := findAllModules()
	if err != nil {
		return fmt.Errorf("failed to find modules: %w", err)
	}

	if len(modules) == 0 {
		utils.Warn("No Go modules found")
		return nil
	}

	// Show modules found
	if len(modules) > 1 {
		utils.Info("Found %d Go modules", len(modules))
	}

	// Call the appropriate underlying function based on coverage mode
	if opts.isCoverage {
		return runCoverageTestsWithBuildTagDiscoveryTagsWithRunner(config, modules, opts.race, remainingArgs, discoveredTags, runner)
	}
	return runTestsWithBuildTagDiscoveryTagsWithRunner(config, modules, opts.race, remainingArgs, opts.testType, discoveredTags, runner)
}

// runBenchmarkWithOptions executes the common benchmark setup pattern used by
// Bench and BenchShort methods. This consolidates the duplicated boilerplate
// into a single function.
func runBenchmarkWithOptions(opts benchmarkOptions, argsList ...string) error {
	// Parse command-line parameters
	params := utils.ParseParams(argsList)

	config, err := GetConfig()
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}

	discoveredTags := displayTestHeader(opts.testType, config)

	// Discover and filter modules
	result, err := discoverAndFilterModules(config, ModuleDiscoveryOptions{
		Operation: "benchmarks",
		Quiet:     true, // Header already shown by displayTestHeader
	})
	if err != nil {
		return fmt.Errorf("failed to discover modules: %w", err)
	}
	if result.Empty || result.Skipped {
		return nil
	}

	// Get benchmark time and count from parameters
	benchTime := utils.GetParam(params, "time", opts.defaultBenchTime)
	count := utils.GetParam(params, "count", "")

	// Run one benchmark pass per build tag set, like the test passes
	passes := testBuildTagPasses(config, discoveredTags)
	for _, tags := range passes {
		if tags != "" || len(passes) > 1 {
			utils.Info("Running %s%s", strings.ToLower(opts.logPrefix), buildTagPassInfo(tags))
		}

		args := benchmarkArgs(config.Test.Verbose, tags, benchTime, count)
		passErr := forEachModule(result.Modules, ModuleIteratorOptions{
			Operation: opts.logPrefix,
			Verb:      "completed",
		}, func(module ModuleInfo) error {
			return runCommandInModule(module, "go", args...)
		})
		if passErr != nil {
			if len(passes) == 1 {
				return passErr
			}
			return fmt.Errorf("%s%s failed: %w", opts.logPrefix, buildTagPassInfo(tags), passErr)
		}
	}
	return nil
}

// benchmarkArgs returns the go test arguments for one benchmark pass.
func benchmarkArgs(verbose bool, tags, benchTime, count string) []string {
	args := []string{"test", "-bench=.", "-benchmem", "-run=^$"}
	if verbose {
		args = append(args, "-v")
	}
	args = append(args, tagsFlag(tags)...)
	args = append(args, "-benchtime", benchTime)
	if count != "" {
		args = append(args, "-count", count)
	}
	return append(args, "./...")
}

// buildTagPassInfo describes a build tag pass for log and error messages.
func buildTagPassInfo(tags string) string {
	if tags == "" {
		return " without build tags"
	}
	return getTagInfo(tags)
}

// Test namespace for test-related tasks
type Test mg.Namespace

// Default runs the default test suite (unit tests only)
func (Test) Default(args ...string) error {
	utils.Header("Running Default Test Suite")

	// Run unit tests only - no linting
	return Test{}.Unit(args...)
}

// Full runs the complete test suite with linting
func (Test) Full(args ...string) error {
	utils.Header("Running Full Test Suite (Lint + Tests)")

	fmt.Printf("\n📋 Step 1/2: Running linters...\n")
	fmt.Printf("════════════════════════════════════════════════\n\n")

	// Run lint first
	if err := (Lint{}).Default(); err != nil {
		return fmt.Errorf("linting failed: %w", err)
	}

	fmt.Printf("\n📋 Step 2/2: Running unit tests...\n")
	fmt.Printf("════════════════════════════════════════════════\n\n")

	// Then run unit tests
	return Test{}.Unit(args...)
}

// Unit runs unit tests
func (Test) Unit(args ...string) error {
	return runWithStandardSetup(testRunnerOptions{
		testType:   "unit",
		race:       false,
		isCoverage: false,
	}, args...)
}

// Short runs short tests (excludes integration tests)
func (Test) Short(args ...string) error {
	return runWithStandardSetup(testRunnerOptions{
		testType:   "short",
		race:       false,
		isCoverage: false,
	}, args...)
}

// Race runs tests with race detector
func (Test) Race(args ...string) error {
	return runWithStandardSetup(testRunnerOptions{
		testType:   "race",
		race:       true,
		isCoverage: false,
	}, args...)
}

// Cover runs tests with coverage
func (Test) Cover(args ...string) error {
	return runWithStandardSetup(testRunnerOptions{
		testType:   "coverage",
		race:       false,
		isCoverage: true,
	}, args...)
}

// CoverRace runs tests with both coverage and race detector
func (Test) CoverRace(args ...string) error {
	return runWithStandardSetup(testRunnerOptions{
		testType:   "coverage+race",
		race:       true,
		isCoverage: true,
	}, args...)
}

// CoverReport shows coverage report
func (Test) CoverReport() error {
	if !utils.FileExists("coverage.txt") {
		utils.Warn("No coverage file found. Run 'magex test:cover' first.")
		return nil
	}

	// Check if this is a multi-module coverage file
	if isMultiModuleCoverage("coverage.txt") {
		return coverReportMultiModule("coverage.txt")
	}

	utils.Info("Coverage Report:")
	return GetRunner().RunCmd("go", "tool", "cover", "-func=coverage.txt")
}

// coverReportMultiModule prints a per-module function coverage report for a merged
// profile that spans the root module and one or more nested modules (e.g. a
// magefiles/ build-tool module with its own go.mod). "go tool cover -func" can only
// resolve packages that belong to the module active in its working directory, so a
// single combined run against the merged profile fails once it reaches a package
// from a different module. This splits the profile by module and reports each
// slice from that module's own directory instead.
func coverReportMultiModule(coverageFile string) error {
	modules, err := findAllModules()
	if err != nil {
		utils.Warn("Failed to discover modules for per-module coverage report: %v", err)
		utils.Info("Coverage data is available in %s for external tools.", coverageFile)
		return nil
	}

	content, err := os.ReadFile(coverageFile) // #nosec G304 -- coverage file path is controlled
	if err != nil {
		return fmt.Errorf("failed to read coverage file: %w", err)
	}
	lines := strings.Split(string(content), "\n")
	mode := "mode: set"
	if len(lines) > 0 && strings.HasPrefix(lines[0], "mode:") {
		mode = lines[0]
		lines = lines[1:]
	}

	utils.Info("Multi-module coverage file detected. Reporting per module:")

	// Bucket each line under the most specific (deepest) module that owns it. A
	// naive "starts with this module's path" match would put a nested module's
	// own lines in the root module's bucket too, since the nested module's
	// package path is textually nested under the root module's path even though
	// it belongs to a different module.
	buckets := make(map[string][]string, len(modules))
	for _, line := range lines {
		if line == "" {
			continue
		}
		idx := strings.Index(line, ":")
		if idx <= 0 {
			continue
		}
		pkg := line[:idx]
		if owner := ownerModule(modules, pkg); owner != "" {
			buckets[owner] = append(buckets[owner], line)
		}
	}

	reported := false
	for _, module := range modules {
		moduleLines := buckets[module.Module]
		if len(moduleLines) == 0 {
			continue
		}
		if err := reportModuleCoverage(module, mode, moduleLines); err != nil {
			utils.Warn("Failed to generate coverage report for %s: %v", module.Relative, err)
			continue
		}
		reported = true
	}

	if !reported {
		utils.Info("Note: No per-module packages could be resolved for a function report.")
		utils.Info("Coverage data is available in %s for external tools.", coverageFile)
	}
	return nil
}

// ownerModule returns the module path that most specifically owns pkg — the
// discovered module whose path is the longest matching prefix — or "" if none of
// the discovered modules match. This ensures a nested module's packages are
// attributed to that module rather than to the shallower (e.g. root) module whose
// path happens to be a textual prefix of it.
func ownerModule(modules []ModuleInfo, pkg string) string {
	best := ""
	for _, m := range modules {
		if m.Module == "" {
			continue
		}
		if pkg != m.Module && !strings.HasPrefix(pkg, m.Module+"/") {
			continue
		}
		if len(m.Module) > len(best) {
			best = m.Module
		}
	}
	return best
}

// reportModuleCoverage writes a temporary profile containing just one module's
// coverage lines and runs "go tool cover -func" against it from that module's own
// directory, where its packages are resolvable.
func reportModuleCoverage(module ModuleInfo, mode string, moduleLines []string) error {
	tmpFile, err := os.CreateTemp("", "mage-x-cover-*.out")
	if err != nil {
		return fmt.Errorf("failed to create temp coverage file: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer func() {
		_ = os.Remove(tmpPath) //nolint:errcheck // best-effort cleanup of a temp file
	}()

	profile := mode + "\n" + strings.Join(moduleLines, "\n") + "\n"
	_, writeErr := tmpFile.WriteString(profile)
	closeErr := tmpFile.Close()
	if writeErr != nil {
		return fmt.Errorf("failed to write temp coverage file: %w", writeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("failed to close temp coverage file: %w", closeErr)
	}

	label := module.Relative
	if module.IsRoot {
		label = "(root)"
	}
	utils.Info("\n📦 %s:", label)
	return runCommandInModule(module, "go", "tool", "cover", "-func="+tmpPath)
}

// CoverHTML generates HTML coverage report
func (Test) CoverHTML() error {
	if !utils.FileExists("coverage.txt") {
		return errNoCoverageFile
	}

	// Check if this is a multi-module coverage file
	if isMultiModuleCoverage("coverage.txt") {
		utils.Warn("Cannot generate HTML coverage report for multi-module projects.")
		utils.Info("Coverage data is available in coverage.txt for external tools.")
		return nil
	}

	utils.Info("Generating HTML coverage report...")
	if err := GetRunner().RunCmd("go", "tool", "cover", "-html=coverage.txt", "-o=coverage.html"); err != nil {
		return fmt.Errorf("failed to generate HTML coverage report: %w", err)
	}

	utils.Success("Coverage report generated: coverage.html")

	// Try to open in browser
	if utils.CommandExists("open") {
		// Ignore error - best effort
		err := GetRunner().RunCmd("open", "coverage.html")
		_ = err // Best effort - ignore error
	} else if utils.CommandExists("xdg-open") {
		// Ignore error - best effort
		err := GetRunner().RunCmd("xdg-open", "coverage.html")
		_ = err // Best effort - ignore error
	}

	return nil
}

// coverageOutputForTag returns the canonical merged coverage filename for a
// single coverage pass. The untagged base suite — and the combined single-pass
// run, which compiles the untagged files alongside every tag — writes to the
// standard coverage.txt consumed by CoverReport and CI. An isolated per-tag pass
// writes to coverage_<tag>.txt so it cannot overwrite the base profile.
func coverageOutputForTag(buildTag string) string {
	if buildTag == "" {
		return "coverage.txt"
	}
	return fmt.Sprintf("coverage_%s.txt", buildTagFileToken(buildTag))
}

// finalizeCoverageProfiles consolidates the per-module coverage profiles produced
// by a single pass into one output file. Multiple profiles are merged and the
// per-module inputs removed; a lone profile is renamed. An empty input list is a
// no-op so callers may invoke it unconditionally.
func finalizeCoverageProfiles(coverageFiles []string, output string) {
	switch len(coverageFiles) {
	case 0:
		return
	case 1:
		src := coverageFiles[0] // #nosec G602 -- len==1 guard ensures index 0 is valid
		if src == output {
			return // already at the destination name
		}
		if err := os.Rename(src, output); err != nil {
			utils.Warn("Failed to rename coverage file: %v", err)
		}
	default:
		utils.Info("\nMerging coverage files...")
		if err := mergeCoverageFiles(coverageFiles, output); err != nil {
			utils.Warn("Failed to merge coverage files: %v", err)
			return
		}
		// Clean up the individual per-module inputs, but never delete the merged
		// destination in case it happens to share a name with one of them.
		for _, file := range coverageFiles {
			if file == output {
				continue
			}
			if err := os.Remove(file); err != nil {
				utils.Warn("Failed to remove coverage file %s: %v", file, err)
			}
		}
	}
}

// isMultiModuleCoverage checks if a coverage file contains packages from a nested
// Go module — any subdirectory with its own go.mod, such as a magefiles/ build-tool
// module. Module boundaries are discovered dynamically via findAllModules (the same
// discovery used to run tests per module) rather than matched against a hardcoded
// path, so this generalizes to any nested-module layout instead of only the
// .github/test-module fixture used by this repo's own tests.
func isMultiModuleCoverage(coverageFile string) bool {
	content, err := os.ReadFile(coverageFile) // #nosec G304 -- coverage file path is controlled
	if err != nil {
		utils.Debug("Failed to read coverage file: %v", err)
		return false
	}

	// Get the current module name
	currentModule, err := utils.GetModuleName()
	if err != nil {
		utils.Debug("Failed to get module name: %v", err)
		return false
	}
	utils.Debug("Current module: %s", currentModule)

	nestedModules, err := findAllModules()
	if err != nil {
		utils.Debug("Failed to discover modules: %v", err)
	}
	nestedPrefixes := make([]string, 0, len(nestedModules))
	for _, m := range nestedModules {
		if m.IsRoot || m.Module == "" || m.Module == currentModule {
			continue
		}
		nestedPrefixes = append(nestedPrefixes, m.Module)
	}

	// Check if any line contains a package path from a nested module
	lines := strings.Split(string(content), "\n")
	for _, line := range lines {
		if line == "" || strings.HasPrefix(line, "mode:") {
			continue
		}
		// Coverage lines start with the package path
		idx := strings.Index(line, ":")
		if idx <= 0 {
			continue
		}
		pkg := line[:idx]

		matchedNested := false
		for _, nested := range nestedPrefixes {
			if pkg == nested || strings.HasPrefix(pkg, nested+"/") {
				utils.Debug("Found package from nested module %s: %s", nested, pkg)
				matchedNested = true
				break
			}
		}
		if matchedNested {
			return true
		}

		if !strings.HasPrefix(pkg, currentModule) && strings.Contains(pkg, "/") {
			// Package from a module that wasn't discovered on disk (e.g. an
			// unusual layout or a profile generated elsewhere).
			utils.Debug("Found package from different module: %s", pkg)
			return true
		}
	}
	return false
}

// runFuzzWithOptions runs fuzz tests with configurable options from command-line args.
// This consolidates the common logic shared by Fuzz and FuzzShort methods.
func runFuzzWithOptions(opts fuzzOptions, argsList ...string) error {
	params := utils.ParseParams(argsList)
	ciParams, _ := getCIParams(argsList)

	config, err := GetConfig()
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}

	discoveredTags := displayTestHeader(opts.headerName, config)
	PrintCIBannerIfEnabled(ciParams, config)

	if config.Test.SkipFuzz {
		utils.Info("Fuzz tests skipped")
		return nil
	}

	packages := findFuzzPackages()
	if len(packages) == 0 {
		utils.Info("No fuzz tests found")
		return nil
	}

	fuzzTimeStr := utils.GetParam(params, "time", opts.defaultTime)
	fuzzTime, err := time.ParseDuration(fuzzTimeStr)
	if err != nil {
		return fmt.Errorf("invalid time parameter: %w", err)
	}

	ciEnabled := IsCIEnabled(ciParams, config)
	tagSets := testBuildTagPasses(config, discoveredTags)
	results, totalDuration := runFuzzTestsWithResultsCI(config, fuzzTime, packages, tagSets, ciEnabled)

	printCIFuzzSummaryIfEnabled(ciParams, config, results, totalDuration)
	writeFuzzCIResultsIfEnabled(ciParams, config, results, totalDuration)

	if err := fuzzResultsToError(results); err != nil {
		return fmt.Errorf("fuzz tests failed: %w", err)
	}

	utils.Success("%s", opts.successMessage)
	return nil
}

// runFuzzWithDuration runs fuzz tests with a specified duration.
// This consolidates the common logic shared by FuzzWithTime and FuzzShortWithTime methods.
func runFuzzWithDuration(fuzzTime time.Duration, opts fuzzOptions) error {
	utils.Header(opts.headerText)

	config, err := GetConfig()
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}

	PrintCIBannerIfEnabled(nil, config)

	if config.Test.SkipFuzz {
		utils.Info("Fuzz tests skipped")
		return nil
	}

	packages := findFuzzPackages()
	if len(packages) == 0 {
		utils.Info("No fuzz tests found")
		return nil
	}

	// These entry points print a plain header instead of displayTestHeader, so
	// discover the build tags without it.
	ciEnabled := IsCIEnabled(nil, config)
	tagSets := testBuildTagPasses(config, discoverTestBuildTags(config))
	results, totalDuration := runFuzzTestsWithResultsCI(config, fuzzTime, packages, tagSets, ciEnabled)

	printCIFuzzSummaryIfEnabled(nil, config, results, totalDuration)
	writeFuzzCIResultsIfEnabled(nil, config, results, totalDuration)

	if err := fuzzResultsToError(results); err != nil {
		return fmt.Errorf("fuzz tests failed: %w", err)
	}

	utils.Success("%s", opts.successMessage)
	return nil
}

// Fuzz runs fuzz tests with configurable time
func (Test) Fuzz(argsList ...string) error {
	return runFuzzWithOptions(fuzzOptions{
		headerName:     "fuzz",
		defaultTime:    "10s",
		successMessage: "Fuzz tests completed",
	}, argsList...)
}

// FuzzWithTime runs fuzz tests with specified duration
func (Test) FuzzWithTime(fuzzTime time.Duration) error {
	return runFuzzWithDuration(fuzzTime, fuzzOptions{
		headerText:     "Running Fuzz Tests",
		successMessage: "Fuzz tests completed",
	})
}

// FuzzShort runs fuzz tests with configurable time (default: 5s for quick feedback)
func (Test) FuzzShort(argsList ...string) error {
	return runFuzzWithOptions(fuzzOptions{
		headerName:     "fuzz-short",
		defaultTime:    "5s",
		successMessage: "Short fuzz tests completed",
	}, argsList...)
}

// FuzzShortWithTime runs fuzz tests with specified duration (optimized for quick feedback)
func (Test) FuzzShortWithTime(fuzzTime time.Duration) error {
	return runFuzzWithDuration(fuzzTime, fuzzOptions{
		headerText:     "Running Short Fuzz Tests",
		successMessage: "Short fuzz tests completed",
	})
}

// Bench runs benchmarks
func (Test) Bench(argsList ...string) error {
	return runBenchmarkWithOptions(benchmarkOptions{
		testType:         "benchmark",
		defaultBenchTime: "10s",
		logPrefix:        "Benchmarks",
	}, argsList...)
}

// BenchShort runs benchmarks with shorter duration for quick feedback
func (Test) BenchShort(argsList ...string) error {
	return runBenchmarkWithOptions(benchmarkOptions{
		testType:         "benchmark-short",
		defaultBenchTime: "1s",
		logPrefix:        "Short benchmarks",
	}, argsList...)
}

// Integration runs integration tests
func (Test) Integration() error {
	config, err := GetConfig()
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}

	displayTestHeader("integration", config)

	// Set integration test tag
	tags := config.Test.Tags
	if tags != "" {
		tags += ",integration"
	} else {
		tags = "integration"
	}

	args := []string{"test"}
	args = append(args, "-tags", tags)

	if config.Test.Verbose {
		args = append(args, "-v")
	}

	// Longer timeout for integration tests and don't run short tests
	args = append(args, "-timeout", LongTimeout, "-run", "Integration", "./...")

	start := time.Now()
	if err := GetRunner().RunCmd("go", args...); err != nil {
		return fmt.Errorf("integration tests failed: %w", err)
	}

	utils.Success("Integration tests passed in %s", utils.FormatDuration(time.Since(start)))
	return nil
}

// CI runs the CI test suite
func (Test) CI() error {
	utils.Header("Running CI Test Suite")

	// Set CI environment
	if err := os.Setenv("CI", "true"); err != nil {
		return fmt.Errorf("failed to set CI environment: %w", err)
	}

	// Run tests with race detector and coverage
	return Test{}.CoverRace()
}

// Parallel runs tests in parallel (faster for large repos)
func (Test) Parallel() error {
	utils.Header("Running Tests in Parallel")

	config, err := GetConfig()
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}

	// Force parallel execution
	parallel := getCPUCount()

	args := []string{"test", "-p", fmt.Sprintf("%d", parallel)}

	if config.Test.Verbose {
		args = append(args, "-v")
	}

	if config.Test.Tags != "" {
		args = append(args, "-tags", config.Test.Tags)
	}

	args = append(args, "./...")

	start := time.Now()
	utils.Info("Running tests with %d parallel workers", parallel)

	if err := GetRunner().RunCmd("go", args...); err != nil {
		return fmt.Errorf("parallel tests failed: %w", err)
	}

	utils.Success("Parallel tests passed in %s", utils.FormatDuration(time.Since(start)))
	return nil
}

// NoLint runs tests without linting
func (Test) NoLint() error {
	utils.Header("Running Tests (No Lint)")

	config, err := GetConfig()
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}

	// Run unit tests without linting
	args := buildTestArgs(config, false, false)

	// Force parallel execution
	parallel := getCPUCount()
	args = append(args, "-p", fmt.Sprintf("%d", parallel), "./...")

	start := time.Now()
	if err := GetRunner().RunCmd("go", args...); err != nil {
		return fmt.Errorf("tests failed: %w", err)
	}

	utils.Success("Tests passed in %s", utils.FormatDuration(time.Since(start)))
	return nil
}

// CINoRace runs CI tests without race detector
func (Test) CINoRace() error {
	utils.Header("Running CI Test Suite (No Race)")

	// Set CI environment
	if err := os.Setenv("CI", "true"); err != nil {
		return fmt.Errorf("failed to set CI environment: %w", err)
	}

	// Run tests with coverage only (no race)
	return Test{}.Cover()
}

// Helper functions

// displayTestHeader displays test header with build tag information if auto-discovery is enabled
// formatBool returns a checkmark or X for boolean values
func formatBool(value bool) string {
	if value {
		return "✓"
	}
	return "✗"
}

// getEnvWithDefault gets an environment variable with a fallback value
func getEnvWithDefault(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

// formatDuration formats timeout values nicely
func formatDuration(duration string) string {
	if duration == "" {
		return "default"
	}
	return duration
}

// truncateList truncates a string slice to a maximum length with ellipsis
func truncateList(items []string, maxLength int) string {
	if len(items) == 0 {
		return "none"
	}

	joined := strings.Join(items, ", ")
	if len(joined) <= maxLength {
		return joined
	}

	// Find how many items we can fit
	result := ""
	for _, item := range items {
		candidate := result
		if candidate != "" {
			candidate += ", "
		}
		candidate += item

		if len(candidate)+4 > maxLength { // +4 for " ..."
			if result == "" {
				// Even first item is too long, truncate it
				return item[:maxLength-3] + "..."
			}
			return result + " ..."
		}
		result = candidate
	}
	return result
}

func displayTestHeader(testType string, config *Config) []string {
	// Discover build tags early for display
	var discoveredTags []string
	var buildTagsInfo string

	if config.Test.AutoDiscoverBuildTags {
		discoveredTags, buildTagsInfo = processBuildTagAutoDiscovery(config)
	} else {
		buildTagsInfo = fmt.Sprintf("Auto-Discovery: %s • Manual Tags: %s", formatBool(false),
			getEnvWithDefault("MAGE_X_BUILD_TAGS", "none"))
	}

	// Get module information
	modules, err := findAllModules()
	var moduleList string
	var excludedModules, activeModules []string
	if err != nil {
		moduleList = "Error loading modules"
	} else {
		moduleNames := make([]string, len(modules))
		for i, mod := range modules {
			modName := mod.Name
			if mod.IsRoot {
				modName = fmt.Sprintf("%s (main)", mod.Name)
			}
			moduleNames[i] = modName

			// Separate modules into excluded vs active lists
			if shouldExcludeModule(mod, config) {
				excludedModules = append(excludedModules, modName)
			} else {
				activeModules = append(activeModules, modName)
			}
		}
		moduleList = truncateList(moduleNames, 80)
	}

	// Get timeout from config only
	timeout := formatDuration(config.Test.Timeout)

	// Calculate effective values based on test type
	effectiveRace := config.Test.Race
	effectiveCover := config.Test.Cover
	effectiveShort := config.Test.Short

	switch testType {
	case "race":
		effectiveRace = true // Race tests always enable race detection
	case "coverage":
		effectiveCover = true // Coverage tests always enable coverage
	case "coverage+race":
		effectiveRace = true // Coverage+race enables both
		effectiveCover = true
	case "short":
		effectiveShort = true // Short tests enable short mode
	}

	// Coverage information from config
	coverMode := config.Test.CoverMode
	if coverMode == "" {
		coverMode = "atomic"
	}

	// Display clean header using utils.Print to avoid [INFO] prefixes
	utils.Println(fmt.Sprintf("Running %s Tests", titleCase(testType)))
	utils.Println(strings.Repeat("━", 60))

	utils.Println("\nTest Configuration:")
	utils.Print("  Timeout: %s • Race: %s • Cover: %s • Verbose: %s • Parallel: %d\n",
		timeout, formatBool(effectiveRace), formatBool(effectiveCover),
		formatBool(config.Test.Verbose), config.Test.Parallel)
	utils.Print("  Coverage Mode: %s • Shuffle: %s • Short: %s\n",
		coverMode, formatBool(config.Test.Shuffle), formatBool(effectiveShort))

	utils.Println("\nBuild Tags:")
	utils.Print("  %s\n", buildTagsInfo)

	utils.Println("\nModules:")
	if len(modules) == 0 {
		utils.Println("  No modules found")
	} else {
		utils.Print("  %d found: %s\n", len(modules), moduleList)

		// Show breakdown if modules are excluded
		if len(excludedModules) > 0 {
			excludedList := truncateList(excludedModules, 80)
			activeList := truncateList(activeModules, 80)
			utils.Print("  %d excluded: %s\n", len(excludedModules), excludedList)
			utils.Print("  %d active: %s\n", len(activeModules), activeList)
		}
	}

	utils.Println(strings.Repeat("━", 60))

	return discoveredTags
}

// processBuildTagAutoDiscovery handles build tag auto-discovery logic
func processBuildTagAutoDiscovery(config *Config) ([]string, string) {
	tags, err := utils.DiscoverBuildTagsFromCurrentDir(config.Test.AutoDiscoverBuildTagsExclude)
	if err != nil {
		return nil, fmt.Sprintf("Auto-Discovery: %s | Error: %v", formatBool(true), err)
	}

	if len(tags) == 0 {
		return nil, fmt.Sprintf("Auto-Discovery: %s | Found: none", formatBool(true))
	}

	excluded := truncateList(config.Test.AutoDiscoverBuildTagsExclude, 40)
	testTargets := make([]string, 0, 1+len(tags))
	if config.Test.CombineBuildTags {
		// Single combined pass: the untagged files run alongside all tags.
		testTargets = append(testTargets, "combined("+strings.Join(tags, "+")+")")
	} else {
		testTargets = append(testTargets, "base")
		testTargets = append(testTargets, tags...)
	}

	// Show count and full list of discovered tags (or reasonable truncation)
	var foundDisplay string
	if len(tags) <= 10 {
		// Show all tags if there are 10 or fewer
		foundDisplay = fmt.Sprintf("%d tags: [%s]", len(tags), strings.Join(tags, ", "))
	} else {
		// Show count and truncated list for larger sets
		foundDisplay = fmt.Sprintf("%d tags: [%s]", len(tags), truncateList(tags, 80))
	}

	buildTagsInfo := fmt.Sprintf("Auto-Discovery: %s | Found: %s", formatBool(true), foundDisplay)

	if len(config.Test.AutoDiscoverBuildTagsExclude) > 0 {
		buildTagsInfo += fmt.Sprintf("\n  Excluded: [%s]", excluded)
		buildTagsInfo += fmt.Sprintf("\n  Testing: [%s]", truncateList(testTargets, 80))
	} else {
		buildTagsInfo += fmt.Sprintf("\n  Testing: [%s]", truncateList(testTargets, 80))
	}

	return tags, buildTagsInfo
}

// titleCase converts the first character to uppercase (replacement for deprecated strings.Title)
func titleCase(s string) string {
	if s == "" {
		return s
	}
	runes := []rune(s)
	runes[0] = unicode.ToUpper(runes[0])
	return string(runes)
}

// buildTagFileToken converts a build tag value into a filename-safe token.
// In combined mode buildTag is a comma-joined list (e.g. "unit,integration"),
// so collapse the commas to underscores to keep coverage filenames clean.
func buildTagFileToken(buildTag string) string {
	return strings.ReplaceAll(buildTag, ",", "_")
}

// splitBuildTags splits a -tags value into its individual tags. Go takes a
// comma-separated list, and older configurations use spaces, so both count as
// separators.
func splitBuildTags(tags string) []string {
	return strings.FieldsFunc(tags, func(r rune) bool {
		return r == ',' || unicode.IsSpace(r)
	})
}

// mergeBuildTags returns the ordered union of the given -tags values as one
// comma-separated list: every tag appears once, where it is first seen.
func mergeBuildTags(tagLists ...string) string {
	seen := make(map[string]bool)
	var merged []string
	for _, list := range tagLists {
		for _, tag := range splitBuildTags(list) {
			if seen[tag] {
				continue
			}
			seen[tag] = true
			merged = append(merged, tag)
		}
	}
	return strings.Join(merged, ",")
}

// buildTagSetKey identifies a -tags value by the set of tags it enables, so
// "unit,e2e" and "e2e unit" compare equal.
func buildTagSetKey(tags string) string {
	set := splitBuildTags(tags)
	slices.Sort(set)
	return strings.Join(slices.Compact(set), ",")
}

// buildTagPasses returns the -tags values to run, one per pass, in order and
// without duplicate tag sets. An empty value is a pass without -tags.
//
//   - No discovered tags: one pass with testTags (test.tags).
//   - Combined mode: one pass with every discovered tag plus testTags.
//   - Per-tag mode: a base pass with testTags, then one pass per discovered
//     tag merged with testTags.
func buildTagPasses(testTags string, discovered []string, combine bool) []string {
	if len(discovered) == 0 {
		return []string{testTags}
	}
	if combine {
		return []string{mergeBuildTags(strings.Join(discovered, ","), testTags)}
	}

	passes := []string{testTags}
	seen := map[string]bool{buildTagSetKey(testTags): true}
	for _, tag := range discovered {
		pass := mergeBuildTags(tag, testTags)
		key := buildTagSetKey(pass)
		if seen[key] {
			continue
		}
		seen[key] = true
		passes = append(passes, pass)
	}
	return passes
}

// testBuildTagPasses applies buildTagPasses to the test configuration. The
// discovered tags only count when auto-discovery is enabled.
func testBuildTagPasses(config *Config, discovered []string) []string {
	if !config.Test.AutoDiscoverBuildTags {
		discovered = nil
	}
	return buildTagPasses(config.Test.Tags, discovered, config.Test.CombineBuildTags)
}

// discoverTestBuildTags runs build tag auto-discovery for commands that do not
// print the test header. It returns nil when discovery is disabled, finds no
// tags, or fails; a failure is logged as a warning.
func discoverTestBuildTags(config *Config) []string {
	if !config.Test.AutoDiscoverBuildTags {
		return nil
	}
	tags, err := utils.DiscoverBuildTagsFromCurrentDir(config.Test.AutoDiscoverBuildTagsExclude)
	if err != nil {
		utils.Warn("Build tag auto-discovery failed: %v", err)
		return nil
	}
	if len(tags) > 0 {
		utils.Info("Discovered build tags: %s", strings.Join(tags, ", "))
	}
	return tags
}

// tagsFlag returns the -tags flag for a pass, or nothing for a pass without tags.
func tagsFlag(tags string) []string {
	if tags == "" {
		return nil
	}
	return []string{"-tags", tags}
}

// getTagInfo returns formatted tag information string
func getTagInfo(buildTag string) string {
	if buildTag != "" {
		return fmt.Sprintf(" with tag '%s'", buildTag)
	}
	return ""
}

// handleCoverageFileMove moves coverage file to root directory and updates coverage files list
func handleCoverageFileMove(module ModuleInfo, coverFile string, coverageFiles *[]string) {
	srcPath := filepath.Join(module.Path, coverFile)
	dstPath := coverFile
	if utils.FileExists(srcPath) {
		if err := os.Rename(srcPath, dstPath); err != nil {
			utils.Warn("Failed to move coverage file for %s: %v", module.Relative, err)
		} else {
			*coverageFiles = append(*coverageFiles, coverFile)
		}
	}
}

// runTestsWithBuildTagDiscoveryTags runs tests with pre-discovered build tags
//
//nolint:unparam // testType kept for API consistency with WithRunner variant, even though currently only called with "unit"
func runTestsWithBuildTagDiscoveryTags(config *Config, modules []ModuleInfo, additionalArgs []string, testType string, discoveredTags []string) error {
	return runTestsWithBuildTagDiscoveryTagsWithRunner(config, modules, false, additionalArgs, testType, discoveredTags, GetRunner())
}

// runTestsWithBuildTagDiscoveryTagsWithRunner runs tests with pre-discovered build tags using provided runner
func runTestsWithBuildTagDiscoveryTagsWithRunner(config *Config, modules []ModuleInfo, race bool, additionalArgs []string, testType string, discoveredTags []string, runner CommandRunner) error {
	if !config.Test.AutoDiscoverBuildTags || len(discoveredTags) == 0 {
		// Run tests normally without build tag discovery
		return runTestsForModulesWithRunner(config, modules, race, false, additionalArgs, testType, "", runner)
	}

	// Combined mode: a single pass enabling every discovered tag at once. Go
	// build tags are additive, so this compiles the untagged files alongside
	// all tagged files and runs the suite exactly once instead of re-running
	// the base tests for every tag.
	if config.Test.CombineBuildTags {
		combined := strings.Join(discoveredTags, ",")
		utils.Info("Running %s tests with combined build tags: %s", testType, combined)
		if err := runTestsForModulesWithRunner(config, modules, race, false, additionalArgs, testType, combined, runner); err != nil {
			return fmt.Errorf("tests with combined tags '%s' failed: %w", combined, err)
		}
		return nil
	}

	// Per-tag mode: run base tests (no build tags) then one pass per tag. This
	// re-runs the untagged tests once per tag but isolates mutually exclusive
	// tags that cannot be enabled together.
	utils.Info("Running %s tests without build tags", testType)
	if err := runTestsForModulesWithRunner(config, modules, race, false, additionalArgs, testType, "", runner); err != nil {
		return fmt.Errorf("base tests failed: %w", err)
	}

	// Run tests for each discovered build tag
	for _, tag := range discoveredTags {
		utils.Info("Running %s tests with build tag: %s", testType, tag)
		if err := runTestsForModulesWithRunner(config, modules, race, false, additionalArgs, testType, tag, runner); err != nil {
			return fmt.Errorf("tests with tag '%s' failed: %w", tag, err)
		}
	}

	return nil
}

// runCoverageTestsWithBuildTagDiscoveryTags runs coverage tests with pre-discovered build tags
func runCoverageTestsWithBuildTagDiscoveryTags(config *Config, modules []ModuleInfo, race bool, additionalArgs, discoveredTags []string) error {
	return runCoverageTestsWithBuildTagDiscoveryTagsWithRunner(config, modules, race, additionalArgs, discoveredTags, GetRunner())
}

// runCoverageTestsWithBuildTagDiscoveryTagsWithRunner runs coverage tests with pre-discovered build tags using provided runner
func runCoverageTestsWithBuildTagDiscoveryTagsWithRunner(config *Config, modules []ModuleInfo, race bool, additionalArgs, discoveredTags []string, runner CommandRunner) error {
	if !config.Test.AutoDiscoverBuildTags || len(discoveredTags) == 0 {
		// Run coverage tests normally without build tag discovery
		return runCoverageTestsForModulesWithRunner(config, modules, race, additionalArgs, "", coverageOutputForTag(""), runner)
	}

	if config.Test.CombineBuildTags {
		// Combined mode: a single coverage pass enabling every discovered tag.
		// See runTestsWithBuildTagDiscoveryTagsWithRunner for the rationale. The
		// pass runs with -tags set but the merged profile is the whole suite, so it
		// is written to the canonical coverage.txt rather than a tag-named file.
		combined := strings.Join(discoveredTags, ",")
		utils.Info("Running coverage tests with combined build tags: %s", combined)
		if err := runCoverageTestsForModulesWithRunner(config, modules, race, additionalArgs, combined, "coverage.txt", runner); err != nil {
			return fmt.Errorf("coverage tests with combined tags '%s' failed: %w", combined, err)
		}
		if utils.FileExists("coverage.txt") {
			return Test{}.CoverReport()
		}
		return nil
	}

	// Run base coverage tests (no build tags)
	utils.Info("Running coverage tests without build tags")
	if err := runCoverageTestsForModulesWithRunner(config, modules, race, additionalArgs, "", coverageOutputForTag(""), runner); err != nil {
		return fmt.Errorf("base coverage tests failed: %w", err)
	}

	// Run coverage tests for each discovered build tag
	for _, tag := range discoveredTags {
		utils.Info("Running coverage tests with build tag: %s", tag)
		if err := runCoverageTestsForModulesWithRunner(config, modules, race, additionalArgs, tag, coverageOutputForTag(tag), runner); err != nil {
			return fmt.Errorf("coverage tests with tag '%s' failed: %w", tag, err)
		}
	}

	// Show final coverage summary
	if utils.FileExists("coverage.txt") {
		return Test{}.CoverReport()
	}
	return nil
}

// runCoverageTestsForModulesWithRunner runs coverage tests for all modules using the
// provided runner. buildTag drives the -tags flag and the per-module temp profile
// names; coverageOutput is the canonical filename the merged profile is written to.
// They are independent: the combined pass runs with buildTag set but still writes to
// the standard coverage.txt.
func runCoverageTestsForModulesWithRunner(config *Config, modules []ModuleInfo, race bool, additionalArgs []string, buildTag, coverageOutput string, runner CommandRunner) error {
	if config == nil {
		return errConfigNil
	}

	totalStart := time.Now()
	var moduleErrors []moduleError
	var coverageFiles []string

	tagSuffix := ""
	if buildTag != "" {
		tagSuffix = fmt.Sprintf("_%s", buildTagFileToken(buildTag))
	}

	// Filter modules based on exclusion configuration
	filteredModules := filterModulesForProcessing(modules, config, "coverage tests")
	if len(filteredModules) == 0 {
		utils.Warn("No modules to test after exclusions")
		return nil
	}

	// Run tests for each module
	for i, module := range filteredModules {
		tagInfo := ""
		if buildTag != "" {
			tagInfo = fmt.Sprintf(" (tag: %s)", buildTag)
		}
		displayModuleHeader(module, fmt.Sprintf("Running coverage tests%s", tagInfo))

		moduleStart := time.Now()

		// Create unique coverage file name for each module
		coverFile := fmt.Sprintf("coverage_%d%s.txt", i, tagSuffix)
		if module.Relative != "." {
			// Use sanitized path for coverage file name
			sanitized := strings.ReplaceAll(module.Relative, "/", "_")
			coverFile = fmt.Sprintf("coverage_%s%s.txt", sanitized, tagSuffix)
		}

		// Build test args with the pass's build tags if specified
		var testArgs []string
		if buildTag != "" {
			// Merge the discovered build tags with the configured test.tags
			tempConfig := *config
			tempConfig.Test.Tags = mergeBuildTags(buildTag, config.Test.Tags)
			testArgs = buildTestArgs(&tempConfig, race, true, additionalArgs...)
		} else {
			testArgs = buildTestArgs(config, race, true, additionalArgs...)
		}

		testArgs = append(testArgs, "-coverprofile="+coverFile)
		if race {
			testArgs = append(testArgs, "-covermode=atomic") // atomic is required with race
		} else {
			testArgs = append(testArgs, "-covermode="+config.Test.CoverMode)
		}

		if len(config.Test.CoverPkg) > 0 {
			testArgs = append(testArgs, "-coverpkg="+strings.Join(config.Test.CoverPkg, ","))
		}

		testArgs = append(testArgs, "./...")

		// Run tests in module directory using provided runner
		err := runCommandInModuleWithRunner(module, runner, "go", testArgs...)

		tagInfo = getTagInfo(buildTag)
		if err != nil {
			moduleErrors = append(moduleErrors, moduleError{Module: module, Error: err})
		} else {
			handleCoverageFileMove(module, coverFile, &coverageFiles)
		}
		displayModuleCompletionWithSuffix(module, "Coverage tests", tagInfo, moduleStart, err)
	}

	// Consolidate the per-module profiles into the canonical output filename.
	finalizeCoverageProfiles(coverageFiles, coverageOutput)

	// Report overall results
	tagInfo := getTagInfo(buildTag)
	if len(moduleErrors) > 0 {
		utils.Error("Coverage tests%s failed in %d/%d modules", tagInfo, len(moduleErrors), len(filteredModules))
		return formatModuleErrors(moduleErrors)
	}

	displayOverallCompletionWithOptions(OverallCompletionOptions{
		Operation: "coverage tests",
		Suffix:    tagInfo,
		Verb:      "passed",
		StartTime: totalStart,
	})
	return nil
}

// runTestsForModulesWithRunner runs tests for all modules with the specified configuration using provided runner
//
//nolint:unparam // cover parameter is used by buildTestArgs; all callers currently pass false but API preserved for consistency
func runTestsForModulesWithRunner(config *Config, modules []ModuleInfo, race, cover bool, additionalArgs []string, testType, buildTag string, runner CommandRunner) error {
	if config == nil {
		return errConfigNil
	}

	var moduleErrors []moduleError
	totalStart := time.Now()

	// Filter modules based on exclusion configuration
	filteredModules := filterModulesForProcessing(modules, config, testType+" tests")
	if len(filteredModules) == 0 {
		utils.Warn("No modules to test after exclusions")
		return nil
	}

	for _, module := range filteredModules {
		if err := runtimectx.CheckCanceled(); err != nil {
			return fmt.Errorf("tests canceled: %w", err)
		}
		tagSuffix := ""
		if buildTag != "" {
			tagSuffix = fmt.Sprintf(" (tag: %s)", buildTag)
		}
		displayModuleHeader(module, fmt.Sprintf("Running %s tests%s", testType, tagSuffix))

		moduleStart := time.Now()

		// Build test args with the pass's build tags if specified
		var testArgs []string
		if buildTag != "" {
			// Merge the discovered build tags with the configured test.tags
			tempConfig := *config
			tempConfig.Test.Tags = mergeBuildTags(buildTag, config.Test.Tags)
			testArgs = buildTestArgs(&tempConfig, race, cover, additionalArgs...)
		} else {
			testArgs = buildTestArgs(config, race, cover, additionalArgs...)
		}

		if testType == "unit" || testType == "short" {
			testArgs = append(testArgs, "-short")
		}
		testArgs = append(testArgs, "./...")

		// Run tests in module directory using provided runner
		err := runCommandInModuleWithRunner(module, runner, "go", testArgs...)

		tagInfo := getTagInfo(buildTag)
		if err != nil {
			moduleErrors = append(moduleErrors, moduleError{Module: module, Error: err})
		}
		displayModuleCompletionWithSuffix(module, titleCase(testType)+" tests", tagInfo, moduleStart, err)
	}

	// Report overall results
	tagInfo := getTagInfo(buildTag)
	if len(moduleErrors) > 0 {
		utils.Error("%s tests%s failed in %d/%d modules", titleCase(testType), tagInfo, len(moduleErrors), len(filteredModules))
		return formatModuleErrors(moduleErrors)
	}

	displayOverallCompletionWithOptions(OverallCompletionOptions{
		Operation: testType + " tests",
		Suffix:    tagInfo,
		Verb:      "passed",
		StartTime: totalStart,
	})
	return nil
}

// parseSafeTestArgs parses and validates safe test arguments
func parseSafeTestArgs(args []string) ([]string, error) {
	var safeArgs []string

	// Define allowed flags for security
	allowedFlags := map[string]bool{
		"-json":      true,
		"-v":         true,
		"-count":     true,
		"-cpu":       true,
		"-parallel":  true,
		"-shuffle":   true,
		"-failfast":  true,
		"-vet":       true,
		"-run":       true,
		"-bench":     true,
		"-benchmem":  true,
		"-benchtime": true,
		"-short":     true,
		"-timeout":   true,
		"-race":      true,
		"-cover":     true,
		"-covermode": true,
		"-coverpkg":  true,
		"-tags":      true,
	}

	for i := 0; i < len(args); i++ {
		arg := args[i]

		// Handle flags with values (like -count=5 or -count 5)
		if strings.Contains(arg, "=") {
			parts := strings.SplitN(arg, "=", 2)
			flagName := parts[0]
			if !allowedFlags[flagName] {
				return nil, fmt.Errorf("%w: %s", errFlagNotAllowed, flagName)
			}
			safeArgs = append(safeArgs, arg)
		} else if allowedFlags[arg] {
			safeArgs = append(safeArgs, arg)

			// Check if this flag expects a value (next argument)
			flagsWithValues := map[string]bool{
				"-count": true, "-cpu": true, "-parallel": true, "-vet": true,
				"-run": true, "-bench": true, "-benchtime": true, "-timeout": true,
				"-covermode": true, "-coverpkg": true, "-tags": true,
			}

			if flagsWithValues[arg] && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++ // Skip the next argument (it's the value)
				safeArgs = append(safeArgs, args[i])
			}
		} else if strings.HasPrefix(arg, "-") {
			return nil, fmt.Errorf("%w: %s", errFlagNotAllowed, arg)
		} else {
			// Non-flag arguments are allowed (like package paths)
			safeArgs = append(safeArgs, arg)
		}
	}

	return safeArgs, nil
}

// buildTestArgs builds common test arguments with optional additional args
func buildTestArgs(cfg *Config, race, cover bool, additionalArgs ...string) []string {
	args := []string{"test"}

	if cfg.Test.Parallel > 0 {
		args = append(args, "-p", fmt.Sprintf("%d", cfg.Test.Parallel))
	}

	if cfg.Test.Verbose {
		args = append(args, "-v")
	}

	if cfg.Test.Timeout != "" {
		args = append(args, "-timeout", cfg.Test.Timeout)
	}

	if cfg.Test.Tags != "" {
		args = append(args, "-tags", cfg.Test.Tags)
	}

	if race || cfg.Test.Race {
		args = append(args, "-race")
	}

	if cover || cfg.Test.Cover {
		args = append(args, "-cover")
	}

	// Add additional arguments if provided
	if len(additionalArgs) > 0 {
		safeArgs, err := parseSafeTestArgs(additionalArgs)
		if err != nil {
			// Log warning but continue - better to run tests without unsafe args than fail
			fmt.Printf("Warning: %v. Ignoring unsafe arguments.\n", err)
		} else {
			// Check if user provided timeout in additional args to avoid duplicates
			userHasTimeout := hasTimeoutFlag(safeArgs)
			if userHasTimeout {
				// Remove config timeout if user provided one
				args = removeTimeoutFlag(args)
			}
			args = append(args, safeArgs...)
		}
	}

	return args
}

// buildTestArgsWithOverrides builds test arguments with explicit overrides for race and cover
// When raceOverride or coverOverride are not nil, they take precedence over config defaults
func buildTestArgsWithOverrides(cfg *Config, raceOverride, coverOverride *bool, additionalArgs ...string) []string {
	args := []string{"test"}

	if cfg.Test.Parallel > 0 {
		args = append(args, "-p", fmt.Sprintf("%d", cfg.Test.Parallel))
	}

	if cfg.Test.Verbose {
		args = append(args, "-v")
	}

	if cfg.Test.Timeout != "" {
		args = append(args, "-timeout", cfg.Test.Timeout)
	}

	if cfg.Test.Tags != "" {
		args = append(args, "-tags", cfg.Test.Tags)
	}

	// Handle race flag with explicit override
	useRace := cfg.Test.Race
	if raceOverride != nil {
		useRace = *raceOverride
	}
	if useRace {
		args = append(args, "-race")
	}

	// Handle cover flag with explicit override
	useCover := cfg.Test.Cover
	if coverOverride != nil {
		useCover = *coverOverride
	}
	if useCover {
		args = append(args, "-cover")
	}

	// Add additional arguments if provided
	if len(additionalArgs) > 0 {
		safeArgs, err := parseSafeTestArgs(additionalArgs)
		if err != nil {
			// Log warning but continue - better to run tests without unsafe args than fail
			fmt.Printf("Warning: %v. Ignoring unsafe arguments.\n", err)
		} else {
			// Check if user provided timeout in additional args to avoid duplicates
			userHasTimeout := hasTimeoutFlag(safeArgs)
			if userHasTimeout {
				// Remove config timeout if user provided one
				args = removeTimeoutFlag(args)
			}
			args = append(args, safeArgs...)
		}
	}

	return args
}

// findFuzzPackages finds packages containing fuzz tests in the current directory.
// This is a convenience wrapper around findFuzzPackagesInDir.
func findFuzzPackages() []string {
	return findFuzzPackagesInDir(".")
}

// findFuzzPackagesInDir discovers packages containing fuzz tests using native Go.
// This replaces the previous grep-based implementation to ensure cross-platform
// compatibility (BSD grep vs GNU grep behavior differs, Windows lacks grep).
// The dir parameter specifies the root directory to search (use "." for current directory).
func findFuzzPackagesInDir(dir string) []string {
	// fuzzFuncPattern matches "func Fuzz" at the start of a line in Go test files
	fuzzFuncPattern := []byte("\nfunc Fuzz")
	packageMap := make(map[string]bool)

	module, err := utils.GetModuleNameInDir(dir)
	if err != nil {
		// If we can't get module name, we can't construct package paths
		return nil
	}

	// Walk directory tree looking for *_test.go files with fuzz tests
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil //nolint:nilerr // Skip directories we can't access silently
		}

		// Skip hidden directories and vendor (but not the root directory)
		if d.IsDir() {
			name := d.Name()
			// Skip vendor, testdata, and hidden directories (names starting with .)
			// BUT don't skip "." or ".." as they're special path components
			if name == "vendor" || name == "testdata" || (len(name) > 1 && name[0] == '.') {
				return filepath.SkipDir
			}
			return nil
		}

		// Only check *_test.go files
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}

		// Read file and check for fuzz test pattern
		// G304 safe: path comes from filepath.WalkDir on local project directory
		content, readErr := os.ReadFile(path) //nolint:gosec // G304 safe - path from trusted WalkDir traversal
		if readErr != nil {
			return nil //nolint:nilerr // Skip unreadable files silently
		}

		// Check for "func Fuzz" pattern (prefixed with newline to match line start)
		// Also check at file start in case func Fuzz is first in file
		if bytes.Contains(content, fuzzFuncPattern) || bytes.HasPrefix(content, []byte("func Fuzz")) {
			// Get relative path from the search directory
			relPath, relErr := filepath.Rel(dir, path)
			if relErr != nil {
				relPath = path // Fallback to original path if Rel fails
			}
			pkgDir := filepath.Dir(relPath)

			// Handle root directory case
			if pkgDir == "." {
				packageMap[module] = true
			} else {
				packageMap[filepath.Join(module, pkgDir)] = true
			}
		}

		return nil
	})
	if err != nil {
		return nil
	}

	packages := make([]string, 0, len(packageMap))
	for pkg := range packageMap {
		packages = append(packages, pkg)
	}

	return packages
}

// runFuzzTestsWithResultsCI runs fuzz tests with optional CI output capture.
// When ciEnabled is true, stdout is captured for text parsing to extract detailed failure info.
//
// This function implements smart timeout calculation that accounts for Go's two-phase fuzz testing:
//  1. Baseline gathering - runs ALL seed corpus entries before fuzzing starts
//  2. Fuzzing - the actual -fuzztime duration
//
// The timeout is calculated as: fuzzTime + (seedCount * overheadPerSeed) + buffer
//
// tagSets are the -tags values to list and run the targets with (see
// buildTagPasses); each target is listed, warmed up, and fuzzed under the
// first tag set that lists it.
func runFuzzTestsWithResultsCI(config *Config, fuzzTime time.Duration, packages, tagSets []string, ciEnabled bool) ([]fuzzTestResult, time.Duration) {
	startTime := time.Now()
	var results []fuzzTestResult

	if len(tagSets) == 0 {
		tagSets = []string{config.Test.Tags}
	}

	for _, pkg := range packages {
		if runtimectx.CheckCanceled() != nil {
			return results, time.Since(startTime)
		}
		for _, group := range listFuzzTargets(pkg, tagSets) {
			results = append(results, runFuzzTargetGroup(config, fuzzTime, pkg, group, ciEnabled)...)
		}
	}

	return results, time.Since(startTime)
}

// fuzzTargetGroup holds the fuzz targets of one package that run with the same
// -tags value.
type fuzzTargetGroup struct {
	Tags  string
	Tests []string
}

// fuzzListArgs returns the go arguments that list the fuzz targets in pkg.
func fuzzListArgs(pkg, tags string) []string {
	args := append([]string{"test"}, tagsFlag(tags)...)
	return append(args, "-list", "^Fuzz", pkg)
}

// fuzzWarmupArgs returns the go arguments that warm the build cache for pkg.
// They share every flag that affects the build with fuzzRunArgs, -tags
// included, so the real run reuses the warmed build instead of compiling again.
func fuzzWarmupArgs(pkg, firstFuzzTest, tags string) []string {
	args := append([]string{"test"}, tagsFlag(tags)...)
	return append(args, "-run=^$", fmt.Sprintf("-fuzz=^%s$", firstFuzzTest), "-fuzztime=1x", pkg)
}

// fuzzRunArgs returns the go arguments that fuzz one target.
//
// timeout is passed to Go's test framework and controls the test-level
// deadline (system 1). Go's fuzzer also creates a separate internal context
// tied to -fuzztime for worker coordination (system 2) that mage-x cannot
// control. If a fuzz function does expensive work on large inputs, that
// internal deadline may expire independently — see DiagnoseFuzzContextDeadline
// for detection.
func fuzzRunArgs(pkg, test, tags, fuzzTime string, timeout time.Duration, verbose bool) []string {
	args := append([]string{"test"}, tagsFlag(tags)...)
	args = append(args, "-run=^$", fmt.Sprintf("-fuzz=^%s$", test), "-fuzztime", fuzzTime, "-timeout", timeout.String())
	if verbose {
		args = append(args, "-v")
	}
	return append(args, pkg)
}

// listFuzzTargets lists the fuzz targets in pkg once per tag set and returns
// them grouped by tag set, in tag set order. Each target goes to the first tag
// set that lists it, so a target that builds under several sets runs once (in
// per-tag mode the base pass lists every untagged target).
//
// A warning is logged when the listing fails under every tag set. A package
// that lists no targets is skipped quietly, because findFuzzPackagesInDir is a
// text search and also matches "func Fuzz" inside string fixtures.
func listFuzzTargets(pkg string, tagSets []string) []fuzzTargetGroup {
	seen := make(map[string]bool)
	groups := make([]fuzzTargetGroup, 0, len(tagSets))
	listed := false
	failure := ""

	for _, tags := range tagSets {
		output, err := GetRunner().RunCmdOutput("go", fuzzListArgs(pkg, tags)...)
		if err != nil {
			if failure == "" {
				failure = fuzzListFailureLine(output, err)
			}
			continue
		}
		listed = true

		group := fuzzTargetGroup{Tags: tags}
		for _, test := range strings.Split(strings.TrimSpace(output), "\n") {
			if !strings.HasPrefix(test, "Fuzz") || seen[test] {
				continue
			}
			seen[test] = true
			group.Tests = append(group.Tests, test)
		}
		if len(group.Tests) > 0 {
			groups = append(groups, group)
		}
	}

	if !listed && len(tagSets) > 0 {
		utils.Warn("Skipping fuzz tests in %s: go test -list failed: %s", pkg, failure)
	}
	return groups
}

// fuzzListFailureLine returns the first line that explains why `go test -list`
// failed, such as "build constraints exclude all Go files in ..." or a compile
// error. The runner reports a failure as a "command failed [...]: exit status 1"
// line followed by the command's output, so the first line of output is
// preferred, skipping the "# <package>" line go prints before compile errors.
func fuzzListFailureLine(output string, err error) string {
	errLines := strings.Split(strings.TrimSpace(err.Error()), "\n")
	candidates := append(strings.Split(output, "\n"), errLines[1:]...)
	for _, line := range candidates {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "# ") {
			return line
		}
	}
	return errLines[0]
}

// runFuzzTargetGroup warms the build cache for one group of fuzz targets and
// fuzzes each target, all with the group's build tags.
func runFuzzTargetGroup(config *Config, fuzzTime time.Duration, pkg string, group fuzzTargetGroup, ciEnabled bool) []fuzzTestResult {
	results := make([]fuzzTestResult, 0, len(group.Tests))
	fuzzTimeStr := fuzzTime.String()
	fuzzTimingCfg := FuzzTimingConfigFromTestConfig(&config.Test)
	tagInfo := getTagInfo(group.Tags)

	// Resolve package directory for seed counting
	pkgDir := resolvePkgDir(pkg, group.Tags)

	// Pre-compile with fuzz-specific instrumentation to warm build cache.
	// This prevents the first fuzz test per package from timing out due to
	// compilation overhead in projects with large dependency trees.
	if fuzzTimingCfg.WarmupTimeout > 0 && len(group.Tests) > 0 {
		utils.Info("Warming build cache for %s%s...", pkg, tagInfo)
		warmupDur := warmFuzzBuildCache(pkg, group.Tests[0], group.Tags, fuzzTimingCfg.WarmupTimeout)
		if warmupDur > 5*time.Second {
			utils.Info("Build cache warmup for %s took %s", pkg, utils.FormatDuration(warmupDur))
		}
	}

	for _, test := range group.Tests {
		// Count seeds and calculate appropriate timeout
		seedInfo, seedErr := CountFuzzSeeds(pkgDir, test)
		seedCount := 0
		if seedErr == nil && seedInfo != nil {
			seedCount = seedInfo.TotalSeeds
			// Warn if seed count might cause issues
			WarnIfHighSeedCount(seedInfo, fuzzTime, fuzzTimingCfg)
		}

		// Calculate timeout based on seed count
		timeout := CalculateFuzzTimeout(fuzzTime, seedCount, fuzzTimingCfg)

		// Display fuzz test info with seed count
		if seedCount > 0 {
			utils.Info("Fuzzing %s.%s%s (%d seeds, timeout: %s)", pkg, test, tagInfo, seedCount, utils.FormatDuration(timeout))
		} else {
			utils.Info("Fuzzing %s.%s%s (timeout: %s)", pkg, test, tagInfo, utils.FormatDuration(timeout))
		}

		testStart := time.Now()
		args := fuzzRunArgs(pkg, test, group.Tags, fuzzTimeStr, timeout, config.Test.Verbose)

		var testErr error
		var testOutput string

		if ciEnabled {
			// Capture output for CI text parsing with calculated timeout
			testOutput, testErr = runFuzzTestWithOutputAndTimeout("go", timeout, args...)
		} else {
			// Standard execution without output capture (still uses smart timeout)
			testErr = runFuzzTestWithTimeout("go", timeout, args...)
		}
		testDuration := time.Since(testStart)

		// Parse timing from output if available
		var baselineDur, fuzzingDur time.Duration
		if testOutput != "" {
			timing := ParseFuzzOutputTiming(testOutput, testStart)
			if timing != nil {
				baselineDur = timing.BaselineDuration
				fuzzingDur = timing.FuzzingDuration
			}
		}

		// Diagnose fuzztime context deadline before appending result
		deadlineTolerated := false
		if testErr != nil {
			diagnosed := DiagnoseFuzzContextDeadline(FuzzTestDiagnosticInfo{
				TestName:         test,
				Package:          pkg,
				TestErr:          testErr,
				TestOutput:       testOutput,
				TestDuration:     testDuration,
				FuzzTime:         fuzzTime,
				SeedCount:        seedCount,
				BaselineOverhead: fuzzTimingCfg.BaselineOverheadPerSeed,
			})
			if diagnosed && !isFuzzStrictDeadline() {
				deadlineTolerated = true
			}
		}

		results = append(results, fuzzTestResult{
			Package:           pkg,
			Test:              test,
			Duration:          testDuration,
			Error:             testErr,
			Output:            testOutput,
			SeedCount:         seedCount,
			BaselineDuration:  baselineDur,
			FuzzingDuration:   fuzzingDur,
			DeadlineTolerated: deadlineTolerated,
		})

		// Display timing breakdown
		displayFuzzTestResult(test, testDuration, baselineDur, seedCount, testErr, deadlineTolerated)
	}

	return results
}

// displayFuzzTestResult shows a timing breakdown for a completed fuzz test
func displayFuzzTestResult(testName string, totalDur, baselineDur time.Duration, seedCount int, err error, deadlineTolerated bool) {
	status := "✓"
	if err != nil {
		if deadlineTolerated {
			status = "~"
		} else {
			status = "✗"
		}
	}

	if baselineDur > 0 && seedCount > 0 {
		fuzzingDur := totalDur - baselineDur
		if fuzzingDur < 0 {
			fuzzingDur = 0
		}
		utils.Info("  %s %s: Baseline %s (%d seeds) | Fuzzing %s | Total %s",
			status, testName,
			utils.FormatDuration(baselineDur), seedCount,
			utils.FormatDuration(fuzzingDur),
			utils.FormatDuration(totalDur))
	} else if seedCount > 0 {
		utils.Info("  %s %s: %s (%d seeds)", status, testName, utils.FormatDuration(totalDur), seedCount)
	} else {
		utils.Info("  %s %s: %s", status, testName, utils.FormatDuration(totalDur))
	}
}

// resolvePkgDir converts a package path to a directory path for seed counting.
// tags are the package's -tags value: go list cannot load a package whose files
// are all excluded by build constraints.
func resolvePkgDir(pkg, tags string) string {
	// Try to find the package directory
	// First, check if it's relative to current directory
	if strings.HasPrefix(pkg, "./") {
		return strings.TrimPrefix(pkg, "./")
	}

	// For module paths, try to resolve via go list
	args := append([]string{"list"}, tagsFlag(tags)...)
	args = append(args, "-f", "{{.Dir}}", pkg)
	output, err := GetRunner().RunCmdOutput("go", args...)
	if err == nil {
		return strings.TrimSpace(output)
	}

	// Fallback: assume it's the current directory if package matches module
	moduleName, _ := utils.GetModuleName() //nolint:errcheck // Best effort - fallback to "." if this fails
	if moduleName != "" && strings.HasPrefix(pkg, moduleName) {
		// Strip module prefix to get relative path
		relPath := strings.TrimPrefix(pkg, moduleName)
		relPath = strings.TrimPrefix(relPath, "/")
		if relPath == "" {
			return "."
		}
		return relPath
	}

	return "."
}

// runFuzzTestWithOutputAndTimeout executes a fuzz test command with a specified timeout
// and captures stdout/stderr. This is used in CI mode to capture output for text parsing.
func runFuzzTestWithOutputAndTimeout(name string, timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(runtimectx.Context(), timeout)
	defer cancel()

	// #nosec G204 -- name is the fuzz test binary path from internal caller
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = os.Environ()

	// Capture both stdout and stderr
	var outputBuf bytes.Buffer
	cmd.Stdout = io.MultiWriter(os.Stdout, &outputBuf) // Tee to stdout for live display
	cmd.Stderr = io.MultiWriter(os.Stderr, &outputBuf) // Capture stderr too

	err := cmd.Run()

	// Check if we hit the context deadline
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return outputBuf.String(), fmt.Errorf("fuzz test exceeded timeout of %s: %w", timeout, ctx.Err())
	}

	return outputBuf.String(), err
}

// runFuzzTestWithTimeout executes a fuzz test command with a specified timeout.
// Unlike runFuzzTestWithOutputAndTimeout, this doesn't capture output - it streams directly.
func runFuzzTestWithTimeout(name string, timeout time.Duration, args ...string) error {
	ctx, cancel := context.WithTimeout(runtimectx.Context(), timeout)
	defer cancel()

	// #nosec G204 -- name is the fuzz test binary path from internal caller
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = os.Environ()
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	err := cmd.Run()

	// Check if we hit the context deadline
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("fuzz test exceeded timeout of %s: %w", timeout, ctx.Err())
	}

	return err
}

// warmFuzzBuildCache pre-compiles the fuzz test binary with fuzz-specific instrumentation
// to warm the Go build cache. This prevents the first fuzz test in each package from
// timing out due to compilation overhead in projects with large dependency trees.
//
// It runs a minimal fuzz test (1 iteration via -fuzztime=1x) so the build cache is
// populated with the exact same instrumentation that real fuzz runs use. A previous
// approach using "go test -c -covermode=atomic" produced cache entries with different
// build keys, causing the first real fuzz invocation to recompile from scratch.
// For the same reason tags must be the -tags value the real run uses.
//
// Returns the elapsed time for the warmup.
func warmFuzzBuildCache(pkg, firstFuzzTest, tags string, timeout time.Duration) time.Duration {
	start := time.Now()
	ctx, cancel := context.WithTimeout(runtimectx.Context(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "go", fuzzWarmupArgs(pkg, firstFuzzTest, tags)...) //nolint:gosec // pkg, firstFuzzTest, and tags are internal Go identifiers and configured build tags, not user input
	cmd.Env = os.Environ()
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard

	err := cmd.Run()
	elapsed := time.Since(start)

	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			utils.Warn("Fuzz build cache warmup for %s timed out after %s", pkg, utils.FormatDuration(elapsed))
		} else {
			utils.Debug("Fuzz build cache warmup for %s: %v (continuing)", pkg, err)
		}
	} else {
		utils.Debug("Fuzz build cache warmup for %s completed in %s", pkg, utils.FormatDuration(elapsed))
	}
	return elapsed
}

// calculateFuzzTimeout parses -fuzztime from args and calculates timeout using default config.
// This is a legacy function kept for backward compatibility.
// Prefer using CalculateFuzzTimeout with explicit seed count for accurate timeouts.
//
// Deprecated: Use CalculateFuzzTimeout instead.
func calculateFuzzTimeout(args []string) time.Duration {
	cfg := DefaultFuzzTimingConfig()
	// Without seed count info, use a conservative estimate (assume 10 seeds)
	return CalculateFuzzTimeoutWithArgs(args, 10, cfg)
}

// printCIFuzzSummaryIfEnabled prints the fuzz summary if CI mode is enabled
func printCIFuzzSummaryIfEnabled(params map[string]string, config *Config, results []fuzzTestResult, totalDuration time.Duration) {
	if IsCIEnabled(params, config) {
		printCIFuzzSummary(results, totalDuration)
	}
}

// writeFuzzCIResultsIfEnabled writes fuzz test results to JSONL format when CI mode is enabled.
// This produces output in the same format as regular tests, allowing the validation workflow
// to process fuzz results uniformly with unit test results.
//
// When fuzz test output is captured, it uses TextStreamParser to extract detailed failure info
// including file:line locations, error messages, and fuzz corpus paths.
func writeFuzzCIResultsIfEnabled(params map[string]string, config *Config, results []fuzzTestResult, totalDuration time.Duration) {
	if !IsCIEnabled(params, config) {
		return
	}

	detector := NewCIDetector()
	mode := detector.GetConfig(params, config)

	// Use a separate file for fuzz results to avoid overwriting regular test results
	// The path is based on mode.OutputPath but with "-fuzz" suffix
	fuzzOutputPath := strings.TrimSuffix(mode.OutputPath, ".jsonl") + "-fuzz.jsonl"

	reporter, err := NewJSONReporter(fuzzOutputPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: Failed to create fuzz CI reporter: %v\n", err)
		return
	}
	defer func() {
		if closeErr := reporter.Close(); closeErr != nil {
			fmt.Fprintf(os.Stderr, "Warning: Failed to close fuzz CI reporter: %v\n", closeErr)
		}
	}()

	// Also add GitHub reporter if running in GitHub Actions
	var reporters []CIReporter
	reporters = append(reporters, reporter)
	if mode.Format == CIFormatGitHub || (mode.Format == CIFormatAuto && detector.Platform() == CIPlatformGitHub) {
		reporters = append(reporters, NewGitHubReporter())
	}
	multiReporter := NewMultiReporter(reporters...)

	// Write metadata
	if d, ok := detector.(*ciDetector); ok {
		if startErr := multiReporter.Start(d.GetMetadata()); startErr != nil {
			fmt.Fprintf(os.Stderr, "Warning: Failed to write fuzz CI start: %v\n", startErr)
		}
	}

	// Count results, tracking tolerated separately
	total, passed, failed, tolerated := len(results), 0, 0, 0
	for _, r := range results {
		if r.Error != nil {
			if r.DeadlineTolerated {
				tolerated++
			} else {
				failed++
			}
		} else {
			passed++
		}
	}

	// Filter tolerated results out before parsing for failures
	var realFailureResults []fuzzTestResult
	for _, r := range results {
		if !r.DeadlineTolerated {
			realFailureResults = append(realFailureResults, r)
		}
	}

	// Parse fuzz output with text parser to extract detailed failure info
	failures := parseFuzzResultsWithTextParser(realFailureResults, mode.ContextLines, mode.Dedup)

	// Report failures
	for _, failure := range failures {
		if reportErr := multiReporter.ReportFailure(failure); reportErr != nil {
			fmt.Fprintf(os.Stderr, "Warning: Failed to report fuzz failure: %v\n", reportErr)
		}
	}

	// Write summary
	status := TestStatusPassed
	if failed > 0 {
		status = TestStatusFailed
	}

	result := &CIResult{
		Summary: CISummary{
			Status:            status,
			Total:             total,
			Passed:            passed,
			Failed:            len(failures), // Use deduplicated count from parser
			Skipped:           0,
			DeadlineTolerated: tolerated,
			Duration:          formatDurationForSummary(totalDuration),
		},
		Failures:  failures,
		Timestamp: time.Now(),
		Duration:  totalDuration,
	}

	if summaryErr := multiReporter.WriteSummary(result); summaryErr != nil {
		fmt.Fprintf(os.Stderr, "Warning: Failed to write fuzz CI summary: %v\n", summaryErr)
	}

	if closeErr := multiReporter.Close(); closeErr != nil {
		fmt.Fprintf(os.Stderr, "Warning: Failed to close fuzz CI multi reporter: %v\n", closeErr)
	}
}

// parseFuzzResultsWithTextParser extracts detailed failure information from fuzz test output
// using the TextStreamParser. This provides file:line locations, error messages, and fuzz corpus paths.
func parseFuzzResultsWithTextParser(results []fuzzTestResult, contextLines int, dedup bool) []CITestFailure {
	parser := NewTextStreamParser(contextLines, dedup)

	// Track which results have errors for post-processing
	var errorResults []fuzzTestResult

	// Combine all output and parse
	for _, r := range results {
		if r.Output == "" {
			// No output captured, create basic failure from error
			if r.Error != nil {
				// Parse the basic failure line
				failLine := fmt.Sprintf("--- FAIL: %s (%.2fs)", r.Test, r.Duration.Seconds())
				_ = parser.ParseLine(failLine) //nolint:errcheck // Best effort parsing

				// Add package info
				pkgLine := fmt.Sprintf("FAIL %s %.3fs", r.Package, r.Duration.Seconds())
				_ = parser.ParseLine(pkgLine) //nolint:errcheck // Best effort parsing
			}
			continue
		}

		// Parse the captured output line by line
		lines := strings.Split(r.Output, "\n")
		for _, line := range lines {
			_ = parser.ParseLine(line) //nolint:errcheck // Best effort parsing
		}

		// Track results with errors for post-processing
		if r.Error != nil {
			errorResults = append(errorResults, r)
		}
	}

	failures := parser.Flush()

	// Create synthetic failures for error results that didn't produce parsed failures.
	// This handles infrastructure errors like "cannot use -fuzz flag on package outside the main module"
	// which don't produce "--- FAIL:" output but still represent failures.
	for _, r := range errorResults {
		// Check if any failure was created for this test
		found := false
		for _, f := range failures {
			if f.Test == r.Test && f.Package == r.Package {
				found = true
				break
			}
		}
		if !found {
			// Extract first meaningful line from output as error message
			errorMsg := extractFuzzInfrastructureError(r.Output)
			if errorMsg == "" {
				errorMsg = r.Error.Error()
			}

			failures = append(failures, CITestFailure{
				Package:  r.Package,
				Test:     r.Test,
				Type:     FailureTypeBuild, // Infrastructure/setup error
				Error:    errorMsg,
				Output:   r.Output,
				Duration: formatDurationSeconds(r.Duration.Seconds()),
			})
		}
	}

	return failures
}

// extractFuzzInfrastructureError extracts the first meaningful error line from fuzz test output.
// This is used for infrastructure errors like "cannot use -fuzz flag on package outside the main module"
// which don't produce standard test failure patterns.
func extractFuzzInfrastructureError(output string) string {
	lines := strings.Split(output, "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		// Skip empty lines and common noise
		if line == "" || strings.HasPrefix(line, "=== ") || strings.HasPrefix(line, "--- ") {
			continue
		}
		// Look for error indicators
		if strings.Contains(line, "cannot") ||
			strings.Contains(line, "error:") ||
			strings.Contains(line, "failed") ||
			strings.Contains(line, "Error:") ||
			strings.Contains(line, "FAIL") {
			return line
		}
	}
	// Return first non-empty line if no error pattern found
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "=== ") && !strings.HasPrefix(line, "--- ") {
			return line
		}
	}
	return ""
}

// fuzzResultsToError converts fuzz test results to an aggregated error
func fuzzResultsToError(results []fuzzTestResult) error {
	var failures []string
	for _, r := range results {
		if r.Error != nil && !r.DeadlineTolerated {
			failures = append(failures, fmt.Sprintf("%s.%s", r.Package, r.Test))
		}
	}

	if len(failures) == 0 {
		return nil
	}

	if len(failures) == 1 {
		return fmt.Errorf("%w: %s", errFuzzTestFailed, failures[0])
	}
	return fmt.Errorf("%w: %d tests (%s)", errFuzzTestFailed, len(failures), strings.Join(failures, ", "))
}

// Additional methods for Test namespace required by tests

// Run runs tests, optionally filtered by name and/or package.
//
// Supported params (key=value, space-separated):
//
//	name=<TestPattern>   passes -run <pattern> to go test
//	pkg=<./path/...>     restricts execution to a specific package (defaults to ./...)
//
// Examples:
//
//	magex test:run                                # all tests in ./...
//	magex test:run pkg=./pkg/mage           # all tests in one package
//	magex test:run name=TestFoo                   # named test across all packages
//	magex test:run name=TestFoo pkg=./pkg/mage
func (Test) Run(args ...string) error {
	params := utils.ParseParams(args)
	name := utils.GetParam(params, "name", "")
	pkg := utils.GetParam(params, "pkg", "./...")

	cmdArgs := []string{"test"}
	if name != "" {
		cmdArgs = append(cmdArgs, "-run", name)
	}
	cmdArgs = append(cmdArgs, pkg)

	return GetRunner().RunCmd("go", cmdArgs...)
}

// Coverage generates test coverage
func (Test) Coverage(_ ...string) error {
	runner := GetRunner()
	return runner.RunCmd("go", "test", "-cover", "./...")
}

// Vet runs go vet
func (Test) Vet() error {
	runner := GetRunner()
	return runner.RunCmd("go", "vet", "./...")
}

// Lint runs test linting
func (Test) Lint() error {
	runner := GetRunner()
	if err := runner.RunCmd("go", "vet", "./..."); err != nil {
		return fmt.Errorf("go vet failed: %w", err)
	}
	return nil
}

// Clean cleans test artifacts
func (Test) Clean() error {
	runner := GetRunner()
	if err := runner.RunCmd("go", "clean", "-testcache"); err != nil {
		return fmt.Errorf("failed to clean test cache: %w", err)
	}
	return nil
}

// All runs all tests
func (Test) All() error {
	runner := GetRunner()
	return runner.RunCmd("go", "test", "./...")
}

// mergeCoverageFiles merges multiple coverage files into a single file
func mergeCoverageFiles(files []string, output string) error {
	if len(files) == 0 {
		return errNoCoverageFilesToMerge
	}

	// Read all coverage files
	var allLines []string
	modeSet := false

	for _, file := range files {
		content, err := os.ReadFile(file) // #nosec G304 -- coverage file path from controlled list
		if err != nil {
			return fmt.Errorf("failed to read coverage file %s: %w", file, err)
		}

		lines := strings.Split(string(content), "\n")
		for i, line := range lines {
			if i == 0 && strings.HasPrefix(line, "mode:") {
				if !modeSet {
					modeSet = true
					allLines = append(allLines, line)
				}
				// Skip mode line for subsequent files
				continue
			}
			if line != "" {
				allLines = append(allLines, line)
			}
		}
	}

	// Write merged coverage file
	mergedContent := strings.Join(allLines, "\n")
	if err := os.WriteFile(output, []byte(mergedContent), fileops.PermFileSensitive); err != nil { // #nosec G306 G703 -- coverage output file permissions; output path is validated by caller
		return fmt.Errorf("failed to write merged coverage file: %w", err)
	}

	return nil
}

// hasTimeoutFlag checks if a timeout flag exists in the arguments
func hasTimeoutFlag(args []string) bool {
	for _, arg := range args {
		if arg == "-timeout" {
			return true
		}
		if strings.HasPrefix(arg, "-timeout=") {
			return true
		}
	}
	return false
}

// removeTimeoutFlag removes timeout flags from the arguments
func removeTimeoutFlag(args []string) []string {
	var result []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "-timeout" {
			// Skip this flag and its value
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++ // Skip the value too
			}
		} else if strings.HasPrefix(arg, "-timeout=") {
			// Skip this flag with embedded value
			continue
		} else {
			result = append(result, arg)
		}
	}
	return result
}
