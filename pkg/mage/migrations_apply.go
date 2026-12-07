package mage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/mrz1836/mage-x/pkg/common/env"
)

const (
	// migrationsApplyPrefix starts every migrations:apply progress line.
	migrationsApplyPrefix = "migrations:apply: "

	// migrateCleanupTimeout bounds dropping the scratch databases, which runs
	// on a context detached from the caller's so it still happens after a cancel.
	migrateCleanupTimeout = time.Minute

	// Phase names in output and the step summary.
	migratePhaseFresh   = "fresh"
	migratePhaseUpgrade = "upgrade"
	migratePhaseSchema  = "schema comparison"

	// migrateHEAD labels the checked-out revision in progress lines.
	migrateHEAD = "HEAD"

	// migrateCheckStep names the step that checks a scratch database.
	migrateCheckStep = "checking the scratch database"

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

	// reason is a short cause of a failure, such as "exit status 1".
	reason string

	// diff is the schema diff of a failed schema comparison.
	diff string

	// cleanupErr is a failure to remove the upgrade's temporary worktree
	// that did not fail the phase; it fails the run only when nothing else
	// does.
	cleanupErr error

	duration time.Duration
	err      error
}

// outcome renders the result for the summary, e.g. "passed", "skipped: no
// release tag found", or "failed while running MAGE_X_MIGRATE_COMMAND: exit
// status 1".
func (r migratePhaseResult) outcome() string {
	if r.status != migrateFailed {
		if r.detail != "" {
			return r.status + ": " + r.detail
		}
		return r.status
	}
	outcome := migrateFailed
	if r.detail != "" {
		outcome += " while " + r.detail
	}
	if r.reason != "" {
		outcome += ": " + r.reason
	}
	return outcome
}

// migrateCommandError is a failed run of MAGE_X_MIGRATE_COMMAND with a short
// reason for messages; the full error stays reachable through Unwrap.
type migrateCommandError struct {
	reason string
	err    error
}

// Error returns the short reason, e.g. "exit status 1".
func (e *migrateCommandError) Error() string { return e.reason }

// Unwrap returns the error RunConfiguredCommand reported.
func (e *migrateCommandError) Unwrap() error { return e.err }

// migratePhaseError is the error migrations:apply returns for a failed phase:
// one sentence naming the phase, the step, and the reason. It matches
// errMigratePhaseFailed and the underlying cause with errors.Is.
type migratePhaseError struct {
	msg   string
	cause error
}

// Error returns the sentence.
func (e *migratePhaseError) Error() string { return e.msg }

// Unwrap returns errMigratePhaseFailed and the phase's error.
func (e *migratePhaseError) Unwrap() []error { return []error{errMigratePhaseFailed, e.cause} }

// migratePlan is what migrations:apply resolves before it touches the database.
type migratePlan struct {
	// prefix is the working directory relative to the repository root, so the
	// command runs in the same subdirectory of the upgrade worktree.
	prefix string

	// upgradeRef is the upgrade starting point; "" skips the upgrade check
	// with skipNotice, summarized as skipDetail.
	upgradeRef string
	skipNotice string
	skipDetail string

	// skipWarning makes skipNotice a warning: the clone is shallow, so the
	// missing tag is probably missing history, not a missing release.
	skipWarning bool
}

// migrationsApplier carries the side-effecting dependencies of
// migrations:apply. newMigrationsApplier wires the real ones; tests construct
// it with fakes.
type migrationsApplier struct {
	loadPostgres  func() (PostgresConfig, error)
	dial          func(ctx context.Context, address string, timeout time.Duration) error
	createDB      func(ctx context.Context, cfg PostgresConfig, name string) error
	dropDB        func(ctx context.Context, cfg PostgresConfig, name string) error
	execSQL       func(ctx context.Context, cfg PostgresConfig, db string, r io.Reader) error
	countTables   func(ctx context.Context, cfg PostgresConfig, db string) (int, error)
	dumpSchema    func(ctx context.Context, cfg PostgresConfig, db string, exclude []string) (string, error)
	runCommand    func(ctx context.Context, cmd ConfiguredCommand) error
	pathPrefix    func(ctx context.Context) (string, error)
	resolveBase   func(ctx context.Context) (BaseRef, bool, error)
	resolveCommit func(ctx context.Context, ref string) (string, error)
	latestTag     func(ctx context.Context, ref string) (string, bool, error)
	isShallow     func(ctx context.Context) (bool, error)
	withWorktree  func(ctx context.Context, ref string, fn func(dir string) error) error
	stat          func(path string) (os.FileInfo, error)
	expandGlobs   func(root string, patterns []string) ([]string, error)
	now           func() time.Time

	// out receives progress and the command's stdout, emits notices, and
	// appends the step summary; stderr receives the command's stderr.
	out    actionsOutput
	stderr io.Writer
}

// newMigrationsApplier returns an applier that runs real commands.
func newMigrationsApplier() *migrationsApplier {
	ops := newPostgresOps()
	return &migrationsApplier{
		loadPostgres:  LoadPostgresConfig,
		dial:          probePostgres,
		createDB:      CreateDatabase,
		dropDB:        DropDatabase,
		execSQL:       ExecSQL,
		countTables:   ops.countUserTables,
		dumpSchema:    ops.dumpSchema,
		runCommand:    RunConfiguredCommand,
		pathPrefix:    gitPathPrefix,
		resolveBase:   ResolveBaseRef,
		resolveCommit: resolveCommit,
		latestTag:     LatestReleaseTag,
		isShallow:     isShallowRepository,
		withWorktree:  WithWorktree,
		stat:          os.Stat,
		expandGlobs:   ExpandGlobs,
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
	upgrade := a.upgradePhase(ctx, pg, cfg, plan, fresh, &scratch)
	results := []migratePhaseResult{fresh, upgrade, a.schemaPhase(ctx, pg, cfg, fresh, upgrade)}

	a.printSummary(results)
	summaryErr := a.out.appendStepSummary(migrationsApplySummary(results))

	// A worktree that could not be removed does not make a phase fail, but it
	// still fails the run when nothing else did, so it gets cleaned up.
	phasesErr := migratePhasesError(results)
	if phasesErr == nil && upgrade.cleanupErr != nil {
		phasesErr = fmt.Errorf("migrations:apply: every phase passed, but removing the worktree of %s failed: %w",
			plan.upgradeRef, upgrade.cleanupErr)
	}
	return errors.Join(phasesErr, summaryErr)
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
	head, err := a.resolveCommit(ctx, migrateHEAD)
	if err != nil {
		return migratePlan{}, fmt.Errorf("migrations:apply: resolve HEAD: %w", err)
	}
	plan := migratePlan{prefix: prefix}

	if cfg.baseRef != "" {
		commit, resolveErr := a.resolveCommit(ctx, cfg.baseRef)
		if resolveErr != nil {
			return migratePlan{}, fmt.Errorf("migrations:apply: %w: %s=%q: %w", errMigrateBaseRefNotFound, cfg.baseRefSetting, cfg.baseRef, resolveErr)
		}
		if commit == head {
			plan.skipNotice = fmt.Sprintf("%s%s=%s is HEAD itself, so there is nothing to upgrade from; skipping upgrade check",
				migrationsApplyPrefix, cfg.baseRefSetting, cfg.baseRef)
			plan.skipDetail = "the starting point is HEAD"
			return plan, nil
		}
		plan.upgradeRef = cfg.baseRef
		a.logf("upgrade check starts from %s (%s)", cfg.baseRef, cfg.baseRefSetting)
		return plan, nil
	}

	base, ok, err := a.resolveBase(ctx)
	if err != nil {
		return migratePlan{}, fmt.Errorf("migrations:apply: %w", err)
	}
	from, searchedFrom := head, migrateHEAD
	if ok {
		from, searchedFrom = base.Commit, base.String()
	}
	plan.skipNotice = fmt.Sprintf("%sno release tag found; skipping upgrade check (no vX.Y.Z tag below HEAD is reachable from %s; set %s to choose a starting point)",
		migrationsApplyPrefix, searchedFrom, EnvMigrateBaseRef)
	plan.skipDetail = "no release tag found"

	// A tag on HEAD itself (a release build, or a fresh local tag) would make
	// the upgrade check apply HEAD's migrations twice, so the search starts
	// below HEAD. A base other than HEAD is an ancestor, so no tag reachable
	// from it can point at HEAD.
	searchable := true
	if from == head {
		from, searchable = a.parentOfHEAD(ctx)
	}
	if searchable {
		tag, found, tagErr := a.latestTag(ctx, from)
		if tagErr != nil {
			return migratePlan{}, fmt.Errorf("migrations:apply: find the latest release tag: %w", tagErr)
		}
		if found {
			plan.upgradeRef = tag
			a.logf("upgrade check starts from %s, the latest release tag reachable from %s", tag, searchedFrom)
			return plan, nil
		}
	}

	// In a shallow clone, the parent of HEAD and the release tags are usually
	// just not fetched, which deserves a warning rather than a notice. When git
	// cannot tell, the plain notice stays.
	if shallow, shallowErr := a.isShallow(ctx); shallowErr == nil && shallow {
		plan.skipWarning = true
		plan.skipNotice = migrationsApplyPrefix + "no release tag found; skipping upgrade check: this is a shallow clone, so the " +
			"history and tags it needs are probably missing; fetch them, e.g. actions/checkout with fetch-depth: 0"
	}
	return plan, nil
}

// parentOfHEAD returns HEAD's first parent, or false when HEAD is a root
// commit, below which no release tag can exist.
func (a *migrationsApplier) parentOfHEAD(ctx context.Context) (string, bool) {
	parent, err := a.resolveCommit(ctx, migrateHEAD+"^")
	return parent, err == nil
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

// runFresh applies every migration to an empty database and checks that it
// created something.
func (a *migrationsApplier) runFresh(ctx context.Context, pg PostgresConfig, cfg migrateApplyConfig, scratch *[]string) migratePhaseResult {
	result := migratePhaseResult{name: migratePhaseFresh}
	a.heading("%s: every migration on an empty database (%s)", result.name, MigrateFreshDatabase)
	start := a.now()

	step := "preparing " + MigrateFreshDatabase
	baseline, err := a.recreate(ctx, pg, MigrateFreshDatabase, scratch)
	if err == nil {
		step = "running " + EnvMigrateCommand
		err = a.migrate(ctx, pg, cfg, pg.RepoRoot, migrateHEAD, MigrateFreshDatabase)
	}
	if err == nil {
		step = migrateCheckStep
		err = a.requireTables(ctx, pg, MigrateFreshDatabase, baseline, "")
	}
	recordMigrateErr(&result, step, err)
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
		if plan.skipWarning {
			a.warn(plan.skipNotice)
		} else {
			a.notice(plan.skipNotice)
		}
		return migratePhaseResult{name: migratePhaseUpgrade, status: migrateSkipped, detail: plan.skipDetail}
	}
	return a.runUpgrade(ctx, pg, cfg, plan, scratch)
}

// runUpgrade applies the migrations of plan.upgradeRef, then HEAD's, to one
// database, so HEAD's migrations are checked against the released schema.
//
// A release without migrations (MAGE_X_MIGRATION_PATHS matches nothing
// there, or the module directory did not exist yet) has nothing to upgrade
// from, so the phase is skipped with a notice. A failure to remove the
// worktree is warned about and kept in the result's cleanupErr when nothing
// else failed; a failed step carries it in its own error instead.
func (a *migrationsApplier) runUpgrade(ctx context.Context, pg PostgresConfig, cfg migrateApplyConfig, plan migratePlan,
	scratch *[]string,
) migratePhaseResult {
	ref := plan.upgradeRef
	result := migratePhaseResult{name: migratePhaseUpgrade + " from " + ref}
	a.heading("%s: the migrations of %s, then HEAD's, on one database (%s)", result.name, ref, MigrateUpgradeDatabase)
	start := a.now()

	// The callback reports its outcome through these variables and returns
	// nil, so the worktree error is only ever the checkout or its cleanup.
	var (
		checkedOut bool
		skip       string
		step       string
		stepErr    error
		baseline   int
	)
	worktreeErr := a.withWorktree(ctx, ref, func(dir string) error {
		checkedOut = true
		releaseDir := filepath.Join(dir, filepath.FromSlash(plan.prefix))
		if skip = a.releaseWithoutMigrations(releaseDir, ref, plan.prefix, cfg); skip == "" {
			step, baseline, stepErr = a.applyRelease(ctx, pg, cfg, releaseDir, ref, scratch)
		}
		return nil
	})
	if !checkedOut {
		recordMigrateErr(&result, "checking out "+ref, worktreeErr)
		return a.finish(result, start)
	}
	if worktreeErr != nil {
		a.warn(fmt.Sprintf("%scould not remove the temporary worktree of %s: %v", migrationsApplyPrefix, ref, worktreeErr))
	}
	switch {
	case stepErr != nil:
		a.recordWithCleanup(&result, step, stepErr, worktreeErr)
		return a.finish(result, start)
	case skip != "":
		a.notice(fmt.Sprintf("%s%s has no migrations to upgrade from (%s); skipping upgrade check", migrationsApplyPrefix, ref, skip))
		result.status, result.detail, result.cleanupErr = migrateSkipped, ref+" has no migrations", worktreeErr
		return result
	}

	a.logf("step 2/2: HEAD's migrations on top of %s", ref)
	step = "applying HEAD's migrations on top of " + ref
	err := a.migrate(ctx, pg, cfg, pg.RepoRoot, migrateHEAD, MigrateUpgradeDatabase)
	if err == nil {
		step = migrateCheckStep
		err = a.requireTables(ctx, pg, MigrateUpgradeDatabase, baseline, "")
	}
	if err != nil {
		a.recordWithCleanup(&result, step, err, worktreeErr)
		return a.finish(result, start)
	}
	result.cleanupErr = worktreeErr
	return a.finish(result, start)
}

// releaseWithoutMigrations returns why the release checked out at
// releaseDir has no migrations to upgrade from, or "" when it has some.
func (a *migrationsApplier) releaseWithoutMigrations(releaseDir, ref, prefix string, cfg migrateApplyConfig) string {
	if info, err := a.stat(releaseDir); err != nil || !info.IsDir() {
		return "its tree has no " + prefix + " directory"
	}
	files, err := a.expandGlobs(releaseDir, cfg.patterns)
	if err == nil && len(files) == 0 {
		return fmt.Sprintf("%s=%s matches no files at %s", EnvMigrationPaths, cfg.paths, ref)
	}
	return ""
}

// applyRelease is step 1 of the upgrade check: it prepares the upgrade
// database and runs the command at the release. It returns the step that
// failed, if any, and the table count of the empty database.
func (a *migrationsApplier) applyRelease(ctx context.Context, pg PostgresConfig, cfg migrateApplyConfig, releaseDir, ref string,
	scratch *[]string,
) (string, int, error) {
	baseline, err := a.recreate(ctx, pg, MigrateUpgradeDatabase, scratch)
	if err != nil {
		return "preparing " + MigrateUpgradeDatabase, 0, err
	}
	a.logf("step 1/2: the migrations of %s, from a temporary worktree", ref)
	if err = a.migrate(ctx, pg, cfg, releaseDir, ref, MigrateUpgradeDatabase); err != nil {
		return "applying the migrations of " + ref, 0, err
	}
	// Without this check, a release whose command ignores the URL would leave
	// the database empty and turn step 2 into a second fresh run.
	if err = a.requireTables(ctx, pg, MigrateUpgradeDatabase, baseline, ref); err != nil {
		return "checking the scratch database after " + ref, 0, err
	}
	return "", baseline, nil
}

// recordWithCleanup records a failed step and adds a worktree cleanup error,
// if any, to its reason and error.
func (a *migrationsApplier) recordWithCleanup(result *migratePhaseResult, step string, err, cleanupErr error) {
	recordMigrateErr(result, step, err)
	if cleanupErr != nil {
		result.reason += "; removing the temporary worktree also failed: " + cleanupErr.Error()
		result.err = errors.Join(result.err, cleanupErr)
	}
}

// schemaPhase compares the schemas the fresh and upgrade phases produced. A
// migration tool skips versions it already applied, so an edit to a released
// migration reaches the fresh database but not the upgraded one; the schemas
// then differ.
func (a *migrationsApplier) schemaPhase(ctx context.Context, pg PostgresConfig, cfg migrateApplyConfig,
	fresh, upgrade migratePhaseResult,
) migratePhaseResult {
	result := migratePhaseResult{name: migratePhaseSchema}
	switch {
	case fresh.err != nil || upgrade.err != nil:
		result.status, result.detail = migrateNotRun, "an earlier phase failed"
		return result
	case upgrade.status != migratePassed:
		result.status, result.detail = migrateSkipped, "the upgrade check did not run"
		return result
	case !cfg.schemaCompare:
		result.status, result.detail = migrateSkipped, EnvMigrateSchemaCompare+"=false"
		return result
	}

	a.heading("%s: the fresh and upgraded schemas must match", result.name)
	if len(cfg.schemaExclude) > 0 {
		a.logf("leaving out the migration tools' tables (%s): %s", EnvMigrateSchemaExclude, strings.Join(cfg.schemaExclude, ", "))
	}
	start := a.now()
	freshSchema, err := a.dumpSchema(ctx, pg, MigrateFreshDatabase, cfg.schemaExclude)
	var upgradedSchema string
	if err == nil {
		upgradedSchema, err = a.dumpSchema(ctx, pg, MigrateUpgradeDatabase, cfg.schemaExclude)
	}
	if errors.Is(err, errSchemaDumpUnavailable) {
		a.notice(fmt.Sprintf("%sskipping the schema comparison: %v", migrationsApplyPrefix, err))
		result.status, result.detail = migrateSkipped, "pg_dump is not available"
		return result
	}
	if err != nil {
		recordMigrateErr(&result, "dumping the schemas", err)
		return a.finish(result, start)
	}

	diff := unifiedDiff(normalizeSchemaDump(freshSchema), normalizeSchemaDump(upgradedSchema), MigrateFreshDatabase, MigrateUpgradeDatabase)
	if diff != "" {
		a.writeRepoText(diff)
		result.diff = diff
		recordMigrateErr(&result, "", fmt.Errorf("%w: a released migration was edited, or migrations were applied out of order (see the diff above)",
			errMigrateSchemaDiffers))
	}
	return a.finish(result, start)
}

// recordMigrateErr stores err, the step it happened in, and a short reason on
// result. A failed command contributes its short reason; any other error its
// message.
func recordMigrateErr(result *migratePhaseResult, step string, err error) {
	if err == nil {
		return
	}
	result.err, result.detail, result.reason = err, step, err.Error()
	var commandErr *migrateCommandError
	if errors.As(err, &commandErr) {
		result.reason = commandErr.reason
	}
}

// finish sets the outcome and duration of a phase and prints it.
func (a *migrationsApplier) finish(result migratePhaseResult, start time.Time) migratePhaseResult {
	result.duration = a.now().Sub(start)
	result.status = migratePassed
	if result.err != nil {
		result.status = migrateFailed
		a.logf("%s %s (after %s)", result.name, result.outcome(), formatMigrateDuration(result.duration))
		return result
	}
	a.logf("%s passed in %s", result.name, formatMigrateDuration(result.duration))
	return result
}

// recreate drops and creates a scratch database, recording it for cleanup
// first so a partly created database is dropped too. It creates
// MAGE_X_POSTGRES_EXTENSIONS in the new database, as postgres:up and
// postgres:setup do for the test database (the init SQL is not run: it may
// create tables, which would defeat the checks), and returns the database's
// table count at that point, the baseline requireTables compares against.
func (a *migrationsApplier) recreate(ctx context.Context, pg PostgresConfig, db string, scratch *[]string) (int, error) {
	*scratch = append(*scratch, db)
	if err := a.dropDB(ctx, pg, db); err != nil {
		return 0, err
	}
	if err := a.createDB(ctx, pg, db); err != nil {
		return 0, err
	}
	if len(pg.Extensions) > 0 {
		if err := a.execSQL(ctx, pg, db, strings.NewReader(createExtensionsSQL(pg.Extensions))); err != nil {
			return 0, fmt.Errorf("create %s in %s: %w", EnvPostgresExtensions, db, err)
		}
	}
	return a.countTables(ctx, pg, db)
}

// requireTables fails when db holds no more tables than when it was created
// (baseline: template1's tables and the extensions'), which means the
// migrate command did not use the scratch database's URL. rev names the
// release the command ran at, or is empty for HEAD.
func (a *migrationsApplier) requireTables(ctx context.Context, pg PostgresConfig, db string, baseline int, rev string) error {
	count, err := a.countTables(ctx, pg, db)
	if err != nil {
		return err
	}
	if count > baseline {
		return nil
	}
	if rev != "" {
		return fmt.Errorf("%w in %s when run at %s; %s must apply the migrations to the database whose URL is in $%s, at %s too",
			errMigrateNoTables, db, rev, EnvMigrateCommand, pg.URLEnv, rev)
	}
	return fmt.Errorf("%w in %s; %s must apply the migrations to the database whose URL is in $%s",
		errMigrateNoTables, db, EnvMigrateCommand, pg.URLEnv)
}

// migrate runs MAGE_X_MIGRATE_COMMAND in dir with the URL of db in the
// child's environment only; magex's own environment is never changed. The
// URL variable is also added to MAGE_X_ENV_PRESERVE (keeping any names
// already listed), so a nested magex or another env-file loader the command
// starts cannot replace the scratch URL with a value from .env or
// .github/env. In GitHub Actions the command's output, which can repeat
// migration SQL verbatim, is fenced with ::stop-commands:: (its stderr joins
// its stdout so the fence covers both). A failure comes back as a
// migrateCommandError with a short reason.
func (a *migrationsApplier) migrate(ctx context.Context, pg PostgresConfig, cfg migrateApplyConfig, dir, rev, db string) error {
	a.logf("running `%s` at %s in %s with %s set to database %s", cfg.command, rev, dir, pg.URLEnv, db)
	stdout, stderr := a.out.out, a.stderr
	if a.out.inGitHubActions() {
		token, err := a.out.heredocDelimiter(cfg.command)
		if err != nil {
			return fmt.Errorf("fence the output of %s: %w", EnvMigrateCommand, err)
		}
		output := &lineTrackingWriter{w: a.out.out}
		stdout, stderr = output, output
		a.printf("::stop-commands::%s\n", token)
		defer func() {
			// The resume command only counts at the start of a line.
			if output.midLine {
				a.printf("\n")
			}
			a.printf("::%s::\n", token)
		}()
	}
	err := a.runCommand(ctx, ConfiguredCommand{
		Setting: EnvMigrateCommand,
		Line:    cfg.command,
		Dir:     dir,
		Env: []string{
			pg.URLEnv + "=" + pg.URLForDB(db),
			env.EnvPreserve + "=" + appendToNameList(a.out.getenv(env.EnvPreserve), pg.URLEnv),
		},
		Timeout: cfg.timeout,
		Stdout:  stdout,
		Stderr:  stderr,
	})
	if err == nil {
		return nil
	}
	return &migrateCommandError{reason: migrateFailureReason(err, cfg.timeout), err: err}
}

// lineTrackingWriter forwards writes to w and remembers whether the output so
// far ends in the middle of a line. os/exec serializes writes when a
// command's stdout and stderr are the same writer.
type lineTrackingWriter struct {
	w       io.Writer
	midLine bool
}

// Write forwards p and records whether it ended a line.
func (l *lineTrackingWriter) Write(p []byte) (int, error) {
	n, err := l.w.Write(p)
	if n > 0 {
		l.midLine = p[n-1] != '\n'
	}
	if err != nil {
		return n, fmt.Errorf("write command output: %w", err)
	}
	return n, nil
}

// migrateFailureReason describes a failed command run in a few words: its
// exit status, a timeout, a cancel, or a missing executable.
func migrateFailureReason(err error, timeout time.Duration) string {
	var exitErr *osexec.ExitError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Sprintf("timed out after %s (raise %s)", timeout, EnvMigrateTimeout)
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.As(err, &exitErr) && exitErr.ExitCode() >= 0:
		return fmt.Sprintf("exit status %d", exitErr.ExitCode())
	case errors.As(err, &exitErr):
		return "killed by a signal"
	case errors.Is(err, osexec.ErrNotFound):
		return "executable not found"
	default:
		return err.Error()
	}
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

// migratePhasesError returns one sentence naming the failed phase, its step,
// and the reason, e.g. "migrations:apply: fresh failed while running
// MAGE_X_MIGRATE_COMMAND: exit status 1", or nil when no phase failed.
func migratePhasesError(results []migratePhaseResult) error {
	for _, r := range results {
		if r.err != nil {
			return &migratePhaseError{msg: migrationsApplyPrefix + r.name + " " + r.outcome(), cause: r.err}
		}
	}
	return nil
}

// migrationsApplySummary renders the step summary: a table of phase, result,
// and duration, followed by the schema diff when the schemas differ.
func migrationsApplySummary(results []migratePhaseResult) string {
	var b strings.Builder
	b.WriteString(migrationsApplySummaryHeading)
	b.WriteString("| Phase | Result | Duration |\n")
	b.WriteString("| --- | --- | --- |\n")
	var diff string
	for _, r := range results {
		fmt.Fprintf(&b, "| %s | %s | %s |\n", markdownTableCell(r.name), markdownTableCell(r.outcome()), migrateResultDuration(r))
		if r.diff != "" {
			diff = r.diff
		}
	}
	if diff != "" {
		b.WriteString("\n<details><summary>Schema differences (fresh vs upgraded)</summary>\n\n")
		b.WriteString(markdownCodeBlock("diff", diff))
		b.WriteString("\n</details>\n")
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

// warn writes a warning annotation; a failed write must not fail the check.
func (a *migrationsApplier) warn(msg string) {
	if err := a.out.emitAnnotation(AnnotationWarning, Annotation{Message: msg}); err != nil {
		a.logf("warning: %s", msg)
	}
}

// writeRepoText writes database-derived text, such as a schema diff, fenced
// in GitHub Actions (see fenceRepoText). If no fence token can be made, the
// text is left out; the step summary still has it.
func (a *migrationsApplier) writeRepoText(text string) {
	fenced, err := fenceRepoText(a.out, text)
	if err != nil {
		a.logf("not printing the schema diff: %v", err)
		return
	}
	a.printf("%s", fenced)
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
