package mage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// migrationsApplyPrefix starts every migrations:apply progress line.
	migrationsApplyPrefix = "migrations:apply: "

	// migrateCleanupTimeout bounds dropping the scratch databases, which runs
	// on a context detached from the caller's so it still happens after a cancel.
	migrateCleanupTimeout = time.Minute

	// migratePhaseFresh and migratePhaseUpgrade name the phases in output.
	migratePhaseFresh   = "fresh"
	migratePhaseUpgrade = "upgrade"

	// migrateHEAD labels the checked-out revision in progress lines.
	migrateHEAD = "HEAD"

	// migrationsApplySummaryHeading starts the migrations:apply step summary.
	migrationsApplySummaryHeading = "### Migration apply\n\n"
)

// Phase outcomes in output and the step summary.
const (
	migratePassed  = "passed"
	migrateFailed  = "failed"
	migrateSkipped = "skipped"
	migrateNotRun  = "not run"
)

// migratePhaseResult is the outcome of one migrations:apply phase.
type migratePhaseResult struct {
	name   string
	status string

	// detail says why a phase was skipped or not run, or which step failed.
	detail string

	duration time.Duration
	err      error
}

// migratePlan is what migrations:apply resolves before it touches the database.
type migratePlan struct {
	// prefix is the working directory relative to the repository root, so the
	// command runs in the same subdirectory of the upgrade worktree.
	prefix string

	// upgradeRef is the upgrade starting point; "" skips the upgrade check.
	upgradeRef string

	// searchedFrom describes where the release tag was looked for.
	searchedFrom string
}

// migrationsApplier carries the side-effecting dependencies of
// migrations:apply. newMigrationsApplier wires the real ones; tests construct
// it with fakes.
type migrationsApplier struct {
	loadPostgres  func() (PostgresConfig, error)
	dial          func(ctx context.Context, address string, timeout time.Duration) error
	createDB      func(ctx context.Context, cfg PostgresConfig, name string) error
	dropDB        func(ctx context.Context, cfg PostgresConfig, name string) error
	runCommand    func(ctx context.Context, cmd ConfiguredCommand) error
	pathPrefix    func(ctx context.Context) (string, error)
	resolveBase   func(ctx context.Context) (BaseRef, bool, error)
	resolveCommit func(ctx context.Context, ref string) (string, error)
	latestTag     func(ctx context.Context, ref string) (string, bool, error)
	withWorktree  func(ctx context.Context, ref string, fn func(dir string) error) error
	now           func() time.Time

	// out receives progress and the command's stdout, emits notices, and
	// appends the step summary; stderr receives the command's stderr.
	out    actionsOutput
	stderr io.Writer
}

// newMigrationsApplier returns an applier that runs real commands.
func newMigrationsApplier() *migrationsApplier {
	return &migrationsApplier{
		loadPostgres:  LoadPostgresConfig,
		dial:          probePostgres,
		createDB:      CreateDatabase,
		dropDB:        DropDatabase,
		runCommand:    RunConfiguredCommand,
		pathPrefix:    gitPathPrefix,
		resolveBase:   ResolveBaseRef,
		resolveCommit: resolveCommit,
		latestTag:     LatestReleaseTag,
		withWorktree:  WithWorktree,
		now:           time.Now,
		out:           defaultActionsOutput(),
		stderr:        os.Stderr,
	}
}

// apply implements migrations:apply.
func (a *migrationsApplier) apply(ctx context.Context, cfg migrateApplyConfig) (err error) {
	pg, err := a.loadPostgres()
	if err != nil {
		return fmt.Errorf("migrations:apply: %w", err)
	}
	plan, err := a.plan(ctx, cfg)
	if err != nil {
		return err
	}
	if err = a.checkReachable(ctx, pg); err != nil {
		return err
	}

	// Registered before any database exists, so the scratch databases are
	// dropped whether the phases pass, fail, panic, or are canceled.
	var scratch []string
	defer func() {
		if cleanupErr := a.dropScratch(ctx, pg, scratch); cleanupErr != nil {
			err = errors.Join(err, cleanupErr)
		}
	}()

	fresh := a.runFresh(ctx, pg, cfg, &scratch)
	results := []migratePhaseResult{fresh, a.upgradePhase(ctx, pg, cfg, plan, fresh, &scratch)}

	a.printSummary(results)
	summaryErr := a.out.appendStepSummary(migrationsApplySummary(results))
	return errors.Join(migratePhasesError(results), summaryErr)
}

// plan resolves the repository prefix and the upgrade starting point, so a
// bad setting fails before any database work.
func (a *migrationsApplier) plan(ctx context.Context, cfg migrateApplyConfig) (migratePlan, error) {
	if cfg.freshOnly {
		return migratePlan{}, nil
	}
	prefix, err := a.pathPrefix(ctx)
	if err != nil {
		return migratePlan{}, fmt.Errorf("migrations:apply: the upgrade check needs a git repository (fresh-only=true skips it): %w", err)
	}
	plan := migratePlan{prefix: prefix}

	if cfg.baseRef != "" {
		if _, err = a.resolveCommit(ctx, cfg.baseRef); err != nil {
			return migratePlan{}, fmt.Errorf("migrations:apply: %w: %s=%q: %w", errMigrateBaseRefNotFound, cfg.baseRefSetting, cfg.baseRef, err)
		}
		plan.upgradeRef = cfg.baseRef
		a.logf("upgrade check starts from %s (%s)", cfg.baseRef, cfg.baseRefSetting)
		return plan, nil
	}

	base, ok, err := a.resolveBase(ctx)
	if err != nil {
		return migratePlan{}, fmt.Errorf("migrations:apply: %w", err)
	}
	from := migrateHEAD
	plan.searchedFrom = migrateHEAD
	if ok {
		from, plan.searchedFrom = base.Commit, base.String()
	}
	tag, found, err := a.latestTag(ctx, from)
	if err != nil {
		return migratePlan{}, fmt.Errorf("migrations:apply: find the latest release tag: %w", err)
	}
	if found {
		plan.upgradeRef = tag
		a.logf("upgrade check starts from %s, the latest release tag reachable from %s", tag, plan.searchedFrom)
	}
	return plan, nil
}

// checkReachable fails fast, with a hint, when nothing listens on the
// configured PostgreSQL address.
func (a *migrationsApplier) checkReachable(ctx context.Context, pg PostgresConfig) error {
	if err := a.dial(ctx, pg.Address(), pg.HealthTimeout); err != nil {
		return fmt.Errorf("migrations:apply: %w at %s (%w); start it with `magex postgres:up` locally, or enable the PostgreSQL service container in CI and set %s to the port it publishes",
			errMigratePostgresDown, pg.Address(), err, EnvPostgresPort)
	}
	return nil
}

// runFresh applies every migration to an empty database.
func (a *migrationsApplier) runFresh(ctx context.Context, pg PostgresConfig, cfg migrateApplyConfig, scratch *[]string) migratePhaseResult {
	result := migratePhaseResult{name: migratePhaseFresh}
	a.heading("%s: every migration on an empty database (%s)", result.name, MigrateFreshDatabase)
	start := a.now()

	step := "preparing " + MigrateFreshDatabase
	err := a.recreate(ctx, pg, MigrateFreshDatabase, scratch)
	if err == nil {
		step = "running " + EnvMigrateCommand
		err = a.migrate(ctx, pg, cfg, pg.RepoRoot, migrateHEAD, MigrateFreshDatabase)
	}
	a.recordErr(&result, step, err)
	return a.finish(result, start)
}

// upgradePhase runs the upgrade check unless the fresh phase failed, it was
// turned off, or there is no starting point.
func (a *migrationsApplier) upgradePhase(ctx context.Context, pg PostgresConfig, cfg migrateApplyConfig, plan migratePlan,
	fresh migratePhaseResult, scratch *[]string,
) migratePhaseResult {
	switch {
	case fresh.err != nil:
		return migratePhaseResult{name: migratePhaseUpgrade, status: migrateNotRun, detail: "the fresh phase failed"}
	case cfg.freshOnly:
		return migratePhaseResult{name: migratePhaseUpgrade, status: migrateSkipped, detail: "fresh-only=true"}
	case plan.upgradeRef == "":
		a.notice(fmt.Sprintf("%sno release tag found; skipping upgrade check (no vX.Y.Z tag is reachable from %s; set %s to choose a starting point)",
			migrationsApplyPrefix, plan.searchedFrom, EnvMigrateBaseRef))
		return migratePhaseResult{name: migratePhaseUpgrade, status: migrateSkipped, detail: "no release tag found"}
	}
	return a.runUpgrade(ctx, pg, cfg, plan, scratch)
}

// runUpgrade applies the migrations of plan.upgradeRef, then HEAD's, to one
// database, so HEAD's migrations are checked against the released schema.
func (a *migrationsApplier) runUpgrade(ctx context.Context, pg PostgresConfig, cfg migrateApplyConfig, plan migratePlan,
	scratch *[]string,
) migratePhaseResult {
	ref := plan.upgradeRef
	result := migratePhaseResult{name: migratePhaseUpgrade + " from " + ref}
	a.heading("%s: the migrations of %s, then HEAD's, on one database (%s)", result.name, ref, MigrateUpgradeDatabase)
	start := a.now()

	if a.recordErr(&result, "preparing "+MigrateUpgradeDatabase, a.recreate(ctx, pg, MigrateUpgradeDatabase, scratch)) {
		return a.finish(result, start)
	}

	var ran bool
	var oldErr error
	err := a.withWorktree(ctx, ref, func(dir string) error {
		ran = true
		a.logf("step 1/2: the migrations of %s, from a temporary worktree", ref)
		oldErr = a.migrate(ctx, pg, cfg, filepath.Join(dir, filepath.FromSlash(plan.prefix)), ref, MigrateUpgradeDatabase)
		return oldErr
	})
	switch {
	case !ran:
		a.recordErr(&result, "checking out "+ref, err)
	case oldErr != nil:
		a.recordErr(&result, "applying the migrations of "+ref, err)
	case err != nil:
		a.recordErr(&result, "removing the worktree of "+ref, err)
	default:
		a.logf("step 2/2: HEAD's migrations on top of %s", ref)
		a.recordErr(&result, "applying HEAD's migrations on top of "+ref,
			a.migrate(ctx, pg, cfg, pg.RepoRoot, migrateHEAD, MigrateUpgradeDatabase))
	}
	return a.finish(result, start)
}

// recordErr stores err and the step it happened in on result, and reports
// whether err is non-nil.
func (a *migrationsApplier) recordErr(result *migratePhaseResult, step string, err error) bool {
	if err == nil {
		return false
	}
	result.err, result.detail = err, step
	return true
}

// finish sets the outcome and duration of a phase and prints it.
func (a *migrationsApplier) finish(result migratePhaseResult, start time.Time) migratePhaseResult {
	result.duration = a.now().Sub(start)
	result.status = migratePassed
	if result.err != nil {
		result.status = migrateFailed
		a.logf("%s failed after %s while %s", result.name, formatMigrateDuration(result.duration), result.detail)
		return result
	}
	a.logf("%s passed in %s", result.name, formatMigrateDuration(result.duration))
	return result
}

// recreate drops and creates a scratch database, recording it for cleanup
// first so a partly created database is dropped too.
func (a *migrationsApplier) recreate(ctx context.Context, pg PostgresConfig, db string, scratch *[]string) error {
	*scratch = append(*scratch, db)
	if err := a.dropDB(ctx, pg, db); err != nil {
		return err
	}
	return a.createDB(ctx, pg, db)
}

// migrate runs MAGE_X_MIGRATE_COMMAND in dir with the URL of db in the
// child's environment only; magex's own environment is never changed.
func (a *migrationsApplier) migrate(ctx context.Context, pg PostgresConfig, cfg migrateApplyConfig, dir, rev, db string) error {
	a.logf("running `%s` at %s in %s with %s set to database %s", cfg.command, rev, dir, pg.URLEnv, db)
	return a.runCommand(ctx, ConfiguredCommand{
		Setting: EnvMigrateCommand,
		Line:    cfg.command,
		Dir:     dir,
		Env:     []string{pg.URLEnv + "=" + pg.URLForDB(db)},
		Timeout: cfg.timeout,
		Stdout:  a.out.out,
		Stderr:  a.stderr,
	})
}

// dropScratch drops the scratch databases on a context detached from ctx, so
// it still runs after a cancel.
func (a *migrationsApplier) dropScratch(ctx context.Context, pg PostgresConfig, names []string) error {
	if len(names) == 0 {
		return nil
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), migrateCleanupTimeout)
	defer cancel()

	var errs []error
	for _, name := range names {
		if err := a.dropDB(cleanupCtx, pg, name); err != nil {
			errs = append(errs, fmt.Errorf("migrations:apply: cleanup: %w", err))
		}
	}
	if len(errs) == 0 {
		a.logf("dropped scratch database(s) %s", strings.Join(names, ", "))
	}
	return errors.Join(errs...)
}

// printSummary writes one aligned line per phase.
func (a *migrationsApplier) printSummary(results []migratePhaseResult) {
	width := len("Phase")
	for _, r := range results {
		width = max(width, len(r.name))
	}
	a.printf("\n%s%-*s  %-8s  %s\n", migrationsApplyPrefix, width, "Phase", "Result", "Duration")
	for _, r := range results {
		a.printf("%s%-*s  %-8s  %s\n", migrationsApplyPrefix, width, r.name, r.status, migrateResultDuration(r))
	}
}

// migratePhasesError returns an error naming the failed phase, or nil.
func migratePhasesError(results []migratePhaseResult) error {
	for _, r := range results {
		if r.err != nil {
			return fmt.Errorf("migrations:apply: %w: %s failed while %s: %w", errMigratePhaseFailed, r.name, r.detail, r.err)
		}
	}
	return nil
}

// migrationsApplySummary renders the step summary table: phase, result, duration.
func migrationsApplySummary(results []migratePhaseResult) string {
	var b strings.Builder
	b.WriteString(migrationsApplySummaryHeading)
	b.WriteString("| Phase | Result | Duration |\n")
	b.WriteString("| --- | --- | --- |\n")
	for _, r := range results {
		outcome := r.status
		if r.detail != "" {
			outcome += ": " + r.detail
		}
		fmt.Fprintf(&b, "| %s | %s | %s |\n", markdownTableCell(r.name), markdownTableCell(outcome), migrateResultDuration(r))
	}
	return b.String()
}

// migrateResultDuration is a phase's duration for output, or "-" when it did not run.
func migrateResultDuration(r migratePhaseResult) string {
	if r.status == migrateSkipped || r.status == migrateNotRun {
		return "-"
	}
	return formatMigrateDuration(r.duration)
}

// formatMigrateDuration rounds d to milliseconds for output.
func formatMigrateDuration(d time.Duration) string {
	return d.Round(time.Millisecond).String()
}

// heading writes a phase heading.
func (a *migrationsApplier) heading(format string, args ...any) {
	a.printf("\n%s=== %s ===\n", migrationsApplyPrefix, fmt.Sprintf(format, args...))
}

// notice writes a notice annotation; a failed write must not fail the check.
func (a *migrationsApplier) notice(msg string) {
	if err := a.out.emitAnnotation(AnnotationNotice, Annotation{Message: msg}); err != nil {
		a.logf("%s", msg)
	}
}

// logf writes one progress line prefixed with migrations:apply.
func (a *migrationsApplier) logf(format string, args ...any) {
	a.printf(migrationsApplyPrefix+format+"\n", args...)
}

// printf writes progress to the output; a failed write must not fail the check.
func (a *migrationsApplier) printf(format string, args ...any) {
	if _, err := fmt.Fprintf(a.out.out, format, args...); err != nil {
		return
	}
}
