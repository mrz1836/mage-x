package mage

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/mrz1836/mage-x/pkg/common/fileops"
)

// GitHub Actions environment variables used by the CI output helpers.
const (
	envGitHubActions     = "GITHUB_ACTIONS"
	envGitHubStepSummary = "GITHUB_STEP_SUMMARY"
	envGitHubEnv         = "GITHUB_ENV"
)

const (
	// heredocDelimiterBytes is the random part of a GITHUB_ENV delimiter.
	heredocDelimiterBytes = 16

	// heredocDelimiterAttempts bounds the search for a delimiter absent from
	// the value; one attempt practically always suffices.
	heredocDelimiterAttempts = 8

	// maxExportNameLength caps the names ExportEnv accepts.
	maxExportNameLength = 255
)

// AnnotationLevel is the severity of a CI annotation.
type AnnotationLevel string

// Annotation levels, matching the GitHub Actions workflow commands.
const (
	AnnotationError   AnnotationLevel = "error"
	AnnotationWarning AnnotationLevel = "warning"
	AnnotationNotice  AnnotationLevel = "notice"
)

// Static errors for the CI output helpers.
var (
	errAnnotationLevel       = errors.New("unknown annotation level")
	errExportNameInvalid     = errors.New("invalid environment variable name")
	errExportNameReserved    = errors.New("environment variable name is reserved")
	errExportValueInvalid    = errors.New("invalid environment variable value")
	errHeredocDelimiterClash = errors.New("could not choose a delimiter absent from the value")
)

// Annotation is a finding attached to a file location. Every field is
// optional except Message.
type Annotation struct {
	// File is the path relative to the repository root.
	File string

	// Line and Col are 1-based; zero omits them.
	Line int
	Col  int

	// Title is a short label, e.g. the rule that fired.
	Title string

	// Message is the finding itself; it may span several lines.
	Message string
}

// actionsOutput writes CI output. The exported helpers use the process's
// stdout, environment, and crypto/rand; tests construct it with fakes.
type actionsOutput struct {
	out    io.Writer
	getenv func(string) string
	random io.Reader
}

// defaultActionsOutput returns the output used by the exported helpers.
func defaultActionsOutput() actionsOutput {
	return actionsOutput{out: os.Stdout, getenv: os.Getenv, random: rand.Reader}
}

// IsGitHubActions reports whether the process runs in GitHub Actions
// (GITHUB_ACTIONS=true).
func IsGitHubActions() bool {
	return defaultActionsOutput().inGitHubActions()
}

// EmitAnnotation writes an annotation to stdout.
//
// In GitHub Actions it writes a workflow command such as
// "::error file=a.sql,line=3,col=1,title=rule::message", escaping every value
// so tool output cannot inject other commands. Elsewhere it writes a readable
// line: "a.sql:3:1: error: [rule] message".
//
// Parameters:
// - level: AnnotationError, AnnotationWarning, or AnnotationNotice
// - a: The location, title, and message
//
// Returns:
// - An error for an unknown level or a failed write
func EmitAnnotation(level AnnotationLevel, a Annotation) error {
	return defaultActionsOutput().emitAnnotation(level, a)
}

// Notice writes a notice annotation without a location, e.g. to explain that
// a check was skipped.
//
// Parameters:
// - msg: The notice text
//
// Returns:
// - An error when the write fails
func Notice(msg string) error {
	return EmitAnnotation(AnnotationNotice, Annotation{Message: msg})
}

// AppendStepSummary appends markdown to the GitHub Actions job summary.
//
// Parameters:
// - markdown: The markdown to append; a trailing newline is added if missing
//
// Returns:
// - nil without doing anything when GITHUB_STEP_SUMMARY is not set
// - An error when the summary file cannot be written
func AppendStepSummary(markdown string) error {
	return defaultActionsOutput().appendStepSummary(markdown)
}

// ExportEnv makes name=value available to later steps.
//
// In GitHub Actions (GITHUB_ENV set) it appends "NAME<<DELIM\nvalue\nDELIM\n"
// to the GITHUB_ENV file, where DELIM is random (crypto/rand) and verified not
// to occur in the value, so a value cannot smuggle in other variables. Elsewhere
// it prints "export NAME='value'" to stdout, single-quoted for POSIX shells, so
// a caller can eval it.
//
// Parameters:
// - name: The variable name; it must match ^[A-Za-z_][A-Za-z0-9_]*$ and must
// not be reserved (case-insensitive): go command settings (GO followed by
// letters and digits, such as GOFLAGS, GOPROXY, GOSUMDB, and GOTOOLCHAIN, plus
// GO_EXTLINK_ENABLED and CGO_*); names starting with GITHUB_, RUNNER_,
// ACTIONS_, INPUT_, STATE_, GIT_, LD_, DYLD_, MAGE_X_, MAGEX_ (magex settings
// and tool pins), XDG_, NPM_CONFIG_, PIP_, PYTHON, or PERL5; the C toolchain
// (CC, CXX, AR, PKG_CONFIG, GCCGO); proxy and CA bundle settings such as
// HTTPS_PROXY, NO_PROXY, and SSL_CERT_FILE; and names that change how programs
// start, such as PATH, HOME, BASH_ENV, ZDOTDIR, PS4, NODE_OPTIONS,
// JAVA_TOOL_OPTIONS, DOTNET_STARTUP_HOOKS, GCONV_PATH, or LESSOPEN
// - value: The value; it may span lines but must not contain a NUL byte
//
// Returns:
// - An error for an invalid or reserved name, an invalid value, or a failed write
//
// Notes:
// - The current process's environment is not changed
func ExportEnv(name, value string) error {
	return defaultActionsOutput().exportEnv(name, value)
}

// inGitHubActions reports whether GITHUB_ACTIONS is "true".
func (o actionsOutput) inGitHubActions() bool {
	return o.getenv(envGitHubActions) == trueValue
}

// emitAnnotation implements EmitAnnotation.
func (o actionsOutput) emitAnnotation(level AnnotationLevel, a Annotation) error {
	switch level {
	case AnnotationError, AnnotationWarning, AnnotationNotice:
	default:
		return fmt.Errorf("%w: %q", errAnnotationLevel, level)
	}

	line := formatLocalAnnotation(level, a)
	if o.inGitHubActions() {
		line = formatGitHubAnnotation(level, a)
	}
	if _, err := fmt.Fprintln(o.out, line); err != nil {
		return fmt.Errorf("failed to write annotation: %w", err)
	}
	return nil
}

// formatGitHubAnnotation renders a GitHub Actions workflow command.
func formatGitHubAnnotation(level AnnotationLevel, a Annotation) string {
	params := make([]string, 0, 4)
	if a.File != "" {
		params = append(params, "file="+escapeGitHubProperty(filepath.ToSlash(a.File)))
	}
	if a.Line > 0 {
		params = append(params, "line="+strconv.Itoa(a.Line))
	}
	if a.Col > 0 {
		params = append(params, "col="+strconv.Itoa(a.Col))
	}
	if a.Title != "" {
		params = append(params, "title="+escapeGitHubProperty(a.Title))
	}

	command := "::" + string(level)
	if len(params) > 0 {
		command += " " + strings.Join(params, ",")
	}
	return command + "::" + escapeGitHubMessage(a.Message)
}

// formatLocalAnnotation renders a compiler-style line that terminals and
// editors link to the file.
func formatLocalAnnotation(level AnnotationLevel, a Annotation) string {
	var b strings.Builder
	if a.File != "" {
		b.WriteString(filepath.ToSlash(a.File))
		if a.Line > 0 {
			b.WriteString(":" + strconv.Itoa(a.Line))
			if a.Col > 0 {
				b.WriteString(":" + strconv.Itoa(a.Col))
			}
		}
		b.WriteString(": ")
	}
	b.WriteString(string(level) + ": ")
	if a.Title != "" {
		b.WriteString("[" + a.Title + "] ")
	}
	b.WriteString(a.Message)
	return b.String()
}

// escapeGitHubProperty escapes an annotation property value. On top of
// escapeGitHubValue it encodes ":", which the runner's parser would otherwise
// treat as part of the "::" separator.
func escapeGitHubProperty(s string) string {
	return strings.ReplaceAll(escapeGitHubValue(s), ":", "%3A")
}

// appendStepSummary implements AppendStepSummary.
func (o actionsOutput) appendStepSummary(markdown string) error {
	path := o.getenv(envGitHubStepSummary)
	if path == "" {
		return nil
	}
	if !strings.HasSuffix(markdown, "\n") {
		markdown += "\n"
	}
	return appendToFile(path, markdown, "step summary")
}

// exportEnv implements ExportEnv.
func (o actionsOutput) exportEnv(name, value string) error {
	if err := validateExportName(name); err != nil {
		return err
	}
	if strings.ContainsRune(value, 0) {
		return fmt.Errorf("%w: %s contains a NUL byte", errExportValueInvalid, name)
	}

	if path := o.getenv(envGitHubEnv); path != "" {
		delimiter, err := o.heredocDelimiter(value)
		if err != nil {
			return fmt.Errorf("export %s: %w", name, err)
		}
		return appendToFile(path, name+"<<"+delimiter+"\n"+value+"\n"+delimiter+"\n", envGitHubEnv)
	}

	if _, err := fmt.Fprintf(o.out, "export %s=%s\n", name, shellSingleQuote(value)); err != nil {
		return fmt.Errorf("failed to write export for %s: %w", name, err)
	}
	return nil
}

// heredocDelimiter returns a random delimiter that does not occur in value.
func (o actionsOutput) heredocDelimiter(value string) (string, error) {
	buf := make([]byte, heredocDelimiterBytes)
	for range heredocDelimiterAttempts {
		if _, err := io.ReadFull(o.random, buf); err != nil {
			return "", fmt.Errorf("generate delimiter: %w", err)
		}
		delimiter := "MAGEX_EOF_" + hex.EncodeToString(buf)
		if !strings.Contains(value, delimiter) {
			return delimiter, nil
		}
	}
	return "", errHeredocDelimiterClash
}

// validateExportName checks a variable name for ExportEnv.
func validateExportName(name string) error {
	if len(name) > maxExportNameLength || !envNamePattern.MatchString(name) {
		return fmt.Errorf("%w: %q must match ^[A-Za-z_][A-Za-z0-9_]*$", errExportNameInvalid, name)
	}

	// Names are compared case-insensitively: Windows treats them that way, and
	// many tools read both HTTPS_PROXY and https_proxy.
	upper := strings.ToUpper(name)

	// Every go command setting is GO plus letters and digits (GOFLAGS,
	// GOPROXY, GOSUMDB, GOTOOLCHAIN, GO111MODULE, ...), except
	// GO_EXTLINK_ENABLED; names such as GOOGLE_PROJECT or GOOSE_DBSTRING
	// belong to other tools and stay allowed.
	if goToolchainNamePattern.MatchString(upper) || upper == "GO_EXTLINK_ENABLED" {
		return fmt.Errorf("%w: %s (go command settings are reserved)", errExportNameReserved, name)
	}

	reservedPrefixes := []string{
		// The runner, actions, and their inputs and state
		"GITHUB_", "RUNNER_", "ACTIONS_", "INPUT_", "STATE_",
		// git, the dynamic loader, cgo, and magex itself, including tool pins
		"GIT_", "LD_", "DYLD_", "CGO_", EnvPrefix, "MAGEX_",
		// Settings that load code, configuration, or packages from elsewhere
		"XDG_", "NPM_CONFIG_", "PIP_", "PYTHON", "PERL5",
	}
	for _, prefix := range reservedPrefixes {
		if strings.HasPrefix(upper, prefix) {
			return fmt.Errorf("%w: %s (names starting with %s are reserved)", errExportNameReserved, name, prefix)
		}
	}

	switch upper {
	case EnvPath, "HOME", "SHELL", "IFS", "ENV", "BASH_ENV", "ZDOTDIR", "PROMPT_COMMAND", "PS4",
		"NODE_OPTIONS", "RUBYOPT", "RUBYLIB", "JAVA_TOOL_OPTIONS", "JDK_JAVA_OPTIONS", "_JAVA_OPTIONS",
		"DOTNET_STARTUP_HOOKS", "GCONV_PATH", "LESSOPEN", "LESSCLOSE",
		// The C toolchain the go command and other builds pick up
		"CC", "CXX", "AR", "PKG_CONFIG", "GCCGO",
		// Proxies and CA bundles redirect or intercept later downloads.
		"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "FTP_PROXY",
		"SSL_CERT_FILE", "SSL_CERT_DIR", "CURL_CA_BUNDLE", "REQUESTS_CA_BUNDLE", "NODE_EXTRA_CA_CERTS":
		return fmt.Errorf("%w: %s", errExportNameReserved, name)
	}
	return nil
}

// goToolchainNamePattern matches the names of go command settings, uppercased.
var goToolchainNamePattern = regexp.MustCompile(`^GO[A-Z0-9]*$`)

// shellSingleQuote quotes s for a POSIX shell: everything inside single
// quotes is literal, and each embedded single quote is written as a closing
// quote, a backslash-escaped quote, and an opening quote.
func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// appendToFile appends data to the file at path, creating it with owner-only
// permissions if needed. GitHub Actions hands steps files such as
// GITHUB_STEP_SUMMARY and GITHUB_ENV to append to; what labels the file in errors.
func appendToFile(path, data, what string) (err error) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, fileops.PermFileSensitive) //nolint:gosec // G304: the path is provided by the GitHub Actions runner
	if err != nil {
		return fmt.Errorf("failed to open %s file: %w", what, err)
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("failed to close %s file: %w", what, closeErr)
		}
	}()

	if _, err = f.WriteString(data); err != nil {
		return fmt.Errorf("failed to write %s: %w", what, err)
	}
	return nil
}
