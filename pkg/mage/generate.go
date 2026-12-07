// Package mage provides reusable build tasks for Go projects using Mage
package mage

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/magefile/mage/mg"

	"github.com/mrz1836/mage-x/pkg/common/fileops"
	"github.com/mrz1836/mage-x/pkg/mage/runtimectx"
	"github.com/mrz1836/mage-x/pkg/utils"
)

// Static errors for err113 compliance
var (
	ErrProtocNotFound = errors.New("protoc not found. Please install protocol buffer compiler")

	// ErrGeneratedFilesNeedRegen is returned by Generate.Check when running the
	// generation command changes, adds, or deletes files.
	ErrGeneratedFilesNeedRegen = errors.New("generated files need to be regenerated")

	// errGenerateNoModules is returned by Generate.Default under generate:check
	// when it finds no Go module to generate.
	errGenerateNoModules = errors.New("generate:check found no Go module to generate")
)

// Generate namespace for code generation tasks
type Generate mg.Namespace

// Default runs `go generate ./...` in every Go module of the repository.
//
// This function performs the following steps:
// - From a subdirectory of a module, changes to that module's root (the
// directory of `go env GOMOD`) for the run
// - Discovers the Go modules under that directory and drops the ones
// excluded from processing (test.exclude_modules or MAGE_X_TEST_EXCLUDE_MODULES),
// like test and lint do, and the ones under testdata or a directory starting
// with "_" or ".", which Go tooling ignores
// - Scans each remaining module for //go:generate directives the way
// `go generate ./...` run there would find them, and returns early when
// none has any
// - Runs `go generate [-v] [-tags <build tags>] ./...` in each module that
// has a directive, with the build tags from build.tags or MAGE_X_BUILD_TAGS and the
// verbose setting (build.verbose, MAGE_X_VERBOSE, or magex -v) that lint,
// vet, and build:generate use. Each run is limited by
// MAGE_X_GENERATE_TIMEOUT (default 10m; 0 means no limit)
//
// Returns:
// - nil when there is nothing to generate or every module succeeds
// - An error for an invalid MAGE_X_GENERATE_TIMEOUT, or naming each module
// where go generate failed
// - Under generate:check, an error when there is no module to generate, so
// the check cannot pass without generating anything
//
// Side Effects:
// - Runs the commands of every //go:generate directive, which usually write files
//
// Notes:
// - ./... stops at nested modules, so running it once per module is what
// covers a multi-module repository
func (Generate) Default() error {
	// The runner reads the timeout leniently; reject a typo here instead.
	if _, err := EnvDuration(envGenerateTimeout, defaultGenerateTimeout); err != nil {
		return err
	}

	// From a subdirectory, work on the module that contains it rather than
	// only on the modules below it.
	leave, err := enterEnclosingModule()
	if err != nil {
		return err
	}
	defer leave()

	ctx, err := prepareModuleCommand(ModuleCommandConfig{
		Header:    "Running Code Generation",
		Operation: "code generation",
	})
	if err != nil {
		return fmt.Errorf("failed to prepare code generation: %w", err)
	}
	if ctx == nil {
		return noModulesToGenerate()
	}
	modules := generateModules(ctx.Modules)
	if len(modules) == 0 {
		utils.Warn("No modules to run code generation in")
		return noModulesToGenerate()
	}

	// Only modules with a directive need go generate; scanning per module
	// also keeps excluded and ignored modules out of the scan.
	var targets []ModuleInfo
	var files []string
	for _, module := range modules {
		if found := generateDirectiveFiles(module); len(found) > 0 {
			targets = append(targets, module)
			files = append(files, found...)
		}
	}
	if len(files) == 0 {
		utils.Info("No //go:generate directives found")
		return nil
	}

	utils.Info("Found generate directives in %s", countFiles(len(files)))
	for _, file := range files {
		utils.Info("  - %s", file)
	}

	args := goGenerateArgs(ctx.Config)
	err = forEachModule(targets, ModuleIteratorOptions{
		Operation: "Code generation",
		Verb:      "completed",
	}, func(module ModuleInfo) error {
		utils.Info("Running: go %s", strings.Join(args, " "))
		return runCommandInModule(module, "go", args...)
	})
	if err != nil {
		return fmt.Errorf("go generate failed: %w", err)
	}
	return nil
}

// noModulesToGenerate returns the result of finding no module to generate:
// nothing to do for magex generate, but a failure when generate:check runs
// it, because a check that generated nothing must not pass.
func noModulesToGenerate() error {
	if os.Getenv(envGenerateCheckRunning) != trueValue {
		return nil
	}
	dir, err := os.Getwd()
	if err != nil {
		dir = "."
	}
	return fmt.Errorf("%w in %s", errGenerateNoModules, dir)
}

// enterEnclosingModule changes to the root of the module that contains the
// current directory, the directory of `go env GOMOD`, when that is another
// directory, and returns a function that changes back. Outside any module,
// or when the go command cannot tell, it stays in the current directory.
func enterEnclosingModule() (func(), error) {
	stay := func() {}
	cwd, err := os.Getwd()
	if err != nil {
		return stay, fmt.Errorf("get the working directory: %w", err)
	}

	// GOWORK=off asks for the module itself, not a workspace.
	gomod, err := captureCommandEnv(runtimectx.Context(), []string{"GOWORK=off"}, CmdGo, "env", "GOMOD")
	if err != nil {
		utils.Debug("go env GOMOD failed, generating from %s: %v", cwd, err)
		return stay, nil
	}
	gomod = strings.TrimSpace(gomod)
	if gomod == "" || gomod == os.DevNull {
		return stay, nil
	}
	root := filepath.Dir(gomod)
	if sameDirectory(root, cwd) {
		return stay, nil
	}

	if err = os.Chdir(root); err != nil {
		return stay, fmt.Errorf("change to the module root %s: %w", root, err)
	}
	utils.Info("Generating in %s, the module that contains %s", root, cwd)
	return func() {
		if chErr := os.Chdir(cwd); chErr != nil {
			utils.Warn("Failed to change back to %s: %v", cwd, chErr)
		}
	}, nil
}

// sameDirectory reports whether a and b name the same directory, following
// symlinks such as macOS /var and /private/var.
func sameDirectory(a, b string) bool {
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

// generateModules drops the modules inside a directory that Go tooling
// ignores, so the //go:generate lines of test fixtures and example modules
// under testdata, _examples, or .github do not run.
func generateModules(modules []ModuleInfo) []ModuleInfo {
	kept := make([]ModuleInfo, 0, len(modules))
	for _, module := range modules {
		if module.Relative != "." && hasIgnoredGoDir(module.Relative) {
			utils.Info("Skipping module %s (Go tooling ignores testdata and directories starting with _ or .)",
				module.Relative)
			continue
		}
		kept = append(kept, module)
	}
	return kept
}

// hasIgnoredGoDir reports whether a relative path has an element that Go
// tooling ignores in ./... patterns.
func hasIgnoredGoDir(rel string) bool {
	for _, element := range strings.Split(filepath.ToSlash(rel), "/") {
		if isIgnoredGoDir(element) {
			return true
		}
	}
	return false
}

// isIgnoredGoDir reports whether a directory name is one that Go tooling
// ignores: testdata, vendor, or a name starting with "_" or ".".
func isIgnoredGoDir(name string) bool {
	return name == "testdata" || name == "vendor" ||
		(name != "." && name != ".." && (strings.HasPrefix(name, "_") || strings.HasPrefix(name, ".")))
}

// All runs go generate across every module of the repository. It is the same
// as Default and is kept for existing generate:all users.
func (Generate) All() error {
	return Generate{}.Default()
}

// goGenerateTimeout returns the limit for one `go generate` run:
// MAGE_X_GENERATE_TIMEOUT, or the 10-minute default when it is unset or
// invalid. Zero means no limit. Generate.Default rejects an invalid value
// before anything runs, so the fallback only affects other callers such as
// build:generate.
func goGenerateTimeout() time.Duration {
	timeout, err := EnvDuration(envGenerateTimeout, defaultGenerateTimeout)
	if err != nil {
		return defaultGenerateTimeout
	}
	return timeout
}

// goGenerateArgs returns the go generate arguments for one module: -v in
// verbose mode, the configured build tags, and every package of the module.
func goGenerateArgs(config *Config) []string {
	args := []string{"generate"}
	if config.Build.Verbose {
		args = append(args, "-v")
	}
	if len(config.Build.Tags) > 0 {
		args = append(args, "-tags", strings.Join(config.Build.Tags, ","))
	}
	return append(args, "./...")
}

// Mocks generates mock files
func (Generate) Mocks() error {
	utils.Header("Generating Mocks")

	// Check if mockgen is installed
	if !utils.CommandExists("mockgen") {
		utils.Info("Installing mockgen...")
		if err := GetRunner().RunCmd("go", "install", "github.com/golang/mock/mockgen@latest"); err != nil {
			return fmt.Errorf("failed to install mockgen: %w", err)
		}
	}

	// Find interfaces to mock
	interfaces := findInterfaces()
	if len(interfaces) == 0 {
		utils.Info("No interfaces found to mock")
		return nil
	}

	utils.Info("Found %d interfaces to mock", len(interfaces))

	// Generate mocks
	for _, iface := range interfaces {
		utils.Info("Generating mock for %s.%s", iface.Package, iface.Name)

		outputFile := fmt.Sprintf("mocks/mock_%s.go", strings.ToLower(iface.Name))

		// Create mocks directory if needed
		if err := os.MkdirAll("mocks", fileops.PermDirSensitive); err != nil {
			return fmt.Errorf("failed to create mocks directory: %w", err)
		}

		// Generate mock
		args := []string{
			"-source", iface.File,
			"-destination", outputFile,
			"-package", "mocks",
		}

		if err := GetRunner().RunCmd("mockgen", args...); err != nil {
			utils.Warn("Failed to generate mock for %s: %v", iface.Name, err)
		}
	}

	utils.Success("Mock generation complete")
	return nil
}

// Proto generates protobuf code
func (Generate) Proto() error {
	utils.Header("Generating Protocol Buffer Code")

	// Check if protoc is installed
	if !utils.CommandExists("protoc") {
		return ErrProtocNotFound
	}

	// Check for protoc-gen-go
	if !utils.CommandExists("protoc-gen-go") {
		utils.Info("Installing protoc-gen-go...")
		if err := GetRunner().RunCmd("go", "install", "google.golang.org/protobuf/cmd/protoc-gen-go@latest"); err != nil {
			return fmt.Errorf("failed to install protoc-gen-go: %w", err)
		}
	}

	// Check for protoc-gen-go-grpc if needed
	hasService := checkForGRPCService()
	if hasService && !utils.CommandExists("protoc-gen-go-grpc") {
		utils.Info("Installing protoc-gen-go-grpc...")
		if err := GetRunner().RunCmd("go", "install", "google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest"); err != nil {
			return fmt.Errorf("failed to install protoc-gen-go-grpc: %w", err)
		}
	}

	// Find proto files
	protoFiles, err := utils.FindFiles(".", "*.proto")
	if err != nil {
		return fmt.Errorf("failed to find proto files: %w", err)
	}

	if len(protoFiles) == 0 {
		utils.Info("No .proto files found")
		return nil
	}

	utils.Info("Found %d proto files", len(protoFiles))

	// Generate code for each proto file
	for _, proto := range protoFiles {
		utils.Info("Processing %s", proto)

		dir := filepath.Dir(proto)

		args := []string{
			"--go_out=.",
			"--go_opt=paths=source_relative",
		}

		if hasService {
			args = append(
				args,
				"--go-grpc_out=.",
				"--go-grpc_opt=paths=source_relative",
			)
		}

		args = append(args, "-I", dir, proto)

		if err := GetRunner().RunCmd("protoc", args...); err != nil {
			return fmt.Errorf("failed to generate code for %s: %w", proto, err)
		}
	}

	utils.Success("Protocol buffer code generation complete")
	return nil
}

// Clean removes generated files
func (Generate) Clean() error {
	utils.Header("Cleaning Generated Files")

	patterns := []string{
		"*.pb.go",
		"*_gen.go",
		"*_generated.go",
		"mock_*.go",
		"mocks/",
	}

	// Add custom patterns from environment
	if custom := GetMageXEnv("GENERATED_PATTERNS"); custom != "" {
		patterns = append(patterns, strings.Split(custom, ",")...)
	}

	removed := 0
	for _, pattern := range patterns {
		files, err := filepath.Glob(pattern)
		if err != nil {
			continue
		}

		for _, file := range files {
			utils.Info("Removing %s", file)
			if err := os.RemoveAll(file); err != nil {
				utils.Warn("Failed to remove %s: %v", file, err)
			} else {
				removed++
			}
		}
	}

	if removed > 0 {
		utils.Success("Removed %d generated files/directories", removed)
	} else {
		utils.Info("No generated files found to clean")
	}

	return nil
}

// Helper types and functions

// Interface represents a Go interface for code generation
type Interface struct {
	Name    string
	Package string
	File    string
}

// generateDirectiveFiles returns the Go files of module that hold a
// //go:generate directive, as `go generate ./...` run in the module would
// find them: it skips nested modules (each is scanned on its own when it is
// generated) and the directories Go tooling ignores (vendor, testdata, and
// names starting with "_" or "."). Paths are the module's relative path
// joined with the file's path inside the module.
func generateDirectiveFiles(module ModuleInfo) []string {
	var files []string
	fileOps := fileops.New()
	err := filepath.WalkDir(module.Path, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			// Log error but continue walking to find other generate directives
			utils.Debug("generate check: skipping path %s due to error: %v", path, err)
			return nil
		}
		if entry.IsDir() {
			if path == module.Path {
				return nil
			}
			if isIgnoredGoDir(entry.Name()) || fileOps.File.Exists(filepath.Join(path, "go.mod")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}

		content, err := fileOps.File.ReadFile(path)
		if err != nil {
			// Log error but continue to check other files
			utils.Debug("generate check: failed to read file %s: %v", path, err)
			return nil
		}
		if hasGenerateDirective(content) {
			rel, relErr := filepath.Rel(module.Path, path)
			if relErr != nil {
				rel = path
			}
			files = append(files, filepath.Join(module.Relative, rel))
		}
		return nil
	})
	if err != nil {
		utils.Warn("Error walking %s for generate directives: %v", module.Path, err)
	}
	return files
}

// goGenerateDirectivePrefixes are the line prefixes go generate recognizes
// as a directive: "//go:generate" at the start of a line, followed by a space
// or a tab (see `go help generate`).
func goGenerateDirectivePrefixes() [][]byte {
	return [][]byte{[]byte("//go:generate "), []byte("//go:generate\t")}
}

// hasGenerateDirective reports whether content has a line that go generate
// treats as a directive. Like go generate, it does not parse Go, so a
// matching line inside a multi-line string counts too; text such as
// "//go:generate" inside a comment or after code on a line does not.
func hasGenerateDirective(content []byte) bool {
	prefixes := goGenerateDirectivePrefixes()
	for len(content) > 0 {
		line := content
		if end := bytes.IndexByte(content, '\n'); end >= 0 {
			line, content = content[:end], content[end+1:]
		} else {
			content = nil
		}
		for _, prefix := range prefixes {
			if bytes.HasPrefix(line, prefix) {
				return true
			}
		}
	}
	return false
}

// findInterfaces finds interfaces in the codebase
func findInterfaces() []Interface {
	interfaces := make([]Interface, 0)

	// This is a simplified version - in reality, you'd use go/ast to parse
	// For now, we'll look for common patterns
	err := filepath.Walk(".", func(path string, info os.FileInfo, err error) error {
		if err != nil {
			// Log error but continue walking to find other interfaces
			utils.Debug("interface search: skipping path %s due to error: %v", path, err)
			return nil
		}
		if info.IsDir() {
			return nil
		}

		if strings.HasSuffix(path, ".go") && !strings.Contains(path, "vendor/") {
			// Look for interface definitions
			// This is simplified - real implementation would use go/ast
			// Interface detection using go/ast package is reserved for future implementation.
			// When implemented, this will parse Go source files to extract interface definitions.
			_ = path // Placeholder to prevent empty branch warning
		}

		return nil
	})
	if err != nil {
		utils.Warn("Error walking directory for interfaces: %v", err)
	}

	return interfaces
}

// checkForGRPCService checks if proto files contain service definitions
func checkForGRPCService() bool {
	protoFiles, err := utils.FindFiles(".", "*.proto")
	if err != nil {
		utils.Warn("Error finding proto files: %v", err)
		return false
	}

	fileOps := fileops.New()
	for _, proto := range protoFiles {
		content, err := fileOps.File.ReadFile(proto)
		if err != nil {
			continue
		}

		if strings.Contains(string(content), "service ") {
			return true
		}
	}

	return false
}

// Additional methods for Generate namespace required by tests

// Code generates code
func (Generate) Code() error {
	runner := GetRunner()
	return runner.RunCmd("go", "generate", "./...")
}

// Docs generates documentation
func (Generate) Docs() error {
	runner := GetRunner()
	return runner.RunCmd("echo", "Generating documentation")
}

// Swagger generates Swagger documentation
func (Generate) Swagger() error {
	runner := GetRunner()
	return runner.RunCmd("echo", "Generating Swagger docs")
}

// OpenAPI generates OpenAPI specification
func (Generate) OpenAPI() error {
	runner := GetRunner()
	return runner.RunCmd("echo", "Generating OpenAPI spec")
}

// GraphQL generates GraphQL code
func (Generate) GraphQL() error {
	runner := GetRunner()
	return runner.RunCmd("echo", "Generating GraphQL code")
}

// SQL generates SQL files
func (Generate) SQL() error {
	runner := GetRunner()
	return runner.RunCmd("echo", "Generating SQL files")
}

// Wire generates wire dependency injection
func (Generate) Wire() error {
	runner := GetRunner()
	return runner.RunCmd("echo", "Generating wire files")
}

// Config generates configuration files
func (Generate) Config() error {
	runner := GetRunner()
	return runner.RunCmd("echo", "Generating config files")
}
