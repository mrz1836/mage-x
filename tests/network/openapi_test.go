//go:build integration
// +build integration

package network

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mrz1836/mage-x/pkg/mage"
)

// openapiNetworkBaseSpec is the base side of the real-tool comparison.
const openapiNetworkBaseSpec = `openapi: 3.0.3
info:
  title: Users API
  version: 1.4.0
paths:
  /v1/users/{id}:
    get:
      operationId: getUser
      parameters:
        - name: id
          in: path
          required: true
          schema:
            type: string
      responses:
        "200":
          description: The user.
          content:
            application/json:
              schema:
                $ref: "./schemas/user.yaml"
`

// openapiNetworkBaseSchema is the external schema at the base: email is required.
const openapiNetworkBaseSchema = `type: object
required:
  - id
  - email
properties:
  id:
    type: string
  email:
    type: string
`

// openapiNetworkHeadSchema removes the required email property and changes the
// type of id: two breaking changes for response consumers.
const openapiNetworkHeadSchema = `type: object
required:
  - id
properties:
  id:
    type: integer
`

// isolateOpenapiNetworkEnv clears the settings and CI variables the openapi
// commands read, and points git at a throwaway global config.
func isolateOpenapiNetworkEnv(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "GIT_") || strings.HasPrefix(name, "MAGE_X_OPENAPI_") || strings.HasPrefix(name, "GITHUB_") {
			t.Setenv(name, "")
			require.NoError(t, os.Unsetenv(name))
		}
	}
	t.Setenv(mage.EnvBaseRef, "")

	gitconfig := filepath.Join(t.TempDir(), "gitconfig")
	require.NoError(t, os.WriteFile(gitconfig, []byte(
		"[user]\n\tname = Test User\n\temail = test@example.com\n"+
			"[init]\n\tdefaultBranch = master\n"+
			"[commit]\n\tgpgsign = false\n"+
			"[advice]\n\tdetachedHead = false\n",
	), 0o600))
	t.Setenv("GIT_CONFIG_GLOBAL", gitconfig)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
}

// gitRun runs git in dir and returns its trimmed output.
func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	//nolint:gosec // G204: the test chooses every argument
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "git %s: %s", strings.Join(args, " "), out)
	return strings.TrimSpace(string(out))
}

// gitCommitFiles writes files into dir, commits them, and returns the commit.
func gitCommitFiles(t *testing.T, dir, message string, files map[string]string) string {
	t.Helper()
	for name, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
		gitRun(t, dir, "add", "--", name)
	}
	gitRun(t, dir, "commit", "-q", "-m", message)
	return gitRun(t, dir, "rev-parse", "HEAD")
}

// captureStdout returns what fn writes to os.Stdout, where the openapi
// commands print their annotations.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	original := os.Stdout
	r, w, err := os.Pipe()
	require.NoError(t, err)
	os.Stdout = w
	defer func() { os.Stdout = original }()

	done := make(chan string)
	go func() {
		var buf bytes.Buffer
		_, copyErr := io.Copy(&buf, r)
		assert.NoError(t, copyErr)
		done <- buf.String()
	}()

	fn()
	require.NoError(t, w.Close())
	return <-done
}

// TestOpenapiChecksWithRealTools installs the pinned oasdiff and vacuum, builds
// a repository whose HEAD breaks the base spec through an external $ref, and
// runs the openapi commands: the breaking change fails, a major info.version
// bump makes it pass, the changelog is produced, and lint applies the fail
// severity to vacuum's real findings.
func TestOpenapiChecksWithRealTools(t *testing.T) {
	requireNetworkTests(t)

	for _, spec := range []mage.GoTool{mage.OasdiffTool(), mage.VacuumTool()} {
		t.Setenv(spec.VersionEnv(), "")
		bin, err := mage.EnsureGoTool(t.Context(), spec)
		require.NoError(t, err)
		assert.Contains(t, filepath.ToSlash(bin), "/magex/gotools/"+spec.Package+"@"+spec.DefaultVersion+"/")
	}

	isolateOpenapiNetworkEnv(t)
	repo := t.TempDir()
	gitRun(t, repo, "init", "-q")
	base := gitCommitFiles(t, repo, "base", map[string]string{
		"api/openapi.yaml":      openapiNetworkBaseSpec,
		"api/schemas/user.yaml": openapiNetworkBaseSchema,
	})
	gitRun(t, repo, "checkout", "-q", "-b", "feature")
	gitCommitFiles(t, repo, "break the user schema", map[string]string{"api/schemas/user.yaml": openapiNetworkHeadSchema})
	t.Chdir(repo)

	t.Run("breaking change fails", func(t *testing.T) {
		var err error
		out := captureStdout(t, func() { err = mage.Openapi{}.Breaking("base=" + base) })
		require.Error(t, err)
		assert.Contains(t, err.Error(), "breaking OpenAPI changes are not allowed")
		assert.Contains(t, out, "error: [response-required-property-removed] GET /v1/users/{id}")
		assert.Contains(t, out, "api/schemas/user.yaml:6:5: error: [response-property-type-changed] GET /v1/users/{id}")
	})

	t.Run("changelog never fails on breaking changes", func(t *testing.T) {
		var err error
		out := captureStdout(t, func() { err = mage.Openapi{}.Changelog("base=" + base) })
		require.NoError(t, err)
		assert.Contains(t, out, "### `api/openapi.yaml`")
		assert.Contains(t, out, "#### API Changelog 1.4.0 vs. 1.4.0")
	})

	t.Run("major version bump allows the change", func(t *testing.T) {
		gitCommitFiles(t, repo, "major bump", map[string]string{
			"api/openapi.yaml": strings.Replace(openapiNetworkBaseSpec, "version: 1.4.0", "version: 2.0.0", 1),
		})
		var err error
		out := captureStdout(t, func() { err = mage.Openapi{}.Breaking("base=" + base) })
		require.NoError(t, err)
		assert.Contains(t, out, "[allowed by major version bump (1.4.0 -> 2.0.0)]")
		assert.NotContains(t, out, ": error:")
	})

	t.Run("a ref outside the globs with a loosening config still fails", func(t *testing.T) {
		// The spec refs ../schemas/user.yaml, which the default globs do not
		// match, and the change adds an .oasdiff.yaml that would hide every
		// path; oasdiff must use the base's configuration.
		other := t.TempDir()
		gitRun(t, other, "init", "-q")
		otherBase := gitCommitFiles(t, other, "base", map[string]string{
			"api/openapi.yaml":  strings.Replace(openapiNetworkBaseSpec, "./schemas/user.yaml", "../schemas/user.yaml", 1),
			"schemas/user.yaml": openapiNetworkBaseSchema,
		})
		gitRun(t, other, "checkout", "-q", "-b", "feature")
		gitCommitFiles(t, other, "break the shared schema", map[string]string{
			"schemas/user.yaml": openapiNetworkHeadSchema,
			".oasdiff.yaml":     "unmatch-path: \".*\"\n",
		})
		t.Chdir(other)

		var err error
		out := captureStdout(t, func() { err = mage.Openapi{}.Breaking("base=" + otherBase) })
		require.Error(t, err)
		assert.Contains(t, err.Error(), "breaking OpenAPI changes are not allowed")
		assert.Contains(t, out, `notice: openapi:breaking: ".oasdiff.yaml" changed since the base`)
		assert.Contains(t, out, "schemas/user.yaml:6:5: error: [response-property-type-changed] GET /v1/users/{id}")

		// An environment file in the checkout could set OASDIFF_CONFIG to the
		// new configuration; magex keeps such variables away from the tools.
		t.Setenv("OASDIFF_CONFIG", filepath.Join(other, ".oasdiff.yaml"))
		out = captureStdout(t, func() { err = mage.Openapi{}.Breaking("base=" + otherBase) })
		require.Error(t, err, "OASDIFF_CONFIG does not reach oasdiff")
		assert.Contains(t, out, "error: [response-property-type-changed]")
	})

	t.Run("lint applies the fail severity", func(t *testing.T) {
		var err error
		out := captureStdout(t, func() { err = mage.Openapi{}.Lint() })
		require.Error(t, err, "the spec has no info.description, an error in vacuum's recommended rules")
		assert.Contains(t, err.Error(), "OpenAPI lint findings at or above the fail severity")
		assert.Contains(t, out, "api/openapi.yaml:2:1: error: [info-description]")

		// VACUUM_RULESET would swap in a ruleset with no rules; it does not
		// reach vacuum, so the finding still fails the check.
		noRules := filepath.Join(t.TempDir(), "no-rules.yaml")
		require.NoError(t, os.WriteFile(noRules, []byte("rules: {}\n"), 0o600))
		t.Setenv("VACUUM_RULESET", noRules)
		require.Error(t, mage.Openapi{}.Lint(), "VACUUM_RULESET does not reach vacuum")

		t.Setenv(mage.EnvOpenapiLintFailSeverity, "none")
		require.NoError(t, mage.Openapi{}.Lint())
	})
}
