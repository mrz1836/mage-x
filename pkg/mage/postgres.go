package mage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/magefile/mage/mg"

	"github.com/mrz1836/mage-x/pkg/exec"
	"github.com/mrz1836/mage-x/pkg/mage/runtimectx"
)

// Postgres settings, read from the environment by LoadPostgresConfig.
const (
	EnvPostgresImage          = "MAGE_X_POSTGRES_IMAGE"
	EnvPostgresDB             = "MAGE_X_POSTGRES_DB"
	EnvPostgresUser           = "MAGE_X_POSTGRES_USER"
	EnvPostgresPassword       = "MAGE_X_POSTGRES_PASSWORD" //nolint:gosec // G101: an environment variable name, not a credential
	EnvPostgresPort           = "MAGE_X_POSTGRES_PORT"
	EnvPostgresExtensions     = "MAGE_X_POSTGRES_EXTENSIONS"
	EnvPostgresInitSQL        = "MAGE_X_POSTGRES_INIT_SQL"
	EnvPostgresInitDBArgs     = "MAGE_X_POSTGRES_INITDB_ARGS"
	EnvPostgresURLEnv         = "MAGE_X_POSTGRES_URL_ENV"
	EnvPostgresHealthRetries  = "MAGE_X_POSTGRES_HEALTH_RETRIES"
	EnvPostgresHealthInterval = "MAGE_X_POSTGRES_HEALTH_INTERVAL"
	EnvPostgresHealthTimeout  = "MAGE_X_POSTGRES_HEALTH_TIMEOUT"
	EnvPostgresContainer      = "MAGE_X_POSTGRES_CONTAINER"
)

// Postgres defaults. DefaultPostgresPassword is a fixed credential for a
// disposable test database that only listens on 127.0.0.1; it is not a secret.
const (
	DefaultPostgresImage          = "postgres:18.7@sha256:64c8b0d31e4ab6ea665e8426ea406a94bf52de3c05b3a4a8bf713704eefa9328"
	DefaultPostgresDB             = "test"
	DefaultPostgresUser           = "test"
	DefaultPostgresPassword       = "test"
	DefaultPostgresPort           = 5432
	DefaultPostgresURLEnv         = "DATABASE_URL"
	DefaultPostgresHealthRetries  = 10
	DefaultPostgresHealthInterval = 2 * time.Second
	DefaultPostgresHealthTimeout  = 5 * time.Second
)

// PostgresHost is the only address the postgres:* commands use: postgres:up
// publishes the container's port on it and nowhere else.
const PostgresHost = "127.0.0.1"

const (
	// postgresContainerPrefix starts the name of every container postgres:up runs.
	postgresContainerPrefix = "magex-pg-"

	// postgresContainerHashLength is how many hex digits of the repository
	// root's sha256 the container name carries.
	postgresContainerHashLength = 12

	// postgresFingerprintLength is how many hex digits of the settings hash
	// the config label carries.
	postgresFingerprintLength = 16

	// postgresMaxNameLength is PostgreSQL's identifier limit (NAMEDATALEN - 1).
	postgresMaxNameLength = 63

	// postgresMaxImageLength caps MAGE_X_POSTGRES_IMAGE.
	postgresMaxImageLength = 512

	// postgresMaxContainerLength caps MAGE_X_POSTGRES_CONTAINER.
	postgresMaxContainerLength = 128

	// postgresMaxHealthRetries caps MAGE_X_POSTGRES_HEALTH_RETRIES.
	postgresMaxHealthRetries = 1000

	// postgresMaxPort is the highest TCP port.
	postgresMaxPort = 65535

	// postgresMaxDurationSeconds caps health durations given as bare seconds (one day).
	postgresMaxDurationSeconds = 86400

	// postgresDefaultTestTarget is the magex target postgres:test runs.
	postgresDefaultTestTarget = "test"
)

// Static errors for the postgres namespace.
var (
	errPostgresDockerMissing     = errors.New("docker is not installed or not on PATH")
	errPostgresDockerDaemon      = errors.New("the Docker daemon is not running or not reachable")
	errPostgresPortInUse         = errors.New("the PostgreSQL host port is already in use")
	errPostgresNotReady          = errors.New("PostgreSQL did not become ready")
	errPostgresNoSQLClient       = errors.New("no way to run SQL against PostgreSQL")
	errPostgresForeignContainer  = errors.New("a container with the postgres:up name exists but was not created by magex")
	errPostgresInspect           = errors.New("unexpected docker inspect output")
	errPostgresIdentifier        = errors.New("invalid PostgreSQL identifier")
	errPostgresProtectedDB       = errors.New("refusing to drop a database magex depends on")
	errPostgresSQLReaderNil      = errors.New("SQL reader is nil")
	errPostgresTestArg           = errors.New("invalid postgres:test argument")
	errPostgresTestNested        = errors.New("postgres:test must not run inside postgres:test")
	errPostgresArgRejected       = errors.New("command argument rejected")
	errPostgresNameConflict      = errors.New("another container took the postgres:up name")
	errPostgresContainerReplaced = errors.New("the postgres:up container was replaced while magex worked on it")
	errPostgresProbe             = errors.New("no PostgreSQL server answered")
)

var (
	// postgresImagePattern matches an image reference:
	// [domain[:port]/]path[:tag][@sha256:<64 hex>], following the
	// distribution reference grammar.
	postgresImagePattern = regexp.MustCompile(
		`^(?:(?:[a-zA-Z0-9]|[a-zA-Z0-9][a-zA-Z0-9-]*[a-zA-Z0-9])(?:\.(?:[a-zA-Z0-9]|[a-zA-Z0-9][a-zA-Z0-9-]*[a-zA-Z0-9]))*(?::[0-9]+)?/)?` +
			`[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*(?:/[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*)*` +
			`(?::[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?` +
			`(?:@sha256:[a-f0-9]{64})?$`,
	)

	// postgresNamePattern matches database and role names: they appear in
	// argv, URLs, and quoted SQL, so they are kept to plain characters.
	postgresNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)

	// postgresExtensionPattern matches extension names. It allows "-" on top of
	// a lowercase identifier so contrib extensions such as uuid-ossp work; the
	// name is always double-quoted in SQL.
	postgresExtensionPattern = regexp.MustCompile(`^[a-z_][a-z0-9_-]*$`)

	// postgresIdentifierPattern matches scratch database names for
	// CreateDatabase and DropDatabase.
	postgresIdentifierPattern = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

	// dockerContainerPattern matches a container name or id.
	dockerContainerPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

	// postgresTestTargetPattern matches the magex test targets postgres:test runs.
	postgresTestTargetPattern = regexp.MustCompile(`^test(:[A-Za-z][A-Za-z0-9]*)?$`)
)

// Postgres namespace for disposable PostgreSQL databases used by tests.
type Postgres mg.Namespace

// PostgresConfig holds the postgres:* settings. LoadPostgresConfig fills it
// from the MAGE_X_POSTGRES_* environment variables and validates every field,
// so the helpers that take a PostgresConfig can trust its values.
type PostgresConfig struct {
	// Image is the container image postgres:up runs (MAGE_X_POSTGRES_IMAGE).
	Image string

	// Database, User, and Password are the database the tests use and the
	// role that owns it. Password is a fixed test credential, not a secret:
	// the database is disposable and only listens on 127.0.0.1.
	Database string
	User     string
	Password string

	// Port is the host port PostgreSQL listens on at 127.0.0.1.
	Port int

	// Extensions are created with CREATE EXTENSION IF NOT EXISTS, in order.
	Extensions []string

	// InitSQL lists SQL files, slash-separated and relative to RepoRoot, that
	// run in order after the extensions are created.
	InitSQL []string

	// InitDBArgs is passed to the postgres:up container as POSTGRES_INITDB_ARGS.
	InitDBArgs string

	// URLEnv names the environment variable that receives the database URL.
	URLEnv string

	// HealthRetries, HealthInterval, and HealthTimeout bound the readiness
	// wait: up to HealthRetries checks, HealthInterval apart, each limited to
	// HealthTimeout.
	HealthRetries  int
	HealthInterval time.Duration
	HealthTimeout  time.Duration

	// Container is an existing container to run pg_isready and psql in with
	// docker exec (MAGE_X_POSTGRES_CONTAINER), e.g. a GitHub Actions service
	// container. Empty when not configured.
	Container string

	// RepoRoot is the absolute directory magex runs in. It names the
	// postgres:up container and anchors InitSQL.
	RepoRoot string
}

// LoadPostgresConfig reads and validates the MAGE_X_POSTGRES_* settings.
//
// Every setting is optional; unset or blank values take the defaults:
// MAGE_X_POSTGRES_IMAGE (DefaultPostgresImage), MAGE_X_POSTGRES_DB, _USER, and
// _PASSWORD ("test"), MAGE_X_POSTGRES_PORT (5432), MAGE_X_POSTGRES_URL_ENV
// (DATABASE_URL), MAGE_X_POSTGRES_HEALTH_RETRIES (10), _HEALTH_INTERVAL (2s),
// and _HEALTH_TIMEOUT (5s). The two durations take whole seconds ("2") or a
// Go duration ("2s", "500ms"). MAGE_X_POSTGRES_EXTENSIONS and
// MAGE_X_POSTGRES_INIT_SQL are comma-separated lists.
//
// Returns:
// - The configuration, with RepoRoot set to the absolute working directory
// - An error naming every invalid setting: a malformed image reference, a
// port outside 1-65535, an invalid database, user, extension, container, or
// variable name, an init SQL path that is not a regular file inside the
// repository, or an invalid number or duration
//
// Notes:
// - magex treats the directory it runs in as the repository root, as every
// other magex command does
func LoadPostgresConfig() (PostgresConfig, error) {
	wd, err := os.Getwd()
	if err != nil {
		return PostgresConfig{}, fmt.Errorf("postgres: locate the working directory: %w", err)
	}
	return loadPostgresConfig(wd)
}

// loadPostgresConfig implements LoadPostgresConfig for the repository at dir.
func loadPostgresConfig(dir string) (PostgresConfig, error) {
	root, err := filepath.Abs(dir)
	if err != nil {
		return PostgresConfig{}, fmt.Errorf("postgres: resolve %s: %w", dir, err)
	}
	// Resolve symlinks so /tmp/repo and /private/tmp/repo name one container.
	if resolved, evalErr := filepath.EvalSymlinks(root); evalErr == nil {
		root = resolved
	}

	cfg := PostgresConfig{
		RepoRoot:   root,
		InitDBArgs: strings.TrimSpace(os.Getenv(EnvPostgresInitDBArgs)),
		Password:   os.Getenv(EnvPostgresPassword),
	}
	if strings.TrimSpace(cfg.Password) == "" {
		cfg.Password = DefaultPostgresPassword
	}

	var errs []error
	collect := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}

	var settingErr error
	cfg.Image, settingErr = postgresImageSetting()
	collect(settingErr)
	cfg.Database, settingErr = postgresNameSetting(EnvPostgresDB, DefaultPostgresDB)
	collect(settingErr)
	cfg.User, settingErr = postgresNameSetting(EnvPostgresUser, DefaultPostgresUser)
	collect(settingErr)
	cfg.Port, settingErr = envIntRange(EnvPostgresPort, DefaultPostgresPort, 1, postgresMaxPort)
	collect(settingErr)
	cfg.Extensions, settingErr = postgresExtensionsSetting()
	collect(settingErr)
	cfg.InitSQL, settingErr = postgresInitSQLSetting(root)
	collect(settingErr)
	cfg.URLEnv, settingErr = postgresURLEnvSetting()
	collect(settingErr)
	cfg.HealthRetries, settingErr = envIntRange(EnvPostgresHealthRetries, DefaultPostgresHealthRetries, 1, postgresMaxHealthRetries)
	collect(settingErr)
	cfg.HealthInterval, settingErr = envSecondsOrDuration(EnvPostgresHealthInterval, DefaultPostgresHealthInterval)
	collect(settingErr)
	cfg.HealthTimeout, settingErr = postgresHealthTimeoutSetting()
	collect(settingErr)
	cfg.Container, settingErr = postgresContainerSetting()
	collect(settingErr)

	if len(errs) > 0 {
		return PostgresConfig{}, errors.Join(errs...)
	}
	return cfg, nil
}

// envSetting returns the trimmed value of name, or def when it is unset or blank.
func envSetting(name, def string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return def
}

// envIntRange returns the whole number in name, or def when it is unset or
// blank; the value must lie in [lowest, highest].
func envIntRange(name string, def, lowest, highest int) (int, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < lowest || n > highest {
		return 0, fmt.Errorf("%w: %s=%q must be a whole number from %d to %d", errEnvValueInvalid, name, raw, lowest, highest)
	}
	return n, nil
}

// envSecondsOrDuration returns the duration in name, or def when it is unset
// or blank. It accepts a bare whole number of seconds ("2" means 2s), the
// style of the .github/env files magex loads at startup, as well as a Go
// duration such as 500ms or 2s.
func envSecondsOrDuration(name string, def time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw != "" && strings.Trim(raw, "0123456789") == "" {
		seconds, err := strconv.Atoi(raw)
		if err != nil || seconds > postgresMaxDurationSeconds {
			return 0, fmt.Errorf("%w: %s=%q must be at most %d seconds", errEnvValueInvalid, name, raw, postgresMaxDurationSeconds)
		}
		return time.Duration(seconds) * time.Second, nil
	}
	d, err := EnvDuration(name, def)
	if err != nil {
		return 0, fmt.Errorf("%w, or a whole number of seconds such as 2", err)
	}
	return d, nil
}

// postgresImageSetting reads MAGE_X_POSTGRES_IMAGE.
func postgresImageSetting() (string, error) {
	image := envSetting(EnvPostgresImage, DefaultPostgresImage)
	if len(image) > postgresMaxImageLength || !postgresImagePattern.MatchString(image) {
		return "", fmt.Errorf("%w: %s=%q is not an image reference such as postgres:18 or postgres:18@sha256:<digest>",
			errEnvValueInvalid, EnvPostgresImage, image)
	}
	return image, nil
}

// postgresNameSetting reads a database or role name setting.
func postgresNameSetting(name, def string) (string, error) {
	value := envSetting(name, def)
	if err := validatePostgresName(value); err != nil {
		return "", fmt.Errorf("%w: %s: %w", errEnvValueInvalid, name, err)
	}
	return value, nil
}

// validatePostgresName checks a database or role name: letters, digits, "_",
// and "-", starting with a letter or "_", at most 63 characters.
func validatePostgresName(value string) error {
	if len(value) > postgresMaxNameLength || !postgresNamePattern.MatchString(value) {
		return fmt.Errorf("%w: %q must be letters, digits, \"_\", and \"-\", start with a letter or \"_\", and be at most %d characters",
			errPostgresIdentifier, value, postgresMaxNameLength)
	}
	return nil
}

// postgresExtensionsSetting reads MAGE_X_POSTGRES_EXTENSIONS, dropping duplicates.
func postgresExtensionsSetting() ([]string, error) {
	var extensions []string
	seen := make(map[string]bool)
	for _, field := range splitCommaList(os.Getenv(EnvPostgresExtensions)) {
		if len(field) > postgresMaxNameLength || !postgresExtensionPattern.MatchString(field) {
			return nil, fmt.Errorf("%w: %s: %q must be lowercase letters, digits, \"_\", and \"-\", start with a letter or \"_\", and be at most %d characters",
				errEnvValueInvalid, EnvPostgresExtensions, field, postgresMaxNameLength)
		}
		if !seen[field] {
			seen[field] = true
			extensions = append(extensions, field)
		}
	}
	return extensions, nil
}

// postgresInitSQLSetting reads MAGE_X_POSTGRES_INIT_SQL and checks that every
// entry is a regular file inside root, read the way it will be executed:
// through ReadRegularFile, which follows no symlink.
func postgresInitSQLSetting(root string) ([]string, error) {
	fields := splitCommaList(os.Getenv(EnvPostgresInitSQL))
	if len(fields) == 0 {
		return nil, nil
	}

	files := make([]string, 0, len(fields))
	for _, field := range fields {
		rel := filepath.ToSlash(filepath.Clean(filepath.FromSlash(field)))
		if !filepath.IsLocal(filepath.FromSlash(rel)) {
			return nil, fmt.Errorf("%w: %s: %q must be a path inside the repository, relative to %s",
				errEnvValueInvalid, EnvPostgresInitSQL, field, root)
		}
		_, readErr := ReadRegularFile(root, rel)
		switch {
		case isMissingPath(readErr):
			return nil, fmt.Errorf("%w: %s: %s does not exist (paths are relative to %s)",
				errEnvValueInvalid, EnvPostgresInitSQL, rel, root)
		case errors.Is(readErr, ErrNotRegularFile):
			return nil, fmt.Errorf("%w: %s: %s is not a regular file, or a symlink is in its path (symlinks are not followed): %w",
				errEnvValueInvalid, EnvPostgresInitSQL, rel, readErr)
		case readErr != nil:
			return nil, fmt.Errorf("%w: %s: %s: %w", errEnvValueInvalid, EnvPostgresInitSQL, rel, readErr)
		}
		files = append(files, rel)
	}
	return files, nil
}

// postgresURLEnvSetting reads MAGE_X_POSTGRES_URL_ENV. The name must be one
// ExportEnv accepts.
func postgresURLEnvSetting() (string, error) {
	name := envSetting(EnvPostgresURLEnv, DefaultPostgresURLEnv)
	if err := validateExportName(name); err != nil {
		return "", fmt.Errorf("%w: %s: %w", errEnvValueInvalid, EnvPostgresURLEnv, err)
	}
	return name, nil
}

// postgresHealthTimeoutSetting reads MAGE_X_POSTGRES_HEALTH_TIMEOUT, which
// must be positive.
func postgresHealthTimeoutSetting() (time.Duration, error) {
	timeout, err := envSecondsOrDuration(EnvPostgresHealthTimeout, DefaultPostgresHealthTimeout)
	if err != nil {
		return 0, err
	}
	if timeout <= 0 {
		return 0, fmt.Errorf("%w: %s must be greater than zero", errEnvValueInvalid, EnvPostgresHealthTimeout)
	}
	return timeout, nil
}

// postgresContainerSetting reads MAGE_X_POSTGRES_CONTAINER.
func postgresContainerSetting() (string, error) {
	container := envSetting(EnvPostgresContainer, "")
	if container == "" {
		return "", nil
	}
	if len(container) > postgresMaxContainerLength || !dockerContainerPattern.MatchString(container) {
		return "", fmt.Errorf("%w: %s=%q is not a container name or id", errEnvValueInvalid, EnvPostgresContainer, container)
	}
	return container, nil
}

// splitCommaList splits a comma-separated setting, trimming entries and
// dropping empty ones.
func splitCommaList(s string) []string {
	var fields []string
	for _, field := range strings.Split(s, ",") {
		if field = strings.TrimSpace(field); field != "" {
			fields = append(fields, field)
		}
	}
	return fields
}

// URL returns the connection URL of the configured database:
// postgres://<user>:<password>@127.0.0.1:<port>/<database>?sslmode=disable,
// with the user and password URL-escaped.
func (c PostgresConfig) URL() string {
	return c.URLForDB(c.Database)
}

// URLForDB returns the connection URL of database name on the configured
// server, e.g. for a scratch database made with CreateDatabase.
//
// Parameters:
// - name: The database name; it is placed in the URL path as given
//
// Returns:
// - postgres://<user>:<password>@127.0.0.1:<port>/<name>?sslmode=disable, with
// the user and password URL-escaped
func (c PostgresConfig) URLForDB(name string) string {
	return c.connectionURL(name, true)
}

// connectionURL builds the URL of database name, with or without the password.
func (c PostgresConfig) connectionURL(name string, withPassword bool) string {
	u := url.URL{
		Scheme:   "postgres",
		User:     url.User(c.User),
		Host:     c.Address(),
		Path:     "/" + name,
		RawQuery: "sslmode=disable",
	}
	if withPassword {
		u.User = url.UserPassword(c.User, c.Password)
	}
	return u.String()
}

// Address returns the server's host:port, e.g. 127.0.0.1:5432.
func (c PostgresConfig) Address() string {
	return net.JoinHostPort(PostgresHost, strconv.Itoa(c.Port))
}

// ContainerName returns the name of the container postgres:up runs for this
// repository: "magex-pg-" and the first 12 hex digits of the sha256 of
// RepoRoot, so each checkout gets its own stable container.
func (c PostgresConfig) ContainerName() string {
	sum := sha256.Sum256([]byte(c.RepoRoot))
	return postgresContainerPrefix + hex.EncodeToString(sum[:])[:postgresContainerHashLength]
}

// fingerprint hashes the settings that shape the postgres:up container and
// its initial contents, including the init SQL files' contents, so a change
// to any of them makes postgres:up recreate the container. The password is
// left out: nothing hashes it, and postgres:up compares it with the
// container's POSTGRES_PASSWORD instead (see postgresContainerState.usable).
func (c PostgresConfig) fingerprint() (string, error) {
	var b strings.Builder
	for _, part := range []string{
		c.Image, c.Database, c.User, strconv.Itoa(c.Port), c.InitDBArgs, strings.Join(c.Extensions, ","),
	} {
		b.WriteString(part)
		b.WriteByte(0)
	}
	for _, rel := range c.InitSQL {
		// Read like the init SQL itself, so the hash covers what runs.
		data, err := ReadRegularFile(c.RepoRoot, rel)
		if err != nil {
			return "", fmt.Errorf("hash %s: %w", rel, err)
		}
		fileSum := sha256.Sum256(data)
		b.WriteString(rel + "=" + hex.EncodeToString(fileSum[:]))
		b.WriteByte(0)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])[:postgresFingerprintLength], nil
}

// quotePostgresIdentifier double-quotes an identifier for SQL, doubling any
// embedded quote.
func quotePostgresIdentifier(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// validatePostgresIdentifier checks a scratch database name for
// CreateDatabase and DropDatabase.
func validatePostgresIdentifier(name string) error {
	if len(name) > postgresMaxNameLength || !postgresIdentifierPattern.MatchString(name) {
		return fmt.Errorf("%w: %q must match ^[a-z_][a-z0-9_]*$ and be at most %d characters",
			errPostgresIdentifier, name, postgresMaxNameLength)
	}
	return nil
}

// validateCommandArgs rejects arguments the shared command validator
// considers unsafe. The postgres commands build argv themselves and never use
// a shell; this is a second line of defense.
func validateCommandArgs(name string, args []string) error {
	for i, arg := range args {
		if err := exec.ValidateCommandArg(arg); err != nil {
			return fmt.Errorf("%w: %s argument %d %q: %w", errPostgresArgRejected, filepath.Base(name), i+1, arg, err)
		}
	}
	return nil
}

// ExecSQL runs the psql script read from r against database db.
//
// This function performs the following steps:
// - Picks the client like Setup: `docker exec -i <container> psql` when a
// container is known (cfg.Container, else the running postgres:up container
// when it matches cfg), else psql on PATH against 127.0.0.1:<port>
// - Runs psql with ON_ERROR_STOP=1 and without reading ~/.psqlrc, feeding the
// script on stdin, which avoids quoting and argv length limits
//
// Parameters:
// - ctx: Cancels psql
// - cfg: The settings from LoadPostgresConfig
// - db: The database to run in; empty means cfg.Database
// - r: The script, which must be trusted like the repository's code
//
// Returns:
// - nil when every statement succeeds
// - An error for an invalid database name, a nil reader, no available client,
// or the first failing statement (including psql's ERROR line)
//
// Side Effects:
// - Changes the database; psql's output goes to stderr
//
// Notes:
// - The script is a psql script, not just SQL: meta-commands such as \!,
// \copy ... PROGRAM, and \o |command run programs wherever psql runs (in the
// container, or on this machine for host psql). Never pass untrusted input.
// - Statements run in autocommit mode unless the script opens a transaction
func ExecSQL(ctx context.Context, cfg PostgresConfig, db string, r io.Reader) error {
	return newPostgresOps().execSQLAuto(ctx, cfg, db, r)
}

// CreateDatabase creates the scratch database name on the configured server,
// e.g. to apply migrations to a throwaway copy.
//
// Parameters:
// - ctx: Cancels psql
// - cfg: The settings from LoadPostgresConfig
// - name: The new database; it must match ^[a-z_][a-z0-9_]*$ (at most 63
// characters) and is double-quoted in SQL
//
// Returns:
// - An error for an invalid name, an existing database, or a failed psql run
//
// Side Effects:
// - Runs CREATE DATABASE "<name>" while connected to cfg.Database
func CreateDatabase(ctx context.Context, cfg PostgresConfig, name string) error {
	return newPostgresOps().createDatabase(ctx, cfg, name)
}

// DropDatabase drops the scratch database name if it exists, disconnecting
// any sessions still using it.
//
// Parameters:
// - ctx: Cancels psql
// - cfg: The settings from LoadPostgresConfig
// - name: The database to drop; it must match ^[a-z_][a-z0-9_]*$ and must not
// be cfg.Database, postgres, template0, or template1
//
// Returns:
// - nil when the database was dropped or did not exist
// - An error for an invalid or protected name or a failed psql run
//
// Side Effects:
// - Runs DROP DATABASE IF EXISTS "<name>" WITH (FORCE) while connected to cfg.Database
//
// Notes:
// - WITH (FORCE) needs PostgreSQL 13 or newer
func DropDatabase(ctx context.Context, cfg PostgresConfig, name string) error {
	return newPostgresOps().dropDatabase(ctx, cfg, name)
}

// Up starts a disposable PostgreSQL container for this repository and prepares it.
//
// This function performs the following steps:
// - Takes a lock file under <user cache dir>/magex/locks named after the
// container, waiting (up to 15 minutes, with a message) while another magex
// run sets the same container up, so concurrent runs never interleave
// - Reuses the container when it runs, unpaused, with the same settings (a
// running container is fully set up, because its creator held the lock until
// it was); otherwise removes a stopped, paused, half-created, or outdated one
// - Pulls the image if needed, then `docker create` and `docker start` it with
// the port published on 127.0.0.1 only, a tmpfs on /var/lib/postgresql and on
// every VOLUME the image declares, and the magex owner label; every later
// step addresses the container by id
// - Waits until PostgreSQL accepts connections, creates the extensions, and
// runs the init SQL files (only for a new container), checks that the name
// still points at that container, and releases the lock
// - Exports the database URL (see Setup)
//
// Returns:
// - An error for invalid settings, missing Docker, a stopped daemon, a busy
// port, or a failed readiness wait or SQL step; a new container whose start
// or setup failed is removed again, by id
//
// Side Effects:
// - Starts a Docker container; progress goes to stderr, and locally the only
// stdout line is `export <URL_ENV>='<url>'`, so `eval "$(magex postgres:up)"`
// works in a POSIX shell
func (Postgres) Up() error {
	cfg, err := LoadPostgresConfig()
	if err != nil {
		return err
	}
	_, err = newPostgresOps().up(runtimectx.Context(), cfg, true)
	return err
}

// Down removes the container postgres:up started for this repository.
//
// Returns:
// - nil when the container was removed or does not exist
// - An error when Docker is unavailable or a container with that name was not
// created by magex
//
// Side Effects:
// - Runs `docker rm --force --volumes`
//
// Notes:
// - It never touches MAGE_X_POSTGRES_CONTAINER, e.g. a CI service container
func (Postgres) Down() error {
	cfg, err := LoadPostgresConfig()
	if err != nil {
		return err
	}
	return newPostgresOps().down(runtimectx.Context(), cfg)
}

// Setup prepares an already running PostgreSQL server for tests.
//
// This function performs the following steps:
// - Waits until it is ready, over TCP: `docker exec <container> pg_isready -h
// 127.0.0.1 -p 5432` and then a probe of 127.0.0.1:<port> when a container is
// known (MAGE_X_POSTGRES_CONTAINER, else the running postgres:up container
// when it matches the settings), else pg_isready on PATH, else a PostgreSQL
// SSLRequest probe of 127.0.0.1:<port>
// - Creates the extensions and runs the init SQL files with psql, through
// `docker exec -i <container> psql` or psql on PATH
// - Exports the URL under MAGE_X_POSTGRES_URL_ENV with ExportEnv: appended to
// GITHUB_ENV in GitHub Actions, printed as `export NAME='url'` elsewhere
//
// Returns:
// - An error for invalid settings, a readiness timeout, a failed SQL step, or
// SQL work with neither a container nor psql available
//
// Side Effects:
// - Changes the database; progress goes to stderr
//
// Notes:
// - The init SQL files are psql scripts trusted like the repository's code:
// psql meta-commands such as \! run programs wherever psql runs
// - It warns when an env file magex loads at startup also sets the URL
// variable, because that value replaces the exported one in later magex runs
// - Without MAGE_X_POSTGRES_CONTAINER it holds the postgres:up lock, so it
// never runs SQL while postgres:up sets that container up
// - The SSLRequest probe, used only without a container and without
// pg_isready, can report ready a moment before the server accepts
// connections, because PostgreSQL answers it while still starting up
func (Postgres) Setup() error {
	cfg, err := LoadPostgresConfig()
	if err != nil {
		return err
	}
	return newPostgresOps().setupStandalone(runtimectx.Context(), cfg)
}

// Test runs the repository's tests against a disposable PostgreSQL container.
//
// This function performs the following steps:
// - Runs Up (without exporting anything)
// - Runs magex (the running binary when it is magex, else magex from PATH)
// with the test target, the database URL under MAGE_X_POSTGRES_URL_ENV, that
// name added to MAGE_X_ENV_PRESERVE so the child's env files cannot replace
// it, and MAGE_X_POSTGRES_TEST_RUNNING=true to stop recursion
// - Removes the container if this run created it, unless keep=true, also when
// the tests fail or are canceled; a container it reused is left running
//
// Concurrent postgres:test runs in one checkout share one container (each
// checkout gets its own), and the run that created it removes it when its own
// tests finish, possibly under the other run's tests. Use keep=true there, or
// separate checkouts.
//
// Parameters:
// - args: target=<test target> (default "test", e.g. target=test:race),
// keep=true to leave the container running; any other argument is passed to
// the test target unchanged
//
// Returns:
// - nil when the tests pass; an error (exit status 1) when they fail or
// setup fails
//
// Side Effects:
// - Starts and removes a Docker container and runs the test suite
func (Postgres) Test(args ...string) error {
	opts, err := parsePostgresTestArgs(args)
	if err != nil {
		return err
	}
	cfg, err := LoadPostgresConfig()
	if err != nil {
		return err
	}
	return newPostgresOps().test(runtimectx.Context(), cfg, opts)
}

// postgresTestOptions are the parsed postgres:test arguments.
type postgresTestOptions struct {
	target string
	keep   bool
	args   []string
}

// parsePostgresTestArgs reads target= and keep from args and keeps the rest,
// in order, for the test target.
func parsePostgresTestArgs(args []string) (postgresTestOptions, error) {
	opts := postgresTestOptions{target: postgresDefaultTestTarget}
	for _, arg := range args {
		key, value, hasValue := strings.Cut(arg, "=")
		switch strings.TrimSpace(key) {
		case "target":
			target := strings.TrimSpace(value)
			if !postgresTestTargetPattern.MatchString(target) {
				return postgresTestOptions{}, fmt.Errorf("%w: target=%q must be test or test:<name>, e.g. target=test:race",
					errPostgresTestArg, value)
			}
			opts.target = target
		case "keep":
			keep, err := parseBoolArg(value, hasValue)
			if err != nil {
				return postgresTestOptions{}, fmt.Errorf("%w: keep=%q: use keep=true or keep=false", errPostgresTestArg, value)
			}
			opts.keep = keep
		default:
			opts.args = append(opts.args, arg)
		}
	}
	return opts, nil
}

// parseBoolArg parses a key=value boolean; a bare key means true.
func parseBoolArg(value string, hasValue bool) (bool, error) {
	if !hasValue {
		return true, nil
	}
	switch strings.ToLower(strings.TrimSpace(value)) {
	case trueValue, "1", "yes", "on":
		return true, nil
	case falseValue, "0", "no", "off":
		return false, nil
	default:
		return false, errPostgresTestArg
	}
}
