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
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/magefile/mage/mg"
	"gopkg.in/yaml.v3"

	"github.com/mrz1836/mage-x/pkg/exec"
	"github.com/mrz1836/mage-x/pkg/mage/runtimectx"
	"github.com/mrz1836/mage-x/pkg/utils"
)

// Settings read by the openapi namespace. Each is an environment variable;
// docs/CONFIGURATION.md lists them with their defaults.
const (
	// EnvOpenapiSpecs lists the globs (comma or newline separated, relative to
	// the repository root) that locate OpenAPI documents.
	EnvOpenapiSpecs = "MAGE_X_OPENAPI_SPECS"

	// EnvOpenapiBase selects the comparison base: OpenapiBasePRBase or OpenapiBaseLastTag.
	EnvOpenapiBase = "MAGE_X_OPENAPI_BASE"

	// EnvOpenapiAllowBreakingPreV1 allows breaking changes while the base
	// spec's info.version is below 1.0.0.
	EnvOpenapiAllowBreakingPreV1 = "MAGE_X_OPENAPI_ALLOW_BREAKING_PRE_V1"

	// EnvOpenapiAllowBreakingOnMajor allows breaking changes when info.version
	// gains a major version.
	EnvOpenapiAllowBreakingOnMajor = "MAGE_X_OPENAPI_ALLOW_BREAKING_ON_MAJOR"

	// EnvOpenapiAllowBreakingOnPathVersion allows breaking changes on a
	// versioned path when its path family gains a higher version.
	EnvOpenapiAllowBreakingOnPathVersion = "MAGE_X_OPENAPI_ALLOW_BREAKING_ON_PATH_VERSION"

	// EnvOpenapiIgnoreFile names an oasdiff ignore file; empty uses
	// DefaultOpenapiIgnoreFile when it exists.
	EnvOpenapiIgnoreFile = "MAGE_X_OPENAPI_IGNORE_FILE"

	// EnvOpenapiLintRuleset names a vacuum or Spectral ruleset; empty uses the
	// repository's ruleset file, else vacuum's recommended rules.
	EnvOpenapiLintRuleset = "MAGE_X_OPENAPI_LINT_RULESET"

	// EnvOpenapiLintFailSeverity is the lowest vacuum severity that fails
	// openapi:lint: error, warn, info, hint, or none.
	EnvOpenapiLintFailSeverity = "MAGE_X_OPENAPI_LINT_FAIL_SEVERITY"
)

// Defaults and accepted values for the openapi settings.
const (
	// DefaultOpenapiSpecs is the default value of MAGE_X_OPENAPI_SPECS.
	DefaultOpenapiSpecs = "api/**/*.yaml,api/**/*.yml,api/**/*.json"

	// OpenapiBasePRBase compares against the base ResolveBaseRef finds: the
	// pull request base, the push "before" commit, MAGE_X_BASE_REF, or origin/HEAD.
	// It is the default value of MAGE_X_OPENAPI_BASE.
	OpenapiBasePRBase = "pr-base"

	// OpenapiBaseLastTag compares against the highest vX.Y.Z tag reachable from HEAD.
	OpenapiBaseLastTag = "last-tag"

	// DefaultOpenapiIgnoreFile is the ignore file used when
	// MAGE_X_OPENAPI_IGNORE_FILE is empty and the file exists at the repository root.
	DefaultOpenapiIgnoreFile = ".oasdiff-ignore"

	// DefaultOpenapiLintFailSeverity is the default value of MAGE_X_OPENAPI_LINT_FAIL_SEVERITY.
	DefaultOpenapiLintFailSeverity = "error"
)

// Command parameters accepted by the openapi commands.
const (
	openapiParamBase = "base"
	openapiParamSpec = "spec"
)

// Command names used in notices and errors.
const (
	openapiCmdBreaking  = "openapi:breaking"
	openapiCmdChangelog = "openapi:changelog"
	openapiCmdLint      = "openapi:lint"
)

const (
	// openapiToolTimeout bounds one oasdiff or vacuum run when checkToolTimeout
	// has no entry for the binary.
	openapiToolTimeout = 5 * time.Minute

	// baseRefFromParam is the BaseRef source for the base= parameter.
	baseRefFromParam BaseRefSource = "base parameter"

	// baseRefFromLastTag is the BaseRef source for MAGE_X_OPENAPI_BASE=last-tag.
	baseRefFromLastTag BaseRefSource = "last-tag"

	// oasdiffConfigGlob matches the configuration files oasdiff looks up in
	// its working directory (.oasdiff.yaml, .oasdiff.json, ...).
	oasdiffConfigGlob = ".oasdiff.*"

	// openapiSummaryRowLimit caps the table rows and notes a command writes to
	// the job summary; annotations and the log always carry everything.
	openapiSummaryRowLimit = 50

	// openapiSummaryByteLimit keeps a command's job summary section well below
	// GitHub's 1 MiB limit per step.
	openapiSummaryByteLimit = 900 * 1024
)

// Static errors for the openapi namespace.
var (
	errOpenapiNoSpecs      = errors.New("no OpenAPI specs found")
	errOpenapiSetting      = errors.New("invalid openapi setting")
	errOpenapiParam        = errors.New("invalid openapi parameter")
	errOpenapiToolFailed   = errors.New("openapi tool failed")
	errOpenapiToolOutput   = errors.New("unexpected openapi tool output")
	errOpenapiBreaking     = errors.New("breaking OpenAPI changes are not allowed")
	errOpenapiLintFindings = errors.New("OpenAPI lint findings at or above the fail severity")
	errOpenapiNoBase       = errors.New("no comparison base")
	errOpenapiSpecPath     = errors.New("unsupported OpenAPI spec path")
)

// openapiKeyPattern finds an openapi or swagger key in a document that does
// not parse, so a spec with a syntax error is still treated as a spec (and
// fails loudly in the tools) instead of being skipped as "not OpenAPI".
var openapiKeyPattern = regexp.MustCompile(`(?m)^\s*["']?(openapi|swagger)["']?\s*:`)

// Openapi namespace for OpenAPI breaking-change, changelog, and lint checks.
//
// The commands compare and lint the OpenAPI documents that MAGE_X_OPENAPI_SPECS
// matches, using oasdiff and vacuum at pinned versions installed by EnsureGoTool.
// They behave the same locally and in GitHub Actions: findings are annotations
// (workflow commands in Actions, file:line lines elsewhere) and every command
// appends a section to the job summary when GITHUB_STEP_SUMMARY is set.
type Openapi mg.Namespace

// Breaking fails when an OpenAPI spec changed incompatibly since the comparison
// base, unless an allow rule covers the change.
//
// This function performs the following steps:
// - Finds the specs MAGE_X_OPENAPI_SPECS matches at HEAD and resolves the base
// (MAGE_X_OPENAPI_BASE, or base=<ref>)
// - Skips with a notice when there is no base or nothing relevant changed
// - Checks the base out into a temporary worktree so external $refs resolve
// against the base tree, and runs `oasdiff breaking` for every spec present at
// the base and/or HEAD
// - Applies the allow rules: pre-v1 base, info.version major bump, path version
// bump per path family, and the oasdiff ignore file
//
// Parameters:
// - args: Optional base=<ref> (compare against this ref instead of the
// configured base) and spec=<path or glob> (check only these specs, even when no
// committed change touched them)
//
// Returns:
// - nil when every breaking change is allowed or there is none, and when the
// check is skipped
// - An error for breaking changes no rule allows, for invalid settings, or when
// git or oasdiff fails
//
// Side Effects:
// - Installs oasdiff on first use, creates and removes a temporary git worktree,
// prints annotations, and appends to the GitHub Actions job summary
func (Openapi) Breaking(args ...string) error {
	r := newOpenapiRunner()
	return r.annotateFailure(openapiCmdBreaking, r.breaking(runtimectx.Context(), args))
}

// Changelog prints the oasdiff changelog of every changed OpenAPI spec as
// markdown: to the GitHub Actions job summary when GITHUB_STEP_SUMMARY is set,
// otherwise to stdout.
//
// Parameters:
// - args: Optional base=<ref> and spec=<path or glob>, as for Breaking
//
// Returns:
// - nil when the changelog was written or the check was skipped; breaking
// changes never fail this command
// - An error for invalid settings or when git or oasdiff fails
//
// Side Effects:
// - Installs oasdiff on first use, creates and removes a temporary git worktree,
// and writes to stdout or the job summary
func (Openapi) Changelog(args ...string) error {
	r := newOpenapiRunner()
	return r.annotateFailure(openapiCmdChangelog, r.changelog(runtimectx.Context(), args))
}

// Lint runs vacuum on every OpenAPI spec MAGE_X_OPENAPI_SPECS matches and fails
// when a finding meets MAGE_X_OPENAPI_LINT_FAIL_SEVERITY.
//
// Parameters:
// - args: Optional spec=<path or glob> to lint only these specs
//
// Returns:
// - nil when no finding meets the fail severity
// - An error for such findings, for invalid settings, or when vacuum fails
//
// Side Effects:
// - Installs vacuum on first use, prints annotations, and appends to the GitHub
// Actions job summary
func (Openapi) Lint(args ...string) error {
	r := newOpenapiRunner()
	return r.annotateFailure(openapiCmdLint, r.lint(runtimectx.Context(), args))
}

// toolRun is the outcome of one oasdiff or vacuum run that exited normally.
type toolRun struct {
	stdout   []byte
	stderr   string
	exitCode int
}

// openapiRunner carries the side-effecting dependencies of the openapi
// commands. The namespace methods build one with newOpenapiRunner; tests
// construct it with fakes, so the commands need no package-level state.
type openapiRunner struct {
	// ensureTool installs a pinned Go tool and returns its absolute path.
	ensureTool func(ctx context.Context, spec GoTool) (string, error)

	// runTool runs bin in dir. A non-zero exit is reported in toolRun, not as
	// an error; failing to start, a timeout, or a cancel is an error.
	runTool func(ctx context.Context, dir, bin string, args []string) (toolRun, error)

	// out receives annotations, local changelog output, and the job summary.
	out actionsOutput
}

// newOpenapiRunner returns a runner using the real tools and process output.
func newOpenapiRunner() *openapiRunner {
	return &openapiRunner{
		ensureTool: EnsureGoTool,
		runTool:    runOpenapiTool,
		out:        defaultActionsOutput(),
	}
}

// runOpenapiTool runs bin with args in dir through the validating executor,
// capturing stdout and stderr separately, under checkToolTimeout's limit.
func runOpenapiTool(ctx context.Context, dir, bin string, args []string) (toolRun, error) {
	timeout, ok := checkToolTimeout(bin)
	if !ok {
		timeout = openapiToolTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var stdout, stderr bytes.Buffer
	executor := exec.NewValidatingExecutor(exec.NewBase(exec.WithWorkingDir(dir)))
	err := executor.ExecuteStreaming(runCtx, &stdout, &stderr, bin, args...)
	run := toolRun{stdout: stdout.Bytes(), stderr: strings.TrimSpace(stderr.String())}
	if err == nil {
		return run, nil
	}

	var exitErr *osexec.ExitError
	if runCtx.Err() == nil && errors.As(err, &exitErr) {
		run.exitCode = exitErr.ExitCode()
		return run, nil
	}
	return run, wrapTimeoutError(err, runCtx, CommandContext{Name: filepath.Base(bin), Dir: dir, Timeout: timeout})
}

// annotateFailure returns err unchanged. In GitHub Actions it first reports a
// configuration or tool error as an error annotation, so it shows up with the
// run's annotations; the findings of a failed check are already annotated.
func (r *openapiRunner) annotateFailure(command string, err error) error {
	if err == nil || !r.out.inGitHubActions() ||
		errors.Is(err, errOpenapiBreaking) || errors.Is(err, errOpenapiLintFindings) {
		return err
	}
	if emitErr := r.out.emitAnnotation(AnnotationError, Annotation{Title: command, Message: err.Error()}); emitErr != nil {
		return errors.Join(err, emitErr)
	}
	return err
}

// notice writes a notice annotation without a location.
func (r *openapiRunner) notice(format string, args ...any) error {
	return r.out.emitAnnotation(AnnotationNotice, Annotation{Message: fmt.Sprintf(format, args...)})
}

// parseOpenapiParams parses key=value arguments and rejects keys not in allowed.
func parseOpenapiParams(command string, args []string, allowed ...string) (map[string]string, error) {
	params := utils.ParseParams(args)
	for _, key := range slices.Sorted(maps.Keys(params)) {
		if !slices.Contains(allowed, key) {
			return nil, fmt.Errorf("%w: %s does not accept %q (supported: %s)",
				errOpenapiParam, command, key, strings.Join(allowed, "=, ")+"=")
		}
	}
	return params, nil
}

// openapiSpecSettings is where the specs come from.
type openapiSpecSettings struct {
	// patterns are the validated globs.
	patterns []string

	// source names the setting or parameter the patterns came from, with its
	// value, for error messages, e.g. `MAGE_X_OPENAPI_SPECS="api/**/*.yaml"`.
	source string

	// explicit is true for the spec= parameter: the named specs are compared
	// even when no committed change touched them.
	explicit bool
}

// loadOpenapiSpecSettings reads the spec= parameter, else MAGE_X_OPENAPI_SPECS.
func loadOpenapiSpecSettings(params map[string]string) (openapiSpecSettings, error) {
	if spec, ok := params[openapiParamSpec]; ok {
		patterns, err := ParseGlobList(spec)
		if err != nil {
			return openapiSpecSettings{}, fmt.Errorf("%w: spec=%q: %w", errOpenapiParam, spec, err)
		}
		if len(patterns) == 0 {
			return openapiSpecSettings{}, fmt.Errorf("%w: spec= needs a path or glob", errOpenapiParam)
		}
		return openapiSpecSettings{patterns: patterns, source: fmt.Sprintf("spec=%q", spec), explicit: true}, nil
	}

	value := strings.TrimSpace(os.Getenv(EnvOpenapiSpecs))
	if value == "" {
		value = DefaultOpenapiSpecs
	}
	patterns, err := ParseGlobList(value)
	if err != nil {
		return openapiSpecSettings{}, fmt.Errorf("%w: %s: %w", errOpenapiSetting, EnvOpenapiSpecs, err)
	}
	if len(patterns) == 0 {
		return openapiSpecSettings{}, fmt.Errorf("%w: %s=%q lists no globs", errOpenapiSetting, EnvOpenapiSpecs, value)
	}
	return openapiSpecSettings{patterns: patterns, source: fmt.Sprintf("%s=%q", EnvOpenapiSpecs, value)}, nil
}

// openapiCompareSettings are the settings shared by breaking and changelog.
type openapiCompareSettings struct {
	specs openapiSpecSettings

	// baseMode is OpenapiBasePRBase or OpenapiBaseLastTag.
	baseMode string

	// baseParam is the base= parameter; it overrides baseMode when set.
	baseParam string
}

// loadOpenapiCompareSettings reads the spec and base settings.
func loadOpenapiCompareSettings(params map[string]string) (openapiCompareSettings, error) {
	specs, err := loadOpenapiSpecSettings(params)
	if err != nil {
		return openapiCompareSettings{}, err
	}

	mode := strings.TrimSpace(os.Getenv(EnvOpenapiBase))
	switch mode {
	case "":
		mode = OpenapiBasePRBase
	case OpenapiBasePRBase, OpenapiBaseLastTag:
	default:
		return openapiCompareSettings{}, fmt.Errorf("%w: %s=%q must be %s or %s",
			errOpenapiSetting, EnvOpenapiBase, mode, OpenapiBasePRBase, OpenapiBaseLastTag)
	}

	cfg := openapiCompareSettings{specs: specs, baseMode: mode}
	if ref, ok := params[openapiParamBase]; ok {
		ref = strings.TrimSpace(ref)
		if err := validateGitRef(ref); err != nil {
			return openapiCompareSettings{}, fmt.Errorf("%w: base=%q: %w", errOpenapiParam, ref, err)
		}
		cfg.baseParam = ref
	}
	return cfg, nil
}

// openapiDocument is what the commands read from an OpenAPI document.
type openapiDocument struct {
	// version is info.version exactly as written; empty when missing.
	version string

	// paths are the keys of the paths object.
	paths []string
}

// parseOpenapiDocument parses data as YAML (which covers JSON) and reports
// whether it is an OpenAPI or Swagger document: a mapping with a top-level
// openapi or swagger key.
func parseOpenapiDocument(data []byte) (openapiDocument, bool, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return openapiDocument{}, false, fmt.Errorf("parse document: %w", err)
	}
	if root.Kind != yaml.DocumentNode || len(root.Content) == 0 || root.Content[0].Kind != yaml.MappingNode {
		return openapiDocument{}, false, nil
	}

	var (
		doc    openapiDocument
		isSpec bool
	)
	top := root.Content[0]
	for i := 0; i+1 < len(top.Content); i += 2 {
		key, value := top.Content[i].Value, top.Content[i+1]
		switch key {
		case "openapi", "swagger":
			isSpec = true
		case "info":
			doc.version = mappingScalar(value, "version")
		case "paths":
			doc.paths = mappingKeys(value)
		}
	}
	return doc, isSpec, nil
}

// mappingScalar returns the scalar value of key in a YAML mapping node.
func mappingScalar(node *yaml.Node, key string) string {
	if node.Kind != yaml.MappingNode {
		return ""
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key && node.Content[i+1].Kind == yaml.ScalarNode {
			return strings.TrimSpace(node.Content[i+1].Value)
		}
	}
	return ""
}

// mappingKeys returns the keys of a YAML mapping node in document order.
func mappingKeys(node *yaml.Node) []string {
	if node.Kind != yaml.MappingNode {
		return nil
	}
	keys := make([]string, 0, len(node.Content)/2)
	for i := 0; i+1 < len(node.Content); i += 2 {
		keys = append(keys, node.Content[i].Value)
	}
	return keys
}

// discoverSpecs returns the OpenAPI documents under root that match
// patterns, keyed by slash-separated path relative to root.
//
// Matching files without a top-level openapi or swagger key are skipped, so
// globs such as api/**/*.yaml may also cover shared schema fragments. A file
// that does not parse is kept when it looks like a spec, so a syntax error
// fails in the tools instead of reading as a deleted spec.
//
// Paths with control characters are skipped with a warning, since they cannot
// be reported safely. A spec path containing ":" is an error: oasdiff reads
// such an argument as a git revision (ref:path). Files are read with
// ReadRegularFile; one that turns out to be a symlink or not a regular file is
// skipped with a notice.
func (r *openapiRunner) discoverSpecs(root string, patterns []string) (map[string]openapiDocument, error) {
	files, err := ExpandGlobs(root, patterns)
	if err != nil {
		return nil, fmt.Errorf("find OpenAPI specs: %w", err)
	}

	specs := make(map[string]openapiDocument, len(files))
	for _, file := range files {
		if strings.IndexFunc(file, unicode.IsControl) >= 0 {
			utils.Warn("Skipping %q: OpenAPI spec paths must not contain control characters", file)
			continue
		}
		data, err := ReadRegularFile(root, file)
		if errors.Is(err, ErrNotRegularFile) {
			if noticeErr := r.notice("Skipping %s: it is a symlink or not a regular file", file); noticeErr != nil {
				return nil, noticeErr
			}
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", file, err)
		}
		doc, isSpec, parseErr := parseOpenapiDocument(data)
		looksLikeSpec := (parseErr == nil && isSpec) || (parseErr != nil && openapiKeyPattern.Match(data))
		if looksLikeSpec && strings.Contains(file, ":") {
			return nil, fmt.Errorf("%w: %q contains \":\", which oasdiff reads as a git revision (ref:path); rename the file",
				errOpenapiSpecPath, file)
		}
		switch {
		case parseErr != nil && looksLikeSpec:
			utils.Warn("%s does not parse (%v); checking it as an OpenAPI spec", file, parseErr)
			specs[file] = openapiDocument{}
		case parseErr != nil:
			utils.Debug("Skipping %s: %v", file, parseErr)
		case isSpec:
			specs[file] = doc
		default:
			utils.Debug("Skipping %s: no top-level openapi or swagger key", file)
		}
	}
	return specs, nil
}

// sortedSpecUnion returns the spec paths present in either map, sorted.
func sortedSpecUnion(a, b map[string]openapiDocument) []string {
	paths := slices.AppendSeq(slices.Collect(maps.Keys(a)), maps.Keys(b))
	slices.Sort(paths)
	return slices.Compact(paths)
}

// gitRepoRoot returns the top-level directory of the current repository.
func gitRepoRoot(ctx context.Context) (string, error) {
	out, err := gitOutput(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("find repository root: %w", err)
	}
	root := strings.TrimSpace(out)
	if root == "" {
		return "", fmt.Errorf("find repository root: %w: empty output", errGitDiffUnparseable)
	}
	return filepath.Clean(filepath.FromSlash(root)), nil
}

// resolveOpenapiBase finds the commit to compare HEAD against.
//
// It returns the base and true, or false with the reason when there is none.
func resolveOpenapiBase(ctx context.Context, cfg openapiCompareSettings) (BaseRef, bool, string, error) {
	if cfg.baseParam != "" {
		commit, err := resolveCommit(ctx, cfg.baseParam)
		if err != nil {
			return BaseRef{}, false, "", fmt.Errorf("%w: base=%q does not name a commit: %w",
				errOpenapiParam, cfg.baseParam, err)
		}
		if mergeBase, ok := gitMergeBase(ctx, commit); ok {
			commit = mergeBase
		}
		return BaseRef{Commit: commit, Ref: cfg.baseParam, Source: baseRefFromParam}, true, "", nil
	}

	if cfg.baseMode == OpenapiBaseLastTag {
		tag, ok, err := latestReleaseTagBeforeHead(ctx)
		if err != nil {
			return BaseRef{}, false, "", err
		}
		if !ok {
			return BaseRef{}, false, fmt.Sprintf("no earlier vX.Y.Z release tag is reachable from HEAD (%s=%s)",
				EnvOpenapiBase, OpenapiBaseLastTag), nil
		}
		commit, err := resolveCommit(ctx, tag)
		if err != nil {
			return BaseRef{}, false, "", fmt.Errorf("resolve tag %s: %w", tag, err)
		}
		return BaseRef{Commit: commit, Ref: tag, Source: baseRefFromLastTag}, true, "", nil
	}

	base, ok, err := ResolveBaseRef(ctx)
	if err != nil {
		return BaseRef{}, false, "", err
	}
	if !ok {
		return BaseRef{}, false, fmt.Sprintf("no comparison base found (%s=%s); set %s, run in a "+
			"pull_request or push workflow with enough history, or pass base=<ref>",
			EnvOpenapiBase, OpenapiBasePRBase, EnvBaseRef), nil
	}
	return base, true, "", nil
}

// latestReleaseTagBeforeHead returns the highest vX.Y.Z tag reachable from
// HEAD that does not point at HEAD. On a tag push HEAD is the newest release,
// and comparing it with itself would find nothing; the latest release in its
// history (searched from each parent) is the meaningful base.
func latestReleaseTagBeforeHead(ctx context.Context) (string, bool, error) {
	tag, ok, err := LatestReleaseTag(ctx, "HEAD")
	if err != nil || !ok {
		return tag, ok, err
	}
	head, err := resolveCommit(ctx, "HEAD")
	if err != nil {
		return "", false, fmt.Errorf("resolve HEAD: %w", err)
	}
	tagCommit, err := resolveCommit(ctx, tag)
	if err != nil {
		return "", false, fmt.Errorf("resolve tag %s: %w", tag, err)
	}
	if tagCommit != head {
		return tag, true, nil
	}

	out, err := gitOutput(ctx, "rev-list", "--parents", "-n", "1", head)
	if err != nil {
		return "", false, fmt.Errorf("list parents of HEAD: %w", err)
	}
	var (
		best    SemanticVersion
		bestTag string
	)
	for _, parent := range strings.Fields(out)[1:] {
		parentTag, found, err := LatestReleaseTag(ctx, parent)
		if err != nil {
			return "", false, err
		}
		if !found {
			continue
		}
		version, err := ParseSemanticVersion(parentTag)
		if err != nil {
			continue
		}
		if bestTag == "" || version.IsNewerThan(best) {
			best, bestTag = version, parentTag
		}
	}
	return bestTag, bestTag != "", nil
}

// openapiComparison is a resolved base with the HEAD specs.
type openapiComparison struct {
	root      string
	base      BaseRef
	headSpecs map[string]openapiDocument
}

// prepareComparison resolves the base and decides whether the command has
// anything to compare. It returns skip=true after reporting why the command
// did nothing.
//
// The comparison runs whenever any committed file differs between the base
// and HEAD (git diff base..HEAD). Narrowing that to "spec-like" paths would
// miss breaking changes in external $ref targets outside the globs, and
// oasdiff is cheap. With spec=, the named specs are compared even when nothing
// is committed, which also covers uncommitted edits.
func (r *openapiRunner) prepareComparison(ctx context.Context, command, root string, cfg openapiCompareSettings) (openapiComparison, bool, error) {
	headSpecs, err := r.discoverSpecs(root, cfg.specs.patterns)
	if err != nil {
		return openapiComparison{}, false, err
	}

	base, found, reason, err := resolveOpenapiBase(ctx, cfg)
	if err != nil {
		return openapiComparison{}, false, err
	}
	if !found {
		if len(headSpecs) == 0 {
			return openapiComparison{}, false, noOpenapiSpecsError(cfg.specs)
		}
		return openapiComparison{}, true, r.handleMissingBase(command, cfg, reason)
	}

	changes, err := ChangedFiles(ctx, base.Commit, nil)
	if err != nil {
		return openapiComparison{}, false, err
	}
	if len(changes) == 0 && !cfg.specs.explicit {
		if len(headSpecs) == 0 {
			return openapiComparison{}, false, noOpenapiSpecsError(cfg.specs)
		}
		return openapiComparison{}, true, r.skip(command, fmt.Sprintf("nothing changed since %s", base), false)
	}
	for _, change := range changes {
		if MatchGlob(oasdiffConfigGlob, change.Path) {
			if err := r.notice("%s: %q changed since the base; oasdiff uses the base version of its configuration, "+
				"so the change takes effect once it is merged", command, change.Path); err != nil {
				return openapiComparison{}, false, err
			}
		}
	}
	return openapiComparison{root: root, base: base, headSpecs: headSpecs}, false, nil
}

// handleMissingBase decides what a missing comparison base means. A pull
// request or merge queue always has a base, so failing to find one there is
// a checkout problem and an error. ResolveBaseRef does not use
// pull_request_target events, whose default checkout is the base branch, so
// there the error asks for MAGE_X_BASE_REF with the pull request head checked
// out. Elsewhere (a push that created a branch, a local clone, a first
// release) the check is skipped: with a notice locally, and with a warning
// annotation and a job summary line in GitHub Actions.
func (r *openapiRunner) handleMissingBase(command string, cfg openapiCompareSettings, reason string) error {
	if cfg.baseMode == OpenapiBaseLastTag {
		return r.skip(command, reason, false)
	}
	if r.out.inGitHubActions() {
		switch event := r.out.getenv(envGitHubEventName); event {
		case "pull_request", "merge_group":
			return fmt.Errorf("%w: %s found no base for this %s event; check out the base history "+
				"(actions/checkout with fetch-depth: 0) or set %s to the base commit",
				errOpenapiNoBase, command, event, EnvBaseRef)
		case "pull_request_target":
			return fmt.Errorf("%w: %s found no base for this pull_request_target event, whose default checkout "+
				"is the base branch; check out the pull request head and set %s to the base commit "+
				"(github.event.pull_request.base.sha)", errOpenapiNoBase, command, EnvBaseRef)
		}
	}
	return r.skip(command, reason, true)
}

// skip reports that command did nothing and why: a notice, or a warning
// annotation in GitHub Actions when warnInActions is set, plus a job summary line.
func (r *openapiRunner) skip(command, reason string, warnInActions bool) error {
	level := AnnotationNotice
	if warnInActions && r.out.inGitHubActions() {
		level = AnnotationWarning
	}
	if err := r.out.emitAnnotation(level, Annotation{Message: command + " skipped: " + reason}); err != nil {
		return err
	}
	return r.out.appendStepSummary(fmt.Sprintf("## %s\n\nSkipped: %s.\n", openapiSummaryTitle(command), markdownCell(reason)))
}

// openapiSummaryTitle is the job summary heading of command.
func openapiSummaryTitle(command string) string {
	switch command {
	case openapiCmdChangelog:
		return "OpenAPI changelog"
	case openapiCmdLint:
		return "OpenAPI lint"
	default:
		return "OpenAPI breaking changes"
	}
}

// noOpenapiSpecsError reports that the configured globs matched no spec.
func noOpenapiSpecsError(specs openapiSpecSettings) error {
	if specs.explicit {
		return fmt.Errorf("%w: %s matched no file with a top-level openapi or swagger key",
			errOpenapiNoSpecs, specs.source)
	}
	return fmt.Errorf("%w: %s matched no file with a top-level openapi or swagger key; set %s to globs "+
		"that match your specs", errOpenapiNoSpecs, specs.source, EnvOpenapiSpecs)
}

// repoFile is a configuration file (ruleset or ignore file) read from the
// repository.
type repoFile struct {
	// rel is the slash-separated path relative to the repository root.
	rel string

	// abs is the path passed to the tools.
	abs string

	// data is the content magex read and checked.
	data []byte
}

// resolveRepoFile resolves a file setting to a regular file inside the
// repository and reads it with ReadRegularFile, so a symlink in the
// repository cannot point a tool at a file elsewhere on the machine.
//
// A set value, relative to root or an absolute path inside it, must name a
// regular file: a missing file, a symlink, or a path outside the repository is
// a configuration error naming the setting. An empty value falls back to the
// first of defaults that exists at root; a default that is a symlink or not a
// regular file is skipped with a notice. found is false when nothing applies.
func (r *openapiRunner) resolveRepoFile(root, setting, value string, defaults ...string) (repoFile, bool, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		for _, name := range defaults {
			data, err := ReadRegularFile(root, name)
			switch {
			case err == nil:
				return repoFile{rel: name, abs: filepath.Join(root, name), data: data}, true, nil
			case isMissingPath(err):
				continue
			case errors.Is(err, ErrNotRegularFile):
				if noticeErr := r.notice("Ignoring %s: it is a symlink or not a regular file", name); noticeErr != nil {
					return repoFile{}, false, noticeErr
				}
			default:
				return repoFile{}, false, fmt.Errorf("read %s: %w", name, err)
			}
		}
		return repoFile{}, false, nil
	}

	rel, ok := settingPathInRepo(root, value)
	if !ok {
		return repoFile{}, false, fmt.Errorf("%w: %s=%q must be a file inside the repository", errOpenapiSetting, setting, value)
	}
	data, err := ReadRegularFile(root, rel)
	switch {
	case isMissingPath(err):
		return repoFile{}, false, fmt.Errorf("%w: %s=%q does not exist (relative paths start at the repository root)",
			errOpenapiSetting, setting, value)
	case errors.Is(err, ErrNotRegularFile):
		return repoFile{}, false, fmt.Errorf("%w: %s=%q is a symlink or not a regular file", errOpenapiSetting, setting, value)
	case err != nil:
		return repoFile{}, false, fmt.Errorf("%w: %s=%q: %w", errOpenapiSetting, setting, value, err)
	}
	return repoFile{rel: rel, abs: filepath.Join(root, filepath.FromSlash(rel)), data: data}, true, nil
}

// settingPathInRepo converts a file setting (relative to root, or absolute)
// to a slash-separated path relative to root. Symlinks in the value are not
// resolved; only root itself may be reached through a different symlink.
func settingPathInRepo(root, value string) (string, bool) {
	p := filepath.FromSlash(value)
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	if rel, ok := relativeInside(root, filepath.Clean(p)); ok {
		return rel, true
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", false
	}
	return relativeInside(realRoot, filepath.Clean(p))
}

// repoRelativePath converts a path reported by a tool (absolute, or relative
// to root) to a slash-separated path relative to root. It returns false when
// the path lies outside root.
func repoRelativePath(root, p string) (string, bool) {
	if strings.TrimSpace(p) == "" {
		return "", false
	}
	native := filepath.FromSlash(p)
	if !filepath.IsAbs(native) {
		native = filepath.Join(root, native)
	}
	if rel, ok := relativeInside(root, native); ok {
		return rel, true
	}

	// Tools may report a path through a different symlink than the root, such
	// as /tmp and /private/tmp on macOS; compare the resolved paths.
	realRoot, rootErr := filepath.EvalSymlinks(root)
	realPath, pathErr := filepath.EvalSymlinks(native)
	if rootErr != nil || pathErr != nil {
		return "", false
	}
	return relativeInside(realRoot, realPath)
}

// relativeInside returns p relative to root when p lies inside root.
func relativeInside(root, p string) (string, bool) {
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// markdownCell escapes text for a markdown table cell.
func markdownCell(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.ReplaceAll(s, "|", `\|`)
}

// markdownCodeCell renders s as inline code in a table cell: empty stays
// empty, pipes and newlines are escaped, and backticks become quotes.
func markdownCodeCell(s string) string {
	if s == "" {
		return ""
	}
	return "`" + strings.ReplaceAll(markdownCell(s), "`", "'") + "`"
}

// countNoun returns "1 change" or "2 changes".
func countNoun(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}
