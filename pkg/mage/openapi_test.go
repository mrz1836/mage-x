package mage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mrz1836/mage-x/pkg/exec"
)

// errFakeToolStart is returned by fake tool runners that simulate a tool that
// could not be started.
var errFakeToolStart = errors.New("fake tool could not start")

// isolateOpenapiEnv clears every setting the openapi commands read, including
// the GitHub Actions variables, so the developer's or CI's environment cannot
// change a test's outcome.
func isolateOpenapiEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		EnvOpenapiSpecs, EnvOpenapiBase, EnvOpenapiAllowBreakingPreV1, EnvOpenapiAllowBreakingOnMajor,
		EnvOpenapiAllowBreakingOnPathVersion, EnvOpenapiIgnoreFile, EnvOpenapiLintRuleset,
		EnvOpenapiLintFailSeverity, envGitHubActions, envGitHubStepSummary,
	} {
		t.Setenv(name, "")
	}
}

// fakeOpenapiTools stands in for EnsureGoTool and the tool runner. It records
// every install and run and answers runs from handler.
type fakeOpenapiTools struct {
	installs []string
	calls    [][]string
	dirs     []string
	handler  func(bin string, args []string) (toolRun, error)
}

// ensure records the install and returns a fake absolute path.
func (f *fakeOpenapiTools) ensure(_ context.Context, spec GoTool) (string, error) {
	f.installs = append(f.installs, spec.Name)
	return "/fake/bin/" + spec.Binary, nil
}

// run records the run and delegates to handler.
func (f *fakeOpenapiTools) run(_ context.Context, dir, bin string, args []string) (toolRun, error) {
	f.calls = append(f.calls, append([]string{bin}, args...))
	f.dirs = append(f.dirs, dir)
	if f.handler == nil {
		return toolRun{stdout: []byte("[]")}, nil
	}
	return f.handler(bin, args)
}

// openapiTestHarness is a runner wired to fake tools, with its output captured.
type openapiTestHarness struct {
	runner  *openapiRunner
	tools   *fakeOpenapiTools
	out     *bytes.Buffer
	summary string
}

// newOpenapiTestHarness returns a runner with fake tools. When actions is true
// it behaves as in GitHub Actions and writes the job summary to h.summary.
func newOpenapiTestHarness(t *testing.T, actions bool, handler func(bin string, args []string) (toolRun, error)) *openapiTestHarness {
	t.Helper()
	env := map[string]string{}
	h := &openapiTestHarness{tools: &fakeOpenapiTools{handler: handler}}
	if actions {
		h.summary = filepath.Join(t.TempDir(), "summary.md")
		env[envGitHubActions] = trueValue
		env[envGitHubStepSummary] = h.summary
	}
	out, buf := testActionsOutput(env, nil)
	h.out = buf
	h.runner = &openapiRunner{ensureTool: h.tools.ensure, runTool: h.tools.run, out: out}
	return h
}

// summaryText returns the job summary written so far.
func (h *openapiTestHarness) summaryText(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(h.summary)
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	require.NoError(t, err)
	return string(data)
}

// testOpenapiSpec renders a minimal OpenAPI 3 document with one GET per path.
func testOpenapiSpec(version string, paths ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "openapi: 3.0.3\ninfo:\n  title: Test API\n  version: %q\npaths:\n", version)
	if len(paths) == 0 {
		b.WriteString("  {}\n")
	}
	for _, p := range paths {
		fmt.Fprintf(&b, "  %s:\n    get:\n      responses:\n        \"200\":\n          description: ok\n", p)
	}
	return b.String()
}

// discoverTestSpecs runs spec discovery with a runner whose notices are discarded.
func discoverTestSpecs(t *testing.T, root string, patterns []string) (map[string]openapiDocument, error) {
	t.Helper()
	return newOpenapiTestHarness(t, false, nil).runner.discoverSpecs(root, patterns, false)
}

// readOpenapiSample reads a real tool output sample from testdata/openapi. Call
// it before a test changes the working directory.
func readOpenapiSample(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "openapi", name)) //nolint:gosec // G304: fixed test fixture
	require.NoError(t, err)
	return data
}

func TestParseOpenapiDocument(t *testing.T) {
	tests := []struct {
		name        string
		input       string
		wantSpec    bool
		wantVersion string
		wantPaths   []string
		wantErr     bool
	}{
		{
			name:        "openapi 3 yaml",
			input:       testOpenapiSpec("1.2.0", "/v1/users", "/admin/v1/stats"),
			wantSpec:    true,
			wantVersion: "1.2.0",
			wantPaths:   []string{"/v1/users", "/admin/v1/stats"},
		},
		{
			name:        "swagger 2 yaml",
			input:       "swagger: \"2.0\"\ninfo:\n  title: t\n  version: v0.3.1\npaths:\n  /pets: {}\n",
			wantSpec:    true,
			wantVersion: "v0.3.1",
			wantPaths:   []string{"/pets"},
		},
		{
			name:        "tab indented json",
			input:       "{\n\t\"openapi\": \"3.1.0\",\n\t\"info\": {\n\t\t\"version\": \"0.3\"\n\t},\n\t\"paths\": {\"/v2/a\": {}}\n}\n",
			wantSpec:    true,
			wantVersion: "0.3",
			wantPaths:   []string{"/v2/a"},
		},
		{
			name:        "numeric version keeps its text",
			input:       "openapi: 3.0.3\ninfo:\n  version: 1.0\npaths: {}\n",
			wantSpec:    true,
			wantVersion: "1.0",
			wantPaths:   []string{},
		},
		{
			name:     "missing info",
			input:    "openapi: 3.0.3\npaths: {}\n",
			wantSpec: true,
		},
		{
			name:  "plain yaml config",
			input: "name: service\nreplicas: 3\n",
		},
		{
			name:  "nested openapi key only",
			input: "spec:\n  openapi: 3.0.3\n",
		},
		{
			name:  "top-level list",
			input: "- openapi\n- swagger\n",
		},
		{
			name: "empty file",
		},
		{
			name:    "invalid yaml",
			input:   "openapi: 3.0.3\ninfo: [\n",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc, isSpec, err := parseOpenapiDocument([]byte(tt.input))
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantSpec, isSpec)
			assert.Equal(t, tt.wantVersion, doc.version)
			if tt.wantPaths != nil {
				assert.Equal(t, tt.wantPaths, doc.paths)
			}
		})
	}
}

func TestDiscoverOpenapiSpecs(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"api/openapi.yaml":        testOpenapiSpec("1.0.0", "/v1/a"),
		"api/v2/openapi.json":     `{"openapi": "3.0.3", "info": {"version": "2.0.0"}, "paths": {}}`,
		"api/schemas/user.yaml":   "type: object\nproperties:\n  id:\n    type: string\n",
		"api/config.yml":          "name: service\n",
		"api/broken.yaml":         "openapi: 3.0.3\ninfo: [\n",
		"api/broken-other.yaml":   "name: [\n",
		"docs/openapi.yaml":       testOpenapiSpec("1.0.0"),
		"api/notes.txt":           "openapi: 3.0.3\n",
		"api/nested/deep/x.yml":   "swagger: \"2.0\"\n",
		"api/nested/deep/y.yamlx": "openapi: 3.0.3\n",
	}
	for name, content := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
	}

	patterns, err := ParseGlobList(DefaultOpenapiSpecs)
	require.NoError(t, err)
	specs, err := discoverTestSpecs(t, root, patterns)
	require.NoError(t, err)

	assert.Equal(t, []string{
		"api/broken.yaml", "api/nested/deep/x.yml", "api/openapi.yaml", "api/v2/openapi.json",
	}, slices.Sorted(maps.Keys(specs)))
	assert.Equal(t, "1.0.0", specs["api/openapi.yaml"].version)
	assert.Equal(t, "2.0.0", specs["api/v2/openapi.json"].version)
	assert.Empty(t, specs["api/broken.yaml"].version, "an unparseable spec is kept without details")

	t.Run("missing root", func(t *testing.T) {
		_, err := discoverTestSpecs(t, filepath.Join(root, "missing"), patterns)
		require.Error(t, err)
	})
}

func TestLoadOpenapiSpecSettings(t *testing.T) {
	t.Run("default globs", func(t *testing.T) {
		isolateOpenapiEnv(t)
		cfg, err := loadOpenapiSpecSettings(map[string]string{})
		require.NoError(t, err)
		assert.Equal(t, []string{"api/**/*.yaml", "api/**/*.yml", "api/**/*.json"}, cfg.patterns)
		assert.False(t, cfg.explicit)
		assert.Contains(t, cfg.source, EnvOpenapiSpecs)
	})

	t.Run("custom globs", func(t *testing.T) {
		isolateOpenapiEnv(t)
		t.Setenv(EnvOpenapiSpecs, "spec/openapi.yaml,\n services/*/api.json")
		cfg, err := loadOpenapiSpecSettings(map[string]string{})
		require.NoError(t, err)
		assert.Equal(t, []string{"spec/openapi.yaml", "services/*/api.json"}, cfg.patterns)
	})

	t.Run("invalid glob names the setting", func(t *testing.T) {
		isolateOpenapiEnv(t)
		t.Setenv(EnvOpenapiSpecs, "/etc/openapi.yaml")
		_, err := loadOpenapiSpecSettings(map[string]string{})
		require.ErrorIs(t, err, errOpenapiSetting)
		assert.Contains(t, err.Error(), EnvOpenapiSpecs)
	})

	t.Run("list without globs", func(t *testing.T) {
		isolateOpenapiEnv(t)
		t.Setenv(EnvOpenapiSpecs, " , ,")
		_, err := loadOpenapiSpecSettings(map[string]string{})
		require.ErrorIs(t, err, errOpenapiSetting)
	})

	t.Run("spec parameter overrides the setting", func(t *testing.T) {
		isolateOpenapiEnv(t)
		t.Setenv(EnvOpenapiSpecs, "other/*.yaml")
		cfg, err := loadOpenapiSpecSettings(map[string]string{openapiParamSpec: "api/openapi.yaml"})
		require.NoError(t, err)
		assert.Equal(t, []string{"api/openapi.yaml"}, cfg.patterns)
		assert.True(t, cfg.explicit)
	})

	t.Run("invalid spec parameter", func(t *testing.T) {
		isolateOpenapiEnv(t)
		_, err := loadOpenapiSpecSettings(map[string]string{openapiParamSpec: "../api.yaml"})
		require.ErrorIs(t, err, errOpenapiParam)
		_, err = loadOpenapiSpecSettings(map[string]string{openapiParamSpec: ""})
		require.ErrorIs(t, err, errOpenapiParam)
	})
}

func TestLoadOpenapiCompareSettings(t *testing.T) {
	tests := []struct {
		name     string
		env      string
		params   map[string]string
		wantMode string
		wantBase string
		wantErr  error
	}{
		{name: "default is pr-base", wantMode: OpenapiBasePRBase},
		{name: "last-tag", env: OpenapiBaseLastTag, wantMode: OpenapiBaseLastTag},
		{name: "unknown mode", env: "tags", wantErr: errOpenapiSetting},
		{name: "base parameter", params: map[string]string{openapiParamBase: "origin/main"}, wantMode: OpenapiBasePRBase, wantBase: "origin/main"},
		{name: "option-like base parameter", params: map[string]string{openapiParamBase: "--output=x"}, wantErr: errOpenapiParam},
		{name: "empty base parameter", params: map[string]string{openapiParamBase: ""}, wantErr: errOpenapiParam},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolateOpenapiEnv(t)
			t.Setenv(EnvOpenapiBase, tt.env)
			params := tt.params
			if params == nil {
				params = map[string]string{}
			}
			cfg, err := loadOpenapiCompareSettings(params)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantMode, cfg.baseMode)
			assert.Equal(t, tt.wantBase, cfg.baseParam)
		})
	}
}

func TestParseOpenapiParams(t *testing.T) {
	params, err := parseOpenapiParams(openapiCmdBreaking, []string{"base=main", "spec=api/a.yaml"}, openapiParamBase, openapiParamSpec)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"base": "main", "spec": "api/a.yaml"}, params)

	_, err = parseOpenapiParams(openapiCmdLint, []string{"base=main"}, openapiParamSpec)
	require.ErrorIs(t, err, errOpenapiParam)
	assert.Contains(t, err.Error(), `"base"`)

	_, err = parseOpenapiParams(openapiCmdLint, []string{"verbose"}, openapiParamSpec)
	require.ErrorIs(t, err, errOpenapiParam)
}

func TestDiscoverOpenapiSpecsRejectsUnsafePaths(t *testing.T) {
	patterns := []string{"api/*.yaml"}
	writeSpec := func(t *testing.T, root, name string) {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Join(root, "api"), 0o750))
		if err := os.WriteFile(filepath.Join(root, "api", name), []byte(testOpenapiSpec("1.0.0")), 0o600); err != nil {
			t.Skipf("this file system does not allow the name %q: %v", name, err)
		}
	}

	t.Run("control characters are skipped", func(t *testing.T) {
		root := t.TempDir()
		writeSpec(t, root, "openapi.yaml")
		writeSpec(t, root, "x\n::warning::y.yaml")
		specs, err := discoverTestSpecs(t, root, patterns)
		require.NoError(t, err)
		assert.Equal(t, []string{"api/openapi.yaml"}, slices.Sorted(maps.Keys(specs)))
	})

	t.Run("a colon is an error", func(t *testing.T) {
		root := t.TempDir()
		writeSpec(t, root, "main:openapi.yaml")
		_, err := discoverTestSpecs(t, root, patterns)
		require.ErrorIs(t, err, errOpenapiSpecPath)
		assert.Contains(t, err.Error(), "git revision")
	})

	t.Run("a colon on the base side is skipped with a warning", func(t *testing.T) {
		root := t.TempDir()
		writeSpec(t, root, "openapi.yaml")
		writeSpec(t, root, "main:openapi.yaml")
		h := newOpenapiTestHarness(t, false, nil)
		specs, err := h.runner.discoverSpecs(root, patterns, true)
		require.NoError(t, err)
		assert.Equal(t, []string{"api/openapi.yaml"}, slices.Sorted(maps.Keys(specs)))
		assert.Contains(t, h.out.String(), `warning: Skipping the base version of "api/main:openapi.yaml"`)
	})

	t.Run("symlinked specs are not read", func(t *testing.T) {
		root := t.TempDir()
		writeSpec(t, root, "openapi.yaml")
		outside := filepath.Join(t.TempDir(), "elsewhere.yaml")
		require.NoError(t, os.WriteFile(outside, []byte(testOpenapiSpec("9.9.9")), 0o600))
		if err := os.Symlink(outside, filepath.Join(root, "api", "linked.yaml")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		specs, err := discoverTestSpecs(t, root, patterns)
		require.NoError(t, err)
		assert.Equal(t, []string{"api/openapi.yaml"}, slices.Sorted(maps.Keys(specs)))
	})

	t.Run("a colon in a non-spec file is fine", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(root, "api"), 0o750))
		if err := os.WriteFile(filepath.Join(root, "api", "a:b.yaml"), []byte("name: x\n"), 0o600); err != nil {
			t.Skipf("this file system does not allow colons: %v", err)
		}
		specs, err := discoverTestSpecs(t, root, patterns)
		require.NoError(t, err)
		assert.Empty(t, specs)
	})
}

func TestOpenapiHandleMissingBase(t *testing.T) {
	prBase := openapiCompareSettings{baseMode: OpenapiBasePRBase}
	newHarness := func(t *testing.T, actions bool, event string) *openapiTestHarness {
		t.Helper()
		h := newOpenapiTestHarness(t, actions, nil)
		env := map[string]string{envGitHubEventName: event}
		if actions {
			env[envGitHubActions] = trueValue
			env[envGitHubStepSummary] = h.summary
		}
		h.runner.out.getenv = func(name string) string { return env[name] }
		return h
	}

	// A full (not shallow) clone.
	newGitTestRepo(t)

	for _, event := range []string{"pull_request", "merge_group"} {
		t.Run("fails for a "+event+" event in actions", func(t *testing.T) {
			h := newHarness(t, true, event)
			err := h.runner.handleMissingBase(t.Context(), openapiCmdBreaking, prBase, "no base")
			require.ErrorIs(t, err, errOpenapiNoBase)
			assert.Contains(t, err.Error(), "fetch-depth: 0")
			assert.Contains(t, err.Error(), EnvBaseRef)
		})
	}

	t.Run("fails for a pull_request_target event in actions", func(t *testing.T) {
		h := newHarness(t, true, "pull_request_target")
		err := h.runner.handleMissingBase(t.Context(), openapiCmdBreaking, prBase, "no base")
		require.ErrorIs(t, err, errOpenapiNoBase)
		assert.Contains(t, err.Error(), "run this check on pull_request events instead")
		assert.NotContains(t, err.Error(), "check out the pull request")
	})

	t.Run("warns for a push in actions", func(t *testing.T) {
		h := newHarness(t, true, "push")
		require.NoError(t, h.runner.handleMissingBase(t.Context(), openapiCmdBreaking, prBase, "no base found"))
		assert.Equal(t, "::warning::openapi:breaking skipped: no base found\n", h.out.String())
		assert.Equal(t, "## OpenAPI breaking changes\n\nSkipped: no base found.\n", h.summaryText(t))
	})

	t.Run("notice locally, even for a pull request event", func(t *testing.T) {
		h := newHarness(t, false, "pull_request")
		require.NoError(t, h.runner.handleMissingBase(t.Context(), openapiCmdChangelog, prBase, "no base found"))
		assert.Equal(t, "notice: openapi:changelog skipped: no base found\n", h.out.String())
	})

	t.Run("notice for a first release with last-tag", func(t *testing.T) {
		h := newHarness(t, true, "pull_request")
		require.NoError(t, h.runner.handleMissingBase(t.Context(), openapiCmdBreaking,
			openapiCompareSettings{baseMode: OpenapiBaseLastTag}, "no tag"))
		assert.Equal(t, "::notice::openapi:breaking skipped: no tag\n", h.out.String())
	})
}

func TestOpenapiHandleMissingBaseShallowClone(t *testing.T) {
	isolateOpenapiEnv(t)
	origin, _ := newGitTestRepo(t)
	runGit(t, origin, "tag", "v1.0.0")
	commitFiles(t, origin, "release", map[string]string{"a.txt": "a\n"})
	runGit(t, origin, "tag", "v1.1.0")
	shallow := filepath.Join(t.TempDir(), "shallow")
	runGit(t, origin, "clone", "-q", "--depth", "1", "file://"+filepath.ToSlash(origin), shallow)
	t.Chdir(shallow)
	lastTag := openapiCompareSettings{baseMode: OpenapiBaseLastTag}

	_, found, reason, err := resolveOpenapiBase(t.Context(), lastTag)
	require.NoError(t, err)
	require.False(t, found, "a depth-1 tag checkout has no earlier release in its history")

	t.Run("error in actions", func(t *testing.T) {
		h := newOpenapiTestHarness(t, true, nil)
		err := h.runner.handleMissingBase(t.Context(), openapiCmdBreaking, lastTag, reason)
		require.ErrorIs(t, err, errOpenapiNoBase)
		assert.Contains(t, err.Error(), "shallow checkout")
		assert.Contains(t, err.Error(), "fetch-depth: 0")
	})

	t.Run("warning locally", func(t *testing.T) {
		h := newOpenapiTestHarness(t, false, nil)
		require.NoError(t, h.runner.handleMissingBase(t.Context(), openapiCmdBreaking, lastTag, reason))
		assert.Contains(t, h.out.String(), "warning: openapi:breaking skipped: no earlier vX.Y.Z release tag")
		assert.Contains(t, h.out.String(), "this clone is shallow")
	})
}

func TestCheckRepoPathForTools(t *testing.T) {
	require.NoError(t, checkRepoPathForTools("/home/runner/work/repo", true))
	require.NoError(t, checkRepoPathForTools(`C:\work\repo`, true), "a drive letter is not a git revision")
	require.NoError(t, checkRepoPathForTools("/work/a:b", false), "vacuum does not read ref:path")

	err := checkRepoPathForTools("/work/a:b", true)
	require.ErrorIs(t, err, errOpenapiSpecPath)
	assert.Contains(t, err.Error(), "git revision")

	err = checkRepoPathForTools("/work/a;b", false)
	require.ErrorIs(t, err, errOpenapiSpecPath)
	assert.Contains(t, err.Error(), "cannot be passed to the tools")
}

func TestOpenapiToolEnv(t *testing.T) {
	env := []string{
		"PATH=/bin", "OASDIFF_CONFIG=/tmp/loose.yaml", "oasdiff_lang=ru", "VACUUM_RULESET=/tmp/none.yaml",
		"VACUUMED=keep", "MAGE_X_OPENAPI_SPECS=api/*.yaml", "NOEQUALS",
	}
	assert.Equal(t, []string{"PATH=/bin", "VACUUMED=keep", "MAGE_X_OPENAPI_SPECS=api/*.yaml", "NOEQUALS"}, openapiToolEnv(env))
}

func TestRunOpenapiToolStripsToolVariables(t *testing.T) {
	envBin, err := osexec.LookPath("env")
	if err != nil {
		t.Skip("no env command on this platform")
	}
	t.Setenv("OASDIFF_CONFIG", "/tmp/loose.yaml")
	t.Setenv("VACUUM_RULESET", "/tmp/none.yaml")
	t.Setenv("MAGEX_OPENAPI_PROBE", "kept")

	run, err := runOpenapiTool(t.Context(), t.TempDir(), envBin, nil)
	require.NoError(t, err)
	out := string(run.stdout)
	assert.Contains(t, out, "MAGEX_OPENAPI_PROBE=kept")
	assert.NotContains(t, out, "OASDIFF_CONFIG")
	assert.NotContains(t, out, "VACUUM_RULESET")

	_, err = runOpenapiTool(t.Context(), t.TempDir(), "/bin/../bin/env", nil)
	require.ErrorIs(t, err, exec.ErrCommandPathTraversal)
}

func TestRepoRelativePath(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "api", "schemas"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(root, "api", "schemas", "user.yaml"), []byte("x"), 0o600))

	tests := []struct {
		name   string
		path   string
		want   string
		wantOK bool
	}{
		{name: "relative", path: "api/openapi.yaml", want: "api/openapi.yaml", wantOK: true},
		{name: "absolute inside", path: filepath.Join(root, "api", "schemas", "user.yaml"), want: "api/schemas/user.yaml", wantOK: true},
		{name: "slash separated absolute", path: filepath.ToSlash(filepath.Join(root, "api", "x.yaml")), want: "api/x.yaml", wantOK: true},
		{name: "outside", path: filepath.Join(filepath.Dir(root), "elsewhere.yaml")},
		{name: "parent escape", path: "../elsewhere.yaml"},
		{name: "root itself", path: root},
		{name: "empty", path: " "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := repoRelativePath(root, tt.path)
			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.want, got)
		})
	}

	t.Run("through a symlinked root", func(t *testing.T) {
		link := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(root, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		got, ok := repoRelativePath(link, filepath.Join(root, "api", "schemas", "user.yaml"))
		assert.True(t, ok)
		assert.Equal(t, "api/schemas/user.yaml", got)
	})
}

func TestResolveRepoFile(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, ".spectral.yaml"), []byte("extends: []\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "rules.yaml"), []byte("rules: {}\n"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(root, "dir"), 0o750))
	outside := filepath.Join(t.TempDir(), "secret.txt")
	require.NoError(t, os.WriteFile(outside, []byte("token"), 0o600))
	h := newOpenapiTestHarness(t, false, nil)

	t.Run("explicit relative file", func(t *testing.T) {
		got, ok, err := h.runner.resolveRepoFile(root, EnvOpenapiLintRuleset, "rules.yaml")
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, repoFile{rel: "rules.yaml", abs: filepath.Join(root, "rules.yaml"), data: []byte("rules: {}\n")}, got)
	})

	t.Run("explicit absolute file inside the repository", func(t *testing.T) {
		got, ok, err := h.runner.resolveRepoFile(root, EnvOpenapiLintRuleset, filepath.Join(root, "rules.yaml"))
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, "rules.yaml", got.rel)
	})

	t.Run("explicit file outside the repository", func(t *testing.T) {
		for _, value := range []string{outside, "../" + filepath.Base(filepath.Dir(outside)) + "/secret.txt"} {
			_, _, err := h.runner.resolveRepoFile(root, EnvOpenapiLintRuleset, value)
			require.ErrorIs(t, err, errOpenapiSetting)
			assert.Contains(t, err.Error(), "inside the repository")
		}
	})

	t.Run("explicit missing file names the setting", func(t *testing.T) {
		_, _, err := h.runner.resolveRepoFile(root, EnvOpenapiIgnoreFile, "missing-ignore.txt")
		require.ErrorIs(t, err, errOpenapiSetting)
		assert.Contains(t, err.Error(), EnvOpenapiIgnoreFile)
		assert.Contains(t, err.Error(), "does not exist")
	})

	t.Run("explicit directory", func(t *testing.T) {
		_, _, err := h.runner.resolveRepoFile(root, EnvOpenapiIgnoreFile, "dir")
		require.ErrorIs(t, err, errOpenapiSetting)
		assert.Contains(t, err.Error(), "not a regular file")
	})

	t.Run("explicit symlink", func(t *testing.T) {
		if err := os.Symlink(outside, filepath.Join(root, "link.yaml")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		_, _, err := h.runner.resolveRepoFile(root, EnvOpenapiLintRuleset, "link.yaml")
		require.ErrorIs(t, err, errOpenapiSetting)
		assert.Contains(t, err.Error(), "symlink")
	})

	t.Run("first existing default", func(t *testing.T) {
		got, ok, err := h.runner.resolveRepoFile(root, EnvOpenapiLintRuleset, "", openapiRulesetDefaults()...)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, ".spectral.yaml", got.rel)

		require.NoError(t, os.WriteFile(filepath.Join(root, ".vacuum.yaml"), []byte("rules: {}\n"), 0o600))
		got, _, err = h.runner.resolveRepoFile(root, EnvOpenapiLintRuleset, "", openapiRulesetDefaults()...)
		require.NoError(t, err)
		assert.Equal(t, ".vacuum.yaml", got.rel, ".vacuum.yaml takes precedence over .spectral.yaml")
	})

	t.Run("symlinked default is skipped with a notice", func(t *testing.T) {
		linkRoot := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(linkRoot, DefaultOpenapiIgnoreFile)); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		fresh := newOpenapiTestHarness(t, false, nil)
		_, ok, err := fresh.runner.resolveRepoFile(linkRoot, EnvOpenapiIgnoreFile, "", DefaultOpenapiIgnoreFile)
		require.NoError(t, err)
		assert.False(t, ok)
		assert.Equal(t, "notice: Ignoring .oasdiff-ignore: it is a symlink or not a regular file\n", fresh.out.String())
	})

	t.Run("no default", func(t *testing.T) {
		_, ok, err := h.runner.resolveRepoFile(root, EnvOpenapiIgnoreFile, "", DefaultOpenapiIgnoreFile)
		require.NoError(t, err)
		assert.False(t, ok)
	})
}

func TestRunOpenapiTool(t *testing.T) {
	dir, _ := newGitTestRepo(t)

	t.Run("success", func(t *testing.T) {
		run, err := runOpenapiTool(t.Context(), dir, CmdGit, []string{"rev-parse", "--is-inside-work-tree"})
		require.NoError(t, err)
		assert.Equal(t, 0, run.exitCode)
		assert.Equal(t, "true\n", string(run.stdout))
	})

	t.Run("non-zero exit is not an error", func(t *testing.T) {
		run, err := runOpenapiTool(t.Context(), dir, CmdGit, []string{"rev-parse", "--verify", "no-such-ref"})
		require.NoError(t, err)
		assert.NotEqual(t, 0, run.exitCode)
		assert.NotEmpty(t, run.stderr)
	})

	t.Run("missing binary is an error", func(t *testing.T) {
		_, err := runOpenapiTool(t.Context(), dir, filepath.Join(dir, "no-such-tool"), nil)
		require.Error(t, err)
	})

	t.Run("rejected argument", func(t *testing.T) {
		_, err := runOpenapiTool(t.Context(), dir, CmdGit, []string{"status;rm"})
		require.Error(t, err)
	})
}

func TestResolveOpenapiBase(t *testing.T) {
	t.Run("base parameter uses the merge-base", func(t *testing.T) {
		dir, initial := newGitTestRepo(t)
		runGit(t, dir, "checkout", "-q", "-b", "feature")
		commitFiles(t, dir, "feature", map[string]string{"a.txt": "a\n"})

		base, ok, _, err := resolveOpenapiBase(t.Context(), openapiCompareSettings{baseParam: "master"})
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, initial, base.Commit)
		assert.Equal(t, baseRefFromParam, base.Source)
	})

	t.Run("unknown base parameter", func(t *testing.T) {
		newGitTestRepo(t)
		_, _, _, err := resolveOpenapiBase(t.Context(), openapiCompareSettings{baseParam: "no-such-branch"})
		require.ErrorIs(t, err, errOpenapiParam)
	})

	t.Run("last-tag", func(t *testing.T) {
		dir, initial := newGitTestRepo(t)
		runGit(t, dir, "tag", "v1.2.0")
		commitFiles(t, dir, "after tag", map[string]string{"a.txt": "a\n"})

		base, ok, _, err := resolveOpenapiBase(t.Context(), openapiCompareSettings{baseMode: OpenapiBaseLastTag})
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, initial, base.Commit)
		assert.Equal(t, "v1.2.0", base.Ref)
		assert.Equal(t, baseRefFromLastTag, base.Source)
	})

	t.Run("last-tag skips a tag on HEAD", func(t *testing.T) {
		dir, initial := newGitTestRepo(t)
		runGit(t, dir, "tag", "v1.0.0")
		commitFiles(t, dir, "release", map[string]string{"a.txt": "a\n"})
		runGit(t, dir, "tag", "v1.1.0")

		base, ok, _, err := resolveOpenapiBase(t.Context(), openapiCompareSettings{baseMode: OpenapiBaseLastTag})
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, initial, base.Commit, "a tag push compares with the previous release")
		assert.Equal(t, "v1.0.0", base.Ref)
	})

	t.Run("last-tag when HEAD is the first release", func(t *testing.T) {
		dir, _ := newGitTestRepo(t)
		runGit(t, dir, "tag", "v1.0.0")
		_, ok, reason, err := resolveOpenapiBase(t.Context(), openapiCompareSettings{baseMode: OpenapiBaseLastTag})
		require.NoError(t, err)
		assert.False(t, ok)
		assert.Contains(t, reason, "no earlier vX.Y.Z release tag")
	})

	t.Run("last-tag without tags", func(t *testing.T) {
		newGitTestRepo(t)
		_, ok, reason, err := resolveOpenapiBase(t.Context(), openapiCompareSettings{baseMode: OpenapiBaseLastTag})
		require.NoError(t, err)
		assert.False(t, ok)
		assert.Contains(t, reason, "no earlier vX.Y.Z release tag")
	})

	t.Run("pr-base from MAGE_X_BASE_REF", func(t *testing.T) {
		dir, initial := newGitTestRepo(t)
		commitFiles(t, dir, "second", map[string]string{"a.txt": "a\n"})
		t.Setenv(EnvBaseRef, initial)

		base, ok, _, err := resolveOpenapiBase(t.Context(), openapiCompareSettings{baseMode: OpenapiBasePRBase})
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, initial, base.Commit)
	})

	t.Run("pr-base without a base", func(t *testing.T) {
		newGitTestRepo(t)
		_, ok, reason, err := resolveOpenapiBase(t.Context(), openapiCompareSettings{baseMode: OpenapiBasePRBase})
		require.NoError(t, err)
		assert.False(t, ok)
		assert.Contains(t, reason, "no comparison base found")
	})
}

func TestOpenapiNamespaceMethods(t *testing.T) {
	isolateOpenapiEnv(t)
	dir, _ := newGitTestRepo(t)
	commitFiles(t, dir, "spec", map[string]string{"api/openapi.yaml": testOpenapiSpec("1.0.0", "/v1/a")})

	t.Run("breaking and changelog skip without a base", func(t *testing.T) {
		var errBreaking, errChangelog error
		out := captureActionsStdout(t, func() {
			errBreaking = Openapi{}.Breaking()
			errChangelog = Openapi{}.Changelog()
		})
		require.NoError(t, errBreaking)
		require.NoError(t, errChangelog)
		assert.Contains(t, out, "notice: openapi:breaking skipped: no comparison base found")
		assert.Contains(t, out, "notice: openapi:changelog skipped: no comparison base found")
	})

	t.Run("lint rejects an unknown parameter", func(t *testing.T) {
		require.ErrorIs(t, Openapi{}.Lint("base=main"), errOpenapiParam)
	})

	t.Run("errors are annotated in actions", func(t *testing.T) {
		t.Setenv(envGitHubActions, trueValue)
		var err error
		out := captureActionsStdout(t, func() { err = Openapi{}.Breaking("bse=main") })
		require.ErrorIs(t, err, errOpenapiParam)
		assert.Contains(t, out, "::error title=openapi%3Abreaking::invalid openapi parameter")
	})
}

func TestOpenapiAnnotateFailure(t *testing.T) {
	errGeneric := fmt.Errorf("%w: bad value", errOpenapiSetting)

	t.Run("actions annotates configuration errors", func(t *testing.T) {
		h := newOpenapiTestHarness(t, true, nil)
		err := h.runner.annotateFailure(openapiCmdLint, errGeneric)
		require.ErrorIs(t, err, errOpenapiSetting)
		assert.Equal(t, "::error title=openapi%3Alint::invalid openapi setting: bad value\n", h.out.String())
	})

	t.Run("actions does not repeat check findings", func(t *testing.T) {
		h := newOpenapiTestHarness(t, true, nil)
		err := h.runner.annotateFailure(openapiCmdBreaking, fmt.Errorf("%w: 2 changes", errOpenapiBreaking))
		require.ErrorIs(t, err, errOpenapiBreaking)
		assert.Empty(t, h.out.String())
	})

	t.Run("locally the error is only returned", func(t *testing.T) {
		h := newOpenapiTestHarness(t, false, nil)
		require.ErrorIs(t, h.runner.annotateFailure(openapiCmdLint, errGeneric), errOpenapiSetting)
		assert.Empty(t, h.out.String())
	})

	t.Run("success", func(t *testing.T) {
		h := newOpenapiTestHarness(t, true, nil)
		require.NoError(t, h.runner.annotateFailure(openapiCmdLint, nil))
	})
}
