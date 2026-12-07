package mage

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// oasdiffChangelogHandler answers `oasdiff changelog` runs: JSON runs with
// jsonOut and markdown runs with markdownOut.
func oasdiffChangelogHandler(jsonOut, markdownOut []byte) func(string, []string) (toolRun, error) {
	return func(_ string, args []string) (toolRun, error) {
		if slices.Contains(args, "markdown") {
			return toolRun{stdout: markdownOut}, nil
		}
		return toolRun{stdout: jsonOut}, nil
	}
}

func TestShiftMarkdownHeadings(t *testing.T) {
	t.Run("real oasdiff changelog", func(t *testing.T) {
		got := shiftMarkdownHeadings(string(readOpenapiSample(t, "oasdiff_changelog.md")), changelogHeadingShift)
		assert.True(t, strings.HasPrefix(got, "#### API Changelog 1.4.0 vs. 1.5.0\n\n##### API Changes\n\n###### GET /admin/v1/stats\n"), got)
		assert.Contains(t, got, "###### GET /v1/users/{id}\n")
		assert.Contains(t, got, "##### Info\n")
		assert.NotContains(t, got, "\n\n\n", "runs of blank lines are collapsed")
		assert.True(t, strings.HasSuffix(got, "`1.5.0`\n"))
	})

	t.Run("levels are capped and fences kept", func(t *testing.T) {
		input := "#### Deep\r\n\n```\n# not a heading\n\n\n```\n#no-space\n"
		got := shiftMarkdownHeadings(input, changelogHeadingShift)
		assert.Equal(t, "###### Deep\n\n```\n# not a heading\n\n\n```\n####no-space\n", got)
	})
}

func TestChangelogMarkdown(t *testing.T) {
	base := BaseRef{Commit: strings.Repeat("b", 40), Ref: "v1.4.0", Source: baseRefFromLastTag}

	md := changelogMarkdown(base, []string{"### `api/a.yaml`\n\nbody\n\n\n"}, []string{"api/b.yaml", "api/c.yaml"})
	assert.Equal(t, "## OpenAPI changelog\n\nChanges since base `bbbbbbbbbbbb (v1.4.0 via last-tag)`.\n\n"+
		"### `api/a.yaml`\n\nbody\n\nUnchanged: `api/b.yaml`, `api/c.yaml`.\n", md)

	assert.Contains(t, changelogMarkdown(base, nil, []string{"api/a.yaml"}), "No API changes.\n\nUnchanged: `api/a.yaml`.\n")
}

func TestTruncateChangelogSummary(t *testing.T) {
	small := "## OpenAPI changelog\n\nshort\n"
	got, truncated := truncateChangelogSummary(small)
	assert.False(t, truncated)
	assert.Equal(t, small, got)

	line := strings.Repeat("x", 99) + "\n"
	large := strings.Repeat(line, openapiSummaryByteLimit/len(line)+10)
	got, truncated = truncateChangelogSummary(large)
	assert.True(t, truncated)
	assert.LessOrEqual(t, len(got), openapiSummaryByteLimit)
	assert.True(t, strings.HasSuffix(got, "the full changelog is in the job log._\n"))
	body := strings.TrimSuffix(got[:strings.LastIndex(got, "\n_The changelog")], "\n")
	for _, l := range strings.Split(body, "\n") {
		assert.Len(t, l, 99, "the cut falls on a line boundary")
	}
}

func TestOpenapiChangelog(t *testing.T) {
	breaking := readOpenapiSample(t, "oasdiff_breaking.json")
	markdown := readOpenapiSample(t, "oasdiff_changelog.md")

	t.Run("stdout locally", func(t *testing.T) {
		_, base := newOpenapiTestRepo(t, openapiBreakingBaseFiles("1.4.0"), openapiBreakingHeadFiles("1.5.0"))
		h := newOpenapiTestHarness(t, false, oasdiffChangelogHandler(breaking, markdown))

		require.NoError(t, h.runner.changelog(t.Context(), []string{"base=" + base}), "breaking changes never fail the changelog")
		out := h.out.String()
		assert.Contains(t, out, "## OpenAPI changelog\n")
		assert.Contains(t, out, "### `api/openapi.yaml`\n\n#### API Changelog 1.4.0 vs. 1.5.0\n")

		require.Len(t, h.tools.calls, 2)
		assert.Equal(t, []string{"--format", "json", "--open=false", "--composed=false", "--config"}, h.tools.calls[0][4:9])
		assert.Equal(t, []string{"--format", "markdown", "--open=false", "--composed=false", "--config"}, h.tools.calls[1][4:9])
		assert.True(t, strings.HasPrefix(filepath.Base(h.tools.calls[0][9]), "magex-oasdiff-"))
		assert.Equal(t, "changelog", h.tools.calls[0][1])
		assert.Equal(t, "tree", filepath.Base(h.tools.dirs[0]), "the changelog also runs in the base worktree")
	})

	t.Run("job summary in actions", func(t *testing.T) {
		_, base := newOpenapiTestRepo(t, openapiBreakingBaseFiles("1.4.0"), openapiBreakingHeadFiles("1.5.0"))
		h := newOpenapiTestHarness(t, true, oasdiffChangelogHandler(breaking, markdown))

		require.NoError(t, h.runner.changelog(t.Context(), []string{"base=" + base}))
		assert.Empty(t, h.out.String(), "the changelog goes to the summary, not the log")
		assert.Contains(t, h.summaryText(t), "#### API Changelog 1.4.0 vs. 1.5.0")
	})

	t.Run("unchanged, new, and removed specs", func(t *testing.T) {
		_, base := newOpenapiTestRepo(t,
			map[string]string{
				"api/same.yaml": testOpenapiSpec("1.0.0", "/v1/a"),
				"api/gone.yaml": testOpenapiSpec("1.0.0", "/v1/g"),
			},
			map[string]string{
				"api/gone.yaml": "",
				"api/new.yaml":  testOpenapiSpec("1.0.0", "/v1/n"),
			})
		h := newOpenapiTestHarness(t, false, oasdiffChangelogHandler([]byte("[]"), nil))

		require.NoError(t, h.runner.changelog(t.Context(), []string{"base=" + base}))
		out := h.out.String()
		assert.Contains(t, out, "### `api/gone.yaml`\n\nRemoved since the base.\n")
		assert.Contains(t, out, "### `api/new.yaml`\n\nNew since the base; there is no earlier version to compare.\n")
		assert.Contains(t, out, "Unchanged: `api/same.yaml`.\n")
		assert.Len(t, h.tools.calls, 1, "an unchanged spec needs no markdown run")
	})

	t.Run("renamed spec", func(t *testing.T) {
		spec := testOpenapiSpec("1.0.0", "/v1/a")
		_, base := newOpenapiTestRepo(t,
			map[string]string{"api/old.yaml": spec},
			map[string]string{"api/old.yaml": "", "api/new.yaml": spec})
		h := newOpenapiTestHarness(t, false, oasdiffChangelogHandler([]byte("[]"), nil))

		require.NoError(t, h.runner.changelog(t.Context(), []string{"base=" + base}))
		assert.Contains(t, h.out.String(), "### `api/new.yaml`\n\nRenamed from `api/old.yaml`.\n\nNo API changes.\n")
		assert.NotContains(t, h.out.String(), "Removed since the base")
	})

	t.Run("large changelog is truncated in the summary and printed in full", func(t *testing.T) {
		_, base := newOpenapiTestRepo(t, openapiBreakingBaseFiles("1.4.0"), openapiBreakingHeadFiles("1.5.0"))
		huge := []byte("# API Changelog\n\n" + strings.Repeat("- :warning: a change that repeats\n", openapiSummaryByteLimit/30))
		h := newOpenapiTestHarness(t, true, oasdiffChangelogHandler(breaking, huge))

		require.NoError(t, h.runner.changelog(t.Context(), []string{"base=" + base}))
		summary := h.summaryText(t)
		assert.LessOrEqual(t, len(summary), openapiSummaryByteLimit)
		assert.Contains(t, summary, "the full changelog is in the job log")
		assert.Greater(t, h.out.Len(), openapiSummaryByteLimit, "the log gets the full changelog")
	})

	t.Run("skipped without changes", func(t *testing.T) {
		_, base := newOpenapiTestRepo(t, openapiBreakingBaseFiles("1.4.0"), nil)
		h := newOpenapiTestHarness(t, false, nil)

		require.NoError(t, h.runner.changelog(t.Context(), []string{"base=" + base}))
		assert.Contains(t, h.out.String(), "notice: openapi:changelog skipped:")
		assert.Empty(t, h.tools.installs)
	})

	t.Run("oasdiff fails", func(t *testing.T) {
		_, base := newOpenapiTestRepo(t, openapiBreakingBaseFiles("1.4.0"), openapiBreakingHeadFiles("1.5.0"))
		h := newOpenapiTestHarness(t, false, func(_ string, args []string) (toolRun, error) {
			if slices.Contains(args, "markdown") {
				return toolRun{exitCode: 101, stderr: "Error: boom"}, nil
			}
			return toolRun{stdout: breaking}, nil
		})
		err := h.runner.changelog(t.Context(), []string{"base=" + base})
		require.ErrorIs(t, err, errOpenapiToolFailed)
		assert.Contains(t, err.Error(), "boom")
	})

	t.Run("oasdiff cannot start", func(t *testing.T) {
		_, base := newOpenapiTestRepo(t, openapiBreakingBaseFiles("1.4.0"), openapiBreakingHeadFiles("1.5.0"))
		h := newOpenapiTestHarness(t, false, func(string, []string) (toolRun, error) {
			return toolRun{}, errFakeToolStart
		})
		require.ErrorIs(t, h.runner.changelog(t.Context(), []string{"base=" + base}), errFakeToolStart)
	})

	t.Run("invalid settings", func(t *testing.T) {
		newOpenapiTestRepo(t, openapiBreakingBaseFiles("1.4.0"), nil)
		t.Setenv(EnvOpenapiBase, "yesterday")
		h := newOpenapiTestHarness(t, false, nil)
		require.ErrorIs(t, h.runner.changelog(t.Context(), nil), errOpenapiSetting)
		require.ErrorIs(t, h.runner.changelog(t.Context(), []string{"level=INFO"}), errOpenapiParam)
	})
}
