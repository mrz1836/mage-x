package mage

import (
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	// cmdPgDump is PostgreSQL's dump tool, used to compare schemas.
	cmdPgDump = "pg_dump"

	// pgDumpTimeout bounds one schema dump.
	pgDumpTimeout = 5 * time.Minute

	// countUserTablesSQL counts the tables and views outside PostgreSQL's
	// own schemas.
	countUserTablesSQL = "SELECT count(*) FROM information_schema.tables " +
		"WHERE table_schema NOT IN ('pg_catalog', 'information_schema');\n"
)

// countUserTables returns how many tables and views database db holds outside
// PostgreSQL's own schemas. It runs psql like ExecSQL: inside the known
// container with docker exec, else from PATH, with the query on stdin.
func (p *postgresOps) countUserTables(ctx context.Context, cfg PostgresConfig, db string) (int, error) {
	out, err := p.query(ctx, cfg, db, countUserTablesSQL)
	if err != nil {
		return 0, fmt.Errorf("count the tables in %s: %w", db, err)
	}
	count, err := strconv.Atoi(out)
	if err != nil {
		return 0, fmt.Errorf("count the tables in %s: %w %q", db, errPostgresQueryOutput, out)
	}
	return count, nil
}

// query runs sql against db and returns psql's unaligned, tuples-only output
// without surrounding whitespace.
func (p *postgresOps) query(ctx context.Context, cfg PostgresConfig, db, sql string) (string, error) {
	if err := validatePostgresName(db); err != nil {
		return "", err
	}
	container, err := p.resolveContainer(ctx, cfg)
	if err != nil {
		return "", err
	}
	client, ok := p.sqlClient(container)
	if !ok {
		return "", fmt.Errorf("%w: set %s to the PostgreSQL container so magex can run psql in it with docker exec, start one with magex postgres:up, or install the PostgreSQL client so psql is on PATH",
			errPostgresNoSQLClient, EnvPostgresContainer)
	}

	var out, errOut bytes.Buffer
	psqlArgs := []string{"-X", "--quiet", "--tuples-only", "--no-align", "-v", "ON_ERROR_STOP=1"}
	cmd := p.clientCommand(cfg, client.container, client.psql, CmdPsql, psqlArgs, db)
	cmd.stdin, cmd.stdout, cmd.stderr = strings.NewReader(sql), &out, &errOut
	if err = p.run(ctx, cmd); err != nil {
		if line := psqlErrorLine(errOut.String()); line != "" {
			return "", fmt.Errorf("psql: %w: %s", err, line)
		}
		return "", fmt.Errorf("psql: %w", err)
	}
	return strings.TrimSpace(out.String()), nil
}

// dumpSchema returns `pg_dump --schema-only --no-owner --no-privileges` of
// database db: run inside the known container with docker exec (the
// postgres image ships pg_dump), else pg_dump from PATH.
//
// Tables matching exclude are left out with --exclude-table. A bare name
// becomes *.name, so it matches in every schema: pg_dump clears the search
// path, and some tools (Atlas) keep their table in a schema of its own.
//
// It returns an error wrapping errSchemaDumpUnavailable when there is neither
// a container nor pg_dump on PATH, or when that pg_dump refuses to dump a
// newer server, so the caller can skip the comparison instead of failing.
func (p *postgresOps) dumpSchema(ctx context.Context, cfg PostgresConfig, db string, exclude []string) (string, error) {
	if err := validatePostgresName(db); err != nil {
		return "", err
	}
	container, err := p.resolveContainer(ctx, cfg)
	if err != nil {
		return "", err
	}
	pgDump := ""
	if container == "" {
		if pgDump, err = p.lookPath(cmdPgDump); err != nil {
			return "", fmt.Errorf("%w: no PostgreSQL container is known (%s) and pg_dump is not on PATH",
				errSchemaDumpUnavailable, EnvPostgresContainer)
		}
	}

	var out, errOut bytes.Buffer
	dumpArgs := []string{"--schema-only", "--no-owner", "--no-privileges"}
	for _, pattern := range exclude {
		if !strings.Contains(pattern, ".") {
			pattern = "*." + pattern
		}
		dumpArgs = append(dumpArgs, "--exclude-table="+pattern)
	}
	cmd := p.clientCommand(cfg, container, pgDump, cmdPgDump, dumpArgs, db)
	cmd.stdout, cmd.stderr, cmd.timeout = &out, &errOut, pgDumpTimeout
	if err = p.run(ctx, cmd); err != nil {
		msg := strings.TrimSpace(errOut.String())
		if containsAnyFold(msg, "version mismatch") {
			return "", fmt.Errorf("%w: pg_dump on PATH cannot dump this server (%s); set %s so magex runs the server's own pg_dump",
				errSchemaDumpUnavailable, msg, EnvPostgresContainer)
		}
		if msg != "" {
			return "", fmt.Errorf("pg_dump %s: %w: %s", db, err, msg)
		}
		return "", fmt.Errorf("pg_dump %s: %w", db, err)
	}
	return out.String(), nil
}

// clientCommand returns the command that runs a PostgreSQL client tool
// against db: `docker exec --interactive` into container when it is set, else
// hostPath against 127.0.0.1. The password travels in PGPASSWORD, never argv.
func (p *postgresOps) clientCommand(cfg PostgresConfig, container, hostPath, tool string, toolArgs []string, db string) pgCommand {
	if container != "" {
		args := append([]string{"exec", "--interactive", "--env", envPGPassword, container, tool}, toolArgs...)
		return pgCommand{
			name: CmdDocker,
			args: append(args, "-U", cfg.User, "-d", db),
			env:  []string{envPGPassword + "=" + cfg.Password},
		}
	}
	return pgCommand{
		name: hostPath,
		args: append(append([]string{}, toolArgs...), "-d", cfg.connectionURL(db, false)),
		env:  []string{envPGPassword + "=" + cfg.Password, envPGConnectTimeout + "=" + postgresConnectTimeoutSeconds},
	}
}
