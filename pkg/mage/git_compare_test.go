package mage

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// errWorktreeCallback is returned by WithWorktree callbacks in tests.
var errWorktreeCallback = errors.New("callback failed")

// isolateGitTestEnv points git at a throwaway global config and clears every
// variable that could redirect git (GIT_DIR from a hook, for example) or change
// how ResolveBaseRef picks a base (GitHub Actions sets several in CI).
func isolateGitTestEnv(t *testing.T) {
	t.Helper()

	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "GIT_") {
			t.Setenv(name, "")
			require.NoError(t, os.Unsetenv(name))
		}
	}
	for _, name := range []string{EnvBaseRef, envGitHubBaseRef, envGitHubEventName, envGitHubEventPath} {
		t.Setenv(name, "")
	}

	gitconfig := filepath.Join(t.TempDir(), "gitconfig")
	require.NoError(t, os.WriteFile(gitconfig, []byte(
		"[user]\n\tname = Test User\n\temail = test@example.com\n"+
			"[init]\n\tdefaultBranch = master\n"+
			"[commit]\n\tgpgsign = false\n"+
			"[tag]\n\tgpgsign = false\n"+
			"[advice]\n\tdetachedHead = false\n",
	), 0o600))
	t.Setenv("GIT_CONFIG_GLOBAL", gitconfig)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
}

// runGit runs git in dir and returns its trimmed output, failing the test on error.
func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	//nolint:gosec // G204: the test chooses every argument
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "git %s: %s", strings.Join(args, " "), out)
	return strings.TrimSpace(string(out))
}

// commitFiles writes files (slash path to content; empty content deletes the
// path) in dir and commits them, returning the new commit id.
func commitFiles(t *testing.T, dir, message string, files map[string]string) string {
	t.Helper()
	for name, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if content == "" {
			runGit(t, dir, "rm", "-q", "--", name)
			continue
		}
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
		runGit(t, dir, "add", "--", name)
	}
	runGit(t, dir, "commit", "-q", "--allow-empty", "-m", message)
	return runGit(t, dir, "rev-parse", "HEAD")
}

// newGitTestRepo creates an isolated repository with one commit on master,
// makes it the working directory, and returns its path and that commit.
func newGitTestRepo(t *testing.T) (dir, initial string) {
	t.Helper()
	isolateGitTestEnv(t)
	dir = t.TempDir()
	runGit(t, dir, "init", "-q")
	initial = commitFiles(t, dir, "initial", map[string]string{"README.md": "hello\n"})
	t.Chdir(dir)
	return dir, initial
}

// clonedGitTestRepo is a clone of a local bare origin whose master has two
// commits; the clone is on a feature branch with one more commit.
type clonedGitTestRepo struct {
	origin  string
	work    string
	master  string
	feature string
}

// newClonedGitTestRepo builds a clonedGitTestRepo and makes the clone the
// working directory.
func newClonedGitTestRepo(t *testing.T) clonedGitTestRepo {
	t.Helper()
	isolateGitTestEnv(t)
	root := t.TempDir()
	repo := clonedGitTestRepo{origin: filepath.Join(root, "origin.git"), work: filepath.Join(root, "work")}

	seed := filepath.Join(root, "seed")
	runGit(t, root, "init", "-q", "--bare", repo.origin)
	runGit(t, root, "init", "-q", seed)
	commitFiles(t, seed, "first", map[string]string{"README.md": "one\n"})
	repo.master = commitFiles(t, seed, "second", map[string]string{"README.md": "two\n"})
	runGit(t, seed, "push", "-q", repo.origin, "master")

	runGit(t, root, "clone", "-q", repo.origin, repo.work)
	runGit(t, repo.work, "checkout", "-q", "-b", "feature")
	repo.feature = commitFiles(t, repo.work, "feature", map[string]string{"feature.txt": "f\n"})

	t.Chdir(repo.work)
	return repo
}

// writeEventPayload writes a GitHub event payload and returns its path.
func writeEventPayload(t *testing.T, payload map[string]any) string {
	t.Helper()
	data, err := json.Marshal(payload)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "event.json")
	require.NoError(t, os.WriteFile(path, data, 0o600))
	return path
}

func TestResolveBaseRefExplicitEnv(t *testing.T) {
	t.Run("a branch resolves to its merge-base with HEAD", func(t *testing.T) {
		dir, initial := newGitTestRepo(t)
		runGit(t, dir, "checkout", "-q", "-b", "feature")
		commitFiles(t, dir, "feature work", map[string]string{"a.txt": "a\n"})
		runGit(t, dir, "checkout", "-q", "master")
		commitFiles(t, dir, "master moves on", map[string]string{"b.txt": "b\n"})
		runGit(t, dir, "checkout", "-q", "feature")
		t.Setenv(EnvBaseRef, "master")

		base, ok, err := ResolveBaseRef(t.Context())
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, BaseRef{Commit: initial, Ref: "master", Source: BaseRefFromEnv}, base)
		assert.Equal(t, initial[:12]+" (master via MAGE_X_BASE_REF)", base.String())
	})

	t.Run("an ancestor SHA is used as is", func(t *testing.T) {
		dir, initial := newGitTestRepo(t)
		commitFiles(t, dir, "second", map[string]string{"a.txt": "a\n"})
		t.Setenv(EnvBaseRef, initial)

		base, ok, err := ResolveBaseRef(t.Context())
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, initial, base.Commit)
	})

	t.Run("an option-like value is rejected", func(t *testing.T) {
		newGitTestRepo(t)
		t.Setenv(EnvBaseRef, "--output=/tmp/x")

		_, ok, err := ResolveBaseRef(t.Context())
		require.ErrorIs(t, err, errGitRefInvalid)
		assert.False(t, ok)
		assert.Contains(t, err.Error(), EnvBaseRef)
	})

	t.Run("an unknown ref is an error, not a fallback", func(t *testing.T) {
		newGitTestRepo(t)
		t.Setenv(EnvBaseRef, "does-not-exist")

		_, ok, err := ResolveBaseRef(t.Context())
		require.ErrorIs(t, err, errGitBaseRefNotFound)
		assert.False(t, ok)
	})
}

func TestResolveBaseRefPullRequest(t *testing.T) {
	t.Run("uses the merge-base with origin/<base>", func(t *testing.T) {
		repo := newClonedGitTestRepo(t)
		t.Setenv(envGitHubBaseRef, "master")
		t.Setenv(envGitHubEventName, "pull_request")

		base, ok, err := ResolveBaseRef(t.Context())
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, BaseRef{Commit: repo.master, Ref: "origin/master", Source: BaseRefFromPullRequest}, base)
	})

	t.Run("falls back to the event's base sha when the branch was not fetched", func(t *testing.T) {
		dir, initial := newGitTestRepo(t)
		commitFiles(t, dir, "pr work", map[string]string{"a.txt": "a\n"})
		t.Setenv(envGitHubBaseRef, "main")
		t.Setenv(envGitHubEventPath, writeEventPayload(t, map[string]any{
			"pull_request": map[string]any{"base": map[string]any{"sha": initial}},
		}))

		base, ok, err := ResolveBaseRef(t.Context())
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, BaseRef{Commit: initial, Ref: initial, Source: BaseRefFromPullRequest}, base)
	})

	t.Run("an unusable base is not found rather than an error", func(t *testing.T) {
		newGitTestRepo(t)
		t.Setenv(envGitHubBaseRef, "main")

		_, ok, err := ResolveBaseRef(t.Context())
		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("an invalid base branch is ignored", func(t *testing.T) {
		newGitTestRepo(t)
		t.Setenv(envGitHubBaseRef, "-x")

		_, ok, err := ResolveBaseRef(t.Context())
		require.NoError(t, err)
		assert.False(t, ok)
	})
}

func TestResolveBaseRefPush(t *testing.T) {
	t.Run("uses the before commit", func(t *testing.T) {
		dir, initial := newGitTestRepo(t)
		commitFiles(t, dir, "pushed", map[string]string{"a.txt": "a\n"})
		t.Setenv(envGitHubEventName, "push")
		t.Setenv(envGitHubEventPath, writeEventPayload(t, map[string]any{"before": initial}))

		base, ok, err := ResolveBaseRef(t.Context())
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, BaseRef{Commit: initial, Ref: initial, Source: BaseRefFromPush}, base)
	})

	tests := map[string]map[string]any{
		"all-zero before (new branch)": {"before": strings.Repeat("0", 40)},
		"before not present locally":   {"before": strings.Repeat("a", 40)},
		"malformed before":             {"before": "HEAD~1"},
		"no before":                    {"after": strings.Repeat("a", 40)},
	}
	for name, payload := range tests {
		t.Run(name, func(t *testing.T) {
			newGitTestRepo(t)
			t.Setenv(envGitHubEventName, "push")
			t.Setenv(envGitHubEventPath, writeEventPayload(t, payload))

			_, ok, err := ResolveBaseRef(t.Context())
			require.NoError(t, err)
			assert.False(t, ok)
		})
	}

	t.Run("an unreadable payload is not found", func(t *testing.T) {
		newGitTestRepo(t)
		t.Setenv(envGitHubEventName, "push")
		t.Setenv(envGitHubEventPath, filepath.Join(t.TempDir(), "missing.json"))

		_, ok, err := ResolveBaseRef(t.Context())
		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("an all-zero before falls through to origin/HEAD", func(t *testing.T) {
		repo := newClonedGitTestRepo(t)
		t.Setenv(envGitHubEventName, "push")
		t.Setenv(envGitHubEventPath, writeEventPayload(t, map[string]any{"before": strings.Repeat("0", 40)}))

		base, ok, err := ResolveBaseRef(t.Context())
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, BaseRefFromOriginHEAD, base.Source)
		assert.Equal(t, repo.master, base.Commit)
	})
}

func TestResolveBaseRefOriginHEAD(t *testing.T) {
	repo := newClonedGitTestRepo(t)

	base, ok, err := ResolveBaseRef(t.Context())
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, BaseRef{Commit: repo.master, Ref: "origin/master", Source: BaseRefFromOriginHEAD}, base)
}

func TestResolveBaseRefNotFound(t *testing.T) {
	newGitTestRepo(t)

	base, ok, err := ResolveBaseRef(t.Context())
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Equal(t, BaseRef{}, base)
}

func TestResolveBaseRefCanceledContext(t *testing.T) {
	newClonedGitTestRepo(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, ok, err := ResolveBaseRef(ctx)
	require.ErrorIs(t, err, context.Canceled)
	assert.False(t, ok)
}

func TestChangedFiles(t *testing.T) {
	dir, _ := newGitTestRepo(t)
	base := commitFiles(t, dir, "base", map[string]string{
		"db/migrations/001_init.sql": "create table a();\n",
		"db/migrations/002_old.sql":  "create table b();\n",
		"api/openapi.yaml":           "openapi: 3.0.0\n",
		"keep.txt":                   "keep\n",
	})
	runGit(t, dir, "mv", "keep.txt", "moved.txt")
	commitFiles(t, dir, "changes", map[string]string{
		"db/migrations/001_init.sql":     "create table a(id int);\n",
		"db/migrations/002_old.sql":      "",
		"db/migrations/003_new.sql":      "create table c();\n",
		"api/openapi.yaml":               "",
		"api/v2/openapi.yaml":            "openapi: 3.1.0\n",
		"dir with space/ünïcode.sql":     "select 1;\n",
		"docs/notes.md":                  "notes\n",
		"db/migrations/.hidden_four.sql": "select 4;\n",
	})

	t.Run("all changes with statuses", func(t *testing.T) {
		changes, err := ChangedFiles(t.Context(), base, nil)
		require.NoError(t, err)
		assert.Equal(t, []FileChange{
			{Path: "api/openapi.yaml", Status: ChangeDeleted},
			{Path: "api/v2/openapi.yaml", Status: ChangeAdded},
			{Path: "db/migrations/.hidden_four.sql", Status: ChangeAdded},
			{Path: "db/migrations/001_init.sql", Status: ChangeModified},
			{Path: "db/migrations/002_old.sql", Status: ChangeDeleted},
			{Path: "db/migrations/003_new.sql", Status: ChangeAdded},
			{Path: "dir with space/ünïcode.sql", Status: ChangeAdded},
			{Path: "docs/notes.md", Status: ChangeAdded},
			{Path: "keep.txt", Status: ChangeDeleted},
			{Path: "moved.txt", Status: ChangeAdded},
		}, changes)
	})

	t.Run("filtered by patterns, deletions included", func(t *testing.T) {
		changes, err := ChangedFiles(t.Context(), base, []string{"db/migrations/*.sql", "api/**/openapi.yaml"})
		require.NoError(t, err)
		assert.Equal(t, []FileChange{
			{Path: "api/openapi.yaml", Status: ChangeDeleted},
			{Path: "api/v2/openapi.yaml", Status: ChangeAdded},
			{Path: "db/migrations/.hidden_four.sql", Status: ChangeAdded},
			{Path: "db/migrations/001_init.sql", Status: ChangeModified},
			{Path: "db/migrations/002_old.sql", Status: ChangeDeleted},
			{Path: "db/migrations/003_new.sql", Status: ChangeAdded},
		}, changes)
	})

	t.Run("no changes", func(t *testing.T) {
		changes, err := ChangedFiles(t.Context(), "HEAD", nil)
		require.NoError(t, err)
		assert.Empty(t, changes)
	})

	t.Run("works from a subdirectory", func(t *testing.T) {
		t.Chdir(filepath.Join(dir, "db"))
		changes, err := ChangedFiles(t.Context(), base, []string{"docs/*.md"})
		require.NoError(t, err)
		assert.Equal(t, []FileChange{{Path: "docs/notes.md", Status: ChangeAdded}}, changes)
	})

	t.Run("invalid input", func(t *testing.T) {
		_, err := ChangedFiles(t.Context(), "-p", nil)
		require.ErrorIs(t, err, errGitRefInvalid)

		_, err = ChangedFiles(t.Context(), base, []string{"../x"})
		require.ErrorIs(t, err, errGlobInvalid)

		_, err = ChangedFiles(t.Context(), "does-not-exist", nil)
		require.Error(t, err)
	})
}

func TestParseNameStatus(t *testing.T) {
	changes, err := parseNameStatus("A\x00a.txt\x00T\x00link\x00C100\x00copy.txt\x00")
	require.NoError(t, err)
	assert.Equal(t, []FileChange{
		{Path: "a.txt", Status: ChangeAdded},
		{Path: "link", Status: ChangeModified},
		{Path: "copy.txt", Status: ChangeAdded},
	}, changes)

	_, err = parseNameStatus("A\x00a.txt\x00M\x00")
	require.ErrorIs(t, err, errGitDiffUnparseable)

	_, err = parseNameStatus("U\x00a.txt\x00")
	require.ErrorIs(t, err, errGitDiffUnparseable)

	_, err = parseNameStatus("\x00a.txt\x00")
	require.ErrorIs(t, err, errGitDiffUnparseable)
}

// worktreeCount returns how many worktrees git has registered for dir's repository.
func worktreeCount(t *testing.T, dir string) int {
	t.Helper()
	return strings.Count(runGit(t, dir, "worktree", "list", "--porcelain"), "worktree ")
}

func TestWithWorktree(t *testing.T) {
	dir, initial := newGitTestRepo(t)
	commitFiles(t, dir, "update", map[string]string{"README.md": "changed\n"})

	t.Run("checks out the ref and cleans up", func(t *testing.T) {
		var seen string
		err := WithWorktree(t.Context(), initial, func(wt string) error {
			seen = wt
			content, readErr := os.ReadFile(filepath.Join(wt, "README.md")) //nolint:gosec // G304: path is inside the test worktree
			require.NoError(t, readErr)
			assert.Equal(t, "hello\n", string(content))
			assert.Equal(t, 2, worktreeCount(t, dir))
			return nil
		})
		require.NoError(t, err)
		require.NotEmpty(t, seen)
		assert.NoDirExists(t, seen)
		assert.NoDirExists(t, filepath.Dir(seen))
		assert.Equal(t, 1, worktreeCount(t, dir))
	})

	t.Run("cleans up when the callback fails", func(t *testing.T) {
		var seen string
		err := WithWorktree(t.Context(), "HEAD", func(wt string) error {
			seen = wt
			return errWorktreeCallback
		})
		require.ErrorIs(t, err, errWorktreeCallback)
		assert.NoDirExists(t, seen)
		assert.Equal(t, 1, worktreeCount(t, dir))
	})

	t.Run("cleans up when the callback panics", func(t *testing.T) {
		var seen string
		assert.PanicsWithValue(t, "boom", func() {
			_ = WithWorktree(t.Context(), "HEAD", func(wt string) error { //nolint:errcheck // the callback panics
				seen = wt
				panic("boom")
			})
		})
		require.NotEmpty(t, seen)
		assert.NoDirExists(t, seen)
		assert.Equal(t, 1, worktreeCount(t, dir))
	})

	t.Run("cleans up when the context is canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		var seen string
		err := WithWorktree(ctx, "HEAD", func(wt string) error {
			seen = wt
			cancel()
			return ctx.Err()
		})
		require.ErrorIs(t, err, context.Canceled)
		assert.NoDirExists(t, seen)
		assert.Equal(t, 1, worktreeCount(t, dir))
	})

	t.Run("cleans up when the callback deletes the worktree", func(t *testing.T) {
		err := WithWorktree(t.Context(), "HEAD", os.RemoveAll)
		require.NoError(t, err)
		assert.Equal(t, 1, worktreeCount(t, dir))
	})

	t.Run("rejects bad input", func(t *testing.T) {
		require.ErrorIs(t, WithWorktree(t.Context(), "HEAD", nil), errWorktreeFuncMissing)
		require.ErrorIs(t, WithWorktree(t.Context(), "--force", func(string) error { return nil }), errGitRefInvalid)
		require.Error(t, WithWorktree(t.Context(), "does-not-exist", func(string) error {
			t.Error("callback must not run for an unknown ref")
			return nil
		}))
		assert.Equal(t, 1, worktreeCount(t, dir))
	})
}

func TestLatestReleaseTag(t *testing.T) {
	dir, _ := newGitTestRepo(t)
	runGit(t, dir, "tag", "v1.0.0")
	commitFiles(t, dir, "two", map[string]string{"a.txt": "2\n"})
	runGit(t, dir, "tag", "-a", "v1.2.0", "-m", "annotated")
	commitFiles(t, dir, "three", map[string]string{"a.txt": "3\n"})
	runGit(t, dir, "tag", "v1.10.0")
	for _, tag := range []string{"v2.0.0-rc.1", "v3", "v3.0", "release-9.9.9", "v4.0.0.0", "vfoo"} {
		runGit(t, dir, "tag", tag)
	}

	// A higher release exists only on another branch.
	runGit(t, dir, "checkout", "-q", "-b", "other")
	commitFiles(t, dir, "other", map[string]string{"b.txt": "b\n"})
	runGit(t, dir, "tag", "v9.9.9")
	runGit(t, dir, "checkout", "-q", "master")

	tag, ok, err := LatestReleaseTag(t.Context(), "HEAD")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "v1.10.0", tag, "semantic order, prereleases and non-semver tags ignored")

	tag, ok, err = LatestReleaseTag(t.Context(), "v1.2.0")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "v1.2.0", tag)

	tag, ok, err = LatestReleaseTag(t.Context(), "other")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "v9.9.9", tag)

	_, _, err = LatestReleaseTag(t.Context(), "-x")
	require.ErrorIs(t, err, errGitRefInvalid)

	_, _, err = LatestReleaseTag(t.Context(), "does-not-exist")
	require.Error(t, err)
}

func TestLatestReleaseTagWithoutTags(t *testing.T) {
	newGitTestRepo(t)

	tag, ok, err := LatestReleaseTag(t.Context(), "HEAD")
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Empty(t, tag)
}

func TestValidateGitRef(t *testing.T) {
	valid := []string{"HEAD", "origin/main", "v1.2.3", "feature/x-y_z", strings.Repeat("a", 40), "HEAD~1", "main@{1}"}
	for _, ref := range valid {
		require.NoError(t, validateGitRef(ref), ref)
	}

	invalid := []string{"", "-p", "--output=x", "a..b", "a b", "a\tb", "a\nb", "a;b", "a$(id)", strings.Repeat("a", 257)}
	for _, ref := range invalid {
		require.ErrorIs(t, validateGitRef(ref), errGitRefInvalid, ref)
	}
}
