package mage

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/mrz1836/mage-x/pkg/utils"
)

// changelogHeadingShift is how many levels oasdiff's markdown headings move
// down so they nest under the per-spec heading (### `api/openapi.yaml`).
const changelogHeadingShift = 3

// changelog implements Openapi.Changelog.
func (r *openapiRunner) changelog(ctx context.Context, args []string) error {
	params, err := parseOpenapiParams(openapiCmdChangelog, args, openapiParamBase, openapiParamSpec)
	if err != nil {
		return err
	}
	cfg, err := loadOpenapiCompareSettings(params)
	if err != nil {
		return err
	}
	root, err := gitRepoRoot(ctx)
	if err != nil {
		return err
	}
	if err = checkRepoPathForTools(root, true); err != nil {
		return err
	}
	cmp, skip, err := r.prepareComparison(ctx, openapiCmdChangelog, root, cfg)
	if err != nil || skip {
		return err
	}
	oasdiff, err := r.ensureTool(ctx, OasdiffTool())
	if err != nil {
		return err
	}
	emptyConfig, removeEmptyConfig, err := writeEmptyConfigFile("magex-oasdiff-*.yaml")
	if err != nil {
		return err
	}
	defer removeEmptyConfig()

	utils.Info("Building the OpenAPI changelog since %s", cmp.base)
	var sections, unchanged []string
	err = WithWorktree(ctx, cmp.base.Commit, func(baseDir string) error {
		baseSpecs, discoverErr := r.discoverSpecs(baseDir, cfg.specs.patterns, true)
		if discoverErr != nil {
			return discoverErr
		}
		pairs, pairErr := pairOpenapiSpecs(baseDir, root, baseSpecs, cmp.headSpecs)
		if pairErr != nil {
			return pairErr
		}
		if len(pairs) == 0 {
			return noOpenapiSpecsError(cfg.specs)
		}
		invoker, invokerErr := r.newOasdiffInvoker(oasdiff, baseDir, emptyConfig)
		if invokerErr != nil {
			return invokerErr
		}

		for _, pair := range pairs {
			switch {
			case pair.base != nil && pair.head != nil:
				section, changed, specErr := invoker.changelog(ctx, root, pair)
				if specErr != nil {
					return specErr
				}
				switch {
				case changed:
					sections = append(sections, section)
				case pair.renamed():
					sections = append(sections, section+"No API changes.\n")
				default:
					unchanged = append(unchanged, pair.spec)
				}
			case pair.head != nil:
				sections = append(sections, changelogSpecHeading(pair)+"New since the base; there is no earlier version to compare.\n")
			default:
				sections = append(sections, changelogSpecHeading(pair)+"Removed since the base.\n")
			}
		}
		return nil
	})
	if err != nil {
		return err
	}

	markdown := changelogMarkdown(cmp.base, sections, unchanged)
	if r.out.getenv(envGitHubStepSummary) == "" {
		if _, err := fmt.Fprint(r.out.out, markdown); err != nil {
			return fmt.Errorf("write OpenAPI changelog: %w", err)
		}
		return nil
	}

	summary, truncated := truncateChangelogSummary(markdown)
	if truncated {
		// The summary cannot hold it all, so the full changelog goes to the log.
		if _, err := fmt.Fprint(r.out.out, markdown); err != nil {
			return fmt.Errorf("write OpenAPI changelog: %w", err)
		}
	}
	if err := r.out.appendStepSummary(summary); err != nil {
		return err
	}
	utils.Success("Wrote the OpenAPI changelog to the job summary")
	return nil
}

// truncateChangelogSummary cuts markdown at a line boundary so the job
// summary section stays under openapiSummaryByteLimit, and says where the
// rest is.
func truncateChangelogSummary(markdown string) (string, bool) {
	if len(markdown) <= openapiSummaryByteLimit {
		return markdown, false
	}
	const note = "\n_The changelog is too large for the job summary and was truncated here; " +
		"the full changelog is in the job log._\n"
	cut := markdown[:openapiSummaryByteLimit-len(note)]
	if i := strings.LastIndexByte(cut, '\n'); i > 0 {
		cut = cut[:i+1]
	}
	return cut + note, true
}

// changelog returns the markdown changelog section for one spec pair, and
// whether oasdiff found any change. A JSON run decides that first, so
// unchanged specs are listed briefly instead of with an empty changelog.
// Like openapi:breaking, oasdiff runs with the base's configuration only.
func (o *oasdiffInvoker) changelog(ctx context.Context, root string, pair openapiSpecPair) (string, bool, error) {
	basePath := filepath.FromSlash(pair.baseSpec)
	headPath := filepath.Join(root, filepath.FromSlash(pair.spec))
	common := []string{"--open=false", "--composed=false"}

	run, err := o.run(ctx, pair.spec, append([]string{"changelog", basePath, headPath, "--format", "json"}, common...))
	if err != nil {
		return "", false, err
	}
	changes, err := parseOasdiffChanges(run, "changelog", pair.spec)
	if err != nil {
		return "", false, err
	}
	if len(changes) == 0 {
		return changelogSpecHeading(pair), false, nil
	}

	run, err = o.run(ctx, pair.spec, append([]string{"changelog", basePath, headPath, "--format", "markdown"}, common...))
	if err != nil {
		return "", false, err
	}
	if run.exitCode != 0 && run.exitCode != oasdiffExitFailOn {
		return "", false, toolFailure("oasdiff changelog", pair.spec, run)
	}
	body := shiftMarkdownHeadings(string(run.stdout), changelogHeadingShift)
	return changelogSpecHeading(pair) + body, true, nil
}

// changelogSpecHeading starts the section of one spec, noting a rename.
func changelogSpecHeading(pair openapiSpecPair) string {
	heading := "### `" + pair.spec + "`\n\n"
	if pair.renamed() {
		heading += "Renamed from `" + pair.baseSpec + "`.\n\n"
	}
	return heading
}

// changelogMarkdown assembles the changelog document.
func changelogMarkdown(base BaseRef, sections, unchanged []string) string {
	var b strings.Builder
	b.WriteString("## OpenAPI changelog\n\n")
	fmt.Fprintf(&b, "Changes since base `%s`.\n\n", base)
	for _, section := range sections {
		b.WriteString(strings.TrimRight(section, "\n") + "\n\n")
	}
	if len(sections) == 0 {
		b.WriteString("No API changes.\n\n")
	}
	if len(unchanged) > 0 {
		b.WriteString("Unchanged: ")
		for i, spec := range unchanged {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString("`" + spec + "`")
		}
		b.WriteString(".\n")
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

// shiftMarkdownHeadings moves every ATX heading outside code fences down by
// levels (capped at level 6) and collapses runs of blank lines.
func shiftMarkdownHeadings(markdown string, levels int) string {
	lines := strings.Split(strings.ReplaceAll(markdown, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	inFence, blank := false, false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
		}
		if !inFence && strings.HasPrefix(line, "#") {
			level := len(line) - len(strings.TrimLeft(line, "#"))
			newLevel := min(level+levels, 6)
			line = strings.Repeat("#", newLevel) + line[level:]
		}
		if trimmed == "" && !inFence {
			if blank {
				continue
			}
			blank = true
		} else {
			blank = false
		}
		out = append(out, line)
	}
	return strings.Trim(strings.Join(out, "\n"), "\n") + "\n"
}
