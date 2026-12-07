package mage

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/mrz1836/mage-x/pkg/utils"
)

// oasdiff change levels in its JSON output. Any other value is treated as an
// error, so a missing or new level cannot silently pass the check.
const (
	oasdiffLevelInfo = 1
	oasdiffLevelWarn = 2
	oasdiffLevelErr  = 3
)

// openapiMaxSemverMajor is the first major number treated as a date or
// calendar version (2024-11-15, 20241115, 2024.11.0) rather than semver.
const openapiMaxSemverMajor = 1000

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

	// openapiCalendarVersionPattern recognizes date and calendar versions with
	// a four-digit year from 1900 to 2099 (2024-11-15, 20241115, 2024.11.0)
	// for a clearer notice.
	openapiCalendarVersionPattern = regexp.MustCompile(`^[vV]?(?:19|20)\d{2}(?:[-.]\d{1,2}|\d{4})`)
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
// breaking) or information rather than an error. Those never fail the check;
// an error or an unknown level does.
func (f breakingFinding) warningLevel() bool {
	return isOasdiffWarningLevel(f.change.Level)
}

// isOasdiffWarningLevel reports whether level is oasdiff's WARN or INFO.
func isOasdiffWarningLevel(level int) bool {
	return level == oasdiffLevelWarn || level == oasdiffLevelInfo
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
	if err = checkRepoPathForTools(root, true); err != nil {
		return err
	}
	ignore, hasIgnore, err := r.resolveRepoFile(root, EnvOpenapiIgnoreFile, os.Getenv(EnvOpenapiIgnoreFile), DefaultOpenapiIgnoreFile)
	if err != nil {
		return err
	}
	removalsAllowed := parseRemovedSpecIgnores(ignore.data)
	ignoreFile, ignoreLabel := "", ""
	if hasIgnore {
		ignoreFile, ignoreLabel = ignore.abs, "ignore file "+ignore.rel
	}

	cmp, skip, err := r.prepareComparison(ctx, openapiCmdBreaking, root, cfg.compare)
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

	utils.Info("Checking OpenAPI specs for breaking changes since %s", cmp.base)
	report := breakingReport{base: cmp.base}
	err = WithWorktree(ctx, cmp.base.Commit, func(baseDir string) error {
		baseSpecs, discoverErr := r.discoverSpecs(baseDir, cfg.compare.specs.patterns, true)
		if discoverErr != nil {
			return discoverErr
		}
		pairs, pairErr := pairOpenapiSpecs(baseDir, root, baseSpecs, cmp.headSpecs)
		if pairErr != nil {
			return pairErr
		}
		if len(pairs) == 0 {
			return noOpenapiSpecsError(cfg.compare.specs)
		}
		report.specs = len(pairs)
		invoker, invokerErr := r.newOasdiffInvoker(oasdiff, baseDir, emptyConfig)
		if invokerErr != nil {
			return invokerErr
		}

		checker := breakingChecker{
			oasdiff: invoker, root: root, allow: cfg.allow,
			ignoreFile: ignoreFile, ignoreLabel: ignoreLabel, removalsAllowed: removalsAllowed,
		}
		for _, pair := range pairs {
			if checkErr := checker.check(ctx, &report, pair); checkErr != nil {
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

// openapiSpecPair is one spec to compare: its base and HEAD versions, either
// of which may be missing.
type openapiSpecPair struct {
	// spec is the HEAD path, or the base path of a removed spec.
	spec string

	// baseSpec is the base path; it differs from spec for a renamed spec.
	baseSpec string

	base *openapiDocument
	head *openapiDocument
}

// renamed reports whether the spec moved between the base and HEAD.
func (p openapiSpecPair) renamed() bool {
	return p.base != nil && p.head != nil && p.baseSpec != p.spec
}

// pairOpenapiSpecs lines up the base and HEAD specs by path. A spec that
// exists only at the base and one that exists only at HEAD with byte-identical
// content are paired as a rename (git mv), so the move itself is not reported
// as a removed spec; their external $refs are still compared.
func pairOpenapiSpecs(baseDir, headDir string, baseSpecs, headSpecs map[string]openapiDocument) ([]openapiSpecPair, error) {
	removedByDigest := make(map[[sha256.Size]byte][]string)
	for _, spec := range slices.Sorted(maps.Keys(baseSpecs)) {
		if _, ok := headSpecs[spec]; ok {
			continue
		}
		data, err := ReadRegularFile(baseDir, spec)
		if err != nil {
			return nil, fmt.Errorf("read base %s: %w", spec, err)
		}
		digest := sha256.Sum256(data)
		removedByDigest[digest] = append(removedByDigest[digest], spec)
	}

	renamedFrom := make(map[string]string)
	if len(removedByDigest) > 0 {
		for _, spec := range slices.Sorted(maps.Keys(headSpecs)) {
			if _, ok := baseSpecs[spec]; ok {
				continue
			}
			data, err := ReadRegularFile(headDir, spec)
			if err != nil {
				return nil, fmt.Errorf("read %s: %w", spec, err)
			}
			digest := sha256.Sum256(data)
			if candidates := removedByDigest[digest]; len(candidates) > 0 {
				renamedFrom[spec] = candidates[0]
				removedByDigest[digest] = candidates[1:]
			}
		}
	}
	movedAway := make(map[string]bool, len(renamedFrom))
	for _, old := range renamedFrom {
		movedAway[old] = true
	}

	pairs := make([]openapiSpecPair, 0, len(baseSpecs)+len(headSpecs))
	for _, spec := range sortedSpecUnion(baseSpecs, headSpecs) {
		if movedAway[spec] {
			continue
		}
		baseSpec := spec
		if old, ok := renamedFrom[spec]; ok {
			baseSpec = old
		}
		baseDoc, inBase := baseSpecs[baseSpec]
		headDoc, inHead := headSpecs[spec]
		pairs = append(pairs, openapiSpecPair{
			spec: spec, baseSpec: baseSpec,
			base: optionalDoc(baseDoc, inBase), head: optionalDoc(headDoc, inHead),
		})
	}
	return pairs, nil
}

// parseRemovedSpecIgnores returns the spec paths whose removal the ignore file
// content allows. oasdiff ignore lines name an operation, which a removed spec
// does not have, so magex reads its own form: a line whose first word is
// api-spec-removed (any case) and whose second word is the spec path relative
// to the repository root, e.g. "api-spec-removed api/v1/openapi.yaml". oasdiff
// matches no change against such a line, so it is safe in the same file.
func parseRemovedSpecIgnores(data []byte) map[string]bool {
	allowed := make(map[string]bool)
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || !strings.EqualFold(fields[0], openapiSpecRemovedID) {
			continue
		}
		allowed[path.Clean(strings.TrimPrefix(filepath.ToSlash(fields[1]), "./"))] = true
	}
	return allowed
}

// optionalDoc returns &doc when ok, else nil.
func optionalDoc(doc openapiDocument, ok bool) *openapiDocument {
	if !ok {
		return nil
	}
	return &doc
}

// breakingChecker compares one spec at a time.
type breakingChecker struct {
	oasdiff         *oasdiffInvoker
	root            string
	allow           openapiAllowRules
	ignoreFile      string
	ignoreLabel     string
	removalsAllowed map[string]bool
}

// check compares one spec pair and adds the results to report.
func (c breakingChecker) check(ctx context.Context, report *breakingReport, pair openapiSpecPair) error {
	switch {
	case pair.base == nil && pair.head != nil:
		report.notes = append(report.notes, pair.spec+" is new since the base; there is nothing to compare it with")
		return nil
	case pair.base != nil && pair.head == nil:
		findings, notes := evaluateRemovedSpec(pair.spec, *pair.base, c.allow, c.removalsAllowed[pair.spec], c.ignoreLabel)
		report.findings = append(report.findings, findings...)
		report.notes = append(report.notes, notes...)
		return nil
	case pair.base == nil:
		return nil
	}
	if pair.renamed() {
		report.notes = append(report.notes, fmt.Sprintf("%s was renamed from %s with identical content; compared it with the base version of %s",
			pair.spec, pair.baseSpec, pair.baseSpec))
	}

	changes, err := c.oasdiff.breaking(ctx, c.root, pair, "")
	if err != nil {
		return err
	}
	ignored := make([]bool, len(changes))
	if c.ignoreFile != "" && len(changes) > 0 {
		kept, ignoreErr := c.oasdiff.breaking(ctx, c.root, pair, c.ignoreFile)
		if ignoreErr != nil {
			return ignoreErr
		}
		ignored = markIgnoredChanges(changes, kept)
	}

	findings, notes := evaluateBreakingChanges(pair.spec, *pair.base, pair.head, changes, ignored, c.allow, c.ignoreLabel)
	report.findings = append(report.findings, findings...)
	report.notes = append(report.notes, notes...)
	return nil
}

// oasdiffInvoker runs oasdiff in the base worktree, with the base spec given
// relative to it, the HEAD spec by absolute path, and an explicit --config:
// the base's oasdiff configuration file, or an empty file when the base has
// none. The explicit file takes precedence over OASDIFF_CONFIG and over
// oasdiff's own lookup, so a configuration added by the change under review is
// not applied until it is merged; relative paths inside the file resolve
// against the base worktree.
type oasdiffInvoker struct {
	runner  *openapiRunner
	bin     string
	baseDir string

	// config is the --config value; configName is the base file name in use,
	// or "" while the empty file is used.
	config      string
	configName  string
	emptyConfig string
}

// newOasdiffInvoker picks the base's oasdiff configuration the way oasdiff
// would (oasdiffConfigNames order). It is read with ReadRegularFile: a symlink
// is ignored with a warning, and the empty configuration is used.
func (r *openapiRunner) newOasdiffInvoker(bin, baseDir, emptyConfig string) (*oasdiffInvoker, error) {
	invoker := &oasdiffInvoker{runner: r, bin: bin, baseDir: baseDir, config: emptyConfig, emptyConfig: emptyConfig}
	for _, name := range oasdiffConfigNames() {
		_, err := ReadRegularFile(baseDir, name)
		switch {
		case err == nil:
			invoker.config, invoker.configName = filepath.Join(baseDir, name), name
			return invoker, nil
		case isMissingPath(err):
			continue
		case errors.Is(err, ErrNotRegularFile):
			return invoker, r.out.emitAnnotation(AnnotationWarning, Annotation{Message: fmt.Sprintf(
				"Ignoring the base %s: it is a symlink or not a regular file; oasdiff runs without a configuration", name,
			)})
		default:
			return nil, fmt.Errorf("read the base %s: %w", name, err)
		}
	}
	return invoker, nil
}

// run runs oasdiff with args plus --config for spec. When the base
// configuration does not load, it warns once and runs again without one, so a
// broken base configuration does not block every change, including its fix.
func (o *oasdiffInvoker) run(ctx context.Context, spec string, args []string) (toolRun, error) {
	full := append(slices.Clone(args), "--config", o.config)
	run, err := o.runner.runTool(ctx, o.baseDir, o.bin, full)
	if err != nil {
		return run, fmt.Errorf("oasdiff %s %s: %w", args[0], spec, err)
	}
	if o.configName != "" && run.exitCode != 0 && strings.Contains(run.stderr, oasdiffConfigLoadError) {
		reason, _, _ := strings.Cut(run.stderr, "\n")
		if warnErr := o.runner.out.emitAnnotation(AnnotationWarning, Annotation{Message: fmt.Sprintf(
			"oasdiff cannot load the base %s (%s); comparing without an oasdiff configuration",
			o.configName, strings.TrimSpace(reason),
		)}); warnErr != nil {
			return run, warnErr
		}
		o.config, o.configName = o.emptyConfig, ""
		return o.run(ctx, spec, args)
	}
	return run, nil
}

// breaking runs `oasdiff breaking` for one spec pair and returns its changes.
// The flags override the settings magex depends on; ignoreFile is passed for
// errors and warnings, and an empty value disables any ignore file the base
// configuration names.
func (o *oasdiffInvoker) breaking(ctx context.Context, root string, pair openapiSpecPair, ignoreFile string) ([]oasdiffChange, error) {
	args := []string{
		"breaking", filepath.FromSlash(pair.baseSpec), filepath.Join(root, filepath.FromSlash(pair.spec)),
		"--format", "json", "--open=false", "--composed=false",
		"--err-ignore=" + ignoreFile, "--warn-ignore=" + ignoreFile,
	}
	run, err := o.run(ctx, pair.spec, args)
	if err != nil {
		return nil, err
	}
	return parseOasdiffChanges(run, "breaking", pair.spec)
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
	switch {
	case version == "":
		return "the " + side + " spec has no info.version"
	case openapiCalendarVersionPattern.MatchString(strings.TrimSpace(version)):
		return fmt.Sprintf("the %s info.version %q is a date or calendar version, not a semantic version", side, version)
	case openapiVersionPattern.MatchString(strings.TrimSpace(version)):
		return fmt.Sprintf("the %s info.version %q has a major version of %d or more, which is not treated as a semantic version",
			side, version, openapiMaxSemverMajor)
	default:
		return fmt.Sprintf("the %s info.version %q is not a version number", side, version)
	}
}

// reasons lists the rules that allow change.
func (a allowContext) reasons(change oasdiffChange, ignored bool) []string {
	var reasons []string
	if ignored {
		reasons = append(reasons, a.ignoreLabel)
	}
	if isOasdiffWarningLevel(change.Level) {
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
		if !isOasdiffWarningLevel(change.Level) {
			hasError = true
		}
	}
	if !hasError {
		notes = nil
	}
	return findings, notes
}

// evaluateRemovedSpec reports a spec that exists at the base but not at HEAD.
// The pre-v1 rule and an api-spec-removed line in the ignore file
// (removalIgnored) can allow it; the other rules need a HEAD spec.
func evaluateRemovedSpec(spec string, base openapiDocument, rules openapiAllowRules, removalIgnored bool, ignoreLabel string) ([]breakingFinding, []string) {
	change := oasdiffChange{
		ID:    openapiSpecRemovedID,
		Text:  "the OpenAPI spec was removed (or no longer has a top-level openapi or swagger key)",
		Level: oasdiffLevelErr,
	}
	return evaluateBreakingChanges(spec, base, nil, []oasdiffChange{change}, []bool{removalIgnored}, rules, ignoreLabel)
}

// parseOpenapiMajor returns the major number of a lenient info.version. Dates
// and calendar versions (2024-11-15, 20241115, 2024.11.0: any major of 1000 or
// more) are not semantic versions, so they do not parse.
func parseOpenapiMajor(version string) (int, bool) {
	match := openapiVersionPattern.FindStringSubmatch(strings.TrimSpace(version))
	if match == nil {
		return 0, false
	}
	major, err := strconv.Atoi(match[1])
	if err != nil || major >= openapiMaxSemverMajor {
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
		// Blocking changes come first so the row limit never hides them behind
		// allowed changes and warnings; the annotations always list every change.
		rows := slices.Clone(report.findings)
		slices.SortStableFunc(rows, func(a, b breakingFinding) int {
			return findingRank(a) - findingRank(b)
		})
		for i, f := range rows {
			if i == openapiSummaryRowLimit {
				fmt.Fprintf(&b, "\n%d more not shown; see the annotations.\n", len(rows)-openapiSummaryRowLimit)
				break
			}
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
		for i, note := range report.notes {
			if i == openapiSummaryRowLimit {
				fmt.Fprintf(&b, "- %d more; see the notices in the log.\n", len(report.notes)-openapiSummaryRowLimit)
				break
			}
			b.WriteString("- " + markdownCell(note) + "\n")
		}
	}
	return b.String()
}

// findingRank orders summary rows: blocking changes, then allowed changes,
// then warnings.
func findingRank(f breakingFinding) int {
	switch {
	case f.blocking():
		return 0
	case len(f.allowedBy) > 0 && !f.warningLevel():
		return 1
	default:
		return 2
	}
}
