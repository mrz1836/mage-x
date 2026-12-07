// Package embed provides registration of all built-in MAGE-X commands
// This is the heart of the zero-boilerplate solution - all commands are pre-registered
package embed

import (
	"github.com/mrz1836/mage-x/pkg/mage"
	"github.com/mrz1836/mage-x/pkg/mage/registry"
)

// MethodBinding links method names to actual functions
type MethodBinding struct {
	NoArgs   func() error          // for WithFunc
	WithArgs func(...string) error // for WithArgsFunc
}

// CommandDef represents a declarative command definition
type CommandDef struct {
	Method   string   // e.g., "default", "all", "linux"
	Desc     string   // Short description
	LongDesc string   // Optional detailed description, shown by magex -h <command>
	Aliases  []string // Optional aliases
	Usage    string   // Optional usage pattern
	Examples []string // Optional examples
}

// registerNamespaceCommands registers all commands for a namespace using data definitions
func registerNamespaceCommands(
	reg *registry.Registry,
	namespace, category string,
	commands []CommandDef,
	bindings map[string]MethodBinding,
) {
	for _, cmd := range commands {
		binding := bindings[cmd.Method]
		builder := registry.NewNamespaceCommand(namespace, cmd.Method).
			WithDescription(cmd.Desc).
			WithCategory(category)

		if binding.NoArgs != nil {
			builder = builder.WithFunc(binding.NoArgs)
		}
		if binding.WithArgs != nil {
			builder = builder.WithArgsFunc(binding.WithArgs)
		}
		if cmd.LongDesc != "" {
			builder = builder.WithLongDescription(cmd.LongDesc)
		}
		if len(cmd.Aliases) > 0 {
			builder = builder.WithAliases(cmd.Aliases...)
		}
		if cmd.Usage != "" {
			builder = builder.WithUsage(cmd.Usage)
		}
		if len(cmd.Examples) > 0 {
			builder = builder.WithExamples(cmd.Examples...)
		}
		reg.MustRegister(builder.MustBuild())
	}
}

// ============================================================================
// Command Definitions - Data Tables (as functions to avoid global variables)
// ============================================================================

func getBuildCommands() []CommandDef {
	return []CommandDef{
		{Method: "default", Desc: "Build the application for the current platform", Aliases: []string{"build"}},
		{Method: "all", Desc: "Build for all configured platforms"},
		{Method: "linux", Desc: "Build for Linux (amd64)"},
		{Method: "darwin", Desc: "Build for macOS (amd64 and arm64)", Aliases: []string{"build:mac", "build:macos"}},
		{Method: "windows", Desc: "Build for Windows (amd64)"},
		{Method: "clean", Desc: "Remove build artifacts", Aliases: []string{"clean"}},
		{Method: "install", Desc: "Install the binary to $GOPATH/bin", Aliases: []string{"install"}},
		{Method: "dev", Desc: "Build and install development version (forced 'dev' version)", Aliases: []string{"dev"}},
		{Method: "generate", Desc: "Run go generate"},
		{Method: "prebuild", Desc: "Pre-build all packages to warm cache"},
	}
}

func getTestCommands() []CommandDef {
	return []CommandDef{
		{Method: "default", Desc: "Run standard test suite", Aliases: []string{"test"}, Usage: "magex test [flags]", Examples: []string{"magex test", "magex test -json", "magex test -race -v"}},
		{Method: "unit", Desc: "Run unit tests only", Usage: "magex test:unit [flags]", Examples: []string{"magex test:unit", "magex test:unit -json", "magex test:unit -v"}},
		{Method: "full", Desc: "Run full test suite with linting", Usage: "magex test:full [flags]", Examples: []string{"magex test:full", "magex test:full -json", "magex test:full -v"}},
		{Method: "short", Desc: "Run short tests", Usage: "magex test:short [flags]", Examples: []string{"magex test:short", "magex test:short -json"}},
		{Method: "race", Desc: "Run tests with race detector", Usage: "magex test:race [flags]", Examples: []string{"magex test:race", "magex test:race -json", "magex test:race -v"}},
		{Method: "cover", Desc: "Run tests with coverage", Usage: "magex test:cover [flags]", Examples: []string{"magex test:cover", "magex test:cover -json", "magex test:cover -v"}},
		{Method: "coverrace", Desc: "Run tests with coverage and race detector", Usage: "magex test:coverrace [flags]", Examples: []string{"magex test:coverrace", "magex test:coverrace -json", "magex test:coverrace -v"}},
		{Method: "coverreport", Desc: "Generate coverage report"},
		{Method: "coverhtml", Desc: "Generate HTML coverage report"},
		{Method: "fuzz", Desc: "Run fuzz tests with optional time parameter", Usage: "magex test:fuzz [time=<duration>]", Examples: []string{"magex test:fuzz", "magex test:fuzz time=5s"}},
		{Method: "fuzzshort", Desc: "Run short fuzz tests with optional time parameter", Usage: "magex test:fuzzshort [time=<duration>]", Examples: []string{"magex test:fuzzshort", "magex test:fuzzshort time=3s"}},
		{Method: "bench", Desc: "Run benchmarks", Aliases: []string{"benchmark"}},
		{Method: "benchshort", Desc: "Run short benchmarks with optional time parameter", Usage: "magex test:benchshort [time=<duration>]", Examples: []string{"magex test:benchshort", "magex test:benchshort time=1s"}},
		{Method: "integration", Desc: "Run integration tests"},
		{Method: "ci", Desc: "Run CI test suite"},
		{Method: "parallel", Desc: "Run tests in parallel"},
		{Method: "nolint", Desc: "Run tests without linting"},
		{Method: "cinorace", Desc: "Run CI tests without race detector"},
		// "run" is registered explicitly below with Options + alias (test:specific)
		{Method: "coverage", Desc: "Run tests and generate coverage"},
		{Method: "vet", Desc: "Run go vet"},
	}
}

func getLintCommands() []CommandDef {
	return []CommandDef{
		{Method: "default", Desc: "Run default linting", Aliases: []string{"lint"}},
		{Method: "fix", Desc: "Fix auto-fixable lint issues"},
		{Method: "ci", Desc: "Run CI linting (strict)"},
		{Method: "fast", Desc: "Run fast linting checks"},
		{Method: "issues", Desc: "Scan for TODOs, FIXMEs, nolint directives, and test skips"},
	}
}

func getFormatCommands() []CommandDef {
	return []CommandDef{
		{Method: "default", Desc: "Format Go code", Aliases: []string{"format", "fmt"}},
		{Method: "check", Desc: "Check if code is formatted"},
		{Method: "fix", Desc: "Fix formatting issues"},
		{Method: "imports", Desc: "Fix import statements"},
	}
}

func getDepsCommands() []CommandDef {
	return []CommandDef{
		{Method: "default", Desc: "Manage dependencies", Aliases: []string{"deps"}},
		{Method: "update", Desc: "Update all dependencies", Usage: "magex deps:update [all-modules] [dry-run] [fail-fast] [allow-major] [stable-only] [verbose]", Examples: []string{"magex deps:update", "magex deps:update dry-run", "magex deps:update allow-major dry-run", "magex deps:update all-modules", "magex deps:update all-modules dry-run", "magex deps:update all-modules fail-fast verbose", "magex deps:update all-modules allow-major stable-only verbose"}},
		{Method: "tidy", Desc: "Run go mod tidy", Aliases: []string{"tidy"}},
		{Method: "download", Desc: "Download dependencies"},
		{Method: "vendor", Desc: "Vendor dependencies", Aliases: []string{"vendor"}},
		{Method: "verify", Desc: "Verify dependencies"},
		{Method: "outdated", Desc: "List outdated dependencies"},
		{Method: "graph", Desc: "Show dependency graph"},
		{Method: "licenses", Desc: "List dependency licenses"},
	}
}

func getGitCommands() []CommandDef {
	return []CommandDef{
		{Method: "status", Desc: "Show git status"},
		{Method: "diff", Desc: "Show git diff and check for uncommitted changes"},
		{Method: "tag", Desc: "Create a git tag with version parameter", Usage: "magex git:tag version=<X.Y.Z>", Examples: []string{"magex git:tag version=1.2.3"}},
		{Method: "tagremove", Desc: "Remove a git tag with version parameter", Usage: "magex git:tagremove version=<X.Y.Z>", Examples: []string{"magex git:tagremove version=1.2.3"}},
		{Method: "tagupdate", Desc: "Update a git tag with version parameter", Usage: "magex git:tagupdate version=<X.Y.Z>", Examples: []string{"magex git:tagupdate version=1.2.3"}},
		{Method: "log", Desc: "Show git log"},
		{Method: "branch", Desc: "Show git branches"},
		{Method: "pull", Desc: "Pull from remote"},
		{Method: "commit", Desc: "Create a git commit with message parameter", Usage: "magex git:commit message=\"<commit message>\"", Examples: []string{"magex git:commit message=\"fix: resolve bug in parser\""}},
		{Method: "init", Desc: "Initialize git repository"},
		{Method: "add", Desc: "Add files to git"},
		{Method: "clone", Desc: "Clone a repository"},
	}
}

func getReleaseCommands() []CommandDef {
	return []CommandDef{
		{Method: "default", Desc: "Create a release", Aliases: []string{"release"}},
		{Method: "test", Desc: "Test release process without publishing"},
		{Method: "snapshot", Desc: "Create a snapshot release"},
		{Method: "check", Desc: "Check release configuration"},
		{Method: "init", Desc: "Initialize release configuration"},
		{Method: "changelog", Desc: "Generate changelog"},
		{Method: "validate", Desc: "Comprehensive release readiness validation"},
		{Method: "clean", Desc: "Clean release artifacts and build cache"},
		{Method: "localinstall", Desc: "Build from latest tag and install locally"},
	}
}

func getDocsCommands() []CommandDef {
	return []CommandDef{
		{Method: "default", Desc: "Generate and serve documentation", Aliases: []string{"docs"}},
		{Method: "build", Desc: "Build documentation"},
		{Method: "generate", Desc: "Generate documentation from code"},
		{Method: "serve", Desc: "Serve documentation locally"},
		{Method: "check", Desc: "Check documentation quality"},
		{Method: "godocs", Desc: "Generate godocs"},
		{Method: "examples", Desc: "Generate example documentation"},
		{Method: "readme", Desc: "Generate README documentation"},
		{Method: "api", Desc: "Generate API documentation"},
		{Method: "clean", Desc: "Clean documentation artifacts"},
	}
}

func getToolsCommands() []CommandDef {
	return []CommandDef{
		{Method: "install", Desc: "Install development tools"},
		{Method: "update", Desc: "Update development tools"},
		{Method: "verify", Desc: "Verify installed tools"},
		{Method: "clean", Desc: "Clean tool installations"},
	}
}

func getTmuxCommands() []CommandDef {
	return []CommandDef{
		{
			Method:   "list",
			Desc:     "List all tmux sessions with status",
			Usage:    "magex tmux:list",
			Examples: []string{"magex tmux:list"},
		},
		{
			Method: "start",
			Desc:   "Start Claude Code session in tmux",
			Usage:  "magex tmux:start [dir=PATH] [name=NAME] [model=MODEL]",
			Examples: []string{
				"magex tmux:start",
				"magex tmux:start dir=~/projects/foo",
				"magex tmux:start model=opus",
				"magex tmux:start dir=~/projects/foo name=my-session model=sonnet",
			},
		},
		{
			Method: "attach",
			Desc:   "Attach to an existing tmux session",
			Usage:  "magex tmux:attach name=NAME",
			Examples: []string{
				"magex tmux:attach name=my-session",
			},
		},
		{
			Method: "kill",
			Desc:   "Kill a specific tmux session",
			Usage:  "magex tmux:kill name=NAME",
			Examples: []string{
				"magex tmux:kill name=my-session",
			},
		},
		{
			Method:   "killall",
			Desc:     "Kill all tmux sessions with confirmation",
			Usage:    "magex tmux:killall",
			Examples: []string{"magex tmux:killall"},
		},
		{
			Method:   "status",
			Desc:     "Show tmux session health and status",
			Usage:    "magex tmux:status",
			Examples: []string{"magex tmux:status"},
		},
	}
}

func getGenerateCommands() []CommandDef {
	return []CommandDef{
		{
			Method:  "default",
			Desc:    "Run go generate ./... in every Go module",
			Aliases: []string{"generate"},
			LongDesc: "Run `go generate ./...` in every Go module of the repository, with the\n" +
				"build tags from build.tags or MAGE_X_BUILD_TAGS (and -v in verbose mode).\n" +
				"Modules excluded with test.exclude_modules or MAGE_X_TEST_EXCLUDE_MODULES\n" +
				"are skipped. Each run is limited by MAGE_X_GENERATE_TIMEOUT (default: 10m;\n" +
				"0 means no limit).",
		},
		{Method: "all", Desc: "Same as generate (go generate ./... in every module)"},
		{Method: "mocks", Desc: "Generate mock files"},
		{Method: "proto", Desc: "Generate from protobuf files"},
		{Method: "clean", Desc: "Clean generated files"},
		{
			Method: "check",
			Desc:   "Fail when code generation changes, adds, or deletes files",
			LongDesc: "Run the generation command on a clean working tree and fail when it changes,\n" +
				"adds, or deletes any file. Each drifted file gets an error annotation, the diff\n" +
				"is printed (and added to the GitHub Actions step summary), and the regenerated\n" +
				"files stay in place so a local run leaves the fix ready to commit.\n\n" +
				"Settings:\n" +
				"  - MAGE_X_GENERATE_COMMAND     command to run, without a shell (default: magex generate)\n" +
				"  - MAGE_X_GENERATE_TOOLS       exact module@vX.Y.Z tools to install first (default: none)\n" +
				"  - MAGE_X_GENERATE_DIFF_LINES  diff lines to print (default: 200)\n" +
				"  - MAGE_X_GENERATE_TIMEOUT     timeout for the command (default: 10m)",
			Usage: "magex generate:check",
			Examples: []string{
				"magex generate:check",
				"MAGE_X_GENERATE_COMMAND=\"go generate ./...\" magex generate:check",
				"MAGE_X_GENERATE_TOOLS=golang.org/x/tools/cmd/stringer@v0.30.0 magex generate:check",
			},
		},
	}
}

func getUpdateCommands() []CommandDef {
	return []CommandDef{
		{
			Method:   "check",
			Desc:     "Check whether a newer magex release is available",
			Usage:    "magex update:check",
			Examples: []string{"magex update:check", "magex update --check", "magex update check=true"},
		},
		{
			Method:   "install",
			Desc:     "Update magex to the latest release",
			Usage:    "magex update:install [force=true] [verbose=true] [check=true]",
			Examples: []string{"magex update:install", "magex update:install force=true", "magex update --force"},
		},
	}
}

func getModCommands() []CommandDef {
	return []CommandDef{
		{Method: "tidy", Desc: "Tidy go.mod"},
		{Method: "download", Desc: "Download module dependencies"},
		{Method: "update", Desc: "Update module dependencies"},
		{Method: "clean", Desc: "Clean module cache"},
		{Method: "graph", Desc: "Visualize dependency graph with parameters", Usage: "magex mod:graph [depth=<n>] [format=<type>] [filter=<pattern>] [show_versions=<bool>]", Examples: []string{"magex mod:graph", "magex mod:graph depth=3", "magex mod:graph format=json", "magex mod:graph filter=github.com show_versions=false"}},
		{Method: "why", Desc: "Explain why packages are needed", Usage: "magex mod:why <module1> [module2] ...", Examples: []string{"magex mod:why github.com/stretchr/testify", "magex mod:why github.com/pkg/errors golang.org/x/sync"}},
		{Method: "vendor", Desc: "Create vendor directory"},
		{Method: "init", Desc: "Initialize go.mod"},
		{Method: "verify", Desc: "Verify module dependencies"},
	}
}

func getMetricsCommands() []CommandDef {
	return []CommandDef{
		{Method: "loc", Desc: "Count lines of code (use json for JSON output)"},
		{Method: "coverage", Desc: "Calculate test coverage metrics"},
		{Method: "complexity", Desc: "Analyze code complexity"},
		{Method: "size", Desc: "Calculate binary size metrics"},
		{Method: "quality", Desc: "Generate quality metrics report"},
		{Method: "imports", Desc: "Analyze import dependencies"},
		{Method: "mage", Desc: "Analyze magefiles and targets"},
	}
}

func getBenchCommands() []CommandDef {
	return []CommandDef{
		{Method: "default", Desc: "Run benchmarks with optional parameters (time=duration)", Examples: []string{"magex bench", "magex bench time=50ms", "magex bench time=10s count=3"}},
		{Method: "compare", Desc: "Compare benchmark results with optional file parameters", Examples: []string{"magex bench:compare", "magex bench:compare old=baseline.txt new=current.txt"}},
		{Method: "save", Desc: "Save benchmark results with optional parameters (time=duration, output=file)", Examples: []string{"magex bench:save", "magex bench:save time=1s output=results.txt"}},
		{Method: "cpu", Desc: "Run CPU benchmarks with optional parameters (time=duration, profile=file)", Examples: []string{"magex bench:cpu", "magex bench:cpu time=30s profile=cpu-profile.out"}},
		{Method: "mem", Desc: "Run memory benchmarks with optional parameters (time=duration, profile=file)", Examples: []string{"magex bench:mem", "magex bench:mem time=2s profile=mem-profile.out"}},
		{Method: "profile", Desc: "Generate benchmark profiles with optional parameters (time=duration, cpu-profile=file, mem-profile=file)", Examples: []string{"magex bench:profile", "magex bench:profile time=5s cpu-profile=cpu.prof mem-profile=mem.prof"}},
		{Method: "trace", Desc: "Generate execution traces with optional parameters (time=duration, trace=file)", Examples: []string{"magex bench:trace", "magex bench:trace time=10s trace=bench-trace.out"}},
		{Method: "regression", Desc: "Run regression benchmarks with optional parameters (time=duration, update-baseline=true)", Examples: []string{"magex bench:regression", "magex bench:regression time=5s update-baseline=true"}},
	}
}

func getVetCommands() []CommandDef {
	return []CommandDef{
		{Method: "default", Desc: "Run go vet", Aliases: []string{"vet"}},
	}
}

func getConfigureCommands() []CommandDef {
	return []CommandDef{
		{Method: "init", Desc: "Initialize configuration"},
		{Method: "show", Desc: "Show current configuration"},
		{Method: "update", Desc: "Update configuration"},
		{Method: "export", Desc: "Export configuration"},
		{Method: "import", Desc: "Import configuration"},
		{Method: "validate", Desc: "Validate configuration"},
		{Method: "schema", Desc: "Show configuration schema"},
	}
}

func getHelpCommands() []CommandDef {
	return []CommandDef{
		{Method: "default", Desc: "Show help", Aliases: []string{"help"}},
		{
			Method:   "commands",
			Desc:     "List all available commands (add json=true for machine-readable output)",
			Usage:    "magex help:commands [json=true]",
			Examples: []string{"magex help:commands", "magex help:commands json=true"},
		},
		{
			Method:   "command",
			Desc:     "Show help for a specific command (add json=true for machine-readable output)",
			Usage:    "magex help:command command=<name> [json=true]",
			Examples: []string{"magex help:command command=test:run", "magex help:command command=test:run json=true", "magex help:command command=test"},
		},
		{Method: "examples", Desc: "Show usage examples"},
		{Method: "gettingstarted", Desc: "Getting started guide"},
		{Method: "completions", Desc: "Setup shell completions"},
		{Method: "topics", Desc: "List help topics"},
	}
}

// versionBumpLongDesc is version:bump's detailed help, which documents the
// JSON line that json prints. Scripts read its field names, so they must not
// change.
const versionBumpLongDesc = "Create the next version tag, optionally on another branch (branch=) and\n" +
	"pushed to origin (push).\n\n" +
	"With branch=, the branch is first updated from origin with git pull --rebase.\n" +
	"With ff-only (or ff-only=true), it is fast-forwarded to origin/<branch> instead,\n" +
	"which needs no upstream; if it has commits origin doesn't have, the bump fails\n" +
	"and tags nothing.\n\n" +
	"With json (or json=true), magex prints its usual output and then, as the last\n" +
	"line of stdout, one JSON object describing the outcome, on success and on\n" +
	"failure; the exit status is unchanged. When stdout and stderr are merged, it\n" +
	"is the last line that starts with {. A run that fails partway fills in what it\n" +
	"reached. The fields:\n" +
	"  from, to     the version bumped from and to, as vX.Y.Z, or \"\"\n" +
	"  bump         patch, minor, or major\n" +
	"  expect       the version expect= pinned, as vX.Y.Z, or \"\"\n" +
	"  dryRun       whether this was a dry-run, which tags nothing\n" +
	"  tag          the tag created, or \"\"\n" +
	"  commit       the full SHA of the commit the tag points at, or \"\"\n" +
	"  pushed       true only if origin has the tag at that commit\n" +
	"  startBranch  the branch the clone was on, or \"\" when HEAD was detached\n" +
	"  branch       the branch the clone ended on, or \"\" when HEAD is detached\n" +
	"  warnings     the warnings printed, as plain text, always a list\n" +
	"  error        the error the run failed with, or \"\"\n" +
	"json can't be combined with module."

func getVersionCommands() []CommandDef {
	return []CommandDef{
		{Method: "show", Desc: "Display current version information"},
		// version:check and version:update are registered explicitly below as
		// deprecated aliases over the go-selfupdate-backed update surface.
		{Method: "bump", Desc: "Bump version with parameters: bump=<major|minor|patch> branch=<branch-name> push dry-run force major-confirm expect=<vX.Y.Z> (fail, tagging nothing, unless the bump creates that version) json (end stdout with the outcome as one JSON line) ff-only (with branch=, fast-forward the branch to origin's instead of pull --rebase; fail, tagging nothing, if it has commits origin doesn't have)", LongDesc: versionBumpLongDesc, Usage: "magex version:bump [bump=<type>] [branch=<branch-name>] [push] [dry-run] [force] [major-confirm] [expect=<vX.Y.Z>] [json] [ff-only]", Examples: []string{"magex version:bump bump=patch branch=master push", "magex version:bump bump=minor branch=main", "magex version:bump bump=major major-confirm branch=master push", "magex version:bump bump=patch branch=master push expect=v1.4.3", "magex version:bump bump=patch branch=master push json", "magex version:bump bump=patch branch=master push ff-only", "magex version:bump bump=patch dry-run", "magex version:bump bump=patch"}},
		{Method: "changelog", Desc: "Generate changelog from git history with parameters: from=<tag> to=<tag>", Usage: "magex version:changelog [from=<tag>] [to=<tag>]", Examples: []string{"magex version:changelog", "magex version:changelog from=v1.0.0", "magex version:changelog from=v1.0.0 to=v1.1.0"}},
		{Method: "tag", Desc: "Create version tag"},
	}
}

func getInstallCommands() []CommandDef {
	return []CommandDef{
		{Method: "default", Desc: "Default installation"},
		{Method: "local", Desc: "Install locally"},
		{Method: "binary", Desc: "Install project binary"},
		{Method: "tools", Desc: "Install development tools"},
		{Method: "go", Desc: "Install Go"},
		{Method: "stdlib", Desc: "Install Go standard library"},
		{Method: "systemwide", Desc: "Install system-wide"},
		{Method: "deps", Desc: "Install dependencies"},
		{Method: "mage", Desc: "Install mage"},
		{Method: "githooks", Desc: "Install git hooks"},
		{Method: "ci", Desc: "Install CI components"},
		{Method: "certs", Desc: "Install certificates"},
		{Method: "package", Desc: "Install package"},
		{Method: "all", Desc: "Install everything"},
		{Method: "uninstall", Desc: "Remove installation"},
	}
}

func getYamlCommands() []CommandDef {
	return []CommandDef{
		{Method: "init", Desc: "Create mage.yaml configuration"},
		{Method: "validate", Desc: "Validate YAML configuration"},
		{Method: "show", Desc: "Show current YAML configuration"},
		{Method: "update", Desc: "Update YAML configuration"},
		{Method: "template", Desc: "Generate YAML templates"},
	}
}

func getBmadCommands() []CommandDef {
	return []CommandDef{
		{Method: "install", Desc: "Install BMAD prerequisites (npm, npx, bmad-method)"},
		{Method: "check", Desc: "Verify BMAD installation and version"},
		{Method: "upgrade", Desc: "Upgrade BMAD to latest version"},
	}
}

func getAgentOSCommands() []CommandDef {
	return []CommandDef{
		{Method: "install", Desc: "Install Agent OS (base + project)"},
		{Method: "check", Desc: "Verify Agent OS installation and version"},
		{Method: "upgrade", Desc: "Upgrade Agent OS with user data preservation"},
	}
}

func getAWSCommands() []CommandDef {
	return []CommandDef{
		{
			Method:   "login",
			Desc:     "Smart AWS login - detects setup state and performs MFA refresh",
			Usage:    "magex aws:login [profile=<name>]",
			Examples: []string{"magex aws:login", "magex aws:login profile=production"},
		},
		{
			Method:   "setup",
			Desc:     "Interactive AWS credential setup (Access Key, Secret, MFA Serial)",
			Usage:    "magex aws:setup [profile=<name>]",
			Examples: []string{"magex aws:setup", "magex aws:setup profile=staging"},
		},
		{
			Method:   "refresh",
			Desc:     "Refresh AWS session credentials using MFA token",
			Usage:    "magex aws:refresh [profile=<name>] [duration=<seconds>]",
			Examples: []string{"magex aws:refresh", "magex aws:refresh profile=prod", "magex aws:refresh duration=28800"},
		},
		{
			Method:   "status",
			Desc:     "Show AWS credential status for profiles",
			Usage:    "magex aws:status [profile=<name>]",
			Examples: []string{"magex aws:status", "magex aws:status profile=dev"},
		},
	}
}

func getSpeckitCommands() []CommandDef {
	return []CommandDef{
		{Method: "install", Desc: "Install spec-kit prerequisites (uv, uvx, specify-cli)"},
		{Method: "check", Desc: "Verify spec-kit installation and configuration"},
		{Method: "upgrade", Desc: "Upgrade spec-kit to latest version"},
	}
}

func getOpenapiCommands() []CommandDef {
	return []CommandDef{
		{
			Method: "breaking",
			Desc:   "Fail on OpenAPI breaking changes since the base unless an allow rule covers them",
			LongDesc: "Compare every OpenAPI spec matched by MAGE_X_OPENAPI_SPECS with the comparison base\n" +
				"(MAGE_X_OPENAPI_BASE: pr-base or last-tag) using oasdiff, and fail on breaking changes.\n\n" +
				"A breaking change passes, reported as a warning, when an enabled allow rule covers it:\n" +
				"  - pre-v1: the base spec's info.version is below 1.0.0\n" +
				"  - major bump: info.version gains a major version\n" +
				"  - path version: the change's path family gains a higher /vN version\n" +
				"  - ignore file: the change is listed in the oasdiff ignore file (.oasdiff-ignore)\n\n" +
				"The check is skipped when nothing changed since the base, or when there is no base\n" +
				"outside pull request and merge queue events (there, a missing base is an error).\n" +
				"Parameters: base=<ref> compares against a ref; spec=<path> checks only that spec.",
			Usage: "magex openapi:breaking [base=<ref>] [spec=<path>]",
			Examples: []string{
				"magex openapi:breaking",
				"magex openapi:breaking base=origin/main",
				"magex openapi:breaking spec=api/openapi.yaml",
				"MAGE_X_OPENAPI_BASE=last-tag magex openapi:breaking",
			},
		},
		{
			Method: "changelog",
			Desc:   "Print the oasdiff changelog of changed OpenAPI specs (job summary in Actions)",
			LongDesc: "Write the oasdiff changelog of every changed OpenAPI spec as markdown: to the GitHub\n" +
				"Actions job summary when GITHUB_STEP_SUMMARY is set, otherwise to stdout.\n" +
				"It never fails on breaking changes; use openapi:breaking for that.",
			Usage: "magex openapi:changelog [base=<ref>] [spec=<path>]",
			Examples: []string{
				"magex openapi:changelog",
				"magex openapi:changelog base=v1.4.0",
			},
		},
		{
			Method: "lint",
			Desc:   "Lint OpenAPI specs with vacuum and fail at MAGE_X_OPENAPI_LINT_FAIL_SEVERITY",
			LongDesc: "Lint every OpenAPI spec matched by MAGE_X_OPENAPI_SPECS with vacuum, using\n" +
				"MAGE_X_OPENAPI_LINT_RULESET (default: .vacuum.yaml, else .spectral.yaml, else vacuum's\n" +
				"recommended rules), and fail when a finding meets MAGE_X_OPENAPI_LINT_FAIL_SEVERITY\n" +
				"(error, warn, info, hint, or none; default error).",
			Usage: "magex openapi:lint [spec=<path>]",
			Examples: []string{
				"magex openapi:lint",
				"MAGE_X_OPENAPI_LINT_FAIL_SEVERITY=warn magex openapi:lint",
			},
		},
	}
}

// postgresSettingsHelp lists the settings every postgres:* command reads.
const postgresSettingsHelp = "Settings (environment variables, all optional; see docs/CONFIGURATION.md):\n" +
	"  MAGE_X_POSTGRES_IMAGE, _DB, _USER, _PASSWORD, _PORT, _EXTENSIONS, _INIT_SQL,\n" +
	"  _INITDB_ARGS, _URL_ENV (default DATABASE_URL), _HEALTH_RETRIES, _HEALTH_INTERVAL,\n" +
	"  _HEALTH_TIMEOUT, and _CONTAINER.\n" +
	"The password defaults to a fixed test credential, not a secret: the database is\n" +
	"disposable and only listens on 127.0.0.1."

func getPostgresCommands() []CommandDef {
	return []CommandDef{
		{
			Method: "up",
			Desc:   "Start a disposable PostgreSQL container for tests and print its URL",
			LongDesc: "Start a PostgreSQL container for this repository (named magex-pg-<hash of the\n" +
				"repository path>), published on 127.0.0.1 only, with a tmpfs on\n" +
				"/var/lib/postgresql and on every VOLUME the image declares, so nothing is\n" +
				"written to disk.\n\n" +
				"Runs take turns through a lock file, so a second postgres:up waits until the\n" +
				"first has finished setting the container up. A running container with the\n" +
				"same settings is reused; a stopped, paused, half-created, or outdated one is\n" +
				"recreated. postgres:up then waits until PostgreSQL is ready,\n" +
				"creates the extensions, runs the init SQL files (new containers only), and\n" +
				"exports the URL like postgres:setup. Progress goes to stderr; locally the only\n" +
				"stdout line is export DATABASE_URL='...', so eval \"$(magex postgres:up)\" sets\n" +
				"it in a POSIX shell (do not add -v, which prints a banner on stdout; on Windows\n" +
				"use postgres:test).\n\n" +
				postgresSettingsHelp,
			Usage:    "magex postgres:up",
			Examples: []string{"magex postgres:up", "eval \"$(magex postgres:up)\"", "MAGE_X_POSTGRES_PORT=55432 magex postgres:up"},
		},
		{
			Method:   "down",
			Desc:     "Remove the PostgreSQL container started by postgres:up",
			LongDesc: "Remove this repository's postgres:up container. Succeeds when it is already gone.\nIt never removes MAGE_X_POSTGRES_CONTAINER or containers magex did not create.",
			Usage:    "magex postgres:down",
			Examples: []string{"magex postgres:down"},
		},
		{
			Method: "setup",
			Desc:   "Wait for PostgreSQL, create extensions, run init SQL, and export its URL",
			LongDesc: "Prepare an already running PostgreSQL server, such as a GitHub Actions service\n" +
				"container:\n" +
				"  1. Wait until it is ready over TCP: docker exec <container> pg_isready, then a\n" +
				"     probe of 127.0.0.1:<port> from this machine, when a container is known\n" +
				"     (MAGE_X_POSTGRES_CONTAINER, else a matching postgres:up container); else\n" +
				"     pg_isready on PATH; else a PostgreSQL SSLRequest probe of 127.0.0.1:<port>.\n" +
				"  2. Create MAGE_X_POSTGRES_EXTENSIONS and run MAGE_X_POSTGRES_INIT_SQL with psql\n" +
				"     (docker exec -i <container> psql, else psql on PATH). Init SQL files are\n" +
				"     psql scripts trusted like the repository's code: meta-commands such as \\!\n" +
				"     run programs wherever psql runs.\n" +
				"  3. Export the URL under MAGE_X_POSTGRES_URL_ENV: appended to GITHUB_ENV in\n" +
				"     GitHub Actions, printed as export NAME='url' elsewhere. It warns when an\n" +
				"     env file magex loads at startup sets the same variable.\n\n" +
				"In a workflow, set MAGE_X_POSTGRES_CONTAINER: ${{ job.services.postgres.id }}.\n\n" +
				postgresSettingsHelp,
			Usage:    "magex postgres:setup",
			Examples: []string{"magex postgres:setup", "eval \"$(magex postgres:setup)\""},
		},
		{
			Method: "test",
			Desc:   "Run tests against a disposable PostgreSQL container, then remove it",
			LongDesc: "Run postgres:up, then the magex test target with the database URL in its\n" +
				"environment (listed in MAGE_X_ENV_PRESERVE, so the repository's env files\n" +
				"cannot replace it), then remove the container if this run created it, also\n" +
				"when the tests fail or are interrupted. A container it reused, e.g. from\n" +
				"postgres:up, is left running. The exit status is 1 when the tests or the\n" +
				"setup fail. Concurrent runs in one checkout share the container, and the\n" +
				"one that created it removes it when done: use keep=true there, or separate\n" +
				"checkouts.\n\n" +
				"Parameters:\n" +
				"  target=<test target>  test (default) or test:<name>, e.g. target=test:race\n" +
				"  keep=true             leave the container running afterwards\n" +
				"Any other argument is passed to the test target unchanged.\n\n" +
				postgresSettingsHelp,
			Usage: "magex postgres:test [target=test] [keep=true] [args for the test target...]",
			Examples: []string{
				"magex postgres:test",
				"magex postgres:test target=test:race",
				"magex postgres:test target=test:run name=TestStore pkg=./internal/store",
				"magex postgres:test keep=true",
			},
		},
	}
}

func getMigrationsCommands() []CommandDef {
	return []CommandDef{
		{
			Method: "lint",
			Desc:   "Lint SQL migrations with squawk (files changed since the base by default)",
			LongDesc: "Lint the migration files matching MAGE_X_MIGRATION_PATHS (default\n" +
				"db/migrations/**/*.sql) with squawk, the PostgreSQL migration linter. magex\n" +
				"downloads a sha256-pinned squawk into its tool cache on first use.\n\n" +
				"By default only files added or modified since the comparison base are linted\n" +
				"(MAGE_X_BASE_REF, else the pull request base, the push's previous commit, or\n" +
				"origin/HEAD). Without a base every file is linted; with a base and no changed\n" +
				"migration the check passes with a notice. Globs that match no files at all are\n" +
				"a configuration error.\n\n" +
				"Every violation is printed as file:line:col with its squawk/<rule> title,\n" +
				"emitted as an error annotation in GitHub Actions, and listed in the step\n" +
				"summary. Any violation fails the command.\n\n" +
				"Parameters:\n" +
				"  all=true  lint every migration file, not only the changed ones\n\n" +
				"Settings (environment variables; see docs/CONFIGURATION.md):\n" +
				"  MAGE_X_MIGRATION_PATHS, MAGE_X_MIGRATION_LINT_CHANGED_ONLY (default true),\n" +
				"  MAGE_X_SQUAWK_CONFIG (default: squawk finds .squawk.toml), and\n" +
				"  MAGE_X_SQUAWK_PG_VERSION (default: pg_version in the squawk config, else the\n" +
				"  tag of a postgres image in MAGE_X_POSTGRES_IMAGE).",
			Usage: "magex migrations:lint [all=true]",
			Examples: []string{
				"magex migrations:lint",
				"magex migrations:lint all=true",
				"MAGE_X_BASE_REF=origin/main magex migrations:lint",
			},
		},
		{
			Method: "apply",
			Desc:   "Apply migrations to scratch PostgreSQL databases, fresh and as an upgrade, and compare schemas",
			LongDesc: "Check that the migrations apply, using MAGE_X_MIGRATE_COMMAND (required, e.g.\n" +
				"go run ./cmd/migrate up). The command runs without a shell and receives the\n" +
				"scratch database's URL in DATABASE_URL (MAGE_X_POSTGRES_URL_ENV).\n\n" +
				"  fresh              recreate magex_migrate_fresh and run the command once\n" +
				"  upgrade            recreate magex_migrate_upgrade, run the command from a\n" +
				"                     temporary worktree of the last release, then again at HEAD\n" +
				"  schema comparison  pg_dump both databases; their schemas must match, which\n" +
				"                     catches edits to migrations that were already released\n" +
				"Each phase also checks that the command created tables in its database.\n\n" +
				"The upgrade starts from base=<ref>, else MAGE_X_MIGRATE_BASE_REF, else the\n" +
				"latest vX.Y.Z tag below HEAD reachable from the comparison base (or HEAD);\n" +
				"without one it is skipped with a notice. Both scratch databases are dropped\n" +
				"afterwards, also after a failure or interrupt. PostgreSQL must be running:\n" +
				"magex postgres:up locally, or a service container in CI with magex postgres:setup.\n\n" +
				"Parameters:\n" +
				"  fresh-only=true  skip the upgrade check\n" +
				"  base=<ref>       start the upgrade check from this branch, tag, or commit\n\n" +
				"Settings: MAGE_X_MIGRATE_COMMAND, MAGE_X_MIGRATE_BASE_REF, MAGE_X_MIGRATE_TIMEOUT\n" +
				"(default 10m per run), MAGE_X_MIGRATE_SCHEMA_COMPARE (default true),\n" +
				"MAGE_X_MIGRATE_SCHEMA_EXCLUDE (default: migration tools' tables), and the\n" +
				"MAGE_X_POSTGRES_* connection settings.",
			Usage: "magex migrations:apply [fresh-only=true] [base=<ref>]",
			Examples: []string{
				"MAGE_X_MIGRATE_COMMAND='go run ./cmd/migrate up' magex migrations:apply",
				"magex migrations:apply fresh-only=true",
				"magex migrations:apply base=v1.4.0",
			},
		},
	}
}

// ============================================================================
// Method Bindings - Type-Safe Function References
// ============================================================================

func buildMethodBindings(b mage.Build) map[string]MethodBinding {
	return map[string]MethodBinding{
		"default":  {NoArgs: b.Default},
		"all":      {NoArgs: b.All},
		"linux":    {NoArgs: b.Linux},
		"darwin":   {NoArgs: b.Darwin},
		"windows":  {NoArgs: b.Windows},
		"clean":    {NoArgs: b.Clean},
		"install":  {NoArgs: b.Install},
		"dev":      {NoArgs: b.Dev},
		"generate": {NoArgs: b.Generate},
		"prebuild": {NoArgs: b.PreBuild},
	}
}

func testMethodBindings(t mage.Test) map[string]MethodBinding {
	return map[string]MethodBinding{
		"default":     {WithArgs: t.Default},
		"unit":        {WithArgs: t.Unit},
		"full":        {WithArgs: t.Full},
		"short":       {WithArgs: t.Short},
		"race":        {WithArgs: t.Race},
		"cover":       {WithArgs: t.Cover},
		"coverrace":   {WithArgs: t.CoverRace},
		"coverreport": {NoArgs: t.CoverReport},
		"coverhtml":   {NoArgs: t.CoverHTML},
		"fuzz":        {WithArgs: t.Fuzz},
		"fuzzshort":   {WithArgs: t.FuzzShort},
		"bench":       {WithArgs: t.Bench},
		"benchshort":  {WithArgs: t.BenchShort},
		"integration": {NoArgs: t.Integration},
		"ci":          {NoArgs: t.CI},
		"parallel":    {NoArgs: t.Parallel},
		"nolint":      {NoArgs: t.NoLint},
		"cinorace":    {NoArgs: t.CINoRace},
		// "run" is registered separately in registerTestCommands with WithArgs + Options + test:specific alias
		"coverage": {WithArgs: t.Coverage},
		"vet":      {NoArgs: t.Vet},
	}
}

func lintMethodBindings(l mage.Lint) map[string]MethodBinding {
	return map[string]MethodBinding{
		"default": {NoArgs: l.Default},
		"fix":     {NoArgs: l.Fix},
		"ci":      {NoArgs: l.CI},
		"fast":    {NoArgs: l.Fast},
		"issues":  {NoArgs: l.Issues},
	}
}

func formatMethodBindings(f mage.Format) map[string]MethodBinding {
	return map[string]MethodBinding{
		"default": {NoArgs: f.Default},
		"check":   {NoArgs: f.Check},
		"fix":     {NoArgs: f.Fix},
		"imports": {NoArgs: f.Imports},
	}
}

func depsMethodBindings(d mage.Deps) map[string]MethodBinding {
	return map[string]MethodBinding{
		"default":  {NoArgs: d.Default},
		"update":   {WithArgs: d.UpdateWithArgs},
		"tidy":     {NoArgs: d.Tidy},
		"download": {NoArgs: d.Download},
		"vendor":   {NoArgs: d.Vendor},
		"verify":   {NoArgs: d.Verify},
		"outdated": {NoArgs: d.Outdated},
		"graph":    {NoArgs: d.Graph},
		"licenses": {NoArgs: d.Licenses},
	}
}

func gitMethodBindings(g mage.Git) map[string]MethodBinding {
	return map[string]MethodBinding{
		"status":    {NoArgs: g.Status},
		"diff":      {NoArgs: g.Diff},
		"tag":       {WithArgs: g.TagWithArgs},
		"tagremove": {WithArgs: g.TagRemoveWithArgs},
		"tagupdate": {WithArgs: g.TagUpdate},
		"log":       {NoArgs: g.Log},
		"branch":    {NoArgs: g.Branch},
		"pull":      {NoArgs: g.Pull},
		"commit":    {WithArgs: g.Commit},
		"init":      {NoArgs: g.Init},
		"add":       {WithArgs: g.Add},
		"clone":     {NoArgs: g.Clone},
	}
}

func releaseMethodBindings(r mage.Release) map[string]MethodBinding {
	return map[string]MethodBinding{
		"default":      {WithArgs: r.Default},
		"test":         {NoArgs: r.Test},
		"snapshot":     {NoArgs: r.Snapshot},
		"check":        {NoArgs: r.Check},
		"init":         {NoArgs: r.Init},
		"changelog":    {NoArgs: r.Changelog},
		"validate":     {NoArgs: r.Validate},
		"clean":        {NoArgs: r.Clean},
		"localinstall": {NoArgs: r.LocalInstall},
	}
}

func docsMethodBindings(d mage.Docs) map[string]MethodBinding {
	return map[string]MethodBinding{
		"default":  {NoArgs: d.Default},
		"build":    {NoArgs: d.Build},
		"generate": {NoArgs: d.Generate},
		"serve":    {NoArgs: d.Serve},
		"check":    {NoArgs: d.Check},
		"godocs":   {WithArgs: d.GoDocs},
		"examples": {NoArgs: d.Examples},
		"readme":   {NoArgs: d.Readme},
		"api":      {NoArgs: d.API},
		"clean":    {NoArgs: d.Clean},
	}
}

func toolsMethodBindings(t mage.Tools) map[string]MethodBinding {
	return map[string]MethodBinding{
		"install": {NoArgs: t.Install},
		"update":  {NoArgs: t.Update},
		"verify":  {NoArgs: t.Verify},
		"clean":   {NoArgs: t.Clean},
	}
}

func tmuxMethodBindings(tmux mage.Tmux) map[string]MethodBinding {
	return map[string]MethodBinding{
		"list":    {NoArgs: tmux.List},
		"start":   {WithArgs: tmux.Start},
		"attach":  {WithArgs: tmux.Attach},
		"kill":    {WithArgs: tmux.Kill},
		"killall": {NoArgs: tmux.KillAll},
		"status":  {WithArgs: tmux.Status},
	}
}

func generateMethodBindings(g mage.Generate) map[string]MethodBinding {
	return map[string]MethodBinding{
		"default": {NoArgs: g.Default},
		"all":     {NoArgs: g.All},
		"mocks":   {NoArgs: g.Mocks},
		"proto":   {NoArgs: g.Proto},
		"clean":   {NoArgs: g.Clean},
		"check":   {NoArgs: g.Check},
	}
}

func updateMethodBindings(u mage.Update) map[string]MethodBinding {
	return map[string]MethodBinding{
		"check":   {WithArgs: u.Check},
		"install": {WithArgs: u.Install},
	}
}

func modMethodBindings(m mage.Mod) map[string]MethodBinding {
	return map[string]MethodBinding{
		"tidy":     {NoArgs: m.Tidy},
		"download": {NoArgs: m.Download},
		"update":   {NoArgs: m.Update},
		"clean":    {NoArgs: m.Clean},
		"graph":    {WithArgs: m.Graph},
		"why":      {WithArgs: m.Why}, // Mod.Why takes args ...string
		"vendor":   {NoArgs: m.Vendor},
		"init":     {NoArgs: m.Init},
		"verify":   {NoArgs: m.Verify},
	}
}

func metricsMethodBindings(m mage.Metrics) map[string]MethodBinding {
	return map[string]MethodBinding{
		"loc":        {WithArgs: m.LOC},
		"coverage":   {NoArgs: m.Coverage},
		"complexity": {NoArgs: m.Complexity},
		"size":       {NoArgs: m.Size},
		"quality":    {NoArgs: m.Quality},
		"imports":    {NoArgs: m.Imports},
		"mage":       {NoArgs: m.Mage},
	}
}

func benchMethodBindings(b mage.Bench) map[string]MethodBinding {
	return map[string]MethodBinding{
		"default":    {NoArgs: b.Default, WithArgs: b.DefaultWithArgs},
		"compare":    {NoArgs: b.Compare, WithArgs: b.CompareWithArgs},
		"save":       {NoArgs: b.Save, WithArgs: b.SaveWithArgs},
		"cpu":        {NoArgs: b.CPU, WithArgs: b.CPUWithArgs},
		"mem":        {NoArgs: b.Mem, WithArgs: b.MemWithArgs},
		"profile":    {NoArgs: b.Profile, WithArgs: b.ProfileWithArgs},
		"trace":      {NoArgs: b.Trace, WithArgs: b.TraceWithArgs},
		"regression": {NoArgs: b.Regression, WithArgs: b.RegressionWithArgs},
	}
}

func vetMethodBindings(v mage.Vet) map[string]MethodBinding {
	return map[string]MethodBinding{
		"default": {NoArgs: v.Default},
	}
}

func configureMethodBindings(c mage.Configure) map[string]MethodBinding {
	return map[string]MethodBinding{
		"init":     {NoArgs: c.Init},
		"show":     {NoArgs: c.Show},
		"update":   {NoArgs: c.Update},
		"export":   {NoArgs: c.Export},
		"import":   {NoArgs: c.Import},
		"validate": {NoArgs: c.Validate},
		"schema":   {NoArgs: c.Schema},
	}
}

func helpMethodBindings(h mage.Help) map[string]MethodBinding {
	return map[string]MethodBinding{
		"default":        {NoArgs: h.Default},
		"commands":       {WithArgs: h.Commands},
		"command":        {WithArgs: h.Command},
		"examples":       {NoArgs: h.Examples},
		"gettingstarted": {NoArgs: h.GettingStarted},
		"completions":    {NoArgs: h.Completions},
		"topics":         {NoArgs: h.Topics},
	}
}

func versionMethodBindings(v mage.Version) map[string]MethodBinding {
	return map[string]MethodBinding{
		"show":      {NoArgs: v.Show},
		"bump":      {WithArgs: v.Bump},
		"changelog": {WithArgs: v.Changelog},
		"tag":       {WithArgs: v.Tag}, // Version.Tag takes _ ...string
		// "check" and "update" are registered explicitly (deprecated aliases).
	}
}

func installMethodBindings(i mage.Install) map[string]MethodBinding {
	return map[string]MethodBinding{
		"default":    {NoArgs: i.Default},
		"local":      {NoArgs: i.Local},
		"binary":     {NoArgs: i.Binary},
		"tools":      {NoArgs: i.Tools},
		"go":         {NoArgs: i.Go},
		"stdlib":     {NoArgs: i.Stdlib},
		"systemwide": {NoArgs: i.SystemWide},
		"deps":       {NoArgs: i.Deps},
		"mage":       {NoArgs: i.Mage},
		"githooks":   {NoArgs: i.GitHooks},
		"ci":         {NoArgs: i.CI},
		"certs":      {NoArgs: i.Certs},
		"package":    {NoArgs: i.Package},
		"all":        {NoArgs: i.All},
		"uninstall":  {NoArgs: i.Uninstall},
	}
}

func yamlMethodBindings(y mage.Yaml) map[string]MethodBinding {
	return map[string]MethodBinding{
		"init":     {NoArgs: y.Init},
		"validate": {NoArgs: y.Validate},
		"show":     {NoArgs: y.Show},
		"update":   {NoArgs: y.Update},
		"template": {NoArgs: y.Template},
	}
}

func bmadMethodBindings(b mage.Bmad) map[string]MethodBinding {
	return map[string]MethodBinding{
		"install": {NoArgs: b.Install},
		"check":   {NoArgs: b.Check},
		"upgrade": {NoArgs: b.Upgrade},
	}
}

func agentosMethodBindings(a mage.AgentOS) map[string]MethodBinding {
	return map[string]MethodBinding{
		"install": {NoArgs: a.Install},
		"check":   {NoArgs: a.Check},
		"upgrade": {NoArgs: a.Upgrade},
	}
}

func awsMethodBindings(a mage.AWS) map[string]MethodBinding {
	return map[string]MethodBinding{
		"login":   {NoArgs: a.LoginNoArgs, WithArgs: a.Login},
		"setup":   {NoArgs: a.SetupNoArgs, WithArgs: a.Setup},
		"refresh": {NoArgs: a.RefreshNoArgs, WithArgs: a.Refresh},
		"status":  {NoArgs: a.StatusNoArgs, WithArgs: a.Status},
	}
}

func speckitMethodBindings(s mage.Speckit) map[string]MethodBinding {
	return map[string]MethodBinding{
		"install": {NoArgs: s.Install},
		"check":   {NoArgs: s.Check},
		"upgrade": {NoArgs: s.Upgrade},
	}
}

func openapiMethodBindings(o mage.Openapi) map[string]MethodBinding {
	return map[string]MethodBinding{
		"breaking":  {WithArgs: o.Breaking},
		"changelog": {WithArgs: o.Changelog},
		"lint":      {WithArgs: o.Lint},
	}
}

func postgresMethodBindings(p mage.Postgres) map[string]MethodBinding {
	return map[string]MethodBinding{
		"up":    {NoArgs: p.Up},
		"down":  {NoArgs: p.Down},
		"setup": {NoArgs: p.Setup},
		"test":  {WithArgs: p.Test},
	}
}

func migrationsMethodBindings(m mage.Migrations) map[string]MethodBinding {
	return map[string]MethodBinding{
		"lint":  {WithArgs: m.Lint},
		"apply": {WithArgs: m.Apply},
	}
}

// ============================================================================
// Registration Functions
// ============================================================================

// RegisterAll registers all built-in MAGE-X commands with the registry
// This is called automatically by the magex binary
func RegisterAll(reg *registry.Registry) {
	if reg == nil {
		reg = registry.Global()
	}

	// Prevent double registration
	if reg.IsRegistered() {
		return
	}
	reg.SetRegistered(true)

	// Register all namespace commands
	registerBuildCommands(reg)
	registerTestCommands(reg)
	registerLintCommands(reg)
	registerFormatCommands(reg)
	registerDepsCommands(reg)
	registerGitCommands(reg)
	registerReleaseCommands(reg)
	registerDocsCommands(reg)
	registerToolsCommands(reg)
	registerTmuxCommands(reg)
	registerGenerateCommands(reg)
	registerUpdateCommands(reg)
	registerModCommands(reg)
	registerMetricsCommands(reg)
	registerBenchCommands(reg)
	registerVetCommands(reg)
	registerConfigureCommands(reg)
	registerHelpCommands(reg)
	registerVersionCommands(reg)
	registerInstallCommands(reg)
	registerYamlCommands(reg)
	registerAgentOSCommands(reg)
	registerBmadCommands(reg)
	registerAWSCommands(reg)
	registerSpeckitCommands(reg)
	registerOpenapiCommands(reg)
	registerPostgresCommands(reg)
	registerMigrationsCommands(reg)
	registerTopLevelCommands(reg)
}

func registerBuildCommands(reg *registry.Registry) {
	b := mage.Build{}
	registerNamespaceCommands(reg, "build", "Build", getBuildCommands(), buildMethodBindings(b))
}

func registerTestCommands(reg *registry.Registry) {
	t := mage.Test{}
	registerNamespaceCommands(reg, "test", "Test", getTestCommands(), testMethodBindings(t))

	// Special case: test:run with Options + test:specific alias.
	// Lets agents/users run a single test (-run pattern) and/or a single package.
	reg.MustRegister(
		registry.NewNamespaceCommand("test", "run").
			WithDescription("Run a specific test by name and/or in a specific package").
			WithLongDescription("Run a focused subset of the Go test suite.\n\n"+
				"Both parameters are optional:\n"+
				"  - name=<TestPattern>   passes -run <pattern> to `go test`\n"+
				"  - pkg=<./path/...>     restricts execution to one package (default ./...)\n\n"+
				"With no arguments, this runs `go test ./...` (every package).").
			WithArgsFunc(t.Run).
			WithCategory("Test").
			WithAliases("test:specific").
			WithUsage("magex test:run [name=<TestPattern>] [pkg=<./path>]").
			WithExamples(
				"magex test:run",
				"magex test:run pkg=./pkg/mage",
				"magex test:run name=TestFoo",
				"magex test:run name=TestFoo pkg=./pkg/mage",
				"magex test:specific name=TestFoo pkg=./pkg/mage",
			).
			WithOptions(
				registry.CommandOption{
					Name:        "name",
					Description: "Test name regex (passed to `go test -run`)",
					Type:        "string",
				},
				registry.CommandOption{
					Name:        "pkg",
					Description: "Package path (e.g. ./pkg/mage). Defaults to ./...",
					Type:        "string",
					Default:     "./...",
				},
			).
			MustBuild(),
	)
}

func registerLintCommands(reg *registry.Registry) {
	l := mage.Lint{}
	registerNamespaceCommands(reg, "lint", "Lint", getLintCommands(), lintMethodBindings(l))
}

func registerFormatCommands(reg *registry.Registry) {
	f := mage.Format{}
	registerNamespaceCommands(reg, "format", "Format", getFormatCommands(), formatMethodBindings(f))
}

func registerDepsCommands(reg *registry.Registry) {
	d := mage.Deps{}
	registerNamespaceCommands(reg, "deps", "Dependencies", getDepsCommands(), depsMethodBindings(d))

	// Special case: deps:audit with Options and LongDescription (kept as explicit builder)
	reg.MustRegister(
		registry.NewNamespaceCommand("deps", "audit").
			WithDescription("Security audit of dependencies (govulncheck)").
			WithLongDescription("Run govulncheck to scan dependencies for known vulnerabilities.\n\n"+
				"Supports exclusions for known/accepted vulnerabilities via CVE IDs or OSV IDs (GO-YYYY-NNNN):\n"+
				"  - Environment variable: MAGE_X_CVE_EXCLUDES (comma-separated CVE/OSV IDs)\n"+
				"  - Command parameter: exclude=CVE-2024-38513,GO-2026-4514\n\n"+
				"When exclusions are specified, the scan will only fail if non-excluded\n"+
				"vulnerabilities are found. Excluded vulnerabilities are reported as warnings.").
			WithArgsFunc(func(args ...string) error { return d.Audit(args...) }).
			WithCategory("Dependencies").
			WithUsage("magex deps:audit [exclude=CVE-ID|OSV-ID,...]").
			WithExamples(
				"magex deps:audit",
				"magex deps:audit exclude=CVE-2024-38513",
				"magex deps:audit exclude=CVE-2024-38513,CVE-2023-45142",
				"magex deps:audit exclude=GO-2026-4514",
				"MAGE_X_CVE_EXCLUDES=CVE-2024-38513,GO-2026-4514 magex deps:audit",
			).
			WithOptions(
				registry.CommandOption{
					Name:        "exclude",
					Description: "Comma-separated CVE/OSV IDs to exclude (e.g., CVE-2024-38513,GO-2026-4514)",
					Default:     "",
				},
				registry.CommandOption{
					Name:        "MAGE_X_CVE_EXCLUDES",
					Description: "Environment variable with comma-separated CVE/OSV IDs to exclude",
					Default:     "",
				},
			).
			MustBuild(),
	)
}

func registerGitCommands(reg *registry.Registry) {
	g := mage.Git{}
	registerNamespaceCommands(reg, "git", "Git", getGitCommands(), gitMethodBindings(g))
}

func registerReleaseCommands(reg *registry.Registry) {
	r := mage.Release{}
	registerNamespaceCommands(reg, "release", "Release", getReleaseCommands(), releaseMethodBindings(r))
}

func registerDocsCommands(reg *registry.Registry) {
	d := mage.Docs{}
	registerNamespaceCommands(reg, "docs", "Documentation", getDocsCommands(), docsMethodBindings(d))
}

func registerToolsCommands(reg *registry.Registry) {
	t := mage.Tools{}
	registerNamespaceCommands(reg, "tools", "Tools", getToolsCommands(), toolsMethodBindings(t))
}

func registerTmuxCommands(reg *registry.Registry) {
	tmux := mage.Tmux{}
	registerNamespaceCommands(reg, "tmux", "Development", getTmuxCommands(), tmuxMethodBindings(tmux))
}

func registerGenerateCommands(reg *registry.Registry) {
	g := mage.Generate{}
	registerNamespaceCommands(reg, "generate", "Generate", getGenerateCommands(), generateMethodBindings(g))
}

func registerUpdateCommands(reg *registry.Registry) {
	u := mage.Update{}
	registerNamespaceCommands(reg, "update", "Update", getUpdateCommands(), updateMethodBindings(u))

	// Top-level `update` verb (with `upgrade` alias) matching the ecosystem
	// convention. It routes to Update.Install, which itself short-circuits to a
	// read-only check when --check/-c (or check=true) is present, so a single
	// handler serves "install by default; --check => check".
	reg.MustRegister(
		registry.NewCommand("update").
			WithDescription("Update magex to the latest release (use --check to only check)").
			WithLongDescription("Update the magex binary to the latest release.\n\n"+
				"Binary installs in a writable directory (for example ~/.local/bin) are\n"+
				"replaced in place. A `go install` build is refreshed by auto-running\n"+
				"`go install "+updateModulePathForHelp+"@latest`. Other managed installs\n"+
				"(Homebrew, system directories) print copy-pasteable guidance instead.\n\n"+
				"Flags: --check/-c (check only), --force/-f, --verbose/-v.\n"+
				"The key=value forms (check=true, force=true, verbose=true) work too.").
			WithArgsFunc(func(args ...string) error { return u.Install(args...) }).
			WithCategory("Update").
			WithAliases("upgrade").
			WithUsage("magex update [--check|-c] [--force|-f] [--verbose|-v]").
			WithExamples(
				"magex update",
				"magex update --check",
				"magex update --force",
				"magex upgrade",
			).
			MustBuild(),
	)
}

// updateModulePathForHelp is the go-installable magex package path, surfaced in
// help text for the top-level update command.
const updateModulePathForHelp = "github.com/mrz1836/mage-x/cmd/magex"

func registerModCommands(reg *registry.Registry) {
	m := mage.Mod{}
	registerNamespaceCommands(reg, "mod", "Module", getModCommands(), modMethodBindings(m))
}

func registerMetricsCommands(reg *registry.Registry) {
	m := mage.Metrics{}
	registerNamespaceCommands(reg, "metrics", "Metrics", getMetricsCommands(), metricsMethodBindings(m))
}

func registerBenchCommands(reg *registry.Registry) {
	b := mage.Bench{}
	registerNamespaceCommands(reg, "bench", "Benchmark", getBenchCommands(), benchMethodBindings(b))
}

func registerVetCommands(reg *registry.Registry) {
	v := mage.Vet{}
	registerNamespaceCommands(reg, "vet", "Vet", getVetCommands(), vetMethodBindings(v))
}

func registerConfigureCommands(reg *registry.Registry) {
	c := mage.Configure{}
	registerNamespaceCommands(reg, "configure", "Configure", getConfigureCommands(), configureMethodBindings(c))
}

func registerHelpCommands(reg *registry.Registry) {
	h := mage.Help{}
	registerNamespaceCommands(reg, "help", "Help", getHelpCommands(), helpMethodBindings(h))
}

func registerVersionCommands(reg *registry.Registry) {
	v := mage.Version{}
	registerNamespaceCommands(reg, "version", "Version Management", getVersionCommands(), versionMethodBindings(v))

	// version:check and version:update are deprecated thin aliases over the
	// go-selfupdate-backed update surface. They keep working, but the registry
	// prints a migration notice when they run.
	reg.MustRegister(
		registry.NewNamespaceCommand("version", "check").
			WithDescription("Check for a newer magex release (deprecated: use update:check)").
			WithArgsFunc(v.Check).
			WithCategory("Version Management").
			WithUsage("magex version:check").
			Deprecated(`use "magex update:check" (or "magex update --check")`).
			MustBuild(),
	)

	reg.MustRegister(
		registry.NewNamespaceCommand("version", "update").
			WithDescription("Update magex to the latest release (deprecated: use update)").
			WithArgsFunc(v.Update).
			WithCategory("Version Management").
			WithUsage("magex version:update").
			Deprecated(`use "magex update" (or "magex update:install")`).
			MustBuild(),
	)
}

func registerInstallCommands(reg *registry.Registry) {
	i := mage.Install{}
	registerNamespaceCommands(reg, "install", "Installation", getInstallCommands(), installMethodBindings(i))
}

func registerYamlCommands(reg *registry.Registry) {
	y := mage.Yaml{}
	registerNamespaceCommands(reg, "yaml", "Configuration", getYamlCommands(), yamlMethodBindings(y))
}

func registerBmadCommands(reg *registry.Registry) {
	b := mage.Bmad{}
	registerNamespaceCommands(reg, "bmad", "AI/ML", getBmadCommands(), bmadMethodBindings(b))
}

func registerAgentOSCommands(reg *registry.Registry) {
	a := mage.AgentOS{}
	registerNamespaceCommands(reg, "agentos", "AI/ML", getAgentOSCommands(), agentosMethodBindings(a))
}

func registerAWSCommands(reg *registry.Registry) {
	a := mage.AWS{}
	registerNamespaceCommands(reg, "aws", "Cloud", getAWSCommands(), awsMethodBindings(a))
}

func registerSpeckitCommands(reg *registry.Registry) {
	s := mage.Speckit{}
	registerNamespaceCommands(reg, "speckit", "Specification", getSpeckitCommands(), speckitMethodBindings(s))
}

func registerOpenapiCommands(reg *registry.Registry) {
	o := mage.Openapi{}
	registerNamespaceCommands(reg, "openapi", "OpenAPI", getOpenapiCommands(), openapiMethodBindings(o))
}

func registerPostgresCommands(reg *registry.Registry) {
	p := mage.Postgres{}
	registerNamespaceCommands(reg, "postgres", "Database", getPostgresCommands(), postgresMethodBindings(p))
}

func registerMigrationsCommands(reg *registry.Registry) {
	m := mage.Migrations{}
	registerNamespaceCommands(reg, "migrations", "Database", getMigrationsCommands(), migrationsMethodBindings(m))
}

func registerTopLevelCommands(reg *registry.Registry) {
	b := mage.Build{}
	t := mage.Test{}
	l := mage.Lint{}
	f := mage.Format{}

	// Top-level convenience commands
	// Note: Some commands need wrappers because the underlying method takes variadic args
	// but we want the top-level command to work without args too
	reg.MustRegister(
		registry.NewCommand("build").
			WithDescription("Build the application").
			WithFunc(b.Default).
			WithCategory("Common").
			MustBuild(),
	)

	reg.MustRegister(
		registry.NewCommand("test").
			WithDescription("Run tests").
			WithFunc(func() error { return t.Default() }).
			WithCategory("Common").
			MustBuild(),
	)

	reg.MustRegister(
		registry.NewCommand("lint").
			WithDescription("Run linter").
			WithFunc(l.Default).
			WithCategory("Common").
			MustBuild(),
	)

	reg.MustRegister(
		registry.NewCommand("format").
			WithDescription("Format code").
			WithFunc(f.Default).
			WithCategory("Common").
			MustBuild(),
	)

	reg.MustRegister(
		registry.NewCommand("clean").
			WithDescription("Clean build artifacts").
			WithFunc(b.Clean).
			WithCategory("Common").
			MustBuild(),
	)

	reg.MustRegister(
		registry.NewCommand("install").
			WithDescription("Install the application").
			WithFunc(b.Install).
			WithCategory("Common").
			MustBuild(),
	)

	reg.MustRegister(
		registry.NewCommand("bench").
			WithDescription("Run benchmarks").
			WithArgsFunc(func(args ...string) error { return t.Bench(args...) }).
			WithCategory("Common").
			MustBuild(),
	)
}
