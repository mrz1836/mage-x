package mage

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/magefile/mage/mg"

	"github.com/mrz1836/mage-x/pkg/mage/runtimectx"
)

// Migration settings, read from the environment by the migrations:* commands.
const (
	EnvMigrationPaths           = "MAGE_X_MIGRATION_PATHS"
	EnvMigrationLintChangedOnly = "MAGE_X_MIGRATION_LINT_CHANGED_ONLY"
	EnvSquawkConfig             = "MAGE_X_SQUAWK_CONFIG"
	EnvSquawkPGVersion          = "MAGE_X_SQUAWK_PG_VERSION"
	EnvMigrateCommand           = "MAGE_X_MIGRATE_COMMAND"
	EnvMigrateBaseRef           = "MAGE_X_MIGRATE_BASE_REF"
	EnvMigrateTimeout           = "MAGE_X_MIGRATE_TIMEOUT"
	EnvMigrateSchemaCompare     = "MAGE_X_MIGRATE_SCHEMA_COMPARE"
	EnvMigrateSchemaExclude     = "MAGE_X_MIGRATE_SCHEMA_EXCLUDE"
)

// DefaultMigrateSchemaExclude lists the bookkeeping tables of common migration
// tools, which the schema comparison leaves out: a tool upgrade may change
// their definition without any migration changing. golang-migrate, dbmate,
// and Rails use schema_migrations; goose goose_db_version; sql-migrate
// gorp_migrations; Atlas atlas_schema_revisions; Flyway flyway_schema_history;
// Diesel __diesel_schema_migrations; knex knex_migrations and
// knex_migrations_lock; and Laravel, TypeORM, and others migrations.
const DefaultMigrateSchemaExclude = "schema_migrations,goose_db_version,gorp_migrations,atlas_schema_revisions," +
	"flyway_schema_history,__diesel_schema_migrations,knex_migrations,knex_migrations_lock,migrations"

// Migration defaults.
const (
	DefaultMigrationPaths = "db/migrations/**/*.sql"
	DefaultMigrateTimeout = 10 * time.Minute
)

// Scratch databases migrations:apply creates on the configured server and
// drops again when it finishes.
const (
	MigrateFreshDatabase   = "magex_migrate_fresh"
	MigrateUpgradeDatabase = "magex_migrate_upgrade"
)

const (
	// minPostgresMajor and maxPostgresMajor bound the major versions taken
	// from an image tag. Anything outside is not a PostgreSQL version, such as
	// the 2.17 of timescale/timescaledb:2.17.2-pg17.
	minPostgresMajor = 9
	maxPostgresMajor = 99

	// migrateBaseParam is the migrations:apply parameter that overrides
	// MAGE_X_MIGRATE_BASE_REF.
	migrateBaseParam = "base"

	// squawkConfigFile is the config file squawk looks for from the working
	// directory upwards.
	squawkConfigFile = ".squawk.toml"

	// postgresImageRepository is the repository name of PostgreSQL images
	// whose tags are PostgreSQL versions.
	postgresImageRepository = "postgres"
)

// Static errors for the migrations namespace.
var (
	errMigrationsArg          = errors.New("invalid argument")
	errMigrationsNoFiles      = errors.New("no migration files found")
	errMigrationsFileInvalid  = errors.New("migration file cannot be linted")
	errMigrationsSquawkFailed = errors.New("squawk failed")
	errMigrationsViolations   = errors.New("squawk found problems in the migrations")
	errMigrateCommandMissing  = errors.New("no migrate command is configured")
	errMigratePostgresDown    = errors.New("PostgreSQL is not reachable")
	errMigratePhaseFailed     = errors.New("migration check failed")
	errMigrateBaseRefNotFound = errors.New("the upgrade starting point does not name a commit")
	errMigrateNoTables        = errors.New("the migrate command created no tables")
	errMigrateSchemaDiffers   = errors.New("fresh and upgraded schemas differ")
	errSchemaDumpUnavailable  = errors.New("pg_dump is not available")
	errPostgresQueryOutput    = errors.New("unexpected psql output")
)

var (
	// squawkPGVersionPattern matches what squawk's --pg-version accepts:
	// MAJOR[.MINOR[.PATCH]].
	squawkPGVersionPattern = regexp.MustCompile(`^[0-9]{1,3}(?:\.[0-9]{1,3}){0,2}$`)

	// squawkPGVersionKeyPattern matches a TOML line that sets pg_version,
	// with a bare or quoted key.
	squawkPGVersionKeyPattern = regexp.MustCompile(`^(?:pg_version|"pg_version"|'pg_version')\s*=`)

	// schemaExcludePattern matches a table pattern for pg_dump --exclude-table:
	// a table name, optionally schema-qualified, with the * and ? wildcards.
	schemaExcludePattern = regexp.MustCompile(`^[A-Za-z0-9_*?]{1,63}(?:\.[A-Za-z0-9_*?]{1,63})?$`)

	// postgresTagVersionPattern matches an image tag that starts with a
	// PostgreSQL version: 18, 18.7, 17.6-alpine, 16-bookworm.
	postgresTagVersionPattern = regexp.MustCompile(`^([0-9]{1,3})(?:\.([0-9]{1,3})(?:\.[0-9]{1,3})?)?(?:-[A-Za-z0-9_.-]+)?$`)
)

// Migrations namespace for checks of SQL migration files: squawk lint, and
// applying them to scratch PostgreSQL databases from scratch and as an upgrade
// from the last release.
type Migrations mg.Namespace

// Lint checks SQL migration files with squawk, the PostgreSQL migration linter.
//
// This function performs the following steps:
// - Expands MAGE_X_MIGRATION_PATHS; matching no files is a configuration error
// - Picks the files: those added or modified since the comparison base (see
// ResolveBaseRef) by default, every file with all=true or
// MAGE_X_MIGRATION_LINT_CHANGED_ONLY=false or when no base is known; with a
// base and nothing changed it passes with a notice
// - Prints the files, then runs the pinned squawk with JSON output, the
// MAGE_X_SQUAWK_CONFIG file, and --pg-version from MAGE_X_SQUAWK_PG_VERSION or
// the MAGE_X_POSTGRES_IMAGE tag
// - Prints every violation as file:line:col with its squawk/<rule> title, emits
// it as an error annotation in GitHub Actions, and appends a table to the step
// summary
//
// Parameters:
// - args: all=true to lint every migration file
//
// Returns:
// - nil when squawk finds nothing or nothing changed
// - An error for invalid settings, no matching files, an unsupported platform,
// a squawk failure, or any violation
//
// Side Effects:
// - Downloads squawk into the user cache directory on first use; writes to
// stdout and the GitHub Actions step summary
func (Migrations) Lint(args ...string) error {
	opts, err := parseMigrationsLintArgs(args)
	if err != nil {
		return err
	}
	root, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("migrations:lint: locate the working directory: %w", err)
	}
	cfg, err := loadMigrationsLintConfig(root)
	if err != nil {
		return err
	}
	return newMigrationsLinter(root).lint(runtimectx.Context(), cfg, opts)
}

// Apply checks that the migrations apply to a PostgreSQL server, both to an
// empty database and as an upgrade from the last release.
//
// This function performs the following steps:
// - Checks that the PostgreSQL server from the MAGE_X_POSTGRES_* settings is
// reachable
// - Fresh: recreates the magex_migrate_fresh database and runs
// MAGE_X_MIGRATE_COMMAND in the repository with the database URL in
// MAGE_X_POSTGRES_URL_ENV (default DATABASE_URL)
// - Upgrade: finds the starting point (base=, else MAGE_X_MIGRATE_BASE_REF, else
// the latest vX.Y.Z tag reachable from the comparison base or HEAD), recreates
// magex_migrate_upgrade, runs the command in a temporary worktree of that ref,
// then in the repository against the same database; without a tag it passes
// with a notice
// - Drops both scratch databases, also after a failure or cancellation
//
// Parameters:
// - args: fresh-only=true to skip the upgrade check; base=<ref> to choose its
// starting point
//
// Returns:
// - nil when every phase passes or is skipped
// - An error for invalid settings, an unreachable server, or a failed phase,
// naming the phase
//
// Side Effects:
// - Creates and drops databases, runs the configured command (no shell), adds
// and removes a git worktree, and writes to stdout and the step summary
func (Migrations) Apply(args ...string) error {
	opts, err := parseMigrationsApplyArgs(args)
	if err != nil {
		return err
	}
	cfg, err := loadMigrateApplyConfig(opts)
	if err != nil {
		return err
	}
	return newMigrationsApplier().apply(runtimectx.Context(), cfg)
}

// migrationsLintOptions are the parsed migrations:lint parameters.
type migrationsLintOptions struct {
	all bool
}

// parseMigrationsLintArgs reads all=<bool>; any other argument is an error.
func parseMigrationsLintArgs(args []string) (migrationsLintOptions, error) {
	var opts migrationsLintOptions
	for _, arg := range args {
		key, value, hasValue := strings.Cut(arg, "=")
		if strings.TrimSpace(key) != "all" {
			return migrationsLintOptions{}, fmt.Errorf("migrations:lint: %w %q; the only parameter is all=true", errMigrationsArg, arg)
		}
		all, err := parseBoolArg(value, hasValue)
		if err != nil {
			return migrationsLintOptions{}, fmt.Errorf("migrations:lint: %w all=%q; use all=true or all=false", errMigrationsArg, value)
		}
		opts.all = all
	}
	return opts, nil
}

// migrationsApplyOptions are the parsed migrations:apply parameters.
type migrationsApplyOptions struct {
	freshOnly bool
	base      string
}

// parseMigrationsApplyArgs reads fresh-only=<bool> and base=<ref>; any other
// argument is an error.
func parseMigrationsApplyArgs(args []string) (migrationsApplyOptions, error) {
	var opts migrationsApplyOptions
	for _, arg := range args {
		key, value, hasValue := strings.Cut(arg, "=")
		switch strings.TrimSpace(key) {
		case "fresh-only":
			freshOnly, err := parseBoolArg(value, hasValue)
			if err != nil {
				return migrationsApplyOptions{}, fmt.Errorf("migrations:apply: %w fresh-only=%q; use fresh-only=true or fresh-only=false",
					errMigrationsArg, value)
			}
			opts.freshOnly = freshOnly
		case migrateBaseParam:
			opts.base = strings.TrimSpace(value)
			if opts.base == "" {
				return migrationsApplyOptions{}, fmt.Errorf("migrations:apply: %w %q; base= needs a branch, tag, or commit, e.g. base=v1.2.0",
					errMigrationsArg, arg)
			}
		default:
			return migrationsApplyOptions{}, fmt.Errorf("migrations:apply: %w %q; the parameters are fresh-only=true and base=<ref>",
				errMigrationsArg, arg)
		}
	}
	return opts, nil
}

// migrationsLintConfig holds the validated migrations:lint settings.
type migrationsLintConfig struct {
	// paths is MAGE_X_MIGRATION_PATHS as given, for messages.
	paths string

	// patterns are the parsed globs, relative to the repository root.
	patterns []string

	// changedOnly limits linting to files changed since the comparison base.
	changedOnly bool

	// squawkConfig is the absolute path of MAGE_X_SQUAWK_CONFIG, or "" to let
	// squawk find .squawk.toml itself.
	squawkConfig string

	// pgVersion.value is passed as --pg-version; an empty value omits the flag.
	pgVersion squawkPGVersion

	// warnings are printed before linting, e.g. an underivable pg version.
	warnings []string
}

// squawkPGVersion is the PostgreSQL version squawk lints for and where it came from.
type squawkPGVersion struct {
	value  string
	source string
}

// loadMigrationsLintConfig reads and validates the migrations:lint settings,
// resolving MAGE_X_SQUAWK_CONFIG against root. It reports every invalid
// setting at once.
func loadMigrationsLintConfig(root string) (migrationsLintConfig, error) {
	cfg := migrationsLintConfig{paths: envSetting(EnvMigrationPaths, DefaultMigrationPaths)}
	var errs []error
	collect := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}

	patterns, err := ParseGlobList(cfg.paths)
	switch {
	case err != nil:
		collect(fmt.Errorf("%w: %s: %w", errEnvValueInvalid, EnvMigrationPaths, err))
	case len(patterns) == 0:
		collect(fmt.Errorf("%w: %s=%q lists no globs; use for example %s", errEnvValueInvalid, EnvMigrationPaths, cfg.paths, DefaultMigrationPaths))
	}
	cfg.patterns = patterns

	cfg.changedOnly, err = EnvBool(EnvMigrationLintChangedOnly, true)
	collect(err)
	cfg.squawkConfig, err = squawkConfigSetting(root)
	collect(err)

	var warning string
	cfg.pgVersion, warning, err = squawkPGVersionSetting(root, cfg.squawkConfig)
	collect(err)
	if warning != "" {
		cfg.warnings = append(cfg.warnings, warning)
	}

	if len(errs) > 0 {
		return migrationsLintConfig{}, fmt.Errorf("migrations:lint: %w", errors.Join(errs...))
	}
	return cfg, nil
}

// squawkConfigSetting reads MAGE_X_SQUAWK_CONFIG and returns its absolute
// path. Unset means "" so squawk looks for .squawk.toml itself; a set path
// that is not a regular file is an error.
func squawkConfigSetting(root string) (string, error) {
	raw := envSetting(EnvSquawkConfig, "")
	if raw == "" {
		return "", nil
	}
	path := filepath.FromSlash(raw)
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}

	info, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", fmt.Errorf("%w: %s=%q: %s does not exist (relative paths start at %s)",
			errEnvValueInvalid, EnvSquawkConfig, raw, path, root)
	case err != nil:
		return "", fmt.Errorf("%w: %s=%q: %w", errEnvValueInvalid, EnvSquawkConfig, raw, err)
	case !info.Mode().IsRegular():
		return "", fmt.Errorf("%w: %s=%q: %s is not a regular file", errEnvValueInvalid, EnvSquawkConfig, raw, path)
	}
	return path, nil
}

// squawkPGVersionSetting picks the PostgreSQL version squawk lints for, in
// this order:
// - MAGE_X_SQUAWK_PG_VERSION when set (validated): passed as --pg-version
// - pg_version in the effective squawk config (configPath, else the
// .squawk.toml squawk finds from root upwards): no flag, so the config's
// value applies
// - the tag of MAGE_X_POSTGRES_IMAGE, only for a postgres image (repository
// name postgres, such as postgres, library/postgres, or ghcr.io/org/postgres)
//
// When none applies it returns no version and a warning, so squawk runs
// without the flag and applies its own default.
func squawkPGVersionSetting(root, configPath string) (squawkPGVersion, string, error) {
	if explicit := envSetting(EnvSquawkPGVersion, ""); explicit != "" {
		if !squawkPGVersionPattern.MatchString(explicit) {
			return squawkPGVersion{}, "", fmt.Errorf("%w: %s=%q must be a PostgreSQL version such as 18 or 17.6",
				errEnvValueInvalid, EnvSquawkPGVersion, explicit)
		}
		return squawkPGVersion{value: explicit, source: EnvSquawkPGVersion}, "", nil
	}

	if configPath == "" {
		configPath = findSquawkConfig(root)
	}
	if configPath != "" {
		setsVersion, err := squawkConfigSetsPGVersion(configPath)
		if err != nil {
			return squawkPGVersion{}, "", err
		}
		if setsVersion {
			return squawkPGVersion{source: "pg_version in " + configPath}, "", nil
		}
	}

	image := envSetting(EnvPostgresImage, DefaultPostgresImage)
	if !isPostgresImage(image) {
		return squawkPGVersion{}, fmt.Sprintf("%s=%s is not a postgres image, so its tag does not tell the PostgreSQL version; linting without --pg-version (set %s, e.g. 18.7, or pg_version in .squawk.toml)",
			EnvPostgresImage, image, EnvSquawkPGVersion), nil
	}
	if version, ok := postgresVersionFromImage(image); ok {
		return squawkPGVersion{value: version, source: "the " + EnvPostgresImage + " tag"}, "", nil
	}
	return squawkPGVersion{}, fmt.Sprintf("%s=%s has no PostgreSQL version in its tag; linting without --pg-version (set %s, e.g. 18.7, or pg_version in .squawk.toml)",
		EnvPostgresImage, image, EnvSquawkPGVersion), nil
}

// findSquawkConfig returns the .squawk.toml squawk would use when run in
// root: the first one in root or a parent directory, or "" when there is none.
func findSquawkConfig(root string) string {
	for dir := root; ; {
		candidate := filepath.Join(dir, squawkConfigFile)
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// squawkConfigSetsPGVersion reports whether the squawk config at path sets
// the top-level pg_version key. It scans the TOML lines before the first
// table header, which is where squawk reads pg_version from.
func squawkConfigSetsPGVersion(path string) (bool, error) {
	data, err := os.ReadFile(path) //nolint:gosec // G304: the squawk config the user configured or squawk would read
	if err != nil {
		return false, fmt.Errorf("read squawk config %s: %w", path, err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") {
			return false, nil
		}
		if squawkPGVersionKeyPattern.MatchString(trimmed) {
			return true, nil
		}
	}
	return false, nil
}

// isPostgresImage reports whether an image reference names a postgres
// repository: its last path element is postgres, as in postgres:18,
// library/postgres, or ghcr.io/org/postgres:17. Other images, such as
// citusdata/citus:12.1, version their tags differently.
func isPostgresImage(image string) bool {
	ref, _, _ := strings.Cut(image, "@")
	repository, _, _ := strings.Cut(ref[strings.LastIndex(ref, "/")+1:], ":")
	return repository == postgresImageRepository
}

// postgresVersionFromImage returns the MAJOR.MINOR version in the tag of an
// image reference, e.g. 18.7 for postgres:18.7@sha256:<digest>, 18.0 for
// postgres:18, and 17.6 for postgres:17.6-alpine. It reports false for a
// reference without a tag (digest-only, or the implied latest) and for tags
// that do not start with a PostgreSQL version, such as latest or alpine.
// Callers check isPostgresImage first.
func postgresVersionFromImage(image string) (string, bool) {
	ref, _, _ := strings.Cut(image, "@")
	name := ref[strings.LastIndex(ref, "/")+1:]
	_, tag, hasTag := strings.Cut(name, ":")
	if !hasTag {
		return "", false
	}
	match := postgresTagVersionPattern.FindStringSubmatch(tag)
	if match == nil {
		return "", false
	}
	major, err := strconv.Atoi(match[1])
	if err != nil || major < minPostgresMajor || major > maxPostgresMajor {
		return "", false
	}
	minor := 0
	if match[2] != "" {
		if minor, err = strconv.Atoi(match[2]); err != nil {
			return "", false
		}
	}
	return strconv.Itoa(major) + "." + strconv.Itoa(minor), true
}

// migrateApplyConfig holds the validated migrations:apply settings.
type migrateApplyConfig struct {
	// command is MAGE_X_MIGRATE_COMMAND; it has passed ParseCommandLine.
	command string

	// timeout bounds each run of command.
	timeout time.Duration

	// baseRef is the explicit upgrade starting point, or "" to use the latest
	// release tag; baseRefSetting names where it came from for messages.
	baseRef        string
	baseRefSetting string

	// freshOnly skips the upgrade check.
	freshOnly bool

	// schemaCompare compares the fresh and upgraded schemas after both
	// phases pass (MAGE_X_MIGRATE_SCHEMA_COMPARE).
	schemaCompare bool

	// schemaExclude are the pg_dump --exclude-table patterns the schema
	// comparison leaves out (MAGE_X_MIGRATE_SCHEMA_EXCLUDE).
	schemaExclude []string

	// paths and patterns are MAGE_X_MIGRATION_PATHS: a release where they
	// match no file has no migrations to upgrade from.
	paths    string
	patterns []string
}

// schemaExcludeSetting reads MAGE_X_MIGRATE_SCHEMA_EXCLUDE. Unset means
// DefaultMigrateSchemaExclude; set but empty means nothing is excluded, which
// is why the variable is looked up rather than read with envSetting. A bare
// table name matches that table in every schema.
func schemaExcludeSetting() ([]string, error) {
	raw, set := os.LookupEnv(EnvMigrateSchemaExclude)
	if !set {
		raw = DefaultMigrateSchemaExclude
	}
	patterns := splitCommaList(raw)
	for _, pattern := range patterns {
		if !schemaExcludePattern.MatchString(pattern) {
			return nil, fmt.Errorf("%w: %s: %q must be a table name or schema.table, with * and ? as wildcards",
				errEnvValueInvalid, EnvMigrateSchemaExclude, pattern)
		}
	}
	return patterns, nil
}

// loadMigrateApplyConfig reads and validates the migrations:apply settings and
// parameters. It reports every invalid setting at once.
func loadMigrateApplyConfig(opts migrationsApplyOptions) (migrateApplyConfig, error) {
	cfg := migrateApplyConfig{
		command:        strings.TrimSpace(os.Getenv(EnvMigrateCommand)),
		freshOnly:      opts.freshOnly,
		baseRef:        opts.base,
		baseRefSetting: migrateBaseParam,
	}
	if cfg.baseRef == "" {
		cfg.baseRef, cfg.baseRefSetting = envSetting(EnvMigrateBaseRef, ""), EnvMigrateBaseRef
	}

	var errs []error
	if cfg.command == "" {
		errs = append(errs, fmt.Errorf("%w: set %s to the command that applies every pending migration to the database whose URL is in %s, for example %s=\"go run ./cmd/migrate up\"",
			errMigrateCommandMissing, EnvMigrateCommand, envSetting(EnvPostgresURLEnv, DefaultPostgresURLEnv), EnvMigrateCommand))
	} else if _, err := ParseCommandLine(cfg.command); err != nil {
		errs = append(errs, fmt.Errorf("%w: %s: %w", errEnvValueInvalid, EnvMigrateCommand, err))
	}

	timeout, err := envSecondsOrDuration(EnvMigrateTimeout, DefaultMigrateTimeout)
	switch {
	case err != nil:
		errs = append(errs, err)
	case timeout <= 0:
		errs = append(errs, fmt.Errorf("%w: %s must be greater than zero", errEnvValueInvalid, EnvMigrateTimeout))
	}
	cfg.timeout = timeout

	if cfg.schemaCompare, err = EnvBool(EnvMigrateSchemaCompare, true); err != nil {
		errs = append(errs, err)
	}
	if cfg.schemaExclude, err = schemaExcludeSetting(); err != nil {
		errs = append(errs, err)
	}

	cfg.paths = envSetting(EnvMigrationPaths, DefaultMigrationPaths)
	if cfg.patterns, err = ParseGlobList(cfg.paths); err != nil {
		errs = append(errs, fmt.Errorf("%w: %s: %w", errEnvValueInvalid, EnvMigrationPaths, err))
	}

	if cfg.baseRef != "" {
		if err = validateGitRef(cfg.baseRef); err != nil {
			errs = append(errs, fmt.Errorf("%w: %s: %w", errEnvValueInvalid, cfg.baseRefSetting, err))
		}
	}

	if len(errs) > 0 {
		return migrateApplyConfig{}, fmt.Errorf("migrations:apply: %w", errors.Join(errs...))
	}
	return cfg, nil
}
