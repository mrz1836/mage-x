package mage

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// clearMigrationsEnv blanks every setting the migrations:* commands read, so
// the developer's environment cannot leak into a test.
func clearMigrationsEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		EnvMigrationPaths, EnvMigrationLintChangedOnly, EnvSquawkConfig, EnvSquawkPGVersion,
		EnvMigrateCommand, EnvMigrateBaseRef, EnvMigrateTimeout, EnvMigrateSchemaCompare, EnvPostgresImage, EnvPostgresURLEnv,
	} {
		t.Setenv(name, "")
	}
	// An empty MAGE_X_MIGRATE_SCHEMA_EXCLUDE means "exclude nothing", so it
	// is unset rather than blanked (t.Setenv first, so it is restored).
	t.Setenv(EnvMigrateSchemaExclude, "")
	require.NoError(t, os.Unsetenv(EnvMigrateSchemaExclude))
}

func TestParseMigrationsLintArgs(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    migrationsLintOptions
		wantErr string
	}{
		{name: "no arguments", args: nil, want: migrationsLintOptions{}},
		{name: "bare all", args: []string{"all"}, want: migrationsLintOptions{all: true}},
		{name: "all=true", args: []string{"all=true"}, want: migrationsLintOptions{all: true}},
		{name: "all=false", args: []string{"all=false"}, want: migrationsLintOptions{}},
		{name: "invalid boolean", args: []string{"all=sometimes"}, wantErr: `all="sometimes"`},
		{name: "unknown parameter", args: []string{"changed=true"}, wantErr: `"changed=true"; the only parameter is all=true`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseMigrationsLintArgs(tt.args)
			if tt.wantErr != "" {
				require.ErrorIs(t, err, errMigrationsArg)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestParseMigrationsApplyArgs(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    migrationsApplyOptions
		wantErr string
	}{
		{name: "no arguments", args: nil, want: migrationsApplyOptions{}},
		{name: "bare fresh-only", args: []string{"fresh-only"}, want: migrationsApplyOptions{freshOnly: true}},
		{name: "fresh-only=false", args: []string{"fresh-only=false"}, want: migrationsApplyOptions{}},
		{name: "base ref", args: []string{"base=v1.2.0"}, want: migrationsApplyOptions{base: "v1.2.0"}},
		{name: "both", args: []string{"fresh-only=true", "base=main"}, want: migrationsApplyOptions{freshOnly: true, base: "main"}},
		{name: "invalid boolean", args: []string{"fresh-only=maybe"}, wantErr: `fresh-only="maybe"`},
		{name: "empty base", args: []string{"base="}, wantErr: "base= needs a branch, tag, or commit"},
		{name: "unknown parameter", args: []string{"all=true"}, wantErr: "the parameters are fresh-only=true and base=<ref>"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseMigrationsApplyArgs(tt.args)
			if tt.wantErr != "" {
				require.ErrorIs(t, err, errMigrationsArg)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestLoadMigrationsLintConfigDefaults(t *testing.T) {
	clearMigrationsEnv(t)

	cfg, err := loadMigrationsLintConfig(t.TempDir())
	require.NoError(t, err)
	assert.Equal(t, DefaultMigrationPaths, cfg.paths)
	assert.Equal(t, []string{"db/migrations/**/*.sql"}, cfg.patterns)
	assert.True(t, cfg.changedOnly)
	assert.Empty(t, cfg.squawkConfig, "squawk finds .squawk.toml itself")
	assert.Equal(t, squawkPGVersion{value: "18.7", source: "the MAGE_X_POSTGRES_IMAGE tag"}, cfg.pgVersion)
	assert.Empty(t, cfg.warnings)
}

func TestLoadMigrationsLintConfigReadsSettings(t *testing.T) {
	clearMigrationsEnv(t)
	root := t.TempDir()
	pgWriteFile(t, root, "config/squawk.toml", "excluded_rules = []\n")
	t.Setenv(EnvMigrationPaths, "migrations/*.sql, schema/**/*.up.sql")
	t.Setenv(EnvMigrationLintChangedOnly, "false")
	t.Setenv(EnvSquawkConfig, "config/squawk.toml")
	t.Setenv(EnvSquawkPGVersion, "16")

	cfg, err := loadMigrationsLintConfig(root)
	require.NoError(t, err)
	assert.Equal(t, []string{"migrations/*.sql", "schema/**/*.up.sql"}, cfg.patterns)
	assert.False(t, cfg.changedOnly)
	assert.Equal(t, filepath.Join(root, "config", "squawk.toml"), cfg.squawkConfig)
	assert.Equal(t, squawkPGVersion{value: "16", source: EnvSquawkPGVersion}, cfg.pgVersion)
}

func TestLoadMigrationsLintConfigRejectsInvalidSettings(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		wantErr string
	}{
		{name: "absolute glob", env: map[string]string{EnvMigrationPaths: "/db/*.sql"}, wantErr: "must be relative"},
		{name: "parent glob", env: map[string]string{EnvMigrationPaths: "../db/*.sql"}, wantErr: `must not contain ".."`},
		{name: "no globs", env: map[string]string{EnvMigrationPaths: " , "}, wantErr: "lists no globs"},
		{name: "changed-only not a boolean", env: map[string]string{EnvMigrationLintChangedOnly: "sometimes"}, wantErr: EnvMigrationLintChangedOnly},
		{name: "missing squawk config", env: map[string]string{EnvSquawkConfig: "nope.toml"}, wantErr: "nope.toml does not exist"},
		{name: "squawk config is a directory", env: map[string]string{EnvSquawkConfig: "."}, wantErr: "is not a regular file"},
		{name: "pg version not a number", env: map[string]string{EnvSquawkPGVersion: "eighteen"}, wantErr: "must be a PostgreSQL version"},
		{name: "pg version with suffix", env: map[string]string{EnvSquawkPGVersion: "17.6-alpine"}, wantErr: "must be a PostgreSQL version"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearMigrationsEnv(t)
			for name, value := range tt.env {
				t.Setenv(name, value)
			}
			_, err := loadMigrationsLintConfig(t.TempDir())
			require.ErrorIs(t, err, errEnvValueInvalid)
			assert.Contains(t, err.Error(), tt.wantErr)
			assert.Contains(t, err.Error(), "migrations:lint: ")
		})
	}
}

func TestLoadMigrationsLintConfigAcceptsAbsoluteSquawkConfig(t *testing.T) {
	clearMigrationsEnv(t)
	config := filepath.Join(t.TempDir(), ".squawk.toml")
	require.NoError(t, os.WriteFile(config, []byte("excluded_rules = []\n"), 0o600))
	t.Setenv(EnvSquawkConfig, config)

	cfg, err := loadMigrationsLintConfig(t.TempDir())
	require.NoError(t, err)
	assert.Equal(t, config, cfg.squawkConfig)
}

func TestPostgresVersionFromImage(t *testing.T) {
	tests := []struct {
		image  string
		want   string
		wantOK bool
	}{
		{image: DefaultPostgresImage, want: "18.7", wantOK: true},
		{image: "postgres:18.7", want: "18.7", wantOK: true},
		{image: "postgres:18", want: "18.0", wantOK: true},
		{image: "postgres:17.6-alpine", want: "17.6", wantOK: true},
		{image: "postgres:16-bookworm", want: "16.0", wantOK: true},
		{image: "postgres:9.6.24", want: "9.6", wantOK: true},
		{image: "localhost:5000/team/postgres:15.4", want: "15.4", wantOK: true},
		{image: "postgis/postgis:17-3.5", want: "17.0", wantOK: true},
		{image: "postgres@sha256:64c8b0d31e4ab6ea665e8426ea406a94bf52de3c05b3a4a8bf713704eefa9328"},
		{image: "postgres:latest"},
		{image: "postgres"},
		{image: "localhost:5000/postgres"},
		{image: "postgres:alpine"},
		{image: "timescale/timescaledb:2.17.2-pg17"},
		{image: "postgres:1000"},
	}
	for _, tt := range tests {
		t.Run(tt.image, func(t *testing.T) {
			got, ok := postgresVersionFromImage(tt.image)
			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestSquawkPGVersionSetting(t *testing.T) {
	t.Run("explicit setting wins over the config and the image", func(t *testing.T) {
		clearMigrationsEnv(t)
		root := t.TempDir()
		pgWriteFile(t, root, squawkConfigFile, "pg_version = \"10.0\"\n")
		t.Setenv(EnvSquawkPGVersion, "15.2")
		t.Setenv(EnvPostgresImage, "postgres:18")

		version, warning, err := squawkPGVersionSetting(root, "")
		require.NoError(t, err)
		assert.Equal(t, squawkPGVersion{value: "15.2", source: EnvSquawkPGVersion}, version)
		assert.Empty(t, warning)
	})

	t.Run("pg_version in the discovered config wins over the image", func(t *testing.T) {
		clearMigrationsEnv(t)
		parent := t.TempDir()
		pgWriteFile(t, parent, squawkConfigFile, "# squawk settings\npg_version = \"16\"\n")
		root := filepath.Join(parent, "services", "api")
		require.NoError(t, os.MkdirAll(root, 0o750))

		version, warning, err := squawkPGVersionSetting(root, "")
		require.NoError(t, err)
		assert.Equal(t, squawkPGVersion{source: "pg_version in " + filepath.Join(parent, squawkConfigFile)}, version,
			"no --pg-version, so squawk applies the config's value")
		assert.Empty(t, warning)
	})

	t.Run("pg_version in the configured config wins over the image", func(t *testing.T) {
		clearMigrationsEnv(t)
		config := filepath.Join(t.TempDir(), "squawk.toml")
		require.NoError(t, os.WriteFile(config, []byte("'pg_version' = '13'\n"), 0o600))

		version, _, err := squawkPGVersionSetting(t.TempDir(), config)
		require.NoError(t, err)
		assert.Empty(t, version.value)
		assert.Equal(t, "pg_version in "+config, version.source)
	})

	t.Run("a config without pg_version falls back to the image", func(t *testing.T) {
		clearMigrationsEnv(t)
		root := t.TempDir()
		pgWriteFile(t, root, squawkConfigFile, "excluded_rules = [\"prefer-robust-stmts\"]\n[upload_to_github]\npg_version = \"10\"\n")
		t.Setenv(EnvPostgresImage, "postgres:17.6-alpine")

		version, warning, err := squawkPGVersionSetting(root, "")
		require.NoError(t, err)
		assert.Equal(t, squawkPGVersion{value: "17.6", source: "the MAGE_X_POSTGRES_IMAGE tag"}, version)
		assert.Empty(t, warning)
	})

	t.Run("an unreadable config is an error", func(t *testing.T) {
		clearMigrationsEnv(t)
		_, _, err := squawkPGVersionSetting(t.TempDir(), filepath.Join(t.TempDir(), "missing.toml"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "read squawk config")
	})

	t.Run("unparseable tag warns and omits the version", func(t *testing.T) {
		clearMigrationsEnv(t)
		t.Setenv(EnvPostgresImage, "postgres:latest")

		version, warning, err := squawkPGVersionSetting(t.TempDir(), "")
		require.NoError(t, err)
		assert.Empty(t, version.value)
		assert.Contains(t, warning, "MAGE_X_POSTGRES_IMAGE=postgres:latest has no PostgreSQL version in its tag")
		assert.Contains(t, warning, "linting without --pg-version")
		assert.Contains(t, warning, EnvSquawkPGVersion)
	})

	t.Run("other images are not read as PostgreSQL versions", func(t *testing.T) {
		for _, image := range []string{"citusdata/citus:12.1", "postgis/postgis:17-3.5", "timescale/timescaledb:2.17.2-pg17"} {
			clearMigrationsEnv(t)
			t.Setenv(EnvPostgresImage, image)

			version, warning, err := squawkPGVersionSetting(t.TempDir(), "")
			require.NoError(t, err)
			assert.Empty(t, version.value, image)
			assert.Contains(t, warning, image+" is not a postgres image", image)
		}
	})

	t.Run("warning reaches the lint config", func(t *testing.T) {
		clearMigrationsEnv(t)
		t.Setenv(EnvPostgresImage, "postgres@sha256:64c8b0d31e4ab6ea665e8426ea406a94bf52de3c05b3a4a8bf713704eefa9328")

		cfg, err := loadMigrationsLintConfig(t.TempDir())
		require.NoError(t, err)
		assert.Empty(t, cfg.pgVersion.value)
		require.Len(t, cfg.warnings, 1)
		assert.Contains(t, cfg.warnings[0], "has no PostgreSQL version in its tag")
	})
}

func TestIsPostgresImage(t *testing.T) {
	for image, want := range map[string]bool{
		DefaultPostgresImage:                  true,
		"postgres":                            true,
		"postgres:17.6-alpine":                true,
		"library/postgres:16":                 true,
		"docker.io/library/postgres:15":       true,
		"ghcr.io/acme/postgres:17@sha256:abc": true,
		"localhost:5000/postgres":             true,
		"citusdata/citus:12.1":                false,
		"postgis/postgis:17-3.5":              false,
		"postgres-custom:17":                  false,
		"postgres:5000/mirror:17":             false,
	} {
		assert.Equal(t, want, isPostgresImage(image), image)
	}
}

func TestSquawkConfigSetsPGVersion(t *testing.T) {
	tests := []struct {
		name   string
		config string
		want   bool
	}{
		{name: "bare key", config: "pg_version = \"18\"\n", want: true},
		{name: "indented with comment", config: "# lint for prod\n  pg_version=\"17.2\" # prod\n", want: true},
		{name: "double-quoted key", config: "\"pg_version\" = \"16\"\n", want: true},
		{name: "commented out", config: "# pg_version = \"16\"\n", want: false},
		{name: "inside a table", config: "[upload_to_github]\npg_version = \"16\"\n", want: false},
		{name: "similar key", config: "pg_version_hint = \"16\"\n", want: false},
		{name: "empty", config: "", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), squawkConfigFile)
			require.NoError(t, os.WriteFile(path, []byte(tt.config), 0o600))
			got, err := squawkConfigSetsPGVersion(path)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestFindSquawkConfig(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "repo", "module")
	require.NoError(t, os.MkdirAll(root, 0o750))
	require.NoError(t, os.MkdirAll(filepath.Join(parent, "repo", squawkConfigFile), 0o750), "a directory is not a config")

	assert.Empty(t, findSquawkConfig(root))

	pgWriteFile(t, parent, squawkConfigFile, "")
	assert.Equal(t, filepath.Join(parent, squawkConfigFile), findSquawkConfig(root), "squawk looks in parent directories too")

	pgWriteFile(t, root, squawkConfigFile, "")
	assert.Equal(t, filepath.Join(root, squawkConfigFile), findSquawkConfig(root), "the nearest config wins")
}

func TestLoadMigrateApplyConfig(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		clearMigrationsEnv(t)
		t.Setenv(EnvMigrateCommand, "go run ./cmd/migrate up")

		cfg, err := loadMigrateApplyConfig(migrationsApplyOptions{})
		require.NoError(t, err)
		assert.Equal(t, "go run ./cmd/migrate up", cfg.command)
		assert.Equal(t, DefaultMigrateTimeout, cfg.timeout)
		assert.Equal(t, 10*time.Minute, cfg.timeout)
		assert.Empty(t, cfg.baseRef)
		assert.False(t, cfg.freshOnly)
		assert.True(t, cfg.schemaCompare)
	})

	t.Run("schema exclusions", func(t *testing.T) {
		clearMigrationsEnv(t)
		t.Setenv(EnvMigrateCommand, "migrate up")

		cfg, err := loadMigrateApplyConfig(migrationsApplyOptions{})
		require.NoError(t, err)
		assert.Equal(t, []string{
			"schema_migrations", "goose_db_version", "gorp_migrations", "atlas_schema_revisions", "flyway_schema_history",
			"__diesel_schema_migrations", "knex_migrations", "knex_migrations_lock", "migrations",
		}, cfg.schemaExclude, "unset means the migration tools' tables")
		assert.Equal(t, DefaultMigrationPaths, cfg.paths)
		assert.Equal(t, []string{DefaultMigrationPaths}, cfg.patterns)

		t.Setenv(EnvMigrateSchemaExclude, "")
		cfg, err = loadMigrateApplyConfig(migrationsApplyOptions{})
		require.NoError(t, err)
		assert.Empty(t, cfg.schemaExclude, "empty means exclude nothing")

		t.Setenv(EnvMigrateSchemaExclude, " my_versions, audit.*_log ")
		cfg, err = loadMigrateApplyConfig(migrationsApplyOptions{})
		require.NoError(t, err)
		assert.Equal(t, []string{"my_versions", "audit.*_log"}, cfg.schemaExclude)
	})

	t.Run("schema comparison can be turned off", func(t *testing.T) {
		clearMigrationsEnv(t)
		t.Setenv(EnvMigrateCommand, "migrate up")
		t.Setenv(EnvMigrateSchemaCompare, "false")

		cfg, err := loadMigrateApplyConfig(migrationsApplyOptions{})
		require.NoError(t, err)
		assert.False(t, cfg.schemaCompare)
	})

	t.Run("missing command explains what to set", func(t *testing.T) {
		clearMigrationsEnv(t)

		_, err := loadMigrateApplyConfig(migrationsApplyOptions{})
		require.ErrorIs(t, err, errMigrateCommandMissing)
		assert.Contains(t, err.Error(), "set MAGE_X_MIGRATE_COMMAND")
		assert.Contains(t, err.Error(), `go run ./cmd/migrate up`)
		assert.Contains(t, err.Error(), "DATABASE_URL")
	})

	t.Run("missing command names a custom URL variable", func(t *testing.T) {
		clearMigrationsEnv(t)
		t.Setenv(EnvPostgresURLEnv, "PG_URL")

		_, err := loadMigrateApplyConfig(migrationsApplyOptions{})
		require.ErrorIs(t, err, errMigrateCommandMissing)
		assert.Contains(t, err.Error(), "PG_URL")
	})

	t.Run("timeouts accept seconds or Go durations", func(t *testing.T) {
		for raw, want := range map[string]time.Duration{"90": 90 * time.Second, "2m": 2 * time.Minute, "1h30m": 90 * time.Minute} {
			clearMigrationsEnv(t)
			t.Setenv(EnvMigrateCommand, "migrate up")
			t.Setenv(EnvMigrateTimeout, raw)

			cfg, err := loadMigrateApplyConfig(migrationsApplyOptions{})
			require.NoError(t, err, raw)
			assert.Equal(t, want, cfg.timeout, raw)
		}
	})

	t.Run("base parameter overrides the setting", func(t *testing.T) {
		clearMigrationsEnv(t)
		t.Setenv(EnvMigrateCommand, "migrate up")
		t.Setenv(EnvMigrateBaseRef, "v1.0.0")

		cfg, err := loadMigrateApplyConfig(migrationsApplyOptions{})
		require.NoError(t, err)
		assert.Equal(t, "v1.0.0", cfg.baseRef)
		assert.Equal(t, EnvMigrateBaseRef, cfg.baseRefSetting)

		cfg, err = loadMigrateApplyConfig(migrationsApplyOptions{base: "release/2", freshOnly: true})
		require.NoError(t, err)
		assert.Equal(t, "release/2", cfg.baseRef)
		assert.Equal(t, "base", cfg.baseRefSetting)
		assert.True(t, cfg.freshOnly)
	})

	invalid := []struct {
		name    string
		env     map[string]string
		opts    migrationsApplyOptions
		wantErr string
	}{
		{name: "control character in command", env: map[string]string{EnvMigrateCommand: "migrate \x01up"}, wantErr: EnvMigrateCommand},
		{name: "unterminated quote", env: map[string]string{EnvMigrateCommand: `migrate "up`}, wantErr: "unterminated quote"},
		{name: "zero timeout", env: map[string]string{EnvMigrateTimeout: "0"}, wantErr: "must be greater than zero"},
		{name: "timeout not a duration", env: map[string]string{EnvMigrateTimeout: "soon"}, wantErr: EnvMigrateTimeout},
		{name: "schema comparison not a boolean", env: map[string]string{EnvMigrateSchemaCompare: "sometimes"}, wantErr: EnvMigrateSchemaCompare},
		{name: "schema exclusion with quotes", env: map[string]string{EnvMigrateSchemaExclude: `"Versions"`}, wantErr: "must be a table name or schema.table"},
		{name: "schema exclusion option", env: map[string]string{EnvMigrateSchemaExclude: "--data-only"}, wantErr: EnvMigrateSchemaExclude},
		{name: "migration paths invalid", env: map[string]string{EnvMigrationPaths: "../db/*.sql"}, wantErr: EnvMigrationPaths},
		{name: "base ref looks like an option", env: map[string]string{EnvMigrateBaseRef: "--all"}, wantErr: EnvMigrateBaseRef},
		{name: "base parameter is a range", opts: migrationsApplyOptions{base: "v1..v2"}, wantErr: "base"},
	}
	for _, tt := range invalid {
		t.Run(tt.name, func(t *testing.T) {
			clearMigrationsEnv(t)
			t.Setenv(EnvMigrateCommand, "migrate up")
			for name, value := range tt.env {
				t.Setenv(name, value)
			}
			_, err := loadMigrateApplyConfig(tt.opts)
			require.ErrorIs(t, err, errEnvValueInvalid)
			assert.Contains(t, err.Error(), tt.wantErr)
			assert.Contains(t, err.Error(), "migrations:apply: ")
		})
	}
}

func TestMigrationsLintFailsWhenGlobsMatchNoFiles(t *testing.T) {
	clearMigrationsEnv(t)
	t.Chdir(t.TempDir())

	err := Migrations{}.Lint()
	require.ErrorIs(t, err, errMigrationsNoFiles)
	assert.Contains(t, err.Error(), `MAGE_X_MIGRATION_PATHS="db/migrations/**/*.sql" matches no files`)
}

func TestMigrationsPublicCommandsValidateBeforeRunning(t *testing.T) {
	clearMigrationsEnv(t)
	t.Chdir(t.TempDir())

	require.ErrorIs(t, Migrations{}.Lint("everything=true"), errMigrationsArg)
	require.ErrorIs(t, Migrations{}.Apply("everything=true"), errMigrationsArg)

	t.Setenv(EnvSquawkPGVersion, "latest")
	require.ErrorIs(t, Migrations{}.Lint(), errEnvValueInvalid)

	err := Migrations{}.Apply()
	require.ErrorIs(t, err, errMigrateCommandMissing, "the command is checked before any database work")
}
