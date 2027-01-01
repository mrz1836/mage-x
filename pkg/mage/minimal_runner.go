package mage

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/mrz1836/mage-x/pkg/common/env"
	"github.com/mrz1836/mage-x/pkg/common/providers"
	"github.com/mrz1836/mage-x/pkg/exec"
	"github.com/mrz1836/mage-x/pkg/mage/runtimectx"
)

// Static errors to satisfy err113 linter
var (
	errRunnerNil             = errors.New("runner cannot be nil")
	errTestRunTimeoutInvalid = errors.New("invalid test.run_timeout (" + EnvTestRunTimeout + ")")
)

// DefaultGoBuildTimeout is the fallback per-invocation timeout for `go build`
// and `go run` when MAGE_X_BUILD_TIMEOUT is unset or cannot be parsed. It matches
// the allowance given to `go install`/`go get`/`go mod`, because a cold build
// compiles the full dependency tree and is at least as expensive as those.
const DefaultGoBuildTimeout = 5 * time.Minute

// DefaultGoimportsTimeout is the fallback per-invocation timeout for
// goimports when format.goimports_timeout is unset in .mage.yaml or cannot
// be parsed.
const DefaultGoimportsTimeout = 2 * time.Minute

// goimportsTimeout returns the configured goimports timeout, preferring
// format.goimports_timeout from .mage.yaml when set to a valid duration and
// falling back to DefaultGoimportsTimeout otherwise.
func goimportsTimeout() time.Duration {
	cfg, err := GetConfig()
	if err != nil || cfg == nil || cfg.Format.GoimportsTimeout == "" {
		return DefaultGoimportsTimeout
	}

	duration, err := time.ParseDuration(cfg.Format.GoimportsTimeout)
	if err != nil {
		return DefaultGoimportsTimeout
	}

	return duration
}

// DefaultGoTestRunTimeout is the fallback limit for one whole `go test`
// command when test.run_timeout (MAGE_X_TEST_RUN_TIMEOUT) is unset.
const DefaultGoTestRunTimeout = 10 * time.Minute

// goTestRunTimeoutBuffer is how much longer than its own -timeout a `go test`
// command may run, so that go test reports a test that hangs, with its stack,
// before the command is stopped.
const goTestRunTimeoutBuffer = 5 * time.Minute

// goTestTimeout returns the limit for one whole `go test` command, every
// package it runs included: test.run_timeout when it is set, where zero means
// no limit, and otherwise DefaultGoTestRunTimeout, or goTestRunTimeoutBuffer
// past the command's own -timeout when that is longer. The standard test
// commands reject an invalid setting before anything runs, so the fallback
// only affects other callers.
func goTestTimeout(args []string) time.Duration {
	if limit, set := configuredTestRunTimeout(); set {
		return limit
	}
	if own, ok := goTestTimeoutFlag(args); ok {
		return max(DefaultGoTestRunTimeout, own+goTestRunTimeoutBuffer)
	}
	return DefaultGoTestRunTimeout
}

// configuredTestRunTimeout returns the configuration's test.run_timeout, and
// whether it is set to a valid limit. Zero means no limit.
func configuredTestRunTimeout() (limit time.Duration, set bool) {
	cfg, err := GetConfig()
	if err != nil || cfg == nil {
		return 0, false
	}
	limit, set, err = testRunTimeout(cfg)
	return limit, set && err == nil
}

// testRunTimeout returns cfg's test.run_timeout and whether it is set, or an
// error when it is not a duration or is negative.
func testRunTimeout(cfg *Config) (limit time.Duration, set bool, err error) {
	raw := strings.TrimSpace(cfg.Test.RunTimeout)
	if raw == "" {
		return 0, false, nil
	}
	limit, err = time.ParseDuration(raw)
	if err != nil {
		return 0, false, fmt.Errorf("%w: %q is not a duration; use a Go duration such as 90s, 5m, or 1h30m, or 0 for no limit",
			errTestRunTimeoutInvalid, raw)
	}
	if limit < 0 {
		return 0, false, fmt.Errorf("%w: %q must not be negative", errTestRunTimeoutInvalid, raw)
	}
	return limit, true, nil
}

// goTestTimeoutFlag returns the duration of the last -timeout flag in args, a
// `go test` command's, in any form go test accepts: one dash or two, with or
// without the test. prefix, and the value joined by = or in the next argument.
// Arguments after -args belong to the test binary and are not read.
func goTestTimeoutFlag(args []string) (timeout time.Duration, ok bool) {
	for i, arg := range args {
		if arg == "-args" || arg == "--args" {
			break
		}
		flag, dashed := strings.CutPrefix(arg, "-")
		if !dashed {
			continue
		}
		flag = strings.TrimPrefix(strings.TrimPrefix(flag, "-"), "test.")
		name, value, joined := strings.Cut(flag, "=")
		if name != "timeout" {
			continue
		}
		if !joined && i+1 < len(args) {
			value = args[i+1]
		}
		if parsed, err := time.ParseDuration(value); err == nil {
			timeout, ok = parsed, true
		}
	}
	return timeout, ok
}

// SecureCommandRunner provides a secure implementation of CommandRunner using pkg/exec
type SecureCommandRunner struct {
	executor exec.FullExecutor // Single validated executor for all operations
}

// NewSecureCommandRunner creates a new secure command runner
func NewSecureCommandRunner() CommandRunner {
	// Build a single executor chain with validation
	// All methods (Execute, ExecuteInDir, etc.) will be validated
	executor := exec.NewBuilder().
		WithValidation().
		Build()

	return &SecureCommandRunner{
		executor: executor,
	}
}

// withCommandTimeout bounds ctx by timeout. A timeout of zero or less adds no
// limit beyond ctx's own, which is how a setting such as
// MAGE_X_GENERATE_TIMEOUT=0 turns the limit off.
func withCommandTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, timeout)
}

// RunCmd executes a command and returns an error if it fails
func (r *SecureCommandRunner) RunCmd(name string, args ...string) error {
	ctx := runtimectx.Context()
	// Use adaptive timeout based on command type
	timeout := r.getCommandTimeout(name, args)
	ctx, cancel := withCommandTimeout(ctx, timeout)
	defer cancel()

	err := r.executor.Execute(ctx, name, args...)
	return wrapTimeoutError(err, ctx, CommandContext{Name: name, Timeout: timeout})
}

// RunCmdOutput executes a command and returns its output
func (r *SecureCommandRunner) RunCmdOutput(name string, args ...string) (string, error) {
	ctx := runtimectx.Context()
	// Use adaptive timeout based on command type
	timeout := r.getCommandTimeout(name, args)
	ctx, cancel := withCommandTimeout(ctx, timeout)
	defer cancel()

	output, err := r.executor.ExecuteOutput(ctx, name, args...)
	return strings.TrimSpace(output), wrapTimeoutError(err, ctx, CommandContext{Name: name, Timeout: timeout})
}

// RunCmdInDir executes a command in the specified working directory.
// This is goroutine-safe unlike os.Chdir() - each command runs with its own cmd.Dir.
func (r *SecureCommandRunner) RunCmdInDir(dir, name string, args ...string) error {
	ctx := runtimectx.Context()
	timeout := r.getCommandTimeout(name, args)
	ctx, cancel := withCommandTimeout(ctx, timeout)
	defer cancel()

	err := r.executor.ExecuteInDir(ctx, dir, name, args...)
	return wrapTimeoutError(err, ctx, CommandContext{Name: name, Dir: dir, Timeout: timeout})
}

// RunCmdOutputInDir executes a command in the specified directory and returns output.
// This is goroutine-safe unlike os.Chdir() - each command runs with its own cmd.Dir.
func (r *SecureCommandRunner) RunCmdOutputInDir(dir, name string, args ...string) (string, error) {
	ctx := runtimectx.Context()
	timeout := r.getCommandTimeout(name, args)
	ctx, cancel := withCommandTimeout(ctx, timeout)
	defer cancel()

	output, err := r.executor.ExecuteOutputInDir(ctx, dir, name, args...)
	return strings.TrimSpace(output), wrapTimeoutError(err, ctx, CommandContext{Name: name, Dir: dir, Timeout: timeout})
}

// RunCmdWithEnv executes a command with additional environment variables.
// This is goroutine-safe unlike os.Setenv() - each command gets its own environment.
// Use this for cross-compilation where GOOS/GOARCH need to be set per-command.
func (r *SecureCommandRunner) RunCmdWithEnv(envVars []string, name string, args ...string) error {
	ctx := runtimectx.Context()
	timeout := r.getCommandTimeout(name, args)
	ctx, cancel := withCommandTimeout(ctx, timeout)
	defer cancel()

	err := r.executor.ExecuteWithEnv(ctx, envVars, name, args...)
	return wrapTimeoutError(err, ctx, CommandContext{Name: name, Timeout: timeout})
}

// getCommandTimeout returns appropriate timeout based on command type
func (r *SecureCommandRunner) getCommandTimeout(name string, args []string) time.Duration {
	// For golangci-lint, check if --timeout flag is provided in args
	if name == "golangci-lint" {
		for i := 0; i < len(args)-1; i++ {
			if args[i] == "--timeout" {
				// Parse the timeout value from the next argument
				if duration, err := time.ParseDuration(args[i+1]); err == nil {
					// Add 5 minutes buffer to the configured timeout to prevent context cancellation
					// before golangci-lint's own timeout
					return duration + 5*time.Minute
				}
			}
		}
		// Default golangci-lint timeout if not specified (increased from 5m to 20m)
		return 20 * time.Minute
	}

	// For go commands, use longer timeouts
	if name == "go" {
		if len(args) > 0 {
			switch args[0] {
			case CmdGoTest:
				// One command runs every package of a module, so a large suite
				// can need longer; MAGE_X_TEST_RUN_TIMEOUT sets the limit, 0
				// removes it.
				return goTestTimeout(args)
			case CmdGoInstall, CmdGoGet, CmdGoMod:
				// Allow 5 minutes for package operations
				return 5 * time.Minute
			case CmdGoBuild, "run":
				// Build/run operations. The default is generous because a cold
				// build (e.g. the build:prebuild cache-warming path) compiles the
				// entire dependency tree; override with MAGE_X_BUILD_TIMEOUT when
				// building large modules on constrained runners.
				return env.GetDuration(EnvBuildTimeout, DefaultGoBuildTimeout)
			case CmdGoGenerate:
				// Generators (mockgen, protoc, a cold `go run`) can run for a
				// long time; MAGE_X_GENERATE_TIMEOUT sets the limit, 0 removes it.
				return goGenerateTimeout()
			case CmdGoVet, CmdGoList:
				// Allow 1 minute for vet and list operations
				return 1 * time.Minute
			default:
				// Default go command timeout
				return 2 * time.Minute
			}
		}
		// Default go command timeout (when no args)
		return 2 * time.Minute
	}

	// For mage commands, check if it's a test-related command
	if name == "mage" {
		if len(args) > 0 {
			// Check for test-related mage commands
			if args[0] == "testDefault" || args[0] == "test" ||
				args[0] == "test:default" || args[0] == "test:unit" ||
				args[0] == "test:cover" || args[0] == "test:race" ||
				args[0] == "test:ci" || args[0] == "test:full" {
				// Allow 10 minutes for mage test commands
				return 10 * time.Minute
			}
		}
		// Default mage command timeout (3 minutes for general tasks)
		return 3 * time.Minute
	}

	// For other tools that might take longer
	switch name {
	case "goreleaser":
		// Allow 30 minutes for goreleaser (builds, tests, uploads)
		return 30 * time.Minute
	case "staticcheck", "gosec", "govulncheck":
		return 3 * time.Minute
	case "goimports":
		// goimports has no persistent cache between invocations and must
		// type-check the full transitive import graph on every run, which
		// can take well over a minute on modules with a large dependency tree.
		// Allow projects to override via .mage.yaml (format.goimports_timeout).
		return goimportsTimeout()
	default:
		if timeout, ok := checkToolTimeout(name); ok {
			return timeout
		}
		// Default timeout for other commands
		return 30 * time.Second
	}
}

// checkToolTimeout returns the timeout for the tools behind the opt-in CI
// checks (Docker Postgres, migration lint/apply, OpenAPI diff/lint). Those
// tools are run by the absolute path EnsurePinnedBinary or EnsureGoTool
// returns, so the match is on the base name without ".exe".
func checkToolTimeout(name string) (time.Duration, bool) {
	switch strings.TrimSuffix(filepath.Base(name), windowsExecutableSuffix) {
	case CmdDocker:
		// Covers pulling an image on a cold runner.
		return 10 * time.Minute, true
	case CmdPsql:
		// Applying a long migration history can take a while.
		return 10 * time.Minute, true
	case CmdVacuum:
		// Linting a large OpenAPI document with the full ruleset is slow.
		return 5 * time.Minute, true
	case CmdSquawk, CmdOasdiff:
		return 3 * time.Minute, true
	case CmdPgIsReady:
		return time.Minute, true
	default:
		return 0, false
	}
}

// packageCommandRunnerProvider provides a generic package-level command runner provider using the generic framework
//
//nolint:gochecknoglobals // Required for package-level singleton access pattern
var packageCommandRunnerProvider = providers.NewPackageProvider(func() CommandRunner {
	return NewSecureCommandRunner()
})

// GetRunner returns the secure command runner with thread-safe lazy initialization
func GetRunner() CommandRunner {
	return packageCommandRunnerProvider.Get()
}

// SetRunner allows setting a custom runner (mainly for testing)
func SetRunner(r CommandRunner) error {
	if r == nil {
		return errRunnerNil
	}
	packageCommandRunnerProvider.Set(r)
	return nil
}

// CommandContext holds context information for timeout error formatting
type CommandContext struct {
	Name    string
	Dir     string // empty for non-dir commands
	Timeout time.Duration
}

// wrapTimeoutError wraps context timeout/cancellation errors with descriptive messages.
// Returns the original error unchanged if it's not a timeout or cancellation error.
//
// A context deadline can surface in two different ways depending on how the child
// process terminates:
//
//  1. Directly — the executor returns an error that wraps context.DeadlineExceeded.
//  2. Indirectly — the graceful-cancel path signals the child (SIGINT) and the
//     process exits with "signal: interrupt", which does NOT wrap
//     context.DeadlineExceeded. In that case only the run context reflects the
//     deadline, so we inspect runCtx.Err() as well.
//
// Checking runCtx.Err() catches case (2), so a timed-out command is reported as a
// timeout instead of a cryptic "signal: interrupt".
func wrapTimeoutError(err error, runCtx context.Context, cmdCtx CommandContext) error {
	if err == nil {
		return nil
	}

	ctxErr := runCtx.Err()

	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctxErr, context.DeadlineExceeded) {
		return formatTimeoutError(cmdCtx, ensureCause(err, context.DeadlineExceeded))
	}

	if errors.Is(err, context.Canceled) || errors.Is(ctxErr, context.Canceled) {
		return formatCanceledError(cmdCtx, ensureCause(err, context.Canceled))
	}

	// Return err unchanged if not a timeout/cancellation - it already has context from exec layer
	return err
}

// ensureCause guarantees the returned error unwraps to sentinel while preserving
// the original error's message. When err already wraps sentinel it is returned
// unchanged; otherwise sentinel is wrapped with err's text appended. The latter
// happens when a deadline is only observable via the run context because the child
// was terminated by a signal (e.g. "signal: interrupt") rather than returning the
// context error itself.
func ensureCause(err, sentinel error) error {
	if errors.Is(err, sentinel) {
		return err
	}
	return fmt.Errorf("%w (%w)", sentinel, err)
}

// formatTimeoutError renders a descriptive timeout error for the given command.
func formatTimeoutError(cmdCtx CommandContext, cause error) error {
	if cmdCtx.Dir != "" {
		return fmt.Errorf("command '%s' in '%s' exceeded timeout of %s: %w",
			cmdCtx.Name, cmdCtx.Dir, cmdCtx.Timeout, cause)
	}
	return fmt.Errorf("command '%s' exceeded timeout of %s (context deadline exceeded): %w",
		cmdCtx.Name, cmdCtx.Timeout, cause)
}

// formatCanceledError renders a descriptive cancellation error for the given command.
func formatCanceledError(cmdCtx CommandContext, cause error) error {
	if cmdCtx.Dir != "" {
		return fmt.Errorf("command '%s' in '%s' was canceled: %w",
			cmdCtx.Name, cmdCtx.Dir, cause)
	}
	// A timeout of zero or less means no limit, so there is no duration to report.
	if cmdCtx.Timeout <= 0 {
		return fmt.Errorf("command '%s' was canceled: %w", cmdCtx.Name, cause)
	}
	return fmt.Errorf("command '%s' was canceled after %s: %w",
		cmdCtx.Name, cmdCtx.Timeout, cause)
}

// truncateString truncates a string to the specified length
func truncateString(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

// formatBytes formats bytes into human readable format
func formatBytes(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := int64(unit), 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(bytes)/float64(div), "KMGTPE"[exp])
}
