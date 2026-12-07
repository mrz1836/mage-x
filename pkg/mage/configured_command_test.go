package mage

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testCommandSetting = "MAGE_X_TEST_COMMAND"

func TestParseCommandLine(t *testing.T) {
	tests := []struct {
		name string
		line string
		want []string
	}{
		{name: "simple", line: "migrate up", want: []string{"migrate", "up"}},
		{name: "extra whitespace", line: "  migrate \t up\n --verbose  ", want: []string{"migrate", "up", "--verbose"}},
		{name: "single quotes keep everything", line: `tool 'a "b" \c'`, want: []string{"tool", `a "b" \c`}},
		{name: "double quotes with escapes", line: `tool "say \"hi\" \\ \n"`, want: []string{"tool", `say "hi" \ \n`}},
		{name: "adjacent pieces join", line: `tool --name="a b"'c d'e`, want: []string{"tool", "--name=a bc de"}},
		{name: "empty quoted arguments", line: `tool "" ''`, want: []string{"tool", "", ""}},
		{name: "backslash escapes outside quotes", line: `tool a\ b \"c\"`, want: []string{"tool", "a b", `"c"`}},
		{name: "variables are not expanded", line: "tool $HOME ${USER}", want: []string{"tool", "$HOME", "${USER}"}},
		{name: "globs are not expanded", line: "tool db/*.sql", want: []string{"tool", "db/*.sql"}},
		{name: "relative command", line: "./bin/migrate -path db/migrations", want: []string{"./bin/migrate", "-path", "db/migrations"}},
		{name: "unicode", line: "tool 'héllo wörld'", want: []string{"tool", "héllo wörld"}},
		{name: "regex pipe is allowed", line: "tool --match 'a|b.*'", want: []string{"tool", "--match", "a|b.*"}},
		{name: "line continuation", line: "migrate \\\n  -path db up", want: []string{"migrate", "-path", "db", "up"}},
		{name: "CRLF line continuation", line: "migrate \\\r\n  up", want: []string{"migrate", "up"}},
		{name: "continuation inside a word", line: "mig\\\nrate up", want: []string{"migrate", "up"}},
		{name: "continuation in double quotes", line: "tool \"a\\\nb\"", want: []string{"tool", "ab"}},
		{name: "CRLF separates", line: "tool\r\nup", want: []string{"tool", "up"}},
		{name: "non-breaking space is not a separator", line: "tool\u00a0arg", want: []string{"tool\u00a0arg"}},
		{name: "windows path keeps backslashes", line: `C:\tools\migrate.exe up`, want: []string{`C:\tools\migrate.exe`, "up"}},
		{name: "escaped dollar", line: `tool \$HOME`, want: []string{"tool", "$HOME"}},
		{name: "escaped backslash", line: `tool a\\b`, want: []string{"tool", `a\b`}},
		{name: "trailing backslash is literal", line: `tool dir\`, want: []string{"tool", `dir\`}},
		{name: "double quotes keep other backslashes", line: `tool "C:\tools\x"`, want: []string{"tool", `C:\tools\x`}},
		{name: "dollar is literal without expansion", line: "tool $$ $1 a$", want: []string{"tool", "$$", "$1", "a$"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseCommandLine(tt.line)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestExpandCommandLine(t *testing.T) {
	vars := map[string]string{
		"DATABASE_URL": "postgres://u:p w@localhost:5432/db?sslmode=disable",
		"A":            "1",
		"B":            "two words",
		"EMPTY":        "",
		"QUOTE":        `it's "x"`,
	}
	lookup := func(name string) (string, bool) {
		value, ok := vars[name]
		return value, ok
	}

	tests := []struct {
		name string
		line string
		want []string
	}{
		{name: "braced reference", line: "migrate -database ${DATABASE_URL} up", want: []string{"migrate", "-database", vars["DATABASE_URL"], "up"}},
		{name: "plain reference", line: "migrate -database $DATABASE_URL up", want: []string{"migrate", "-database", vars["DATABASE_URL"], "up"}},
		{name: "no word splitting", line: "tool $B", want: []string{"tool", "two words"}},
		{name: "quotes in a value stay literal", line: "tool $QUOTE", want: []string{"tool", `it's "x"`}},
		{name: "references join", line: "tool $A$A ${A}_x x${A}", want: []string{"tool", "11", "1_x", "x1"}},
		{name: "double quotes expand", line: `tool "a $A b"`, want: []string{"tool", "a 1 b"}},
		{name: "single quotes do not expand", line: `tool '$A ${A}'`, want: []string{"tool", "$A ${A}"}},
		{name: "escaped dollar does not expand", line: `tool \$A "\$A"`, want: []string{"tool", "$A", "$A"}},
		{name: "double dollar is a dollar", line: "tool $$A $$", want: []string{"tool", "$A", "$"}},
		{name: "dollar without a name stays", line: "tool $1 a$ $- $/x", want: []string{"tool", "$1", "a$", "$-", "$/x"}},
		{name: "an unquoted empty variable is dropped", line: "tool $EMPTY x", want: []string{"tool", "x"}},
		{name: "an optional flag can be left empty", line: "migrate ${EMPTY} up", want: []string{"migrate", "up"}},
		{name: "several empty references are dropped", line: "tool $EMPTY$EMPTY x", want: []string{"tool", "x"}},
		{name: "a quoted empty variable keeps its argument", line: `tool "$EMPTY" "${EMPTY}" x`, want: []string{"tool", "", "", "x"}},
		{name: "empty quotes keep an argument", line: "tool '' $EMPTY''", want: []string{"tool", "", ""}},
		{name: "an empty reference next to text is just text", line: "tool x$EMPTY", want: []string{"tool", "x"}},
		{name: "a leading empty reference is not the command", line: "$EMPTY tool x", want: []string{"tool", "x"}},
		{name: "name ends at the first other character", line: "tool $A.sql $A-b", want: []string{"tool", "1.sql", "1-b"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ExpandCommandLine(tt.line, lookup)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}

	t.Run("a line of empty references is empty", func(t *testing.T) {
		_, err := ExpandCommandLine("$EMPTY ${EMPTY}", lookup)
		require.ErrorIs(t, err, errCommandLineEmpty)
	})

	t.Run("unset variable names the variable", func(t *testing.T) {
		_, err := ExpandCommandLine("migrate -database ${MISSING_URL} up", lookup)
		require.ErrorIs(t, err, errCommandLineUnsetVariable)
		assert.Contains(t, err.Error(), "MISSING_URL")
	})

	for _, line := range []string{"tool ${A:-x}", "tool ${A", "tool ${}", "tool ${1A}", "tool ${A B}"} {
		t.Run("rejects "+line, func(t *testing.T) {
			_, err := ExpandCommandLine(line, lookup)
			require.ErrorIs(t, err, errCommandLineBadVariable)
		})
	}

	t.Run("expanded values are validated but never echoed", func(t *testing.T) {
		secret := map[string]string{"SECRET": "hunter2\x07"}
		_, err := ExpandCommandLine("tool $SECRET", func(name string) (string, bool) {
			value, ok := secret[name]
			return value, ok
		})
		require.ErrorIs(t, err, errCommandLineRejectedArg)
		assert.NotContains(t, err.Error(), "hunter2")
		assert.Contains(t, err.Error(), "argument 2")
	})

	t.Run("nil lookup reads the process environment", func(t *testing.T) {
		t.Setenv("MAGE_X_TEST_EXPAND_VALUE", "from-env")
		got, err := ExpandCommandLine("tool ${MAGE_X_TEST_EXPAND_VALUE}", nil)
		require.NoError(t, err)
		assert.Equal(t, []string{"tool", "from-env"}, got)
	})
}

func TestEnvLookupLaterEntriesWin(t *testing.T) {
	lookup := envLookup([]string{"A=1", "B=x=y", "A=2", "=C:=C:\\", "NOEQUALS"})

	value, ok := lookup("A")
	assert.True(t, ok)
	assert.Equal(t, "2", value)

	value, ok = lookup("B")
	assert.True(t, ok)
	assert.Equal(t, "x=y", value)

	_, ok = lookup("NOEQUALS")
	assert.False(t, ok)
}

func TestParseCommandLineRejects(t *testing.T) {
	tests := []struct {
		name    string
		line    string
		wantErr error
	}{
		{name: "empty", line: "", wantErr: errCommandLineEmpty},
		{name: "whitespace only", line: " \t\n ", wantErr: errCommandLineEmpty},
		{name: "unterminated single quote", line: "tool 'abc", wantErr: errCommandLineUnterminated},
		{name: "unterminated double quote", line: `tool "abc`, wantErr: errCommandLineUnterminated},
		{name: "invalid UTF-8", line: "tool \xff", wantErr: errCommandLineInvalidText},
		{name: "NUL byte", line: "tool a\x00b", wantErr: errCommandLineInvalidText},
		{name: "control character", line: "tool a\x07b", wantErr: errCommandLineInvalidText},
		{name: "vertical tab", line: "tool a\vb", wantErr: errCommandLineInvalidText},
		{name: "C1 control character", line: "tool a\u0085b", wantErr: errCommandLineInvalidText},
		{name: "quoted newline in an argument", line: "tool 'a\nb'", wantErr: errCommandLineRejectedArg},
		{name: "quoted carriage return in an argument", line: "tool \"a\rb\"", wantErr: errCommandLineRejectedArg},
		{name: "empty command name", line: `"" up`, wantErr: errCommandLineRejectedArg},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseCommandLine(tt.line)
			require.ErrorIs(t, err, tt.wantErr)
		})
	}
}

func TestParseCommandLineNamesRejectedArgumentByPosition(t *testing.T) {
	_, err := ParseCommandLine("migrate up 'secret\nvalue'")
	require.ErrorIs(t, err, errCommandLineRejectedArg)
	assert.Contains(t, err.Error(), "argument 3")
	assert.NotContains(t, err.Error(), "secret", "argument values may hold secrets and are not echoed")
}

func TestParseCommandLinePassesShellSyntaxThrough(t *testing.T) {
	// No shell ever sees the line, so these characters have no special
	// meaning and reach the program exactly as written.
	tests := []struct {
		name string
		line string
		want []string
	}{
		{name: "SQL with semicolons", line: `psql -c "select 1; select 2"`, want: []string{"psql", "-c", "select 1; select 2"}},
		{name: "URL with & and >", line: `psql "postgres://u:p>w@h/db?a=1&b=2"`, want: []string{"psql", "postgres://u:p>w@h/db?a=1&b=2"}},
		{name: "separators are plain words", line: "tool a ; b && c || d | e", want: []string{"tool", "a", ";", "b", "&&", "c", "||", "d", "|", "e"}},
		{name: "redirects are plain words", line: "tool > out < in", want: []string{"tool", ">", "out", "<", "in"}},
		{name: "substitutions are plain text", line: "tool `id` $(id)", want: []string{"tool", "`id`", "$(id)"}},
		{name: "parent directory command", line: "../bin/migrate up", want: []string{"../bin/migrate", "up"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseCommandLine(tt.line)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestRunConfiguredCommandPassesShellSyntaxToTheProgram(t *testing.T) {
	var stdout bytes.Buffer
	err := RunConfiguredCommand(t.Context(), ConfiguredCommand{
		Setting: testCommandSetting,
		Line:    `go list -f "{{.Name}};&|<>$(x)" errors`,
		Dir:     t.TempDir(),
		Stdout:  &stdout,
	})
	require.NoError(t, err)
	assert.Equal(t, "errors;&|<>$(x)", strings.TrimSpace(stdout.String()))
}

func TestRunConfiguredCommandStreamsOutput(t *testing.T) {
	var stdout bytes.Buffer
	err := RunConfiguredCommand(t.Context(), ConfiguredCommand{
		Setting: testCommandSetting,
		Line:    "go env GOOS",
		Stdout:  &stdout,
		Stderr:  &bytes.Buffer{},
		Timeout: time.Minute,
	})
	require.NoError(t, err)
	assert.Equal(t, runtime.GOOS, strings.TrimSpace(stdout.String()))
}

func TestRunConfiguredCommandAppliesEnvAndDir(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/cfgcmd\n\ngo 1.24\n"), 0o600))

	var stdout bytes.Buffer
	err := RunConfiguredCommand(t.Context(), ConfiguredCommand{
		Setting: testCommandSetting,
		Line:    "go env GOPROXY GOMOD",
		Dir:     dir,
		Env:     []string{"GOPROXY=https://proxy.example.test"},
		Stdout:  &stdout,
	})
	require.NoError(t, err)

	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	require.Len(t, lines, 2)
	assert.Equal(t, "https://proxy.example.test", strings.TrimSpace(lines[0]))
	wantMod, err := filepath.EvalSymlinks(filepath.Join(dir, "go.mod"))
	require.NoError(t, err)
	gotMod, err := filepath.EvalSymlinks(strings.TrimSpace(lines[1]))
	require.NoError(t, err)
	assert.Equal(t, wantMod, gotMod)
}

func TestRunConfiguredCommandSetsPWDForDir(t *testing.T) {
	if runtime.GOOS == OSWindows {
		t.Skip("PWD is a POSIX convention and relies on the env command")
	}
	dir := t.TempDir()
	t.Setenv("PWD", "/somewhere/else")

	var stdout bytes.Buffer
	err := RunConfiguredCommand(t.Context(), ConfiguredCommand{Setting: testCommandSetting, Line: "env", Dir: dir, Stdout: &stdout})
	require.NoError(t, err)
	assert.Contains(t, "\n"+stdout.String(), "\nPWD="+dir+"\n", "the child's PWD names its working directory, not magex's")

	stdout.Reset()
	err = RunConfiguredCommand(t.Context(), ConfiguredCommand{Setting: testCommandSetting, Line: "echo $PWD", Dir: dir, Stdout: &stdout})
	require.NoError(t, err)
	assert.Equal(t, dir+"\n", stdout.String(), "$PWD in the command line expands to the command's directory")

	stdout.Reset()
	err = RunConfiguredCommand(t.Context(), ConfiguredCommand{
		Setting: testCommandSetting, Line: "env", Dir: dir, Env: []string{"PWD=/explicit"}, Stdout: &stdout,
	})
	require.NoError(t, err)
	assert.Contains(t, "\n"+stdout.String(), "\nPWD=/explicit\n", "an explicit PWD wins")

	stdout.Reset()
	err = RunConfiguredCommand(t.Context(), ConfiguredCommand{Setting: testCommandSetting, Line: "env", Stdout: &stdout})
	require.NoError(t, err)
	assert.Contains(t, "\n"+stdout.String(), "\nPWD=/somewhere/else\n", "without Dir the environment is inherited unchanged")
}

func TestCommandEnv(t *testing.T) {
	env, err := commandEnv("", []string{"A=1"}, "linux")
	require.NoError(t, err)
	assert.Equal(t, []string{"A=1"}, env)

	env, err = commandEnv(`C:\repo`, []string{"A=1"}, OSWindows)
	require.NoError(t, err)
	assert.Equal(t, []string{"A=1"}, env, "Windows has no PWD convention")

	t.Chdir(t.TempDir())
	wd, err := os.Getwd()
	require.NoError(t, err)
	env, err = commandEnv("sub", []string{"A=1"}, "linux")
	require.NoError(t, err)
	assert.Equal(t, []string{"PWD=" + filepath.Join(wd, "sub"), "A=1"}, env, "a relative dir becomes absolute")
}

func TestRunConfiguredCommandErrorsNameTheSetting(t *testing.T) {
	tests := []struct {
		name    string
		cmd     ConfiguredCommand
		wantErr error
		want    string
	}{
		{
			name:    "missing setting name",
			cmd:     ConfiguredCommand{Line: "go version"},
			wantErr: errCommandSettingRequired,
		},
		{
			name:    "invalid command line",
			cmd:     ConfiguredCommand{Setting: testCommandSetting, Line: "go version 'a\nb'"},
			wantErr: errCommandLineRejectedArg,
			want:    "invalid " + testCommandSetting,
		},
		{
			name:    "empty command line",
			cmd:     ConfiguredCommand{Setting: testCommandSetting, Line: "  "},
			wantErr: errCommandLineEmpty,
			want:    "invalid " + testCommandSetting,
		},
		{
			name:    "invalid environment entry",
			cmd:     ConfiguredCommand{Setting: testCommandSetting, Line: "go version", Env: []string{"NOEQUALS"}},
			wantErr: errCommandEnvInvalid,
			want:    testCommandSetting,
		},
		{
			name:    "invalid environment name",
			cmd:     ConfiguredCommand{Setting: testCommandSetting, Line: "go version", Env: []string{"BAD-NAME=x"}},
			wantErr: errCommandEnvInvalid,
			want:    testCommandSetting,
		},
		{
			name:    "NUL in environment value",
			cmd:     ConfiguredCommand{Setting: testCommandSetting, Line: "go version", Env: []string{"A=b\x00c"}},
			wantErr: errCommandEnvInvalid,
			want:    testCommandSetting,
		},
		{
			name:    "negative timeout",
			cmd:     ConfiguredCommand{Setting: testCommandSetting, Line: "go version", Timeout: -time.Second},
			wantErr: errCommandTimeoutNegative,
			want:    testCommandSetting,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := RunConfiguredCommand(t.Context(), tt.cmd)
			require.ErrorIs(t, err, tt.wantErr)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

func TestRunConfiguredCommandReportsFailedCommand(t *testing.T) {
	var stderr bytes.Buffer
	err := RunConfiguredCommand(t.Context(), ConfiguredCommand{
		Setting: testCommandSetting,
		Line:    "go definitely-not-a-go-subcommand",
		Stdout:  &bytes.Buffer{},
		Stderr:  &stderr,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), testCommandSetting+` command "go" failed`)
	assert.NotEmpty(t, stderr.String(), "the command's stderr is streamed to the caller")
}

func TestRunConfiguredCommandExpandsFromChildEnvironment(t *testing.T) {
	// cmd.Env is applied on top of the inherited environment, so it wins.
	t.Setenv("MAGE_X_TEST_WHICH", "GOARCH")

	var stdout bytes.Buffer
	err := RunConfiguredCommand(t.Context(), ConfiguredCommand{
		Setting: testCommandSetting,
		Line:    "go env ${MAGE_X_TEST_WHICH}",
		Env:     []string{"MAGE_X_TEST_WHICH=GOOS"},
		Stdout:  &stdout,
	})
	require.NoError(t, err)
	assert.Equal(t, runtime.GOOS, strings.TrimSpace(stdout.String()))

	stdout.Reset()
	err = RunConfiguredCommand(t.Context(), ConfiguredCommand{
		Setting: testCommandSetting,
		Line:    "go env $MAGE_X_TEST_WHICH",
		Stdout:  &stdout,
	})
	require.NoError(t, err)
	assert.Equal(t, runtime.GOARCH, strings.TrimSpace(stdout.String()), "the inherited environment is used too")
}

func TestRunConfiguredCommandReportsUnsetVariable(t *testing.T) {
	err := RunConfiguredCommand(t.Context(), ConfiguredCommand{
		Setting: testCommandSetting,
		Line:    "migrate -database ${MAGE_X_TEST_UNSET_DATABASE_URL} up",
	})
	require.ErrorIs(t, err, errCommandLineUnsetVariable)
	assert.Contains(t, err.Error(), "invalid "+testCommandSetting)
	assert.Contains(t, err.Error(), "MAGE_X_TEST_UNSET_DATABASE_URL")
}

func TestRunConfiguredCommandKeepsArgumentsOutOfErrors(t *testing.T) {
	err := RunConfiguredCommand(t.Context(), ConfiguredCommand{
		Setting: testCommandSetting,
		Line:    "go definitely-not-a-go-subcommand ${MAGE_X_TEST_SECRET}",
		Env:     []string{"MAGE_X_TEST_SECRET=hunter2"},
		Stdout:  &bytes.Buffer{},
		Stderr:  &bytes.Buffer{},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), testCommandSetting+` command "go" failed`)
	assert.Contains(t, err.Error(), "exit status")
	assert.NotContains(t, err.Error(), "hunter2")
	assert.NotContains(t, err.Error(), "definitely-not-a-go-subcommand")
}

func TestCommandLineRejectsLeadingEnvAssignment(t *testing.T) {
	for _, line := range []string{"PGPASSWORD=x psql", "_A=1 tool", "lower_case=1 tool", `"PGPASSWORD=x" psql`} {
		t.Run(line, func(t *testing.T) {
			_, err := ParseCommandLine(line)
			require.ErrorIs(t, err, errCommandLineEnvAssignment)
			assert.Contains(t, err.Error(), "set environment variables in the env files, not in the command")
		})
	}

	// An assignment-looking word later in the line is an ordinary argument.
	got, err := ParseCommandLine("env PGPASSWORD=x psql")
	require.NoError(t, err)
	assert.Equal(t, []string{"env", "PGPASSWORD=x", "psql"}, got)
	got, err = ParseCommandLine("./x=y run")
	require.NoError(t, err)
	assert.Equal(t, []string{"./x=y", "run"}, got)
}

func TestRunConfiguredCommandNeverReportsExpandedValues(t *testing.T) {
	const secret = "s3cr3t-value"

	t.Run("a leading assignment", func(t *testing.T) {
		t.Setenv("MAGE_X_TEST_DB_PASSWORD", secret)
		err := RunConfiguredCommand(t.Context(), ConfiguredCommand{
			Setting: testCommandSetting,
			Line:    `PGPASSWORD=${MAGE_X_TEST_DB_PASSWORD} psql -c "select 1"`,
		})
		require.ErrorIs(t, err, errCommandLineEnvAssignment)
		assert.Contains(t, err.Error(), testCommandSetting)
		assert.Contains(t, err.Error(), "PGPASSWORD=...")
		assert.NotContains(t, err.Error(), secret)
	})

	t.Run("a command name from a variable that is not on PATH", func(t *testing.T) {
		t.Setenv("MAGE_X_TEST_TOOL", "magex-missing-"+secret)
		err := RunConfiguredCommand(t.Context(), ConfiguredCommand{
			Setting: testCommandSetting,
			Line:    "${MAGE_X_TEST_TOOL} up",
		})
		require.ErrorIs(t, err, errConfiguredNotFound)
		assert.Contains(t, err.Error(), testCommandSetting+` command "${MAGE_X_TEST_TOOL}" failed: executable not found`)
		assert.NotContains(t, err.Error(), secret)
	})

	t.Run("a command path from a variable that does not exist", func(t *testing.T) {
		t.Setenv("MAGE_X_TEST_TOOL", filepath.Join(t.TempDir(), secret, "migrate"))
		err := RunConfiguredCommand(t.Context(), ConfiguredCommand{
			Setting: testCommandSetting,
			Line:    "$MAGE_X_TEST_TOOL up",
		})
		require.ErrorIs(t, err, errConfiguredNotFound)
		assert.NotContains(t, err.Error(), secret)
	})

	t.Run("a command path that cannot be executed", func(t *testing.T) {
		if runtime.GOOS == OSWindows {
			t.Skip("file modes do not carry the executable bit on Windows")
		}
		dir := filepath.Join(t.TempDir(), secret)
		require.NoError(t, os.MkdirAll(dir, 0o750))
		tool := filepath.Join(dir, "migrate")
		require.NoError(t, os.WriteFile(tool, []byte("#!/bin/sh\n"), 0o600))
		t.Setenv("MAGE_X_TEST_TOOL", tool)

		err := RunConfiguredCommand(t.Context(), ConfiguredCommand{
			Setting: testCommandSetting,
			Line:    "$MAGE_X_TEST_TOOL up",
		})
		require.ErrorIs(t, err, errCommandStart)
		require.ErrorIs(t, err, fs.ErrPermission)
		assert.NotContains(t, err.Error(), secret)
	})
}

func TestSanitizeCommandError(t *testing.T) {
	_, lookErr := osexec.LookPath("magex-definitely-missing-tool")
	require.Error(t, lookErr)
	wrapped := fmt.Errorf("command failed [tool secret-arg]: %w", lookErr)
	got := sanitizeCommandError(wrapped)
	require.ErrorIs(t, got, errConfiguredNotFound)
	assert.NotContains(t, got.Error(), "secret-arg")
	assert.NotContains(t, got.Error(), "magex-definitely-missing-tool")

	dotErr := &osexec.Error{Name: "tool", Err: osexec.ErrDot}
	require.ErrorIs(t, sanitizeCommandError(fmt.Errorf("x: %w", dotErr)), errCommandInCurrentDir)

	pathErr := &fs.PathError{Op: "fork/exec", Path: "/secret/path", Err: fs.ErrPermission}
	got = sanitizeCommandError(fmt.Errorf("x: %w", pathErr))
	require.ErrorIs(t, got, errCommandStart)
	assert.NotContains(t, got.Error(), "/secret/path")

	require.ErrorIs(t, sanitizeCommandError(fmt.Errorf("x: %w", context.Canceled)), context.Canceled)
}

func TestRunConfiguredCommandEnforcesTimeout(t *testing.T) {
	if runtime.GOOS == OSWindows {
		t.Skip("relies on the sleep command")
	}
	start := time.Now()
	err := RunConfiguredCommand(t.Context(), ConfiguredCommand{
		Setting: testCommandSetting,
		Line:    "sleep 30",
		Timeout: 200 * time.Millisecond,
	})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Contains(t, err.Error(), testCommandSetting)
	assert.Contains(t, err.Error(), "exceeded timeout of 200ms")
	assert.Less(t, time.Since(start), 20*time.Second, "the configured timeout, not the command, ends the run")
}

func TestRunConfiguredCommandHonorsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	err := RunConfiguredCommand(ctx, ConfiguredCommand{
		Setting: testCommandSetting,
		Line:    "go version",
		Stdout:  &bytes.Buffer{},
	})
	require.ErrorIs(t, err, context.Canceled)
	assert.Contains(t, err.Error(), testCommandSetting)
}

func TestEnvDuration(t *testing.T) {
	const name = "MAGE_X_TEST_DURATION_SETTING"
	tests := []struct {
		name    string
		value   string
		want    time.Duration
		wantErr string
	}{
		{name: "unset uses default", value: "", want: 5 * time.Minute},
		{name: "blank uses default", value: "   ", want: 5 * time.Minute},
		{name: "minutes", value: "10m", want: 10 * time.Minute},
		{name: "compound", value: " 1h30m ", want: 90 * time.Minute},
		{name: "zero", value: "0", want: 0},
		{name: "bare number", value: "30", wantErr: "is not a duration"},
		{name: "garbage", value: "soon", wantErr: "is not a duration"},
		{name: "negative", value: "-5s", wantErr: "must not be negative"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(name, tt.value)
			got, err := EnvDuration(name, 5*time.Minute)
			if tt.wantErr != "" {
				require.ErrorIs(t, err, errEnvValueInvalid)
				assert.Contains(t, err.Error(), name)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestEnvBool(t *testing.T) {
	const name = "MAGE_X_TEST_BOOL_SETTING"
	tests := []struct {
		value   string
		def     bool
		want    bool
		wantErr bool
	}{
		{value: "", def: true, want: true},
		{value: "", def: false, want: false},
		{value: "true", want: true},
		{value: "TRUE", want: true},
		{value: " yes ", want: true},
		{value: "1", want: true},
		{value: "on", want: true},
		{value: "false", def: true, want: false},
		{value: "No", def: true, want: false},
		{value: "0", def: true, want: false},
		{value: "off", def: true, want: false},
		{value: "maybe", wantErr: true},
		{value: "2", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			t.Setenv(name, tt.value)
			got, err := EnvBool(name, tt.def)
			if tt.wantErr {
				require.ErrorIs(t, err, errEnvValueInvalid)
				assert.Contains(t, err.Error(), name)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestCaptureCommandSeparatesStderr(t *testing.T) {
	out, err := captureCommand(t.Context(), CmdGo, "env", "GOOS")
	require.NoError(t, err)
	assert.Equal(t, runtime.GOOS, strings.TrimSpace(out))

	_, err = captureCommand(t.Context(), CmdGo, "definitely-not-a-go-subcommand")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "definitely-not-a-go-subcommand", "stderr is included in the error")
}
