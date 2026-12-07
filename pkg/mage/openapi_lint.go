package mage

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/mrz1836/mage-x/pkg/utils"
)

// vacuum result severities, as in its Spectral-compatible JSON output.
const (
	vacuumSeverityError = 0
	vacuumSeverityWarn  = 1
	vacuumSeverityInfo  = 2
	vacuumSeverityHint  = 3
)

// lintFailNone is the fail threshold of MAGE_X_OPENAPI_LINT_FAIL_SEVERITY=none:
// no finding fails the check.
const lintFailNone = -1

// vacuumExitFailed is vacuum's exit code when results meet its own fail
// severity or minimum score. magex disables both, but a vacuum config file
// could re-enable them; the JSON output is complete either way.
const vacuumExitFailed = 1

// vacuumResult is one entry of `vacuum lint --format json`.
type vacuumResult struct {
	Code     string      `json:"code"`
	Message  string      `json:"message"`
	Severity int         `json:"severity"`
	Range    vacuumRange `json:"range"`
	Source   string      `json:"source"`
}

// vacuumRange is where a result sits; lines and characters are 0-based.
type vacuumRange struct {
	Start vacuumPosition `json:"start"`
}

// vacuumPosition is a 0-based line and character.
type vacuumPosition struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

// openapiRulesetDefaults are the ruleset files openapi:lint looks for at the
// repository root, in order, when MAGE_X_OPENAPI_LINT_RULESET is empty.
func openapiRulesetDefaults() []string {
	return []string{".vacuum.yaml", ".vacuum.yml", ".spectral.yaml", ".spectral.yml", ".spectral.json"}
}

// parseLintFailSeverity validates MAGE_X_OPENAPI_LINT_FAIL_SEVERITY and returns
// the highest vacuum severity number that fails, or lintFailNone.
func parseLintFailSeverity(value string) (int, string, error) {
	name := strings.ToLower(strings.TrimSpace(value))
	switch name {
	case "":
		return vacuumSeverityError, DefaultOpenapiLintFailSeverity, nil
	case "error":
		return vacuumSeverityError, name, nil
	case "warn":
		return vacuumSeverityWarn, name, nil
	case "info":
		return vacuumSeverityInfo, name, nil
	case "hint":
		return vacuumSeverityHint, name, nil
	case "none":
		return lintFailNone, name, nil
	default:
		return 0, "", fmt.Errorf("%w: %s=%q must be one of error, warn, info, hint, or none",
			errOpenapiSetting, EnvOpenapiLintFailSeverity, value)
	}
}

// vacuumSeverityName names a vacuum severity. Unknown values are treated as
// errors, so a format change cannot silently pass the check.
func vacuumSeverityName(severity int) string {
	switch severity {
	case vacuumSeverityWarn:
		return "warn"
	case vacuumSeverityInfo:
		return "info"
	case vacuumSeverityHint:
		return "hint"
	default:
		return "error"
	}
}

// normalizedSeverity maps unknown severities to vacuumSeverityError.
func normalizedSeverity(severity int) int {
	if severity < vacuumSeverityError || severity > vacuumSeverityHint {
		return vacuumSeverityError
	}
	return severity
}

// lintFinding is one vacuum result with its resolved location.
type lintFinding struct {
	spec   string
	result vacuumResult
	file   string
	line   int
	col    int
	fails  bool
}

// annotation renders the finding. Findings that meet the fail severity are
// errors; the rest are warnings (error and warn results) or notices.
func (f lintFinding) annotation() (AnnotationLevel, Annotation) {
	level := AnnotationNotice
	switch {
	case f.fails:
		level = AnnotationError
	case normalizedSeverity(f.result.Severity) <= vacuumSeverityWarn:
		level = AnnotationWarning
	}
	msg := fmt.Sprintf("%s (%s)", f.result.Message, vacuumSeverityName(f.result.Severity))
	if f.file != f.spec {
		msg += " (spec " + f.spec + ")"
	}
	return level, Annotation{File: f.file, Line: f.line, Col: f.col, Title: f.result.Code, Message: msg}
}

// lintReport collects the results of openapi:lint.
type lintReport struct {
	ruleset  string
	failName string
	specs    []string
	counts   map[string][vacuumSeverityHint + 1]int
	findings []lintFinding
}

// lint implements Openapi.Lint.
func (r *openapiRunner) lint(ctx context.Context, args []string) error {
	params, err := parseOpenapiParams(openapiCmdLint, args, openapiParamSpec)
	if err != nil {
		return err
	}
	specCfg, err := loadOpenapiSpecSettings(params)
	if err != nil {
		return err
	}
	failThreshold, failName, err := parseLintFailSeverity(os.Getenv(EnvOpenapiLintFailSeverity))
	if err != nil {
		return err
	}
	root, err := gitRepoRoot(ctx)
	if err != nil {
		return err
	}
	if err = checkRepoPathForTools(root, false); err != nil {
		return err
	}
	ruleset, hasRuleset, err := r.resolveRepoFile(root, EnvOpenapiLintRuleset, os.Getenv(EnvOpenapiLintRuleset), openapiRulesetDefaults()...)
	if err != nil {
		return err
	}
	if hasRuleset {
		if rulesetErr := validateLintRuleset(ruleset); rulesetErr != nil {
			return rulesetErr
		}
	}
	specs, err := r.discoverSpecs(root, specCfg.patterns, false)
	if err != nil {
		return err
	}
	if len(specs) == 0 {
		return noOpenapiSpecsError(specCfg)
	}
	vacuum, err := r.ensureTool(ctx, VacuumTool())
	if err != nil {
		return err
	}
	// An empty --config stops vacuum from reading a vacuum.conf.yaml in its
	// working directory, which could switch the ruleset or other options
	// behind the settings magex reports.
	vacuumConfig, removeConfig, err := writeEmptyConfigFile("magex-vacuum-*.yaml")
	if err != nil {
		return err
	}
	defer removeConfig()

	report := lintReport{
		ruleset:  "vacuum recommended rules",
		failName: failName,
		specs:    slices.Sorted(maps.Keys(specs)),
		counts:   make(map[string][vacuumSeverityHint + 1]int, len(specs)),
	}
	rulesetPath := ""
	if hasRuleset {
		report.ruleset, rulesetPath = ruleset.rel, ruleset.abs
	}
	utils.Info("Linting %s with vacuum (%s, fail severity %s)", countNoun(len(specs), "OpenAPI spec", "OpenAPI specs"),
		report.ruleset, failName)

	for _, spec := range report.specs {
		results, err := r.vacuumLint(ctx, vacuum, root, spec, rulesetPath, vacuumConfig)
		if err != nil {
			return err
		}
		report.add(root, spec, results, failThreshold)
	}
	return r.reportLint(report)
}

// validateLintRuleset rejects a ruleset vacuum would accept but apply no rules
// from, such as an empty mapping: it must be a YAML or JSON mapping with a
// top-level extends or rules key.
func validateLintRuleset(ruleset repoFile) error {
	name := ruleset.rel
	var doc yaml.Node
	if err := yaml.Unmarshal(ruleset.data, &doc); err != nil {
		return fmt.Errorf("%w: ruleset %s does not parse: %w", errOpenapiSetting, name, err)
	}
	var extends, rules *yaml.Node
	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 && doc.Content[0].Kind == yaml.MappingNode {
		top := doc.Content[0]
		for i := 0; i+1 < len(top.Content); i += 2 {
			switch top.Content[i].Value {
			case "extends":
				extends = top.Content[i+1]
			case "rules":
				rules = top.Content[i+1]
			}
		}
	}
	if rulesetExtendsSomething(extends) || rulesetHasActiveRule(rules) {
		return nil
	}
	return fmt.Errorf("%w: ruleset %s enables no rules (it needs an extends that is not empty or entirely off, "+
		"or a rule that is not off), so vacuum would report nothing; fix it or point %s at another ruleset",
		errOpenapiSetting, name, EnvOpenapiLintRuleset)
}

// rulesetExtendsSomething reports whether an extends value names a ruleset
// that is not turned off: a non-empty string, or a list with a non-empty
// string entry or a [name] or [name, mode] entry whose mode is not "off".
func rulesetExtendsSomething(node *yaml.Node) bool {
	if node == nil {
		return false
	}
	if node.Kind == yaml.ScalarNode {
		return node.Tag != "!!null" && strings.TrimSpace(node.Value) != ""
	}
	if node.Kind != yaml.SequenceNode {
		return false
	}
	for _, entry := range node.Content {
		if entry.Kind == yaml.ScalarNode && strings.TrimSpace(entry.Value) != "" {
			return true
		}
		if entry.Kind != yaml.SequenceNode || len(entry.Content) == 0 || strings.TrimSpace(entry.Content[0].Value) == "" {
			continue
		}
		if len(entry.Content) < 2 || !strings.EqualFold(strings.TrimSpace(entry.Content[1].Value), "off") {
			return true
		}
	}
	return false
}

// rulesetHasActiveRule reports whether a rules mapping has a rule that is
// not turned off ("off", false, or empty).
func rulesetHasActiveRule(node *yaml.Node) bool {
	if node == nil || node.Kind != yaml.MappingNode {
		return false
	}
	for i := 1; i < len(node.Content); i += 2 {
		value := node.Content[i]
		if value.Kind == yaml.ScalarNode {
			switch strings.ToLower(strings.TrimSpace(value.Value)) {
			case "off", "false", "":
				continue
			}
		}
		return true
	}
	return false
}

// vacuumLint runs `vacuum lint` on one spec from root and returns its results.
// vacuum's own failure exit and update check are disabled; magex applies the
// fail severity itself. configFile is an empty vacuum configuration, so only
// the flags below and the resolved ruleset apply.
func (r *openapiRunner) vacuumLint(ctx context.Context, bin, root, spec, ruleset, configFile string) ([]vacuumResult, error) {
	args := []string{
		"lint", spec, "--format", "json", "--no-update-check",
		"--fail-severity", "none", "--min-score", "0", "--config", configFile,
	}
	if ruleset != "" {
		args = append(args, "--ruleset", ruleset)
	}
	run, err := r.runTool(ctx, root, bin, args)
	if err != nil {
		return nil, fmt.Errorf("vacuum lint %s: %w", spec, err)
	}
	if run.exitCode != 0 && run.exitCode != vacuumExitFailed {
		return nil, toolFailure("vacuum lint", spec, run)
	}
	var results []vacuumResult
	if err := json.Unmarshal(run.stdout, &results); err != nil {
		if run.exitCode != 0 {
			return nil, toolFailure("vacuum lint", spec, run)
		}
		return nil, fmt.Errorf("%w: vacuum lint %s: %w", errOpenapiToolOutput, spec, err)
	}
	return results, nil
}

// add records the results of one spec.
func (report *lintReport) add(root, spec string, results []vacuumResult, failThreshold int) {
	counts := report.counts[spec]
	for _, result := range results {
		severity := normalizedSeverity(result.Severity)
		counts[severity]++

		finding := lintFinding{
			spec:   spec,
			result: result,
			file:   spec,
			fails:  failThreshold != lintFailNone && severity <= failThreshold,
		}
		if rel, ok := repoRelativePath(root, result.Source); ok {
			finding.file = rel
			finding.line = result.Range.Start.Line + 1
			finding.col = result.Range.Start.Character + 1
		}
		report.findings = append(report.findings, finding)
	}
	report.counts[spec] = counts
}

// reportLint prints the findings, writes the job summary, and returns an error
// when a finding meets the fail severity.
func (r *openapiRunner) reportLint(report lintReport) error {
	type locationKey struct {
		file, code, message string
		line, col           int
	}
	seen := make(map[locationKey]bool, len(report.findings))
	var failing []lintFinding
	for _, finding := range report.findings {
		// Specs that share a $ref'd fragment report its findings once per spec.
		key := locationKey{finding.file, finding.result.Code, finding.result.Message, finding.line, finding.col}
		if seen[key] {
			continue
		}
		seen[key] = true
		if finding.fails {
			failing = append(failing, finding)
		}
		level, annotation := finding.annotation()
		if err := r.out.emitAnnotation(level, annotation); err != nil {
			return err
		}
	}

	if err := r.out.appendStepSummary(report.summaryMarkdown(failing)); err != nil {
		return err
	}
	if len(failing) > 0 {
		return fmt.Errorf("%w: %s at or above severity %q (MAGE_X_OPENAPI_LINT_FAIL_SEVERITY)",
			errOpenapiLintFindings, countNoun(len(failing), "finding", "findings"), report.failName)
	}
	utils.Success("OpenAPI lint passed for %s (%s below the fail severity)",
		countNoun(len(report.specs), "spec", "specs"), countNoun(len(seen), "finding", "findings"))
	return nil
}

// summaryMarkdown renders the job summary section for openapi:lint.
func (report lintReport) summaryMarkdown(failing []lintFinding) string {
	var b strings.Builder
	b.WriteString("## OpenAPI lint\n\n")
	fmt.Fprintf(&b, "Ruleset: %s. Fail severity: `%s`.\n\n", markdownCodeCell(report.ruleset), report.failName)
	b.WriteString("| Spec | Errors | Warnings | Info | Hints |\n")
	b.WriteString("| --- | ---: | ---: | ---: | ---: |\n")
	for _, spec := range report.specs {
		counts := report.counts[spec]
		fmt.Fprintf(&b, "| %s | %d | %d | %d | %d |\n", markdownCodeCell(spec),
			counts[vacuumSeverityError], counts[vacuumSeverityWarn], counts[vacuumSeverityInfo], counts[vacuumSeverityHint])
	}
	b.WriteString("\n")

	if len(failing) == 0 {
		fmt.Fprintf(&b, "**Result:** no findings at or above `%s`.\n", report.failName)
		return b.String()
	}
	fmt.Fprintf(&b, "**Result:** %s at or above `%s`.\n\n",
		countNoun(len(failing), "finding", "findings"), report.failName)
	b.WriteString("| File | Line | Severity | Rule | Message |\n")
	b.WriteString("| --- | ---: | --- | --- | --- |\n")
	for i, finding := range failing {
		if i == openapiSummaryRowLimit {
			fmt.Fprintf(&b, "\n%d more not shown; see the annotations.\n", len(failing)-openapiSummaryRowLimit)
			break
		}
		line := ""
		if finding.line > 0 {
			line = strconv.Itoa(finding.line)
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", markdownCodeCell(finding.file), line,
			vacuumSeverityName(finding.result.Severity), markdownCodeCell(finding.result.Code), markdownCell(finding.result.Message))
	}
	return b.String()
}
