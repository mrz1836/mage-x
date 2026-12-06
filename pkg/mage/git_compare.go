package mage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/mrz1836/mage-x/pkg/common/fileops"
	"github.com/mrz1836/mage-x/pkg/exec"
	"github.com/mrz1836/mage-x/pkg/utils"
)

// EnvBaseRef names the environment variable that sets the comparison base for
// change-based checks explicitly, e.g. MAGE_X_BASE_REF=origin/main.
const EnvBaseRef = "MAGE_X_BASE_REF"

// GitHub Actions environment variables read by ResolveBaseRef.
const (
	envGitHubBaseRef   = "GITHUB_BASE_REF"
	envGitHubEventName = "GITHUB_EVENT_NAME"
	envGitHubEventPath = "GITHUB_EVENT_PATH"
)

const (
	// maxGitRefLength caps refs accepted from settings and the environment.
	maxGitRefLength = 256

	// worktreeCleanupTimeout bounds removing a temporary worktree. Cleanup runs
	// on a context detached from the caller's, so it still runs after a cancel.
	worktreeCleanupTimeout = time.Minute

	// shortSHALength is how much of a commit BaseRef.String prints.
	shortSHALength = 12
)

// BaseRefSource identifies how ResolveBaseRef found the comparison base.
type BaseRefSource string

// Sources ResolveBaseRef reports, in the order it tries them.
const (
	// BaseRefFromEnv is the explicit MAGE_X_BASE_REF setting.
	BaseRefFromEnv BaseRefSource = "MAGE_X_BASE_REF"

	// BaseRefFromPullRequest is a GitHub pull_request event's base branch.
	BaseRefFromPullRequest BaseRefSource = "pull_request"

	// BaseRefFromMergeGroup is a GitHub merge_group event's base commit.
	BaseRefFromMergeGroup BaseRefSource = "merge_group"

	// BaseRefFromPush is a GitHub push event's "before" commit.
	BaseRefFromPush BaseRefSource = "push"

	// BaseRefFromOriginHEAD is the local clone's default branch, origin/HEAD.
	BaseRefFromOriginHEAD BaseRefSource = "origin/HEAD"
)

// ChangeStatus is how a file changed between two commits.
type ChangeStatus string

// Change statuses reported by ChangedFiles. Renames are reported as a deleted
// old path plus an added new path, because ChangedFiles runs git with
// --no-renames. Symlinks and submodules are never reported.
const (
	ChangeAdded    ChangeStatus = "added"
	ChangeModified ChangeStatus = "modified"
	ChangeDeleted  ChangeStatus = "deleted"
)

// Static errors for git helpers.
var (
	errGitRefInvalid       = errors.New("invalid git ref")
	errGitBaseRefNotFound  = errors.New("base ref does not name a commit in this repository")
	errGitDiffUnparseable  = errors.New("unexpected git diff output")
	errGitHubEventMissing  = errors.New("no GitHub event payload")
	errWorktreeFuncMissing = errors.New("worktree callback is nil")
)

// gitObjectIDPattern matches a full SHA-1 or SHA-256 object id.
var gitObjectIDPattern = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// BaseRef is the commit that change-based checks compare HEAD against.
type BaseRef struct {
	// Commit is the full commit id to diff against.
	Commit string

	// Ref is what Commit was resolved from, e.g. "origin/main" or a SHA.
	Ref string

	// Source is the strategy that produced the base.
	Source BaseRefSource
}

// String describes the base for logs, e.g. "0123456789ab (origin/main via pull_request)".
func (b BaseRef) String() string {
	commit := b.Commit
	if len(commit) > shortSHALength {
		commit = commit[:shortSHALength]
	}
	return fmt.Sprintf("%s (%s via %s)", commit, b.Ref, b.Source)
}

// FileChange is one path that differs between the base and HEAD.
type FileChange struct {
	// Path is slash-separated and relative to the repository root.
	Path string

	// Status is how the path changed.
	Status ChangeStatus
}

// ResolveBaseRef finds the commit that change-based checks in the current
// repository should compare HEAD against.
//
// This function tries, in order:
// - MAGE_X_BASE_REF: any ref or SHA; the merge-base with HEAD is used when one
// exists, so a branch name yields its fork point
// - A GitHub pull_request event: origin/<GITHUB_BASE_REF> (or the event's
// pull_request.base.sha when that branch was not fetched), then the merge-base
// with HEAD. pull_request_target events are skipped, because their checkout is
// the base branch itself, not the pull request.
// - A GitHub merge_group event: merge_group.base_sha from the GITHUB_EVENT_PATH
// payload, then the merge-base with HEAD
// - A GitHub push event: the "before" commit from the GITHUB_EVENT_PATH payload,
// unless it is all zeros (a new branch) or not present locally, then the
// merge-base with HEAD, so a force push compares against the shared history
// rather than reporting the dropped commits as reverted
// - Locally: refs/remotes/origin/HEAD, then the merge-base with HEAD
//
// Parameters:
// - ctx: Cancels the git commands
//
// Returns:
// - The base and true when a strategy succeeded
// - A zero BaseRef and false when none did, which is not an error: callers then
// check everything or skip with a notice
// - An error when MAGE_X_BASE_REF is set but invalid, or ctx is done
//
// Notes:
// - CI checkouts must fetch enough history (e.g. actions/checkout with
// fetch-depth: 0) for the base and the merge-base to exist; nothing is fetched
func ResolveBaseRef(ctx context.Context) (BaseRef, bool, error) {
	if ref := strings.TrimSpace(os.Getenv(EnvBaseRef)); ref != "" {
		base, err := baseFromExplicitRef(ctx, ref)
		if err != nil {
			return BaseRef{}, false, err
		}
		return base, true, nil
	}

	strategies := []func(context.Context) (BaseRef, bool){
		baseFromPullRequest,
		baseFromMergeGroup,
		baseFromPushEvent,
		baseFromOriginHEAD,
	}
	for _, strategy := range strategies {
		if base, ok := strategy(ctx); ok {
			return base, true, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return BaseRef{}, false, fmt.Errorf("resolve base ref: %w", err)
	}
	return BaseRef{}, false, nil
}

// baseFromExplicitRef resolves MAGE_X_BASE_REF.
func baseFromExplicitRef(ctx context.Context, ref string) (BaseRef, error) {
	if err := validateGitRef(ref); err != nil {
		return BaseRef{}, fmt.Errorf("%s: %w", EnvBaseRef, err)
	}
	commit, err := resolveCommit(ctx, ref)
	if err != nil {
		return BaseRef{}, fmt.Errorf("%w: %s=%q: %w", errGitBaseRefNotFound, EnvBaseRef, ref, err)
	}
	if mergeBase, ok := gitMergeBase(ctx, commit); ok {
		commit = mergeBase
	}
	return BaseRef{Commit: commit, Ref: ref, Source: BaseRefFromEnv}, nil
}

// baseFromPullRequest resolves the base of a GitHub pull_request event.
func baseFromPullRequest(ctx context.Context) (BaseRef, bool) {
	branch := strings.TrimSpace(os.Getenv(envGitHubBaseRef))
	if branch == "" {
		return BaseRef{}, false
	}
	// pull_request_target checks out the base branch, so HEAD is not the pull
	// request and a merge-base with it would report no changes.
	if strings.TrimSpace(os.Getenv(envGitHubEventName)) == "pull_request_target" {
		return BaseRef{}, false
	}
	if err := validateGitRef(branch); err != nil {
		utils.Warn("Ignoring %s: %v", envGitHubBaseRef, err)
		return BaseRef{}, false
	}

	ref := "origin/" + branch
	commit, err := resolveCommit(ctx, "refs/remotes/"+ref)
	if err != nil {
		// The base branch was not fetched; fall back to the base commit the
		// event recorded, if that is present.
		event, readErr := readGitHubEvent(os.Getenv(envGitHubEventPath))
		if readErr != nil || event.PullRequest == nil || !gitObjectIDPattern.MatchString(event.PullRequest.Base.SHA) {
			return BaseRef{}, false
		}
		ref = event.PullRequest.Base.SHA
		if commit, err = resolveCommit(ctx, ref); err != nil {
			return BaseRef{}, false
		}
	}

	mergeBase, ok := gitMergeBase(ctx, commit)
	if !ok {
		return BaseRef{}, false
	}
	return BaseRef{Commit: mergeBase, Ref: ref, Source: BaseRefFromPullRequest}, true
}

// baseFromMergeGroup resolves the base of a GitHub merge_group event.
func baseFromMergeGroup(ctx context.Context) (BaseRef, bool) {
	if strings.TrimSpace(os.Getenv(envGitHubEventName)) != "merge_group" {
		return BaseRef{}, false
	}
	event, err := readGitHubEvent(os.Getenv(envGitHubEventPath))
	if err != nil || event.MergeGroup == nil {
		return BaseRef{}, false
	}
	return baseFromEventCommit(ctx, event.MergeGroup.BaseSHA, BaseRefFromMergeGroup)
}

// baseFromPushEvent resolves the "before" commit of a GitHub push event.
func baseFromPushEvent(ctx context.Context) (BaseRef, bool) {
	if strings.TrimSpace(os.Getenv(envGitHubEventName)) != "push" {
		return BaseRef{}, false
	}
	event, err := readGitHubEvent(os.Getenv(envGitHubEventPath))
	if err != nil {
		return BaseRef{}, false
	}
	return baseFromEventCommit(ctx, event.Before, BaseRefFromPush)
}

// baseFromEventCommit resolves a commit id recorded in an event payload. An
// all-zero id (a newly created branch) or one missing locally is not found.
// The merge-base with HEAD is used when there is one, so after a force push
// the base is the shared history rather than the commits the push dropped.
func baseFromEventCommit(ctx context.Context, sha string, source BaseRefSource) (BaseRef, bool) {
	sha = strings.TrimSpace(sha)
	if !gitObjectIDPattern.MatchString(sha) || strings.Trim(sha, "0") == "" {
		return BaseRef{}, false
	}
	commit, err := resolveCommit(ctx, sha)
	if err != nil {
		return BaseRef{}, false
	}
	if mergeBase, ok := gitMergeBase(ctx, commit); ok {
		commit = mergeBase
	}
	return BaseRef{Commit: commit, Ref: sha, Source: source}, true
}

// baseFromOriginHEAD resolves the local clone's default branch.
func baseFromOriginHEAD(ctx context.Context) (BaseRef, bool) {
	out, err := gitOutput(ctx, "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD")
	if err != nil {
		return BaseRef{}, false
	}
	target := strings.TrimSpace(out)
	commit, err := resolveCommit(ctx, target)
	if err != nil {
		return BaseRef{}, false
	}
	mergeBase, ok := gitMergeBase(ctx, commit)
	if !ok {
		return BaseRef{}, false
	}
	return BaseRef{Commit: mergeBase, Ref: strings.TrimPrefix(target, "refs/remotes/"), Source: BaseRefFromOriginHEAD}, true
}

// gitHubEvent holds the fields ResolveBaseRef reads from an event payload.
type gitHubEvent struct {
	Before      string `json:"before"`
	PullRequest *struct {
		Base struct {
			SHA string `json:"sha"`
		} `json:"base"`
	} `json:"pull_request"`
	MergeGroup *struct {
		BaseSHA string `json:"base_sha"`
	} `json:"merge_group"`
}

// readGitHubEvent decodes the event payload at path.
func readGitHubEvent(path string) (event gitHubEvent, err error) {
	if strings.TrimSpace(path) == "" {
		return gitHubEvent{}, fmt.Errorf("%w: %s is not set", errGitHubEventMissing, envGitHubEventPath)
	}
	f, err := os.Open(path) //nolint:gosec // G304: the path is provided by the GitHub Actions runner
	if err != nil {
		return gitHubEvent{}, fmt.Errorf("open event payload: %w", err)
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("close event payload: %w", closeErr)
		}
	}()
	if err = json.NewDecoder(f).Decode(&event); err != nil {
		return gitHubEvent{}, fmt.Errorf("decode event payload: %w", err)
	}
	return event, nil
}

// ChangedFiles lists the files that differ between base and HEAD in the
// current repository, optionally filtered by glob patterns.
//
// Parameters:
// - ctx: Cancels the git command
// - base: The commit to compare against, normally BaseRef.Commit (already a
// merge-base, so a two-dot diff shows only HEAD's side)
// - patterns: MatchGlob patterns; a path is kept when any pattern matches it.
// Nil or empty keeps every path.
//
// Returns:
// - The changed paths, slash-separated and relative to the repository root, in
// git's path order, with their status. Deleted files are included.
// - An error for an invalid base or pattern, or when git fails
//
// Notes:
// - Runs `git diff --raw --no-renames -z <base> HEAD`: a rename is reported as
// ChangeDeleted for the old path and ChangeAdded for the new one, and a change
// of file type (e.g. a regular file made executable) as ChangeModified
// - Paths that are a symlink or a submodule on either side are left out, so a
// check never reads a file through a link (e.g. one pointing at .git/config).
// Read the returned paths with ReadRegularFile to apply the same rule to the
// working tree.
// - Compares commits only; uncommitted changes are not included
func ChangedFiles(ctx context.Context, base string, patterns []string) ([]FileChange, error) {
	if err := validateGitRef(base); err != nil {
		return nil, fmt.Errorf("changed files: %w", err)
	}
	if err := validateGlobs(patterns); err != nil {
		return nil, fmt.Errorf("changed files: %w", err)
	}

	out, err := gitOutput(ctx, "diff", "--raw", "--no-abbrev", "--no-renames", "--no-relative",
		"--no-color", "--no-ext-diff", "-z", base, "HEAD", "--")
	if err != nil {
		return nil, fmt.Errorf("diff %s..HEAD: %w", base, err)
	}
	changes, err := parseRawDiff(out)
	if err != nil {
		return nil, err
	}
	if len(patterns) == 0 {
		return changes, nil
	}

	filtered := make([]FileChange, 0, len(changes))
	for _, change := range changes {
		if matchAnyGlob(patterns, change.Path) {
			filtered = append(filtered, change)
		}
	}
	return filtered, nil
}

// parseRawDiff parses `git diff --raw --no-renames -z` output: NUL-separated
// pairs of ":<old mode> <new mode> <old id> <new id> <status>" and a path.
// Entries whose old or new mode is a symlink or a submodule are dropped.
func parseRawDiff(out string) ([]FileChange, error) {
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	if len(fields) == 1 && fields[0] == "" {
		return nil, nil
	}
	if len(fields)%2 != 0 {
		return nil, fmt.Errorf("%w: odd number of fields", errGitDiffUnparseable)
	}

	changes := make([]FileChange, 0, len(fields)/2)
	for i := 0; i < len(fields); i += 2 {
		meta, filePath := fields[i], fields[i+1]
		parts := strings.Fields(strings.TrimPrefix(meta, ":"))
		if !strings.HasPrefix(meta, ":") || len(parts) != 5 || parts[4] == "" || filePath == "" {
			return nil, fmt.Errorf("%w: %q", errGitDiffUnparseable, meta)
		}
		oldMode, newMode, code := parts[0], parts[1], parts[4]
		if isGitLinkMode(oldMode) || isGitLinkMode(newMode) {
			continue
		}
		var status ChangeStatus
		switch code[0] {
		case 'A', 'C':
			status = ChangeAdded
		case 'M', 'T':
			status = ChangeModified
		case 'D':
			status = ChangeDeleted
		default:
			return nil, fmt.Errorf("%w: status %q for %s", errGitDiffUnparseable, code, filePath)
		}
		changes = append(changes, FileChange{Path: filePath, Status: status})
	}
	return changes, nil
}

// isGitLinkMode reports whether a git tree mode is a symlink (120000) or a
// submodule (160000).
func isGitLinkMode(mode string) bool {
	return mode == "120000" || mode == "160000"
}

// WithWorktree checks ref out into a temporary detached worktree, calls fn
// with its directory, and always removes the worktree afterwards.
//
// This function performs the following steps:
// - Resolves ref to a commit and runs `git worktree add --detach` into a new
// temporary directory, with core.hooksPath pointing at an empty directory so
// no checkout hook runs, and GIT_LFS_SKIP_SMUDGE=1 so Git LFS files stay
// pointer files instead of being downloaded
// - Calls fn with that directory
// - Removes the worktree (`git worktree remove --force`, then deletes the
// temporary directory and runs `git worktree prune`) whether fn returned an
// error, panicked, or ctx was canceled
//
// Parameters:
// - ctx: Cancels the git commands that create the worktree; cleanup runs on a
// detached context with its own timeout so it survives a cancel
// - ref: The branch, tag, or commit to check out
// - fn: The work to do with the checked-out tree; it must not keep the
// directory after returning
//
// Returns:
// - fn's error joined with any cleanup error; a panic in fn is re-raised after
// cleanup
//
// Side Effects:
// - Temporarily registers a worktree in the current repository and writes a
// checkout to the system temp directory
func WithWorktree(ctx context.Context, ref string, fn func(dir string) error) (err error) {
	if fn == nil {
		return errWorktreeFuncMissing
	}
	if err = validateGitRef(ref); err != nil {
		return fmt.Errorf("worktree: %w", err)
	}
	commit, err := resolveCommit(ctx, ref)
	if err != nil {
		return fmt.Errorf("worktree: resolve %s: %w", ref, err)
	}

	parent, err := os.MkdirTemp("", "magex-worktree-*")
	if err != nil {
		return fmt.Errorf("worktree: create temp dir: %w", err)
	}
	dir := filepath.Join(parent, "tree")
	hooksDir := filepath.Join(parent, "no-hooks")
	if err = os.Mkdir(hooksDir, fileops.PermDirPrivate); err != nil {
		return errors.Join(fmt.Errorf("worktree: create %s: %w", hooksDir, err), cleanupWorktree(ctx, "", parent))
	}

	_, err = captureCommandEnv(ctx, []string{"GIT_LFS_SKIP_SMUDGE=1"}, CmdGit,
		"-c", "core.hooksPath="+hooksDir, "worktree", "add", "--detach", "--quiet", dir, commit)
	if err != nil {
		addErr := fmt.Errorf("worktree: add %s at %s: %w", dir, ref, err)
		return errors.Join(addErr, cleanupWorktree(ctx, "", parent))
	}
	defer func() {
		if cleanupErr := cleanupWorktree(ctx, dir, parent); cleanupErr != nil {
			err = errors.Join(err, cleanupErr)
		}
	}()

	return fn(dir)
}

// cleanupWorktree removes the worktree at dir (when non-empty), deletes the
// temporary parent directory, and prunes stale worktree records. A failed
// `git worktree remove` is tolerated when the remaining steps succeed, since
// together they leave the repository clean.
func cleanupWorktree(ctx context.Context, dir, parent string) error {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), worktreeCleanupTimeout)
	defer cancel()

	if dir != "" {
		if _, err := gitOutput(cleanupCtx, "worktree", "remove", "--force", dir); err != nil {
			utils.Debug("git worktree remove %s failed, pruning instead: %v", dir, err)
		}
	}

	var errs []error
	if err := os.RemoveAll(parent); err != nil {
		errs = append(errs, fmt.Errorf("worktree: remove %s: %w", parent, err))
	}
	if _, err := gitOutput(cleanupCtx, "worktree", "prune"); err != nil {
		errs = append(errs, fmt.Errorf("worktree: prune: %w", err))
	}
	return errors.Join(errs...)
}

// LatestReleaseTag returns the highest strict-semver release tag (vX.Y.Z)
// reachable from ref in the current repository.
//
// Parameters:
// - ctx: Cancels the git command
// - ref: The commit-ish whose history is searched, e.g. "HEAD" or a base commit
//
// Returns:
// - The tag name and true when one exists
// - "" and false when no vX.Y.Z tag is reachable; prerelease tags (v1.2.0-rc.1)
// and non-semver tags are ignored
// - An error for an invalid ref or when git fails
func LatestReleaseTag(ctx context.Context, ref string) (string, bool, error) {
	if err := validateGitRef(ref); err != nil {
		return "", false, fmt.Errorf("latest release tag: %w", err)
	}
	out, err := gitOutput(ctx, "tag", "--list", "--merged", ref, "v*")
	if err != nil {
		return "", false, fmt.Errorf("list tags merged into %s: %w", ref, err)
	}

	var (
		best    SemanticVersion
		bestTag string
	)
	for _, line := range strings.Split(out, "\n") {
		tag := strings.TrimSpace(line)
		if !strictSemverPattern.MatchString(tag) {
			continue
		}
		version, parseErr := ParseSemanticVersion(tag)
		if parseErr != nil {
			continue
		}
		if bestTag == "" || version.IsNewerThan(best) {
			best, bestTag = version, tag
		}
	}
	return bestTag, bestTag != "", nil
}

// resolveCommit returns the full commit id ref points at.
func resolveCommit(ctx context.Context, ref string) (string, error) {
	out, err := gitOutput(ctx, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// gitMergeBase returns the best common ancestor of commit and HEAD.
func gitMergeBase(ctx context.Context, commit string) (string, bool) {
	out, err := gitOutput(ctx, "merge-base", commit, "HEAD")
	if err != nil {
		return "", false
	}
	mergeBase := strings.TrimSpace(out)
	return mergeBase, mergeBase != ""
}

// validateGitRef rejects refs that could be read as options, name ranges, or
// carry unsafe characters. It does not check that the ref exists.
func validateGitRef(ref string) error {
	switch {
	case ref == "":
		return fmt.Errorf("%w: empty", errGitRefInvalid)
	case len(ref) > maxGitRefLength:
		return fmt.Errorf("%w: longer than %d characters", errGitRefInvalid, maxGitRefLength)
	case strings.HasPrefix(ref, "-"):
		return fmt.Errorf("%w: %q starts with \"-\"", errGitRefInvalid, ref)
	case strings.Contains(ref, ".."):
		return fmt.Errorf("%w: %q contains \"..\"", errGitRefInvalid, ref)
	case strings.IndexFunc(ref, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0:
		return fmt.Errorf("%w: %q contains whitespace or control characters", errGitRefInvalid, ref)
	}
	if err := exec.ValidateCommandArg(ref); err != nil {
		return fmt.Errorf("%w: %q: %w", errGitRefInvalid, ref, err)
	}
	return nil
}

// gitOutput runs git in the current directory and returns its standard output.
func gitOutput(ctx context.Context, args ...string) (string, error) {
	return captureCommand(ctx, CmdGit, args...)
}
