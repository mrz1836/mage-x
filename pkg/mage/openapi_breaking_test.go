package mage

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The oasdiff samples in testdata/openapi are real `oasdiff breaking --format
// json` output (oasdiff v1.42.0) for a base and HEAD pair: HEAD removes
// GET /admin/v1/stats, removes the required property email from the user schema,
// changes its age property from integer to string (in the external
// api/schemas/user.yaml), and changes a query parameter pattern (a warning).
// oasdiff_breaking_ignored.json is the same comparison with an ignore file
// listing the removed path. Base paths were replaced with {{BASE}}.

// openapiBreakingBaseFiles is the base side of the sample comparison.
func openapiBreakingBaseFiles(version string) map[string]string {
	return map[string]string{
		"api/openapi.yaml":      testOpenapiSpec(version, "/v1/users", "/v1/users/{id}", "/admin/v1/stats"),
		"api/schemas/user.yaml": "type: object\nproperties:\n  age:\n    type: integer\n",
	}
}

// openapiBreakingHeadFiles is the HEAD side of the sample comparison.
func openapiBreakingHeadFiles(version string, paths ...string) map[string]string {
	if len(paths) == 0 {
		paths = []string{"/v1/users", "/v1/users/{id}"}
	}
	return map[string]string{
		"api/openapi.yaml":      testOpenapiSpec(version, paths...),
		"api/schemas/user.yaml": "type: object\nproperties:\n  age:\n    type: string\n",
	}
}

// newOpenapiTestRepo commits baseFiles on master, then headFiles on a new
// feature branch (skipped when empty), makes the repository the working
// directory, and returns its directory and the base commit.
func newOpenapiTestRepo(t *testing.T, baseFiles, headFiles map[string]string) (dir, base string) {
	t.Helper()
	isolateOpenapiEnv(t)
	dir, _ = newGitTestRepo(t)
	base = commitFiles(t, dir, "base", baseFiles)
	runGit(t, dir, "checkout", "-q", "-b", "feature")
	if len(headFiles) > 0 {
		commitFiles(t, dir, "head", headFiles)
	}
	return dir, base
}

// oasdiffSampleHandler answers oasdiff runs with all when no ignore file is
// passed and with kept when one is.
func oasdiffSampleHandler(all, kept []byte) func(string, []string) (toolRun, error) {
	return func(_ string, args []string) (toolRun, error) {
		if slices.Contains(args, "--err-ignore=") {
			return toolRun{stdout: all}, nil
		}
		return toolRun{stdout: kept}, nil
	}
}

// realPath resolves symlinks so paths can be compared with what git reports.
func realPath(t *testing.T, p string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(p)
	require.NoError(t, err)
	return resolved
}

func TestParseOpenapiMajor(t *testing.T) {
	tests := []struct {
		version string
		want    int
		wantOK  bool
	}{
		{"0.3", 0, true},
		{"v0.3.1", 0, true},
		{"0.3.1-beta", 0, true},
		{"0.10.0+build.7", 0, true},
		{"1.0.0", 1, true},
		{"V2", 2, true},
		{" 10.4.1 ", 10, true},
		{"", 0, false},
		{"latest", 0, false},
		{"1.x", 0, false},
		{"1.2.3.4", 0, false},
		{"version 1", 0, false},
		{"99999999999999999999.0.0", 0, false},
		{"999.0.0", 999, true},
		{"2024-11-15", 0, false},
		{"2025-01-02-beta", 0, false},
		{"20241115", 0, false},
		{"2024.11.0", 0, false},
		{"v2024.1", 0, false},
		{"1000.0.0", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.version, func(t *testing.T) {
			got, ok := parseOpenapiMajor(tt.version)
			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestOpenapiPathVersion(t *testing.T) {
	tests := []struct {
		path        string
		wantFamily  string
		wantVersion int
		wantOK      bool
	}{
		{path: "/v1", wantFamily: "/", wantVersion: 1, wantOK: true},
		{path: "/v1/users/{id}", wantFamily: "/", wantVersion: 1, wantOK: true},
		{path: "/admin/v1/users", wantFamily: "/admin/", wantVersion: 1, wantOK: true},
		{path: "/v10", wantFamily: "/", wantVersion: 10, wantOK: true},
		{path: "/api/v2beta/users"},
		{path: "/api/v2beta/v3/users", wantFamily: "/api/v2beta/", wantVersion: 3, wantOK: true},
		{path: "/users"},
		{path: "/V1/users"},
		{path: "/{version}/users"},
		{path: ""},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			family, version, ok := openapiPathVersion(tt.path)
			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.wantFamily, family)
			assert.Equal(t, tt.wantVersion, version)
		})
	}
}

func TestOpenapiPathFamilies(t *testing.T) {
	families := openapiPathFamilies([]string{"/v1/users", "/v2/users", "/admin/v1/stats", "/health", "/api/v2beta/x"})
	assert.Equal(t, map[string]int{"/": 2, "/admin/": 1}, families)
	assert.Empty(t, openapiPathFamilies(nil))
}

func TestEvaluateBreakingChangesAllowRules(t *testing.T) {
	allRules := openapiAllowRules{preV1: true, majorBump: true, pathVersion: true}
	change := func(path string) oasdiffChange {
		return oasdiffChange{ID: "api-path-removed-without-deprecation", Text: "removed", Level: oasdiffLevelErr, Operation: "GET", Path: path}
	}
	doc := func(version string, paths ...string) openapiDocument {
		return openapiDocument{version: version, paths: paths}
	}
	head := func(version string, paths ...string) *openapiDocument {
		d := doc(version, paths...)
		return &d
	}

	tests := []struct {
		name      string
		rules     openapiAllowRules
		base      openapiDocument
		head      *openapiDocument
		change    oasdiffChange
		ignored   bool
		want      []string
		wantNotes []string
	}{
		{
			name:   "no rule enabled",
			base:   doc("0.1.0", "/v1/a"),
			head:   head("2.0.0", "/v2/a"),
			change: change("/v1/a"),
		},
		{
			name:   "pre-v1 base",
			rules:  openapiAllowRules{preV1: true},
			base:   doc("0.3"),
			head:   head("0.4"),
			change: change("/a"),
			want:   []string{"pre-v1 (base info.version 0.3)"},
		},
		{
			name:   "pre-v1 base with prefix and prerelease",
			rules:  openapiAllowRules{preV1: true},
			base:   doc("v0.3.1-beta"),
			head:   head("1.0.0"),
			change: change("/a"),
			want:   []string{"pre-v1 (base info.version v0.3.1-beta)"},
		},
		{
			name:   "pre-v1 needs the base below 1.0.0",
			rules:  openapiAllowRules{preV1: true},
			base:   doc("1.0.0"),
			head:   head("0.9.0"),
			change: change("/a"),
		},
		{
			name:      "pre-v1 with an unparseable base version",
			rules:     openapiAllowRules{preV1: true},
			base:      doc("latest"),
			head:      head("latest"),
			change:    change("/a"),
			wantNotes: []string{`api.yaml: the pre-v1 rule does not apply because the base info.version "latest" is not a version number`},
		},
		{
			name:      "pre-v1 without a base version",
			rules:     openapiAllowRules{preV1: true},
			base:      doc(""),
			head:      head("1.0.0"),
			change:    change("/a"),
			wantNotes: []string{"api.yaml: the pre-v1 rule does not apply because the base spec has no info.version"},
		},
		{
			name:   "major bump",
			rules:  openapiAllowRules{majorBump: true},
			base:   doc("1.4.0"),
			head:   head("2.0.0"),
			change: change("/a"),
			want:   []string{"major version bump (1.4.0 -> 2.0.0)"},
		},
		{
			name:   "minor bump is not enough",
			rules:  openapiAllowRules{majorBump: true},
			base:   doc("1.4.0"),
			head:   head("1.5.0"),
			change: change("/a"),
		},
		{
			name:   "major downgrade",
			rules:  openapiAllowRules{majorBump: true},
			base:   doc("2.0.0"),
			head:   head("1.0.0"),
			change: change("/a"),
		},
		{
			name:      "major bump with an unparseable HEAD version",
			rules:     openapiAllowRules{majorBump: true},
			base:      doc("1.0.0"),
			head:      head("next"),
			change:    change("/a"),
			wantNotes: []string{`api.yaml: the major version rule does not apply because the HEAD info.version "next" is not a version number`},
		},
		{
			name:   "date versions are not semantic versions",
			rules:  openapiAllowRules{preV1: true, majorBump: true},
			base:   doc("2024-11-15"),
			head:   head("2025-01-02"),
			change: change("/a"),
			wantNotes: []string{
				`api.yaml: the pre-v1 rule does not apply because the base info.version "2024-11-15" is a date or calendar version, not a semantic version`,
				`api.yaml: the major version rule does not apply because the base info.version "2024-11-15" is a date or calendar version, not a semantic version`,
			},
		},
		{
			name:      "calendar version at HEAD",
			rules:     openapiAllowRules{majorBump: true},
			base:      doc("1.4.0"),
			head:      head("2024.11.0"),
			change:    change("/a"),
			wantNotes: []string{`api.yaml: the major version rule does not apply because the HEAD info.version "2024.11.0" is a date or calendar version, not a semantic version`},
		},
		{
			name:   "two-digit-year calendar versions read as semantic versions",
			rules:  openapiAllowRules{majorBump: true},
			base:   doc("24.11.0"),
			head:   head("25.1.0"),
			change: change("/a"),
			want:   []string{"major version bump (24.11.0 -> 25.1.0)"},
		},
		{
			name:      "a major of 1000 or more is not a semantic version",
			rules:     openapiAllowRules{majorBump: true},
			base:      doc("1000.0.0"),
			head:      head("1001.0.0"),
			change:    change("/a"),
			wantNotes: []string{`api.yaml: the major version rule does not apply because the base info.version "1000.0.0" has a major version of 1000 or more, which is not treated as a semantic version`},
		},
		{
			name:   "path version bump in the change's family",
			rules:  openapiAllowRules{pathVersion: true},
			base:   doc("1.0.0", "/v1/users"),
			head:   head("1.0.0", "/v1/users", "/v2/users"),
			change: change("/v1/users"),
			want:   []string{"path version bump (/v1 -> /v2)"},
		},
		{
			name:   "path version bump in another family",
			rules:  openapiAllowRules{pathVersion: true},
			base:   doc("1.0.0", "/v1/users", "/admin/v1/stats"),
			head:   head("1.0.0", "/v2/users", "/admin/v1/stats"),
			change: change("/admin/v1/stats"),
		},
		{
			name:   "path version bump in a prefixed family",
			rules:  openapiAllowRules{pathVersion: true},
			base:   doc("1.0.0", "/v1/users", "/admin/v1/stats"),
			head:   head("1.0.0", "/v1/users", "/admin/v2/stats"),
			change: change("/admin/v1/stats"),
			want:   []string{"path version bump (/admin/v1 -> /admin/v2)"},
		},
		{
			name:   "unversioned path",
			rules:  openapiAllowRules{pathVersion: true},
			base:   doc("1.0.0", "/users", "/v1/x"),
			head:   head("1.0.0", "/v2/x"),
			change: change("/users"),
		},
		{
			name:   "v2beta is not a version",
			rules:  openapiAllowRules{pathVersion: true},
			base:   doc("1.0.0", "/api/v2beta/x"),
			head:   head("1.0.0", "/api/v3beta/x"),
			change: change("/api/v2beta/x"),
		},
		{
			name:   "family removed at HEAD",
			rules:  openapiAllowRules{pathVersion: true},
			base:   doc("1.0.0", "/v1/users"),
			head:   head("1.0.0", "/health"),
			change: change("/v1/users"),
		},
		{
			name:    "ignore file",
			base:    doc("1.0.0"),
			head:    head("1.0.0"),
			change:  change("/a"),
			ignored: true,
			want:    []string{"ignore file .oasdiff-ignore"},
		},
		{
			name:    "every rule matches",
			rules:   allRules,
			base:    doc("0.9.0", "/v1/a"),
			head:    head("1.0.0", "/v2/a"),
			change:  change("/v1/a"),
			ignored: true,
			want: []string{
				"ignore file .oasdiff-ignore",
				"pre-v1 (base info.version 0.9.0)",
				"major version bump (0.9.0 -> 1.0.0)",
				"path version bump (/v1 -> /v2)",
			},
		},
		{
			name:   "enabled rules that do not match",
			rules:  allRules,
			base:   doc("1.2.0", "/v1/a"),
			head:   head("1.3.0", "/v1/b"),
			change: change("/v1/a"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			findings, notes := evaluateBreakingChanges("api.yaml", tt.base, tt.head,
				[]oasdiffChange{tt.change}, []bool{tt.ignored}, tt.rules, "ignore file .oasdiff-ignore")
			require.Len(t, findings, 1)
			assert.Equal(t, tt.want, findings[0].allowedBy)
			assert.Equal(t, len(tt.want) == 0, findings[0].blocking())
			assert.Equal(t, tt.wantNotes, notes)
		})
	}
}

func TestEvaluateBreakingChangesWarningLevel(t *testing.T) {
	warning := oasdiffChange{ID: "request-parameter-pattern-changed", Text: "pattern", Level: oasdiffLevelWarn, Path: "/v1/a"}
	rules := openapiAllowRules{preV1: true, majorBump: true, pathVersion: true}

	findings, notes := evaluateBreakingChanges("api.yaml", openapiDocument{version: "latest"}, &openapiDocument{version: "0.1.0"},
		[]oasdiffChange{warning, warning}, []bool{false, true}, rules, "ignore file x")
	require.Len(t, findings, 2)
	assert.False(t, findings[0].blocking(), "warnings never block")
	assert.Empty(t, findings[0].allowedBy, "rules other than the ignore file are not listed for warnings")
	assert.Equal(t, []string{"ignore file x"}, findings[1].allowedBy)
	assert.Nil(t, notes, "version notes only matter for error-level changes")

	t.Run("info level does not block", func(t *testing.T) {
		info := oasdiffChange{ID: "api-version-changed", Text: "version", Level: oasdiffLevelInfo}
		findings, _ := evaluateBreakingChanges("api.yaml", openapiDocument{version: "1.0.0"}, &openapiDocument{version: "1.0.0"},
			[]oasdiffChange{info}, nil, openapiAllowRules{}, "")
		require.Len(t, findings, 1)
		assert.False(t, findings[0].blocking())
	})

	t.Run("missing or unknown levels block", func(t *testing.T) {
		for _, level := range []int{0, 4, -1} {
			unknown := oasdiffChange{ID: "x", Text: "t", Level: level}
			findings, _ := evaluateBreakingChanges("api.yaml", openapiDocument{version: "0.1.0"}, &openapiDocument{version: "0.1.0"},
				[]oasdiffChange{unknown}, nil, openapiAllowRules{}, "")
			require.Len(t, findings, 1)
			assert.True(t, findings[0].blocking(), "level %d", level)

			allowed, _ := evaluateBreakingChanges("api.yaml", openapiDocument{version: "0.1.0"}, &openapiDocument{version: "0.1.0"},
				[]oasdiffChange{unknown}, nil, openapiAllowRules{preV1: true}, "")
			assert.Equal(t, []string{"pre-v1 (base info.version 0.1.0)"}, allowed[0].allowedBy, "rules apply as for errors")
		}
	})
}

func TestEvaluateRemovedSpec(t *testing.T) {
	allRules := openapiAllowRules{preV1: true, majorBump: true, pathVersion: true}

	t.Run("pre-v1 allows removal", func(t *testing.T) {
		findings, _ := evaluateRemovedSpec("api/old.yaml", openapiDocument{version: "0.2.0"}, allRules, false, "")
		require.Len(t, findings, 1)
		assert.Equal(t, openapiSpecRemovedID, findings[0].change.ID)
		assert.Equal(t, []string{"pre-v1 (base info.version 0.2.0)"}, findings[0].allowedBy)
	})

	t.Run("stable spec removal is blocked", func(t *testing.T) {
		findings, notes := evaluateRemovedSpec("api/old.yaml", openapiDocument{version: "1.0.0", paths: []string{"/v1/a"}}, allRules, false, "")
		require.Len(t, findings, 1)
		assert.True(t, findings[0].blocking())
		assert.Empty(t, notes)
	})

	t.Run("ignore file entry allows removal", func(t *testing.T) {
		findings, _ := evaluateRemovedSpec("api/old.yaml", openapiDocument{version: "1.0.0"}, allRules, true, "ignore file .oasdiff-ignore")
		require.Len(t, findings, 1)
		assert.Equal(t, []string{"ignore file .oasdiff-ignore"}, findings[0].allowedBy)
	})

	t.Run("pre-v1 disabled", func(t *testing.T) {
		findings, _ := evaluateRemovedSpec("api/old.yaml", openapiDocument{version: "0.2.0"}, openapiAllowRules{majorBump: true}, false, "")
		require.Len(t, findings, 1)
		assert.True(t, findings[0].blocking())
	})
}

func TestParseRemovedSpecIgnores(t *testing.T) {
	allowed := parseRemovedSpecIgnores([]byte("# retired specs\n" +
		"api-spec-removed api/old.yaml replaced by api/v2.yaml\n" +
		"API-SPEC-REMOVED ./api/legacy.json\r\n" +
		"api-spec-removed\n" +
		"GET /v1/users api path removed without deprecation\n"))
	assert.Equal(t, map[string]bool{"api/old.yaml": true, "api/legacy.json": true}, allowed)
	assert.Empty(t, parseRemovedSpecIgnores(nil))
}

func TestParseOasdiffChanges(t *testing.T) {
	sample := readOpenapiSample(t, "oasdiff_breaking.json")

	t.Run("real sample", func(t *testing.T) {
		changes, err := parseOasdiffChanges(toolRun{stdout: sample}, "breaking", "api/openapi.yaml")
		require.NoError(t, err)
		require.Len(t, changes, 6)

		assert.Equal(t, "api-path-removed-without-deprecation", changes[0].ID)
		assert.Equal(t, oasdiffLevelErr, changes[0].Level)
		assert.Equal(t, "GET", changes[0].Operation)
		assert.Equal(t, "/admin/v1/stats", changes[0].Path)
		assert.Nil(t, changes[0].RevisionSource)
		require.NotNil(t, changes[0].BaseSource)
		assert.Equal(t, 41, changes[0].BaseSource.Line)

		require.NotNil(t, changes[1].RevisionSource)
		assert.Equal(t, oasdiffSource{File: "api/schemas/user.yaml", Line: 8, Column: 5}, *changes[1].RevisionSource)
		assert.Equal(t, "6dc2a4796bd0", changes[1].Fingerprint)

		assert.Equal(t, oasdiffLevelWarn, changes[5].Level)
		assert.NotEmpty(t, changes[5].Comment)
	})

	t.Run("fail-on exit code from a config file", func(t *testing.T) {
		changes, err := parseOasdiffChanges(toolRun{stdout: sample, exitCode: oasdiffExitFailOn}, "breaking", "api/openapi.yaml")
		require.NoError(t, err)
		assert.Len(t, changes, 6)
	})

	t.Run("no changes", func(t *testing.T) {
		changes, err := parseOasdiffChanges(toolRun{stdout: []byte("[]\n")}, "breaking", "api/openapi.yaml")
		require.NoError(t, err)
		assert.Empty(t, changes)
	})

	t.Run("load failure", func(t *testing.T) {
		run := toolRun{exitCode: 102, stderr: `Error: failed to load revision spec from "api/openapi.yaml"`}
		_, err := parseOasdiffChanges(run, "breaking", "api/openapi.yaml")
		require.ErrorIs(t, err, errOpenapiToolFailed)
		assert.Contains(t, err.Error(), "exited with code 102")
		assert.Contains(t, err.Error(), "failed to load revision spec")
	})

	t.Run("exit 1 without json", func(t *testing.T) {
		_, err := parseOasdiffChanges(toolRun{exitCode: 1}, "breaking", "api/openapi.yaml")
		require.ErrorIs(t, err, errOpenapiToolFailed)
		assert.Contains(t, err.Error(), "no output")
	})

	t.Run("unexpected output", func(t *testing.T) {
		_, err := parseOasdiffChanges(toolRun{stdout: []byte("not json")}, "breaking", "api/openapi.yaml")
		require.ErrorIs(t, err, errOpenapiToolOutput)
		_, err = parseOasdiffChanges(toolRun{}, "breaking", "api/openapi.yaml")
		require.ErrorIs(t, err, errOpenapiToolOutput)
	})
}

func TestToolFailureTruncatesOutput(t *testing.T) {
	err := toolFailure("vacuum lint", "api/openapi.yaml", toolRun{exitCode: 2, stdout: []byte(strings.Repeat("x", toolOutputSnippetLimit+50))})
	require.ErrorIs(t, err, errOpenapiToolFailed)
	assert.Contains(t, err.Error(), strings.Repeat("x", toolOutputSnippetLimit)+"...")
	assert.NotContains(t, err.Error(), strings.Repeat("x", toolOutputSnippetLimit+1))
}

func TestMarkIgnoredChanges(t *testing.T) {
	all, err := parseOasdiffChanges(toolRun{stdout: readOpenapiSample(t, "oasdiff_breaking.json")}, "breaking", "a")
	require.NoError(t, err)
	kept, err := parseOasdiffChanges(toolRun{stdout: readOpenapiSample(t, "oasdiff_breaking_ignored.json")}, "breaking", "a")
	require.NoError(t, err)

	assert.Equal(t, []bool{true, false, false, false, false, false}, markIgnoredChanges(all, kept))

	t.Run("duplicates are matched one for one", func(t *testing.T) {
		dup := oasdiffChange{ID: "x", Text: "same", Level: oasdiffLevelErr}
		assert.Equal(t, []bool{false, true}, markIgnoredChanges([]oasdiffChange{dup, dup}, []oasdiffChange{dup}))
	})

	t.Run("nothing ignored", func(t *testing.T) {
		assert.Equal(t, []bool{false, false, false, false, false, false}, markIgnoredChanges(all, all))
	})
}

func TestBreakingFindingAnnotation(t *testing.T) {
	root := t.TempDir()
	base := oasdiffChange{ID: "response-property-type-changed", Text: "type changed", Level: oasdiffLevelErr, Operation: "GET", Path: "/v1/users"}

	t.Run("blocked change in an external ref", func(t *testing.T) {
		change := base
		change.RevisionSource = &oasdiffSource{File: "api/schemas/user.yaml", Line: 8, Column: 5}
		a := breakingFinding{spec: "api/openapi.yaml", change: change}.annotation(root)
		assert.Equal(t, Annotation{
			File: "api/schemas/user.yaml", Line: 8, Col: 5, Title: "response-property-type-changed",
			Message: "GET /v1/users: type changed (spec api/openapi.yaml)",
		}, a)
	})

	t.Run("allowed change without a revision source", func(t *testing.T) {
		a := breakingFinding{spec: "api/openapi.yaml", change: base, allowedBy: []string{"pre-v1 (base info.version 0.1.0)", "ignore file x"}}.annotation(root)
		assert.Equal(t, "api/openapi.yaml", a.File)
		assert.Zero(t, a.Line)
		assert.Equal(t, "GET /v1/users: type changed [allowed by pre-v1 (base info.version 0.1.0); ignore file x]", a.Message)
	})

	t.Run("revision source outside the repository", func(t *testing.T) {
		change := base
		change.RevisionSource = &oasdiffSource{File: filepath.Join(filepath.Dir(root), "shared.yaml"), Line: 3}
		a := breakingFinding{spec: "api/openapi.yaml", change: change}.annotation(root)
		assert.Equal(t, "api/openapi.yaml", a.File)
		assert.Zero(t, a.Line)
	})

	t.Run("warning without an operation", func(t *testing.T) {
		change := oasdiffChange{ID: "api-security-component-oauth-url-changed", Text: "auth URL modified", Level: oasdiffLevelWarn}
		a := breakingFinding{spec: "api/openapi.yaml", change: change}.annotation(root)
		assert.Equal(t, "auth URL modified [oasdiff warning: may break clients; does not fail the check]", a.Message)
	})
}

func TestBreakingSummaryMarkdown(t *testing.T) {
	base := BaseRef{Commit: strings.Repeat("a", 40), Ref: "origin/main", Source: BaseRefFromPullRequest}

	t.Run("no findings", func(t *testing.T) {
		md := breakingReport{base: base, specs: 2}.summaryMarkdown(0, 0, 0)
		assert.Contains(t, md, "## OpenAPI breaking changes")
		assert.Contains(t, md, "Compared 2 specs with base `aaaaaaaaaaaa (origin/main via pull_request)`.")
		assert.Contains(t, md, "No breaking changes.")
	})

	t.Run("rows escape pipes and newlines", func(t *testing.T) {
		report := breakingReport{
			base:  base,
			specs: 1,
			findings: []breakingFinding{
				{spec: "api/a.yaml", change: oasdiffChange{ID: "x", Text: "a | b\nc", Level: oasdiffLevelErr, Operation: "GET", Path: "/v1/a"}},
				{spec: "api/a.yaml", change: oasdiffChange{ID: "y", Text: "w", Level: oasdiffLevelWarn}},
				{spec: "api/a.yaml", change: oasdiffChange{ID: "z", Text: "m", Level: oasdiffLevelErr}, allowedBy: []string{"major version bump (1.0.0 -> 2.0.0)"}},
			},
			notes: []string{"api/b.yaml is new since the base; there is nothing to compare it with"},
		}
		md := report.summaryMarkdown(1, 1, 1)
		assert.Contains(t, md, "| `api/a.yaml` | `x` | `GET /v1/a` | a \\| b c | **not allowed** |")
		assert.Contains(t, md, "| `api/a.yaml` | `y` |  | w | warning only |")
		assert.Contains(t, md, "| `api/a.yaml` | `z` |  | m | major version bump (1.0.0 -> 2.0.0) |")
		assert.Contains(t, md, "**Result:** 1 breaking change not allowed by any rule (1 allowed, 1 warning-level).")
		assert.Contains(t, md, "- api/b.yaml is new since the base")
	})
}

func TestOpenapiBreakingBlocksUnallowedChanges(t *testing.T) {
	sample := readOpenapiSample(t, "oasdiff_breaking.json")
	dir, base := newOpenapiTestRepo(t, openapiBreakingBaseFiles("1.4.0"), openapiBreakingHeadFiles("1.5.0"))
	h := newOpenapiTestHarness(t, true, oasdiffSampleHandler(sample, sample))

	err := h.runner.breaking(t.Context(), []string{"base=" + base})
	require.ErrorIs(t, err, errOpenapiBreaking)
	assert.Contains(t, err.Error(), "5 breaking changes are not allowed in api/openapi.yaml")

	out := h.out.String()
	assert.Equal(t, 5, strings.Count(out, "::error "))
	assert.Contains(t, out, "::error file=api/schemas/user.yaml,line=8,col=5,title=response-property-type-changed::"+
		"GET /v1/users: the `items/age` response's property `type` changed from `integer` to `string` for status `200` (spec api/openapi.yaml)\n")
	assert.Contains(t, out, "::error file=api/openapi.yaml,title=api-path-removed-without-deprecation::GET /admin/v1/stats: API path removed without deprecation\n")
	assert.Contains(t, out, "::warning file=api/openapi.yaml,line=14,col=13,title=request-parameter-pattern-changed::")

	summary := h.summaryText(t)
	assert.Contains(t, summary, "| `api/openapi.yaml` | `api-path-removed-without-deprecation` | `GET /admin/v1/stats` | API path removed without deprecation | **not allowed** |")
	assert.Contains(t, summary, "**Result:** 5 breaking changes not allowed by any rule (0 allowed, 1 warning-level).")

	assert.Equal(t, []string{"oasdiff"}, h.tools.installs)
	require.Len(t, h.tools.calls, 1, "no ignore file means a single oasdiff run")
	call := h.tools.calls[0]
	require.Len(t, call, 12)
	assert.Equal(t, []string{
		"/fake/bin/oasdiff", "breaking", filepath.FromSlash("api/openapi.yaml"),
		filepath.Join(realPath(t, dir), "api", "openapi.yaml"),
		"--format", "json", "--open=false", "--composed=false", "--err-ignore=", "--warn-ignore=", "--config",
	}, call[:11])
	assert.True(t, strings.HasPrefix(filepath.Base(call[11]), "magex-oasdiff-"), "without a base configuration, an empty one: %s", call[11])
	assert.NoFileExists(t, call[11], "the empty configuration is removed")
	worktree := h.tools.dirs[0]
	assert.Equal(t, "tree", filepath.Base(worktree), "oasdiff runs in the base worktree")
	assert.NoDirExists(t, worktree, "the base worktree is removed")
}

func TestOpenapiBreakingOasdiffConfig(t *testing.T) {
	sample := readOpenapiSample(t, "oasdiff_breaking.json")
	configArg := func(call []string) string {
		for i, arg := range call {
			if arg == "--config" && i+1 < len(call) {
				return call[i+1]
			}
		}
		return ""
	}

	for _, name := range []string{".oasdiff.yaml", "oasdiff.yml"} {
		t.Run("base "+name+" is passed explicitly", func(t *testing.T) {
			baseFiles := openapiBreakingBaseFiles("1.4.0")
			baseFiles[name] = "deprecation-days-stable: 30\n"
			_, base := newOpenapiTestRepo(t, baseFiles, openapiBreakingHeadFiles("1.5.0"))
			h := newOpenapiTestHarness(t, false, oasdiffSampleHandler(sample, sample))

			require.ErrorIs(t, h.runner.breaking(t.Context(), []string{"base=" + base}), errOpenapiBreaking)
			require.Len(t, h.tools.calls, 1)
			assert.Equal(t, filepath.Join(h.tools.dirs[0], name), configArg(h.tools.calls[0]))
		})
	}

	t.Run("a base config that does not load is skipped with a warning", func(t *testing.T) {
		baseFiles := openapiBreakingBaseFiles("1.4.0")
		baseFiles[".oasdiff.yaml"] = "unmatch-path: [\n"
		_, base := newOpenapiTestRepo(t, baseFiles, openapiBreakingHeadFiles("1.5.0"))
		h := newOpenapiTestHarness(t, false, nil)
		h.tools.handler = func(_ string, args []string) (toolRun, error) {
			if strings.HasSuffix(configArg(args), ".oasdiff.yaml") {
				return toolRun{exitCode: 107, stderr: "Error: failed to load config file: read error: yaml: line 1\nUsage: ..."}, nil
			}
			return toolRun{stdout: sample}, nil
		}

		require.ErrorIs(t, h.runner.breaking(t.Context(), []string{"base=" + base}), errOpenapiBreaking)
		require.Len(t, h.tools.calls, 2, "the run is repeated without the configuration")
		assert.True(t, strings.HasPrefix(filepath.Base(configArg(h.tools.calls[1])), "magex-oasdiff-"))
		assert.Contains(t, h.out.String(), "warning: oasdiff cannot load the base .oasdiff.yaml "+
			"(Error: failed to load config file: read error: yaml: line 1); comparing without an oasdiff configuration\n")
	})

	t.Run("a symlinked base config is ignored", func(t *testing.T) {
		dir, _ := newOpenapiTestRepo(t, openapiBreakingBaseFiles("1.4.0"), nil)
		if err := os.Symlink("api/openapi.yaml", filepath.Join(dir, ".oasdiff.yaml")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		runGit(t, dir, "add", ".oasdiff.yaml")
		runGit(t, dir, "commit", "-q", "-m", "link")
		newBase := runGit(t, dir, "rev-parse", "HEAD")
		commitFiles(t, dir, "head", openapiBreakingHeadFiles("1.5.0"))
		h := newOpenapiTestHarness(t, false, oasdiffSampleHandler(sample, sample))

		require.ErrorIs(t, h.runner.breaking(t.Context(), []string{"base=" + newBase}), errOpenapiBreaking)
		assert.Contains(t, h.out.String(), "warning: Ignoring the base .oasdiff.yaml: it is a symlink or not a regular file")
		assert.True(t, strings.HasPrefix(filepath.Base(configArg(h.tools.calls[0])), "magex-oasdiff-"))
	})
}

func TestOpenapiBreakingSymlinkRetargetIsAChange(t *testing.T) {
	sample := readOpenapiSample(t, "oasdiff_breaking.json")
	isolateOpenapiEnv(t)
	dir, _ := newGitTestRepo(t)
	files := map[string]string{
		"api/openapi.yaml":         testOpenapiSpec("1.4.0", "/v1/users"),
		"api/schemas/user_v1.yaml": "type: object\n",
		"api/schemas/user_v2.yaml": "type: string\n",
	}
	commitFiles(t, dir, "schemas", files)
	link := filepath.Join(dir, "api", "schemas", "user.yaml")
	if err := os.Symlink("user_v1.yaml", link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	runGit(t, dir, "add", "api/schemas/user.yaml")
	runGit(t, dir, "commit", "-q", "-m", "link")
	base := runGit(t, dir, "rev-parse", "HEAD")
	require.NoError(t, os.Remove(link))
	require.NoError(t, os.Symlink("user_v2.yaml", link))
	runGit(t, dir, "add", "api/schemas/user.yaml")
	runGit(t, dir, "commit", "-q", "-m", "retarget")
	h := newOpenapiTestHarness(t, false, oasdiffSampleHandler(sample, sample))

	require.ErrorIs(t, h.runner.breaking(t.Context(), []string{"base=" + base}), errOpenapiBreaking)
	assert.Len(t, h.tools.calls, 1, "a retargeted symlink is a change, so the comparison runs")
	assert.NotContains(t, h.out.String(), "nothing changed")
}

func TestOpenapiBreakingUsesBaseOasdiffConfig(t *testing.T) {
	sample := readOpenapiSample(t, "oasdiff_breaking.json")

	for _, name := range []string{".oasdiff.yaml", "oasdiff.yml"} {
		t.Run(name, func(t *testing.T) {
			head := openapiBreakingHeadFiles("1.5.0")
			head[name] = "unmatch-path: \".*\"\n"
			_, base := newOpenapiTestRepo(t, openapiBreakingBaseFiles("1.4.0"), head)

			var configs []string
			h := newOpenapiTestHarness(t, false, nil)
			h.tools.handler = func(_ string, args []string) (toolRun, error) {
				configs = append(configs, args[len(args)-1])
				return toolRun{stdout: sample}, nil
			}

			err := h.runner.breaking(t.Context(), []string{"base=" + base})
			require.ErrorIs(t, err, errOpenapiBreaking, "a configuration added by the change is not applied before it merges")
			require.Len(t, configs, 1)
			assert.True(t, strings.HasPrefix(filepath.Base(configs[0]), "magex-oasdiff-"),
				"the base has no configuration, so oasdiff gets an empty one, not the new file: %s", configs[0])
			assert.Contains(t, h.out.String(), `notice: openapi:breaking: "`+name+`" changed since the base; `+
				"oasdiff uses the base version of its configuration, so the change takes effect once it is merged\n")
		})
	}
}

func TestOpenapiBreakingRunsForChangesOutsideTheGlobs(t *testing.T) {
	sample := readOpenapiSample(t, "oasdiff_breaking.json")
	// The spec refs ../schemas/user.yaml, which the default globs do not match.
	_, base := newOpenapiTestRepo(t,
		map[string]string{
			"api/openapi.yaml":  testOpenapiSpec("1.4.0", "/v1/users"),
			"schemas/user.yaml": "type: object\n",
		},
		map[string]string{"schemas/user.yaml": "type: string\n"})
	h := newOpenapiTestHarness(t, false, oasdiffSampleHandler(sample, sample))

	require.ErrorIs(t, h.runner.breaking(t.Context(), []string{"base=" + base}), errOpenapiBreaking)
	assert.Len(t, h.tools.calls, 1, "any committed change runs the comparison")
}

func TestOpenapiBreakingRemovedSpecIgnoreEntry(t *testing.T) {
	_, base := newOpenapiTestRepo(t,
		map[string]string{
			"api/openapi.yaml": testOpenapiSpec("1.0.0", "/v1/a"),
			"api/legacy.yaml":  testOpenapiSpec("1.0.0", "/v1/l"),
		},
		map[string]string{
			"api/legacy.yaml":        "",
			DefaultOpenapiIgnoreFile: "# Retired in favor of api/openapi.yaml\napi-spec-removed api/legacy.yaml\n",
		})
	h := newOpenapiTestHarness(t, false, nil)

	require.NoError(t, h.runner.breaking(t.Context(), []string{"base=" + base}))
	assert.Contains(t, h.out.String(), "api/legacy.yaml: warning: [api-spec-removed] the OpenAPI spec was removed "+
		"(or no longer has a top-level openapi or swagger key) [allowed by ignore file .oasdiff-ignore]\n")
}

func TestOpenapiBreakingRenamedSpec(t *testing.T) {
	spec := testOpenapiSpec("1.0.0", "/v1/a")
	_, base := newOpenapiTestRepo(t,
		map[string]string{"api/old.yaml": spec},
		map[string]string{"api/old.yaml": "", "api/v1/openapi.yaml": spec})
	h := newOpenapiTestHarness(t, false, nil)

	require.NoError(t, h.runner.breaking(t.Context(), []string{"base=" + base}))
	assert.Contains(t, h.out.String(), "notice: api/v1/openapi.yaml was renamed from api/old.yaml with identical content; "+
		"compared it with the base version of api/old.yaml\n")
	assert.NotContains(t, h.out.String(), openapiSpecRemovedID)
	require.Len(t, h.tools.calls, 1)
	assert.Equal(t, filepath.FromSlash("api/old.yaml"), h.tools.calls[0][2])
	assert.True(t, strings.HasSuffix(h.tools.calls[0][3], filepath.Join("api", "v1", "openapi.yaml")))

	t.Run("edited copies are not renames", func(t *testing.T) {
		_, base := newOpenapiTestRepo(t,
			map[string]string{"api/old.yaml": spec},
			map[string]string{"api/old.yaml": "", "api/new.yaml": testOpenapiSpec("1.0.1", "/v1/a")})
		h := newOpenapiTestHarness(t, false, nil)
		require.ErrorIs(t, h.runner.breaking(t.Context(), []string{"base=" + base}), errOpenapiBreaking)
		assert.Contains(t, h.out.String(), "api/old.yaml: error: [api-spec-removed]")
	})
}

func TestBreakingSummaryMarkdownLimitsRows(t *testing.T) {
	report := breakingReport{base: BaseRef{Commit: "abc", Ref: "main", Source: baseRefFromParam}, specs: 1}
	for i := range openapiSummaryRowLimit + 5 {
		report.findings = append(report.findings, breakingFinding{
			spec:      "api/a.yaml",
			change:    oasdiffChange{ID: "allowed-" + strconv.Itoa(i), Text: "t", Level: oasdiffLevelErr},
			allowedBy: []string{"major version bump (1.0.0 -> 2.0.0)"},
		})
	}
	report.findings = append(report.findings, breakingFinding{spec: "api/a.yaml", change: oasdiffChange{ID: "blocked", Text: "t", Level: oasdiffLevelErr}})

	md := report.summaryMarkdown(1, openapiSummaryRowLimit+5, 0)
	assert.Contains(t, md, "| `api/a.yaml` | `blocked` |  | t | **not allowed** |", "blocking rows come first")
	assert.Equal(t, openapiSummaryRowLimit, strings.Count(md, "| `api/a.yaml` |"))
	assert.Contains(t, md, "6 more not shown; see the annotations.")
}

func TestOpenapiBreakingAllowRulesEndToEnd(t *testing.T) {
	sample := readOpenapiSample(t, "oasdiff_breaking.json")

	t.Run("major bump", func(t *testing.T) {
		_, base := newOpenapiTestRepo(t, openapiBreakingBaseFiles("1.4.0"), openapiBreakingHeadFiles("2.0.0"))
		h := newOpenapiTestHarness(t, true, oasdiffSampleHandler(sample, sample))

		require.NoError(t, h.runner.breaking(t.Context(), []string{"base=" + base}))
		out := h.out.String()
		assert.NotContains(t, out, "::error")
		assert.Equal(t, 6, strings.Count(out, "::warning "))
		assert.Contains(t, out, "[allowed by major version bump (1.4.0 -> 2.0.0)]")
		assert.Contains(t, h.summaryText(t), "**Result:** no blocking breaking changes (5 allowed, 1 warning-level).")
	})

	t.Run("major bump rule disabled", func(t *testing.T) {
		_, base := newOpenapiTestRepo(t, openapiBreakingBaseFiles("1.4.0"), openapiBreakingHeadFiles("2.0.0"))
		t.Setenv(EnvOpenapiAllowBreakingOnMajor, "false")
		h := newOpenapiTestHarness(t, false, oasdiffSampleHandler(sample, sample))
		require.ErrorIs(t, h.runner.breaking(t.Context(), []string{"base=" + base}), errOpenapiBreaking)
	})

	t.Run("pre-v1", func(t *testing.T) {
		_, base := newOpenapiTestRepo(t, openapiBreakingBaseFiles("0.4.0"), openapiBreakingHeadFiles("0.5.0"))
		h := newOpenapiTestHarness(t, false, oasdiffSampleHandler(sample, sample))

		require.NoError(t, h.runner.breaking(t.Context(), []string{"base=" + base}))
		assert.Contains(t, h.out.String(), "warning: [api-path-removed-without-deprecation] GET /admin/v1/stats: "+
			"API path removed without deprecation [allowed by pre-v1 (base info.version 0.4.0)]")
	})

	t.Run("path version bump covers its family only", func(t *testing.T) {
		_, base := newOpenapiTestRepo(t, openapiBreakingBaseFiles("1.4.0"),
			openapiBreakingHeadFiles("1.5.0", "/v1/users", "/v1/users/{id}", "/v2/users"))
		h := newOpenapiTestHarness(t, false, oasdiffSampleHandler(sample, sample))

		err := h.runner.breaking(t.Context(), []string{"base=" + base})
		require.ErrorIs(t, err, errOpenapiBreaking)
		assert.Contains(t, err.Error(), "1 breaking change is not allowed")
		out := h.out.String()
		assert.Contains(t, out, "api/openapi.yaml: error: [api-path-removed-without-deprecation] GET /admin/v1/stats")
		assert.Equal(t, 4, strings.Count(out, "[allowed by path version bump (/v1 -> /v2)]"))
	})
}

func TestOpenapiBreakingIgnoreFile(t *testing.T) {
	all := readOpenapiSample(t, "oasdiff_breaking.json")
	kept := readOpenapiSample(t, "oasdiff_breaking_ignored.json")

	t.Run("default ignore file", func(t *testing.T) {
		head := openapiBreakingHeadFiles("1.5.0")
		head[DefaultOpenapiIgnoreFile] = "GET /admin/v1/stats api path removed without deprecation\n"
		dir, base := newOpenapiTestRepo(t, openapiBreakingBaseFiles("1.4.0"), head)
		h := newOpenapiTestHarness(t, true, oasdiffSampleHandler(all, kept))

		err := h.runner.breaking(t.Context(), []string{"base=" + base})
		require.ErrorIs(t, err, errOpenapiBreaking)
		assert.Contains(t, err.Error(), "4 breaking changes are not allowed")
		assert.Contains(t, h.out.String(), "::warning file=api/openapi.yaml,title=api-path-removed-without-deprecation::"+
			"GET /admin/v1/stats: API path removed without deprecation [allowed by ignore file .oasdiff-ignore]\n")
		assert.Contains(t, h.summaryText(t), "| API path removed without deprecation | ignore file .oasdiff-ignore |")

		require.Len(t, h.tools.calls, 2, "one run without and one with the ignore file")
		ignoreArg := "--err-ignore=" + filepath.Join(realPath(t, dir), DefaultOpenapiIgnoreFile)
		assert.Contains(t, h.tools.calls[1], ignoreArg)
		assert.Contains(t, h.tools.calls[1], "--warn-ignore="+strings.TrimPrefix(ignoreArg, "--err-ignore="))
	})

	t.Run("ignore file setting", func(t *testing.T) {
		head := openapiBreakingHeadFiles("1.5.0")
		head["config/oasdiff-ignore.txt"] = "GET /admin/v1/stats api path removed without deprecation\n"
		_, base := newOpenapiTestRepo(t, openapiBreakingBaseFiles("1.4.0"), head)
		t.Setenv(EnvOpenapiIgnoreFile, "config/oasdiff-ignore.txt")
		h := newOpenapiTestHarness(t, false, oasdiffSampleHandler(all, kept))

		require.ErrorIs(t, h.runner.breaking(t.Context(), []string{"base=" + base}), errOpenapiBreaking)
		assert.Contains(t, h.out.String(), "[allowed by ignore file config/oasdiff-ignore.txt]")
	})

	t.Run("missing ignore file setting", func(t *testing.T) {
		_, base := newOpenapiTestRepo(t, openapiBreakingBaseFiles("1.4.0"), openapiBreakingHeadFiles("1.5.0"))
		t.Setenv(EnvOpenapiIgnoreFile, "missing.txt")
		h := newOpenapiTestHarness(t, false, oasdiffSampleHandler(all, kept))

		err := h.runner.breaking(t.Context(), []string{"base=" + base})
		require.ErrorIs(t, err, errOpenapiSetting)
		assert.Contains(t, err.Error(), EnvOpenapiIgnoreFile)
		assert.Empty(t, h.tools.installs)
	})
}

func TestOpenapiBreakingNewAndRemovedSpecs(t *testing.T) {
	_, base := newOpenapiTestRepo(t,
		map[string]string{
			"api/alpha.yaml":  testOpenapiSpec("0.2.0", "/v1/a"),
			"api/stable.yaml": testOpenapiSpec("1.0.0", "/v1/s"),
		},
		map[string]string{
			"api/alpha.yaml":  "",
			"api/stable.yaml": "",
			"api/new.yaml":    testOpenapiSpec("1.0.0", "/v1/n"),
		})
	h := newOpenapiTestHarness(t, false, nil)

	err := h.runner.breaking(t.Context(), []string{"base=" + base})
	require.ErrorIs(t, err, errOpenapiBreaking)
	assert.Contains(t, err.Error(), "1 breaking change is not allowed in api/stable.yaml")

	out := h.out.String()
	assert.Contains(t, out, "notice: api/new.yaml is new since the base; there is nothing to compare it with\n")
	assert.Contains(t, out, "api/alpha.yaml: warning: [api-spec-removed] the OpenAPI spec was removed "+
		"(or no longer has a top-level openapi or swagger key) [allowed by pre-v1 (base info.version 0.2.0)]\n")
	assert.Contains(t, out, "api/stable.yaml: error: [api-spec-removed]")
	assert.Empty(t, h.tools.calls, "no spec exists on both sides, so oasdiff never runs")
}

func TestOpenapiBreakingAdditiveChangePasses(t *testing.T) {
	_, base := newOpenapiTestRepo(t,
		map[string]string{"api/openapi.yaml": testOpenapiSpec("1.0.0", "/v1/a")},
		map[string]string{"api/openapi.yaml": testOpenapiSpec("1.1.0", "/v1/a", "/v1/b")})
	h := newOpenapiTestHarness(t, true, nil)

	require.NoError(t, h.runner.breaking(t.Context(), []string{"base=" + base}))
	assert.Empty(t, h.out.String(), "no annotations for a compatible change")
	assert.Contains(t, h.summaryText(t), "No breaking changes.")
	assert.Len(t, h.tools.calls, 1)
}

func TestOpenapiBreakingSkipsNonOpenapiFiles(t *testing.T) {
	_, base := newOpenapiTestRepo(t,
		map[string]string{
			"api/openapi.yaml": testOpenapiSpec("1.0.0", "/v1/a"),
			"api/config.yaml":  "replicas: 1\n",
		},
		map[string]string{"api/config.yaml": "replicas: 2\n"})
	h := newOpenapiTestHarness(t, false, nil)

	require.NoError(t, h.runner.breaking(t.Context(), []string{"base=" + base}))
	require.Len(t, h.tools.calls, 1, "only the spec is compared")
	assert.Equal(t, filepath.FromSlash("api/openapi.yaml"), h.tools.calls[0][2])
}

func TestOpenapiBreakingSkips(t *testing.T) {
	spec := map[string]string{"api/openapi.yaml": testOpenapiSpec("1.0.0", "/v1/a")}

	t.Run("nothing changed", func(t *testing.T) {
		_, base := newOpenapiTestRepo(t, spec, nil)
		h := newOpenapiTestHarness(t, true, nil)

		require.NoError(t, h.runner.breaking(t.Context(), []string{"base=" + base}))
		assert.Contains(t, h.out.String(), "::notice::openapi:breaking skipped: nothing changed since "+base[:12])
		assert.Contains(t, h.summaryText(t), "## OpenAPI breaking changes\n\nSkipped: nothing changed since ")
		assert.Empty(t, h.tools.installs, "a skipped check installs nothing")
	})

	t.Run("no base", func(t *testing.T) {
		newOpenapiTestRepo(t, spec, map[string]string{"api/openapi.yaml": testOpenapiSpec("2.0.0")})
		h := newOpenapiTestHarness(t, false, nil)

		require.NoError(t, h.runner.breaking(t.Context(), nil))
		assert.Contains(t, h.out.String(), "notice: openapi:breaking skipped: no comparison base found (MAGE_X_OPENAPI_BASE=pr-base)")
		assert.Empty(t, h.tools.installs)
	})

	t.Run("no release tag", func(t *testing.T) {
		newOpenapiTestRepo(t, spec, map[string]string{"api/openapi.yaml": testOpenapiSpec("2.0.0")})
		t.Setenv(EnvOpenapiBase, OpenapiBaseLastTag)
		h := newOpenapiTestHarness(t, false, nil)

		require.NoError(t, h.runner.breaking(t.Context(), nil))
		assert.Contains(t, h.out.String(), "notice: openapi:breaking skipped: no earlier vX.Y.Z release tag is reachable from HEAD")
	})
}

func TestOpenapiBreakingNoSpecs(t *testing.T) {
	t.Run("globs match nothing", func(t *testing.T) {
		_, base := newOpenapiTestRepo(t, map[string]string{"README.md": "x\n"}, map[string]string{"README.md": "y\n"})
		h := newOpenapiTestHarness(t, false, nil)

		err := h.runner.breaking(t.Context(), []string{"base=" + base})
		require.ErrorIs(t, err, errOpenapiNoSpecs)
		assert.Contains(t, err.Error(), EnvOpenapiSpecs)
	})

	t.Run("no base and no specs", func(t *testing.T) {
		newOpenapiTestRepo(t, map[string]string{"README.md": "x\n"}, nil)
		h := newOpenapiTestHarness(t, false, nil)
		require.ErrorIs(t, h.runner.breaking(t.Context(), nil), errOpenapiNoSpecs)
	})

	t.Run("only non-OpenAPI files match", func(t *testing.T) {
		_, base := newOpenapiTestRepo(t, map[string]string{"api/config.yaml": "a: 1\n"}, map[string]string{"api/config.yaml": "a: 2\n"})
		h := newOpenapiTestHarness(t, false, nil)
		require.ErrorIs(t, h.runner.breaking(t.Context(), []string{"base=" + base}), errOpenapiNoSpecs)
	})

	t.Run("custom globs", func(t *testing.T) {
		_, base := newOpenapiTestRepo(t, map[string]string{"spec/openapi.yaml": testOpenapiSpec("1.0.0")}, nil)
		t.Setenv(EnvOpenapiSpecs, "openapi/*.yaml")
		h := newOpenapiTestHarness(t, false, nil)
		err := h.runner.breaking(t.Context(), []string{"base=" + base})
		require.ErrorIs(t, err, errOpenapiNoSpecs)
		assert.Contains(t, err.Error(), `MAGE_X_OPENAPI_SPECS="openapi/*.yaml"`)
	})
}

func TestOpenapiBreakingSpecParameter(t *testing.T) {
	dir, base := newOpenapiTestRepo(t, map[string]string{
		"api/openapi.yaml": testOpenapiSpec("1.0.0", "/v1/a"),
		"api/other.yaml":   testOpenapiSpec("1.0.0", "/v1/o"),
	}, nil)
	// An uncommitted edit: no committed change, but spec= compares anyway.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "api", "openapi.yaml"), []byte(testOpenapiSpec("1.0.0")), 0o600))
	h := newOpenapiTestHarness(t, false, nil)

	require.NoError(t, h.runner.breaking(t.Context(), []string{"base=" + base, "spec=api/openapi.yaml"}))
	require.Len(t, h.tools.calls, 1)
	assert.Equal(t, filepath.FromSlash("api/openapi.yaml"), h.tools.calls[0][2])

	t.Run("spec parameter matching nothing", func(t *testing.T) {
		h := newOpenapiTestHarness(t, false, nil)
		err := h.runner.breaking(t.Context(), []string{"base=" + base, "spec=api/missing.yaml"})
		require.ErrorIs(t, err, errOpenapiNoSpecs)
		assert.Contains(t, err.Error(), `spec="api/missing.yaml"`)
	})
}

func TestOpenapiBreakingErrors(t *testing.T) {
	baseFiles := map[string]string{"api/openapi.yaml": testOpenapiSpec("1.0.0", "/v1/a")}
	headFiles := map[string]string{"api/openapi.yaml": testOpenapiSpec("1.0.0")}

	t.Run("oasdiff fails", func(t *testing.T) {
		_, base := newOpenapiTestRepo(t, baseFiles, headFiles)
		h := newOpenapiTestHarness(t, false, func(string, []string) (toolRun, error) {
			return toolRun{exitCode: 102, stderr: `Error: failed to load revision spec from "api/openapi.yaml"`}, nil
		})
		err := h.runner.breaking(t.Context(), []string{"base=" + base})
		require.ErrorIs(t, err, errOpenapiToolFailed)
		assert.Contains(t, err.Error(), "failed to load revision spec")
	})

	t.Run("oasdiff cannot start", func(t *testing.T) {
		_, base := newOpenapiTestRepo(t, baseFiles, headFiles)
		h := newOpenapiTestHarness(t, false, func(string, []string) (toolRun, error) {
			return toolRun{}, errFakeToolStart
		})
		require.ErrorIs(t, h.runner.breaking(t.Context(), []string{"base=" + base}), errFakeToolStart)
	})

	t.Run("invalid allow setting", func(t *testing.T) {
		newOpenapiTestRepo(t, baseFiles, headFiles)
		t.Setenv(EnvOpenapiAllowBreakingPreV1, "maybe")
		h := newOpenapiTestHarness(t, false, nil)
		err := h.runner.breaking(t.Context(), nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), EnvOpenapiAllowBreakingPreV1)
	})

	t.Run("unknown parameter", func(t *testing.T) {
		newOpenapiTestRepo(t, baseFiles, headFiles)
		h := newOpenapiTestHarness(t, false, nil)
		require.ErrorIs(t, h.runner.breaking(t.Context(), []string{"bse=main"}), errOpenapiParam)
	})

	t.Run("unknown base", func(t *testing.T) {
		newOpenapiTestRepo(t, baseFiles, headFiles)
		h := newOpenapiTestHarness(t, false, nil)
		require.ErrorIs(t, h.runner.breaking(t.Context(), []string{"base=no-such-ref"}), errOpenapiParam)
	})
}
