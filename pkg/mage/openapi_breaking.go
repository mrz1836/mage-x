package mage

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/mrz1836/mage-x/pkg/utils"
)

// oasdiff change levels in its JSON output.
const (
	oasdiffLevelWarn = 2
	oasdiffLevelErr  = 3
)

// oasdiffExitFailOn is the exit code oasdiff uses when a --fail-on threshold
// matched. magex never passes --fail-on, but a repository's .oasdiff config
// file can set it; the output is still complete, so the code is accepted.
const oasdiffExitFailOn = 1

// openapiSpecRemovedID is the change id reported for a spec that exists at
// the base but not at HEAD.
const openapiSpecRemovedID = "api-spec-removed"

// toolOutputSnippetLimit caps how much tool output an error message quotes.
const toolOutputSnippetLimit = 2000

var (
	// openapiVersionPattern matches a lenient info.version: an optional "v", a
	// major number, optional minor and patch numbers, and an optional
	// prerelease or build suffix ("0.3", "v0.3.1", "0.3.1-beta", "2.0.0+1").
	openapiVersionPattern = regexp.MustCompile(`^[vV]?(\d+)(?:\.\d+){0,2}(?:[-+].*)?$`)

	// openapiPathVersionPattern matches a path segment that is a version: "v1", "v10".
	openapiPathVersionPattern = regexp.MustCompile(`^v(\d+)$`)
)

// oasdiffChange is one entry of `oasdiff breaking|changelog --format json`.
// The fields follow the schema `oasdiff schema` prints.
type oasdiffChange struct {
	ID             string         `json:"id"`
	Text           string         `json:"text"`
	Comment        string         `json:"comment,omitempty"`
	Level          int            `json:"level"`
	Operation      string         `json:"operation,omitempty"`
	OperationID    string         `json:"operationId,omitempty"`
	Path           string         `json:"path,omitempty"`
	Section        string         `json:"section,omitempty"`
	BaseSource     *oasdiffSource `json:"baseSource,omitempty"`
	RevisionSource *oasdiffSource `json:"revisionSource,omitempty"`
	Fingerprint    string         `json:"fingerprint,omitempty"`
}

// oasdiffSource is where a change sits in the base or revision spec. File is
// the path as oasdiff opened it; line and column are 1-based.
type oasdiffSource struct {
	File   string `json:"file"`
	Line   int    `json:"line,omitempty"`
	Column int    `json:"column,omitempty"`
}

// openapiAllowRules are the enabled allow rules.
type openapiAllowRules struct {
	preV1       bool
	majorBump   bool
	pathVersion bool
}

// openapiBreakingSettings are the settings of openapi:breaking.
type openapiBreakingSettings struct {
	compare openapiCompareSettings
	allow   openapiAllowRules
}

// loadOpenapiBreakingSettings reads and validates the openapi:breaking settings.
func loadOpenapiBreakingSettings(params map[string]string) (openapiBreakingSettings, error) {
	compare, err := loadOpenapiCompareSettings(params)
	if err != nil {
		return openapiBreakingSettings{}, err
	}
	preV1, err := EnvBool(EnvOpenapiAllowBreakingPreV1, true)
	if err != nil {
		return openapiBreakingSettings{}, err
	}
	majorBump, err := EnvBool(EnvOpenapiAllowBreakingOnMajor, true)
	if err != nil {
		return openapiBreakingSettings{}, err
	}
	pathVersion, err := EnvBool(EnvOpenapiAllowBreakingOnPathVersion, true)
	if err != nil {
		return openapiBreakingSettings{}, err
	}
	return openapiBreakingSettings{
		compare: compare,
		allow:   openapiAllowRules{preV1: preV1, majorBump: majorBump, pathVersion: pathVersion},
	}, nil
}

// breakingFinding is one change reported by openapi:breaking.
type breakingFinding struct {
	// spec is the HEAD (or, for a removed spec, base) spec path.
	spec   string
	change oasdiffChange

	// allowedBy lists every enabled rule that allows the change; empty means
	// the change is not allowed.
	allowedBy []string
}

// warningLevel reports whether oasdiff rated the change a warning (possibly
// breaking) rather than an error. Warnings never fail the check.
func (f breakingFinding) warningLevel() bool {
	return f.change.Level < oasdiffLevelErr
}

// blocking reports whether the change fails the check.
func (f breakingFinding) blocking() bool {
	return !f.warningLevel() && len(f.allowedBy) == 0
}

// operation renders "GET /v1/users", or "" when the change has neither.
func (f breakingFinding) operation() string {
	return strings.TrimSpace(f.change.Operation + " " + f.change.Path)
}

// annotation renders the finding. It points at the revision source oasdiff
// reports (which may be an external $ref file) when that lies in the
// repository, and at the spec otherwise.
func (f breakingFinding) annotation(root string) Annotation {
	a := Annotation{File: f.spec, Title: f.change.ID}
	if src := f.change.RevisionSource; src != nil {
		if rel, ok := repoRelativePath(root, src.File); ok {
			a.File, a.Line, a.Col = rel, src.Line, src.Column
		}
	}

	var msg strings.Builder
	if op := f.operation(); op != "" {
		msg.WriteString(op + ": ")
	}
	msg.WriteString(f.change.Text)
	if a.File != f.spec {
		msg.WriteString(" (spec " + f.spec + ")")
	}
	switch {
	case len(f.allowedBy) > 0:
		msg.WriteString(" [allowed by " + strings.Join(f.allowedBy, "; ") + "]")
	case f.warningLevel():
		msg.WriteString(" [oasdiff warning: may break clients; does not fail the check]")
	}
	a.Message = msg.String()
	return a
}

// breakingReport collects the results of openapi:breaking.
type breakingReport struct {
	base     BaseRef
	specs    int
	findings []breakingFinding

	// notes are spec-level remarks, such as a new spec or an info.version that
	// does not parse.
	notes []string
}

// breaking implements Openapi.Breaking.
func (r *openapiRunner) breaking(ctx context.Context, args []string) error {
	params, err := parseOpenapiParams(openapiCmdBreaking, args, openapiParamBase, openapiParamSpec)
	if err != nil {
		return err
	}
	cfg, err := loadOpenapiBreakingSettings(params)
	if err != nil {
		return err
	}
	root, err := gitRepoRoot(ctx)
	if err != nil {
		return err
	}
	ignoreFile, err := resolveRepoFile(root, EnvOpenapiIgnoreFile, os.Getenv(EnvOpenapiIgnoreFile), DefaultOpenapiIgnoreFile)
	if err != nil {
		return err
	}

	cmp, skip, err := r.prepareComparison(ctx, openapiCmdBreaking, root, cfg.compare)
	if err != nil || skip {
		return err
	}
	oasdiff, err := r.ensureTool(ctx, OasdiffTool())
	if err != nil {
		return err
	}

	utils.Info("Checking OpenAPI specs for breaking changes since %s", cmp.base)
	report := breakingReport{base: cmp.base}
	err = WithWorktree(ctx, cmp.base.Commit, func(baseDir string) error {
		baseSpecs, discoverErr := discoverOpenapiSpecs(baseDir, cfg.compare.specs.patterns)
		if discoverErr != nil {
			return discoverErr
		}
		specs := sortedSpecUnion(baseSpecs, cmp.headSpecs)
		if len(specs) == 0 {
			return noOpenapiSpecsError(cfg.compare.specs)
		}
		report.specs = len(specs)

		checker := breakingChecker{
			runner: r, oasdiff: oasdiff, root: root, baseDir: baseDir,
			allow: cfg.allow, ignoreFile: ignoreFile, ignoreLabel: ignoreFileLabel(root, ignoreFile),
		}
		for _, spec := range specs {
			baseDoc, inBase := baseSpecs[spec]
			headDoc, inHead := cmp.headSpecs[spec]
			if checkErr := checker.check(ctx, &report, spec, optionalDoc(baseDoc, inBase), optionalDoc(headDoc, inHead)); checkErr != nil {
				return checkErr
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return r.reportBreaking(root, report)
}

// optionalDoc returns &doc when ok, else nil.
func optionalDoc(doc openapiDocument, ok bool) *openapiDocument {
	if !ok {
		return nil
	}
	return &doc
}

// ignoreFileLabel names the ignore file in allow reasons, relative to the
// repository root when it lies inside it.
func ignoreFileLabel(root, ignoreFile string) string {
	if ignoreFile == "" {
		return ""
	}
	name, ok := repoRelativePath(root, ignoreFile)
	if !ok {
		name = ignoreFile
	}
	return "ignore file " + name
}

// breakingChecker compares one spec at a time.
type breakingChecker struct {
	runner      *openapiRunner
	oasdiff     string
	root        string
	baseDir     string
	allow       openapiAllowRules
	ignoreFile  string
	ignoreLabel string
}

// check compares spec between the base and HEAD and adds the results to report.
func (c breakingChecker) check(ctx context.Context, report *breakingReport, spec string, base, head *openapiDocument) error {
	switch {
	case base == nil && head != nil:
		report.notes = append(report.notes, spec+" is new since the base; there is nothing to compare it with")
		return nil
	case base != nil && head == nil:
		findings, notes := evaluateRemovedSpec(spec, *base, c.allow)
		report.findings = append(report.findings, findings...)
		report.notes = append(report.notes, notes...)
		return nil
	case base == nil:
		return nil
	}

	basePath := filepath.Join(c.baseDir, filepath.FromSlash(spec))
	changes, err := c.runner.oasdiffBreaking(ctx, c.oasdiff, c.root, basePath, spec, "")
	if err != nil {
		return err
	}
	ignored := make([]bool, len(changes))
	if c.ignoreFile != "" && len(changes) > 0 {
		kept, ignoreErr := c.runner.oasdiffBreaking(ctx, c.oasdiff, c.root, basePath, spec, c.ignoreFile)
		if ignoreErr != nil {
			return ignoreErr
		}
		ignored = markIgnoredChanges(changes, kept)
	}

	findings, notes := evaluateBreakingChanges(spec, *base, head, changes, ignored, c.allow, c.ignoreLabel)
	report.findings = append(report.findings, findings...)
	report.notes = append(report.notes, notes...)
	return nil
}

// oasdiffBreaking runs `oasdiff breaking` from root and returns its changes.
//
// The repository's .oasdiff config file, if any, applies (severity levels,
// deprecation days, path filters); the flags below override the settings magex
// depends on. ignoreFile is passed for both errors and warnings; an empty
// value disables any ignore file the config names.
func (r *openapiRunner) oasdiffBreaking(ctx context.Context, bin, root, basePath, headPath, ignoreFile string) ([]oasdiffChange, error) {
	args := []string{
		"breaking", basePath, filepath.FromSlash(headPath),
		"--format", "json", "--open=false", "--composed=false",
		"--err-ignore=" + ignoreFile, "--warn-ignore=" + ignoreFile,
	}
	run, err := r.runTool(ctx, root, bin, args)
	if err != nil {
		return nil, fmt.Errorf("oasdiff breaking %s: %w", headPath, err)
	}
	return parseOasdiffChanges(run, "breaking", headPath)
}

// parseOasdiffChanges decodes oasdiff JSON output, accepting exit code 0 and
// the --fail-on code.
func parseOasdiffChanges(run toolRun, command, spec string) ([]oasdiffChange, error) {
	if run.exitCode != 0 && run.exitCode != oasdiffExitFailOn {
		return nil, toolFailure("oasdiff "+command, spec, run)
	}
	var changes []oasdiffChange
	if err := json.Unmarshal(run.stdout, &changes); err != nil {
		if run.exitCode != 0 {
			return nil, toolFailure("oasdiff "+command, spec, run)
		}
		return nil, fmt.Errorf("%w: oasdiff %s %s: %w", errOpenapiToolOutput, command, spec, err)
	}
	return changes, nil
}

// toolFailure describes a tool run that exited with an unexpected code.
func toolFailure(tool, target string, run toolRun) error {
	detail := run.stderr
	if detail == "" {
		detail = strings.TrimSpace(string(run.stdout))
	}
	if len(detail) > toolOutputSnippetLimit {
		detail = detail[:toolOutputSnippetLimit] + "..."
	}
	if detail == "" {
		detail = "no output"
	}
	return fmt.Errorf("%w: %s %s exited with code %d: %s", errOpenapiToolFailed, tool, target, run.exitCode, detail)
}

// markIgnoredChanges reports, for each entry of all, whether it is missing
// from kept, the output of the same comparison with the ignore file applied.
// Entries are matched as a multiset on their identifying fields, so
// duplicates are handled.
func markIgnoredChanges(all, kept []oasdiffChange) []bool {
	remaining := make(map[string]int, len(kept))
	for _, change := range kept {
		remaining[oasdiffChangeKey(change)]++
	}
	ignored := make([]bool, len(all))
	for i, change := range all {
		key := oasdiffChangeKey(change)
		if remaining[key] > 0 {
			remaining[key]--
			continue
		}
		ignored[i] = true
	}
	return ignored
}

// oasdiffChangeKey identifies a change across two oasdiff runs.
func oasdiffChangeKey(c oasdiffChange) string {
	return strings.Join([]string{c.Fingerprint, c.ID, strconv.Itoa(c.Level), c.Operation, c.Path, c.Text}, "\x00")
}

// allowContext holds what the allow rules need to judge the changes of one spec.
type allowContext struct {
	// preV1 and majorBump are the reasons the version rules give, or "" when
	// the rule is disabled or does not apply.
	preV1     string
	majorBump string

	// pathVersion enables the path version rule; the maps hold the highest
	// version of each path family at the base and at HEAD.
	pathVersion  bool
	baseFamilies map[string]int
	headFamilies map[string]int

	// ignoreLabel names the ignore file in reasons.
	ignoreLabel string
}

// newAllowContext evaluates the version rules for a spec. head is nil for a
// removed spec. The notes explain enabled rules that cannot apply because a
// version does not parse.
func newAllowContext(spec string, base openapiDocument, head *openapiDocument, rules openapiAllowRules) (allowContext, []string) {
	var (
		allow = allowContext{pathVersion: rules.pathVersion && head != nil}
		notes []string
	)
	baseMajor, baseOK := parseOpenapiMajor(base.version)

	if rules.preV1 {
		switch {
		case !baseOK:
			notes = append(notes, fmt.Sprintf("%s: the pre-v1 rule does not apply because %s",
				spec, describeVersion("base", base.version)))
		case baseMajor == 0:
			allow.preV1 = fmt.Sprintf("pre-v1 (base info.version %s)", base.version)
		}
	}

	if rules.majorBump && head != nil {
		headMajor, headOK := parseOpenapiMajor(head.version)
		switch {
		case !baseOK:
			notes = append(notes, fmt.Sprintf("%s: the major version rule does not apply because %s",
				spec, describeVersion("base", base.version)))
		case !headOK:
			notes = append(notes, fmt.Sprintf("%s: the major version rule does not apply because %s",
				spec, describeVersion("HEAD", head.version)))
		case headMajor > baseMajor:
			allow.majorBump = fmt.Sprintf("major version bump (%s -> %s)", base.version, head.version)
		}
	}

	if allow.pathVersion {
		allow.baseFamilies = openapiPathFamilies(base.paths)
		allow.headFamilies = openapiPathFamilies(head.paths)
	}
	return allow, notes
}

// describeVersion explains why a version cannot be used by a version rule.
func describeVersion(side, version string) string {
	if version == "" {
		return "the " + side + " spec has no info.version"
	}
	return fmt.Sprintf("the %s info.version %q is not a version number", side, version)
}

// reasons lists the rules that allow change.
func (a allowContext) reasons(change oasdiffChange, ignored bool) []string {
	var reasons []string
	if ignored {
		reasons = append(reasons, a.ignoreLabel)
	}
	if change.Level < oasdiffLevelErr {
		return reasons
	}
	if a.preV1 != "" {
		reasons = append(reasons, a.preV1)
	}
	if a.majorBump != "" {
		reasons = append(reasons, a.majorBump)
	}
	if reason := a.pathVersionReason(change.Path); reason != "" {
		reasons = append(reasons, reason)
	}
	return reasons
}

// pathVersionReason returns the path version rule's reason for a change on
// apiPath, or "" when the rule is disabled, the path is unversioned, or its
// family did not gain a higher version.
func (a allowContext) pathVersionReason(apiPath string) string {
	if !a.pathVersion {
		return ""
	}
	family, _, ok := openapiPathVersion(apiPath)
	if !ok {
		return ""
	}
	baseMax, inBase := a.baseFamilies[family]
	headMax, inHead := a.headFamilies[family]
	if !inBase || !inHead || headMax <= baseMax {
		return ""
	}
	return fmt.Sprintf("path version bump (%sv%d -> %sv%d)", family, baseMax, family, headMax)
}

// evaluateBreakingChanges applies the allow rules to the changes oasdiff
// reported for spec. ignored marks the changes the ignore file covers.
//
// The notes about versions that do not parse are returned only when the spec
// has an error-level change, where they matter.
func evaluateBreakingChanges(
	spec string,
	base openapiDocument,
	head *openapiDocument,
	changes []oasdiffChange,
	ignored []bool,
	rules openapiAllowRules,
	ignoreLabel string,
) ([]breakingFinding, []string) {
	allow, notes := newAllowContext(spec, base, head, rules)
	allow.ignoreLabel = ignoreLabel

	findings := make([]breakingFinding, 0, len(changes))
	hasError := false
	for i, change := range changes {
		findings = append(findings, breakingFinding{
			spec:      spec,
			change:    change,
			allowedBy: allow.reasons(change, i < len(ignored) && ignored[i]),
		})
		if change.Level >= oasdiffLevelErr {
			hasError = true
		}
	}
	if !hasError {
		notes = nil
	}
	return findings, notes
}

// evaluateRemovedSpec reports a spec that exists at the base but not at HEAD.
// Only the pre-v1 rule can allow it: the other rules need a HEAD spec.
func evaluateRemovedSpec(spec string, base openapiDocument, rules openapiAllowRules) ([]breakingFinding, []string) {
	change := oasdiffChange{
		ID:    openapiSpecRemovedID,
		Text:  "the OpenAPI spec was removed (or no longer has a top-level openapi or swagger key)",
		Level: oasdiffLevelErr,
	}
	return evaluateBreakingChanges(spec, base, nil, []oasdiffChange{change}, nil, rules, "")
}

// parseOpenapiMajor returns the major number of a lenient info.version.
func parseOpenapiMajor(version string) (int, bool) {
	match := openapiVersionPattern.FindStringSubmatch(strings.TrimSpace(version))
	if match == nil {
		return 0, false
	}
	major, err := strconv.Atoi(match[1])
	if err != nil {
		return 0, false
	}
	return major, true
}

// openapiPathVersion splits an API path at its first version segment (v
// followed by digits only). The family is everything before that segment,
// ending in "/": "/admin/v1/users" is family "/admin/" at version 1, and
// "/v1/users" is family "/" at version 1. ok is false for unversioned paths,
// including segments such as "v2beta".
func openapiPathVersion(apiPath string) (family string, version int, ok bool) {
	segments := strings.Split(apiPath, "/")
	for i, segment := range segments {
		match := openapiPathVersionPattern.FindStringSubmatch(segment)
		if match == nil {
			continue
		}
		number, err := strconv.Atoi(match[1])
		if err != nil {
			return "", 0, false
		}
		return strings.Join(segments[:i], "/") + "/", number, true
	}
	return "", 0, false
}

// openapiPathFamilies returns the highest version of each path family.
func openapiPathFamilies(paths []string) map[string]int {
	families := make(map[string]int)
	for _, apiPath := range paths {
		family, version, ok := openapiPathVersion(apiPath)
		if !ok {
			continue
		}
		if current, seen := families[family]; !seen || version > current {
			families[family] = version
		}
	}
	return families
}

// reportBreaking prints the findings, writes the job summary, and returns an
// error when a change is not allowed.
func (r *openapiRunner) reportBreaking(root string, report breakingReport) error {
	for _, note := range report.notes {
		if err := r.notice("%s", note); err != nil {
			return err
		}
	}

	var blockedSpecs []string
	blocked, allowed, warnings := 0, 0, 0
	for _, finding := range report.findings {
		level := AnnotationWarning
		switch {
		case finding.blocking():
			level = AnnotationError
			blocked++
			if !slices.Contains(blockedSpecs, finding.spec) {
				blockedSpecs = append(blockedSpecs, finding.spec)
			}
		case len(finding.allowedBy) > 0:
			allowed++
		default:
			warnings++
		}
		if err := r.out.emitAnnotation(level, finding.annotation(root)); err != nil {
			return err
		}
	}

	if err := r.out.appendStepSummary(report.summaryMarkdown(blocked, allowed, warnings)); err != nil {
		return err
	}
	if blocked > 0 {
		return fmt.Errorf("%w: %s in %s (see the annotations above; allow rules are described in docs/CONFIGURATION.md)",
			errOpenapiBreaking, countNoun(blocked, "breaking change is not allowed", "breaking changes are not allowed"),
			strings.Join(blockedSpecs, ", "))
	}
	utils.Success("No blocking OpenAPI breaking changes in %s (%d allowed, %d warning-level)",
		countNoun(report.specs, "spec", "specs"), allowed, warnings)
	return nil
}

// summaryMarkdown renders the job summary section for openapi:breaking.
func (report breakingReport) summaryMarkdown(blocked, allowed, warnings int) string {
	var b strings.Builder
	b.WriteString("## OpenAPI breaking changes\n\n")
	fmt.Fprintf(&b, "Compared %s with base `%s`.\n\n", countNoun(report.specs, "spec", "specs"), report.base)

	if len(report.findings) == 0 {
		b.WriteString("No breaking changes.\n")
	} else {
		b.WriteString("| Spec | Change | Operation | Message | Allowed by |\n")
		b.WriteString("| --- | --- | --- | --- | --- |\n")
		for _, f := range report.findings {
			allowedBy := strings.Join(f.allowedBy, "; ")
			switch {
			case f.blocking():
				allowedBy = "**not allowed**"
			case allowedBy == "":
				allowedBy = "warning only"
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n",
				markdownCodeCell(f.spec), markdownCodeCell(f.change.ID), markdownCodeCell(f.operation()),
				markdownCell(f.change.Text), markdownCell(allowedBy))
		}
		b.WriteString("\n")
		if blocked > 0 {
			fmt.Fprintf(&b, "**Result:** %s not allowed by any rule (%d allowed, %d warning-level).\n",
				countNoun(blocked, "breaking change", "breaking changes"), allowed, warnings)
		} else {
			fmt.Fprintf(&b, "**Result:** no blocking breaking changes (%d allowed, %d warning-level).\n", allowed, warnings)
		}
	}

	if len(report.notes) > 0 {
		b.WriteString("\n**Notes**\n\n")
		for _, note := range report.notes {
			b.WriteString("- " + markdownCell(note) + "\n")
		}
	}
	return b.String()
}
