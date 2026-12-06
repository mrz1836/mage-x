package mage

import (
	"bytes"
	"context"
	"os"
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
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseCommandLine(tt.line)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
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
		{name: "trailing backslash", line: `tool abc\`, wantErr: errCommandLineTrailingEsc},
		{name: "invalid UTF-8", line: "tool \xff", wantErr: errCommandLineInvalidText},
		{name: "NUL byte", line: "tool a\x00b", wantErr: errCommandLineInvalidText},
		{name: "control character", line: "tool a\x07b", wantErr: errCommandLineInvalidText},
		{name: "command separator", line: "tool a;b", wantErr: errCommandLineRejectedArg},
		{name: "separate semicolon", line: "tool a ; rm -rf /", wantErr: errCommandLineRejectedArg},
		{name: "and chain", line: "tool && rm", wantErr: errCommandLineRejectedArg},
		{name: "or chain", line: "tool || rm", wantErr: errCommandLineRejectedArg},
		{name: "pipe", line: "tool | sh", wantErr: errCommandLineRejectedArg},
		{name: "backticks", line: "tool `id`", wantErr: errCommandLineRejectedArg},
		{name: "command substitution", line: "tool $(id)", wantErr: errCommandLineRejectedArg},
		{name: "quoted substitution is still rejected", line: `tool "$(id)"`, wantErr: errCommandLineRejectedArg},
		{name: "redirect", line: "tool > out", wantErr: errCommandLineRejectedArg},
		{name: "input redirect", line: "tool < in", wantErr: errCommandLineRejectedArg},
		{name: "parent directory command", line: "../bin/tool up", wantErr: errCommandLineRejectedArg},
		{name: "empty command name", line: `"" up`, wantErr: errCommandLineRejectedArg},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseCommandLine(tt.line)
			require.ErrorIs(t, err, tt.wantErr)
		})
	}
}

func TestParseCommandLineNamesRejectedArgument(t *testing.T) {
	_, err := ParseCommandLine("migrate up 'a;b'")
	require.ErrorIs(t, err, errCommandLineRejectedArg)
	assert.Contains(t, err.Error(), `argument 3 "a;b"`)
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
			cmd:     ConfiguredCommand{Setting: testCommandSetting, Line: "go version; id"},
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
