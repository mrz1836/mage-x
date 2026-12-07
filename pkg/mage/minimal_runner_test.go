package mage

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/mrz1836/mage-x/pkg/mage/testutil"
)

// Static test errors to satisfy err113 linter
var (
	errMinimalCommandFailed       = errors.New("command failed")
	errMinimalCommandOutputFailed = errors.New("command output failed")
	errMinimalExecutionFailed     = errors.New("execution failed")
	errMinimalOtherError          = errors.New("some other error")
	// errMinimalSignalInterrupt mimics the error returned when the graceful-cancel
	// path signals a child process; it does NOT wrap a context error.
	errMinimalSignalInterrupt = errors.New("signal: interrupt")
)

// MinimalRunnerTestSuite defines the test suite for minimal runner functions
type MinimalRunnerTestSuite struct {
	suite.Suite

	env *testutil.TestEnvironment
}

// SetupTest runs before each test
func (ts *MinimalRunnerTestSuite) SetupTest() {
	ts.env = testutil.NewTestEnvironment(ts.T())
	ts.env.CreateGoMod("test/module")
}

// TearDownTest runs after each test
func (ts *MinimalRunnerTestSuite) TearDownTest() {
	ts.env.Cleanup()
}

// TestNewSecureCommandRunner tests creating a new secure command runner
func (ts *MinimalRunnerTestSuite) TestNewSecureCommandRunner() {
	runner := NewSecureCommandRunner()
	ts.Require().NotNil(runner)

	// Verify it implements CommandRunner interface
	_ = runner

	// Verify it's a SecureCommandRunner
	secureRunner, ok := runner.(*SecureCommandRunner)
	ts.Require().True(ok)
	ts.Require().NotNil(secureRunner.executor)
}

// TestSecureCommandRunner_RunCmd tests the RunCmd method
func (ts *MinimalRunnerTestSuite) TestSecureCommandRunner_RunCmd() {
	ts.Run("successful command execution", func() {
		ts.env.Runner.On("RunCmd", "echo", []string{"hello", "world"}).Return(nil)

		err := ts.env.WithMockRunner(
			func(r any) error { return SetRunner(r.(CommandRunner)) }, //nolint:errcheck // Test setup function returns error
			func() any { return GetRunner() },
			func() error {
				runner := GetRunner()
				return runner.RunCmd("echo", "hello", "world")
			},
		)

		ts.Require().NoError(err)
	})

	ts.Run("command execution failure", func() {
		expectedError := errMinimalCommandFailed
		ts.env.Runner.On("RunCmd", "false", []string(nil)).Return(expectedError)

		err := ts.env.WithMockRunner(
			func(r any) error { return SetRunner(r.(CommandRunner)) }, //nolint:errcheck // Test setup function returns error
			func() any { return GetRunner() },
			func() error {
				runner := GetRunner()
				return runner.RunCmd("false")
			},
		)

		ts.Require().Error(err)
		ts.Require().Equal(expectedError, err)
	})

	ts.Run("command with multiple arguments", func() {
		ts.env.Runner.On("RunCmd", "git", []string{"status", "--porcelain", "--short"}).Return(nil)

		err := ts.env.WithMockRunner(
			func(r any) error { return SetRunner(r.(CommandRunner)) }, //nolint:errcheck // Test setup function returns error
			func() any { return GetRunner() },
			func() error {
				runner := GetRunner()
				return runner.RunCmd("git", "status", "--porcelain", "--short")
			},
		)

		ts.Require().NoError(err)
	})

	ts.Run("command with no arguments", func() {
		// Mock expects nil slice when no args are passed
		ts.env.Runner.On("RunCmd", "pwd", []string(nil)).Return(nil)

		err := ts.env.WithMockRunner(
			func(r any) error { return SetRunner(r.(CommandRunner)) }, //nolint:errcheck // Test setup function returns error
			func() any { return GetRunner() },
			func() error {
				runner := GetRunner()
				return runner.RunCmd("pwd")
			},
		)

		ts.Require().NoError(err)
	})
}

// TestSecureCommandRunner_RunCmdOutput tests the RunCmdOutput method
func (ts *MinimalRunnerTestSuite) TestSecureCommandRunner_RunCmdOutput() {
	ts.Run("successful command with output", func() {
		expectedOutput := "hello world"
		ts.env.Runner.On("RunCmdOutput", "echo", []string{"hello", "world"}).Return(expectedOutput, nil)

		var output string
		err := ts.env.WithMockRunner(
			func(r any) error { return SetRunner(r.(CommandRunner)) }, //nolint:errcheck // Test setup function returns error
			func() any { return GetRunner() },
			func() error {
				runner := GetRunner()
				var err error
				output, err = runner.RunCmdOutput("echo", "hello", "world")
				return err
			},
		)

		ts.Require().NoError(err)
		ts.Require().Equal(expectedOutput, output)
	})

	ts.Run("command output with trailing whitespace", func() {
		// The RunCmdOutput method should NOT trim whitespace automatically
		// (that happens in the SecureCommandRunner implementation)
		rawOutput := "hello world\n\n\t "
		ts.env.Runner.On("RunCmdOutput", "echo", []string{"test"}).Return(rawOutput, nil)

		var output string
		err := ts.env.WithMockRunner(
			func(r any) error { return SetRunner(r.(CommandRunner)) }, //nolint:errcheck // Test setup function returns error
			func() any { return GetRunner() },
			func() error {
				runner := GetRunner()
				var err error
				output, err = runner.RunCmdOutput("echo", "test")
				return err
			},
		)

		ts.Require().NoError(err)
		ts.Require().Equal(rawOutput, output) // Test should reflect mock's exact return
	})

	ts.Run("command output failure", func() {
		expectedError := errMinimalCommandOutputFailed
		ts.env.Runner.On("RunCmdOutput", "false", []string(nil)).Return("", expectedError)

		var output string
		err := ts.env.WithMockRunner(
			func(r any) error { return SetRunner(r.(CommandRunner)) }, //nolint:errcheck // Test setup function returns error
			func() any { return GetRunner() },
			func() error {
				runner := GetRunner()
				var err error
				output, err = runner.RunCmdOutput("false")
				return err
			},
		)

		ts.Require().Error(err)
		ts.Require().Equal(expectedError, err)
		ts.Require().Empty(output)
	})

	ts.Run("empty command output", func() {
		ts.env.Runner.On("RunCmdOutput", "true", []string(nil)).Return("", nil)

		var output string
		err := ts.env.WithMockRunner(
			func(r any) error { return SetRunner(r.(CommandRunner)) }, //nolint:errcheck // Test setup function returns error
			func() any { return GetRunner() },
			func() error {
				runner := GetRunner()
				var err error
				output, err = runner.RunCmdOutput("true")
				return err
			},
		)

		ts.Require().NoError(err)
		ts.Require().Empty(output)
	})
}

// TestGetRunner tests the GetRunner function
func (ts *MinimalRunnerTestSuite) TestGetRunner() {
	runner := GetRunner()
	ts.Require().NotNil(runner)

	// Should return the same instance (singleton pattern)
	runner2 := GetRunner()
	ts.Require().Same(runner, runner2)
}

// TestSetRunner tests the SetRunner function
func (ts *MinimalRunnerTestSuite) TestSetRunner() {
	// Get original runner
	originalRunner := GetRunner()
	ts.Require().NotNil(originalRunner)

	// Create a custom mock runner
	mockRunner := ts.env.Runner

	// Set the mock runner
	ts.Require().NoError(SetRunner(mockRunner))

	// Verify the runner was set
	currentRunner := GetRunner()
	ts.Require().Same(mockRunner, currentRunner)
	ts.Require().NotSame(originalRunner, currentRunner)

	// Restore original runner
	ts.Require().NoError(SetRunner(originalRunner))
	restoredRunner := GetRunner()
	ts.Require().Same(originalRunner, restoredRunner)
}

// TestTruncateString tests the truncateString helper function
func (ts *MinimalRunnerTestSuite) TestTruncateString() {
	testCases := []struct {
		name     string
		input    string
		maxLen   int
		expected string
	}{
		{
			name:     "string shorter than max length",
			input:    "hello",
			maxLen:   10,
			expected: "hello",
		},
		{
			name:     "string equal to max length",
			input:    "hello",
			maxLen:   5,
			expected: "hello",
		},
		{
			name:     "string longer than max length",
			input:    "hello world",
			maxLen:   5,
			expected: "hello...",
		},
		{
			name:     "empty string",
			input:    "",
			maxLen:   5,
			expected: "",
		},
		{
			name:     "max length zero",
			input:    "hello",
			maxLen:   0,
			expected: "...",
		},
		{
			name:     "max length one",
			input:    "hello",
			maxLen:   1,
			expected: "h...",
		},
		{
			name:     "unicode string",
			input:    "café world",
			maxLen:   4,
			expected: "caf\xc3...", // truncateString is byte-based, not rune-based - cuts mid-UTF8 sequence
		},
		{
			name:     "very long string",
			input:    "This is a very long string that should be truncated",
			maxLen:   20,
			expected: "This is a very long ...",
		},
	}

	for _, tc := range testCases {
		ts.Run(tc.name, func() {
			result := truncateString(tc.input, tc.maxLen)
			ts.Require().Equal(tc.expected, result)
		})
	}
}

// TestFormatBytes tests the formatBytes helper function
func (ts *MinimalRunnerTestSuite) TestFormatBytes() {
	testCases := []struct {
		name     string
		bytes    int64
		expected string
	}{
		{
			name:     "zero bytes",
			bytes:    0,
			expected: "0 B",
		},
		{
			name:     "bytes less than 1KB",
			bytes:    512,
			expected: "512 B",
		},
		{
			name:     "exactly 1KB",
			bytes:    1024,
			expected: "1.0 KB",
		},
		{
			name:     "kilobytes",
			bytes:    2048,
			expected: "2.0 KB",
		},
		{
			name:     "kilobytes with decimal",
			bytes:    1536, // 1.5 KB
			expected: "1.5 KB",
		},
		{
			name:     "exactly 1MB",
			bytes:    1024 * 1024,
			expected: "1.0 MB",
		},
		{
			name:     "megabytes",
			bytes:    5 * 1024 * 1024,
			expected: "5.0 MB",
		},
		{
			name:     "megabytes with decimal",
			bytes:    1536 * 1024, // 1.5 MB
			expected: "1.5 MB",
		},
		{
			name:     "exactly 1GB",
			bytes:    1024 * 1024 * 1024,
			expected: "1.0 GB",
		},
		{
			name:     "gigabytes",
			bytes:    3 * 1024 * 1024 * 1024,
			expected: "3.0 GB",
		},
		{
			name:     "gigabytes with decimal",
			bytes:    1536 * 1024 * 1024, // 1.5 GB
			expected: "1.5 GB",
		},
		{
			name:     "exactly 1TB",
			bytes:    1024 * 1024 * 1024 * 1024,
			expected: "1.0 TB",
		},
		{
			name:     "terabytes",
			bytes:    2 * 1024 * 1024 * 1024 * 1024,
			expected: "2.0 TB",
		},
		{
			name:     "petabytes",
			bytes:    1024 * 1024 * 1024 * 1024 * 1024,
			expected: "1.0 PB",
		},
		{
			name:     "exabytes",
			bytes:    1024 * 1024 * 1024 * 1024 * 1024 * 1024,
			expected: "1.0 EB",
		},
		{
			name:     "large number",
			bytes:    9223372036854775807, // Max int64
			expected: "8.0 EB",
		},
		{
			name:     "mixed precision",
			bytes:    1234567890,
			expected: "1.1 GB",
		},
	}

	for _, tc := range testCases {
		ts.Run(tc.name, func() {
			result := formatBytes(tc.bytes)
			ts.Require().Equal(tc.expected, result)
		})
	}
}

// TestMinimalRunnerIntegration tests integration scenarios
func (ts *MinimalRunnerTestSuite) TestMinimalRunnerIntegration() {
	ts.Run("runner persistence across operations", func() {
		// Get initial runner
		runner1 := GetRunner()

		// Set a mock runner
		mockRunner := ts.env.Runner
		ts.Require().NoError(SetRunner(mockRunner))

		// Verify the mock is active
		currentRunner := GetRunner()
		ts.Require().Same(mockRunner, currentRunner)

		// Set up mock expectations
		mockRunner.On("RunCmd", "test1", []string(nil)).Return(nil)
		mockRunner.On("RunCmdOutput", "test2", []string(nil)).Return("output", nil)

		// Execute commands through the runner
		err := currentRunner.RunCmd("test1")
		ts.Require().NoError(err)

		output, err := currentRunner.RunCmdOutput("test2")
		ts.Require().NoError(err)
		ts.Require().Equal("output", output)

		// Restore original runner
		ts.Require().NoError(SetRunner(runner1))
		restoredRunner := GetRunner()
		ts.Require().Same(runner1, restoredRunner)
	})

	ts.Run("error handling chain", func() {
		ts.env.Runner.On("RunCmd", "failing-command", []string(nil)).Return(errMinimalExecutionFailed)

		err := ts.env.WithMockRunner(
			func(r any) error { return SetRunner(r.(CommandRunner)) }, //nolint:errcheck // Test setup function returns error
			func() any { return GetRunner() },
			func() error {
				runner := GetRunner()
				return runner.RunCmd("failing-command")
			},
		)

		ts.Require().Error(err)
		ts.Require().Contains(err.Error(), "execution failed")
	})
}

// TestSecureCommandRunner_getCommandTimeout tests the timeout logic
func TestSecureCommandRunner_getCommandTimeout(t *testing.T) {
	runner := &SecureCommandRunner{}

	tests := []struct {
		name     string
		cmd      string
		args     []string
		expected time.Duration
	}{
		// Go commands
		{
			name:     "go test gets 10 minutes",
			cmd:      "go",
			args:     []string{"test", "./..."},
			expected: 10 * time.Minute,
		},
		{
			name:     "go install gets 5 minutes",
			cmd:      "go",
			args:     []string{"install", "github.com/tool"},
			expected: 5 * time.Minute,
		},
		{
			name:     "go build gets default 5 minutes",
			cmd:      "go",
			args:     []string{"build", "./cmd/app"},
			expected: DefaultGoBuildTimeout,
		},
		{
			name:     "go run gets default 5 minutes",
			cmd:      "go",
			args:     []string{"run", "./cmd/app"},
			expected: DefaultGoBuildTimeout,
		},
		{
			name:     "go fmt gets 2 minutes",
			cmd:      "go",
			args:     []string{"fmt", "./..."},
			expected: 2 * time.Minute,
		},
		// Mage commands
		{
			name:     "mage testDefault gets 10 minutes",
			cmd:      "mage",
			args:     []string{"testDefault"},
			expected: 10 * time.Minute,
		},
		{
			name:     "mage test gets 10 minutes",
			cmd:      "mage",
			args:     []string{"test"},
			expected: 10 * time.Minute,
		},
		{
			name:     "mage test:cover gets 10 minutes",
			cmd:      "mage",
			args:     []string{"test:cover"},
			expected: 10 * time.Minute,
		},
		{
			name:     "mage test:race gets 10 minutes",
			cmd:      "mage",
			args:     []string{"test:race"},
			expected: 10 * time.Minute,
		},
		{
			name:     "mage test:ci gets 10 minutes",
			cmd:      "mage",
			args:     []string{"test:ci"},
			expected: 10 * time.Minute,
		},
		{
			name:     "mage test:full gets 10 minutes",
			cmd:      "mage",
			args:     []string{"test:full"},
			expected: 10 * time.Minute,
		},
		{
			name:     "mage build gets 3 minutes",
			cmd:      "mage",
			args:     []string{"build"},
			expected: 3 * time.Minute,
		},
		{
			name:     "mage lint gets 3 minutes",
			cmd:      "mage",
			args:     []string{"lint"},
			expected: 3 * time.Minute,
		},
		// Other tools
		{
			name:     "goreleaser gets 30 minutes",
			cmd:      "goreleaser",
			args:     []string{"release", "--clean"},
			expected: 30 * time.Minute,
		},
		{
			name:     "golangci-lint without --timeout flag gets 20 minutes default",
			cmd:      "golangci-lint",
			args:     []string{"run", "./..."},
			expected: 20 * time.Minute,
		},
		{
			name:     "golangci-lint with --timeout 15m gets 15m + 5m buffer",
			cmd:      "golangci-lint",
			args:     []string{"run", "./...", "--timeout", "15m"},
			expected: 20 * time.Minute, // 15m + 5m buffer
		},
		{
			name:     "golangci-lint with --timeout 10m gets 10m + 5m buffer",
			cmd:      "golangci-lint",
			args:     []string{"run", "./...", "--config", ".golangci.json", "--timeout", "10m"},
			expected: 15 * time.Minute, // 10m + 5m buffer
		},
		{
			name:     "golangci-lint with --timeout 30m gets 30m + 5m buffer",
			cmd:      "golangci-lint",
			args:     []string{"run", "--timeout", "30m", "./..."},
			expected: 35 * time.Minute, // 30m + 5m buffer
		},
		{
			name:     "golangci-lint with --timeout 1h gets 1h + 5m buffer",
			cmd:      "golangci-lint",
			args:     []string{"run", "./...", "--timeout", "1h"},
			expected: 65 * time.Minute, // 1h + 5m buffer
		},
		{
			name:     "golangci-lint with invalid --timeout falls back to default",
			cmd:      "golangci-lint",
			args:     []string{"run", "./...", "--timeout", "invalid"},
			expected: 20 * time.Minute, // Falls back to default
		},
		{
			name:     "golangci-lint with --timeout at end of args (no value)",
			cmd:      "golangci-lint",
			args:     []string{"run", "./...", "--timeout"},
			expected: 20 * time.Minute, // Falls back to default (no value after flag)
		},
		{
			name:     "staticcheck gets 3 minutes",
			cmd:      "staticcheck",
			args:     []string{"./..."},
			expected: 3 * time.Minute,
		},
		{
			name:     "gosec gets 3 minutes",
			cmd:      "gosec",
			args:     []string{"./..."},
			expected: 3 * time.Minute,
		},
		{
			name:     "govulncheck gets 3 minutes",
			cmd:      "govulncheck",
			args:     []string{"./..."},
			expected: 3 * time.Minute,
		},
		{
			name:     "goimports gets 2 minutes",
			cmd:      "goimports",
			args:     []string{"-w", "."},
			expected: 2 * time.Minute,
		},
		{
			name:     "echo gets 30 seconds",
			cmd:      "echo",
			args:     []string{"hello"},
			expected: 30 * time.Second,
		},
		{
			name:     "git gets 30 seconds",
			cmd:      "git",
			args:     []string{"status"},
			expected: 30 * time.Second,
		},
		// Tools behind the opt-in CI checks, matched by base name because
		// they are run by absolute path
		{
			name:     "docker gets 10 minutes",
			cmd:      "docker",
			args:     []string{"pull", "postgres:17"},
			expected: 10 * time.Minute,
		},
		{
			name:     "psql gets 10 minutes",
			cmd:      "psql",
			args:     []string{"-f", "schema.sql"},
			expected: 10 * time.Minute,
		},
		{
			name:     "pg_isready gets 1 minute",
			cmd:      "pg_isready",
			args:     []string{"-h", "localhost"},
			expected: time.Minute,
		},
		{
			name:     "squawk by absolute path gets 3 minutes",
			cmd:      "/home/runner/.cache/magex/tools/squawk/v2.74.0/squawk",
			args:     []string{"migrations/001.sql"},
			expected: 3 * time.Minute,
		},
		{
			name:     "squawk.exe gets 3 minutes",
			cmd:      "squawk.exe",
			args:     []string{"migrations/001.sql"},
			expected: 3 * time.Minute,
		},
		{
			name:     "oasdiff by absolute path gets 3 minutes",
			cmd:      "/home/runner/.cache/magex/gotools/github.com/oasdiff/oasdiff@v1.42.0/oasdiff",
			args:     []string{"breaking", "base.yaml", "head.yaml"},
			expected: 3 * time.Minute,
		},
		{
			name:     "vacuum gets 5 minutes",
			cmd:      "vacuum",
			args:     []string{"lint", "openapi.yaml"},
			expected: 5 * time.Minute,
		},
		{
			name:     "a path to an unrelated tool keeps the default",
			cmd:      "/usr/local/bin/goreleaser",
			args:     []string{"release"},
			expected: 30 * time.Second,
		},
		// Edge cases
		{
			name:     "mage with no args gets 3 minutes",
			cmd:      "mage",
			args:     []string{},
			expected: 3 * time.Minute,
		},
		{
			name:     "go with no args gets 2 minutes",
			cmd:      "go",
			args:     []string{},
			expected: 2 * time.Minute,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			timeout := runner.getCommandTimeout(tt.cmd, tt.args)
			assert.Equal(t, tt.expected, timeout)
		})
	}
}

// TestSecureCommandRunner_getCommandTimeout_BuildTimeoutOverride verifies that
// MAGE_X_BUILD_TIMEOUT overrides the default go build/run timeout and that
// invalid values fall back to the default.
func TestSecureCommandRunner_getCommandTimeout_BuildTimeoutOverride(t *testing.T) {
	runner := &SecureCommandRunner{}

	tests := []struct {
		name     string
		envValue string
		args     []string
		expected time.Duration
	}{
		{
			name:     "override applies to go build",
			envValue: "12m",
			args:     []string{"build", "./..."},
			expected: 12 * time.Minute,
		},
		{
			name:     "override applies to go run",
			envValue: "90s",
			args:     []string{"run", "./cmd/app"},
			expected: 90 * time.Second,
		},
		{
			name:     "invalid value falls back to default",
			envValue: "not-a-duration",
			args:     []string{"build", "./..."},
			expected: DefaultGoBuildTimeout,
		},
		{
			name:     "empty value falls back to default",
			envValue: "",
			args:     []string{"build", "./..."},
			expected: DefaultGoBuildTimeout,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(EnvBuildTimeout, tt.envValue)
			assert.Equal(t, tt.expected, runner.getCommandTimeout("go", tt.args))
		})
	}
}

// TestSecureCommandRunner_getCommandTimeout_GoimportsTimeoutOverride verifies
// that format.goimports_timeout in .mage.yaml overrides the default goimports
// timeout and that unset/invalid values fall back to the default.
func TestSecureCommandRunner_getCommandTimeout_GoimportsTimeoutOverride(t *testing.T) {
	runner := &SecureCommandRunner{}

	tests := []struct {
		name             string
		goimportsTimeout string
		expected         time.Duration
	}{
		{
			name:             "override applies to goimports",
			goimportsTimeout: "5m",
			expected:         5 * time.Minute,
		},
		{
			name:             "invalid value falls back to default",
			goimportsTimeout: "not-a-duration",
			expected:         DefaultGoimportsTimeout,
		},
		{
			name:             "empty value falls back to default",
			goimportsTimeout: "",
			expected:         DefaultGoimportsTimeout,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			TestSetConfig(&Config{
				Format: FormatConfig{
					GoimportsTimeout: tt.goimportsTimeout,
				},
			})
			defer TestResetConfig()

			assert.Equal(t, tt.expected, runner.getCommandTimeout("goimports", []string{"-w", "."}))
		})
	}
}

// TestSecureCommandRunner_ContextErrors tests context cancellation error messages
func TestSecureCommandRunner_ContextErrors(t *testing.T) {
	t.Run("context deadline exceeded provides clear error message", func(t *testing.T) {
		// Test that error wrapping works correctly by checking the error message format
		// In a real scenario, context.DeadlineExceeded would be returned from executor.Execute
		timeout := 5 * time.Minute
		baseErr := context.DeadlineExceeded
		wrappedErr := fmt.Errorf("command '%s' exceeded timeout of %s (context deadline exceeded): %w",
			"golangci-lint", timeout, baseErr)

		assert.Contains(t, wrappedErr.Error(), "golangci-lint")
		assert.Contains(t, wrappedErr.Error(), "exceeded timeout of 5m0s")
		assert.Contains(t, wrappedErr.Error(), "context deadline exceeded")
		assert.ErrorIs(t, wrappedErr, context.DeadlineExceeded)
	})

	t.Run("context canceled provides clear error message", func(t *testing.T) {
		timeout := 10 * time.Minute
		baseErr := context.Canceled
		wrappedErr := fmt.Errorf("command '%s' was canceled after %s: %w",
			"go", timeout, baseErr)

		assert.Contains(t, wrappedErr.Error(), "go")
		assert.Contains(t, wrappedErr.Error(), "was canceled after 10m0s")
		assert.ErrorIs(t, wrappedErr, context.Canceled)
	})

	t.Run("error message format for different commands", func(t *testing.T) {
		testCases := []struct {
			name        string
			cmd         string
			timeout     time.Duration
			expectedMsg string
		}{
			{
				name:        "golangci-lint timeout",
				cmd:         "golangci-lint",
				timeout:     20 * time.Minute,
				expectedMsg: "command 'golangci-lint' exceeded timeout of 20m0s (context deadline exceeded)",
			},
			{
				name:        "go test timeout",
				cmd:         "go",
				timeout:     10 * time.Minute,
				expectedMsg: "command 'go' exceeded timeout of 10m0s (context deadline exceeded)",
			},
			{
				name:        "staticcheck timeout",
				cmd:         "staticcheck",
				timeout:     3 * time.Minute,
				expectedMsg: "command 'staticcheck' exceeded timeout of 3m0s (context deadline exceeded)",
			},
		}

		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				wrappedErr := fmt.Errorf("command '%s' exceeded timeout of %s (context deadline exceeded): %w",
					tc.cmd, tc.timeout, context.DeadlineExceeded)
				assert.Contains(t, wrappedErr.Error(), tc.expectedMsg)
			})
		}
	})

	t.Run("error wrapping preserves original error", func(t *testing.T) {
		baseErr := context.DeadlineExceeded
		wrappedErr := fmt.Errorf("command '%s' exceeded timeout of %s (context deadline exceeded): %w",
			"test-cmd", 5*time.Minute, baseErr)

		// Verify we can unwrap to get the original error
		require.ErrorIs(t, wrappedErr, context.DeadlineExceeded)
		assert.NotEqual(t, baseErr.Error(), wrappedErr.Error()) // Wrapped should be different
		assert.Contains(t, wrappedErr.Error(), baseErr.Error()) // But should contain original
	})
}

// TestMinimalRunnerTestSuite runs the test suite
func TestMinimalRunnerTestSuite(t *testing.T) {
	suite.Run(t, new(MinimalRunnerTestSuite))
}

// runCtxState selects which run context a wrapTimeoutError test case exercises,
// avoiding a context.Context field inside the table (see the containedctx linter).
type runCtxState int

const (
	runCtxLive     runCtxState = iota // live context, Err() == nil
	runCtxDeadline                    // deadline already elapsed, Err() == DeadlineExceeded
	runCtxCanceled                    // explicitly canceled, Err() == Canceled
)

// newRunCtx builds a run context in the requested state. The returned cancel func
// must be called by the caller to release resources.
func newRunCtx(t *testing.T, state runCtxState) context.Context {
	t.Helper()
	switch state {
	case runCtxDeadline:
		ctx, cancel := context.WithDeadline(context.Background(), time.Unix(0, 0))
		t.Cleanup(cancel)
		return ctx
	case runCtxCanceled:
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return ctx
	case runCtxLive:
		fallthrough
	default:
		return context.Background()
	}
}

// TestWrapTimeoutError tests the wrapTimeoutError helper function
func TestWrapTimeoutError(t *testing.T) {
	tests := []struct {
		name           string
		inputErr       error
		runCtx         runCtxState
		ctx            CommandContext
		expectNil      bool
		expectContains []string
		expectErrorIs  error
	}{
		{
			name:      "nil error returns nil",
			inputErr:  nil,
			ctx:       CommandContext{Name: "test", Timeout: 5 * time.Minute},
			expectNil: true,
		},
		{
			name:     "DeadlineExceeded without dir",
			inputErr: context.DeadlineExceeded,
			ctx:      CommandContext{Name: "golangci-lint", Timeout: 20 * time.Minute},
			expectContains: []string{
				"golangci-lint",
				"exceeded timeout of 20m0s",
				"context deadline exceeded",
			},
			expectErrorIs: context.DeadlineExceeded,
		},
		{
			name:     "DeadlineExceeded with dir",
			inputErr: context.DeadlineExceeded,
			ctx:      CommandContext{Name: "go", Dir: "/project", Timeout: 10 * time.Minute},
			expectContains: []string{
				"go",
				"in '/project'",
				"exceeded timeout of 10m0s",
			},
			expectErrorIs: context.DeadlineExceeded,
		},
		{
			name:     "Canceled without dir",
			inputErr: context.Canceled,
			ctx:      CommandContext{Name: "go", Timeout: 5 * time.Minute},
			expectContains: []string{
				"go",
				"was canceled after 5m0s",
			},
			expectErrorIs: context.Canceled,
		},
		{
			name:     "Canceled with dir",
			inputErr: context.Canceled,
			ctx:      CommandContext{Name: "go", Dir: "/project", Timeout: 5 * time.Minute},
			expectContains: []string{
				"go",
				"in '/project'",
				"was canceled",
			},
			expectErrorIs: context.Canceled,
		},
		{
			name:           "other error passes through unchanged",
			inputErr:       errMinimalOtherError,
			ctx:            CommandContext{Name: "test", Timeout: 5 * time.Minute},
			expectContains: []string{"some other error"},
		},
		{
			name:     "wrapped DeadlineExceeded detected",
			inputErr: fmt.Errorf("wrapped: %w", context.DeadlineExceeded),
			ctx:      CommandContext{Name: "test", Timeout: 5 * time.Minute},
			expectContains: []string{
				"exceeded timeout",
			},
			expectErrorIs: context.DeadlineExceeded,
		},
		{
			// Graceful-cancel path: the child is killed with SIGINT and returns
			// "signal: interrupt" (not a context error). The deadline is only
			// observable via the run context, so it must still read as a timeout.
			name:     "signal interrupt with deadline context reported as timeout",
			inputErr: errMinimalSignalInterrupt,
			runCtx:   runCtxDeadline,
			ctx:      CommandContext{Name: "go", Timeout: 3 * time.Minute},
			expectContains: []string{
				"go",
				"exceeded timeout of 3m0s",
				"signal: interrupt",
			},
			expectErrorIs: context.DeadlineExceeded,
		},
		{
			name:     "signal interrupt with deadline context and dir",
			inputErr: errMinimalSignalInterrupt,
			runCtx:   runCtxDeadline,
			ctx:      CommandContext{Name: "go", Dir: "/project", Timeout: 3 * time.Minute},
			expectContains: []string{
				"in '/project'",
				"exceeded timeout of 3m0s",
				"signal: interrupt",
			},
			expectErrorIs: context.DeadlineExceeded,
		},
		{
			name:     "signal interrupt with canceled context reported as canceled",
			inputErr: errMinimalSignalInterrupt,
			runCtx:   runCtxCanceled,
			ctx:      CommandContext{Name: "go", Timeout: 5 * time.Minute},
			expectContains: []string{
				"was canceled after 5m0s",
				"signal: interrupt",
			},
			expectErrorIs: context.Canceled,
		},
		{
			// A genuine command failure with a live context must NOT be relabeled
			// as a timeout or cancellation.
			name:           "real failure with live context passes through unchanged",
			inputErr:       errMinimalOtherError,
			runCtx:         runCtxLive,
			ctx:            CommandContext{Name: "go", Timeout: 5 * time.Minute},
			expectContains: []string{"some other error"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := wrapTimeoutError(tt.inputErr, newRunCtx(t, tt.runCtx), tt.ctx)

			if tt.expectNil {
				assert.NoError(t, result)
				return
			}

			require.Error(t, result)
			for _, contains := range tt.expectContains {
				assert.Contains(t, result.Error(), contains)
			}

			if tt.expectErrorIs != nil {
				assert.ErrorIs(t, result, tt.expectErrorIs)
			}
		})
	}
}

// TestWrapTimeoutErrorPreservesOriginal verifies that errors.Is works correctly
func TestWrapTimeoutErrorPreservesOriginal(t *testing.T) {
	baseErr := context.DeadlineExceeded
	wrappedErr := wrapTimeoutError(baseErr, context.Background(), CommandContext{
		Name:    "test-cmd",
		Timeout: 5 * time.Minute,
	})

	// Verify we can unwrap to get the original error
	require.ErrorIs(t, wrappedErr, context.DeadlineExceeded)
	assert.NotEqual(t, baseErr.Error(), wrappedErr.Error()) // Wrapped should be different
	assert.Contains(t, wrappedErr.Error(), baseErr.Error()) // But should contain original
}

// TestSecureCommandRunner_RunCmdOutputInDir tests the RunCmdOutputInDir method
func TestSecureCommandRunner_RunCmdOutputInDir(t *testing.T) {
	t.Run("returns output from directory command", func(t *testing.T) {
		baseRunner := NewSecureCommandRunner()
		runner, ok := baseRunner.(*SecureCommandRunner)
		require.True(t, ok, "expected SecureCommandRunner type")
		require.NotNil(t, runner)

		// Use a real command that works in any directory
		output, err := runner.RunCmdOutputInDir(".", "echo", "hello")

		require.NoError(t, err)
		assert.Equal(t, "hello", output)
	})

	t.Run("trims whitespace from output", func(t *testing.T) {
		baseRunner := NewSecureCommandRunner()
		runner, ok := baseRunner.(*SecureCommandRunner)
		require.True(t, ok, "expected SecureCommandRunner type")
		require.NotNil(t, runner)

		// echo adds newline, RunCmdOutputInDir should trim it
		output, err := runner.RunCmdOutputInDir(".", "echo", "test output")

		require.NoError(t, err)
		assert.Equal(t, "test output", output)
	})

	t.Run("returns error for nonexistent directory", func(t *testing.T) {
		baseRunner := NewSecureCommandRunner()
		runner, ok := baseRunner.(*SecureCommandRunner)
		require.True(t, ok, "expected SecureCommandRunner type")
		require.NotNil(t, runner)

		_, err := runner.RunCmdOutputInDir("/nonexistent/path/xyz/123", "echo", "test")

		require.Error(t, err)
	})

	t.Run("returns error for invalid command", func(t *testing.T) {
		baseRunner := NewSecureCommandRunner()
		runner, ok := baseRunner.(*SecureCommandRunner)
		require.True(t, ok, "expected SecureCommandRunner type")
		require.NotNil(t, runner)

		_, err := runner.RunCmdOutputInDir(".", "nonexistent-command-xyz-12345")

		require.Error(t, err)
	})

	t.Run("executes in specified directory", func(t *testing.T) {
		baseRunner := NewSecureCommandRunner()
		runner, ok := baseRunner.(*SecureCommandRunner)
		require.True(t, ok, "expected SecureCommandRunner type")
		require.NotNil(t, runner)

		// pwd returns current directory - verify it matches specified dir
		output, err := runner.RunCmdOutputInDir("/tmp", "pwd")

		// On macOS, /tmp may be symlinked to /private/tmp
		require.NoError(t, err)
		assert.Contains(t, output, "tmp")
	})
}

// TestSecureCommandRunner_RunCmdWithEnv tests the RunCmdWithEnv method for goroutine-safe
// environment variable handling during cross-compilation
func TestSecureCommandRunner_RunCmdWithEnv(t *testing.T) {
	t.Run("executes command with custom environment", func(t *testing.T) {
		baseRunner := NewSecureCommandRunner()
		runner, ok := baseRunner.(*SecureCommandRunner)
		require.True(t, ok, "expected SecureCommandRunner type")
		require.NotNil(t, runner)

		// Test that environment variables are passed to the command
		// Using sh -c to echo the environment variable
		err := runner.RunCmdWithEnv([]string{"TEST_VAR=hello_world"}, "sh", "-c", "test \"$TEST_VAR\" = \"hello_world\"")
		require.NoError(t, err)
	})

	t.Run("environment variables are isolated per command", func(t *testing.T) {
		baseRunner := NewSecureCommandRunner()
		runner, ok := baseRunner.(*SecureCommandRunner)
		require.True(t, ok, "expected SecureCommandRunner type")
		require.NotNil(t, runner)

		// First command sets GOOS=linux
		err := runner.RunCmdWithEnv([]string{"GOOS=linux"}, "sh", "-c", "test \"$GOOS\" = \"linux\"")
		require.NoError(t, err)

		// Second command sets GOOS=darwin - should not be affected by first
		err = runner.RunCmdWithEnv([]string{"GOOS=darwin"}, "sh", "-c", "test \"$GOOS\" = \"darwin\"")
		require.NoError(t, err)
	})

	t.Run("returns error for invalid command", func(t *testing.T) {
		baseRunner := NewSecureCommandRunner()
		runner, ok := baseRunner.(*SecureCommandRunner)
		require.True(t, ok, "expected SecureCommandRunner type")
		require.NotNil(t, runner)

		err := runner.RunCmdWithEnv([]string{"TEST=value"}, "nonexistent-command-xyz-12345")
		require.Error(t, err)
	})

	t.Run("empty environment slice is valid", func(t *testing.T) {
		baseRunner := NewSecureCommandRunner()
		runner, ok := baseRunner.(*SecureCommandRunner)
		require.True(t, ok, "expected SecureCommandRunner type")
		require.NotNil(t, runner)

		err := runner.RunCmdWithEnv([]string{}, "echo", "test")
		require.NoError(t, err)
	})

	t.Run("nil environment slice is valid", func(t *testing.T) {
		baseRunner := NewSecureCommandRunner()
		runner, ok := baseRunner.(*SecureCommandRunner)
		require.True(t, ok, "expected SecureCommandRunner type")
		require.NotNil(t, runner)

		err := runner.RunCmdWithEnv(nil, "echo", "test")
		require.NoError(t, err)
	})
}
