<div align="center">

# 🪄&nbsp;&nbsp;MAGE-X

> **Write Once, Mage Everywhere: Zero-Boilerplate Build Tooling for Go.**

<a href="https://github.com/mrz1836/mage-x/releases"><img src="https://img.shields.io/github/release-pre/mrz1836/mage-x?include_prereleases&style=flat-square&logo=github&color=black" alt="Release"></a>
<a href="https://golang.org/"><img src="https://img.shields.io/github/go-mod/go-version/mrz1836/mage-x?style=flat-square&logo=go&color=00ADD8" alt="Go Version"></a>
<a href="https://github.com/mrz1836/mage-x/blob/master/LICENSE"><img src="https://img.shields.io/github/license/mrz1836/mage-x?style=flat-square&color=blue" alt="License"></a>

<br/>

<table align="center" border="0">
  <tr>
    <td align="right">
       <code>CI / CD</code> &nbsp;&nbsp;
    </td>
    <td align="left">
       <a href="https://github.com/mrz1836/mage-x/actions"><img src="https://img.shields.io/github/actions/workflow/status/mrz1836/mage-x/fortress.yml?branch=master&label=build&logo=github&style=flat-square" alt="Build"></a>
       <a href="https://github.com/mrz1836/mage-x/commits/master"><img src="https://img.shields.io/github/last-commit/mrz1836/mage-x?style=flat-square&logo=git&logoColor=white&label=last%20update" alt="Last Commit"></a>
    </td>
    <td align="right">
       &nbsp;&nbsp;&nbsp;&nbsp; <code>Quality</code> &nbsp;&nbsp;
    </td>
    <td align="left">
       <a href="https://app.codecov.io/gh/mrz1836/mage-x/tree/master"><img src="https://codecov.io/gh/mrz1836/mage-x/branch/master/graph/badge.svg?style=flat-square" alt="Coverage"></a>
    </td>
  </tr>

  <tr>
    <td align="right">
       <code>Security</code> &nbsp;&nbsp;
    </td>
    <td align="left">
       <a href="https://scorecard.dev/viewer/?uri=github.com/mrz1836/mage-x"><img src="https://api.scorecard.dev/projects/github.com/mrz1836/mage-x/badge?style=flat-square" alt="Scorecard"></a>
       <a href=".github/SECURITY.md"><img src="https://img.shields.io/badge/policy-active-success?style=flat-square&logo=security&logoColor=white" alt="Security"></a>
    </td>
    <td align="right">
       &nbsp;&nbsp;&nbsp;&nbsp; <code>Community</code> &nbsp;&nbsp;
    </td>
    <td align="left">
       <a href="https://github.com/mrz1836/mage-x/graphs/contributors"><img src="https://img.shields.io/github/contributors/mrz1836/mage-x?style=flat-square&color=orange" alt="Contributors"></a>
       <a href="https://github.com/sponsors/mrz"><img src="https://img.shields.io/badge/sponsor-mrz-181717.svg?logo=github&style=flat-square" alt="Sponsor"></a>
    </td>
  </tr>
</table>

</div>

<br/>
<br/>

<div align="center">

### <code>Project Navigation</code>

</div>

<table align="center">
  <tr>
    <td align="center" width="25%">
       🧩&nbsp;<a href="#-whats-inside"><code>What's&nbsp;Inside</code></a>
    </td>
    <td align="center" width="25%">
       ⚡&nbsp;<a href="#-quick-start"><code>Quick&nbsp;Start</code></a>
    </td>
    <td align="center" width="25%">
       🚀&nbsp;<a href="#-features"><code>Features</code></a>
    </td>
    <td align="center" width="25%">
       ⚙️&nbsp;<a href="#-configuration"><code>Configuration</code></a>
    </td>
  </tr>
  <tr>
    <td align="center">
       📚&nbsp;<a href="#-documentation"><code>Documentation</code></a>
    </td>
    <td align="center">
       📐&nbsp;<a href="#-spec-driven-development"><code>SDD</code></a>
    </td>
    <td align="center">
       🧪&nbsp;<a href="#-examples--tests"><code>Examples&nbsp;&&nbsp;Tests</code></a>
    </td>
    <td align="center">
       ⚡&nbsp;<a href="#-benchmarks"><code>Benchmarks</code></a>
    </td>
  </tr>
  <tr>
    <td align="center">
       🛠️&nbsp;<a href="#-code-standards"><code>Code&nbsp;Standards</code></a>
    </td>
    <td align="center">
      🤖&nbsp;<a href="#-ai-usage--assistant-guidelines"><code>AI&nbsp;Usage</code></a>
    </td>
    <td align="center">
       🤝&nbsp;<a href="#-contributing"><code>Contributing</code></a>
    </td>
    <td align="center">
       📝&nbsp;<a href="#-license"><code>License</code></a>
    </td>
  </tr>
</table>

<br/>

## 🧩 What's Inside

**MAGE-X** revolutionizes Go build tooling with TRUE zero-boilerplate. Unlike traditional Mage which requires writing wrapper functions, MAGE-X provides all commands instantly through the `magex` binary.

<br/>

- **Truly Zero-Configuration**<br/>
  _No magefile.go needed. No imports. No wrappers. Just install `magex` and all built-in and custom commands work immediately in any Go project._
  <br/><br/>
- **Drop-in Mage Replacement**<br/>
  _`magex` is a superset of `mage` with all MAGE-X commands built-in. Your existing magefiles still work, now enhanced with 190+ professional commands._
  <br/><br/>
- **Cross-Platform Excellence**<br/>
  _Full support for Linux, macOS, and Windows with multi-architecture builds, parallel execution, and CPU-aware optimization._
  <br/><br/>
- **Security-First Architecture**<br/>
  _Input validation, secure command execution, and minimal dependencies. Built for environments where security matters._
  <br/><br/>
- **Graceful Ctrl+C Cancellation**<br/>
  _A single Ctrl+C cleanly stops any command — in-flight subprocesses receive SIGINT with a 5s grace window, loops bail on the next iteration, and magex exits with code 130. Custom magefile targets handle the interrupt themselves, as under mage: magex waits up to 10s for their cleanup before killing them. A second Ctrl+C force-exits as an escape hatch. SIGTERM is honored too (exit 143) so CI runners can cancel jobs cleanly without orphan processes._
  <br/><br/>
- **Professional Release Tooling**<br/>
  _Standardized versioning commands, GitHub integration, GoDocs proxy sync, and release tooling for production deployments._
  <br/><br/>
- **Smart Documentation System**<br/>
  _Hybrid pkgsite/godoc support with auto-detection, port management, and cross-platform browser integration._
  <br/><br/>

### 🎥 Demo

<img src="examples/demo.gif" alt="MAGE-X Demo" title="MAGE-X Demo"/>

<br>

## ⚡ Quick Start

### Which Path Should I Take?

MAGE-X automatically detects your project structure and **just works**:

| Your Project Structure              | What MAGE-X Does                  |
|-------------------------------------|-----------------------------------|
| **Single Binary** `main.go` in root | Builds to `bin/projectname`       |
| **Multi-Binary** `cmd/*/main.go`    | Auto-detects & builds first found |
| **Library** No main package         | Verifies compilation with `./...` |

> 📖 See the [Complete Quick Start Guide](docs/QUICK_START.md) for project-specific examples and troubleshooting.

<br>

### Zero Boilerplate Installation

MAGE-X ships as the `magex` binary (short alias `mgx`). Two install routes are supported, and **both self-update cleanly**:

**a) `go install`** (needs the Go toolchain):

```bash
go install github.com/mrz1836/mage-x/cmd/magex@latest
```

The binary reports its module version, and `magex update` refreshes it by re-running `go install …@latest`.

**b) Prebuilt binary** (no Go toolchain required):

Grab the archive for your platform from the [latest release](https://github.com/mrz1836/mage-x/releases/latest) and drop `magex` into a user-writable directory on your `PATH`. `~/.local/bin` is ideal — a writable location lets `magex update` replace the binary **in place**.

```bash
mkdir -p ~/.local/bin
tar -xzf mage-x_*_"$(uname -s | tr '[:upper:]' '[:lower:]')"_*.tar.gz -C ~/.local/bin magex
```

Then use it in ANY Go project (no setup!):

```bash
# Use either 'magex' or its shorter alias 'mgx'
magex build         # Automatically detects & builds your project
magex test          # Run your tests
magex bench         # Run your benchmarks
magex lint:fix      # Fix any linting issues
magex format:fix    # Format your code

# That's it! No magefile.go needed! 🚀
```

### Keeping magex up to date

```bash
magex update            # Update to the latest release
magex update --check    # Only check for a newer version (alias: -c)
magex update --force    # Reinstall even if already current (alias: -f)
magex update --verbose  # Narrate each step             (alias: -v)
```

`magex update` "just works" for both install methods:

- A **prebuilt binary** in a writable directory (like `~/.local/bin`) is replaced **in place**.
- A **`go install` build** (in `~/go/bin`) is refreshed by auto-running `go install github.com/mrz1836/mage-x/cmd/magex@latest`.
- Any other managed install (Homebrew, a root-owned system dir, or a missing `go`) prints a clear, copy-pasteable command instead of guessing.

MAGE-X also runs a **passive background check** and prints a one-line banner when a newer release exists. Set `MAGE_X_GITHUB_TOKEN` to lift the GitHub rate limit, or `MAGEX_NO_UPDATE_CHECK=1` to silence the check (the legacy `MAGEX_DISABLE_UPDATE_CHECK`, the shared `NO_UPDATE_CHECK`, and `CI` are honored too). The older `magex update:check` / `magex update:install` forms still work.

<br>

### Quick Project Check
```bash
# See what MAGE-X detects in your project:
magex build --dry-run  # Shows what will be built without building

# or use the shorter alias:
mgx build --dry-run    # Same command, shorter to type
```

<br>

### Full Command List

```bash
magex help          # List all commands & get help
magex -n            # Commands by namespace
magex -search test  # Find specific commands
# Remember: you can use 'magex' or 'mgx' interchangeably
```

<br>

### _Optional:_ Add Custom Commands

Only create a `magefile.go` if you need project-specific commands:

```go
//go:build mage
package main

// Your custom command (works alongside all MAGE-X commands!)
func Deploy() error {
    // Custom deployment logic
    return nil
}
```

Now you have both:
```bash
magex build    # Built-in MAGE-X command
magex deploy   # Your custom command
```

### Hybrid Execution Model

MAGE-X uses a smart hybrid approach that provides the best of both worlds:

- **Built-in commands** execute directly for speed and consistency (`magex build`, `magex test`, etc.)
- **Custom commands** in your magefile.go are automatically discovered and delegated to `mage`
- **Repo targets win** - a magefile target with the same name as a built-in command runs in its place
- **Unified interface** - one standardized CLI for all tools

This means:
- `magex build` (or `mgx build`) behaves consistently across all projects that don't define their own `build` target
- Your custom commands work seamlessly without any setup
- No plugin compilation or platform-specific issues
- Zero configuration required

#### Command Precedence

When your magefile (`magefile.go` or `magefiles/`) defines a target whose name matches a built-in command, `magex` runs your target instead of the built-in. Names are matched the way `magex` normalizes commands, across all spellings of a command, so `Deps.Update` overrides `magex deps:update`, `Build.Default` overrides both `magex build:default` and its alias `magex build`, and a top-level `Generate` overrides `magex generate`. Only targets in files `mage` itself would build count, and those must declare `package main`: with another package (such as `package magefiles`), mage can't run the targets, so the built-ins run and `magex -l` says the custom targets can't run. `magex` prints one warning line on stderr, so piped stdout is unaffected:

```text
⚠️  magex: repo target "deps:update" overrides the built-in command (set MAGE_X_PREFER_BUILTINS=true to run the built-in)
```

- Set `MAGE_X_PREFER_BUILTINS=true` (also `1`, `yes`, `on`) to run the built-in commands first, as before. Env files override the shell, so set it in `.github/env/90-project.env` (the whole repo, CI included) or `.github/env/99-local.env` (just you; skipped in CI); a one-off `MAGE_X_PREFER_BUILTINS=true magex <command>` works only when no env file sets it
- Overriding targets run through `mage`, so the `mage` binary must be on `PATH` (`go install github.com/magefile/mage@latest`); without it, `magex` fails with an error rather than silently running the built-in
- `magex -l`, `magex -n`, and `magex -h <command>` note which built-in commands your repo overrides
- A repo target can wrap the built-in it overrides by calling `magex` with the same command, such as `sh.RunV("magex", "build:dev")` at the end of a `Build.Dev` target: magex marks the running target in `MAGEX_REPO_TARGET_ACTIVE`, so that call runs the built-in once instead of the target again ([details](docs/MAGEX_BINARY.md#wrapping-the-built-in))

> **Behavior change (v1.32.0):** earlier versions always ran the built-in command and only delegated names `magex` did not know. A built-in's aliases count too: a top-level `Install`, `Clean`, or `Tidy` target also runs for `magex build:install`, `magex build:clean`, or `magex deps:tidy`. See [Overriding a Built-in Command](docs/MAGEX_BINARY.md#overriding-a-built-in-command) for details.

<br>

## 🚀 Features

### Core Excellence
- **Command Execution**: Secure, interface-based command execution with validation
- **Native Logging**: Colored output, progress indicators, and structured logging
- **Complete Build Toolchain**: All essential build, test, lint, and release tasks
- **Version Management**: Automatic version detection and update infrastructure with sub-module support for multi-module repositories

### Developer Experience
- **Release Tooling**: Multi-platform asset building with GitHub integration
- **Configuration Management**: Flexible mage.yaml with smart defaults
- **Command Discovery**: Comprehensive CLI with intuitive command structure
- **Help System**: Built-in documentation and usage examples
- **Graceful Cancellation**: Ctrl+C stops every command cleanly (exit 130), and custom magefile targets get to finish their own cleanup; second press force-exits; CI-friendly SIGTERM handling (exit 143)

### Production Features
- **Security Scanning**: Vulnerability detection with govulncheck integration
- **Configuration Management**: Centralized project configuration and validation
- **Extensible Architecture**: Plugin-ready foundation for custom production needs

<br/>

## ⚙️ Configuration

MAGE-X works without any configuration, but you can customize behavior with `.mage.yaml` or environment variables.

<details>
<summary>📋 <strong>Configuration File (.mage.yaml)</strong></summary>

Create `.mage.yaml` in your project root for custom settings:

```yaml
project:
  name: my-project
  binary: myapp
  version: v1.0.0
  module: github.com/user/my-project

build:
  output: bin
  trimpath: true
  platforms:
    - linux/amd64
    - darwin/amd64
    - darwin/arm64
    - windows/amd64
  tags:
    - prod
  ldflags:
    - -s -w
    - -X main.version={{.Version}}
    - -X main.commit={{.Commit}}

test:
  parallel: true
  timeout: 10m
  race: false
  cover: true
  covermode: atomic

lint:
  golangci_version: v2.3.1
  timeout: 5m

tools:
  golangci_lint: v2.3.1
  fumpt: latest
  govulncheck: latest

release:
  github:
    owner: mrz
    repo: my-project
  platforms:
    - linux/amd64
    - darwin/amd64
    - darwin/arm64
    - windows/amd64
```

</details>

<details>
<summary>🌍 <strong>Environment Variable Overrides</strong></summary>

Override any configuration with environment variables:

```bash
# Build configuration
export MAGE_X_BINARY_NAME=myapp
export MAGE_X_BUILD_TAGS=prod,feature1
export GOOS=linux
export GOARCH=amd64

# Test configuration
export MAGE_X_VERBOSE=true
export MAGE_X_TEST_RACE=true
export MAGE_X_TEST_TIMEOUT=15m

# Linting configuration
export MAGE_X_LINT_VERBOSE=true   # Enable verbose linting output
export MAGE_X_LINT_TIMEOUT=10m

# Tool configuration
export MAGE_X_PARALLEL=8

# Benchmark timing with parameters
magex bench time=50ms         # Quick benchmarks
magex bench time=10s          # Full benchmarks
magex bench:cpu time=30s      # CPU profiling
magex bench:save time=5s output=results.txt
magex bench time=2s count=5   # With custom count parameter

# Version management examples with new parameter format
magex version:bump bump=patch              # Bump patch version
magex version:bump bump=minor push         # Bump minor and push
magex version:bump bump=patch branch=master push  # Switch to master, bump, and push
magex git:tag version=1.2.3                # Create git tag
magex git:commit message="fix: bug fix"    # Commit with message
```

</details>

<br/>

## 📚 Documentation

For comprehensive documentation, visit the [docs](docs) directory:

- **[Getting Started](docs/README.md)** - Complete documentation index
- **[Namespace Interface Architecture](docs/NAMESPACE_INTERFACES.md)** - Modern interface-based namespace system
- **[API Reference](docs/API_REFERENCE.md)** - Complete interface and API documentation
- **[Quick Start](docs/QUICK_START.md)** - Get up and running in minutes
- **[Configuration Reference](docs/CONFIGURATION.md)** - Complete configuration guide

<br>

### Available Commands

MAGE-X provides 190+ commands organized by functionality. All commands work instantly through the `magex` CLI.

<details>
<summary>🎯 <strong>Essential Commands</strong></summary>

**Quick Discovery:**
```bash
magex help:default       # Beautiful command listing with categories and emojis
magex -l                 # Plain list of all available targets
magex -search test       # Find specific commands
```

**Most Used Commands:**
```bash
magex                    # Run default build
magex build              # Build for current platform
magex test               # Run complete test suite
magex bench              # Run benchmarks
magex lint:fix           # Auto-fix linting issues
magex format:fix		 # Format code automatically
magex version:bump 	     # Bump version (patch, minor, major)
```

</details>

<details>
<summary>🏗️ <strong>Code Generation</strong></summary>

```bash
magex generate            # Run go generate ./... in every Go module (same as generate:default and generate:all)
magex generate:check      # Regenerate on a clean tree and fail if any file changed, was added, or was deleted
magex generate:clean      # Remove generated files

# CI drift check with a different generation command (run without a shell)
MAGE_X_GENERATE_COMMAND="go generate ./..." magex generate:check
```

`generate:check` needs a clean working tree. On drift it writes an error annotation per
file, prints `git diff --stat` and the diff (first 200 lines by default), adds the file
list and the diff to the GitHub Actions step summary, and leaves the regenerated files in
place, ready to commit.
See [Code Generation Variables](docs/CONFIGURATION.md#code-generation-variables) for its
settings and for pinning generator tools.

</details>

<details>
<summary>📦 <strong>Dependencies & Modules</strong></summary>

```bash
# Dependency Management (parameters take no dashes: dry-run, not --dry-run)
magex deps:update         # Update dependencies (safe - no major version bumps)
magex deps:update allow-major  # Update including major versions (v1→v2, etc)
magex deps:update dry-run      # Preview updates without changing go.mod or go.sum
magex deps:tidy           # Clean up go.mod and go.sum
magex deps:download       # Download all dependencies
magex deps:outdated       # Show outdated dependencies
magex deps:audit          # Audit dependencies for vulnerabilities
magex deps:audit exclude=CVE-2024-38513,CVE-2023-45142  # Exclude specific CVEs from audit

# Multi-Module Update (for monorepos with multiple go.mod files)
magex deps:update all-modules                    # Update all modules in workspace
magex deps:update all-modules dry-run            # Preview each module's updates without changing files
magex deps:update all-modules fail-fast          # Stop on first module error
magex deps:update all-modules verbose            # Show detailed update info
magex deps:update all-modules allow-major stable-only verbose fail-fast  # All options

# Module Management
magex mod:update          # Update go.mod file
magex mod:tidy            # Tidy the go.mod file
magex mod:verify          # Verify module checksums
magex mod:download        # Download modules
magex mod:graph           # Visualize dependency graph as tree with relationships
magex mod:why             # Show why specific modules are needed

# Dependency Graph Examples
magex mod:graph                                  # Default tree view with versions
magex mod:graph depth=3                          # Limit depth to 3 levels
magex mod:graph show_versions=false              # Hide version numbers
magex mod:graph format=json                      # JSON output format
magex mod:graph format=dot                       # DOT format for graphviz
magex mod:graph format=mermaid                   # Mermaid diagram format
magex mod:graph filter=github.com depth=2        # Filter + depth combined
magex mod:graph show_versions=false format=tree  # Clean tree view

# Module Dependency Analysis Examples
magex mod:why github.com/stretchr/testify        # Show why testify is needed
magex mod:why github.com/pkg/errors golang.org/x/sync  # Analyze multiple modules
```

</details>

<details>
<summary>📦 <strong>Build & Compilation</strong></summary>

```bash
magex build:default       # Build for current platform
magex build:all           # Build for all configured platforms
magex build:clean         # Clean build artifacts
magex build:generate      # Generate code before building
magex build:linux         # Build for Linux amd64
magex build:darwin        # Build for macOS (amd64 and arm64)
magex build:windows       # Build for Windows amd64
magex build:install       # Install binary to $GOPATH/bin
magex build:dev           # Build and install development version (forced 'dev' version)
magex build:prebuild      # Pre-build all packages to warm cache
magex build:prebuild parallel=2  # Pre-build with 2 parallel processes
magex build:prebuild p=4         # Pre-build with 4 parallel processes (short form)

# Memory-efficient prebuild strategies (great for CI/CD environments)
magex build:prebuild strategy=incremental batch=10  # Build in batches of 10 packages
magex build:prebuild strategy=mains-first           # Build main packages first, then dependencies
magex build:prebuild strategy=smart                 # Auto-select best strategy based on available memory
magex build:prebuild strategy=full p=8              # Traditional full build with 8 parallel jobs

# Advanced prebuild options
magex build:prebuild strategy=incremental batch=5 delay=100   # 100ms delay between batches
magex build:prebuild strategy=mains-first mains-only=true     # Only build main packages
magex build:prebuild exclude=test verbose=true                # Exclude test packages, verbose output

# Raise the per-invocation build timeout for large cold-cache builds (default 5m).
# Each batch is one `go build`; low parallelism (p=1) on a big module can exceed the default.
MAGE_X_BUILD_TIMEOUT=15m magex build:prebuild strategy=incremental p=1
```

</details>

<details>
<summary>🧪 <strong>Testing & Quality</strong></summary>

```bash
magex test                     # Run complete test suite with linting
magex test:unit                # Run unit tests only
magex test:short               # Run short tests (excludes integration tests)
magex test:race                # Run tests with race detector
magex test:cover               # Run tests with coverage analysis
magex test:coverrace           # Run tests with both coverage and race detector
magex test:bench               # Run benchmark tests
magex bench                    # Run benchmarks with default timing
magex bench time=50ms          # Run quick benchmarks (50ms duration)
magex bench time=10s count=3   # Run benchmarks with custom time and count
magex test:fuzz                # Run fuzz tests (default: 10s)
magex test:fuzz time=30s       # Run fuzz tests with custom duration
magex test:fuzzShort time=1s   # Run short fuzz tests with custom duration
magex test:integration         # Run integration tests

# JSON Output Support for Test Commands
magex test -json               # Run tests with JSON output for tooling
magex test:unit -json          # Unit tests with JSON output
magex test:race -json          # Race detection with JSON output
magex test:cover -json         # Coverage tests with JSON output
magex test:coverrace -json     # Coverage + race with JSON output
magex test:short -json         # Short tests with JSON output

# Advanced Test Options (all commands support these flags)
magex test -v                  # Verbose output
magex test:cover -count=3      # Run tests 3 times
magex test -failfast           # Stop at first failure
magex test -shuffle=on         # Randomize test execution
magex test -parallel=4         # Set parallel test execution

# Code Quality & Linting
magex format:fix               # Run code formatting
magex lint                     # Run essential linters
magex lint verbose=true        # Run linters with verbose output
magex lint:fix                 # Auto-fix linting issues + apply formatting
magex lint:issues              # Scan for TODOs, FIXMEs, nolint directives, and test skips
magex lint:verbose             # Alternative: dedicated verbose linting command
magex lint:version 		       # Show golangci-lint version
magex test:vet                 # Run go vet static analysis
magex tools:verify             # Show tool version information
```

</details>

<details>
<summary>🤖 <strong>CI Test Output Mode</strong></summary>

MAGE-X automatically detects CI environments and produces structured test output with precise file:line locations for failures. This eliminates complex bash/jq parsing in CI workflows.

**Automatic Detection** (Zero Configuration):
```bash
# In GitHub Actions (or any CI with CI=true) - works automatically!
magex test:unit    # Produces GitHub annotations + JSONL output

# Locally - unchanged behavior
magex test:unit    # Standard terminal output
```

**Explicit CI Mode**:
```bash
magex test:unit ci          # Force CI mode locally (preview CI output)
magex test:unit ci=false    # Disable CI mode in CI environment
```

**All test commands support CI mode**:
- `magex test:unit ci`
- `magex test:race ci`
- `magex test:cover ci`
- `magex test:fuzz ci`

**Output in CI**:
- **GitHub Annotations**: Clickable file:line links in PR sidebar
- **Step Summary**: Markdown table in `$GITHUB_STEP_SUMMARY`
- **Structured Output**: `.mage-x/ci-results.jsonl` for automation

**Configuration** (optional in `.mage.yaml`):
```yaml
test:
  ci_mode:
    enabled: auto          # auto (default), on, or off
    format: github         # auto, github, or json
    context_lines: 20      # Lines of code context around failures
    output_path: ".mage-x/ci-results.jsonl"
```

**Environment Variables**:
```bash
export MAGE_X_CI_MODE=auto      # auto/on/off
export MAGE_X_CI_FORMAT=github  # github/json/auto
export MAGE_X_CI_CONTEXT=20     # Context lines (0-100)
```

</details>

<details>
<summary>🐘 <strong>PostgreSQL Test Databases</strong></summary>

Run tests against a disposable PostgreSQL database in Docker, the same way locally and in CI. Requires Docker; the PostgreSQL client tools are optional.

```bash
magex postgres:test                       # Start PostgreSQL, run `magex test` with DATABASE_URL set, then remove it
magex postgres:test target=test:race      # Use another test target; other arguments go to the target
magex postgres:test keep=true             # Leave the container running afterwards
eval "$(magex postgres:up)"               # Start (or reuse) the container and set DATABASE_URL in this shell
magex postgres:down                       # Remove the container
magex postgres:setup                      # Prepare a server that is already running (e.g. a CI service container)
```

**Local workflow:** `magex postgres:test` is the one-step version; it exits with status 1 when
the tests fail, and it removes only a container it started (one you started with
`postgres:up` stays). For a longer session, run `eval "$(magex postgres:up)"`, then your tests
as often as you like, then `magex postgres:down`. `postgres:up` reuses a running container with
the same settings, recreates one whose settings changed, and prints only the
`export DATABASE_URL='...'` line on stdout (progress goes to stderr). That line is for POSIX
shells; don't add `-v`, which prints a banner on stdout, and on Windows use `postgres:test`.
Each repository gets its own container, `magex-pg-<hash of its path>`. Runs that start or
remove it take turns through a lock file, so a second `postgres:up` waits for the first to
finish its setup and then reuses the container. Two `postgres:test` runs in one checkout share
that container, and the one that created it removes it when its tests finish: pass
`keep=true` to such runs, or use separate checkouts.

**Env files:** magex loads `.env` and `.github/env/*.env` at startup, and those values replace
the environment. If one of them sets `DATABASE_URL`, `postgres:up` and `postgres:setup` warn,
because a later `magex test` would see that value; `postgres:test` is not affected. To keep a
variable from being replaced, list it in `MAGE_X_ENV_PRESERVE`, e.g.
`MAGE_X_ENV_PRESERVE=DATABASE_URL magex test`.

**Safety:** the container publishes its port on `127.0.0.1` only and keeps its data on tmpfs
mounts, so nothing persists. The default user, password, and database are all `test`: a
fixed test credential, not a secret. The default image is pinned by digest
(`postgres:18.7@sha256:…`); magex warns when `MAGE_X_POSTGRES_IMAGE` has no digest.

**Extensions and seed SQL:**
```bash
export MAGE_X_POSTGRES_EXTENSIONS="pgcrypto,uuid-ossp"   # CREATE EXTENSION IF NOT EXISTS, in order
export MAGE_X_POSTGRES_INIT_SQL="db/schema.sql,db/seed.sql" # Run in order on a new container
export MAGE_X_POSTGRES_URL_ENV="DATABASE_URL"             # Variable your tests read
```

Init SQL files are psql scripts, trusted like the rest of the repository's code: psql
meta-commands such as `\!` run programs wherever psql runs.

**GitHub Actions:** run PostgreSQL as a service container and let `postgres:setup` wait for it,
create the extensions, run the init SQL inside it with `docker exec`, and export the URL to
later steps through `GITHUB_ENV`:
```yaml
services:
  postgres:
    image: postgres:18.7@sha256:64c8b0d31e4ab6ea665e8426ea406a94bf52de3c05b3a4a8bf713704eefa9328
    env: { POSTGRES_DB: test, POSTGRES_USER: test, POSTGRES_PASSWORD: test }
    ports: ["5432:5432"]
steps:
  - run: magex postgres:setup
    env:
      MAGE_X_POSTGRES_CONTAINER: ${{ job.services.postgres.id }}
  - run: magex test   # DATABASE_URL is set
```

All settings and their defaults are listed in [Configuration](docs/CONFIGURATION.md#postgresql-variables).

</details>

<details>
<summary>🗄️ <strong>Database Migrations</strong></summary>

Check SQL migrations the same way locally and in CI: lint them with [squawk](https://squawkhq.com), and apply them to scratch PostgreSQL databases.

```bash
magex migrations:lint                     # Lint migrations added or modified since the base branch
magex migrations:lint all=true            # Lint every migration file
magex migrations:apply                    # Apply to an empty database and as an upgrade from the last release, then compare schemas
magex migrations:apply fresh-only=true    # Skip the upgrade check
magex migrations:apply base=v1.4.0        # Start the upgrade check from a specific ref
```

**Lint:** `migrations:lint` expands `MAGE_X_MIGRATION_PATHS` (default `db/migrations/**/*.sql`),
picks the files added or modified since the comparison base (every file when there is no
base, or with `all=true`), prints them, and runs a sha256-pinned `squawk` that magex downloads
on first use. Each violation is printed as `file:line:col` with its `squawk/<rule>` title,
becomes an error annotation in GitHub Actions, and is listed in the job summary. Rules come
from your `.squawk.toml`; the PostgreSQL version comes from `MAGE_X_SQUAWK_PG_VERSION`, else
`pg_version` in `.squawk.toml`, else the tag of a `postgres` image in `MAGE_X_POSTGRES_IMAGE`.

**Apply:** `migrations:apply` needs `MAGE_X_MIGRATE_COMMAND`, the command that applies every
pending migration to the database in `DATABASE_URL`:
```bash
export MAGE_X_MIGRATE_COMMAND="go run ./cmd/migrate up"
# or a CLI that takes the URL as an argument; ${DATABASE_URL} is expanded without a shell:
# export MAGE_X_MIGRATE_COMMAND='migrate -path db/migrations -database ${DATABASE_URL} up'
magex postgres:up && magex migrations:apply
```
It recreates `magex_migrate_fresh` and runs the command once (fresh), then recreates
`magex_migrate_upgrade`, runs the command from a temporary worktree of the latest `vX.Y.Z`
tag below `HEAD`, and runs it again at `HEAD` (upgrade); each run must create tables in
its database. Finally it compares the two schemas with `pg_dump` (schema comparison),
leaving out the migration tools' bookkeeping tables. The upgrade catches new migrations
that only work on an empty database; the schema comparison catches edits to migrations
that were already released, which migration tools skip on an existing database. Both
databases are dropped afterwards, even when a phase fails or the run is interrupted.

All settings, and how to write a migrate command, are in [Configuration](docs/CONFIGURATION.md#migration-variables).

</details>

<details>
<summary>✅ <strong>Code Validation & Formatting</strong></summary>

```bash
# Code Validation
magex vet:default         # Run go vet
magex vet:all             # Run go vet with all checks
magex vet:parallel        # Run go vet in parallel
magex vet:shadow          # Check for variable shadowing
magex vet:strict          # Run strict vet checks

# Code Formatting
magex format:default      # Default formatting (gofmt)
magex format:all          # Format all supported file types
magex format:gofmt        # Run gofmt
magex format:fumpt        # Run gofumpt (stricter formatting)
magex format:imports      # Format imports
magex format:go           # Format Go files
magex format:yaml         # Format YAML files
magex format:json         # Format JSON files
magex format:fix          # Fix formatting issues automatically
magex format:check        # Check if files are properly formatted
```

</details>

<details>
<summary>🧩 <strong>OpenAPI Checks</strong></summary>

```bash
magex openapi:breaking                        # Fail on breaking API changes since the base, unless an allow rule covers them
magex openapi:breaking base=origin/main       # Compare against a specific ref
magex openapi:breaking spec=api/openapi.yaml  # Check one spec, including uncommitted edits
magex openapi:changelog                       # API changelog (job summary in GitHub Actions, stdout locally)
magex openapi:lint                            # Lint specs with vacuum; fails on errors by default
MAGE_X_OPENAPI_BASE=last-tag magex openapi:breaking  # Compare against the latest vX.Y.Z tag
```

Specs are found with `MAGE_X_OPENAPI_SPECS` (default `api/**/*.yaml,api/**/*.yml,api/**/*.json`),
and oasdiff and vacuum are installed at pinned versions on first use. Breaking changes are
allowed for pre-v1 specs, `info.version` major bumps, new `/vN` path versions, and entries in
`.oasdiff-ignore`. See [OpenAPI Checks](docs/CONFIGURATION.md#openapi-checks) for every setting
and the allow rules.

</details>

<details>
<summary>📊 <strong>Analysis & Metrics</strong></summary>

```bash
# Lines of Code Analysis (Multi-language support)
magex metrics:loc              # Analyze Go lines of code (default)
magex metrics:loc lang=go      # Explicitly analyze Go files
magex metrics:loc lang=js      # Analyze JavaScript/TypeScript files (.js, .ts, .jsx, .tsx)
magex metrics:loc lang=yaml    # Analyze YAML files (.yaml, .yml)
magex metrics:loc lang=js json # JS metrics with JSON output

# Other Metrics
magex metrics:mage        # Analyze magefiles and targets
magex metrics:coverage    # Generate coverage reports
magex metrics:complexity  # Analyze code complexity

# Performance & Benchmarking
magex bench               # Default benchmark operations
magex bench time=50ms     # Quick benchmarks (50ms runs)
magex bench time=10s      # Comprehensive benchmarks (10s runs)
magex bench count=3       # Run benchmarks 3 times
magex bench:profile       # Profile application performance
magex bench:compare       # Compare benchmark results
magex bench:regression    # Check for performance regressions
magex bench:cpu time=30s  # CPU usage benchmarks with custom duration
magex bench:mem time=2s   # Memory usage benchmarks
```

</details>

<details>
<summary>📚 <strong>Documentation</strong></summary>

```bash
magex docs               # Generate and serve documentation (generate + serve in one command)
magex docs:generate      # Generate Go package documentation from source code
magex docs:serve         # Serve documentation locally with hybrid pkgsite/godoc support
magex docs:build         # Build enhanced static documentation files with metadata
magex docs:check         # Validate documentation completeness and quality
magex docs:update        # Update GoDocs proxy (trigger pkg.go.dev sync)
magex docs:godocs        # Update GoDocs proxy (alias for docs:update)
```

</details>

<details>
<summary>🔀 <strong>Git & Version Control</strong></summary>

```bash
# Git Operations
magex git:status                                # Show git repository status
magex git:commit message="fix: commit message"  # Commit changes with message parameter
magex git:tag version=1.2.3                     # Create and push a new tag with version parameter
magex git:tagremove version=1.2.3               # Remove a tag
magex git:tagupdate version=1.2.3               # Force update a tag

# Version Management
magex version:show         # Display current version information
magex version:modules      # List all discovered sub-modules (for multi-module repos)
magex version:check        # Check version information and compare with latest
magex version:update       # Update to latest version
magex version:bump         # Bump version (patch, minor, major)
magex version:changelog    # Generate changelog from git history
magex version:tag          # Create version tag
magex version:compare      # Compare two versions
magex version:validate     # Validate version format

# Version Bump Examples (now using parameters)
magex version:bump                          # Bump patch version (default)
magex version:bump bump=minor               # Bump minor version
magex version:bump bump=major major-confirm # Bump major version with confirmation
magex version:bump bump=minor push          # Bump minor and push to remote

# Branch Parameter Examples (recommended for virtual branch workflows)
magex version:bump bump=patch branch=master push    # Switch to master, bump patch, and push
magex version:bump bump=minor branch=main           # Switch to main branch before bumping
magex version:bump bump=major branch=master major-confirm push  # Major bump on master with push

# Dry-run mode (preview changes without making them)
magex version:bump dry-run                 # Preview patch bump
magex version:bump bump=minor dry-run      # Preview minor bump
magex version:bump bump=major major-confirm push dry-run  # Preview major bump with push
magex version:bump bump=patch branch=master dry-run      # Preview branch switch and bump

# Pin the version (tag nothing unless the bump creates exactly the version you chose)
magex version:bump bump=patch branch=master push expect=v1.4.3                # Fails if the next patch isn't v1.4.3
magex version:bump bump=major branch=master major-confirm push expect=v2.0.0  # A confirmed v2.0.0 can't become v3.0.0
magex version:bump bump=minor dry-run expect=1.5.0                            # Preview: a mismatch is only a warning
# - expect takes vX.Y.Z or X.Y.Z; anything else (or an empty expect=) fails before any git command runs
# - It is checked after branch= fetches tags and pulls, right before the tag is created, so a version
#   tagged by someone else meanwhile stops the bump with a non-zero exit, naming both versions:
#   expected v1.4.3, but the next patch is v1.4.4: another version was tagged meanwhile; nothing was tagged
# - dry-run doesn't fetch: it checks expect against the tags the clone already has, warns on a mismatch,
#   and still exits zero
# - expect pins the root version, so it can't be combined with module=

# Update the branch fast-forward only (never tag commits origin's branch doesn't have)
magex version:bump bump=patch branch=master push ff-only  # Fails, tagging nothing, if master has unpushed commits
# - Without ff-only, branch= runs git fetch --tags --force origin, then git pull --rebase origin: local commits
#   origin doesn't have are rebased onto origin's branch, and that rebased commit is what gets tagged and pushed
# - ff-only fetches the branch into origin/<branch> and compares with it, so it also works when the branch
#   tracks no upstream: behind, it fast-forwards; level, it changes nothing; with commits origin doesn't have
#   (ahead or diverged), it stops before tagging with a non-zero exit, naming how many and how to resolve it:
#   ff-only: branch 'master' has 2 commits that origin/master doesn't have, so it can't be fast-forwarded; nothing was tagged
#   to release them, push them first (git push origin master); to drop them, reset the branch to origin in a
#   terminal (git checkout master && git reset --hard origin/master)
# - When it stops, the branch's commits are left as they were, and you end on the branch you started on
#   (with json, the JSON line reports tag "", pushed false, and this error)
# - ff-only needs branch=, and can't be combined with module=<name> or module=all, which don't switch branches;
#   dry-run only says what it would do

# Sub-module Versioning (for multi-module repositories like spv-wallet)
magex version:modules                           # List all discovered sub-modules
magex version:bump module=models bump=patch     # Bump specific sub-module
magex version:bump module=all bump=minor        # Bump all sub-modules together
magex version:bump module=* bump=patch push     # Bump root + all sub-modules
magex version:bump module=models dry-run        # Preview sub-module bump

# Important Notes:
# - Uncommitted changes will block version bump operation (safety check)
# - With push, the bump fails (non-zero exit) unless the new tag reaches origin:
#   a missing or unreachable origin, or a refused push, leaves the tag only in the
#   local repository, and the error says how to push it (git push origin <tag>)
#   or delete it (git tag -d <tag>)
# - When using branch parameter, you will ALWAYS return to your original branch after completion
# - Branch switch-back happens even if tag creation or push fails (guaranteed cleanup)
# - If network issues occur during pull, operation stops but still switches back to original branch
```

**Machine-readable outcome** (`json` or `json=true`): `magex version:bump bump=patch branch=master push json` prints its usual output and then, as the last line of stdout, one JSON object describing what happened, on success and on failure. The exit status is unchanged. When stdout and stderr are merged into one stream, it is the last line that starts with `{`:

```json
{"from":"v1.4.2","to":"v1.4.3","bump":"patch","expect":"","dryRun":false,"tag":"v1.4.3","commit":"<full SHA>","pushed":true,"startBranch":"feature-x","branch":"feature-x","warnings":[],"error":""}
```

| Field         | Value                                                                                  |
|---------------|----------------------------------------------------------------------------------------|
| `from`, `to`  | The version bumped from and to, as `vX.Y.Z`, or `""` if the run stopped before that    |
| `bump`        | `patch`, `minor`, or `major`                                                           |
| `expect`      | The version `expect=` pinned, as `vX.Y.Z`, or `""` when not given                      |
| `dryRun`      | Whether this was a dry-run, which tags nothing                                         |
| `tag`         | The tag created, or `""`                                                               |
| `commit`      | The full SHA of the commit the tag points at, or `""`                                  |
| `pushed`      | `true` only if origin has the tag at that commit                                       |
| `startBranch` | The branch the clone was on, or `""` when HEAD was detached                            |
| `branch`      | The branch the clone ended on; when it isn't `startBranch`, `warnings` says so         |
| `warnings`    | The warnings printed, as plain text without colors or emoji (always a list)            |
| `error`       | The error the run failed with, or `""`                                                 |

A run that fails partway fills in what it reached: a tag created whose push was refused, or never made because origin was missing or unreachable, has `tag` and `commit` set, `pushed` false, and `error` set; an `expect` mismatch tags nothing, so `tag` is `""` and `error` names both versions. `json` can't be combined with `module`.

</details>

<details>
<summary>🚀 <strong>Release Management</strong></summary>

```bash
# Core Release Operations
magex release              # Create a new release from the latest tag
magex release godocs       # Create a release and update GoDocs proxy
magex release:default      # Create a new release from the latest tag
magex release:test         # Dry-run release without publishing
magex release:snapshot     # Build release artifacts without git tag
magex release:localinstall # Build from latest tag and install locally

# Release Setup & Validation
magex release:init         # Initialize .goreleaser.yml configuration
magex release:check        # Validate .goreleaser.yml configuration
magex release:validate     # Comprehensive release readiness validation
magex release:changelog    # Generate changelog from git history
magex release:clean        # Clean release artifacts and build cache
```

</details>

<details>
<summary>☁️ <strong>AWS Credential Management</strong></summary>

Manage AWS credentials with MFA authentication. Requires AWS CLI to be installed.

```bash
# Smart login - detects if setup is needed, then performs MFA refresh
magex aws:login                    # Login with default profile
magex aws:login profile=production # Login with specific profile

# Interactive setup - configure credentials and MFA device
magex aws:setup                    # Setup default profile
magex aws:setup profile=staging    # Setup specific profile

# MFA refresh - get temporary session credentials
magex aws:refresh                  # Refresh default profile
magex aws:refresh profile=prod     # Refresh specific profile
magex aws:refresh duration=28800   # Custom session duration (8 hours)

# Status - view credential status
magex aws:status                   # Show all profiles
magex aws:status profile=dev       # Show specific profile
```

**Prerequisites:**
- AWS CLI must be installed and accessible in your PATH
  - **macOS:** `brew install awscli`
  - **Linux (Ubuntu/Debian):** `sudo apt-get install awscli`
  - **Linux (RHEL/CentOS):** `sudo yum install aws-cli`
  - **Windows:** [Download MSI installer](https://awscli.amazonaws.com/AWSCLIV2.msi)
  - **Official guide:** [AWS CLI Installation](https://docs.aws.amazon.com/cli/latest/userguide/getting-started-install.html)
- IAM user with MFA device configured

**Workflow:**
1. Run `magex aws:setup` to configure your Access Key, Secret Key, and MFA device ARN
2. Run `magex aws:login` daily to refresh your session credentials with MFA

**Profiles:** `aws:setup profile=<name>` stores your long-term keys in `<name>-base`, and `aws:refresh` writes MFA session credentials to `<name>`, the profile to use with the AWS CLI, Terraform, Pulumi, and the SDKs. The session profile points at its base with `magex_base_profile` in `~/.aws/config`, a key AWS tools ignore. Older versions wrote `source_profile` instead, which the AWS SDK for Go rejects without `role_arn`; `aws:refresh` replaces it automatically.

</details>

<details>
<summary>🔧 <strong>Development Tools</strong></summary>

```bash
magex tools:update        # Update all development tools
magex tools:install       # Install all required development tools
magex tools:verify        # Check if all required tools are available
magex deps:audit          # Run vulnerability check using govulncheck
magex build:install       # Install the project binary
magex build:dev           # Build and install development version (forced 'dev' version)
magex install:stdlib      # Install Go standard library for cross-compilation
magex uninstall           # Remove installed binary

# Spec-Kit CLI Management
magex speckit:install     # Install spec-kit prerequisites (uv, uvx, specify-cli)
magex speckit:check       # Verify spec-kit installation and report version info
magex speckit:upgrade     # Upgrade spec-kit with automatic constitution backup/restore

# BMAD CLI Management
magex bmad:install        # Install BMAD prerequisites (npm, npx, bmad-method)
magex bmad:check          # Verify BMAD installation and report version info
magex bmad:upgrade        # Upgrade BMAD to the latest beta version

# Agent OS CLI Management
magex agentos:install     # Install Agent OS (base + project)
magex agentos:check       # Verify Agent OS installation and report version info
magex agentos:upgrade     # Upgrade Agent OS with user data preservation
```

</details>

<details>
<summary>💻 <strong>Tmux Session Management</strong></summary>

```bash
# Claude Code Pairing Sessions
magex tmux:start                              # Start Claude Code in current directory
magex tmux:start dir=~/projects/foo           # Start in specific directory
magex tmux:start model=opus                   # Start with specific model (opus/sonnet/haiku)
magex tmux:start dir=~/projects/foo name=my-session model=opus  # All options

# Session Management
magex tmux:list                      # List all active tmux sessions
magex tmux:attach name=my-session    # Attach to existing session
magex tmux:kill name=my-session      # Kill specific session
magex tmux:killall                   # Kill all sessions (with confirmation)
magex tmux:status                    # Show session health and status

# Supported Models
# - opus: claude-opus-5-5
# - sonnet: claude-sonnet-5-5 (default)
# - haiku: claude-haiku-5-5
# - gpt: gpt-6-astra
# - gemini: gemini-4-argon

# Session auto-attach: If a session already exists, tmux:start will attach to it
```

</details>

<details>
<summary>⚙️ <strong>Configuration Management</strong></summary>

```bash
magex configure:init      # Initialize a new mage configuration
magex configure:show      # Display the current configuration
magex configure:update    # Update configuration values interactively
magex configure:export    # Export configuration to file
magex configure:import    # Import configuration from file
magex configure:validate  # Validate configuration integrity
magex configure:schema    # Show configuration schema

# YAML Configuration
magex yaml:init           # Create mage.yaml configuration
magex yaml:validate       # Validate YAML configuration
magex yaml:show           # Show current YAML configuration
magex yaml:template       # Generate YAML templates
magex yaml:format         # Format YAML files
magex yaml:check          # Check YAML syntax
magex yaml:merge          # Merge YAML configurations
magex yaml:convert        # Convert between YAML formats
magex yaml:schema         # Show YAML schema
```

</details>


<details>
<summary>📖 <strong>Help & Updates</strong></summary>

```bash
# Help System
magex help:default        # Show general help
magex help:commands       # List all available commands
magex help:examples       # Show usage examples
magex help:gettingstarted # Getting started guide
magex help:completions    # Generate shell completions

# Update Management
magex update              # Update magex to the latest release
magex update --check      # Check for a newer version without installing
magex update --force      # Reinstall even if already current
# (legacy, still supported: magex update:check / magex update:install)

# Installation Management
magex install:default     # Default installation
magex install:local       # Install locally
magex install:binary      # Install project binary
magex install:tools       # Install development tools
magex install:go          # Install Go
magex install:stdlib      # Install Go standard library
magex install:systemwide  # Install system-wide
magex install:deps        # Install dependencies
magex install:mage        # Install mage
magex install:githooks    # Install git hooks
magex install:ci          # Install CI components
magex install:certs       # Install certificates
magex install:package     # Install package
magex install:all         # Install everything
magex uninstall           # Remove installation
```

</details>

<br/>

### 📋 Complete Command List

Run `magex -l` to see a plain list of all available commands (190+ commands), or use `magex help` for a beautiful categorized view with descriptions and usage tips.

<br/>

### 📚 Documentation System

MAGE-X includes a hybrid documentation system with auto-detection and cross-platform browser integration.

<details>
<summary>📖 <strong>Documentation Features & Capabilities</strong></summary>

#### Smart Tool Detection
- **Auto-detection**: Automatically detects and uses the best available documentation tool
- **Hybrid Support**: Supports both `pkgsite` (modern) and `godoc` (classic) with smart fallback
- **Auto-installation**: Automatically installs missing tools when needed
- **Configuration Control**: Override tool selection with `docs.tool` in .mage.yaml

#### Multiple Serving Modes
```bash
# Documentation serving
magex docs:serve         # Serve documentation locally
magex docs:godocs        # Serve with godoc format
magex docs:api           # API documentation
magex docs:examples      # Example documentation
magex docs:readme        # README documentation
```

#### Advanced Features
- **Port Management**: Automatic port detection and conflict resolution
- **Cross-Platform**: Browser auto-opening on macOS, Linux, and Windows
- **CI/CD Ready**: Detects CI environments and disables browser opening
- **Comprehensive Generation**: Documents all packages with categorization
- **Static Building**: Enhanced Markdown with metadata and navigation
- **Build Artifacts**: JSON metadata and organized output structure

</details>

<br/>

### 🔧 Advanced Namespaces

MAGE-X includes specialized namespaces for power users. These are opt-in to keep the core installation lightweight.

<details>
<summary>🔧 <strong>Advanced Namespace Configuration</strong></summary>

**Available Specialized Namespaces:**
- **Bench** - Performance benchmarking and profiling
- **Releases** - Release creation and asset distribution
- **Yaml** - YAML configuration management and validation

**To enable advanced features in your magefile:**
```go
//go:build mage

package main

import "github.com/mrz1836/mage-x/pkg/mage"

// Export core namespaces (already included by default)
type (
    Build = mage.Build
    Test  = mage.Test
    // ... other default namespaces
)

// Add advanced namespaces as needed
type (
    Integrations = mage.Integrations
    Bench        = mage.Bench
    Releases     = mage.Releases
)
```

This approach keeps the default installation lightweight while allowing power users to access advanced features when needed.

**Example: Production Operations**
```go
// Run benchmarking and performance analysis
func PerformanceTest() error {
    var bench Bench
    return bench.Default()
}

// Run quick benchmarks with custom timing
func QuickBench() error {
    var bench Bench
    return bench.DefaultWithArgs("time=50ms")
}
```

</details>

See the [examples directory](examples) for more custom magefile implementations.

<br/>

## 📐 Spec-Driven Development

Integrated support for AI-driven development methodologies. **Choose your style:**

| | 📋 **Spec-Kit** (Recommended) | 🚀 **BMAD** | 🤖 **Agent OS** |
|---|---|---|---|
| **Philosophy** | Executable specifications | Agile workflows with AI agents | Structured agentic workflows |
| **Interface** | CLI slash commands (`/commands`) | IDE-based agents (`*commands`) | Claude Code commands + agents |
| **Workflow** | Specify → Plan → Tasks → Implement | PRD → Tech Spec → Architecture → Sprint | Write Spec → Shape → Plan → Tasks → Implement |
| **Package** | Python (`specify-cli`) | npm (`bmad-method`) | Shell scripts (curl install) |
| **Complexity** | Simple, streamlined | Full agile methodology | Flexible, profile-based |
| **Best for** | Quick start, precise requirements | Large projects, team workflows | Claude Code users, multi-agent workflows |

---

<details>
<summary><strong>📋 Spec-Kit - Executable Specifications (Recommended)</strong></summary>
<br/>

[Spec-Kit](https://github.com/github/spec-kit) transforms specifications into working implementations. Simple, streamlined, and perfect for getting started quickly. All feature specs live in [`specs/`](specs).

### Quick Start

```bash
# Install spec-kit prerequisites
magex speckit:install
```

### Development Workflow

Follow the spec-kit workflow to create and implement new features:

#### 1. **Constitution** (One-time setup)
Establish project principles and development guidelines.
```bash
/speckit.constitution
```

#### 2. **Specify** (Define requirements)
Describe *what* and *why*, not the technology. Focus on requirements and user stories.
```bash
/speckit.specify
```

#### 3. **Clarify** (Optional but recommended)
Address underspecified areas with targeted questions.
```bash
/speckit.clarify
```

#### 4. **Plan** (Design implementation)
Create technical implementation strategy with your chosen tech stack.
```bash
/speckit.plan
```

#### 5. **Tasks** (Generate action items)
Generate actionable, dependency-ordered task lists.
```bash
/speckit.tasks
```

#### 6. **Analyze** (Validate consistency)
Validate cross-artifact consistency before implementation.
```bash
/speckit.analyze
```

#### 7. **Implement** (Build the feature)
Execute all tasks to build the feature according to the plan.
```bash
/speckit.implement
```

### Management Commands

```bash
magex speckit:install   # Install spec-kit prerequisites
magex speckit:check     # Check installation and version
magex speckit:upgrade   # Upgrade with automatic backup/restore
```

**Configuration** (`.mage.yaml`):
```yaml
speckit:
  constitution_path: ".specify/memory/constitution.md"
  backup_dir: ".specify/backups"
  backups_to_keep: 5
  owner_repo: "github/spec-kit"                          # GitHub owner/repo for release lookup
  git_url: "https://github.com/github/spec-kit.git"      # bare git URL of the spec-kit repo
  integration: "claude"                                   # spec-kit integration target (replaces ai_provider)
  # ai_provider: "claude"                                # deprecated; still honored as a fallback
```

> **Pro tip:** Run `/speckit.checklist` anytime to generate custom validation criteria.

> **⚠️ Heads up:** The PyPI package literally named `specify-cli` is **not** the official spec-kit. Per the [upstream README](https://github.com/github/spec-kit#-get-started), only install from the GitHub repo. `magex speckit:install` and `speckit:upgrade` always install from GitHub at the latest tagged release, and `speckit:upgrade` self-heals any prior incorrect PyPI install via `--force`.

</details>

<details>
<summary><strong>⬆️ Upgrading Spec-Kit</strong></summary>
<br/>

### Automated Upgrade (Recommended)

```bash
magex speckit:upgrade
```

The upgrade command automatically:
- ✅ Backs up your constitution to `.specify/backups/` with timestamp
- ✅ Resolves the latest official release via the GitHub API (with `gh` → authenticated `curl` → `git ls-remote` fallback chain)
- ✅ Reinstalls `specify-cli` from `git+https://github.com/github/spec-kit.git@<tag>` with `--force` (self-heals users on the unofficial PyPI `specify-cli` package)
- ✅ Refreshes project files (slash commands, scripts, templates) at the same release tag using the modern `--integration` flag
- ✅ Restores your constitution from backup
- ✅ Tracks version history in `.specify/version.txt`
- ✅ Cleans old backups (keeps last 5)
- ✅ Verifies the upgrade with `specify check`

> **How version resolution works:** the upgrade resolves the latest tag once and threads it through every install step, so the CLI and project templates always end up on the same release even if a new version ships mid-flow. If all three lookup methods (`gh`, `curl`, `git ls-remote`) fail, the command exits with an error rather than silently installing from the default branch.

### Manual Upgrade (Alternative)

If you prefer manual control, follow [upstream's official upgrade guide](https://github.com/github/spec-kit/blob/main/docs/upgrade.md). Replace `vX.Y.Z` with the latest tag from [Releases](https://github.com/github/spec-kit/releases):

#### Step 1: Backup Your Constitution
```bash
cp .specify/memory/constitution.md ~/constitution.backup.md
```

#### Step 2: Upgrade the CLI
```bash
uv tool install specify-cli --force --from git+https://github.com/github/spec-kit.git@vX.Y.Z
specify check
```

> Do **not** run `uv tool install specify-cli` without `--from` — that pulls an unrelated PyPI package, not the official spec-kit. Likewise, `uv tool upgrade specify-cli` cannot switch sources, so it will keep upgrading whatever was originally installed.

#### Step 3: Upgrade Project Configuration
```bash
uvx --from git+https://github.com/github/spec-kit.git@vX.Y.Z specify init --here --force --integration claude
```

> The `--ai` flag is deprecated upstream and will be removed in v0.10.0; use `--integration` instead.

#### Step 4: Restore Custom Constitution
If you have custom constitution changes, carefully merge them back from your backup.

</details>

<details>
<summary><strong>🚀 BMAD - AI-Driven Agile Development</strong></summary>
<br/>

[BMAD](https://github.com/bmad-code-org/BMAD-METHOD) (Build More, Architect Dreams) provides a full agile methodology with AI agents. Best for larger projects or teams wanting structured agile workflows.

### Quick Start

```bash
# Install BMAD with interactive setup
magex bmad:install
```

### Development Workflow

After installation, work with BMAD agents in your IDE:

#### 1. **Initialize** (Set up project)
Select your development track (greenfield, brownfield, or legacy).
```
*workflow-init
```

#### 2a. **Product Brief** (Product Requirements)
Create a comprehensive product brief with the PM agent.
```
*create-product-brief
```

#### 3a. **PRD** (Product Requirements)
Create a comprehensive Product Requirements Document with the PM agent.
```
*prd
```

#### 3b. **UX Design** (Optional)
Design user flows and wireframes with the UX agent.
```
*create-ux-design
```

#### 4. **Architecture** (System Design)
Design system architecture with the Architect agent.
```
*create-architecture
```

#### 5. **Create Epics & Stories** (Sprint Planning)
Break work into epics, sprints and prioritize stories.
```
*create-epics-and-stories
```

#### 6. **Test Design** (Test Engineering Architect)
Design test plans and cases with the TEA agent.
```
*testarch-test-design
```

#### 7. **Check Implementation Readiness** (Final validation)
Validate all artifacts before development begins.
```
*check-implementation-readiness
```

#### 8. **Start Sprint Planning** (Development)
Design sprints and get started with development.
```
*sprint-planning
```

Check the status of your sprints anytime:
```
*sprint-status
```

#### 9. **Create Story** (Individual tasks) (1 of 3)
Create individual user stories for implementation inside each sprint.
```
*create-story
```

#### 10. **Implement Stories** (Development) (2 of 3)
Implement individual user story.
```
*dev-story
```

#### 11. **Code Review & Testing** (Quality Assurance) (3 of 3)
Review and test completed user story.
```
*code-review
```

#### 12. **Retrospective** (Sprint Review)
Reflect on sprint performance and identify improvements.
```
*retrospective
```

### Management Commands

```bash
magex bmad:install   # Install BMAD prerequisites
magex bmad:check     # Verify installation and version
magex bmad:upgrade   # Upgrade to latest version
```

**Configuration** (`.mage.yaml`):
```yaml
bmad:
  project_dir: "_bmad"
  version_tag: "@beta"
```

</details>

<details>
<summary><strong>🤖 Agent OS - Structured Agentic Workflows</strong></summary>
<br/>

[Agent OS](https://github.com/buildermethods/agent-os) is a system for spec-driven agentic development that provides structured workflows for AI coding agents. It integrates deeply with Claude Code and supports multi-agent delegation.

### Quick Start

```bash
# Install Agent OS (base + project)
magex agentos:install
```

The installer will:
1. Install the base Agent OS to `~/agent-os` (if not already installed)
2. Run the interactive project installer to set up your project

### Development Workflow

After installation, use Claude Code slash commands to work through the Agent OS workflow:

#### 1. **Write Spec** (Define your feature)
Create a detailed specification for your feature.
```
/write-spec
```

#### 2. **Shape Spec** (Refine requirements)
Shape and refine the specification with targeted questions.
```
/shape-spec
```

#### 3. **Plan Product** (Design implementation)
Create a technical implementation plan.
```
/plan-product
```

#### 4. **Create Tasks** (Generate action items)
Generate dependency-ordered tasks from the plan.
```
/create-tasks
```

#### 5. **Implement Tasks** (Build the feature)
Execute tasks to implement the feature.
```
/implement-tasks
```

#### 6. **Orchestrate Tasks** (Multi-agent coordination)
Coordinate multiple agents for complex implementations.
```
/orchestrate-tasks
```

### Management Commands

```bash
magex agentos:install   # Install Agent OS (base + project)
magex agentos:check     # Verify installation and version
magex agentos:upgrade   # Upgrade with user data preservation
```

**Configuration** (`.mage.yaml`):
```yaml
agentos:
  base_dir: "agent-os"
  profile: "default"
  claude_code_commands: true
  use_claude_code_subagents: true
  standards_as_skills: false
```

### User Data Preservation

Agent OS preserves your important project data during upgrades:
- `agent-os/specs/` - All your feature specifications
- `agent-os/product/` - Your product roadmap and mission

The following are refreshed during upgrades:
- `agent-os/standards/` - Standards from your profile
- `.claude/commands/agent-os/` - Claude Code commands
- `.claude/agents/agent-os/` - Claude Code agents

> **Pro tip:** Create custom profiles in `~/agent-os/profiles/` to customize standards and workflows without losing your changes during updates.

</details>

<br/>

## 🧪 Examples & Tests

All examples and tests run via GitHub Actions using Go 1.26+. View the [examples directory](examples) for complete project demonstrations.

### Run Tests

```bash
# Quick test suite
magex test

# Comprehensive testing
magex test:race test:cover test:fuzz

# JSON output for tooling integration
magex test -json               # JSON output for CI/CD tools
magex test:coverrace -json     # Coverage + race with JSON output

# Performance benchmarks
magex bench                    # Default benchmarks (10s duration)
magex bench time=50ms          # Quick benchmarks for CI
magex bench time=10s count=3   # Comprehensive benchmarks with count parameter
magex test:bench               # Via test namespace
magex test:bench time=30s      # Test namespace with custom timing
```

### Example Projects

- **[Basic Project](examples/basic)** - Zero-configuration MAGE-X usage
- **[With Configuration](examples/with-config)** - Using .mage.yaml for project customization
- **[With Custom Commands](examples/with-custom)** - Adding project-specific commands
- **[Zero Config](examples/zero-config)** - Instant productivity with magex

<br/>

## ⚡ Benchmarks

Performance benchmarks for core MAGE-X operations:

| Operation             | Time  | Memory | Notes                             |
|-----------------------|-------|--------|-----------------------------------|
| Build Detection       | 1.2ms | 256KB  | Project type and configuration    |
| Command Execution     | 0.8ms | 128KB  | Secure command validation         |
| Configuration Loading | 2.1ms | 512KB  | YAML parsing and validation       |

> Benchmarks run on Apple M1 Pro (ARM64) with Go 1.26+
> All operations show consistent sub-5ms performance with minimal memory allocation

<br/>

## 🛠️ Code Standards

MAGE-X follows strict coding standards and best practices:

- **Code Quality**: >80% test coverage, comprehensive linting, and security scanning
- **Go Best Practices**: Idiomatic Go code following community standards
- **Security First**: Input validation, secure command execution, minimal dependencies
- **Documentation**: Comprehensive godoc coverage and usage examples
- **AI Compliance**: Machine-readable guidelines for AI assistants

Read more about our [code standards](.github/CODE_STANDARDS.md) and [contribution guidelines](.github/CONTRIBUTING.md).

<br/>

## 🤖 AI Usage & Assistant Guidelines
Read the [AI Usage & Assistant Guidelines](.github/tech-conventions/ai-compliance.md) for details on how AI is used in this project and how to interact with the AI assistants.

<br/>

## 👥 Maintainers

| [<img src="https://github.com/mrz1836.png" height="50" width="50" alt="Maintainer" />](https://github.com/mrz1836) |
|:------------------------------------------------------------------------------------------------------------------:|
|                                         [mrz](https://github.com/mrz1836)                                          |

<br/>

## 🤝 Contributing

We welcome contributions from the community! Please read our [contributing guidelines](.github/CONTRIBUTING.md) and [code of conduct](.github/CODE_OF_CONDUCT.md).

### How Can I Help?

All kinds of contributions are welcome! :raised_hands:

- **⭐ Star the project** to show your support
- **🐛 Report bugs** through GitHub issues
- **💡 Suggest features** with detailed use cases
- **📝 Improve documentation** with examples and clarity
- **🔧 Submit pull requests** with bug fixes or new features


[![Stars](https://img.shields.io/github/stars/mrz1836/mage-x?label=Please%20like%20us&style=social)](https://github.com/mrz1836/mage-x/stargazers)

<br/>

## 📝 License

[![License](https://img.shields.io/github/license/mrz1836/mage-x.svg?style=flat&v=1)](LICENSE)

<br/>

---

<div align="center">
  <p>
    <strong>Built with ❤️ by the Go community</strong>
  </p>
  <p>
    <em>MAGE-X: Write Once, Mage Everywhere</em>
  </p>
</div>
