# 🚀 MAGE-X Binary (magex) - Complete Guide

> **magex**: The hybrid binary+library that brings true "Write Once, Mage Everywhere" to Go build tooling

## 🎯 Overview

The `magex` binary is MAGE-X's revolutionary hybrid approach that provides **true zero-boilerplate** build tooling. It includes all 215+ MAGE-X commands built-in while maintaining full compatibility with existing magefiles.

### ✨ Key Features

- **🎉 Zero Configuration**: All commands work immediately without any setup
- **🔄 Drop-in Replacement**: Fully compatible with standard `mage` CLI
- **🚀 215+ Built-in Commands**: All MAGE-X namespaces embedded and ready
- **🎭 Hybrid Architecture**: Combines built-in commands with custom user commands
- **🧠 Intelligent Discovery**: Smart command discovery, search, and suggestions
- **📱 Beautiful UX**: Rich help system and user-friendly output

## 📦 Installation

Two install routes are supported, and **both self-update cleanly**.

### Option A — `go install` (needs the Go toolchain)
```bash
go install github.com/mrz1836/mage-x/cmd/magex@latest
```
The binary reports its module version, and `magex update` refreshes it by re-running `go install …@latest`.

### Option B — prebuilt binary (no Go toolchain)
Download the archive for your platform from the [latest release](https://github.com/mrz1836/mage-x/releases/latest) and place `magex` on your `PATH`. A user-writable directory such as `~/.local/bin` lets `magex update` replace it **in place**.
```bash
mkdir -p ~/.local/bin
tar -xzf mage-x_*_"$(uname -s | tr '[:upper:]' '[:lower:]')"_*.tar.gz -C ~/.local/bin magex
```

### Verify Installation
```bash
magex --version
# Shows the resolved version for both install methods.
```

### Keeping magex up to date
```bash
magex update            # Update to the latest release
magex update --check    # Check for a newer version without installing
magex update --force    # Reinstall even if already current
```
`magex update` replaces a prebuilt binary in place and refreshes a `go install` build with `go install …@latest`; any other managed install prints a copy-pasteable command instead. A passive background check prints a one-line banner when a newer release exists — silence it with `MAGEX_NO_UPDATE_CHECK=1`, or set `MAGE_X_GITHUB_TOKEN` to lift the GitHub rate limit.

### Alternative Methods

#### From Source
```bash
git clone https://github.com/mrz1836/mage-x.git
cd mage-x
go build -o magex ./cmd/magex
```


## 🎮 Usage

### Basic Commands
```bash
magex -h                    # Show help
magex -l                    # List all commands
magex -n                    # Commands by namespace
magex -search <query>       # Search commands
magex -version              # Show version
magex -init                 # Create magefile template
magex -clean                # Clean cache
```

### Running Commands
```bash
magex build                 # Run build command
magex test                  # Run test command
magex lint:fix             # Run lint:fix command
magex build:linux          # Namespace:method syntax
```

### Command Discovery
```bash
# Find commands
magex -search test         # Find test-related commands
magex -search "multi"      # Find multi-platform commands

# Explore namespaces
magex -n                   # All namespaces
magex -l | grep build      # Filter for build commands
```

## 🏗️ Architecture

### Hybrid Binary + Library Design

```
magex binary
├── Built-in MAGE-X Commands (215+)
│   ├── build namespace (14 commands)
│   ├── test namespace (18 commands)
│   ├── lint namespace (7 commands)
│   └── ... (21 more namespaces)
└── Dynamic User Commands
    ├── Custom magefile.go loading
    ├── Plugin compilation
    └── Command merging
```

### Command Registry System

The `magex` binary uses a sophisticated command registry that:

1. **Pre-registers** all built-in MAGE-X commands on startup
2. **Discovers** user's magefile.go (if present)
3. **Compiles** user commands to plugins (when possible)
4. **Merges** built-in and user commands into unified registry
5. **Executes** commands through unified interface

### Execution Flow

```mermaid
graph TD
    A[magex startup] --> B[Register built-in commands]
    B --> C[Parse magefile.go or magefiles/ for targets]
    C --> D{Repo target with the command's name?}
    D -->|No| E{Built-in command?}
    D -->|Yes| F{"Built-in of the same name, and MAGE_X_PREFER_BUILTINS not true?"}
    F -->|Yes| G[Warn on stderr, run repo target via mage]
    F -->|No| E
    E -->|Yes| H[Run built-in command]
    E -->|No| I[Namespace help, else delegate to mage, else unknown-command error]
```

A repo target overrides the built-in command of the same name; see [Overriding a Built-in Command](#overriding-a-built-in-command).

## 📋 Command Reference

### Built-in Namespaces (24 total)

| Namespace | Commands | Description              |
|-----------|----------|--------------------------|
| build     | 14       | Building and compilation |
| test      | 18       | Testing and coverage     |
| lint      | 7        | Code quality and linting |
| format    | 6        | Code formatting          |
| deps      | 11       | Dependency management    |
| git       | 12       | Git operations           |
| release   | 21       | Release management       |
| docs      | 10       | Documentation            |
| tools     | 4        | Tool management          |
| generate  | 5        | Code generation          |
| cli       | 14       | CLI operations           |
| update    | 5        | Update operations        |
| mod       | 9        | Module operations        |
| metrics   | 6        | Metrics and analytics    |
| bench     | 8        | Benchmarking             |
| vet       | 5        | Go vet operations        |
| configure | 8        | Configuration            |
| help      | 7        | Help system              |

### Command Syntax

```bash
# Namespace commands
magex <namespace>:<method>
magex build:linux          # build namespace, linux method
magex test:unit            # test namespace, unit method

# Direct commands (aliases)
magex build                # Alias for build:default
magex test                 # Alias for test:default
magex lint                 # Alias for lint:default
```

## 🎛️ Configuration

### Global Configuration

Create `~/.magex/config.yaml`:

```yaml
# Global magex configuration
defaults:
  verbose: false
  parallel: true
  timeout: "5m"

# Command-specific defaults
build:
  output_dir: "./dist"
  binary_name: "app"

test:
  coverage: true
  race: true
  tags: ["unit", "integration"]

# Integrations
github:
  token: "${GITHUB_TOKEN}"

```

### Project Configuration

Create `.magex.yaml` in your project:

```yaml
# Project-specific magex configuration
project:
  name: "my-awesome-app"
  version: "auto"  # Auto-detect from git

build:
  binary_name: "${project.name}"
  platforms: ["linux", "darwin", "windows"]
  output_dir: "./dist"

test:
  timeout: "10m"
  packages: ["./..."]

lint:
  enable: ["golint", "gofmt", "govet"]
  disable: ["unused"]
```

### Environment Variables

```bash
# Control magex behavior
export MAGEX_VERBOSE=true      # Enable verbose output
export MAGEX_DEBUG=true        # Enable debug output
export MAGEX_CONFIG_DIR=~/.magex  # Config directory
export MAGEX_CACHE_DIR=~/.magex/cache  # Cache directory
export MAGE_X_PREFER_BUILTINS=true     # Run built-in commands even when a repo target has the same name
# MAGEX_REPO_TARGET_ACTIVE is set by magex for the repo targets it runs; don't set it yourself

# Backwards compatibility with mage
export MAGE_X_VERBOSE=1          # Also enables verbose
export MAGE_X_DEBUG=1            # Also enables debug
```

## 🔧 Advanced Usage

### Custom Commands Integration

Create a `magefile.go` for project-specific commands:

```go
//go:build mage
package main

import (
    "fmt"
)

// Deploy deploys the application
func Deploy() error {
    fmt.Println("🚀 Deploying application...")
    // Custom deployment logic
    return nil
}

// Local development setup
func DevSetup() error {
    fmt.Println("🏗️ Setting up development environment...")
    // Custom setup logic
    return nil
}
```

Both built-in and custom commands are available:

```bash
magex build      # Built-in MAGE-X command
magex test       # Built-in MAGE-X command
magex deploy     # Your custom command
magex devsetup   # Your custom command
```

#### Overriding a Built-in Command

A repo target with the same name as a built-in command runs **instead of** the built-in. magex matches names after normalizing them the same way it normalizes the command you type (lowercase, with `.` and `-` read as `:`), and a target that matches any name of a built-in command (its full name or one of its aliases) overrides every spelling of that command:

| Repo target                                | Overrides                                                |
|--------------------------------------------|----------------------------------------------------------|
| `func (Deps) Update()` on `mg.Namespace`   | `magex deps:update` (also `Deps.Update`)                 |
| `func (Build) Default()` on `mg.Namespace` | `magex build:default` and its alias `magex build`        |
| `func Generate()` (top level)              | `magex generate`, an alias, and `magex generate:default` |
| `func Aws()` (top level)                   | `magex aws`, which otherwise shows namespace help        |

If your magefile defines targets for two spellings of one command, such as both `Build` and `Build.Default`, each spelling runs its own target.

Only targets that `mage` itself would build count, because those are the ones magex can run:

- **Project root** (next to a `magefile.go`): every file tagged `//go:build mage`, not just `magefile.go`. A `magefile.go` without the `mage` tag is not a magefile, as for `mage`.
- **`magefiles/` directory**: every Go file whose build constraints match, with or without the `mage` tag. When a `magefile.go` sits next to `magefiles/`, magex moves it aside while mage runs; if other `mage`-tagged files remain in the root, mage builds the root instead, and so does discovery.
- **`package main` only**: mage compiles the magefiles together with a `main` file it generates, so they must declare `package main`. If they declare another package, for example `package magefiles` so the magefile can be unit-tested, mage can't run any of their targets; none overrides a built-in, the built-ins run as before, `magex -v` says why on stderr, and `magex -l` notes that the custom targets can't run. `_test.go` files, which mage doesn't build, may use any package.
- Files excluded by their build constraints, such as `//go:build ignore` or a `_windows.go` file on macOS, and test files don't count. Like mage, magex judges platform constraints for the machine it runs on; `GOOS` and `GOARCH` in the environment, as in a cross-compiling CI job, don't change which targets exist.

```go
//go:build mage

package main

import "github.com/magefile/mage/mg"

type Deps mg.Namespace

// Update updates dependencies the way this repository needs
func (Deps) Update() error {
    // Custom update logic
    return nil
}
```

```bash
$ magex deps:update
⚠️  magex: repo target "deps:update" overrides the built-in command (set MAGE_X_PREFER_BUILTINS=true to run the built-in)
...output of your Deps.Update target...
```

- **One warning, on stderr.** magex prints the warning line above on stderr each time a repo target overrides a built-in, so `magex <command> | jq` and other pipes see only the target's own output.
- **Escape hatch.** `MAGE_X_PREFER_BUILTINS=true` (also `1`, `yes`, `on`) restores the earlier precedence: the built-in runs and no warning is printed. Unset, empty, `false`, or unrecognized values keep repo targets first. The env files magex loads at startup override the shell environment, so set it in one of them: `.github/env/90-project.env` for the whole repository, CI included, or `.github/env/99-local.env` for just your machine (magex skips it when `CI=true`); in a repository without `.github/env/`, use `.env`. Prefixing a single call (`MAGE_X_PREFER_BUILTINS=true magex deps:update`) works only when no env file sets the variable.
- **Needs mage.** An overriding target runs through the `mage` binary, which compiles your magefile with the Go toolchain: `go` on `PATH`, or the go command `MAGEFILE_GOCMD` names, as mage uses it. If either is missing, magex stops with an error that names the missing tool, how to install it (`go install github.com/magefile/mage@latest`), and how to run the built-in instead; it never falls back to the built-in silently.
- **Arguments and timeout.** Parameters after the command reach the target through `MAGE_ARGS` and `MAGE_ARGS_JSON` (read them with `utils.MageArgs()`), and `-t` limits how long it may run, as for any custom command.
- **What is not matched.** mage `Aliases` maps in your magefile are not read, and a function such as `BuildDefault` does not override `build:default`; it keeps its own name. `magex help` is always magex's own help.
- **Listings and help.** `magex -l`, `magex --list`, and `magex -n` end with the built-in commands your repository overrides. `magex -h <command>` for an overridden command starts with the warning and the repo target that runs, and says that the built-in help below describes a command that does not run.
- **Cost.** magex finds repo targets once at startup, as it already did to list custom commands: it reads the build constraints of the Go files where mage looks and parses the files mage would build, without compiling them. Deciding whether to override is a lookup in that result. Without a magefile, the check is one environment lookup and a file-existence check: nothing is parsed or compiled.

##### Wrapping the Built-in

A repo target can add steps around the built-in it overrides by calling magex with the same command:

```go
// Dev runs this repository's own steps, then the built-in build:dev
func (Build) Dev() error {
    if err := sh.RunV("go", "generate", "./..."); err != nil {
        return err
    }
    return sh.RunV("magex", "build:dev")
}
```

`magex build:dev` runs this target, and the target's own `magex build:dev` runs the built-in once, rather than the target again in a loop. When magex runs a repo target in place of a built-in, it lists that command's names in `MAGEX_REPO_TARGET_ACTIVE` in the environment of the target's processes. A magex started there runs the built-in for any spelling of a listed command, with no warning (`-v` notes it on stderr). Other commands the target calls keep the normal precedence, and each nested override adds its command to the list, so chains of wrapping targets end too.

magex reads `MAGEX_REPO_TARGET_ACTIVE` once at startup, before it loads env files, and sets it only for the mage process it starts, so env files can neither set nor clear it. Don't set it yourself.

> **Behavior change (v1.32.0):** earlier versions always ran the built-in command and delegated to the magefile only when magex had no built-in of that name, so a repo target named like a built-in was silently ignored. A built-in's aliases count as its names too, so a top-level `Install`, `Clean`, or `Tidy` target also runs for `magex build:install`, `magex build:clean`, or `magex deps:tidy`, whose aliases are `install`, `clean`, and `tidy`. Repositories that keep a magefile mirroring the built-ins for plain `mage` users can set `MAGE_X_PREFER_BUILTINS=true` to keep the earlier behavior.

#### Stopping a Custom Command

magex runs custom commands through `mage`, and a target handles Ctrl+C the same way it would under `mage`:

- **First Ctrl+C**: the target receives the interrupt and can shut down on its own (cancel a context, stop child processes, flush state); `mage` gives it 5 seconds. magex waits for that cleanup, then exits with code 130 without reporting a failure. A command still running 10 seconds after the interrupt is killed, with every process it started, and magex prints a line saying so.
- **Second Ctrl+C**: magex exits immediately.
- **SIGTERM** sent to magex alone, as a process supervisor or a CI runner may send it: `mage` doesn't pass signals on, so magex passes it to the target as an interrupt, and the target shuts down as it would after Ctrl+C; magex then exits with code 143. magex finds the target's process with `ps`. A SIGTERM sent to the whole process group (`kill -TERM -<pgid>`, `timeout`) also reaches `mage`, which it stops at once, so magex can't wait for the target's cleanup then.
- **Timeout**: `-t` is a hard limit. `magex -t 5m deploy` kills the command, with every process it started, as soon as 5 minutes pass, and exits with code 124.

### Plugin System

The `magex` binary can dynamically load user commands via Go's plugin system:

1. **Parse** user's magefile.go using Go AST
2. **Discover** exported functions and types
3. **Compile** magefile to shared library plugin
4. **Load** plugin at runtime
5. **Register** discovered commands in registry

### Command Aliases

Built-in aliases for convenience:

```bash
# These are equivalent
magex build
magex build:default
magex build:build

# Search for aliases
magex -search alias
```

### Batch Operations

```bash
# magex runs one command per call; the words after it are its parameters
magex bench time=50ms

# Run several commands in a row
magex build && magex test && magex lint

# Time limit for a custom magefile command (built-in commands ignore -t)
magex -t 10m deploy
```

## 🚀 Performance

### Startup Performance

- **Cold start**: ~50ms (includes command registration)
- **Warm start**: ~20ms (with cache)
- **Command discovery**: ~10ms for 215+ commands
- **Memory usage**: ~15MB binary size

### Optimization Features

- **Lazy loading**: Commands loaded on-demand
- **Caching**: Compiled plugins cached
- **Parallel execution**: Multi-core utilization
- **Smart dependencies**: Automatic dependency resolution

### Benchmarks

```bash
# Run performance benchmarks
cd benchmarks
go test -bench=. -benchmem

# Binary startup benchmark
time magex -version

# Command execution benchmark
time magex help
```

## 🛠️ Development

### Building from Source

```bash
git clone https://github.com/mrz1836/mage-x.git
cd mage-x

# Build binary
go build -o magex ./cmd/magex

# Install locally
go install ./cmd/magex

# Cross-platform builds
GOOS=linux go build -o magex-linux ./cmd/magex
GOOS=windows go build -o magex.exe ./cmd/magex
```

### Testing

```bash
# Unit tests
go test ./cmd/magex/...

# Integration tests
go test ./tests/e2e/...

# Compatibility tests
go test ./tests/compatibility/...

# Benchmark tests
go test -bench=. ./benchmarks/...
```

### Contributing

1. **Fork** the repository
2. **Create** feature branch
3. **Add** tests for new functionality
4. **Update** documentation
5. **Submit** pull request

## 🔍 Troubleshooting

### Common Issues

#### Command Not Found
```bash
# Verify installation
which magex
magex -version

# Check PATH
echo $PATH

# Reinstall if needed
go install github.com/mrz1836/mage-x/cmd/magex@latest
```

#### Plugin Compilation Fails
```bash
# Check Go toolchain
go version

# Enable debug output
MAGEX_DEBUG=true magex -l

# Manual compilation test
go build -buildmode=plugin ./magefile.go
```

#### Permission Denied
```bash
# Check file permissions
ls -la $(which magex)

# Reinstall with proper permissions
sudo rm $(which magex)
go install github.com/mrz1836/mage-x/cmd/magex@latest
```

### Debug Output

```bash
# Enable verbose output
magex -v build

# Enable debug output
MAGEX_DEBUG=true magex build

# Trace command execution
MAGEX_VERBOSE=true MAGEX_DEBUG=true magex build
```

### Getting Help

- 📖 **Documentation**: [Full docs](../README.md)
- 🐛 **Issues**: [GitHub Issues](https://github.com/mrz1836/mage-x/issues)
- 💬 **Discussions**: [GitHub Discussions](https://github.com/mrz1836/mage-x/discussions)
- 🤝 **Contributing**: [Contributing Guide](../.github/CONTRIBUTING.md)

## 📈 Migration Guide

### From Standard Mage

1. **Install magex**:
   ```bash
   go install github.com/mrz1836/mage-x/cmd/magex@latest
   ```
2. **Replace commands**: Use `magex` instead of `mage`
3. **Remove boilerplate**: Delete wrapper functions from magefile.go
4. **Keep custom code**: Maintain only project-specific commands

### From MAGE-X Library

1. **Install binary**:
   ```bash
   go install github.com/mrz1836/mage-x/cmd/magex@latest
   ```
2. **Remove imports**: No more `_ "github.com/mrz1836/mage-x/pkg/mage"`
3. **Simplify magefile**: Keep only custom functions
4. **Use directly**: `magex build` instead of `mage build`

## 🎯 Best Practices

### Command Organization
- Use **built-in commands** for standard operations
- Create **custom commands** only for project-specific needs
- Follow **clear naming** conventions for custom commands
- **Document** custom commands with comments

### Performance
- Use **parallel execution** for independent operations
- Set appropriate **timeouts** for long-running commands
- **Cache** compiled plugins for faster startup
- **Profile** custom commands for optimization

### Security
- **Validate inputs** in custom commands
- Use **environment variables** for sensitive data
- Keep **dependencies updated**

## 🔮 Future Enhancements

### Planned Features
- **Tab completion** for shells (bash, zsh, fish)
- **Command history** and favorites
- **Interactive mode** with command prompt
- **Remote command execution**
- **Plugin marketplace**

### Experimental Features
- **AI-powered command suggestions**
- **Visual command builder**
- **Cloud integration**

---

**Ready to experience true zero-boilerplate build tooling?**

```bash
go install github.com/mrz1836/mage-x/cmd/magex@latest
cd your-project
magex build  # It just works! 🚀
```
