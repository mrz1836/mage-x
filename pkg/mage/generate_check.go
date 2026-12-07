package mage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/mrz1836/mage-x/pkg/common/fileops"
	"github.com/mrz1836/mage-x/pkg/exec"
	"github.com/mrz1836/mage-x/pkg/mage/runtimectx"
	"github.com/mrz1836/mage-x/pkg/utils"
)

// Settings read by generate:check. MAGE_X_GENERATE_TIMEOUT also limits each
// `go generate` run of magex generate.
const (
	envGenerateCommand   = "MAGE_X_GENERATE_COMMAND"
	envGenerateTools     = "MAGE_X_GENERATE_TOOLS"
	envGenerateDiffLines = "MAGE_X_GENERATE_DIFF_LINES"
	envGenerateTimeout   = "MAGE_X_GENERATE_TIMEOUT"

	// envGenerateCheckRunning is set for the generation command so a command
	// that runs generate:check again fails instead of recursing.
	envGenerateCheckRunning = "MAGE_X_GENERATE_CHECK_RUNNING"
)

// Defaults for the generate:check settings.
const (
	defaultGenerateCommand   = "magex generate"
	defaultGenerateDiffLines = 200
	defaultGenerateTimeout   = 10 * time.Minute
)

const (
	// generateDriftTitle is the title of the annotation for each drifted file.
	generateDriftTitle = "generated code drift"

	// porcelainUntracked is the `git status --porcelain` code of untracked files.
	porcelainUntracked = "??"

	// maxDiffBytes caps the diff kept for the log and the step summary, on
	// top of MAGE_X_GENERATE_DIFF_LINES. GitHub rejects a step summary larger
	// than 1 MiB, and this cap with maxSummaryListBytes stays well below it.
	maxDiffBytes = 256 << 10

	// maxSummaryFiles and maxSummaryListBytes cap the file list in the step
	// summary for the same reason.
	maxSummaryFiles     = 500
	maxSummaryListBytes = 64 << 10

	// maxListedChanges caps the changed files listed in the log: the dirty-tree
	// and leftover lists, the drift annotations, and git diff --stat.
	maxListedChanges = 200

	// maxCleanupPaths is how many paths one suggested cleanup command names.
	maxCleanupPaths = 25

	// leftoverInspectTimeout bounds the git commands run after a failed generation.
	leftoverInspectTimeout = 30 * time.Second

	// topPathspecPrefix marks an unknown current directory for cleanupCommands,
	// which then uses pathspecs relative to the repository root.
	topPathspecPrefix = ":/"
)

// Static errors for generate:check.
var (
	errGenerateTreeDirty    = errors.New("working tree is not clean")
	errGenerateCheckNested  = errors.New("generate:check cannot run itself")
	errGitStatusUnparseable = errors.New("unexpected git status output")
)

// Check verifies that generated code is up to date: it runs the generation
// command on a clean working tree and fails when that changes any file.
//
// This function performs the following steps:
// - Validates MAGE_X_GENERATE_COMMAND (default "magex generate"),
// MAGE_X_GENERATE_TOOLS (default empty), MAGE_X_GENERATE_DIFF_LINES (default
// 200), and MAGE_X_GENERATE_TIMEOUT (default 10m)
// - Refuses to run unless `git status --porcelain --untracked-files=all` is
// empty, and lists the uncommitted files
// - Resolves magex when the command needs it, then installs the
// MAGE_X_GENERATE_TOOLS entries (exact module@vX.Y.Z) and puts their
// directories first on PATH for the generation command only
// - Runs MAGE_X_GENERATE_COMMAND at the repository root, without a shell,
// under the timeout (which bounds the whole command), with $NAME and ${NAME}
// expanded like every command setting. When the expanded command starts with
// "magex", the magex binary running the check runs it, so the same version
// generates and checks; when the check runs inside another program, such as
// a compiled magefile, magex is taken from PATH. A child magex generate that
// finds no Go module fails, so the check cannot pass without generating
// - Runs git status again: no changes passes; any modified, added, or deleted
// file is drift
//
// Returns:
// - nil when generation leaves the working tree unchanged
// - An error wrapping ErrGeneratedFilesNeedRegen on drift, or describing an
// invalid setting, a dirty tree, a missing magex binary, or a failed
// generation command
//
// Side Effects:
// - Runs the generation command, which writes files. On drift the regenerated
// files stay in place, so a local run leaves the fix ready to commit
// - On drift, writes an error annotation per file, `git diff --stat`, and the
// diff capped at MAGE_X_GENERATE_DIFF_LINES lines; in GitHub Actions it also
// appends the file list and the capped diff to the step summary
// - When the generation command fails or times out, lists the files it left
// changed and git restore and git clean commands that name exactly those
// files
//
// Notes:
// - Untracked files appear in the diff as new files. They are marked
// intent-to-add in a temporary copy of the git index, never in the real one
func (Generate) Check() error {
	return newGenerateChecker().run(runtimectx.Context())
}

// generateCheckSettings holds the validated generate:check settings.
type generateCheckSettings struct {
	// line is the generation command line as configured. Only line is ever
	// printed: argv may hold expanded secrets.
	line string

	// argv is line split and expanded by ExpandCommandLine.
	argv []string

	// env holds the entries the generation command gets on top of the
	// inherited environment, before any tool directories are added to PATH.
	env []string

	// tools is the MAGE_X_GENERATE_TOOLS list; empty installs nothing.
	tools string

	// diffLines caps the diff output; 0 prints no diff lines.
	diffLines int

	// timeout bounds the generation command; 0 means no limit.
	timeout time.Duration
}

// loadGenerateCheckSettings reads and validates the generate:check settings
// before anything runs, so a typo or an unset variable fails fast and names
// its setting.
func loadGenerateCheckSettings() (generateCheckSettings, error) {
	s := generateCheckSettings{line: defaultGenerateCommand}
	if v := strings.TrimSpace(os.Getenv(envGenerateCommand)); v != "" {
		s.line = v
	}

	var err error
	s.tools = strings.TrimSpace(os.Getenv(envGenerateTools))
	if _, err = parseGoToolList(s.tools); err != nil {
		return s, fmt.Errorf("invalid %s: %w", envGenerateTools, err)
	}
	if s.diffLines, err = envNonNegativeInt(envGenerateDiffLines, defaultGenerateDiffLines); err != nil {
		return s, err
	}
	if s.timeout, err = EnvDuration(envGenerateTimeout, defaultGenerateTimeout); err != nil {
		return s, err
	}

	// The generation command gets these entries. Its own timeout is passed
	// down, so every `go generate` that a child magex runs is limited by the
	// same validated value.
	s.env = []string{
		envGenerateCheckRunning + "=" + trueValue,
		envGenerateTimeout + "=" + s.timeout.String(),
	}

	// Expand $NAME and ${NAME} here, from the environment the command gets,
	// as RunConfiguredCommand would, so that a leading magex and tool names
	// are recognized after expansion. generationCommand quotes the result, so
	// RunConfiguredCommand does not expand it a second time.
	if s.argv, err = ExpandCommandLine(s.line, envLookup(append(os.Environ(), s.env...))); err != nil {
		return s, fmt.Errorf("invalid %s: %w", envGenerateCommand, err)
	}
	return s, nil
}

// envNonNegativeInt returns the whole number in environment variable name, or
// def when it is unset or blank.
func envNonNegativeInt(name string, def int) (int, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%w: %s=%q must be a whole number of 0 or more", errEnvValueInvalid, name, raw)
	}
	return n, nil
}

// worktreeChange is one entry of `git status --porcelain`.
type worktreeChange struct {
	// Path is slash-separated and relative to the repository root.
	Path string

	// Code is the two-letter porcelain status, e.g. " M" or "??".
	Code string

	// Status classifies the change.
	Status ChangeStatus
}

// untracked reports whether git does not track the path yet.
func (c worktreeChange) untracked() bool {
	return c.Code == porcelainUntracked
}

// describe names the change for annotations and summaries.
func (c worktreeChange) describe() string {
	if c.untracked() {
		return string(ChangeAdded) + " (untracked)"
	}
	return string(c.Status)
}

// generateChecker runs generate:check. Its fields are the processes and
// outputs the check uses, so tests can replace them.
type generateChecker struct {
	// magexPath returns the magex binary that runs a command starting with "magex".
	magexPath func() (string, error)

	// installTools installs a MAGE_X_GENERATE_TOOLS list and returns the
	// directories holding the binaries.
	installTools func(ctx context.Context, list string) ([]string, error)

	// runCommand runs the generation command.
	runCommand func(ctx context.Context, cmd ConfiguredCommand) error

	// git runs git in dir (the current directory when empty) with env
	// appended to the inherited environment, streaming its standard output to
	// stdout (discarded when nil).
	git func(ctx context.Context, dir string, env []string, stdout io.Writer, args ...string) error

	// stdout and stderr receive the report and the generation command's output.
	stdout io.Writer
	stderr io.Writer

	// actions writes annotations and the step summary.
	actions actionsOutput
}

// newGenerateChecker returns a checker that runs real processes.
func newGenerateChecker() *generateChecker {
	return &generateChecker{
		magexPath:    magexExecutable,
		installTools: InstallGoToolList,
		runCommand:   RunConfiguredCommand,
		git:          streamGit,
		stdout:       os.Stdout,
		stderr:       os.Stderr,
		actions:      defaultActionsOutput(),
	}
}

// streamGit runs git without a shell, streaming its standard output to stdout
// (discarded when nil). Standard error is kept out of the output and included
// in the error when git fails.
func streamGit(ctx context.Context, dir string, env []string, stdout io.Writer, args ...string) error {
	if stdout == nil {
		stdout = io.Discard
	}
	var stderr bytes.Buffer
	executor := exec.NewValidatingExecutor(exec.NewBase(exec.WithWorkingDir(dir), exec.WithEnv(env)))
	if err := executor.ExecuteStreaming(ctx, stdout, &stderr, CmdGit, args...); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return err
	}
	return nil
}

// gitOutput runs git and returns its standard output.
func (c *generateChecker) gitOutput(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	var out strings.Builder
	err := c.git(ctx, dir, env, &out, args...)
	return out.String(), err
}

// run implements Generate.Check.
func (c *generateChecker) run(ctx context.Context) error {
	utils.Header("Checking Generated Code")

	if os.Getenv(envGenerateCheckRunning) == trueValue {
		return fmt.Errorf("%w: %s must not run generate:check", errGenerateCheckNested, envGenerateCommand)
	}
	settings, err := loadGenerateCheckSettings()
	if err != nil {
		return err
	}

	before, err := c.status(ctx)
	if err != nil {
		return err
	}
	if len(before) > 0 {
		c.reportDirtyTree(before)
		return fmt.Errorf("%w: commit, stash, or discard %s before running generate:check",
			errGenerateTreeDirty, countFiles(len(before)))
	}

	// The command runs at the repository root, so the check covers the whole
	// repository wherever it is started.
	top, err := c.gitOutput(ctx, "", nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return fmt.Errorf("find the repository root: %w", err)
	}
	top = strings.TrimSpace(top)

	cmd, err := c.generationCommand(ctx, settings, top)
	if err != nil {
		return err
	}
	if cwd, cwdErr := os.Getwd(); cwdErr == nil && !sameDirectory(cwd, top) {
		utils.Info("Running `%s` in the repository root %s", settings.line, top)
	} else {
		utils.Info("Running `%s`", settings.line)
	}
	if err = c.runCommand(ctx, cmd); err != nil {
		c.reportLeftovers(ctx)
		return fmt.Errorf("code generation failed: %w", err)
	}

	after, err := c.status(ctx)
	if err != nil {
		return err
	}
	if len(after) == 0 {
		utils.Success("Generated code is up to date: `%s` changed no files", settings.line)
		c.appendSummary(fmt.Sprintf("**generate:check** passed: %s changed no files.\n", markdownCode(settings.line)))
		return nil
	}
	return c.reportDrift(ctx, settings, top, after)
}

// status returns the uncommitted changes in the working tree, untracked
// files included.
func (c *generateChecker) status(ctx context.Context) ([]worktreeChange, error) {
	out, err := c.gitOutput(ctx, "", nil, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames")
	if err != nil {
		return nil, fmt.Errorf("git status: %w", err)
	}
	return parsePorcelainStatus(out)
}

// parsePorcelainStatus parses `git status --porcelain=v1 -z` output: entries
// of a two-letter code, a space, and a path, each ended by NUL. A rename or
// copy entry is followed by its original path, which is skipped.
func parsePorcelainStatus(out string) ([]worktreeChange, error) {
	if out == "" {
		return nil, nil
	}
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	changes := make([]worktreeChange, 0, len(fields))
	for i := 0; i < len(fields); i++ {
		entry := fields[i]
		if len(entry) < 4 || entry[2] != ' ' {
			return nil, fmt.Errorf("%w: %q", errGitStatusUnparseable, entry)
		}
		code := entry[:2]
		if code[0] == 'R' || code[0] == 'C' {
			if i+1 >= len(fields) {
				return nil, fmt.Errorf("%w: %q has no original path", errGitStatusUnparseable, entry)
			}
			i++
		}
		changes = append(changes, worktreeChange{Path: entry[3:], Code: code, Status: porcelainChangeStatus(code)})
	}
	return changes, nil
}

// porcelainChangeStatus classifies a two-letter porcelain status code.
func porcelainChangeStatus(code string) ChangeStatus {
	switch {
	case strings.ContainsRune(code, 'D'):
		return ChangeDeleted
	case code == porcelainUntracked || strings.ContainsRune(code, 'A'):
		return ChangeAdded
	default:
		return ChangeModified
	}
}

// reportDirtyTree lists the changes that keep generate:check from running.
func (c *generateChecker) reportDirtyTree(changes []worktreeChange) {
	utils.Error("generate:check needs a clean working tree; commit, stash, or discard these changes first:")
	c.writeRepoText(listChanges(changes, maxListedChanges))
}

// listChanges renders up to limit changes as "  XY path" lines.
func listChanges(changes []worktreeChange, limit int) string {
	var b strings.Builder
	for i, change := range changes {
		if i == limit {
			b.WriteString("  ... and " + moreFiles(len(changes)-limit) + "\n")
			break
		}
		b.WriteString("  " + change.Code + " " + change.Path + "\n")
	}
	return b.String()
}

// reportLeftovers lists the files a failed or timed-out generation command
// left changed and prints the git commands that discard them, so the next
// run does not invite committing partial output. It runs after a cancel too,
// on a context of its own.
func (c *generateChecker) reportLeftovers(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), leftoverInspectTimeout)
	defer cancel()

	changes, err := c.status(ctx)
	if err != nil {
		utils.Warn("Could not list the files the failed generation changed: %v", err)
		return
	}
	if len(changes) == 0 {
		return
	}
	prefix, err := c.gitOutput(ctx, "", nil, "rev-parse", "--show-prefix")
	if err != nil {
		prefix = topPathspecPrefix
	}

	utils.Error("The failed generation left %s changed:", countFiles(len(changes)))
	c.writeRepoText(listChanges(changes, maxListedChanges))
	utils.Info("Review them, or discard them with:")
	var b strings.Builder
	for _, command := range cleanupCommands(changes, strings.TrimSpace(prefix)) {
		b.WriteString("  " + command + "\n")
	}
	c.writeRepoText(b.String())
}

// cleanupCommands returns the git commands that discard changes: git restore
// for files in HEAD or staged by the command, git clean for untracked files.
// Every command names its exact paths, never a directory or the whole
// repository, because a file marked assume-unchanged or skip-worktree can
// hold local edits that git status does not show; long lists are split into
// commands of maxCleanupPaths paths. Paths are made relative to prefix, the
// current directory's path inside the repository as `git rev-parse
// --show-prefix` prints it; topPathspecPrefix makes them relative to the
// repository root instead.
func cleanupCommands(changes []worktreeChange, prefix string) []string {
	var restore, clean []string
	for _, change := range changes {
		pathspec := cleanupPathspec(change.Path, prefix)
		if change.untracked() {
			clean = append(clean, pathspec)
		} else {
			restore = append(restore, pathspec)
		}
	}

	var commands []string
	for chunk := range slices.Chunk(restore, maxCleanupPaths) {
		head := []string{CmdGit, "restore", "--source=HEAD", "--staged", "--worktree", "--"}
		commands = append(commands, joinCommandLine(slices.Concat(head, chunk)))
	}
	for chunk := range slices.Chunk(clean, maxCleanupPaths) {
		head := []string{CmdGit, "clean", "-f", "--"}
		commands = append(commands, joinCommandLine(slices.Concat(head, chunk)))
	}
	return commands
}

// cleanupPathspec returns a pathspec that matches exactly the repository path
// path from the directory that prefix describes (see cleanupCommands). Paths
// that git would read as a glob or as pathspec magic get the literal magic.
func cleanupPathspec(path, prefix string) string {
	if prefix == topPathspecPrefix {
		return ":(top,literal)" + path
	}
	rel := path
	if prefix != "" {
		var err error
		if rel, err = filepath.Rel(filepath.FromSlash(prefix), filepath.FromSlash(path)); err != nil {
			return ":(top,literal)" + path
		}
		rel = filepath.ToSlash(rel)
	}
	if strings.ContainsAny(rel, `*?[\`) || strings.HasPrefix(rel, ":") {
		return ":(literal)" + rel
	}
	return rel
}

// generationCommand builds the command that regenerates the code from the
// expanded argv, to run in dir (the repository root): a leading "magex"
// replaced by the magex binary, and generator tools installed and first on
// its PATH. magex is resolved first, so a missing binary fails before any
// tool is installed.
func (c *generateChecker) generationCommand(ctx context.Context, s generateCheckSettings, dir string) (ConfiguredCommand, error) {
	argv := slices.Clone(s.argv)
	env := slices.Clone(s.env)

	isMagex := argv[0] == magexCommandName
	if isMagex {
		path, err := c.magexPath()
		if err != nil {
			return ConfiguredCommand{}, fmt.Errorf("%s starts with magex: %w; install magex or set %s to a command that does not need it",
				envGenerateCommand, err, envGenerateCommand)
		}
		argv[0] = path
	}

	if s.tools != "" {
		utils.Info("Installing generator tools from %s", envGenerateTools)
		toolDirs, err := c.installTools(ctx, s.tools)
		if err != nil {
			return ConfiguredCommand{}, fmt.Errorf("install %s: %w", envGenerateTools, err)
		}
		if len(toolDirs) > 0 {
			env = append(env, EnvPath+"="+prependPathList(toolDirs, os.Getenv(EnvPath)))
			if !isMagex {
				argv[0] = lookPathIn(argv[0], toolDirs)
			}
		}
	}

	return ConfiguredCommand{
		Setting: envGenerateCommand,
		Line:    joinCommandLine(argv),
		Dir:     dir,
		Env:     env,
		Timeout: s.timeout,
		Stdout:  c.stdout,
		Stderr:  c.stderr,
	}, nil
}

// prependPathList returns a PATH value with dirs ahead of current.
func prependPathList(dirs []string, current string) string {
	parts := slices.Clone(dirs)
	if current != "" {
		parts = append(parts, current)
	}
	return strings.Join(parts, string(os.PathListSeparator))
}

// lookPathIn returns the path of executable name in the first of dirs that
// has it, or name unchanged when it contains a path separator or no dir has
// it. The command name is resolved by this process, whose PATH does not
// include the tool directories, so a tool named as the command is found here.
func lookPathIn(name string, dirs []string) string {
	if strings.ContainsAny(name, `/\`) {
		return name
	}
	for _, dir := range dirs {
		candidate := filepath.Join(dir, executableName(name, runtime.GOOS))
		if found, err := regularFileExists(candidate); err == nil && found {
			return candidate
		}
	}
	return name
}

// joinCommandLine renders argv as a command line that ParseCommandLine and
// ExpandCommandLine split back into the same arguments: any argument with a
// character outside letters, digits, and -_./:=@%+, (a $ or a backslash
// included) is single-quoted, so nothing in it is escaped or expanded again.
// An argument starting with = is quoted too, because zsh expands =name to
// the path of command name; that keeps printed commands safe to paste.
func joinCommandLine(argv []string) string {
	quoted := make([]string, len(argv))
	for i, arg := range argv {
		quoted[i] = arg
		if arg == "" || strings.HasPrefix(arg, "=") || strings.IndexFunc(arg, needsCommandQuoting) >= 0 {
			quoted[i] = shellSingleQuote(arg)
		}
	}
	return strings.Join(quoted, " ")
}

// needsCommandQuoting reports whether r must be quoted in a command line.
func needsCommandQuoting(r rune) bool {
	return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("-_./:=@%+,", r)
}

// reportDrift reports the files the generation command changed and returns
// the drift error.
func (c *generateChecker) reportDrift(ctx context.Context, s generateCheckSettings, top string, drift []worktreeChange) error {
	slices.SortFunc(drift, func(a, b worktreeChange) int { return strings.Compare(a.Path, b.Path) })
	utils.Error("Generated code is out of date: `%s` changed %s", s.line, countFiles(len(drift)))

	for i, change := range drift {
		annotation := Annotation{
			File:    change.Path,
			Title:   generateDriftTitle,
			Message: fmt.Sprintf("%s by `%s`", change.describe(), s.line),
		}
		if i == maxListedChanges {
			annotation = Annotation{
				Title:   generateDriftTitle,
				Message: fmt.Sprintf("... and %s changed by `%s`", moreFiles(len(drift)-i), s.line),
			}
		}
		if err := c.actions.emitAnnotation(AnnotationError, annotation); err != nil {
			utils.Warn("Failed to write the annotation for %s: %v", change.Path, err)
		}
		if i == maxListedChanges {
			break
		}
	}

	stat, diff, err := c.renderDiff(ctx, top, drift, s.diffLines)
	if err != nil {
		utils.Warn("Could not render the diff: %v", err)
	}
	if stat != "" {
		utils.Info("git diff --stat:")
		c.writeRepoText(stat)
	}
	c.writeDiff(diff)
	c.appendSummary(driftSummary(s.line, drift, diff))

	return fmt.Errorf("%w: `%s` changed %s; run `%s` and commit the result",
		ErrGeneratedFilesNeedRegen, s.line, countFiles(len(drift)), s.line)
}

// renderDiff returns `git diff --stat` and the diff against HEAD, capped at
// maxLines lines and maxDiffBytes bytes, for every change in the working tree:
// staged ones (a generator may `git add` its output), unstaged ones, and
// untracked files, which are shown as new files. Untracked files are marked
// intent-to-add in a temporary copy of the index, so the real index, and what
// git status reports afterwards, do not change. The diff is streamed into the
// cap rather than read whole, and the stat lists at most maxListedChanges
// files. top is the repository root.
func (c *generateChecker) renderDiff(ctx context.Context, top string, drift []worktreeChange, maxLines int) (string, cappedDiff, error) {
	indexPath, err := c.gitOutput(ctx, top, nil, "rev-parse", "--git-path", "index")
	if err != nil {
		return "", cappedDiff{}, fmt.Errorf("find the git index: %w", err)
	}
	indexPath = strings.TrimSpace(indexPath)
	if !filepath.IsAbs(indexPath) {
		indexPath = filepath.Join(top, indexPath)
	}

	tmpDir, err := os.MkdirTemp("", "magex-generate-check-*")
	if err != nil {
		return "", cappedDiff{}, fmt.Errorf("create a temporary directory: %w", err)
	}
	defer func() {
		if removeErr := os.RemoveAll(tmpDir); removeErr != nil {
			utils.Warn("Failed to remove %s: %v", tmpDir, removeErr)
		}
	}()

	tmpIndex := filepath.Join(tmpDir, "index")
	if err = copyIndexFile(indexPath, tmpIndex); err != nil {
		return "", cappedDiff{}, err
	}
	env := []string{"GIT_INDEX_FILE=" + tmpIndex}
	// core.splitIndex=false keeps git from writing a sharedindex.* file into
	// the repository when it updates the temporary index.
	noSplitIndex := []string{"-c", "core.splitIndex=false"}

	if untracked := untrackedPaths(drift); len(untracked) > 0 {
		pathspecs := filepath.Join(tmpDir, "pathspecs")
		data := []byte(strings.Join(untracked, "\x00") + "\x00")
		if err = os.WriteFile(pathspecs, data, fileops.PermFileSensitive); err != nil {
			return "", cappedDiff{}, fmt.Errorf("write the untracked file list: %w", err)
		}
		addEnv := []string{env[0], "GIT_LITERAL_PATHSPECS=1"}
		if err = c.git(ctx, top, addEnv, nil, slices.Concat(noSplitIndex, []string{
			"add", "--intent-to-add",
			"--pathspec-from-file=" + pathspecs, "--pathspec-file-nul",
		})...); err != nil {
			return "", cappedDiff{}, fmt.Errorf("add untracked files to the diff: %w", err)
		}
	}

	// core.quotePath=false prints non-ASCII paths as they are instead of as
	// octal escapes; the trailing -- keeps a file named HEAD from being read
	// as a revision.
	diffArgs := slices.Concat(noSplitIndex,
		[]string{"-c", "core.quotePath=false", "diff", "HEAD", "--no-color", "--no-ext-diff", "--no-renames"})
	statArgs := slices.Concat(diffArgs, []string{"--stat", "--stat-count=" + strconv.Itoa(maxListedChanges), "--"})
	stat, err := c.gitOutput(ctx, top, env, statArgs...)
	if err != nil {
		return "", cappedDiff{}, fmt.Errorf("git diff --stat: %w", err)
	}
	capper := newDiffCapper(maxLines, maxDiffBytes)
	if err = c.git(ctx, top, env, capper, slices.Concat(diffArgs, []string{"--"})...); err != nil {
		return stat, cappedDiff{}, fmt.Errorf("git diff: %w", err)
	}
	return stat, capper.result(), nil
}

// copyIndexFile copies the git index at src to dst. A missing index, as in a
// repository without commits, leaves dst absent, which git reads as empty.
func copyIndexFile(src, dst string) error {
	data, err := os.ReadFile(src) // #nosec G304 -- index path reported by git rev-parse
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the git index: %w", err)
	}
	if err = os.WriteFile(dst, data, fileops.PermFileSensitive); err != nil { // #nosec G703 -- dst is inside a temporary directory this process created
		return fmt.Errorf("copy the git index: %w", err)
	}
	return nil
}

// untrackedPaths returns the paths of the untracked changes.
func untrackedPaths(changes []worktreeChange) []string {
	var paths []string
	for _, change := range changes {
		if change.untracked() {
			paths = append(paths, change.Path)
		}
	}
	return paths
}

// cappedDiff is a diff cut to a line and a byte limit.
type cappedDiff struct {
	// text holds the lines shown, each ending in a newline.
	text string

	// shown and total count the lines shown and the lines in the whole diff.
	shown int
	total int

	// byteCapped reports that the byte limit, not the line limit, stopped
	// the diff.
	byteCapped bool
}

// omitted returns how many lines of the diff are not shown.
func (d cappedDiff) omitted() int {
	return d.total - d.shown
}

// omittedNote explains the omitted lines and how to see them.
func (d cappedDiff) omittedNote() string {
	if d.byteCapped {
		return fmt.Sprintf("... %d more diff line%s omitted; the printed diff is limited to %d KiB",
			d.omitted(), pluralize(d.omitted()), maxDiffBytes>>10)
	}
	return fmt.Sprintf("... %d more diff line%s omitted; raise %s (now %d) to see more",
		d.omitted(), pluralize(d.omitted()), envGenerateDiffLines, d.shown)
}

// diffCapper is an io.Writer that keeps the first lines of a diff, up to a
// line and a byte limit, and counts every line, so a diff of any size can be
// streamed through it in bounded memory. Once a line does not fit, no later
// line is kept, so the kept text is always a prefix of the diff.
type diffCapper struct {
	maxLines int
	maxBytes int

	kept     strings.Builder
	line     []byte // the current line, while it still fits
	inLine   bool   // bytes of a line without its newline have been written
	overflow bool   // the current line does not fit in maxBytes
	full     bool   // no further line is kept

	shown      int
	total      int
	byteCapped bool
}

// newDiffCapper returns a diffCapper with the given limits.
func newDiffCapper(maxLines, maxBytes int) *diffCapper {
	return &diffCapper{maxLines: maxLines, maxBytes: maxBytes}
}

// Write implements io.Writer; it never fails.
func (w *diffCapper) Write(p []byte) (int, error) {
	w.add(p)
	return len(p), nil
}

// add consumes p line by line.
func (w *diffCapper) add(p []byte) {
	for len(p) > 0 {
		chunk := p
		end := bytes.IndexByte(p, '\n')
		if end >= 0 {
			chunk = p[:end+1]
		}
		if !w.full && !w.overflow {
			if w.kept.Len()+len(w.line)+len(chunk) > w.maxBytes {
				w.overflow = true
				w.line = w.line[:0]
			} else {
				w.line = append(w.line, chunk...)
			}
		}
		if end >= 0 {
			w.endLine()
		} else {
			w.inLine = true
		}
		p = p[len(chunk):]
	}
}

// endLine finishes the current line: it is kept if both limits allow it.
func (w *diffCapper) endLine() {
	w.total++
	if !w.full {
		switch {
		case w.shown >= w.maxLines:
			w.full = true
		case w.overflow:
			w.full = true
			w.byteCapped = true
		default:
			w.kept.Write(w.line)
			w.shown++
		}
	}
	w.line = w.line[:0]
	w.inLine = false
	w.overflow = false
}

// result finishes a last line without a newline and returns the capped diff.
func (w *diffCapper) result() cappedDiff {
	if w.inLine {
		if !w.full && !w.overflow {
			w.add([]byte{'\n'})
		} else {
			w.endLine()
		}
	}
	return cappedDiff{text: w.kept.String(), shown: w.shown, total: w.total, byteCapped: w.byteCapped}
}

// capDiff caps patch like renderDiff caps a streamed diff.
func capDiff(patch string, maxLines int) cappedDiff {
	w := newDiffCapper(maxLines, maxDiffBytes)
	w.add([]byte(patch))
	return w.result()
}

// writeDiff prints the capped diff, collapsed into a log group in GitHub
// Actions, followed by the number of lines omitted.
func (c *generateChecker) writeDiff(diff cappedDiff) {
	if diff.total == 0 {
		return
	}
	inActions := c.actions.inGitHubActions()
	if diff.shown > 0 {
		title := fmt.Sprintf("git diff (%d lines):", diff.total)
		if diff.omitted() > 0 {
			title = fmt.Sprintf("git diff (first %d of %d lines):", diff.shown, diff.total)
		}
		if inActions {
			c.write("::group::" + strings.TrimSuffix(title, ":") + "\n")
		} else {
			utils.Info("%s", title)
		}
		c.writeRepoText(diff.text)
	}
	if diff.omitted() > 0 {
		c.write(diff.omittedNote() + "\n")
	}
	if inActions && diff.shown > 0 {
		c.write("::endgroup::\n")
	}
}

// writeRepoText writes text taken from the repository, such as paths and
// diffs. In GitHub Actions it is fenced with ::stop-commands:: so a line of a
// generated file cannot run a workflow command.
func (c *generateChecker) writeRepoText(text string) {
	if text == "" {
		return
	}
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	if c.actions.inGitHubActions() {
		token, err := c.actions.heredocDelimiter(text)
		if err != nil {
			utils.Warn("Not printing repository output: %v", err)
			return
		}
		text = "::stop-commands::" + token + "\n" + text + "::" + token + "::\n"
	}
	c.write(text)
}

// write writes s to stdout, warning when that fails.
func (c *generateChecker) write(s string) {
	if _, err := io.WriteString(c.stdout, s); err != nil {
		utils.Warn("Failed to write output: %v", err)
	}
}

// appendSummary appends markdown to the GitHub Actions step summary, warning
// when that fails.
func (c *generateChecker) appendSummary(markdown string) {
	if err := c.actions.appendStepSummary(markdown); err != nil {
		utils.Warn("Failed to write the step summary: %v", err)
	}
}

// driftSummary renders the step summary for drift: the changed files, the
// fix, and the capped diff in a collapsible block.
func driftSummary(line string, drift []worktreeChange, diff cappedDiff) string {
	var b strings.Builder
	b.WriteString("### Generated code is out of date\n\n")
	b.WriteString(markdownCode(line) + " changed " + countFiles(len(drift)) + ":\n\n")
	listed, listBytes := 0, 0
	for _, change := range drift {
		item := "- " + markdownCode(change.Path) + " (" + change.describe() + ")\n"
		if listed == maxSummaryFiles || listBytes+len(item) > maxSummaryListBytes {
			b.WriteString("- ... and " + moreFiles(len(drift)-listed) + "\n")
			break
		}
		b.WriteString(item)
		listed++
		listBytes += len(item)
	}
	b.WriteString("\nRun " + markdownCode(line) + " and commit the result.\n")

	if diff.shown == 0 {
		return b.String()
	}
	label := fmt.Sprintf("Diff (%d lines)", diff.total)
	if diff.omitted() > 0 {
		label = fmt.Sprintf("Diff (first %d of %d lines)", diff.shown, diff.total)
	}
	fence := strings.Repeat("`", max(3, longestRun(diff.text, '`')+1))
	b.WriteString("\n<details>\n<summary>" + label + "</summary>\n\n")
	b.WriteString(fence + "diff\n" + diff.text + fence + "\n")
	if diff.omitted() > 0 {
		b.WriteString("\n" + diff.omittedNote() + ".\n")
	}
	b.WriteString("\n</details>\n")
	return b.String()
}

// markdownCode renders s as inline code, delimited by a backtick run longer
// than any inside s.
func markdownCode(s string) string {
	delimiter := strings.Repeat("`", longestRun(s, '`')+1)
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") {
		s = " " + s + " "
	}
	return delimiter + s + delimiter
}

// longestRun returns the length of the longest run of b in s.
func longestRun(s string, b byte) int {
	longest, current := 0, 0
	for i := 0; i < len(s); i++ {
		if s[i] != b {
			current = 0
			continue
		}
		current++
		longest = max(longest, current)
	}
	return longest
}

// countFiles renders n as "1 file" or "n files".
func countFiles(n int) string {
	return strconv.Itoa(n) + " file" + pluralize(n)
}

// moreFiles renders n as "1 more file" or "n more files".
func moreFiles(n int) string {
	return strconv.Itoa(n) + " more file" + pluralize(n)
}
