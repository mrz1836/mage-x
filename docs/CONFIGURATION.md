# 🔧 MAGE-X Configuration Reference

This document provides a comprehensive guide to configuring MAGE-X for your Go projects.

## 📋 Table of Contents

- [Overview](#overview)
- [Configuration File](#configuration-file)
- [Project Configuration](#project-configuration)
- [Build Configuration](#build-configuration)
- [Test Configuration](#test-configuration)
- [Analytics Configuration](#analytics-configuration)
- [Security Configuration](#security-configuration)
- [Deployment Configuration](#deployment-configuration)
- [Environment Variables](#environment-variables)
- [OpenAPI Checks](#openapi-checks)
- [Advanced Configuration](#advanced-configuration)
- [Configuration Validation](#configuration-validation)
- [Best Practices](#best-practices)

## 📖 Overview

MAGE-X uses a flexible configuration system that supports:

- **YAML Configuration Files**: `.mage.yaml` or `.mage.yml` in your project root
- **Environment Variable Overrides**: Override any configuration via environment variables
- **Smart Defaults**: Zero-configuration setup with intelligent defaults
- **Validation**: Built-in configuration validation and error reporting

## 📄 Configuration File

Create a `.mage.yaml` file in your project root:

```yaml
# .mage.yaml - MAGE-X Configuration File
project:
  name: my-project
  version: v1.0.0
  description: "My awesome Go project"
  authors:
    - "Your Name <your.email@example.com>"
  license: MIT
  homepage: "https://github.com/user/my-project"
  repository: "https://github.com/user/my-project.git"

build:
  go_version: "1.24"
  platform: "linux/amd64"
  tags:
    - prod
    - feature1
  ldflags: "-s -w -X main.version={{.Version}} -X main.commit={{.Commit}}"
  gcflags: ""
  cgo_enabled: false
  output_dir: "bin"
  binary: "myapp"

test:
  timeout: 600         # seconds
  coverage: true
  verbose: false
  race: false
  parallel: 4
  tags:
    - integration
  output_dir: "test-results"
  bench_time: "10s"
  mem_profile: false
  cpu_profile: false

analytics:
  enabled: false
  sample_rate: 0.1
  retention_days: 30
  export_formats:
    - json
    - csv
  endpoints:
    metrics: "https://metrics.example.com"
    events: "https://events.example.com"
  batch_size: 100
  flush_interval: 60   # seconds

security:
  enable_vuln_check: true
  skip_vuln_check:
    - "GO-2021-0001"
  required_checks:
    - gosec
    - govulncheck
  policy_file: ".security-policy.yaml"
  enable_code_scan: true
  enable_secret_scan: true

deploy:
  strategy: "rolling"
  environment: "production"
  variables:
    ENV: "prod"
    LOG_LEVEL: "info"
  hooks:
    pre_deploy:
      - "mage test:default"
      - "mage lint:default"
    post_deploy:
      - "mage health:check"
    on_failure:
      - "mage rollback"
    on_success:
      - "mage notify:success"
  rollback:
    enabled: true
    max_versions: 5
    auto_rollback: true
    health_check_url: "https://api.example.com/health"
    health_check_retry: 3
```

## 🏗️ Project Configuration

Configure project metadata and information:

```yaml
project:
  name: my-project              # Required: Project name
  version: v1.0.0             # Required: Semantic version
  description: "Description"   # Optional: Project description
  authors:                    # Optional: List of authors
    - "Name <email@example.com>"
  license: MIT                # Optional: License identifier
  homepage: "https://..."     # Optional: Project homepage
  repository: "https://..."   # Optional: Repository URL
```

### Validation Rules

- `name`: Must be a valid Go module name
- `version`: Must follow semantic versioning (v1.2.3)
- `authors`: Must include valid email addresses
- `homepage` and `repository`: Must be valid URLs

## 🔨 Build Configuration

Control how your project is built:

```yaml
build:
  go_version: "1.24"           # Go version to use
  platform: "linux/amd64"     # Target platform
  tags:                       # Build tags
    - prod
    - feature1
  ldflags: "-s -w"           # Linker flags
  gcflags: ""                # Compiler flags
  cgo_enabled: false         # Enable/disable CGO
  output_dir: "bin"          # Output directory
  binary: "myapp"            # Binary name
```

### Platform Options

Support for multiple platforms:

- `linux/amd64`
- `linux/arm64`
- `darwin/amd64`
- `darwin/arm64`
- `windows/amd64`
- `windows/arm64`

### Common LDFlags

```yaml
ldflags: |
  -s -w
  -X main.version={{.Version}}
  -X main.commit={{.Commit}}
  -X main.buildTime={{.Date}}
  -X main.goVersion={{.GoVersion}}
```

Template variables available:
- `{{.Version}}`: Project version
- `{{.Commit}}`: Git commit hash
- `{{.Date}}`: Build timestamp
- `{{.GoVersion}}`: Go version used

## 🧪 Test Configuration

Configure testing behavior:

```yaml
test:
  timeout: "10m"             # go test -timeout: limit for each package's test binary
  run_timeout: "30m"         # Limit for one whole go test command ("0" = no limit)
  coverage: true             # Enable code coverage
  verbose: false             # Verbose test output
  race: false               # Enable race detector
  parallel: 4               # Number of parallel tests
  tags: "integration,e2e"   # Build tags for tests, fuzz tests, and benchmarks (one comma-separated string)
  output_dir: "test-results" # Test output directory
  bench_time: "10s"         # Benchmark duration
  mem_profile: false        # Enable memory profiling
  cpu_profile: false        # Enable CPU profiling
  auto_discover_build_tags: true       # Detect build tags from //go:build constraints
  auto_discover_build_tags_exclude:    # Tags to skip during auto-discovery
    - mage
    - windows
  combine_build_tags: true             # Run all discovered tags in one test pass (see below)
```

### Build Tag Auto-Discovery

When `auto_discover_build_tags` is enabled, mage-x scans `//go:build`
constraints in the source tree and runs the discovered tags automatically (tags
in `auto_discover_build_tags_exclude` are skipped). The same build tags apply
to tests (`magex test`, `test:unit`, `test:short`, `test:race`, `test:cover`,
`test:coverrace`), fuzz tests (`test:fuzz`, `test:fuzzshort`), and benchmarks
(`magex bench`, `test:benchshort`, and the `bench:*` commands).

The `ignore` tag is never discovered, whatever `auto_discover_build_tags_exclude`
holds. `//go:build ignore` (or `// +build ignore`) keeps a file out of every
build, typically a generator program run by `//go:generate go run gen.go`.
Passing `-tags ignore` would compile every such file, including the standard
library's own generators, and fail with errors like
`found packages main (gengoarch.go) and goarch`.

`tags` is always applied as well: the discovered tags are merged with it. With
`tags: "integration"` and a discovered `unit` tag, the tests run with
`-tags unit,integration`.

`combine_build_tags` controls how those tags are executed:

- **`true` (default):** all discovered tags run in a single `go test -tags a,b,c`
  pass. Go build tags are additive, so the untagged suite compiles alongside
  every tagged file and runs **once** — avoiding the re-run of the base suite
  for each tag.
- **`false`:** a separate pass per tag: a base pass with `tags`, then one pass
  per discovered tag merged with `tags`. Use this only when tags are mutually
  exclusive and cannot be enabled together.

With separate passes, fuzz tests and benchmarks behave like this:

- **Fuzz tests** list their targets once per pass, and each target is fuzzed
  once, with the tags of the first pass that lists it.
- **Benchmarks** run once per pass. `bench:save` and `bench:regression` append
  every pass's results to the one results file, each under a `# Build tags:`
  line. Profiles and traces (`bench:cpu`, `bench:mem`, `bench:profile`,
  `bench:trace`) get one file per pass, named after the pass's tags: `cpu.prof`
  becomes `cpu.base.prof` for the pass without tags, `cpu.unit.prof` for the
  `unit` pass, and `cpu.unit_integration.prof` for a pass with several tags.
  With a single pass the file names do not change.

If `go test -list` fails for a fuzz package under every pass, `test:fuzz` skips
the package with a warning that shows the first line of go's error, such as
`build constraints exclude all Go files` or a compile error.

### Test Types

Different test configurations for different scenarios:

```yaml
# Unit tests only
test:
  timeout: 300
  coverage: true
  tags: ""

# Integration tests
test:
  timeout: 1200
  coverage: false
  tags: "integration"

# Performance tests
test:
  timeout: 600
  bench_time: "30s"      # Default for environment variable fallback
  mem_profile: true
  cpu_profile: true

# With parameters (preferred approach):
# magex bench time=30s cpu-profile=cpu.prof mem-profile=mem.prof
```

## ⚡ Benchmark Configuration

MAGE-X supports benchmark timing through both configuration files and command-line parameters. **Parameters are the preferred approach** for better CLI usability:

### Parameter-Based Timing (Recommended)

```bash
# Quick benchmarks for CI/fast feedback
magex bench time=50ms

# Standard benchmarks
magex bench time=100ms

# Comprehensive benchmarks
magex bench time=10s

# Multiple parameters
magex bench time=5s count=3

# Profiling benchmarks
magex bench:cpu time=30s profile=cpu-profile.out
magex bench:mem time=2s profile=mem-profile.out
magex bench:profile time=10s cpu-profile=cpu.prof mem-profile=mem.prof

# Benchmark comparison
magex bench:compare old=baseline.txt new=current.txt

# Regression testing
magex bench:regression time=5s update-baseline=true
```

### Configuration File Fallback

For backward compatibility, you can still configure default timing in `.mage.yaml`:

```yaml
test:
  bench_time: "10s"  # Default when no time parameter is provided
```

### Parameter-Only Configuration

Benchmark timing is configured using parameters only:

```bash
magex bench time=10s          # Standard benchmarks
magex bench time=50ms         # Quick benchmarks
magex bench:cpu time=30s      # CPU profiling
```

**Priority Order**: Parameter > Config File > Default (10s)

## 📊 Analytics Configuration

Configure analytics and metrics collection:

```yaml
analytics:
  enabled: true              # Enable analytics
  sample_rate: 0.1          # Sample rate (0.0-1.0)
  retention_days: 30        # Data retention period
  export_formats:           # Export formats
    - json
    - csv
    - prometheus
  endpoints:               # Analytics endpoints
    metrics: "https://metrics.example.com/api/v1"
    events: "https://events.example.com/api/v1"
  batch_size: 100          # Batch size for exports
  flush_interval: 60       # Flush interval in seconds
```

### Privacy and Compliance

Analytics configuration supports privacy-focused settings:

```yaml
analytics:
  enabled: true
  sample_rate: 0.01          # Low sampling for privacy
  retention_days: 7          # Short retention
  anonymize_data: true       # Anonymize personal data
  respect_dnt: true          # Respect Do Not Track
```

## 🛡️ Security Configuration

Configure security scanning and policies:

```yaml
security:
  enable_vuln_check: true    # Enable vulnerability checking
  skip_vuln_check:          # Skip specific vulnerabilities
    - "GO-2021-0001"
    - "GO-2022-0001"
  required_checks:          # Required security checks
    - gosec
    - govulncheck
    - staticcheck
  policy_file: ".security-policy.yaml"  # Security policy file
  enable_code_scan: true    # Enable code scanning
  enable_secret_scan: true  # Enable secret scanning
```

### Security Policy File

Create a `.security-policy.yaml` file:

```yaml
# .security-policy.yaml
vulnerabilities:
  severity_threshold: "MEDIUM"  # Minimum severity to fail
  max_age_days: 30             # Maximum age for vulnerabilities

secrets:
  patterns:
    - "api[_-]?key"
    - "secret[_-]?key"
    - "password"
  exclude_files:
    - "*.test"
    - "testdata/**"

code_quality:
  complexity_threshold: 10
  duplication_threshold: 0.1
```

## 🚀 Deployment Configuration

Configure deployment strategies and hooks:

```yaml
deploy:
  strategy: "rolling"        # Deployment strategy
  environment: "production"  # Target environment
  variables:                # Environment variables
    ENV: "prod"
    LOG_LEVEL: "info"
    DATABASE_URL: "postgres://..."
  hooks:                    # Deployment hooks
    pre_deploy:
      - "mage test:default"
      - "mage lint:default"
      - "mage security:check"
    post_deploy:
      - "mage health:check"
      - "mage smoke:test"
    on_failure:
      - "mage rollback"
      - "mage notify:failure"
    on_success:
      - "mage notify:success"
      - "mage update:metrics"
  rollback:                 # Rollback configuration
    enabled: true
    max_versions: 5
    auto_rollback: true
    health_check_url: "https://api.example.com/health"
    health_check_retry: 3
```

### Deployment Strategies

Available deployment strategies:

- `rolling`: Rolling deployment (default)
- `blue_green`: Blue-green deployment
- `canary`: Canary deployment
- `immediate`: Immediate deployment

## 🌍 Environment Variables

Override any configuration using environment variables:

### Project Variables
```bash
export MAGE_X_PROJECT_NAME="my-project"
export MAGE_X_PROJECT_VERSION="v1.0.0"
export MAGE_X_PROJECT_DESCRIPTION="My project"
```

### Build Variables
```bash
export MAGE_X_BUILD_GO_VERSION="1.24"
export MAGE_X_BUILD_PLATFORM="linux/amd64"
export MAGE_X_BUILD_CGO_ENABLED="false"
export MAGE_X_BUILD_OUTPUT_DIR="dist"
export MAGE_X_BUILD_BINARY="myapp"
export MAGE_X_BUILD_TIMEOUT="5m"   # Per-invocation timeout for `go build`/`go run` (default 5m)
export MAGE_X_INSTALL_DIR="$HOME/.local/bin"   # where `build:dev` installs (default: GOBIN, else GOPATH/bin)
```

> **`MAGE_X_BUILD_TIMEOUT`** caps how long a single `go build` (or `go run`) invocation
> may run before it is canceled. It accepts any [Go duration string](https://pkg.go.dev/time#ParseDuration)
> (e.g. `90s`, `10m`); `0` means no limit, and invalid or empty values fall back to the
> 5-minute default.
> Raise it when warming a cold build cache for a large dependency tree — for example
> `magex build:prebuild` with low parallelism on a constrained CI runner, where a
> single batch can otherwise exceed the default and be killed mid-compile.

> **`MAGE_X_INSTALL_DIR`** (or `build.install_dir` in `.mage.yaml`) controls where
> `magex build:dev` installs the binary. By default `go install` writes to `GOBIN`
> (or `GOPATH/bin`); set this to install where your `PATH` prefers — e.g.
> `~/.local/bin` — so a freshly built dev binary is not shadowed by an older
> release install earlier on `PATH`. Supports `~` and `$VAR` expansion. When empty,
> the default behavior is unchanged.

### Test Variables
```bash
export MAGE_X_TEST_TIMEOUT="10m"       # `go test -timeout`: limit for each package's test binary (default 10m)
export MAGE_X_TEST_RUN_TIMEOUT="30m"   # limit for one whole `go test` command, every package included (0 = no limit)
export MAGE_X_TEST_COVERAGE="true"
export MAGE_X_TEST_RACE="false"
export MAGE_X_TEST_PARALLEL="4"
export MAGE_X_AUTO_DISCOVER_BUILD_TAGS="true"
export MAGE_X_AUTO_DISCOVER_BUILD_TAGS_EXCLUDE="mage,windows"
export MAGE_X_AUTO_DISCOVER_BUILD_TAGS_COMBINE="true"   # false = one test pass per tag
export MAGE_X_TEST_EXCLUDE_MODULES="module1,module2"
export MAGE_X_TEST_COVERPKG="./..."
```

> **`MAGE_X_TEST_RUN_TIMEOUT`** (or `test.run_timeout` in `.mage.yaml`) limits one whole
> `go test` command. magex runs one for each module and build tag pass, and each covers
> every package of its module. It accepts any
> [Go duration string](https://pkg.go.dev/time#ParseDuration); `0` means no limit, and an
> invalid value fails the standard test commands before anything runs. When it is unset, the
> limit is 10 minutes, or 5 minutes more than the command's own `-timeout` when that is
> longer. In CI mode there is no limit when it is unset, only the CI job's own.
>
> `MAGE_X_TEST_TIMEOUT` is a different limit: `go test`'s own `-timeout`, which applies to
> each package's test binary separately and ends a test that hangs with its stack. So a
> large suite on a busy machine can pass 10 minutes with no package near its own limit:
> raise `MAGE_X_TEST_RUN_TIMEOUT` for that, and leave `MAGE_X_TEST_TIMEOUT` as it is.
> Fuzz runs work out their own limits from the fuzz time.

> **`MAGE_X_TEST_COVERPKG`** (or `test.coverpkg` in `.mage.yaml`) sets the `-coverpkg`
> flag for the coverage runs (`magex test:cover` and `magex test:coverrace`). It is a
> comma-separated list of package patterns; the value replaces `test.coverpkg` from
> `.mage.yaml`. Coverage tests run inside each module's directory, so `./...` means
> every package in that module, and a package gets coverage from the tests of any
> package that runs its code, not only its own tests. Full import-path patterns such as
> `github.com/org/repo/internal/...` also work. When unset or empty, the
> `.mage.yaml` value is used, and with neither set `-coverpkg` is not passed.

### Format Variables
```bash
export MAGE_X_FORMAT_EXCLUDE_PATHS="vendor,node_modules,.git,.idea,.vscode,package-lock.json"
```

> **`MAGE_X_FORMAT_EXCLUDE_PATHS`** is a comma-separated list of directories and files
> that `magex format` skips when it discovers Go, YAML, and JSON files. It defaults to
> `vendor,node_modules,.git,.idea,.vscode`; setting it replaces the default, so repeat any
> default entries you still want. Each entry is a name or a glob in
> [`path.Match`](https://pkg.go.dev/path#Match) syntax:
>
> - An entry without a slash matches a directory or file name at any depth, e.g. `vendor`,
>   `package-lock.json`, or `*.min.json`.
> - An entry with a slash matches a path relative to the project root, e.g.
>   `docs/generated` or `testdata/*.json`.
>
> An excluded directory is skipped along with everything beneath it.

> **JSON formatting** (part of `magex format:fix`) re-indents files with four spaces and
> changes nothing else: key order, number literals, and string escapes are kept as
> written. Files that are already formatted are not rewritten, and
> rewritten files keep their permissions.

### Command Precedence Variables
```bash
export MAGE_X_PREFER_BUILTINS="true"   # run built-in commands even when the magefile defines a target of the same name
```

> **`MAGE_X_PREFER_BUILTINS`** decides which command runs when the repository's magefile
> (`magefile.go` or `magefiles/`) defines a target with the same name as a built-in command,
> such as `Deps.Update` for `magex deps:update`. By default the repo target runs, through
> `mage`, and magex prints one warning line on stderr. Set this to `true` (also `1`, `yes`,
> or `on`, in any case) to run the built-in command instead, with no warning, as magex did
> before v1.32.0. Unset, empty, `false`, or unrecognized values keep repo targets first.
> The env files magex loads at startup override the shell environment, so set it in one of
> them: `.github/env/90-project.env` for the repository, CI included, or
> `.github/env/99-local.env` for your machine only (skipped when `CI=true`); prefixing a single
> call (`MAGE_X_PREFER_BUILTINS=true magex <command>`) works only when no env file sets it. See
> [Overriding a Built-in Command](MAGEX_BINARY.md#overriding-a-built-in-command).

### Security Variables
```bash
export MAGE_X_SECURITY_ENABLE_VULN_CHECK="true"
export MAGE_X_SECURITY_ENABLE_CODE_SCAN="true"
export MAGE_X_SECURITY_POLICY_FILE=".security-policy.yaml"
```

### CI Check Tool Variables
```bash
export MAGE_X_SQUAWK_VERSION="v2.74.0"              # squawk release to use (default v2.74.0)
export MAGE_X_SQUAWK_SHA256_LINUX_AMD64="<sha256>"  # sha256 of that release's asset, one variable per OS/arch
export MAGE_X_OASDIFF_VERSION="v1.42.0"             # oasdiff module version for go install (default v1.42.0)
export MAGE_X_VACUUM_VERSION="v0.43.0"              # vacuum module version for go install (default v0.43.0)
export MAGE_X_BASE_REF="origin/main"                # comparison base for change-based checks (default: detected)
```

> **Pinned tools.** The opt-in CI checks (Postgres-backed tests, migration lint and
> apply, OpenAPI diff and lint, generated-code checks) run third-party tools that magex
> installs itself at exact versions and runs by absolute path, never from `PATH`.
> Versions must be exact `vMAJOR.MINOR.PATCH` values; `latest`, ranges, and versions
> without the leading `v` are rejected.
>
> - **Prebuilt binaries** (`squawk`) are downloaded over HTTPS only (redirects included)
>   and accepted only when their sha256 matches the pin. magex ships pins for the default version on
>   `linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`, and `windows/amd64`.
>   To use another version, set `MAGE_X_SQUAWK_VERSION` together with
>   `MAGE_X_SQUAWK_SHA256_<OS>_<ARCH>` for every platform you run on, for example
>   `MAGE_X_SQUAWK_SHA256_LINUX_AMD64` and `MAGE_X_SQUAWK_SHA256_DARWIN_ARM64`; GitHub
>   shows each release asset's sha256 digest on the release page. A version override
>   without its sha256 fails with the name of the variable to set. A sha256 variable
>   also replaces the shipped pin when the version is the default.
> - **Go tools** (`oasdiff`, `vacuum`) are installed with `go install <module>@<version>`,
>   so their integrity comes from the Go checksum database. magex never disables it,
>   and it warns when `GOSUMDB=off` or when a `GONOSUMDB` pattern (or `GOPRIVATE`, its
>   default) covers the tool's module. Each install runs into a temporary directory for
>   the go command's own platform (`go env GOHOSTOS GOHOSTARCH`), with a job's
>   cross-compilation settings (`CC`, `CXX`, `CGO_*`, `GOFLAGS`, and levels such as
>   `GOAMD64` or `GOARM`) cleared, so a job that cross-compiles, with or without cgo,
>   still gets a tool it can run. The binary is moved into the cache only after its
>   embedded build information shows it was built from the pinned package and version.
>   A cached Go tool is checked the same way before each use and reinstalled if it
>   names another package or version (for example a corrupted cache restore); if its
>   build information cannot be read at all, the run fails and names the file to
>   delete instead of discarding a tool that may be fine. That check is not a signature.
> - **Cache.** Each version is installed once under `<user cache dir>/magex/`:
>   `tools/<name>/<version>/<binary>` for prebuilt binaries and
>   `gotools/<module path>@<version>/<binary>` for Go tools (with uppercase letters
>   written as `!` plus the lowercase letter, as in the Go module cache). The user cache dir is
>   `$XDG_CACHE_HOME` or `~/.cache` on Linux, `~/Library/Caches` on macOS, and
>   `%LocalAppData%` on Windows, so a GitHub Actions workflow on Linux can keep tools
>   between runs by caching `~/.cache/magex` with `actions/cache`. A cached prebuilt
>   binary is re-verified against its sha256 every time it is used: a copy that does not
>   match (for example a corrupted or tampered cache restore), or a symlink or directory
>   in its place, is deleted and downloaded once more, and the run fails if the new
>   download does not match either. Temporary files left by an interrupted download or
>   install are removed after an hour.

> **`MAGE_X_BASE_REF`** sets the commit that change-based checks compare `HEAD`
> against. It accepts any branch, tag, or commit; when it shares history with `HEAD`,
> their merge-base is used, so a branch name means "the changes since this branch
> forked". An invalid value is an error. When it is unset, magex looks for a base in
> this order:
>
> 1. GitHub `pull_request` events: `origin/<GITHUB_BASE_REF>` (or the base commit
>    recorded in the event when that branch was not fetched), then its merge-base
>    with `HEAD`. `pull_request_target` events skip this step, because their
>    checkout is the base branch rather than the pull request.
> 2. GitHub `merge_group` events: `merge_group.base_sha` from the event payload, then
>    its merge-base with `HEAD`.
> 3. GitHub `push` events: the `before` commit from the event payload, unless the push
>    created the branch or that commit is not in the local clone, then its merge-base
>    with `HEAD`, so a force push is compared with the history it kept rather than
>    reporting the dropped commits as reverted.
> 4. Local clones: the default branch from `origin/HEAD`, then its merge-base with
>    `HEAD`.
>
> When none applies, checks that depend on a base either check everything or skip with
> a notice. magex never fetches, so CI checkouts need enough history for the base to
> exist, for example `actions/checkout` with `fetch-depth: 0`.
>
> Change-based checks never read a file through a symlink or inside `.git`: changed
> paths that are symlinks or submodules are left out, glob patterns never match or
> descend into symlinks, patterns that name `.git` (in any case) are rejected and
> wildcards never enter it, and files are read only when no part of their path below
> the repository root is a symlink or `.git`. A pull request therefore cannot make a
> check print another file, such as `.git/config` with the checkout's credentials. This
> covers the files magex reads itself; the tools a check runs resolve references their
> own way (oasdiff, for example, follows external `$ref`s, including symlinks, absolute
> paths, and URLs).

> **Command settings.** Settings that hold a command line, such as the command a
> database check uses to apply migrations, are run directly and never through a shell.
> The line is split the way a POSIX shell splits words: spaces, tabs, and newlines
> separate arguments; `'single quotes'` keep everything literally; `"double quotes"`
> keep everything except `\"`, `\\`, and `\$`; outside quotes a backslash escapes only
> whitespace, quotes, `\`, and `$` (so `C:\tools\migrate.exe` stays as written), and a
> backslash at the end of a line continues the command on the next line. Put a Windows
> path with spaces in single quotes (`'C:\Program Files\tool\migrate.exe'`); a UNC path
> needs its leading backslashes doubled (`\\\\server\share\migrate.exe`) or single
> quotes, and inside double quotes a path must not end in a backslash.
> `$NAME` and `${NAME}` are replaced by the variable's value from the environment the
> command receives, outside quotes and inside double quotes, for example
> `migrate -path db/migrations -database ${DATABASE_URL} up`. A value is never split:
> each argument stays one argument even when the value contains spaces. As in a shell,
> an unquoted reference to an empty variable that forms a whole argument is dropped, so
> `migrate ${MIGRATE_FLAGS} up` works with `MIGRATE_FLAGS` empty, while
> `"${MIGRATE_FLAGS}"` passes an empty argument. `$$` is a literal `$`, single quotes
> and `\$` prevent expansion, any other `${...}` form is rejected, and a reference to an
> unset variable is an error that names it. Because no shell runs the line, characters
> such as `;`, `&`, `|`, `<`, `>`, `` ` ``, and `$(` have no special meaning and reach
> the program as written, so `psql -c "select 1; select 2"` and URLs containing `&`
> work; there are no pipes, command chains, or redirection. Arguments must be valid
> UTF-8 without control characters other than tab. A command cannot start with a
> `NAME=value` assignment such as `PGPASSWORD=${DB_PASSWORD} psql`: set environment
> variables in the env files, not in the command. Error messages name the command by
> its first word as written in the setting and never repeat an argument or an expanded
> value, which may be a secret.
>
> When the program is an interpreter, such as `sh -c` or `psql -c`, a value magex
> expands becomes part of the code that program runs. Let the inner program read the
> variable instead, for example `sh -c 'migrate -database "$DATABASE_URL" up'` (single
> quotes keep magex from expanding it), and never put CI-provided pull request data,
> such as branch names or titles, into a command.
>
> In `.github/env/*.env` files and other env files, single-quote command values, for
> example `MAGE_X_GENERATE_COMMAND='go run ./cmd/gen -o ${OUT_DIR}'`: env file loaders
> commonly expand an unquoted `${...}` when the file is loaded, before magex sees the
> value, and keep single-quoted values literally, so magex expands the reference when
> the command runs.

### Code Generation Variables
```bash
export MAGE_X_GENERATE_COMMAND="magex generate"   # command generate:check runs, without a shell (default: magex generate)
export MAGE_X_GENERATE_TOOLS=""                   # exact module@vX.Y.Z generators to install first (default: none)
export MAGE_X_GENERATE_DIFF_LINES="200"           # diff lines generate:check prints on drift (default 200; 0 prints none)
export MAGE_X_GENERATE_TIMEOUT="10m"              # generate: limit per module; generate:check: limit for the whole command (default 10m; 0 = no limit)
```

> **`magex generate`** runs `go generate ./...` in every Go module of the repository, so
> nested modules are covered too (`./...` stops at a nested `go.mod`). Run from a
> subdirectory, it works on the module that contains that directory (the directory of
> `go env GOMOD`) and the modules nested in it, so running it in `pkg/` regenerates the
> whole module rather than nothing; outside any module it starts from the current
> directory. Like the Go
> tooling, it skips modules and `//go:generate` lines under `vendor`, `testdata`, and
> directories whose names start with `_` or `.` (such as `_examples` or `.github`), so
> test fixtures are not regenerated. It runs only in modules that contain a directive,
> which it recognizes the way `go generate` does: a line that starts with
> `//go:generate` followed by a space or tab, so a mention in a comment or string does
> not count. It passes the build tags from `build.tags` or
> `MAGE_X_BUILD_TAGS`, skips modules listed in `test.exclude_modules` or
> `MAGE_X_TEST_EXCLUDE_MODULES` as `test` and `lint` do (so an excluded module is
> neither generated nor checked by `generate:check`), and adds `-v`, which lists every
> file processed, only in verbose mode (`magex -v`, `MAGE_X_VERBOSE`, or `build.verbose`).
> `MAGE_X_GENERATE_TIMEOUT` limits each `go generate` run, that is each module, and also
> applies to `build:generate`; an invalid value fails `magex generate` before anything
> runs. `magex generate:all` does the same as `magex generate`.

> **`magex generate:check`** verifies that committed generated code is up to date:
>
> 1. It refuses to start unless the working tree is clean (`git status --porcelain
>    --untracked-files=all` prints nothing) and lists the files to commit, stash, or
>    discard.
> 2. It runs `MAGE_X_GENERATE_COMMAND` directly, without a shell, at the repository root
>    (`git rev-parse --show-toplevel`), so the check covers the whole repository from any
>    subdirectory. `MAGE_X_GENERATE_TIMEOUT` limits the whole command, however many
>    modules it generates, and is passed to the command's environment so a child
>    `magex generate` limits each of its modules with it too. When that child finds no Go
>    module to generate, the check fails instead of passing without generating anything.
>    The value follows the **Command settings**
>    rules above: it is split like shell words, `$NAME` and `${NAME}` expand from the
>    environment the command gets (an unset variable fails the check before anything
>    runs), and shell syntax such as `&&` reaches the program as plain arguments. A
>    command that starts with `magex` after expansion runs the magex binary performing
>    the check, so the same version generates and checks, and that magex resolves
>    `generate` exactly as when you run `magex generate` yourself. When the check runs
>    inside another program, such as a compiled magefile that calls `Generate.Check`,
>    `magex` is taken from `PATH` instead, and the check fails before installing tools
>    or generating anything if it is not there.
> 3. Any file the command modified, added (untracked), or deleted fails the check, whether
>    or not the command staged it. Each gets an error annotation titled
>    `generated code drift` (the first 200 files, then one annotation counting the rest),
>    followed by `git diff --stat` (also the first 200 files) and the diff against `HEAD`,
>    capped at `MAGE_X_GENERATE_DIFF_LINES` lines and 256 KiB with a count of the lines
>    left out. In GitHub Actions the file list and the capped diff also go to the step
>    summary, and a passing run adds a one-line summary. A failing run exits non-zero
>    and ends with ``run `magex generate` and commit the result``, with your command in
>    place of `magex generate` when `MAGE_X_GENERATE_COMMAND` is set.
>
> The regenerated files are left in place, so after a local failure the fix is ready to
> review and commit. When the generation command itself fails or times out, its partial
> output is not something to commit: the check lists the files it left changed and prints
> `git restore` and `git clean` commands that discard exactly those files. The commands
> name every path (split into several commands for long lists) and never a directory or
> the whole repository, so files whose local edits git status does not show, such as
> files marked `assume-unchanged`, are left alone. The git index is never changed:
> untracked files appear in the diff through a temporary copy of it. Invalid settings
> fail before anything runs, naming the variable.

> **Generator tools.** Prefer `tool` directives in `go.mod` (Go 1.24 and later) for the
> generators your `//go:generate` lines run: `go get -tool golang.org/x/tools/cmd/stringer@v0.30.0`,
> then `//go:generate go tool stringer -type=Kind`. The version is pinned in `go.mod`,
> verified by `go.sum`, and identical for every developer and CI run, with no magex
> setting involved. When that is not an option, list the generators in
> `MAGE_X_GENERATE_TOOLS`, separated by commas or spaces. Each entry must pin an exact
> version, `module/path/cmd/tool@vX.Y.Z`; `latest`, branch names, and ranges are
> rejected. magex installs each with `go install` into its own versioned directory under
> the user cache dir (see **Pinned tools** above) and puts those directories first on
> `PATH` for the generation command only, so the magex process and later steps are not
> affected.

### OpenAPI Check Variables
```bash
export MAGE_X_OPENAPI_SPECS="api/**/*.yaml,api/**/*.yml,api/**/*.json"  # globs that locate OpenAPI specs (default shown)
export MAGE_X_OPENAPI_BASE="pr-base"                                     # comparison base: pr-base or last-tag (default pr-base)
export MAGE_X_OPENAPI_ALLOW_BREAKING_PRE_V1="true"                       # allow breaking changes while the base info.version is below 1.0.0
export MAGE_X_OPENAPI_ALLOW_BREAKING_ON_MAJOR="true"                     # allow breaking changes when info.version gains a major version
export MAGE_X_OPENAPI_ALLOW_BREAKING_ON_PATH_VERSION="true"              # allow breaking changes when the path family gains a /vN version
export MAGE_X_OPENAPI_IGNORE_FILE=""                                     # oasdiff ignore file (default: .oasdiff-ignore when it exists)
export MAGE_X_OPENAPI_LINT_RULESET=""                                    # vacuum/Spectral ruleset (default: .vacuum.yaml, else .spectral.yaml, else recommended)
export MAGE_X_OPENAPI_LINT_FAIL_SEVERITY="error"                         # error, warn, info, hint, or none (default error)
```

> See [OpenAPI Checks](#openapi-checks) for what each setting does and how the
> breaking-change allow rules work.

### PostgreSQL Variables
The `postgres:*` commands run tests against a disposable PostgreSQL database. Every
setting is optional; an unset or blank variable takes its default. Invalid values stop
the command with an error that names the variable. The settings can also live in the
`.github/env/*.env` files magex loads at startup, which is why the two durations accept
plain seconds as well as Go durations.

| Variable                          | Default                                                                                 | Meaning                                                                                                                                    |
|-----------------------------------|-----------------------------------------------------------------------------------------|--------------------------------------------------------------------------------------------------------------------------------------------|
| `MAGE_X_POSTGRES_IMAGE`           | `postgres:18.7@sha256:64c8b0d31e4ab6ea665e8426ea406a94bf52de3c05b3a4a8bf713704eefa9328` | Image `postgres:up` runs. Must be an image reference; magex warns when it has no `@sha256:` digest.                                        |
| `MAGE_X_POSTGRES_DB`              | `test`                                                                                  | Database the tests use.                                                                                                                    |
| `MAGE_X_POSTGRES_USER`            | `test`                                                                                  | Role that owns it.                                                                                                                         |
| `MAGE_X_POSTGRES_PASSWORD`        | `test`                                                                                  | Its password: a fixed test credential, not a secret.                                                                                       |
| `MAGE_X_POSTGRES_PORT`            | `5432`                                                                                  | Host port on `127.0.0.1` (1-65535).                                                                                                        |
| `MAGE_X_POSTGRES_EXTENSIONS`      | (none)                                                                                  | Comma-separated extensions, created in order with `CREATE EXTENSION IF NOT EXISTS "<name>"`.                                               |
| `MAGE_X_POSTGRES_INIT_SQL`        | (none)                                                                                  | Comma-separated SQL files, relative to the repository root, run in order. Missing files and symlinks are errors.                           |
| `MAGE_X_POSTGRES_INITDB_ARGS`     | (none)                                                                                  | Passed to the `postgres:up` container as `POSTGRES_INITDB_ARGS`, e.g. `--encoding=UTF8 --locale=C`.                                        |
| `MAGE_X_POSTGRES_URL_ENV`         | `DATABASE_URL`                                                                          | Variable that receives the connection URL.                                                                                                 |
| `MAGE_X_POSTGRES_HEALTH_RETRIES`  | `10`                                                                                    | Readiness checks before giving up (1-1000).                                                                                                |
| `MAGE_X_POSTGRES_HEALTH_INTERVAL` | `2s`                                                                                    | Pause between readiness checks: whole seconds (`2`) or a Go duration (`2s`, `500ms`).                                                      |
| `MAGE_X_POSTGRES_HEALTH_TIMEOUT`  | `5s`                                                                                    | Time limit of one readiness check: whole seconds (`5`) or a Go duration (`5s`); above zero.                                                |
| `MAGE_X_POSTGRES_CONTAINER`       | (none)                                                                                  | Existing container that `postgres:setup` and the SQL steps run `pg_isready` and `psql` in with `docker exec`, e.g. a CI service container. |

```bash
export MAGE_X_POSTGRES_EXTENSIONS="pgcrypto,uuid-ossp"
export MAGE_X_POSTGRES_INIT_SQL="db/schema.sql,db/seed.sql"
export MAGE_X_POSTGRES_PORT="55432"            # when 5432 is taken by a local server
```

> **Connection URL.** The URL is
> `postgres://<user>:<password>@127.0.0.1:<port>/<db>?sslmode=disable`, with the user
> and password URL-escaped. `postgres:up` and `postgres:setup` export it under
> `MAGE_X_POSTGRES_URL_ENV`: in GitHub Actions they append it to `GITHUB_ENV` for later
> steps; elsewhere they print `export DATABASE_URL='...'` as the only line on stdout,
> with all progress on stderr, so `eval "$(magex postgres:up)"` sets it in a POSIX shell.
> Don't add `-v` to that command (it prints a banner on stdout); on Windows, use
> `postgres:test`. `postgres:test` passes the URL straight to the test run instead.
>
> **Env files.** magex loads `.env`, `.env.local`, and `.github/env/*.env` at startup,
> and their values replace the process environment. When one of them sets
> `MAGE_X_POSTGRES_URL_ENV` to another value, `postgres:up` and `postgres:setup` warn,
> because a later `magex test` (locally, or in a later CI step) would see the file's
> value instead of the exported one. Use `postgres:test`, list the variable in
> `MAGE_X_ENV_PRESERVE` (below), or remove it from the file. `postgres:test` lists it
> in `MAGE_X_ENV_PRESERVE` for the test run itself.
>
> **Names.** The database and user may contain letters, digits, `_`, and `-` and must
> start with a letter or `_` (at most 63 characters). Extension names are lowercase
> letters, digits, `_`, and `-` (so `uuid-ossp` works) and are always double-quoted in
> SQL. `MAGE_X_POSTGRES_URL_ENV` must be a variable name that `ExportEnv` accepts (not
> `PATH`, not `GITHUB_*`, and so on).

> **Local workflow.** Run `magex postgres:test` to start PostgreSQL, run `magex test`
> with the URL set, and remove the container afterwards, even when the tests fail or
> are interrupted. It exits with status 1 when the tests or the setup fail.
> `target=test:race` (any `test` or `test:<name>` target) changes the test target,
> `keep=true` leaves the container running, and every other argument goes to the test
> target. `postgres:test` removes only a container it created: when it reuses one, for
> example from a running `postgres:up` session, it leaves it running. It runs the magex
> binary itself when that is what is running, else `magex` from `PATH`, and it refuses
> to run inside another `postgres:test` (`MAGE_X_POSTGRES_TEST_RUNNING`). Arguments for
> the test target are passed as written (they only must not contain control
> characters), so `-run 'Test/a>b'` works. For a longer session run
> `eval "$(magex postgres:up)"`, run your tests, and finish with `magex postgres:down`.
>
> **Limitation:** concurrent `postgres:test` runs in one checkout share one container
> (each checkout gets its own), and the run that created it removes it when its own
> tests finish, possibly while the other run's tests still use it. Pass `keep=true` to
> such runs, or use separate checkouts.
>
> **The `postgres:up` container** is named `magex-pg-<first 12 hex digits of the
> sha256 of the repository path>`, where the repository is the directory magex runs
> in, and is labeled `magex.owner=magex`. It publishes PostgreSQL on `127.0.0.1` only
> and puts a tmpfs on `/var/lib/postgresql` and on every `VOLUME` the image declares
> (PostgreSQL 18 declares `/var/lib/postgresql`; 17 and older declare
> `/var/lib/postgresql/data`), so no disk-backed volume is created, nothing is written
> to disk, and nothing is reachable from the network.
>
> **One run at a time.** `postgres:up`, `postgres:down`, the cleanup of
> `postgres:test`, and `postgres:setup` without `MAGE_X_POSTGRES_CONTAINER` hold a lock
> file named after the container under `<user cache dir>/magex/locks/` while they
> work on it (flock on Linux and macOS, `LockFileEx` on Windows; the operating system
> releases it if magex is killed). A second run prints
> `Waiting for another magex run (pid N since T) to finish setting up magex-pg-…` and
> waits up to 15 minutes. So when two runs start together, the first creates and fully
> sets up the container, including the init SQL, and the second then reuses it.
>
> Inside the lock, `postgres:up` reuses the container when it is running, not paused,
> with the same settings: the image, database, user, password, port,
> `MAGE_X_POSTGRES_INITDB_ARGS`, extensions, and the contents of the init SQL files, and
> when the run that created it recorded that its setup finished (a `<name>.ready` file
> next to the lock, holding the container id). On reuse it does not run the init SQL
> again. When any of those changed, or the container is stopped, paused, only created,
> or its setup never finished (all left by a run that was killed), it removes it and
> starts a fresh one: it pulls the image if needed, runs `docker create` and
> `docker start`, and addresses the container by id from then on. Before releasing the
> lock it checks that the name still points at that container. A new container whose
> start or setup fails is removed by id, so the next `postgres:up` starts clean.
> `postgres:up` and `postgres:down` refuse to touch a container with that name that
> magex did not create, and `postgres:down` never removes `MAGE_X_POSTGRES_CONTAINER`.
>
> **`postgres:setup`** prepares a server that is already running:
>
> 1. It waits until PostgreSQL accepts TCP connections, with up to
>    `MAGE_X_POSTGRES_HEALTH_RETRIES` checks. When a container is known
>    (`MAGE_X_POSTGRES_CONTAINER`, else a running `postgres:up` container with the
>    current settings), each check runs `docker exec <container> pg_isready -h
>    127.0.0.1 -p 5432` and then probes `127.0.0.1:<port>` from this machine, which
>    catches a missing `ports:` mapping or a Docker daemon on another host. Otherwise it
>    runs `pg_isready` from `PATH` against `127.0.0.1:<port>`, or, without it, sends a
>    PostgreSQL SSLRequest to `127.0.0.1:<port>` and waits for the server's one-byte
>    answer (a bare TCP connect would succeed against Docker's port proxy before
>    PostgreSQL listens). That last fallback can report ready a moment before the
>    server accepts connections, because PostgreSQL answers an SSLRequest while still
>    starting up; install `pg_isready` or set `MAGE_X_POSTGRES_CONTAINER` to avoid it.
>    On timeout the error shows the last check's output and, for a container, the end
>    of its logs.
> 2. It creates the extensions and runs the init SQL files with `psql` and
>    `ON_ERROR_STOP=1`: `docker exec -i <container> psql` when a container is known,
>    else `psql` from `PATH`. With extensions or init SQL to run and neither available,
>    it fails before waiting and says how to fix it.
> 3. It exports the URL as described above.
>
> **Trust.** Init SQL files, like the scripts the `ExecSQL` helper runs for other
> checks, are psql scripts, not plain SQL: psql meta-commands such as `\!`,
> `\copy ... PROGRAM`, and `\o |command` run programs wherever psql runs (inside the
> container, or on your machine for host psql). Treat them like the repository's code
> and never point these settings at untrusted files. Feeding the script on stdin only
> avoids quoting and length limits; it is not a sandbox. The scratch-database helper
> `DropDatabase` uses `DROP DATABASE ... WITH (FORCE)`, which needs PostgreSQL 13 or
> newer.
>
> In GitHub Actions, set `MAGE_X_POSTGRES_CONTAINER: ${{ job.services.postgres.id }}`
> on the `magex postgres:setup` step, give the service container the same
> `POSTGRES_DB`, `POSTGRES_USER`, and `POSTGRES_PASSWORD` as the settings above, and
> set `MAGE_X_POSTGRES_PORT` to the host port the service publishes.

### Env File Preservation
```bash
export MAGE_X_ENV_PRESERVE="DATABASE_URL,MAGE_X_POSTGRES_PORT"   # never replaced by env files (default: none)
```

> **`MAGE_X_ENV_PRESERVE`** is a comma-separated list of environment variables that
> the env files magex loads at startup (`.env`, `.env.local`, `.github/env/*.env`, and
> the other legacy files) must not replace. magex reads the list once, when it first
> loads env files: a listed variable that is set at that moment keeps its value through
> every later load; one that is not set is loaded from the files as usual, and every
> other variable keeps the normal precedence, where the files win. The list is read
> only from the environment: an env file cannot set or extend it. On Windows, names
> match regardless of case, like Windows environment variables.
> `postgres:test` adds its URL variable to the list for the tests it runs, and
> `migrations:apply` for the migrate command it runs. To pin a setting for one command:
>
> ```bash
> MAGE_X_ENV_PRESERVE=MAGE_X_POSTGRES_PORT MAGE_X_POSTGRES_PORT=55432 magex postgres:up
> ```

### Migration Variables
The `migrations:*` commands check SQL migration files: `migrations:lint` runs
[squawk](https://squawkhq.com) on them, and `migrations:apply` applies them to scratch
PostgreSQL databases. Unset or blank variables take their defaults, and invalid values
stop the command with an error that names the variable. Like every magex setting they
can live in the env files magex loads at startup (see [Environment Files](#environment-files));
values there replace the same variables from the process environment unless
`MAGE_X_ENV_PRESERVE` lists them. In an env file, single-quote a `MAGE_X_MIGRATE_COMMAND`
that refers to `${DATABASE_URL}`, so the reference expands when the command runs, against
the scratch database's URL, rather than when the file is loaded.

| Variable                             | Default                                | Meaning                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
|--------------------------------------|----------------------------------------|------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `MAGE_X_MIGRATION_PATHS`             | `db/migrations/**/*.sql`               | Comma-separated globs of the migration files, relative to the repository root. `**` matches any number of directories. Globs that match no file at all are a configuration error for `migrations:lint`; a release where they match nothing has no migrations to upgrade from.                                                                                                                                                                              |
| `MAGE_X_MIGRATION_LINT_CHANGED_ONLY` | `true`                                 | `migrations:lint` lints only the files added or modified since the comparison base. `false` lints every file, like the `all=true` parameter.                                                                                                                                                                                                                                                                                                               |
| `MAGE_X_SQUAWK_CONFIG`               | (none)                                 | squawk config file, relative to the repository root or absolute, passed as `--config`. A path that does not exist is an error. Unset, squawk finds `.squawk.toml` in the working directory or a parent directory itself.                                                                                                                                                                                                                                   |
| `MAGE_X_SQUAWK_PG_VERSION`           | (see meaning)                          | PostgreSQL version squawk lints for, passed as `--pg-version`, such as `18.7` or `17`. Unset: when the squawk config sets `pg_version`, no flag is passed and that value applies; otherwise the version comes from the `MAGE_X_POSTGRES_IMAGE` tag when the image is a `postgres` image (`postgres:18.7@sha256:…` gives `18.7`, `postgres:18` gives `18.0`).                                                                                               |
| `MAGE_X_MIGRATE_COMMAND`             | (none; required by `migrations:apply`) | Command that applies every pending migration to the database whose URL is in `MAGE_X_POSTGRES_URL_ENV` (default `DATABASE_URL`), for example `go run ./cmd/migrate up`. It runs without a shell; see [Writing a migrate command](#writing-a-migrate-command).                                                                                                                                                                                              |
| `MAGE_X_MIGRATE_BASE_REF`            | (the latest release tag)               | Branch, tag, or commit the upgrade check starts from. Unset, it is the highest `vX.Y.Z` tag reachable from the comparison base, or from `HEAD` when there is no base, ignoring tags on `HEAD` itself. The `base=<ref>` parameter overrides it.                                                                                                                                                                                                             |
| `MAGE_X_MIGRATE_TIMEOUT`             | `10m`                                  | Time limit of each run of the migrate command: a Go duration (`10m`, `90s`) or whole seconds (`600`); above zero.                                                                                                                                                                                                                                                                                                                                          |
| `MAGE_X_MIGRATE_SCHEMA_COMPARE`      | `true`                                 | After the fresh and upgrade phases pass, compare their schemas with `pg_dump`. `false` skips the comparison.                                                                                                                                                                                                                                                                                                                                               |
| `MAGE_X_MIGRATE_SCHEMA_EXCLUDE`      | (migration tools' tables)              | Comma-separated tables the schema comparison leaves out, as names (matched in every schema) or `schema.table`, with `*` and `?` wildcards. The default is the bookkeeping tables of common migration tools: `schema_migrations`, `goose_db_version`, `gorp_migrations`, `atlas_schema_revisions`, `flyway_schema_history`, `__diesel_schema_migrations`, `knex_migrations`, `knex_migrations_lock`, and `migrations`. Set it empty to compare every table. |

```bash
export MAGE_X_MIGRATION_PATHS="db/migrations/*.up.sql"      # lint only the up migrations
export MAGE_X_MIGRATE_COMMAND="go run ./cmd/migrate up"
export MAGE_X_MIGRATE_TIMEOUT="5m"
```

squawk itself is pinned like the other tools (`MAGE_X_SQUAWK_VERSION` and
`MAGE_X_SQUAWK_SHA256_<OS>_<ARCH>`, see [CI Check Tool Variables](#ci-check-tool-variables)),
and the comparison base comes from `MAGE_X_BASE_REF` or the CI event as described there.
`migrations:apply` connects with the [PostgreSQL Variables](#postgresql-variables).

> **`migrations:lint`** works in these steps:
>
> 1. It expands `MAGE_X_MIGRATION_PATHS`. When the globs match no file, it fails: an
>    enabled check that lints nothing is almost always a wrong path. Globs treat `\` as
>    a directory separator, like `/` (so Windows-style globs work), so on Linux and
>    macOS a file whose name contains a backslash is never matched; rename such files.
>    Nothing inside `.git` is ever matched, and a glob that reaches into `.git` is an
>    error.
> 2. It picks the files to lint. By default these are the files added or modified
>    between the comparison base and `HEAD`; deleted files are ignored, and a renamed
>    file counts as added. Only commits are compared, so commit a new migration (or use
>    `all=true`) to lint it locally. With `all=true`,
>    `MAGE_X_MIGRATION_LINT_CHANGED_ONLY=false`, or no comparison base, every file is
>    linted and the output says why. With a base and no changed migration, the check
>    passes with a notice that it was skipped.
> 3. It checks that each selected file name has no control characters (other characters,
>    such as `>` or `;`, are fine: no shell is involved) and that its content is UTF-8,
>    and fails naming the file otherwise.
> 4. It prints `Linting N migration file(s):` followed by one path per line, then runs
>    the pinned squawk with `--reporter=json`, `--no-error-on-unmatched-pattern`,
>    `--verbose` (its log tells which files it checked), `--config` when
>    `MAGE_X_SQUAWK_CONFIG` is set, and `--pg-version` as described for
>    `MAGE_X_SQUAWK_PG_VERSION` above. When no version can be found (the image is not a
>    `postgres` image, or its tag has no version, such as `latest` or a digest only) it
>    warns and leaves `--pg-version` out. squawk reads its path arguments as glob
>    patterns, so magex escapes `[`, `]`, `*`, and `?` in file names.
> 5. It prints each violation as `file:line:col: error: [squawk/<rule>] message`, with
>    squawk's note, help, and a link to the rule's documentation on the lines below;
>    columns count characters. In GitHub Actions each one is also an error annotation on
>    that line, titled `squawk/<rule>`, and the job summary gets a table of file (from the
>    repository root), line, rule, and message with the note and help, capped at 200
>    rows. Any violation fails the command. A squawk failure that is not a violation (an
>    unreadable config file, for example) fails it with squawk's own message instead.
>    When `excluded_paths` in the squawk config covers some selected files, the output
>    says `squawk checked M of N migration file(s); K excluded by excluded_paths in the
>    squawk config`; when it covers all of them, nothing is linted and the check passes
>    with a notice that says so.
>
> In GitHub Actions, output that contains file names or tool messages is wrapped in
> `::stop-commands::`, so a crafted name cannot run a workflow command. Choose and tune
> rules in `.squawk.toml`, for example `excluded_rules` or `assume_in_transaction = true`
> when your migration tool wraps each file in a transaction. squawk is available for
> `linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`, and `windows/amd64`;
> elsewhere `migrations:lint` fails and says so.

> **`migrations:apply`** checks that the migrations apply, in three phases. Each scratch
> database is created empty, then gets the `MAGE_X_POSTGRES_EXTENSIONS` (like the test
> database does); `MAGE_X_POSTGRES_INIT_SQL` is not run there, since it may create tables
> and would hide a command that applies nothing.
>
> 1. **fresh:** it recreates the `magex_migrate_fresh` database, runs
>    `MAGE_X_MIGRATE_COMMAND` in the repository with the database's URL in
>    `MAGE_X_POSTGRES_URL_ENV`, and checks that the database now has more tables than
>    it had when it was created, which proves the command used that URL.
> 2. **upgrade:** it checks the starting point out into a temporary git worktree,
>    recreates `magex_migrate_upgrade`, runs the command there (building the released
>    schema), and checks that this created tables; then it runs the command again in
>    the repository, which must apply `HEAD`'s new migrations on top, and checks again.
>    This catches new migrations that only work on an empty database. The starting point
>    is the latest `vX.Y.Z` tag below `HEAD`: a tag on `HEAD` itself (a release build, or
>    a tag you just made) is ignored, since upgrading from it would apply the same
>    migrations twice. Without a starting point the phase is skipped with the notice
>    `no release tag found; skipping upgrade check` (a warning in a shallow clone, which
>    usually lacks the history). A release that has no migrations yet
>    (`MAGE_X_MIGRATION_PATHS` matches nothing there, or the module directory does not
>    exist there) is skipped with a notice naming the tag. `fresh-only=true` skips the
>    phase too, and it does not run when the fresh phase failed.
> 3. **schema comparison:** it runs `pg_dump --schema-only --no-owner --no-privileges`
>    on both databases, leaving out the tables in `MAGE_X_MIGRATE_SCHEMA_EXCLUDE` (by
>    default the migration tools' own bookkeeping tables, whose definition can change
>    with the tool's version), drops comments, session `SET` lines, and blank lines,
>    and fails when the schemas differ, with a unified diff (capped at 200 lines) in the
>    output and the job summary. Migration tools skip versions they already applied, so
>    an edit to a released migration reaches the fresh database but not the upgraded
>    one; this phase is what catches it, along with migrations that end up applied in a
>    different order. `pg_dump` runs in the PostgreSQL container when one is known
>    (`MAGE_X_POSTGRES_CONTAINER` or the `postgres:up` container), else from `PATH`;
>    without either, or with a `pg_dump` older than the server, the comparison is
>    skipped with a notice. `MAGE_X_MIGRATE_SCHEMA_COMPARE=false` turns it off. It
>    compares structure only, not data.
>
> In GitHub Actions the command's output, which can repeat migration SQL verbatim, is
> wrapped in `::stop-commands::` (its stderr joins its stdout there). A temporary
> worktree that cannot be removed does not fail the upgrade phase: magex warns, and the
> run still fails at the end if nothing else did.
>
> Before any phase it checks that PostgreSQL accepts connections on
> `127.0.0.1:<MAGE_X_POSTGRES_PORT>`; start it with `magex postgres:up` locally, or run
> a PostgreSQL service container in CI and point the settings at it. Both scratch
> databases are dropped at the end, also after a failure or an interrupt. The output
> has a heading per phase, the command's own output, and a summary of each phase's
> result and duration, which also goes to the GitHub Actions job summary. The command
> fails when a phase fails, with one sentence naming the phase, the step, and the
> reason, for example
> `migrations:apply: upgrade from v1.4.0 failed while applying HEAD's migrations on top of v1.4.0: exit status 1`.
> Fetch the tags in CI (`actions/checkout` with `fetch-depth: 0`) so the upgrade check
> can find the release.
>
> Limitations:
>
> - The scratch database names are fixed, so two `migrations:apply` runs against the
>   same server at the same time interfere with each other; give concurrent CI jobs
>   their own PostgreSQL service.
> - Only plain `vX.Y.Z` tags are searched. Monorepo tags with a prefix, such as
>   `api/v1.2.0`, are not; set `MAGE_X_MIGRATE_BASE_REF` (or `base=`) to one of them.
> - When a run of the command hits `MAGE_X_MIGRATE_TIMEOUT`, magex stops the process
>   it started. With `go run`, that is the `go` command, so the compiled program it
>   launched may keep running until it finishes on its own; build the migrate tool
>   first and run the binary if your migrations can run long.

#### Writing a migrate command

`MAGE_X_MIGRATE_COMMAND` can be any program that:

- reads the database URL from `DATABASE_URL` (or the variable `MAGE_X_POSTGRES_URL_ENV`
  names), in the form `postgres://test:test@127.0.0.1:5432/magex_migrate_fresh?sslmode=disable`;
  only that command sees the variable, never magex itself. The variable is also added
  to `MAGE_X_ENV_PRESERVE` for the command, so a nested `magex` or another loader of
  `.env` and `.github/env` files keeps the scratch URL. A command that connects
  somewhere else (from `DB_HOST` settings, say) leaves the scratch database empty, and
  `migrations:apply` fails because it finds no tables there;
- applies every pending migration in order, exits `0` on success, and exits non-zero on
  any failure;
- records what it applied, so a second run applies only what is new. The upgrade phase
  depends on this: it runs the command at the release and then at `HEAD` against the same
  database;
- works from the repository root. In the upgrade phase it runs in the same directory of
  the release's checkout, so it must also work at that release. magex sets the working
  directory, and on Linux and macOS also `PWD` (and with it `$PWD` in the command
  line), for tools that read it, such as `make`; on Windows `PWD` is left as it is.

magex splits the command line itself and runs it without a shell. `$NAME` and `${NAME}`
are expanded from the command's environment, which includes the scratch database URL,
so a migration CLI that takes the URL as an argument works directly:

```bash
export MAGE_X_MIGRATE_COMMAND='migrate -path db/migrations -database ${DATABASE_URL} up'
```

Pipes, redirection, and `&&` are not interpreted (they reach the program as plain
arguments); put such logic in the program, or in a script that the command line runs. A
small Go program with [golang-migrate](https://github.com/golang-migrate/migrate) fits
the contract too, with migrations named `1_create_users.up.sql` and so on:

```go
// cmd/migrate/main.go applies the migrations in db/migrations to $DATABASE_URL.
package main

import (
	"errors"
	"log"
	"os"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
)

func main() {
	m, err := migrate.New("file://db/migrations", os.Getenv("DATABASE_URL"))
	if err != nil {
		log.Fatal(err)
	}
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		log.Fatal(err)
	}
}
```

```bash
export MAGE_X_MIGRATION_PATHS="db/migrations/*.up.sql"
export MAGE_X_MIGRATE_COMMAND="go run ./cmd/migrate"
magex postgres:up
magex migrations:apply
```

In GitHub Actions, run PostgreSQL as a service (see [PostgreSQL Variables](#postgresql-variables))
and give the steps that run SQL its container; the `job` context is only available in
step-level `env`:

```yaml
steps:
  - uses: actions/checkout@v4
    with:
      fetch-depth: 0          # history and tags for the comparison base and the upgrade check
  - run: magex postgres:setup
    env:
      MAGE_X_POSTGRES_CONTAINER: ${{ job.services.postgres.id }}
  - run: magex migrations:lint
  - run: magex migrations:apply
    env:
      MAGE_X_POSTGRES_CONTAINER: ${{ job.services.postgres.id }}
      MAGE_X_MIGRATE_COMMAND: go run ./cmd/migrate
```

### Legacy Environment Variables

For backward compatibility, these variables are also supported:

```bash
# Build configuration
export BINARY_NAME="myapp"
export GO_BUILD_TAGS="prod,feature1"
export GOOS="linux"
export GOARCH="amd64"

# Test configuration
export VERBOSE="true"
export TEST_RACE="true"
export TEST_TIMEOUT="15m"

# Tool configuration
export PARALLEL="8"
export LINT_TIMEOUT="10m"

# Benchmark timing via parameters
magex bench time=50ms         # Quick benchmarks
magex bench time=10s          # Standard benchmarks
magex bench:cpu time=30s      # CPU profiling with custom duration
magex bench time=2s count=5   # With custom count
```

### Environment Files

At startup, `magex` loads variables from env files in the current directory and up to
three parent directories:

- **Within a directory**, it loads the modular `.github/env/*.env` files in lexicographic
  order (skipping `99-local.env` when `CI=true`). A directory without them falls back to the
  legacy files, from lowest to highest priority: `.github/.env.base`, `.env.base`,
  `.github/.env.custom`, `.env.custom`, `.env.local`, `.env`. A later file overrides an
  earlier one.
- **Across directories**, it loads the farthest parent first and the current directory
  last, so when several directories define the same variable, **the nearest directory
  wins**: a repository's own env files override those of any directory above it, and a
  value can reference a variable defined in a parent directory.
- **Except for preserved variables**: a variable listed in `MAGE_X_ENV_PRESERVE` that is
  already set when `magex` starts keeps that value in every directory and file (see
  [Env File Preservation](#env-file-preservation)).

Values follow shell and dotenv quoting rules:

| Form          | Example                                      | Result                                                         |
|---------------|----------------------------------------------|----------------------------------------------------------------|
| Unquoted      | `KEY=${HOME}/bin # comment`                  | Variables expand; whitespace followed by `#` starts a comment  |
| Double-quoted | `KEY="${HOME}/my dir"`                       | Quotes are removed; variables expand                           |
| Single-quoted | `KEY='migrate -database ${DATABASE_URL} up'` | Quotes are removed; the value is kept literally                |

- `${NAME}` is replaced with the value of `NAME` from an earlier line of the same file or
  from the process environment (which includes files loaded before it). An unset variable
  becomes an empty string. Substituted text is never expanded again.
- `$NAME` without braces expands only when it is the whole value, such as `KEY=$HOME`: the
  value starts with `$` and contains no spaces, and everything after the `$` is the name. A
  `$` anywhere else is kept as written.
- Single-quote settings that hold a command line, such as
  `MAGE_X_MIGRATE_COMMAND='migrate -database ${DATABASE_URL} up'` and
  `MAGE_X_GENERATE_COMMAND`. `magex` then expands their `${...}` references at run time,
  against the environment it gives the command, instead of at load time, where an unset
  variable silently becomes an empty string.
- A quoted value may be followed by whitespace and a `# comment`, and an `export ` prefix is
  accepted. Escape sequences are not processed: `\"` does not end a double-quoted value, but
  the backslash is kept.

GitHub Actions workflows source the same `.github/env` files with bash (`load-env.sh`), and
a few constructs still behave differently in `magex`, so keep env-file values simple:

- `KEY=$HOME/bin`: bash expands `$HOME`, but `magex` expands a bare `$NAME` only when it is
  the whole value, so it looks up `HOME/bin` and sets an empty value. Write `${HOME}/bin`.
- `KEY=${X:-default}`: parameter-expansion operators such as `:-` are not supported;
  `magex` looks up a variable named `X:-default` and sets an empty value.
- `KEY="say \"hi\""`: backslash escapes are not processed in double quotes, so the
  backslashes are kept, and `\$` does not prevent expansion. Use single quotes for literal
  text.
- `KEY='a'b`: quotes must enclose the whole value (optionally followed by a comment);
  otherwise the value is read as unquoted, quotes included.

## 🧩 OpenAPI Checks

`magex openapi:breaking`, `magex openapi:changelog`, and `magex openapi:lint` check the
OpenAPI 3.x and Swagger 2.0 documents in a repository with pinned versions of
[oasdiff](https://github.com/oasdiff/oasdiff) and [vacuum](https://github.com/daveshanley/vacuum),
which magex installs on first use (see [CI Check Tool Variables](#ci-check-tool-variables)).
They are opt-in: nothing runs them unless you call them, locally or from CI. They behave
the same in both places: findings are annotations (GitHub workflow commands in Actions,
`file:line:col: level: [rule] message` lines elsewhere), every command appends a section
to the job summary when `GITHUB_STEP_SUMMARY` is set, and a failed check exits with
status 1.

| Setting                                        | Default                                     | Description                                                                                                                                         |
|------------------------------------------------|---------------------------------------------|-----------------------------------------------------------------------------------------------------------------------------------------------------|
| `MAGE_X_OPENAPI_SPECS`                         | `api/**/*.yaml,api/**/*.yml,api/**/*.json`  | Comma- or newline-separated globs relative to the repository root; `**` spans directories. Matches without a top-level `openapi` or `swagger` key are skipped. |
| `MAGE_X_OPENAPI_BASE`                          | `pr-base`                                   | `pr-base` uses the detected change base (`MAGE_X_BASE_REF`, the pull request or push event, or `origin/HEAD`); `last-tag` uses the highest `vX.Y.Z` tag reachable from `HEAD`. |
| `MAGE_X_OPENAPI_ALLOW_BREAKING_PRE_V1`         | `true`                                      | Allow breaking changes while the base spec's `info.version` is below `1.0.0`.                                                                      |
| `MAGE_X_OPENAPI_ALLOW_BREAKING_ON_MAJOR`       | `true`                                      | Allow breaking changes when `info.version` gains a major version.                                                                                  |
| `MAGE_X_OPENAPI_ALLOW_BREAKING_ON_PATH_VERSION` | `true`                                     | Allow breaking changes on a versioned path when its path family gains a higher version.                                                            |
| `MAGE_X_OPENAPI_IGNORE_FILE`                   | empty: `.oasdiff-ignore` if it exists       | oasdiff ignore file inside the repository (relative to its root); a missing file, a symlink, or a path outside the repository is an error.          |
| `MAGE_X_OPENAPI_LINT_RULESET`                  | empty: `.vacuum.yaml`, else `.spectral.yaml` | vacuum or Spectral ruleset inside the repository, with the same rules as the ignore file. With neither default file (`.yml` and `.spectral.json` are also found), vacuum's recommended rules apply; a default file that is a symlink is skipped with a notice. |
| `MAGE_X_OPENAPI_LINT_FAIL_SEVERITY`            | `error`                                     | Lowest vacuum severity that fails `openapi:lint`: `error`, `warn`, `info`, `hint`, or `none`.                                                      |
| `MAGE_X_OASDIFF_VERSION`, `MAGE_X_VACUUM_VERSION` | `v1.42.0`, `v0.43.0`                     | Tool versions; see [CI Check Tool Variables](#ci-check-tool-variables).                                                                            |

Booleans accept `true`/`false`, `1`/`0`, `yes`/`no`, and `on`/`off`; any other value is a
configuration error. For local use, `openapi:breaking` and `openapi:changelog` accept
`base=<ref>` (compare against that ref, or its merge-base with `HEAD`, instead of the
configured base) and all three commands accept `spec=<path or glob>` (check only those
specs).

### Which specs are compared, and when

- **Specs.** Every file the globs match that has a top-level `openapi` or `swagger` key
  (YAML or JSON). Shared schema files and other YAML under `api/` are skipped as specs. A
  file that does not parse but looks like a spec is still checked, so a syntax error
  fails in the tool instead of reading as a removed spec. magex itself never reads
  through a symlink: symlinked specs are not matched, and a file that turns out not to be
  a regular file is skipped with a notice. oasdiff and vacuum still follow a spec's
  external `$ref`s on their own, including symlinks, absolute paths, and URLs. Paths with
  control characters are skipped with a warning, and a spec path containing `:` is an
  error, because oasdiff reads `ref:path` as a git revision (the same applies to the
  repository path itself, which is passed to oasdiff as part of absolute paths). On the
  base side, a spec path with `:` is skipped with a warning instead, so a base that the
  change fixes does not block it. When the globs match no spec at all, the command fails
  with a configuration error that names the setting.
- **Base.** With `pr-base`, the base comes from `MAGE_X_BASE_REF`, the pull request or push
  event, or `origin/HEAD` (see [`MAGE_X_BASE_REF`](#ci-check-tool-variables)). With
  `last-tag` it is the highest release tag reachable from `HEAD` that does not point at
  `HEAD` itself, so a tag push compares the new release with the previous one;
  `MAGE_X_BASE_REF` is not used.
- **No base.**
  - In a shallow clone, the base may only be missing because it was not fetched. That is
    an error in GitHub Actions asking for the full history and tags (`actions/checkout`
    with `fetch-depth: 0`), and a warning locally. This includes `last-tag` on a depth-1
    tag checkout.
  - A `pull_request` or `merge_group` event always has a base, so not finding it in
    Actions is an error that asks for the base history or `MAGE_X_BASE_REF`.
  - Do not run these checks in `pull_request_target` jobs: such a job has access to
    secrets and must not check out or run code from the pull request (magex reads the
    checkout's settings and runs `go install`). Run them on `pull_request` instead.
    `ResolveBaseRef` does not use `pull_request_target` events, and without a base the
    command fails with exactly that advice.
  - Elsewhere (a push that created a branch, a local clone) the check is skipped with a
    `warning` annotation and a job summary line in Actions, or a notice locally. With
    `last-tag` and no earlier release in full history (the first release), it is skipped
    with a notice.
- **When it runs.** The comparison runs whenever the `HEAD` tree differs from the base
  tree, including symlinks and submodules. Narrowing that to spec-like paths would miss
  breaking changes in external `$ref` targets outside the globs, such as
  `../schemas/user.yaml`, or a retargeted symlinked schema. When the trees are identical,
  the check passes with a notice. With `spec=<path>` the named specs are compared even
  then, which also covers uncommitted edits.
- **Comparison.** The base commit is checked out into a temporary git worktree, so
  external `$ref`s resolve against the base tree, and every spec present at the base
  and/or `HEAD` is compared. A spec that is new since the base passes with a notice. A
  spec that was removed (or no longer has an `openapi` or `swagger` key) is a breaking
  change, `api-spec-removed`, unless the pre-v1 rule or an `api-spec-removed` line in the
  ignore file allows it. A removed spec and a new spec with byte-identical content
  (`git mv`) are treated as a rename and compared with each other.
- **oasdiff configuration.** oasdiff runs in the base worktree with an explicit
  `--config`: the **base's** `.oasdiff.*` file, or the legacy `oasdiff.*` (picked in
  oasdiff's own order), or an empty configuration when the base has none. So severity
  levels, deprecation days, and path filters come from the base, and a `.oasdiff.*` or
  `oasdiff.*` file added or changed by the pull request takes effect only once it is
  merged; magex prints a notice when one changed. A base configuration that is a symlink,
  or that oasdiff cannot load, is skipped with a warning and the comparison runs without
  one, so a broken base configuration does not block the change that fixes it. magex
  always sets the output format, disables composed mode and uploads, and passes the
  ignore file itself, overriding those keys.
- **Tool environment.** oasdiff and vacuum run without any `OASDIFF_*` or `VACUUM_*`
  environment variable (such as `OASDIFF_CONFIG` or `VACUUM_RULESET`), because magex
  loads environment files from the checkout and those variables would reconfigure the
  tools behind the settings magex reports.

### Where the settings come from

The settings, the ignore file, and the ruleset all come from the repository: the
`MAGE_X_*` variables (including `MAGE_X_BASE_REF`) usually live in `.github/env/*.env`
files, which magex loads from the checkout, and `.oasdiff-ignore`, `.vacuum.yaml`, and
`.spectral.yaml` are read at `HEAD`. A pull request that edits any of them, or turns an
allow rule on or off, changes how its own check runs, visibly in its diff. The one
exception is oasdiff's own configuration (`.oasdiff.*`, `oasdiff.*`), which is read from
the base. To make such edits require review by API owners, list them in `CODEOWNERS`, for
example:

```text
/.github/env/   @your-org/api-owners
/.oasdiff*      @your-org/api-owners
/oasdiff.*      @your-org/api-owners
/.vacuum*       @your-org/api-owners
/.spectral*     @your-org/api-owners
```

### Breaking-change allow rules

oasdiff rates each change as an error (breaking), a warning (may break clients), or
information. A breaking change passes when **any enabled rule** matches it; it is then
reported as a `warning` annotation that lists every rule that matched, for example
`[allowed by major version bump (1.4.0 -> 2.0.0)]`. oasdiff warnings are reported as
`warning` annotations and never fail the check; a change with a missing or unknown level
is treated as breaking. Every remaining breaking change is an `error` annotation on the
spec (or on the external `$ref` file and line oasdiff reports), a row in the job summary
table, and makes the command exit with status 1.

1. **Pre-v1** (`MAGE_X_OPENAPI_ALLOW_BREAKING_PRE_V1`). The **base** spec's `info.version`
   has major version 0. Versions are parsed leniently: `0.3`, `v0.3.1`, and `0.3.1-beta`
   are all pre-v1. A version that does not parse (`latest`, `1.x`, or none at all) means
   the rule does not apply, and a notice says so. Dates and calendar versions with a
   four-digit year (`2024-11-15`, `20241115`, `2024.11.0`), and any major of 1000 or more,
   are not semantic versions, so neither version rule applies to them. Calendar versions
   with a two-digit year (`24.11.0`) cannot be told apart from semantic versions: moving
   from `24.11.0` to `25.1.0` counts as a major version bump. Disable
   `MAGE_X_OPENAPI_ALLOW_BREAKING_ON_MAJOR` if your API uses such versions.
2. **Major version bump** (`MAGE_X_OPENAPI_ALLOW_BREAKING_ON_MAJOR`). The `HEAD`
   `info.version` has a higher major version than the base: `1.4.0` to `2.0.0` allows the
   change, `1.4.0` to `1.5.0` does not.
3. **Path version bump** (`MAGE_X_OPENAPI_ALLOW_BREAKING_ON_PATH_VERSION`), per path
   family. A path's family is everything before its first segment that is `v` followed by
   digits. A breaking change on a versioned path is allowed when the highest version of
   its family at `HEAD` is higher than at the base. Unversioned paths never match.

   | Path                 | Family     | Version     |
   |----------------------|------------|-------------|
   | `/v1/users`          | `/`        | 1           |
   | `/v10/users`         | `/`        | 10          |
   | `/admin/v1/users`    | `/admin/`  | 1           |
   | `/api/v2beta/users`  | none       | unversioned |
   | `/users`             | none       | unversioned |

   For example, when the base has `/v1/users` and `/admin/v1/stats` and `HEAD` replaces
   `/v1/users` with `/v2/users`, removing `/v1/users` is allowed (family `/` went from v1
   to v2), but a breaking change to `/admin/v1/stats` is not (family `/admin/` is still
   at v1).
4. **Ignore file** (`MAGE_X_OPENAPI_IGNORE_FILE`, default `.oasdiff-ignore`). Changes the
   oasdiff ignore file covers. oasdiff matches a line, case-insensitively, when it
   contains the change's method, path, and description:

   ```text
   # .oasdiff-ignore
   GET /admin/v1/stats api path removed without deprecation
   GET /v1/users removed the required property `email` from the response with the `200` status
   api-spec-removed api/legacy/openapi.yaml retired in favour of api/v2/openapi.yaml
   ```

   magex runs oasdiff once without and once with the file, so ignored changes are still
   reported, as warnings, instead of disappearing. A removed spec has no operation for
   oasdiff to match, so magex reads its own line form: `api-spec-removed` followed by the
   spec path relative to the repository root (any text after it is a comment). oasdiff
   matches nothing against such a line, so both forms share the file.

A removed spec can only be allowed by the pre-v1 rule or an `api-spec-removed` ignore
line, since the other rules need a `HEAD` spec to compare with.

> **Policy consequences.** Two effects of these rules are easy to miss:
>
> - Adding any `/vN+1/...` path to a family allows **every** breaking change on the
>   `/vN/...` paths of that family in the same change, not only on the paths that gained a
>   new version. Review such changes with that in mind, or disable
>   `MAGE_X_OPENAPI_ALLOW_BREAKING_ON_PATH_VERSION`.
> - A base spec still at a framework's default `0.x` version (`0.0.1`, `0.1.0`) allows
>   every breaking change under the pre-v1 rule. If the API is already relied on, set a
>   real `info.version` or disable `MAGE_X_OPENAPI_ALLOW_BREAKING_PRE_V1`.

### Results and exit codes

| Situation                                                     | Output                                                                                  | Exit |
|---------------------------------------------------------------|-----------------------------------------------------------------------------------------|------|
| A breaking change no rule allows                              | `error` annotation per change, summary table, `breaking OpenAPI changes are not allowed` | 1    |
| Every breaking change is allowed                              | `warning` annotation per change with `[allowed by ...]`                                  | 0    |
| Only compatible changes                                       | No annotations; the summary says "No breaking changes."                                  | 0    |
| Nothing changed since the base (identical trees)              | `notice` saying the check was skipped, and a job summary line                           | 0    |
| No base: push to a new branch or local clone                  | `warning` annotation and job summary line in Actions; `notice` locally                  | 0    |
| No base with `last-tag`: first release, full history          | `notice` and a job summary line                                                         | 0    |
| No base in a shallow clone                                    | Error in Actions asking for `fetch-depth: 0`; `warning` locally                         | 1 in Actions, 0 locally |
| No base in a `pull_request` or `merge_group` event            | `no comparison base` error explaining `fetch-depth: 0` and `MAGE_X_BASE_REF`             | 1    |
| No base in a `pull_request_target` event                      | `no comparison base` error advising to run the check on `pull_request` instead           | 1    |
| The globs match no spec                                       | Configuration error naming `MAGE_X_OPENAPI_SPECS` (or `spec=`)                           | 1    |
| Invalid setting or parameter, or git, oasdiff, or vacuum fails | The error, also as an `error` annotation in GitHub Actions                              | 1    |

The job summary lists at most 50 rows (blocking changes first) and 50 notes; the
annotations always list every change.

**`openapi:changelog`** writes oasdiff's markdown changelog for every changed spec to the
job summary in GitHub Actions and to stdout elsewhere. Unchanged specs are listed by name,
and new, removed, and renamed specs are noted. A changelog larger than 900 KB is truncated
in the job summary (which GitHub limits to 1 MiB per step) and printed in full to the job
log. It never fails because of breaking changes, only on configuration or tool errors.

**`openapi:lint`** runs vacuum on every spec the globs match, with the resolved ruleset,
read from `HEAD` (so a pull request can change it, visibly in its diff). The ruleset must
enable something: an `extends` that is not empty or entirely `off`, or a `rules` mapping
with a rule that is not `off`. Anything else (such as `{}`, `rules: {}`, `extends: []`, or
`extends: [[vacuum:oas, off]]`, which vacuum accepts and reports nothing for) is a
configuration error. Findings at or above `MAGE_X_OPENAPI_LINT_FAIL_SEVERITY` are `error`
annotations and fail the command; other `error` and `warn` findings are `warning`
annotations, and `info` and `hint` findings are notices. The job summary has a per-spec
count table and the failing findings. vacuum runs with an empty configuration file, so a
`vacuum.conf.yaml` in the repository cannot change the ruleset behind the reported one,
and its update check is disabled.

## ⚙️ Advanced Configuration

### Multi-Environment Configuration

Support for environment-specific configurations:

```yaml
# .mage.yaml
project:
  name: my-project
  version: v1.0.0

# Environment-specific overrides
environments:
  development:
    build:
      tags: ["dev", "debug"]
    test:
      verbose: true
      race: true
    security:
      enable_vuln_check: false

  staging:
    build:
      tags: ["staging"]
    analytics:
      enabled: true
      sample_rate: 0.5

  production:
    build:
      tags: ["prod", "release"]
      ldflags: "-s -w -X main.version={{.Version}}"
    security:
      enable_vuln_check: true
      required_checks: ["gosec", "govulncheck", "staticcheck"]
```

### Configuration Includes

Include external configuration files:

```yaml
# .mage.yaml
includes:
  - "configs/build.yaml"
  - "configs/security.yaml"
  - "configs/deploy-${ENVIRONMENT}.yaml"

project:
  name: my-project
  version: v1.0.0
```

### Dynamic Configuration

Use templates and functions in configuration:

```yaml
project:
  name: "{{ .Env.PROJECT_NAME | default \"my-project\" }}"
  version: "{{ .Git.Tag | default \"v0.0.0-dev\" }}"

build:
  ldflags: |
    -s -w
    -X main.version={{ .Project.Version }}
    -X main.commit={{ .Git.Commit }}
    -X main.buildTime={{ .Time.RFC3339 }}
```

## ✅ Configuration Validation

MAGE-X validates configuration automatically:

### Validation Rules

- **Project**: Name and version are required
- **Build**: Go version format validation
- **Test**: Timeout must be positive
- **Analytics**: Sample rate must be 0.0-1.0
- **Security**: Policy file must exist if specified

### Custom Validation

Add custom validation rules:

```yaml
validation:
  rules:
    - name: "version_format"
      condition: "project.version matches '^v\\d+\\.\\d+\\.\\d+$'"
      message: "Version must follow semantic versioning"
    - name: "required_tags"
      condition: "len(build.tags) > 0"
      message: "At least one build tag is required"
```

## 📚 Best Practices

### 1. Use Environment-Specific Configurations

```yaml
# Base configuration
project:
  name: my-project

# Environment overrides
environments:
  development:
    security:
      enable_vuln_check: false
  production:
    security:
      enable_vuln_check: true
      required_checks: ["gosec", "govulncheck"]
```

### 2. Secure Sensitive Data

Never store secrets in configuration files:

```yaml
# ❌ Don't do this
deploy:
  variables:
    DATABASE_PASSWORD: "secret123"

# ✅ Do this instead
deploy:
  variables:
    DATABASE_PASSWORD: "${DATABASE_PASSWORD}"
```

### 3. Use Meaningful Defaults

Provide sensible defaults that work for most projects:

```yaml
test:
  timeout: 600     # 10 minutes - enough for most tests
  coverage: true   # Enable by default
  parallel: 4      # Good balance of speed vs resources
```

### 4. Document Custom Configuration

Add comments to explain custom settings:

```yaml
build:
  # Custom ldflags for embedded version info
  ldflags: "-s -w -X main.version={{.Version}}"

  # Enable CGO for database drivers
  cgo_enabled: true

  # Production-specific build tags
  tags:
    - prod        # Production optimizations
    - netgo       # Pure Go networking
    - osusergo    # Pure Go user lookup
```

### 5. Validate Configuration

Always validate configuration in CI/CD:

```bash
# In your CI pipeline
mage config:validate

# Or check specific aspects
mage config:check --security
mage config:check --build
```

### 6. Version Your Configuration

Track configuration changes with your code:

```yaml
# .mage.yaml
config_version: "2.1.0"  # Track configuration schema version

project:
  name: my-project
  version: v1.0.0
```

## 🔗 Related Documentation

- [Quick Start Guide](QUICK_START.md)
- [API Reference](API_REFERENCE.md)
- [Namespace Interfaces](NAMESPACE_INTERFACES.md)

---

For more information and examples, visit the [MAGE-X GitHub repository](https://github.com/mrz1836/mage-x).
