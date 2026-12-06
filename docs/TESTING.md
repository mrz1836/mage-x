# Testing Guide for MAGE-X

This guide covers testing best practices, patterns, and examples for the MAGE-X project.

## Table of Contents

1. [Testing Philosophy](#testing-philosophy)
2. [Test Structure](#test-structure)
3. [Testing Patterns](#testing-patterns)
4. [Running Tests](#running-tests)
5. [Writing Tests](#writing-tests)
6. [Mocking](#mocking)
7. [Integration Tests](#integration-tests)
8. [Benchmarks](#benchmarks)
9. [Coverage](#coverage)
10. [CI/CD](#cicd)

## Testing Philosophy

Following the guidelines from AGENTS.md:

- **Comprehensive Coverage**: Each module should have comprehensive tests
- **Table-Driven Tests**: Use table-driven tests for testing multiple scenarios
- **Mock External Commands**: Unit tests should mock external commands
- **Tagged Integration Tests**: Integration tests should be build-tagged
- **Clear Test Names**: Use descriptive test names that explain what is being tested

## Test Structure

```
pkg/
├── mage/
│   ├── build.go
│   ├── build_test.go         # Unit tests for build module
│   ├── config.go
│   ├── config_test.go        # Unit tests for config module
│   └── testhelpers_test.go   # Shared test helpers
└── utils/
    ├── utils.go
    └── utils_test.go         # Unit tests for utilities
```

## Testing Patterns

### 1. Table-Driven Tests

```go
func TestParsePlatform(t *testing.T) {
    tests := []struct {
        name        string
        input       string
        wantOS      string
        wantArch    string
        wantErr     bool
    }{
        {
            name:     "valid linux/amd64",
            input:    "linux/amd64",
            wantOS:   "linux",
            wantArch: "amd64",
            wantErr:  false,
        },
        {
            name:     "invalid format",
            input:    "linux-amd64",
            wantErr:  true,
        },
    }

    for _, tt := range tests {
        t.Run(tt.name, func(t *testing.T) {
            platform, err := ParsePlatform(tt.input)

            if tt.wantErr {
                assert.Error(t, err)
            } else {
                assert.NoError(t, err)
                assert.Equal(t, tt.wantOS, platform.OS)
                assert.Equal(t, tt.wantArch, platform.Arch)
            }
        })
    }
}
```

### 2. Test Suites with Setup/Teardown

```go
type BuildTestSuite struct {
    suite.Suite
    tempDir string
    build   Build
}

func (suite *BuildTestSuite) SetupTest() {
    suite.tempDir = suite.T().TempDir()
    // Setup code
}

func (suite *BuildTestSuite) TearDownTest() {
    // Cleanup code
}

func TestBuildTestSuite(t *testing.T) {
    suite.Run(t, new(BuildTestSuite))
}
```

### 3. Test Helpers

```go
// Create a test project structure
func NewTestProject(t *testing.T) *TestProject {
    t.Helper()

    tp := &TestProject{
        Dir: t.TempDir(),
        t:   t,
    }

    tp.CreateGoModule("test/project")
    tp.CreateMainGo()

    return tp
}
```

### 4. Environment Variable Testing

```go
func TestEnvOverrides(t *testing.T) {
    // Save and restore env var
    oldVal := os.Getenv("BINARY_NAME")
    defer os.Setenv("BINARY_NAME", oldVal)

    os.Setenv("BINARY_NAME", "testbin")

    cfg, _ := GetConfig()
    assert.Equal(t, "testbin", cfg.Project.Binary)
}
```

## Running Tests

### Basic Test Commands

```bash
# Run all tests
magex test

# Run with coverage
magex test:cover

# Run with race detector
magex test:race

# Run short tests only
magex test:short

# Run tests verbosely
VERBOSE=1 magex test
```

### Running a Single Test or Package

Use `magex test:run` (alias: `test:specific`) to run a focused subset without falling back to raw `go test`:

```bash
magex test:run name=TestBuildDefault pkg=./pkg/mage   # one test, one package
magex test:run pkg=./pkg/mage                         # all tests in one package
magex test:run name=TestBuildDefault                  # named test, all packages
magex test:specific name=TestBuildDefault             # alias of test:run
magex test:run                                        # back-compat: runs ./...
```

Parameters:
- `name=<TestPattern>` — passed to `go test -run <pattern>` (regex)
- `pkg=<./path>` — package path; defaults to `./...`

For agents discovering the calling convention:
```bash
magex help:command command=test:run json=true   # structured Options + examples
```

### Integration Tests

```bash
# Run integration tests
mage test:integration

# Run with build tag
go test -tags integration ./...
```

Every test package blocks outbound network access in `TestMain`, so a test run
never reaches the internet. The few tests that must download real artifacts (for
example the pinned `squawk` release, `go install` of the pinned `oasdiff`, and the
`openapi:*` commands run against real `oasdiff` and `vacuum` binaries) live in
`tests/network` and also require an explicit opt-in, because auto-discovered build
tags include `integration` in every `magex test:*` run:

```bash
MAGE_X_NETWORK_TESTS=true go test -tags integration ./tests/network/
```

The `migrations:lint` test there runs the pinned `squawk` on a safe and an unsafe
migration in a temporary git repository.

Tests that start real Docker containers, such as the `postgres:up` and
`postgres:down` round trip and `migrations:apply` against a real PostgreSQL with a
small migration runner, live in `tests/docker` and need a running Docker daemon plus
their own opt-in. The first run pulls the pinned PostgreSQL image:

```bash
MAGE_X_DOCKER_TESTS=true go test -tags integration ./tests/docker/

# Against another PostgreSQL image, e.g. a major version that declares a different VOLUME
MAGE_X_DOCKER_TESTS=true MAGE_X_DOCKER_TEST_POSTGRES_IMAGE=postgres:17 go test -tags integration ./tests/docker/
```

### Benchmarks

```bash
# Run all benchmarks
mage test:bench

# Run specific benchmark
go test -bench=BenchmarkBuildFlags ./pkg/mage

# Run with custom time
mage test:bench time=30s

# Short
mage test:benchshort
```

### Fuzz Tests

```bash
# Run fuzz tests
mage test:fuzz

# Run quick fuzz tests (5s default)
mage test:fuzzshort

# Run specific fuzz test
go test -fuzz=FuzzReverse -fuzztime=10s ./pkg/utils

# Override fuzz time
FUZZ_TIME=30s mage test:fuzzshort
```

### Build Tags for Tests, Fuzz Tests, and Benchmarks

Tests, fuzz tests, and benchmarks all run with the same build tags: `test.tags`
from `.mage.yaml`, merged with the tags that `test.auto_discover_build_tags`
finds in `//go:build` lines. A fuzz target or benchmark in a file guarded by
`//go:build integration` is therefore fuzzed by `magex test:fuzz` and run by
`magex bench` as soon as `integration` is discovered or listed in `test.tags`.

With `test.combine_build_tags: false`, each command runs a base pass plus one
pass per discovered tag; see
[Build Tag Auto-Discovery](CONFIGURATION.md#build-tag-auto-discovery) for how
fuzz targets are de-duplicated and how benchmark output files are named per
pass.

### Troubleshooting: Fuzz Test "context deadline exceeded"

Go's fuzz tests have **two independent timeout systems**, and understanding this distinction is key to diagnosing failures:

| System | Flag | Controlled by | Purpose |
|---|---|---|---|
| Test-level timeout | `-timeout` | mage-x (calculated automatically) | Overall test process deadline |
| Fuzztime-internal context | `-fuzztime` | Go's fuzzer (cannot be controlled externally) | Worker coordination deadline |

**The failure pattern:** Your fuzz test fails with `context deadline exceeded`, and the test duration is very close to the `-fuzztime` value (within ~1-2 seconds). This means Go's internal fuzztime context expired — not mage-x's timeout.

**Why it happens:** Go's fuzzer generates inputs up to ~1MB. If your fuzz test function performs expensive operations (parsing, hashing, encoding) on these large inputs, processing can exceed the internal fuzztime deadline.

**How to identify it:** mage-x automatically detects this pattern and prints a diagnostic warning when:
- The error contains "context deadline exceeded"
- The test duration falls within the fuzztime boundary window

**The fix:** Add a `t.Skip()` guard for oversized inputs in your fuzz function:

```go
f.Fuzz(func(t *testing.T, data []byte) {
    if len(data) > 10000 {
        t.Skip("input too large")
    }
    // ... rest of your fuzz test
})
```

**Threshold guidelines by input type:**

| Input type | Suggested skip threshold | Rationale |
|---|---|---|
| `[]byte` / `string` (parsing) | 10 KB | Parsing large inputs is O(n) or worse |
| `[]byte` (hashing/encoding) | 100 KB | Hash/encode is fast but still bounded |
| Structured inputs (JSON, XML) | 5 KB | Deserialization is expensive |
| Multiple parameters | Sum of sizes > 10 KB | Combined cost adds up |

## Writing Tests

### Unit Test Example

```go
func TestBuild_Default(t *testing.T) {
    // Create test project
    tp := NewTestProject(t)
    defer tp.Cleanup()

    // Setup project files
    tp.CreateGoModule("test/project")
    tp.CreateMainGo()
    tp.CreateMageConfig(DefaultMageConfig())

    // Execute build
    build := Build{}
    err := build.Default()

    // Assert results
    assert.NoError(t, err)
    tp.AssertFileExists("bin/testapp")
}
```

### Mock Example

```go
type MockRunner struct {
    mock.Mock
}

func (m *MockRunner) RunCmd(name string, args ...string) error {
    arguments := m.Called(name, args)
    return arguments.Error(0)
}

func TestWithMock(t *testing.T) {
    mockRunner := new(MockRunner)
    mockRunner.On("RunCmd", "go", mock.Anything).Return(nil)

    // Use mock in test
    err := mockRunner.RunCmd("go", "build")

    assert.NoError(t, err)
    mockRunner.AssertExpectations(t)
}
```

### Integration Test Example

```go
//go:build integration
// +build integration

func TestBuildIntegration(t *testing.T) {
    SkipIfShort(t)
    SkipIfNoMage(t)

    tp := NewTestProject(t)
    defer tp.Cleanup()

    // Setup real project
    tp.CreatePackageStructure()
    tp.GitInit()

    // Run real mage command
    err := tp.RunMage("build")

    assert.NoError(t, err)
    tp.AssertFileExists("bin/testapp")
}
```

## Mocking

### Command Execution Mocking

```go
func TestCommandExecution(t *testing.T) {
    runner := NewMockCommandRunner(t)

    // Setup expectations
    runner.AddCommand("go version", "go version go1.24.0 linux/amd64", nil)
    runner.AddCommand("go build -o bin/app", "", nil)

    // Execute test
    version, _ := runner.RunCmdOutput("go", "version")
    assert.Contains(t, version, "go1.24.0")

    err := runner.RunCmd("go", "build", "-o", "bin/app")
    assert.NoError(t, err)

    // Verify calls
    runner.AssertCalled(t, "go version")
    runner.AssertCalled(t, "go build -o bin/app")
}
```

### File System Mocking

```go
func TestFileOperations(t *testing.T) {
    // Use temp directory for isolation
    tempDir := t.TempDir()

    // Create test files
    testFile := filepath.Join(tempDir, "test.txt")
    err := os.WriteFile(testFile, []byte("content"), 0644)
    require.NoError(t, err)

    // Test file operations
    assert.True(t, FileExists(testFile))
}
```

## Coverage

### Generate Coverage Report

```bash
# Generate coverage file
mage test:cover

# View coverage in terminal
mage test:coverreport

# Generate HTML report
mage test:coverhtml

# Check coverage threshold
go test -coverprofile=coverage.out ./... && \
  go tool cover -func=coverage.out | \
  grep total | \
  awk '{print $3}' | \
  sed 's/%//'
```

### Coverage Requirements

- Aim for >80% coverage for core modules
- Critical paths should have >90% coverage
- Utility functions should have >95% coverage

## CI/CD

### GitHub Actions Example

```yaml
name: Tests

on: [push, pull_request]

jobs:
  test:
    runs-on: ${{ matrix.os }}
    strategy:
      matrix:
        os: [ubuntu-latest, macos-latest, windows-latest]
        go: ['1.24', '1.22']

    steps:
      - uses: actions/checkout@v4

      - uses: actions/setup-go@v5
        with:
          go-version: ${{ matrix.go }}

      - name: Install Mage
        run: go install github.com/magefile/mage@latest

      - name: Run Tests
        run: mage test:ci

      - name: Upload Coverage
        uses: codecov/codecov-action@v5
        with:
          file: ./coverage.txt
```

## Best Practices

### 1. Test Naming

```go
// Good: Descriptive test names
func TestConfig_LoadFromFile_WithValidYAML(t *testing.T)
func TestBuild_Platform_LinuxAMD64(t *testing.T)

// Bad: Unclear names
func TestConfig1(t *testing.T)
func TestBuildLinux(t *testing.T)
```

### 2. Assertions

```go
// Use testify for clear assertions
assert.Equal(t, expected, actual, "Binary name should match")
assert.NoError(t, err, "Build should succeed")
require.NotNil(t, cfg, "Config must not be nil")

// Prefer require for critical checks
require.NoError(t, err) // Test stops here if error
assert.Equal(t, "value", result) // Test continues even if fails
```

### 3. Test Data

```go
// Use test fixtures for common data
var testConfig = `
project:
  name: test
  binary: testapp
`

// Or use helper functions
func defaultTestConfig() *Config {
    return &Config{
        Project: ProjectConfig{
            Name:   "test",
            Binary: "testapp",
        },
    }
}
```

### 4. Parallel Tests

```go
func TestParallelSafe(t *testing.T) {
    t.Parallel() // Mark test as parallel-safe

    // Don't use shared state
    // Don't change global variables
    // Use unique temp directories
}
```

### 5. Skip Conditions

```go
func TestRequiresGit(t *testing.T) {
    if !utils.CommandExists("git") {
        t.Skip("Git not available")
    }
    // Test git functionality
}
```

## Debugging Tests

### Verbose Output

```bash
# Run with verbose output
go test -v ./pkg/mage

# Run with mage verbose
VERBOSE=1 mage test
```

### Debug Single Test

```bash
# Run single test with output
go test -run TestBuildDefault -v ./pkg/mage

# With Delve debugger
dlv test ./pkg/mage -- -test.run TestBuildDefault
```

### Test Timing

```bash
# Show test timing
go test -v ./... | grep -E "^--- (PASS|FAIL)"

# Profile slow tests
go test -cpuprofile cpu.prof -memprofile mem.prof ./pkg/mage
```

## Troubleshooting

### Common Issues

1. **Tests fail on CI but pass locally**
   - Check for platform-specific code
   - Verify environment variables
   - Check file path separators

2. **Flaky tests**
   - Add proper synchronization
   - Use deterministic test data
   - Avoid time-dependent tests

3. **Slow tests**
   - Use t.Parallel() where possible
   - Mock expensive operations
   - Use test short mode

### Test Maintenance

- Review and update tests when changing functionality
- Remove obsolete tests
- Keep test code clean and readable
- Document complex test scenarios

## Summary

Good tests in MAGE-X:
- Are comprehensive and cover edge cases
- Use clear, descriptive names
- Follow consistent patterns
- Mock external dependencies appropriately
- Run quickly and reliably
- Provide helpful failure messages

Remember: Tests are documentation for how your code should work!
