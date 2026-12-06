package mage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mrz1836/mage-x/pkg/exec"
)

// Static errors for configured commands and env settings.
var (
	errCommandLineEmpty        = errors.New("command line is empty")
	errCommandLineInvalidText  = errors.New("command line is not valid text")
	errCommandLineUnterminated = errors.New("command line has an unterminated quote")
	errCommandLineTrailingEsc  = errors.New("command line ends with a backslash")
	errCommandLineRejectedArg  = errors.New("command line argument rejected")
	errCommandSettingRequired  = errors.New("configured command needs the name of its setting")
	errCommandTimeoutNegative  = errors.New("configured command timeout must not be negative")
	errCommandEnvInvalid       = errors.New("invalid environment entry")
	errEnvValueInvalid         = errors.New("invalid environment variable value")
)

// envNamePattern matches a portable environment variable name.
var envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ConfiguredCommand is a command line taken from a user setting (an env var
// or a .mage.yaml value) and the conditions to run it under.
type ConfiguredCommand struct {
	// Setting names where Line came from, e.g. "MAGE_X_MIGRATE_COMMAND". Every
	// error mentions it so users know what to fix. Required.
	Setting string

	// Line is the command line. It is split by ParseCommandLine, never by a shell.
	Line string

	// Dir is the working directory; empty means the current directory.
	Dir string

	// Env holds extra KEY=VALUE entries appended to the inherited environment.
	Env []string

	// Timeout bounds the run; zero means no limit beyond ctx. It replaces the
	// 30-second default the command runner applies to unknown commands.
	Timeout time.Duration

	// Stdout and Stderr receive the command's output as it is produced; nil
	// selects os.Stdout and os.Stderr.
	Stdout io.Writer
	Stderr io.Writer
}

// ParseCommandLine splits a command line from a setting into argv without a
// shell.
//
// Splitting rules:
// - Unquoted spaces, tabs, and newlines separate arguments
// - 'single quotes' keep everything literally
// - "double quotes" keep everything literally except \" and \\
// - Outside quotes, a backslash keeps the next character literally
// - Adjacent pieces join: --name="a b" is one argument, --name=a b
//
// Nothing is expanded or interpreted: no variables, globbing, pipes,
// redirection, or command separators. Every argument must then pass
// exec.ValidateCommandArg, which rejects shell metacharacters such as ;, &&,
// ||, `, $(, <, >, and a bare |, and the command name must not contain "..".
//
// Parameters:
// - s: The command line
//
// Returns:
// - argv, with the command name first
// - An error for an empty line, invalid text, an unterminated quote, a
// trailing backslash, or a rejected argument
func ParseCommandLine(s string) ([]string, error) {
	if !utf8.ValidString(s) {
		return nil, fmt.Errorf("%w: invalid UTF-8", errCommandLineInvalidText)
	}
	for _, r := range s {
		if unicode.IsControl(r) && !unicode.IsSpace(r) {
			return nil, fmt.Errorf("%w: control character %U", errCommandLineInvalidText, r)
		}
	}

	args, err := splitCommandLine(s)
	if err != nil {
		return nil, err
	}
	if len(args) == 0 {
		return nil, errCommandLineEmpty
	}
	if args[0] == "" || strings.Contains(args[0], "..") {
		return nil, fmt.Errorf("%w: command name %q must be non-empty and must not contain \"..\"",
			errCommandLineRejectedArg, args[0])
	}
	for i, arg := range args {
		if err := exec.ValidateCommandArg(arg); err != nil {
			return nil, fmt.Errorf("%w: argument %d %q: %w", errCommandLineRejectedArg, i+1, arg, err)
		}
	}
	return args, nil
}

// splitCommandLine tokenizes s by the rules documented on ParseCommandLine.
func splitCommandLine(s string) ([]string, error) {
	var (
		args    []string
		current strings.Builder
		started bool // a token has begun, so "" and '' produce empty arguments
		quote   rune // the open quote character, or 0
	)
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case quote == '\'':
			if r == '\'' {
				quote = 0
			} else {
				current.WriteRune(r)
			}
		case quote == '"':
			switch {
			case r == '"':
				quote = 0
			case r == '\\' && i+1 < len(runes) && (runes[i+1] == '"' || runes[i+1] == '\\'):
				i++
				current.WriteRune(runes[i])
			default:
				current.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
			started = true
		case r == '\\':
			if i+1 >= len(runes) {
				return nil, errCommandLineTrailingEsc
			}
			i++
			current.WriteRune(runes[i])
			started = true
		case unicode.IsSpace(r):
			if started {
				args = append(args, current.String())
				current.Reset()
				started = false
			}
		default:
			current.WriteRune(r)
			started = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("%w: missing closing %c", errCommandLineUnterminated, quote)
	}
	if started {
		args = append(args, current.String())
	}
	return args, nil
}

// RunConfiguredCommand runs the command line of a user setting directly (no
// shell), streaming its output.
//
// This function performs the following steps:
// - Parses cmd.Line with ParseCommandLine
// - Validates cmd.Env entries as NAME=value with a portable name
// - Runs argv in cmd.Dir with cmd.Env appended to the inherited environment,
// under cmd.Timeout when it is positive
//
// Parameters:
// - ctx: Cancels the command
// - cmd: The setting name, command line, and run conditions
//
// Returns:
// - nil when the command exits successfully
// - An error that names cmd.Setting for an invalid line, invalid environment,
// timeout, cancellation, or non-zero exit
//
// Side Effects:
// - Runs an external program chosen by the user's configuration
func RunConfiguredCommand(ctx context.Context, cmd ConfiguredCommand) error {
	if strings.TrimSpace(cmd.Setting) == "" {
		return errCommandSettingRequired
	}
	argv, err := ParseCommandLine(cmd.Line)
	if err != nil {
		return fmt.Errorf("invalid %s: %w", cmd.Setting, err)
	}
	if err = validateEnvEntries(cmd.Env); err != nil {
		return fmt.Errorf("invalid environment for %s: %w", cmd.Setting, err)
	}
	if cmd.Timeout < 0 {
		return fmt.Errorf("%s: %w (got %s)", cmd.Setting, errCommandTimeoutNegative, cmd.Timeout)
	}

	stdout, stderr := cmd.Stdout, cmd.Stderr
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}

	runCtx, cancel := ctx, context.CancelFunc(func() {})
	if cmd.Timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, cmd.Timeout)
	}
	defer cancel()

	executor := exec.NewValidatingExecutor(exec.NewBase(exec.WithWorkingDir(cmd.Dir), exec.WithEnv(cmd.Env)))
	err = executor.ExecuteStreaming(runCtx, stdout, stderr, argv[0], argv[1:]...)
	if err == nil {
		return nil
	}

	if cmd.Timeout > 0 {
		err = wrapTimeoutError(err, runCtx, CommandContext{Name: argv[0], Dir: cmd.Dir, Timeout: cmd.Timeout})
	} else if ctxErr := runCtx.Err(); ctxErr != nil && !errors.Is(err, ctxErr) {
		err = fmt.Errorf("%w (%w)", ctxErr, err)
	}
	return fmt.Errorf("%s command %q failed: %w", cmd.Setting, argv[0], err)
}

// validateEnvEntries checks that every entry is NAME=value with a portable name.
func validateEnvEntries(entries []string) error {
	for _, entry := range entries {
		name, _, found := strings.Cut(entry, "=")
		if !found || !envNamePattern.MatchString(name) {
			return fmt.Errorf("%w: %q must be NAME=value", errCommandEnvInvalid, entry)
		}
		if strings.ContainsRune(entry, 0) {
			return fmt.Errorf("%w: %s contains a NUL byte", errCommandEnvInvalid, name)
		}
	}
	return nil
}

// EnvDuration returns the duration in environment variable name, or def when
// it is unset or blank.
//
// Parameters:
// - name: The full variable name, e.g. "MAGE_X_POSTGRES_TIMEOUT"
// - def: The value used when the variable is unset or blank
//
// Returns:
// - The parsed duration (Go syntax such as 90s, 5m, or 1h30m)
// - An error naming the variable when the value does not parse or is negative
func EnvDuration(name string, def time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%w: %s=%q is not a duration; use a Go duration such as 90s, 5m, or 1h30m",
			errEnvValueInvalid, name, raw)
	}
	if d < 0 {
		return 0, fmt.Errorf("%w: %s=%q must not be negative", errEnvValueInvalid, name, raw)
	}
	return d, nil
}

// EnvBool returns the boolean in environment variable name, or def when it is
// unset or blank.
//
// Parameters:
// - name: The full variable name, e.g. "MAGE_X_POSTGRES_KEEP"
// - def: The value used when the variable is unset or blank
//
// Returns:
// - true for true/1/yes/on and false for false/0/no/off (case-insensitive)
// - An error naming the variable for any other value
func EnvBool(name string, def bool) (bool, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	switch strings.ToLower(raw) {
	case "":
		return def, nil
	case trueValue, "1", "yes", "on":
		return true, nil
	case falseValue, "0", "no", "off":
		return false, nil
	default:
		return false, fmt.Errorf("%w: %s=%q is not a boolean; use true or false", errEnvValueInvalid, name, raw)
	}
}

// captureCommand runs name with args through the validating executor in the
// current directory and returns its standard output. Standard error is kept
// out of the result so warnings cannot corrupt parsed output; it is included
// in the error when the command fails.
func captureCommand(ctx context.Context, name string, args ...string) (string, error) {
	return captureCommandEnv(ctx, nil, name, args...)
}

// captureCommandEnv is captureCommand with env appended to the inherited
// environment.
func captureCommandEnv(ctx context.Context, env []string, name string, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	executor := exec.NewValidatingExecutor(exec.NewBase(exec.WithEnv(env)))
	if err := executor.ExecuteStreaming(ctx, &stdout, &stderr, name, args...); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", fmt.Errorf("%w: %s", err, msg)
		}
		return "", err
	}
	return stdout.String(), nil
}
