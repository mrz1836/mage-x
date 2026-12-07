package mage

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCountUserTablesInContainer(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	cfg.Container = "pg-service"
	e.docker.respond = func(call pgCall) (pgResponse, bool) {
		return pgResponse{stdout: "3\n"}, call.kind() == CmdPsql
	}

	count, err := e.ops.countUserTables(t.Context(), cfg, MigrateFreshDatabase)
	require.NoError(t, err)
	assert.Equal(t, 3, count)

	calls := e.docker.callsOf(CmdPsql)
	require.Len(t, calls, 1)
	assert.Equal(t, []string{
		"exec", "--interactive", "--env", "PGPASSWORD", "pg-service",
		"psql", "-X", "--quiet", "--tuples-only", "--no-align", "-v", "ON_ERROR_STOP=1", "-U", "test", "-d", MigrateFreshDatabase,
	}, calls[0].args)
	assert.Equal(t, []string{"PGPASSWORD=test"}, calls[0].env, "the password is never in argv")
	assert.Equal(t, countUserTablesSQL, calls[0].stdin, "the query goes through stdin")
}

func TestCountUserTablesWithHostPsql(t *testing.T) {
	e := newPgTestEnv(t)
	e.paths = map[string]string{CmdPsql: "/usr/bin/psql"}
	e.docker.respond = func(call pgCall) (pgResponse, bool) {
		return pgResponse{stdout: "0\n"}, call.kind() == CmdPsql
	}

	count, err := e.ops.countUserTables(t.Context(), pgTestConfig(t), MigrateUpgradeDatabase)
	require.NoError(t, err)
	assert.Zero(t, count)

	calls := e.docker.callsOf(CmdPsql)
	require.Len(t, calls, 1)
	assert.Equal(t, []string{
		"-X", "--quiet", "--tuples-only", "--no-align", "-v", "ON_ERROR_STOP=1",
		"-d", "postgres://test@127.0.0.1:5432/magex_migrate_upgrade?sslmode=disable",
	}, calls[0].args)
	assert.Contains(t, calls[0].env, "PGPASSWORD=test")
}

func TestCountUserTablesErrors(t *testing.T) {
	t.Run("unexpected output", func(t *testing.T) {
		e := newPgTestEnv(t)
		cfg := pgTestConfig(t)
		cfg.Container = "pg-service"
		e.docker.respond = func(call pgCall) (pgResponse, bool) {
			return pgResponse{stdout: "many\n"}, call.kind() == CmdPsql
		}

		_, err := e.ops.countUserTables(t.Context(), cfg, MigrateFreshDatabase)
		require.Error(t, err)
		assert.Contains(t, err.Error(), `unexpected psql output "many"`)
	})

	t.Run("psql fails", func(t *testing.T) {
		e := newPgTestEnv(t)
		cfg := pgTestConfig(t)
		cfg.Container = "pg-service"
		e.docker.fail[CmdPsql] = pgResponse{stderr: "psql: error: FATAL:  database \"magex_migrate_fresh\" does not exist\n", err: errPgTestExit}

		_, err := e.ops.countUserTables(t.Context(), cfg, MigrateFreshDatabase)
		require.ErrorIs(t, err, errPgTestExit)
		assert.Contains(t, err.Error(), `FATAL:  database "magex_migrate_fresh" does not exist`)
	})

	t.Run("no SQL client", func(t *testing.T) {
		e := newPgTestEnv(t)
		e.paths = map[string]string{}

		_, err := e.ops.countUserTables(t.Context(), pgTestConfig(t), MigrateFreshDatabase)
		require.ErrorIs(t, err, errPostgresNoSQLClient)
	})

	t.Run("invalid database name", func(t *testing.T) {
		e := newPgTestEnv(t)

		_, err := e.ops.countUserTables(t.Context(), pgTestConfig(t), "bad name")
		require.ErrorIs(t, err, errPostgresIdentifier)
		assert.Empty(t, e.docker.kinds())
	})
}

func TestDumpSchemaInContainer(t *testing.T) {
	e := newPgTestEnv(t)
	cfg := pgTestConfig(t)
	cfg.Container = "pg-service"
	e.docker.respond = func(call pgCall) (pgResponse, bool) {
		return pgResponse{stdout: "CREATE TABLE public.t ();\n"}, call.kind() == "exec"
	}

	dump, err := e.ops.dumpSchema(t.Context(), cfg, MigrateFreshDatabase, nil)
	require.NoError(t, err)
	assert.Equal(t, "CREATE TABLE public.t ();\n", dump)

	calls := e.docker.callsOf("exec")
	require.Len(t, calls, 1)
	assert.Equal(t, []string{
		"exec", "--interactive", "--env", "PGPASSWORD", "pg-service",
		"pg_dump", "--schema-only", "--no-owner", "--no-privileges", "-U", "test", "-d", MigrateFreshDatabase,
	}, calls[0].args)
	assert.Equal(t, pgDumpTimeout, calls[0].timeout)
}

func TestDumpSchemaWithHostPgDump(t *testing.T) {
	e := newPgTestEnv(t)
	e.paths = map[string]string{cmdPgDump: "/usr/bin/pg_dump"}

	_, err := e.ops.dumpSchema(t.Context(), pgTestConfig(t), MigrateUpgradeDatabase, []string{"schema_migrations", "atlas.revisions"})
	require.NoError(t, err)
	calls := e.docker.callsOf(cmdPgDump)
	require.Len(t, calls, 1)
	assert.Equal(t, []string{
		"--schema-only", "--no-owner", "--no-privileges",
		"--exclude-table=*.schema_migrations", "--exclude-table=atlas.revisions",
		"-d", "postgres://test@127.0.0.1:5432/magex_migrate_upgrade?sslmode=disable",
	}, calls[0].args, "a bare table name is excluded in every schema")
}

func TestDumpSchemaErrors(t *testing.T) {
	t.Run("no container and no pg_dump", func(t *testing.T) {
		e := newPgTestEnv(t)
		e.paths = map[string]string{}

		_, err := e.ops.dumpSchema(t.Context(), pgTestConfig(t), MigrateFreshDatabase, nil)
		require.ErrorIs(t, err, errSchemaDumpUnavailable)
	})

	t.Run("host pg_dump older than the server", func(t *testing.T) {
		e := newPgTestEnv(t)
		e.paths = map[string]string{cmdPgDump: "/usr/bin/pg_dump"}
		e.docker.fail[cmdPgDump] = pgResponse{
			stderr: "pg_dump: error: aborting because of server version mismatch\npg_dump: detail: server version: 18.7; pg_dump version: 17.6\n",
			err:    errPgTestExit,
		}

		_, err := e.ops.dumpSchema(t.Context(), pgTestConfig(t), MigrateFreshDatabase, nil)
		require.ErrorIs(t, err, errSchemaDumpUnavailable)
		assert.Contains(t, err.Error(), "server version mismatch")
		assert.Contains(t, err.Error(), EnvPostgresContainer)
	})

	t.Run("other failures are errors", func(t *testing.T) {
		e := newPgTestEnv(t)
		e.paths = map[string]string{cmdPgDump: "/usr/bin/pg_dump"}
		e.docker.fail[cmdPgDump] = pgResponse{stderr: "pg_dump: error: connection refused\n", err: errPgTestExit}

		_, err := e.ops.dumpSchema(t.Context(), pgTestConfig(t), MigrateFreshDatabase, nil)
		require.ErrorIs(t, err, errPgTestExit)
		require.NotErrorIs(t, err, errSchemaDumpUnavailable)
		assert.Contains(t, err.Error(), "connection refused")

		e.docker.fail[cmdPgDump] = pgResponse{err: errPgTestExit}
		_, err = e.ops.dumpSchema(t.Context(), pgTestConfig(t), MigrateFreshDatabase, nil)
		require.ErrorIs(t, err, errPgTestExit)
	})

	t.Run("invalid database name", func(t *testing.T) {
		e := newPgTestEnv(t)
		_, err := e.ops.dumpSchema(t.Context(), pgTestConfig(t), "bad name", nil)
		require.ErrorIs(t, err, errPostgresIdentifier)
	})
}
