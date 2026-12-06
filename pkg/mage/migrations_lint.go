package mage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	osexec "os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/mrz1836/mage-x/pkg/exec"
)

const (
	// migrationsLintPrefix starts every migrations:lint progress line.
	migrationsLintPrefix = "migrations:lint: "

	// squawkTitlePrefix starts the title of every squawk annotation, e.g.
	// squawk/require-concurrent-index-creation.
	squawkTitlePrefix = "squawk/"

	// squawkDocsURL is where squawk documents each rule, by name.
	squawkDocsURL = "https://squawkhq.com/docs/"

	// squawkExitViolations is squawk's exit status when it reports violations.
	// It also exits 1 for some tool errors (a missing file or a bad config), so
	// the status alone does not tell them apart: the JSON on stdout does.
	squawkExitViolations = 1

	// maxToolOutputInError caps how much of a failed tool's output an error repeats.
	maxToolOutputInError = 2000

	// migrationsLintSummaryHeading starts the migrations:lint step summary.
	migrationsLintSummaryHeading = "### Migration lint (squawk)\n\n"
)

// squawkRulePattern matches squawk rule names. Only names that match form a
// documentation link.
var squawkRulePattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// squawkViolation is one entry of squawk's --reporter=json output. Line and
// Column are 0-based; note and help are null when absent.
type squawkViolation struct {
	File     string `json:"file"`
	Line     int    `json:"line"`
	Column   int    `json:"column"`
	Level    string `json:"level"`
	Message  string `json:"message"`
	Note     string `json:"note"`
	Help     string `json:"help"`
	RuleName string `json:"rule_name"`
}

// capturedRun is the output and exit status of a tool that ran to completion.
type capturedRun struct {
	stdout   string
	stderr   string
	exitCode int
}

// migrationSelection is the set of migration files to lint and why.
type migrationSelection struct {
	files []string

	// base describes the comparison base when only changed files were
	// selected, and is empty otherwise.
	base string
}

// migrationsLinter carries the side-effecting dependencies of migrations:lint.
// newMigrationsLinter wires the real ones; tests construct it with fakes.
type migrationsLinter struct {
	// root is the absolute directory magex runs in; migration globs and the
	// paths squawk reports are relative to it.
	root string

	pathPrefix   func(ctx context.Context) (string, error)
	resolveBase  func(ctx context.Context) (BaseRef, bool, error)
	changedFiles func(ctx context.Context, base string, patterns []string) ([]FileChange, error)
	expandGlobs  func(root string, patterns []string) ([]string, error)
	ensureSquawk func(ctx context.Context) (string, error)
	runTool      func(ctx context.Context, dir, name string, args []string) (capturedRun, error)

	// out receives progress, violations, and annotations, and appends the
	// step summary.
	out actionsOutput
}

// newMigrationsLinter returns a linter for the repository at root that runs
// real commands.
func newMigrationsLinter(root string) *migrationsLinter {
	return &migrationsLinter{
		root:         root,
		pathPrefix:   gitPathPrefix,
		resolveBase:  ResolveBaseRef,
		changedFiles: ChangedFiles,
		expandGlobs:  ExpandGlobs,
		ensureSquawk: func(ctx context.Context) (string, error) {
			return EnsurePinnedBinary(ctx, SquawkBinary())
		},
		runTool: runCapturedTool,
		out:     defaultActionsOutput(),
	}
}

// lint implements migrations:lint.
func (l *migrationsLinter) lint(ctx context.Context, cfg migrationsLintConfig, opts migrationsLintOptions) error {
	for _, warning := range cfg.warnings {
		l.warn(warning)
	}

	all, err := l.expandGlobs(l.root, cfg.patterns)
	if err != nil {
		return fmt.Errorf("migrations:lint: %s: %w", EnvMigrationPaths, err)
	}
	if len(all) == 0 {
		return fmt.Errorf("migrations:lint: %w: %s=%q matches no files under %s; set it to comma-separated globs of your migration files, relative to the repository root (default %s)",
			errMigrationsNoFiles, EnvMigrationPaths, cfg.paths, l.root, DefaultMigrationPaths)
	}

	// The prefix maps git's repository-relative paths to the working
	// directory, so the check also works from a subdirectory such as a
	// module in a monorepo. Outside git there is no prefix.
	prefix, err := l.pathPrefix(ctx)
	if err != nil {
		prefix = ""
	}

	selection, err := l.selectFiles(ctx, cfg, opts, all, prefix)
	if err != nil {
		return err
	}
	if len(selection.files) == 0 {
		return l.skip(selection)
	}

	l.printf("Linting %d migration file(s):\n", len(selection.files))
	for _, file := range selection.files {
		l.printf("  %s\n", file)
	}

	violations, err := l.runSquawk(ctx, cfg, selection.files)
	if err != nil {
		return err
	}
	return l.report(selection, violations, prefix)
}

// selectFiles picks the migration files to lint from all, the files that
// match the globs.
func (l *migrationsLinter) selectFiles(ctx context.Context, cfg migrationsLintConfig, opts migrationsLintOptions,
	all []string, prefix string,
) (migrationSelection, error) {
	switch {
	case opts.all:
		l.logf("all=true: linting every migration file")
		return migrationSelection{files: all}, nil
	case !cfg.changedOnly:
		l.logf("%s=false: linting every migration file", EnvMigrationLintChangedOnly)
		return migrationSelection{files: all}, nil
	}

	base, ok, err := l.resolveBase(ctx)
	if err != nil {
		return migrationSelection{}, fmt.Errorf("migrations:lint: %w", err)
	}
	if !ok {
		l.logf("no comparison base found (set %s to choose one); linting every migration file", EnvBaseRef)
		return migrationSelection{files: all}, nil
	}

	changes, err := l.changedFiles(ctx, base.Commit, nil)
	if err != nil {
		return migrationSelection{}, fmt.Errorf("migrations:lint: %w", err)
	}
	changed := make(map[string]bool, len(changes))
	for _, change := range changes {
		if change.Status == ChangeDeleted {
			continue
		}
		if rel, inDir := strings.CutPrefix(change.Path, prefix); inDir {
			changed[rel] = true
		}
	}

	files := make([]string, 0, len(changed))
	for _, file := range all {
		if changed[file] {
			files = append(files, file)
		}
	}
	l.logf("checking migration files added or modified since %s", base)
	return migrationSelection{files: files, base: base.String()}, nil
}

// skip reports that no migration file changed since the base.
func (l *migrationsLinter) skip(selection migrationSelection) error {
	msg := fmt.Sprintf("%sno migration files were added or modified since %s; skipped squawk (all=true lints every migration file)",
		migrationsLintPrefix, selection.base)
	if err := l.out.emitAnnotation(AnnotationNotice, Annotation{Message: msg}); err != nil {
		return err
	}
	return l.out.appendStepSummary(migrationsLintSummaryHeading +
		"Skipped: no migration files were added or modified since " + markdownTableCell(selection.base) + ".\n")
}

// runSquawk installs squawk, runs it on files, and returns its violations.
func (l *migrationsLinter) runSquawk(ctx context.Context, cfg migrationsLintConfig, files []string) ([]squawkViolation, error) {
	bin, err := l.ensureSquawk(ctx)
	if errors.Is(err, ErrUnsupportedToolPlatform) {
		return nil, fmt.Errorf("migrations:lint: squawk cannot run on this machine: %w; run migrations:lint on linux (amd64, arm64), macOS (amd64, arm64), or windows/amd64",
			err)
	}
	if err != nil {
		return nil, fmt.Errorf("migrations:lint: install squawk: %w", err)
	}

	flags := squawkFlags(cfg)
	if cfg.pgVersion.value != "" {
		l.logf("running squawk %s (PostgreSQL version from %s)", strings.Join(flags, " "), cfg.pgVersion.source)
	} else {
		l.logf("running squawk %s", strings.Join(flags, " "))
	}

	args := append(append(flags, "--"), files...)
	run, err := l.runTool(ctx, l.root, bin, args)
	if err != nil {
		return nil, fmt.Errorf("migrations:lint: %w: %w", errMigrationsSquawkFailed, err)
	}
	return parseSquawkRun(run)
}

// squawkFlags returns the squawk options for cfg. Every value is attached with
// "=" so a path or version can never be read as another option.
func squawkFlags(cfg migrationsLintConfig) []string {
	flags := []string{"--reporter=json"}
	if cfg.squawkConfig != "" {
		flags = append(flags, "--config="+cfg.squawkConfig)
	}
	if cfg.pgVersion.value != "" {
		flags = append(flags, "--pg-version="+cfg.pgVersion.value)
	}
	return flags
}

// parseSquawkRun returns the violations of a finished squawk run, or an error
// when the run failed for another reason.
//
// squawk exits 0 with "[]" when it finds nothing and 1 with a JSON array of
// violations when it finds something. It also exits 1 for a missing file or
// an invalid config, but then prints an error to stderr and nothing on
// stdout, and 2 for invalid options. A run counts as violations only when it
// exited 1 and printed a non-empty JSON array.
func parseSquawkRun(run capturedRun) ([]squawkViolation, error) {
	var violations []squawkViolation
	decodeErr := json.Unmarshal([]byte(run.stdout), &violations)
	switch {
	case decodeErr == nil && run.exitCode == 0:
		return violations, nil
	case decodeErr == nil && run.exitCode == squawkExitViolations && len(violations) > 0:
		return violations, nil
	}

	detail := strings.TrimSpace(run.stderr)
	if detail == "" {
		detail = strings.TrimSpace(run.stdout)
	}
	if detail == "" {
		detail = "no output"
	}
	detail = truncateString(detail, maxToolOutputInError)
	if run.exitCode != 0 {
		return nil, fmt.Errorf("migrations:lint: %w: squawk exited with status %d: %s", errMigrationsSquawkFailed, run.exitCode, detail)
	}
	return nil, fmt.Errorf("migrations:lint: %w: unreadable JSON output: %w: %s", errMigrationsSquawkFailed, decodeErr, detail)
}

// report prints the violations, emits annotations in GitHub Actions, appends
// the step summary, and returns an error when there is any violation.
func (l *migrationsLinter) report(selection migrationSelection, violations []squawkViolation, prefix string) error {
	if len(violations) == 0 {
		l.logf("squawk found no problems in %d migration file(s)", len(selection.files))
		return l.out.appendStepSummary(migrationsLintSummary(selection, violations))
	}

	inGitHub := l.out.inGitHubActions()
	files := make(map[string]bool)
	var errs []error
	for _, v := range violations {
		files[v.File] = true
		l.printViolation(v)
		if inGitHub {
			// GitHub resolves annotation paths from the repository root.
			annotation := squawkAnnotation(v)
			annotation.File = prefix + annotation.File
			errs = append(errs, l.out.emitAnnotation(AnnotationError, annotation))
		}
	}
	l.logf("squawk found %d problem(s) in %d migration file(s)", len(violations), len(files))
	errs = append(errs, l.out.appendStepSummary(migrationsLintSummary(selection, violations)))

	failure := fmt.Errorf("migrations:lint: %w: %d problem(s) in %d file(s); fix them, or configure rules in .squawk.toml (see %s)",
		errMigrationsViolations, len(violations), len(files), EnvSquawkConfig)
	return errors.Join(append([]error{failure}, errs...)...)
}

// printViolation writes one violation as a compiler-style line followed by
// its note, help, and documentation link.
func (l *migrationsLinter) printViolation(v squawkViolation) {
	annotation := squawkAnnotation(v)
	annotation.Message = v.Message
	l.printf("%s\n", formatLocalAnnotation(AnnotationError, annotation))
	for _, detail := range squawkDetails(v) {
		l.printf("    %s\n", detail)
	}
}

// squawkAnnotation converts a violation to an error annotation titled
// squawk/<rule>, with 1-based line and column and the note, help, and
// documentation link appended to the message.
func squawkAnnotation(v squawkViolation) Annotation {
	message := v.Message
	if details := squawkDetails(v); len(details) > 0 {
		message += "\n" + strings.Join(details, "\n")
	}
	return Annotation{
		File:    v.File,
		Line:    v.Line + 1,
		Col:     v.Column + 1,
		Title:   squawkTitlePrefix + v.RuleName,
		Message: message,
	}
}

// squawkDetails returns the note, help, and documentation lines of a violation.
func squawkDetails(v squawkViolation) []string {
	var details []string
	if note := strings.TrimSpace(v.Note); note != "" {
		details = append(details, "note: "+note)
	}
	if help := strings.TrimSpace(v.Help); help != "" {
		details = append(details, "help: "+help)
	}
	if squawkRulePattern.MatchString(v.RuleName) {
		details = append(details, "docs: "+squawkDocsURL+v.RuleName)
	}
	return details
}

// migrationsLintSummary renders the step summary: a one-line result and, for
// violations, a table of file, line, rule, and message.
func migrationsLintSummary(selection migrationSelection, violations []squawkViolation) string {
	var b strings.Builder
	b.WriteString(migrationsLintSummaryHeading)

	scope := strconv.Itoa(len(selection.files)) + " migration file(s)"
	if selection.base != "" {
		scope += " added or modified since " + markdownTableCell(selection.base)
	}
	if len(violations) == 0 {
		b.WriteString("No problems in " + scope + ".\n")
		return b.String()
	}

	fmt.Fprintf(&b, "%d problem(s) in %s.\n\n", len(violations), scope)
	b.WriteString("| File | Line | Rule | Message |\n")
	b.WriteString("| --- | --- | --- | --- |\n")
	for _, v := range violations {
		message := v.Message
		if help := strings.TrimSpace(v.Help); help != "" {
			message += "\nhelp: " + help
		}
		fmt.Fprintf(&b, "| %s | %d | %s | %s |\n",
			markdownTableCell(v.File), v.Line+1, markdownTableCell(v.RuleName), markdownTableCell(message))
	}
	return b.String()
}

// markdownTableCell makes s safe inside a markdown table cell: pipes are
// escaped and line breaks become <br>.
func markdownTableCell(s string) string {
	s = strings.ReplaceAll(s, "|", `\|`)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.ReplaceAll(strings.TrimSpace(s), "\n", "<br>")
}

// printf writes progress to the output; a failed write must not fail the check.
func (l *migrationsLinter) printf(format string, args ...any) {
	if _, err := fmt.Fprintf(l.out.out, format, args...); err != nil {
		return
	}
}

// logf writes one progress line prefixed with migrations:lint.
func (l *migrationsLinter) logf(format string, args ...any) {
	l.printf(migrationsLintPrefix+format+"\n", args...)
}

// warn writes a warning, as a workflow command in GitHub Actions.
func (l *migrationsLinter) warn(msg string) {
	if err := l.out.emitAnnotation(AnnotationWarning, Annotation{Title: "migrations:lint", Message: msg}); err != nil {
		l.logf("warning: %s", msg)
	}
}

// gitPathPrefix returns the working directory relative to the root of its
// git repository, slash-separated with a trailing slash, or "" at the root.
func gitPathPrefix(ctx context.Context) (string, error) {
	out, err := gitOutput(ctx, "rev-parse", "--show-prefix")
	if err != nil {
		return "", fmt.Errorf("locate the working directory in its git repository: %w", err)
	}
	return strings.TrimSpace(out), nil
}

// runCapturedTool runs name with args in dir through the validating executor
// (no shell) and captures its output.
//
// A non-zero exit is not an error: it is reported in capturedRun.exitCode so
// the caller can interpret it. The error is reserved for a command that could
// not run, timed out (after the tool's default timeout from
// checkToolTimeout), was canceled, or was killed by a signal.
func runCapturedTool(ctx context.Context, dir, name string, args []string) (capturedRun, error) {
	timeout, _ := checkToolTimeout(name)
	runCtx, cancel := ctx, context.CancelFunc(func() {})
	if timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, timeout)
	}
	defer cancel()

	var stdout, stderr bytes.Buffer
	executor := exec.NewValidatingExecutor(exec.NewBase(exec.WithWorkingDir(dir)))
	err := executor.ExecuteStreaming(runCtx, &stdout, &stderr, name, args...)
	run := capturedRun{stdout: stdout.String(), stderr: stderr.String()}
	if err == nil {
		return run, nil
	}

	var exitErr *osexec.ExitError
	if runCtx.Err() == nil && errors.As(err, &exitErr) && exitErr.ExitCode() >= 0 {
		run.exitCode = exitErr.ExitCode()
		return run, nil
	}
	return run, wrapTimeoutError(err, runCtx, CommandContext{Name: filepath.Base(name), Dir: dir, Timeout: timeout})
}
