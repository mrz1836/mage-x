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
	"unicode"
	"unicode/utf8"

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

	// squawkNoFilesMessage starts what squawk prints on stderr when none of
	// its path arguments is left to lint, e.g. because excluded_paths in the
	// squawk config covers them all. With --no-error-on-unmatched-pattern it
	// still exits 0 and prints "[]".
	squawkNoFilesMessage = "Failed to find files for provided patterns"

	// squawkCheckingFile and squawkSkippingFile start squawk's --verbose log
	// messages for a file it lints and for one excluded_paths skips.
	squawkCheckingFile = "checking file path: "
	squawkSkippingFile = "skipping excluded file path: "

	// maxToolOutputInError caps how much of a failed tool's output an error repeats.
	maxToolOutputInError = 2000

	// maxLintSummaryRows caps the violations table in the step summary, which
	// GitHub limits to 1 MiB per step.
	maxLintSummaryRows = 200

	// migrationsLintSummaryHeading starts the migrations:lint step summary.
	migrationsLintSummaryHeading = "### Migration lint (squawk)\n\n"
)

var (
	// squawkRulePattern matches squawk rule names. Only names that match form
	// a documentation link.
	squawkRulePattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

	// squawkLogPattern matches the level of a squawk --verbose log line, which
	// may be wrapped in terminal color codes.
	squawkLogPattern = regexp.MustCompile(`\[(?:TRACE|DEBUG|INFO|WARN)\]`)
)

// squawkViolation is one entry of squawk's --reporter=json output. Line and
// Column are 0-based, and Column counts bytes; note and help are null when
// absent.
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

// squawkResult is what a squawk run found.
type squawkResult struct {
	violations []squawkViolation

	// nothingLinted is set when squawk skipped every file it was given,
	// because excluded_paths in its config covers them.
	nothingLinted bool

	// checked and excluded count the files squawk reported checking and
	// skipping through excluded_paths in its --verbose log.
	checked  int
	excluded int
}

// lintedOf returns how many of total files squawk checked, and how many
// excluded_paths left out, when its log accounts for every file; otherwise
// it returns total and 0.
func (r squawkResult) lintedOf(total int) (linted, excluded int) {
	if r.excluded > 0 && r.checked+r.excluded == total {
		return r.checked, r.excluded
	}
	return total, 0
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
	readFile     func(rel string) ([]byte, error)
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
		// ReadRegularFile refuses symlinks, so a link in the repository cannot
		// make the check read, and then print, a file outside it.
		readFile: func(rel string) ([]byte, error) { return ReadRegularFile(root, rel) },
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
	// module in a monorepo.
	prefix, prefixErr := l.pathPrefix(ctx)
	selection, err := l.selectFiles(ctx, cfg, opts, all, prefix, prefixErr)
	if err != nil {
		return err
	}
	if len(selection.files) == 0 {
		return l.skip(
			"no migration files were added or modified since "+selection.base+"; skipped squawk (all=true lints every migration file)",
			"no migration files were added or modified since "+selection.base,
		)
	}

	sources, err := l.readMigrations(selection.files)
	if err != nil {
		return err
	}
	var list strings.Builder
	fmt.Fprintf(&list, "Linting %d migration file(s):\n", len(selection.files))
	for _, file := range selection.files {
		list.WriteString("  " + file + "\n")
	}
	l.writeRepoText(list.String())

	result, err := l.runSquawk(ctx, cfg, selection.files)
	if err != nil {
		return err
	}
	if result.nothingLinted {
		reason := fmt.Sprintf("squawk linted none of the %d selected migration file(s): excluded_paths in the squawk config covers them all",
			len(selection.files))
		return l.skip(reason, reason)
	}
	for i := range result.violations {
		v := &result.violations[i]
		v.Column = characterColumn(sources[v.File], v.Line, v.Column)
	}
	return l.report(selection, result, prefix)
}

// selectFiles picks the migration files to lint from all, the files that
// match the globs. prefix and prefixErr are the result of pathPrefix, needed
// only to compare against a base.
func (l *migrationsLinter) selectFiles(ctx context.Context, cfg migrationsLintConfig, opts migrationsLintOptions,
	all []string, prefix string, prefixErr error,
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
	if prefixErr != nil {
		return migrationSelection{}, fmt.Errorf("migrations:lint: %w", prefixErr)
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

// readMigrations checks that every file has a name magex can print and pass
// to squawk, and UTF-8 content, and returns the contents by path.
func (l *migrationsLinter) readMigrations(files []string) (map[string][]byte, error) {
	sources := make(map[string][]byte, len(files))
	for _, file := range files {
		// A path is printed on its own line, so a control character (a
		// newline could start a workflow command) is rejected. Any other
		// character is fine: squawk runs without a shell.
		if strings.IndexFunc(file, unicode.IsControl) >= 0 {
			return nil, fmt.Errorf("migrations:lint: %w: %q contains control characters; rename it", errMigrationsFileInvalid, file)
		}
		data, err := l.readFile(file)
		if err != nil {
			return nil, fmt.Errorf("migrations:lint: %w: %w", errMigrationsFileInvalid, err)
		}
		if !utf8.Valid(data) {
			return nil, fmt.Errorf("migrations:lint: %w: %s is not valid UTF-8; squawk reads migrations as UTF-8, so convert it",
				errMigrationsFileInvalid, file)
		}
		sources[file] = data
	}
	return sources, nil
}

// skip passes the check with a notice and a step summary line explaining why
// nothing was linted.
func (l *migrationsLinter) skip(notice, summary string) error {
	if err := l.out.emitAnnotation(AnnotationNotice, Annotation{Message: migrationsLintPrefix + notice}); err != nil {
		return err
	}
	return l.out.appendStepSummary(migrationsLintSummaryHeading + "Skipped: " + markdownTableCell(summary) + ".\n")
}

// runSquawk installs squawk, runs it on files, and returns what it found.
func (l *migrationsLinter) runSquawk(ctx context.Context, cfg migrationsLintConfig, files []string) (squawkResult, error) {
	bin, err := l.ensureSquawk(ctx)
	if errors.Is(err, ErrUnsupportedToolPlatform) {
		return squawkResult{}, fmt.Errorf("migrations:lint: squawk cannot run on this machine: %w; run migrations:lint on linux (amd64, arm64), macOS (amd64, arm64), or windows/amd64",
			err)
	}
	if err != nil {
		return squawkResult{}, fmt.Errorf("migrations:lint: install squawk: %w", err)
	}

	flags := squawkFlags(cfg)
	if cfg.pgVersion.source != "" {
		l.logf("running squawk %s (PostgreSQL version from %s)", strings.Join(flags, " "), cfg.pgVersion.source)
	} else {
		l.logf("running squawk %s", strings.Join(flags, " "))
	}

	args := append(flags, "--")
	for _, file := range files {
		args = append(args, squawkPathPattern(file))
	}
	run, err := l.runTool(ctx, l.root, bin, args)
	if err != nil {
		return squawkResult{}, fmt.Errorf("migrations:lint: %w: %w", errMigrationsSquawkFailed, err)
	}
	return parseSquawkRun(run)
}

// squawkFlags returns the squawk options for cfg. Every value is attached with
// "=" so a path or version can never be read as another option.
// --no-error-on-unmatched-pattern keeps squawk from failing when its config
// excludes every file it is given, and --verbose makes it log on stderr which
// files it checked and which excluded_paths skipped; parseSquawkRun reports
// both. The JSON report on stdout is the same with --verbose.
func squawkFlags(cfg migrationsLintConfig) []string {
	flags := []string{"--reporter=json", "--no-error-on-unmatched-pattern", "--verbose"}
	if cfg.squawkConfig != "" {
		flags = append(flags, "--config="+cfg.squawkConfig)
	}
	if cfg.pgVersion.value != "" {
		flags = append(flags, "--pg-version="+cfg.pgVersion.value)
	}
	return flags
}

// squawkPathPattern escapes a file path for squawk, which expands its path
// arguments as glob patterns: [, ], *, and ? become one-character classes, so
// a file named 0003_[x].sql lints that file and not 0003_x.sql.
func squawkPathPattern(path string) string {
	var b strings.Builder
	for _, r := range path {
		switch r {
		case '[', ']', '*', '?':
			b.WriteString("[" + string(r) + "]")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// parseSquawkRun returns what a finished squawk run found, or an error when
// the run failed for another reason.
//
// squawk exits 0 with "[]" when it finds nothing and 1 with a JSON array of
// violations when it finds something. It also exits 1 for a missing file or
// an invalid config, but then prints an error to stderr and nothing on
// stdout, and 2 for invalid options. A run counts as violations only when it
// exited 1 and printed a non-empty JSON array.
func parseSquawkRun(run capturedRun) (squawkResult, error) {
	var violations []squawkViolation
	decodeErr := json.Unmarshal([]byte(run.stdout), &violations)
	checked, excluded, messages := splitSquawkLog(run.stderr)
	switch {
	case decodeErr == nil && run.exitCode == 0:
		return squawkResult{
			violations:    violations,
			nothingLinted: len(violations) == 0 && (strings.Contains(messages, squawkNoFilesMessage) || (checked == 0 && excluded > 0)),
			checked:       checked,
			excluded:      excluded,
		}, nil
	case decodeErr == nil && run.exitCode == squawkExitViolations && len(violations) > 0:
		return squawkResult{violations: violations, checked: checked, excluded: excluded}, nil
	}

	detail := messages
	if detail == "" {
		detail = strings.TrimSpace(run.stdout)
	}
	if detail == "" {
		detail = "no output"
	}
	detail = truncateString(detail, maxToolOutputInError)
	if run.exitCode != 0 {
		return squawkResult{}, fmt.Errorf("migrations:lint: %w: squawk exited with status %d: %s", errMigrationsSquawkFailed, run.exitCode, detail)
	}
	return squawkResult{}, fmt.Errorf("migrations:lint: %w: unreadable JSON output: %w: %s", errMigrationsSquawkFailed, decodeErr, detail)
}

// splitSquawkLog separates squawk's --verbose stderr into the counts of files
// it checked and skipped through excluded_paths, and its other messages
// (errors such as a bad config), without the log lines and the copy of the
// JSON report that --verbose adds.
func splitSquawkLog(stderr string) (checked, excluded int, messages string) {
	var kept []string
	for _, line := range strings.Split(stderr, "\n") {
		isLog := squawkLogPattern.MatchString(line)
		switch {
		case isLog && strings.Contains(line, squawkCheckingFile):
			checked++
		case isLog && strings.Contains(line, squawkSkippingFile):
			excluded++
		case isLog, strings.HasPrefix(strings.TrimSpace(line), "[{"), strings.TrimSpace(line) == "[]":
		default:
			kept = append(kept, line)
		}
	}
	return checked, excluded, strings.TrimSpace(strings.Join(kept, "\n"))
}

// characterColumn converts squawk's 0-based byte column on a 0-based line of
// source to a 0-based character column. It returns the byte column unchanged
// when the position does not fall inside the source.
func characterColumn(source []byte, line, byteColumn int) int {
	if line < 0 || byteColumn < 0 {
		return byteColumn
	}
	lines := bytes.SplitN(source, []byte("\n"), line+2)
	if line >= len(lines) || byteColumn > len(lines[line]) {
		return byteColumn
	}
	return utf8.RuneCount(lines[line][:byteColumn])
}

// report prints the violations, emits annotations in GitHub Actions, appends
// the step summary, and returns an error when there is any violation. When
// excluded_paths left some selected files out, it says how many squawk
// checked.
func (l *migrationsLinter) report(selection migrationSelection, result squawkResult, prefix string) error {
	violations := result.violations
	linted, excluded := result.lintedOf(len(selection.files))
	if excluded > 0 {
		l.logf("squawk checked %d of %d migration file(s); %d excluded by excluded_paths in the squawk config",
			linted, len(selection.files), excluded)
	}
	if len(violations) == 0 {
		l.logf("squawk found no problems in %d migration file(s)", linted)
		return l.out.appendStepSummary(migrationsLintSummary(selection, result, prefix))
	}

	files := make(map[string]bool)
	var list strings.Builder
	for _, v := range violations {
		files[v.File] = true
		writeViolation(&list, v)
	}
	l.writeRepoText(list.String())

	var errs []error
	if l.out.inGitHubActions() {
		for _, v := range violations {
			// GitHub resolves annotation paths from the repository root.
			annotation := squawkAnnotation(v)
			annotation.File = prefix + annotation.File
			errs = append(errs, l.out.emitAnnotation(AnnotationError, annotation))
		}
	}
	l.logf("squawk found %d problem(s) in %d migration file(s)", len(violations), len(files))
	errs = append(errs, l.out.appendStepSummary(migrationsLintSummary(selection, result, prefix)))

	failure := fmt.Errorf("migrations:lint: %w: %d problem(s) in %d file(s); fix them, or configure rules in .squawk.toml (see %s)",
		errMigrationsViolations, len(violations), len(files), EnvSquawkConfig)
	return errors.Join(append([]error{failure}, errs...)...)
}

// writeViolation writes one violation as a compiler-style line followed by
// its note, help, and documentation link.
func writeViolation(b *strings.Builder, v squawkViolation) {
	annotation := squawkAnnotation(v)
	annotation.Message = v.Message
	b.WriteString(formatLocalAnnotation(AnnotationError, annotation) + "\n")
	for _, detail := range squawkDetails(v) {
		b.WriteString("    " + detail + "\n")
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
// violations, a table of file (from the repository root), line, rule, and
// message with squawk's note and help, capped at maxLintSummaryRows rows.
func migrationsLintSummary(selection migrationSelection, result squawkResult, prefix string) string {
	var b strings.Builder
	b.WriteString(migrationsLintSummaryHeading)
	violations := result.violations

	scope := strconv.Itoa(len(selection.files)) + " migration file(s)"
	if linted, excluded := result.lintedOf(len(selection.files)); excluded > 0 {
		scope = fmt.Sprintf("%d of %d migration file(s) (%d excluded by the squawk config)", linted, len(selection.files), excluded)
	}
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
	for i, v := range violations {
		if i == maxLintSummaryRows {
			fmt.Fprintf(&b, "\n…and %d more; see the job log for every problem.\n", len(violations)-maxLintSummaryRows)
			break
		}
		message := v.Message
		if note := strings.TrimSpace(v.Note); note != "" {
			message += "\nnote: " + note
		}
		if help := strings.TrimSpace(v.Help); help != "" {
			message += "\nhelp: " + help
		}
		fmt.Fprintf(&b, "| %s | %d | %s | %s |\n",
			markdownTableCell(prefix+v.File), v.Line+1, markdownTableCell(v.RuleName), markdownTableCell(message))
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

// writeRepoText writes text that contains repository or tool output, such as
// migration paths and squawk messages, fenced in GitHub Actions (see
// fenceRepoText). If no fence token can be made, the text is left out, since
// the annotations carry the same information.
func (l *migrationsLinter) writeRepoText(text string) {
	fenced, err := fenceRepoText(l.out, text)
	if err != nil {
		l.logf("not printing repository output: %v", err)
		return
	}
	l.printf("%s", fenced)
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

// runCapturedTool runs name with args in dir and captures its output.
// Standard input is the null device. No shell is involved, so arguments are
// passed as they are: the plain executor is used because the validating one
// would refuse file names such as 0004_a>b.sql that are harmless here.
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
	executor := exec.NewBase(exec.WithWorkingDir(dir))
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
