package mage

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The vacuum sample in testdata/openapi is real `vacuum lint --format json`
// output (vacuum v0.43.0, recommended rules) for the HEAD spec of the oasdiff
// samples: one error (info-description) and ten warnings, one of them in the
// external api/schemas/user.yaml. vacuum reported absolute paths; the
// repository root was replaced with {{ROOT}}.

// vacuumSampleFor returns the vacuum sample with {{ROOT}} pointing at root.
func vacuumSampleFor(sample []byte, root string) []byte {
	return bytes.ReplaceAll(sample, []byte("{{ROOT}}"), []byte(filepath.ToSlash(root)))
}

// openapiLintFiles is a repository with one spec and its external schema.
func openapiLintFiles() map[string]string {
	return openapiBreakingHeadFiles("1.5.0")
}

func TestParseLintFailSeverity(t *testing.T) {
	tests := []struct {
		value    string
		want     int
		wantName string
		wantErr  bool
	}{
		{value: "", want: vacuumSeverityError, wantName: "error"},
		{value: "error", want: vacuumSeverityError, wantName: "error"},
		{value: " WARN ", want: vacuumSeverityWarn, wantName: "warn"},
		{value: "info", want: vacuumSeverityInfo, wantName: "info"},
		{value: "hint", want: vacuumSeverityHint, wantName: "hint"},
		{value: "none", want: lintFailNone, wantName: "none"},
		{value: "warning", wantErr: true},
		{value: "fatal", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			got, name, err := parseLintFailSeverity(tt.value)
			if tt.wantErr {
				require.ErrorIs(t, err, errOpenapiSetting)
				assert.Contains(t, err.Error(), EnvOpenapiLintFailSeverity)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantName, name)
		})
	}
}

func TestValidateLintRulesetAccepts(t *testing.T) {
	for _, content := range []string{
		"extends: spectral:oas\n",
		"extends: [spectral:oas]\n",
		"extends: [[vacuum:oas, recommended]]\n",
		"extends: [[vacuum:oas]]\n",
		"extends: [[vacuum:oas, off], [spectral:oas, all]]\n",
		"extends: [[vacuum:oas, off]]\nrules:\n  info-description: error\n",
		"rules:\n  my-rule:\n    given: $.info\n    then:\n      function: truthy\n",
		`{"rules": {"operation-tags": "warn"}}`,
	} {
		t.Run(content, func(t *testing.T) {
			require.NoError(t, validateLintRuleset(repoFile{rel: ".vacuum.yaml", data: []byte(content)}))
		})
	}
}

func TestVacuumSeverityName(t *testing.T) {
	assert.Equal(t, "error", vacuumSeverityName(vacuumSeverityError))
	assert.Equal(t, "warn", vacuumSeverityName(vacuumSeverityWarn))
	assert.Equal(t, "info", vacuumSeverityName(vacuumSeverityInfo))
	assert.Equal(t, "hint", vacuumSeverityName(vacuumSeverityHint))
	assert.Equal(t, "error", vacuumSeverityName(7), "unknown severities count as errors")
	assert.Equal(t, vacuumSeverityError, normalizedSeverity(-1))
}

func TestLintReportSeverityThreshold(t *testing.T) {
	root := t.TempDir()
	var results []vacuumResult
	require.NoError(t, json.Unmarshal(vacuumSampleFor(readOpenapiSample(t, "vacuum_lint.json"), root), &results))
	require.Len(t, results, 11)

	tests := []struct {
		name        string
		threshold   int
		wantFailing int
	}{
		{name: "error", threshold: vacuumSeverityError, wantFailing: 1},
		{name: "warn", threshold: vacuumSeverityWarn, wantFailing: 11},
		{name: "hint", threshold: vacuumSeverityHint, wantFailing: 11},
		{name: "none", threshold: lintFailNone, wantFailing: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := lintReport{counts: map[string][vacuumSeverityHint + 1]int{}}
			report.add(root, "api/openapi.yaml", results, tt.threshold)

			failing := 0
			for _, finding := range report.findings {
				if finding.fails {
					failing++
				}
			}
			assert.Equal(t, tt.wantFailing, failing)
			assert.Equal(t, [vacuumSeverityHint + 1]int{1, 10, 0, 0}, report.counts["api/openapi.yaml"])
		})
	}

	t.Run("locations", func(t *testing.T) {
		report := lintReport{counts: map[string][vacuumSeverityHint + 1]int{}}
		report.add(root, "api/openapi.yaml", results, vacuumSeverityError)

		level, a := report.findings[1].annotation()
		assert.Equal(t, AnnotationError, level)
		assert.Equal(t, Annotation{
			File: "api/openapi.yaml", Line: 2, Col: 1, Title: "info-description",
			Message: "`info` section must have a `description` (error)",
		}, a)

		level, a = report.findings[10].annotation()
		assert.Equal(t, AnnotationWarning, level)
		assert.Equal(t, "api/schemas/user.yaml", a.File)
		assert.Equal(t, 5, a.Line)
		assert.Equal(t, 3, a.Col)
		assert.True(t, strings.HasSuffix(a.Message, "(warn) (spec api/openapi.yaml)"), a.Message)
	})

	t.Run("info and hint results are notices", func(t *testing.T) {
		report := lintReport{counts: map[string][vacuumSeverityHint + 1]int{}}
		report.add(root, "api/openapi.yaml", []vacuumResult{{Code: "c", Message: "m", Severity: vacuumSeverityHint, Source: "elsewhere/../../x.yaml"}}, vacuumSeverityError)
		level, a := report.findings[0].annotation()
		assert.Equal(t, AnnotationNotice, level)
		assert.Equal(t, "api/openapi.yaml", a.File, "a source outside the repository falls back to the spec")
		assert.Zero(t, a.Line)
	})
}

func TestOpenapiLint(t *testing.T) {
	sample := readOpenapiSample(t, "vacuum_lint.json")
	vacuumHandler := func(root string) func(string, []string) (toolRun, error) {
		return func(string, []string) (toolRun, error) {
			return toolRun{stdout: vacuumSampleFor(sample, root)}, nil
		}
	}

	t.Run("fails at the default severity", func(t *testing.T) {
		dir, _ := newOpenapiTestRepo(t, openapiLintFiles(), nil)
		root := realPath(t, dir)
		h := newOpenapiTestHarness(t, true, vacuumHandler(root))

		err := h.runner.lint(t.Context(), nil)
		require.ErrorIs(t, err, errOpenapiLintFindings)
		assert.Contains(t, err.Error(), `1 finding at or above severity "error"`)

		out := h.out.String()
		assert.Equal(t, 1, strings.Count(out, "::error "))
		assert.Contains(t, out, "::error file=api/openapi.yaml,line=2,col=1,title=info-description::`info` section must have a `description` (error)\n")
		assert.Contains(t, out, "::warning file=api/schemas/user.yaml,line=5,col=3,title=oas3-missing-example::")

		summary := h.summaryText(t)
		assert.Contains(t, summary, "Ruleset: `vacuum recommended rules`. Fail severity: `error`.")
		assert.Contains(t, summary, "| `api/openapi.yaml` | 1 | 10 | 0 | 0 |")
		assert.Contains(t, summary, "| `api/openapi.yaml` | 2 | error | `info-description` | `info` section must have a `description` |")

		assert.Equal(t, []string{"vacuum"}, h.tools.installs)
		require.Len(t, h.tools.calls, 1)
		call := h.tools.calls[0]
		require.Len(t, call, 12)
		assert.Equal(t, []string{
			"/fake/bin/vacuum", "lint", "api/openapi.yaml", "--format", "json", "--no-update-check",
			"--fail-severity", "none", "--min-score", "0", "--config",
		}, call[:11])
		assert.True(t, strings.HasPrefix(filepath.Base(call[11]), "magex-vacuum-"), "an empty config hides vacuum.conf.yaml")
		assert.NoFileExists(t, call[11], "the empty config is removed")
		assert.Equal(t, root, realPath(t, h.tools.dirs[0]))
	})

	t.Run("invalid rulesets", func(t *testing.T) {
		for name, content := range map[string]string{
			"empty mapping":      "{}\n",
			"no rule keys":       "description: nothing\n",
			"top-level list":     "- rules\n",
			"does not parse":     "rules: [\n",
			"empty rules":        "rules: {}\n",
			"empty extends":      "extends: []\n",
			"null extends":       "extends:\n",
			"extends all off":    "extends: [[vacuum:oas, off], [spectral:owasp, off]]\n",
			"every rule off":     "rules:\n  info-description: off\n  operation-tags: false\n",
			"off extends, rules": "extends: [[spectral:oas, off]]\nrules: {}\n",
		} {
			t.Run(name, func(t *testing.T) {
				files := openapiLintFiles()
				files[".spectral.yaml"] = content
				newOpenapiTestRepo(t, files, nil)
				h := newOpenapiTestHarness(t, false, nil)

				err := h.runner.lint(t.Context(), nil)
				require.ErrorIs(t, err, errOpenapiSetting)
				assert.Contains(t, err.Error(), ".spectral.yaml")
				assert.Empty(t, h.tools.installs)
			})
		}
	})

	t.Run("json ruleset with rules", func(t *testing.T) {
		newOpenapiTestRepo(t, openapiLintFiles(), map[string]string{"rules/api.json": `{"rules": {"info-description": "error"}}`})
		t.Setenv(EnvOpenapiLintRuleset, "rules/api.json")
		h := newOpenapiTestHarness(t, false, nil)
		require.NoError(t, h.runner.lint(t.Context(), nil))
	})

	t.Run("fail severity none passes", func(t *testing.T) {
		dir, _ := newOpenapiTestRepo(t, openapiLintFiles(), nil)
		t.Setenv(EnvOpenapiLintFailSeverity, "none")
		h := newOpenapiTestHarness(t, false, vacuumHandler(realPath(t, dir)))

		require.NoError(t, h.runner.lint(t.Context(), nil))
		assert.NotContains(t, h.out.String(), ": error:")
	})

	t.Run("fail severity warn", func(t *testing.T) {
		dir, _ := newOpenapiTestRepo(t, openapiLintFiles(), nil)
		t.Setenv(EnvOpenapiLintFailSeverity, "warn")
		h := newOpenapiTestHarness(t, false, vacuumHandler(realPath(t, dir)))

		err := h.runner.lint(t.Context(), nil)
		require.ErrorIs(t, err, errOpenapiLintFindings)
		assert.Contains(t, err.Error(), `11 findings at or above severity "warn"`)
	})

	t.Run("repository ruleset", func(t *testing.T) {
		files := openapiLintFiles()
		files[".vacuum.yaml"] = "extends: [[vacuum:oas, recommended]]\n"
		dir, _ := newOpenapiTestRepo(t, files, nil)
		h := newOpenapiTestHarness(t, true, func(string, []string) (toolRun, error) { return toolRun{stdout: []byte("[]")}, nil })

		require.NoError(t, h.runner.lint(t.Context(), nil))
		require.Len(t, h.tools.calls, 1)
		assert.Equal(t, []string{"--ruleset", filepath.Join(realPath(t, dir), ".vacuum.yaml")}, h.tools.calls[0][len(h.tools.calls[0])-2:])
		assert.Contains(t, h.summaryText(t), "Ruleset: `.vacuum.yaml`.")
	})

	t.Run("missing ruleset setting", func(t *testing.T) {
		newOpenapiTestRepo(t, openapiLintFiles(), nil)
		t.Setenv(EnvOpenapiLintRuleset, "rules/missing.yaml")
		h := newOpenapiTestHarness(t, false, nil)

		err := h.runner.lint(t.Context(), nil)
		require.ErrorIs(t, err, errOpenapiSetting)
		assert.Contains(t, err.Error(), EnvOpenapiLintRuleset)
		assert.Empty(t, h.tools.installs)
	})

	t.Run("shared fragment findings are reported once", func(t *testing.T) {
		files := openapiLintFiles()
		files["api/second.yaml"] = files["api/openapi.yaml"]
		dir, _ := newOpenapiTestRepo(t, files, nil)
		root := realPath(t, dir)
		fragment := []byte(`[{"code":"oas3-missing-example","message":"missing example","severity":1,` +
			`"range":{"start":{"line":4,"character":2}},"source":"` + filepath.ToSlash(filepath.Join(root, "api", "schemas", "user.yaml")) + `"}]`)
		h := newOpenapiTestHarness(t, false, func(string, []string) (toolRun, error) { return toolRun{stdout: fragment}, nil })

		require.NoError(t, h.runner.lint(t.Context(), nil))
		assert.Len(t, h.tools.calls, 2)
		assert.Equal(t, 1, strings.Count(h.out.String(), "oas3-missing-example"))
	})

	t.Run("spec parameter", func(t *testing.T) {
		files := openapiLintFiles()
		files["api/second.yaml"] = files["api/openapi.yaml"]
		newOpenapiTestRepo(t, files, nil)
		h := newOpenapiTestHarness(t, false, nil)

		require.NoError(t, h.runner.lint(t.Context(), []string{"spec=api/second.yaml"}))
		require.Len(t, h.tools.calls, 1)
		assert.Equal(t, "api/second.yaml", h.tools.calls[0][2])
	})

	t.Run("no specs", func(t *testing.T) {
		newOpenapiTestRepo(t, map[string]string{"api/config.yaml": "a: 1\n"}, nil)
		h := newOpenapiTestHarness(t, false, nil)

		err := h.runner.lint(t.Context(), nil)
		require.ErrorIs(t, err, errOpenapiNoSpecs)
		assert.Contains(t, err.Error(), EnvOpenapiSpecs)
	})

	t.Run("vacuum cannot process the spec", func(t *testing.T) {
		newOpenapiTestRepo(t, openapiLintFiles(), nil)
		h := newOpenapiTestHarness(t, false, func(string, []string) (toolRun, error) {
			return toolRun{exitCode: 2, stderr: `Unable to process spec "api/openapi.yaml"`}, nil
		})

		err := h.runner.lint(t.Context(), nil)
		require.ErrorIs(t, err, errOpenapiToolFailed)
		assert.Contains(t, err.Error(), "vacuum lint api/openapi.yaml exited with code 2")
	})

	t.Run("vacuum exit 1 with results", func(t *testing.T) {
		dir, _ := newOpenapiTestRepo(t, openapiLintFiles(), nil)
		root := realPath(t, dir)
		h := newOpenapiTestHarness(t, false, func(string, []string) (toolRun, error) {
			return toolRun{exitCode: vacuumExitFailed, stdout: vacuumSampleFor(sample, root)}, nil
		})
		require.ErrorIs(t, h.runner.lint(t.Context(), nil), errOpenapiLintFindings)
	})

	t.Run("unexpected output", func(t *testing.T) {
		newOpenapiTestRepo(t, openapiLintFiles(), nil)
		h := newOpenapiTestHarness(t, false, func(string, []string) (toolRun, error) {
			return toolRun{stdout: []byte("banner")}, nil
		})
		require.ErrorIs(t, h.runner.lint(t.Context(), nil), errOpenapiToolOutput)

		h = newOpenapiTestHarness(t, false, func(string, []string) (toolRun, error) {
			return toolRun{stdout: []byte("banner"), exitCode: vacuumExitFailed}, nil
		})
		require.ErrorIs(t, h.runner.lint(t.Context(), nil), errOpenapiToolFailed)
	})

	t.Run("vacuum cannot start", func(t *testing.T) {
		newOpenapiTestRepo(t, openapiLintFiles(), nil)
		h := newOpenapiTestHarness(t, false, func(string, []string) (toolRun, error) { return toolRun{}, errFakeToolStart })
		require.ErrorIs(t, h.runner.lint(t.Context(), nil), errFakeToolStart)
	})

	t.Run("invalid settings and parameters", func(t *testing.T) {
		newOpenapiTestRepo(t, openapiLintFiles(), nil)
		h := newOpenapiTestHarness(t, false, nil)
		require.ErrorIs(t, h.runner.lint(t.Context(), []string{"base=main"}), errOpenapiParam)

		t.Setenv(EnvOpenapiLintFailSeverity, "critical")
		require.ErrorIs(t, h.runner.lint(t.Context(), nil), errOpenapiSetting)
	})
}

func TestLintSummaryMarkdownLimitsRows(t *testing.T) {
	report := lintReport{ruleset: "r.yaml", failName: "warn", specs: []string{"api/a.yaml"}, counts: map[string][vacuumSeverityHint + 1]int{}}
	failing := make([]lintFinding, openapiSummaryRowLimit+3)
	for i := range failing {
		failing[i] = lintFinding{spec: "api/a.yaml", file: "api/a.yaml", line: i + 1, result: vacuumResult{Code: "c", Message: "m|n", Severity: vacuumSeverityWarn}, fails: true}
	}

	md := report.summaryMarkdown(failing)
	assert.Contains(t, md, "**Result:** 53 findings at or above `warn`.")
	assert.Contains(t, md, "| `api/a.yaml` | 1 | warn | `c` | m\\|n |")
	assert.Contains(t, md, "| `api/a.yaml` | 50 | warn |")
	assert.NotContains(t, md, "| `api/a.yaml` | 51 | warn |")
	assert.Contains(t, md, "3 more not shown; see the annotations.")
	assert.True(t, slices.Contains(strings.Split(md, "\n"), "| `api/a.yaml` | 0 | 0 | 0 | 0 |"))
}
