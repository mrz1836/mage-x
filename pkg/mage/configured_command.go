package mage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	osexec "os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mrz1836/mage-x/pkg/exec"
)

// Static errors for configured commands and env settings.
var (
	errCommandLineEmpty         = errors.New("command line is empty")
	errCommandLineInvalidText   = errors.New("command line is not valid text")
	errCommandLineUnterminated  = errors.New("command line has an unterminated quote")
	errCommandLineRejectedArg   = errors.New("command line argument rejected")
	errCommandLineBadVariable   = errors.New("unsupported variable reference")
	errCommandLineUnsetVariable = errors.New("command line references a variable that is not set")
	errCommandArgControlChar    = errors.New("contains a control character other than tab")
	errCommandArgInvalidUTF8    = errors.New("is not valid UTF-8")
	errCommandLineEnvAssignment = errors.New("command line starts with an environment assignment")
	errConfiguredNotFound       = errors.New("executable not found")
	errCommandInCurrentDir      = errors.New("executable found only in the current directory; write it as ./name")
	errCommandStart             = errors.New("command could not be started")
	errCommandSettingRequired   = errors.New("configured command needs the name of its setting")
	errCommandTimeoutNegative   = errors.New("configured command timeout must not be negative")
	errCommandEnvInvalid        = errors.New("invalid environment entry")
	errEnvValueInvalid          = errors.New("invalid environment variable value")
)

var (
	// envNamePattern matches a portable environment variable name.
	envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

	// envAssignmentPattern matches a word that a shell would read as a
	// NAME=value assignment, capturing NAME.
	envAssignmentPattern = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)=`)
)

// ConfiguredCommand is a command line taken from a user setting (an env var
// or a .mage.yaml value) and the conditions to run it under.
type ConfiguredCommand struct {
	// Setting names where Line came from, e.g. "MAGE_X_MIGRATE_COMMAND". Every
	// error mentions it so users know what to fix. Required.
	Setting string

	// Line is the command line. It is split and expanded by ExpandCommandLine,
	// never by a shell.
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

// ParseCommandLine splits a command line from a setting into argv the way a
// POSIX shell splits words, without running a shell and without expanding
// anything.
//
// Splitting rules:
// - Unquoted ASCII spaces, tabs, and newlines (CR or LF) separate arguments;
// other Unicode spaces, such as a non-breaking space, are ordinary characters
// - 'single quotes' keep everything inside literally
// - "double quotes" keep everything inside literally, except that a backslash
// escapes ", \, and $, and a backslash-newline is removed
// - Outside quotes, a backslash-newline is a line continuation and is removed,
// and a backslash escapes only whitespace, quotes, \, and $; any other
// backslash is kept, so C:\tools\migrate.exe stays as written
// - Adjacent pieces join: --name="a b" is one argument, --name=a b
// - $ is an ordinary character here; ExpandCommandLine expands variables
//
// Windows paths: write a path with spaces in single quotes
// ('C:\Program Files\tool\migrate.exe'). A UNC path needs its leading
// backslashes doubled (\\\\server\share\migrate.exe) or single quotes, because
// \\ is an escaped backslash; and in double quotes a path must not end in a
// backslash, which would escape the closing quote.
//
// No globbing, pipes, redirection, or command separators exist: characters
// such as ;, &, |, <, >, `, and $( are ordinary characters passed to the
// program as written, because no shell ever sees the line. Arguments must be
// valid UTF-8 without control characters other than tab. The command name must
// not be empty and must not look like a NAME=value assignment: without a shell
// it would be run as a program, so set variables in the environment instead.
//
// Parameters:
// - s: The command line
//
// Returns:
// - argv, with the command name first
// - An error for an empty line, invalid text, an unterminated quote, a leading
// NAME=value word, or a rejected argument; errors name the argument's
// position, never its value
func ParseCommandLine(s string) ([]string, error) {
	return parseCommandLine(s, nil)
}

// ExpandCommandLine splits a command line like ParseCommandLine and also
// expands variable references, as RunConfiguredCommand does before running a
// setting.
//
// Expansion rules:
// - $NAME and ${NAME} (NAME matching [A-Za-z_][A-Za-z0-9_]*) are replaced by
// the variable's value outside quotes and inside double quotes; single quotes
// keep them literal, and \$ escapes them
// - $$ is a literal $, and a $ not followed by a name or { is kept as is
// - The value is never split or globbed: an argument stays one argv element
// even when the value contains spaces or quotes
// - As in sh, an argument made only of unquoted references that expand to
// nothing is dropped, so "migrate ${VERBOSE} up" works with VERBOSE empty;
// a quoted reference ("${VERBOSE}") keeps an empty argument
// - Any other ${...} form, such as ${NAME:-default}, is an error, as is a
// reference to a variable that is not set
//
// When the program is an interpreter (sh -c, psql -c, ...), an expanded value
// becomes part of its code. Reference the variable inside the inner program
// instead (sh -c 'migrate -database "$DATABASE_URL" up'), and never put
// CI-provided pull request data such as branch names or titles into a command.
//
// Parameters:
// - s: The command line, e.g. "migrate -database ${DATABASE_URL} up"
// - lookup: Returns a variable's value and whether it is set; nil selects
// os.LookupEnv
//
// Returns:
// - argv, with the command name first
// - An error for anything ParseCommandLine rejects, an unsupported ${...}
// form, or an unset variable (named in the error); values are never included
func ExpandCommandLine(s string, lookup func(name string) (string, bool)) ([]string, error) {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	return parseCommandLine(s, lookup)
}

// parseCommandLine checks the text of s, splits it, expanding variables when
// lookup is not nil, and validates the arguments.
func parseCommandLine(s string, lookup func(string) (string, bool)) ([]string, error) {
	if !utf8.ValidString(s) {
		return nil, fmt.Errorf("%w: invalid UTF-8", errCommandLineInvalidText)
	}
	for _, r := range s {
		if unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r' {
			return nil, fmt.Errorf("%w: control character %U", errCommandLineInvalidText, r)
		}
	}

	scanner := &commandLineScanner{runes: []rune(s), lookup: lookup}
	args, err := scanner.split()
	if err != nil {
		return nil, err
	}
	if len(args) == 0 {
		return nil, errCommandLineEmpty
	}
	if args[0] == "" {
		return nil, fmt.Errorf("%w: the command name must not be empty", errCommandLineRejectedArg)
	}
	// Without a shell, NAME=value would be run as a program name, and the
	// error would print the value (often a password).
	if name := envAssignmentPattern.FindStringSubmatch(args[0]); name != nil {
		return nil, fmt.Errorf("%w: the command starts with %s=...; set environment variables in the env files, not in the command",
			errCommandLineEnvAssignment, name[1])
	}
	for i, arg := range args {
		if err := validateConfiguredArg(arg); err != nil {
			return nil, fmt.Errorf("%w: argument %d: %w", errCommandLineRejectedArg, i+1, err)
		}
	}
	return args, nil
}

// validateConfiguredArg checks one argument of a configured command.
//
// Configured commands run argv directly, never through a shell, so shell
// metacharacters carry no meaning and are not rejected: a realistic command
// such as psql -c "select 1; select 2", or a URL containing & or >, must
// work. Only text that cannot be a sensible argument is refused: invalid
// UTF-8 (an expanded value may contain it), NUL, and other control characters
// except tab.
func validateConfiguredArg(arg string) error {
	if !utf8.ValidString(arg) {
		return errCommandArgInvalidUTF8
	}
	if strings.ContainsFunc(arg, func(r rune) bool { return unicode.IsControl(r) && r != '\t' }) {
		return errCommandArgControlChar
	}
	return nil
}

// Characters a backslash escapes outside quotes and inside double quotes.
const (
	unquotedEscapes     = " \t\n\r'\"\\$"
	doubleQuotedEscapes = "\"\\$"
)

// commandLineScanner splits one command line into arguments.
type commandLineScanner struct {
	runes   []rune
	pos     int
	lookup  func(string) (string, bool) // nil leaves $ literal
	args    []string
	current strings.Builder
	started bool // an argument has begun
	quoted  bool // the current argument contains quotes, so it is kept even when empty
}

// split tokenizes the whole line.
func (sc *commandLineScanner) split() ([]string, error) {
	for sc.pos < len(sc.runes) {
		r := sc.next()
		var err error
		switch r {
		case ' ', '\t', '\n', '\r':
			sc.endArg()
		case '\'':
			err = sc.singleQuoted()
		case '"':
			err = sc.doubleQuoted()
		case '\\':
			sc.backslash(unquotedEscapes)
		case '$':
			err = sc.dollar()
		default:
			sc.write(r)
		}
		if err != nil {
			return nil, err
		}
	}
	sc.endArg()
	return sc.args, nil
}

// next consumes and returns the next rune.
func (sc *commandLineScanner) next() rune {
	r := sc.runes[sc.pos]
	sc.pos++
	return r
}

// hasPrefix reports whether the unconsumed input starts with s.
func (sc *commandLineScanner) hasPrefix(s string) bool {
	return strings.HasPrefix(string(sc.runes[sc.pos:min(sc.pos+len(s), len(sc.runes))]), s)
}

// write appends r to the current argument.
func (sc *commandLineScanner) write(r rune) {
	sc.current.WriteRune(r)
	sc.started = true
}

// endArg finishes the current argument, if one has begun.
//
// Like sh, an argument that is empty and unquoted, which can only come from
// unquoted references to empty variables, is dropped, so an optional flag
// held in a variable can be left empty; empty double or single quotes keep an
// empty argument.
func (sc *commandLineScanner) endArg() {
	if sc.started && (sc.current.Len() > 0 || sc.quoted) {
		sc.args = append(sc.args, sc.current.String())
	}
	sc.current.Reset()
	sc.started = false
	sc.quoted = false
}

// backslash handles a backslash that was just consumed. A backslash-newline
// (LF or CRLF) is a line continuation and disappears; before a character in
// escapable the backslash keeps that character literally; otherwise the
// backslash itself is literal.
func (sc *commandLineScanner) backslash(escapable string) {
	switch {
	case sc.hasPrefix("\n"):
		sc.pos++
	case sc.hasPrefix("\r\n"):
		sc.pos += 2
	case sc.pos < len(sc.runes) && strings.ContainsRune(escapable, sc.runes[sc.pos]):
		sc.write(sc.next())
	default:
		sc.write('\\')
	}
}

// singleQuoted consumes a single-quoted piece; the opening quote is consumed.
func (sc *commandLineScanner) singleQuoted() error {
	sc.started = true
	sc.quoted = true
	for sc.pos < len(sc.runes) {
		r := sc.next()
		if r == '\'' {
			return nil
		}
		sc.write(r)
	}
	return fmt.Errorf("%w: missing closing '", errCommandLineUnterminated)
}

// doubleQuoted consumes a double-quoted piece; the opening quote is consumed.
func (sc *commandLineScanner) doubleQuoted() error {
	sc.started = true
	sc.quoted = true
	for sc.pos < len(sc.runes) {
		r := sc.next()
		switch r {
		case '"':
			return nil
		case '\\':
			sc.backslash(doubleQuotedEscapes)
		case '$':
			if err := sc.dollar(); err != nil {
				return err
			}
		default:
			sc.write(r)
		}
	}
	return fmt.Errorf("%w: missing closing \"", errCommandLineUnterminated)
}

// dollar handles a $ that was just consumed.
func (sc *commandLineScanner) dollar() error {
	if sc.lookup == nil || sc.pos >= len(sc.runes) {
		sc.write('$')
		return nil
	}
	switch r := sc.runes[sc.pos]; {
	case r == '$':
		sc.pos++
		sc.write('$')
		return nil
	case r == '{':
		end := sc.pos + 1
		for end < len(sc.runes) && sc.runes[end] != '}' {
			end++
		}
		if end == len(sc.runes) {
			return fmt.Errorf("%w: missing } after ${", errCommandLineBadVariable)
		}
		name := string(sc.runes[sc.pos+1 : end])
		if !envNamePattern.MatchString(name) {
			return fmt.Errorf("%w: only ${NAME} is expanded, not ${%s}", errCommandLineBadVariable, name)
		}
		sc.pos = end + 1
		return sc.expand(name)
	case r == '_' || isASCIILetter(r):
		start := sc.pos
		for sc.pos < len(sc.runes) && isEnvNameRune(sc.runes[sc.pos]) {
			sc.pos++
		}
		return sc.expand(string(sc.runes[start:sc.pos]))
	default:
		sc.write('$')
		return nil
	}
}

// expand appends the value of variable name to the current argument.
func (sc *commandLineScanner) expand(name string) error {
	value, ok := sc.lookup(name)
	if !ok {
		return fmt.Errorf("%w: %s", errCommandLineUnsetVariable, name)
	}
	sc.current.WriteString(value)
	sc.started = true
	return nil
}

// isASCIILetter reports whether r is an ASCII letter.
func isASCIILetter(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

// isEnvNameRune reports whether r may appear in a variable name after its
// first character.
func isEnvNameRune(r rune) bool {
	return r == '_' || isASCIILetter(r) || (r >= '0' && r <= '9')
}

// envLookup returns a lookup over KEY=VALUE entries in which later entries
// win, matching how a child process sees duplicate names. Names compare
// case-insensitively on Windows, as they do there.
func envLookup(entries []string) func(string) (string, bool) {
	key := func(name string) string {
		if runtime.GOOS == OSWindows {
			return strings.ToUpper(name)
		}
		return name
	}
	values := make(map[string]string, len(entries))
	for _, entry := range entries {
		if name, value, ok := strings.Cut(entry, "="); ok && name != "" {
			values[key(name)] = value
		}
	}
	return func(name string) (string, bool) {
		value, ok := values[key(name)]
		return value, ok
	}
}

// RunConfiguredCommand runs the command line of a user setting directly (no
// shell), streaming its output.
//
// This function performs the following steps:
// - Validates cmd.Env entries as NAME=value with a portable name
// - Splits cmd.Line with ExpandCommandLine, expanding $NAME and ${NAME} from
// the environment the command will get: the inherited environment with PWD
// (see below) and cmd.Env applied on top
// - Runs argv in cmd.Dir with cmd.Env appended to the inherited environment,
// under cmd.Timeout when it is positive. When cmd.Dir is set, PWD is set to its
// absolute path (except on Windows) so tools that read PWD agree with the
// working directory; an explicit PWD in cmd.Env takes precedence
//
// Parameters:
// - ctx: Cancels the command
// - cmd: The setting name, command line, and run conditions
//
// Returns:
// - nil when the command exits successfully
// - An error that names cmd.Setting for an invalid line, an unset variable,
// invalid environment, a missing executable, timeout, cancellation, or
// non-zero exit. Errors name the command by its first word as written in the
// setting, before expansion, and never include an argument or an expanded
// value, which may be a secret such as a database URL.
//
// Side Effects:
// - Runs an external program chosen by the user's configuration
func RunConfiguredCommand(ctx context.Context, cmd ConfiguredCommand) error {
	if strings.TrimSpace(cmd.Setting) == "" {
		return errCommandSettingRequired
	}
	if err := validateEnvEntries(cmd.Env); err != nil {
		return fmt.Errorf("invalid environment for %s: %w", cmd.Setting, err)
	}
	env, err := commandEnv(cmd.Dir, cmd.Env, runtime.GOOS)
	if err != nil {
		return fmt.Errorf("%s: %w", cmd.Setting, err)
	}
	argv, err := ExpandCommandLine(cmd.Line, envLookup(append(os.Environ(), env...)))
	if err != nil {
		return fmt.Errorf("invalid %s: %w", cmd.Setting, err)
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

	// The plain executor runs argv without a shell; the validating one would
	// reject the shell metacharacters that validateConfiguredArg deliberately
	// allows.
	executor := exec.NewBase(exec.WithWorkingDir(cmd.Dir), exec.WithEnv(env))
	err = executor.ExecuteStreaming(runCtx, stdout, stderr, argv[0], argv[1:]...)
	if err == nil {
		return nil
	}

	// Errors name the command by its first word as written in the setting:
	// the expanded one may be (or contain) a secret.
	name := configuredCommandName(cmd.Line)
	err = sanitizeCommandError(err)
	if cmd.Timeout > 0 {
		err = wrapTimeoutError(err, runCtx, CommandContext{Name: name, Dir: cmd.Dir, Timeout: cmd.Timeout})
	} else if ctxErr := runCtx.Err(); ctxErr != nil && !errors.Is(err, ctxErr) {
		err = fmt.Errorf("%w (%w)", ctxErr, err)
	}
	return fmt.Errorf("%s command %q failed: %w", cmd.Setting, name, err)
}

// configuredCommandName returns the first word of line before expansion, the
// name errors use for a configured command.
func configuredCommandName(line string) string {
	if args, err := ParseCommandLine(line); err == nil {
		return args[0]
	}
	return "(unparsable)"
}

// sanitizeCommandError reduces an executor error to text that holds no
// argument and no expanded value. The executor wraps the cause in a message
// that lists every argument, and os/exec's start errors repeat the program
// path, which an expansion may have produced; both are replaced. Exit
// statuses, signals, and context errors carry no values and are kept.
func sanitizeCommandError(err error) error {
	if cause := errors.Unwrap(err); cause != nil {
		err = cause
	}
	var execErr *osexec.Error
	if errors.As(err, &execErr) {
		switch {
		case errors.Is(execErr.Err, osexec.ErrDot):
			return errCommandInCurrentDir
		case errors.Is(execErr.Err, fs.ErrPermission):
			return fmt.Errorf("%w: %w", errCommandStart, fs.ErrPermission)
		default:
			return errConfiguredNotFound
		}
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		// A name with a path separator skips the PATH lookup, so a missing
		// file is reported by the start itself.
		if errors.Is(pathErr.Err, fs.ErrNotExist) {
			return errConfiguredNotFound
		}
		// Only the errno (e.g. permission denied) is kept; it holds no path.
		return fmt.Errorf("%w: %w", errCommandStart, pathErr.Err)
	}
	return err
}

// commandEnv returns the entries to append to the inherited environment of a
// command that runs in dir.
//
// The executor sets the child's environment explicitly, so os/exec does not
// update PWD for dir as it does for an implicit environment, and the child
// would inherit magex's PWD. Tools that trust PWD over getcwd, such as make and
// many shells, would then work in the wrong directory. On non-Windows systems
// a PWD entry for the absolute dir therefore comes first, so an explicit PWD in
// extra still wins.
func commandEnv(dir string, extra []string, goos string) ([]string, error) {
	if dir == "" || goos == OSWindows {
		return extra, nil
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve working directory %s: %w", dir, err)
	}
	return append([]string{"PWD=" + abs}, extra...), nil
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
