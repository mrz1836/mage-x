package mage

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// errFakeRandom is returned by a random source that always fails.
var errFakeRandom = errors.New("no entropy")

// failingReader always fails to read.
type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errFakeRandom }

// repeatingReader yields the same byte forever.
type repeatingReader byte

func (r repeatingReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(r)
	}
	return len(p), nil
}

// sequenceReader yields 0x00 for the first block, 0x01 for the next, and so on.
type sequenceReader struct{ next byte }

func (s *sequenceReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = s.next
	}
	s.next++
	return len(p), nil
}

// testActionsOutput returns an actionsOutput writing to a buffer with env
// lookups served from env.
func testActionsOutput(env map[string]string, random io.Reader) (actionsOutput, *bytes.Buffer) {
	var out bytes.Buffer
	return actionsOutput{
		out:    &out,
		getenv: func(name string) string { return env[name] },
		random: random,
	}, &out
}

// captureActionsStdout redirects os.Stdout while fn runs and returns what it wrote.
func captureActionsStdout(t *testing.T, fn func()) string {
	t.Helper()
	original := os.Stdout
	r, w, err := os.Pipe()
	require.NoError(t, err)
	os.Stdout = w
	defer func() { os.Stdout = original }()

	done := make(chan string)
	go func() {
		var buf bytes.Buffer
		_, copyErr := io.Copy(&buf, r)
		assert.NoError(t, copyErr)
		done <- buf.String()
	}()

	fn()
	require.NoError(t, w.Close())
	return <-done
}

// parseGitHubEnvFile parses a GITHUB_ENV file the way the Actions runner does:
// NAME=value lines and NAME<<DELIM heredocs.
func parseGitHubEnvFile(t *testing.T, content string) map[string]string {
	t.Helper()
	vars := map[string]string{}
	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		line := scanner.Text()
		if name, delimiter, ok := strings.Cut(line, "<<"); ok && !strings.Contains(name, "=") {
			var value []string
			closed := false
			for scanner.Scan() {
				if scanner.Text() == delimiter {
					closed = true
					break
				}
				value = append(value, scanner.Text())
			}
			require.True(t, closed, "heredoc for %s is not closed", name)
			vars[name] = strings.Join(value, "\n")
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		require.True(t, ok, "unexpected line %q", line)
		vars[name] = value
	}
	require.NoError(t, scanner.Err())
	return vars
}

func TestIsGitHubActions(t *testing.T) {
	t.Setenv("GITHUB_ACTIONS", "true")
	assert.True(t, IsGitHubActions())

	t.Setenv("GITHUB_ACTIONS", "")
	assert.False(t, IsGitHubActions())

	t.Setenv("GITHUB_ACTIONS", "1")
	assert.False(t, IsGitHubActions())
}

func TestEmitAnnotationGitHubActions(t *testing.T) {
	tests := []struct {
		name  string
		level AnnotationLevel
		a     Annotation
		want  string
	}{
		{
			name:  "full location",
			level: AnnotationError,
			a:     Annotation{File: "db/migrations/001.sql", Line: 3, Col: 7, Title: "prefer-robust-stmts", Message: "use IF NOT EXISTS"},
			want:  "::error file=db/migrations/001.sql,line=3,col=7,title=prefer-robust-stmts::use IF NOT EXISTS",
		},
		{
			name:  "message only",
			level: AnnotationNotice,
			a:     Annotation{Message: "migrations:lint skipped: no changed migrations"},
			want:  "::notice::migrations:lint skipped: no changed migrations",
		},
		{
			name:  "warning with file only",
			level: AnnotationWarning,
			a:     Annotation{File: "api/openapi.yaml", Message: "deprecated"},
			want:  "::warning file=api/openapi.yaml::deprecated",
		},
		{
			name:  "property values are escaped",
			level: AnnotationError,
			a:     Annotation{File: "a,b:c.sql", Title: "x::y,z%", Message: "m"},
			want:  "::error file=a%2Cb%3Ac.sql,title=x%3A%3Ay%2Cz%25::m",
		},
		{
			name:  "message newlines cannot start another command",
			level: AnnotationError,
			a:     Annotation{Message: "bad\n::add-mask::secret\r\n100%"},
			want:  "::error::bad%0A::add-mask::secret%0D%0A100%25",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o, out := testActionsOutput(map[string]string{"GITHUB_ACTIONS": "true"}, nil)
			require.NoError(t, o.emitAnnotation(tt.level, tt.a))
			assert.Equal(t, tt.want+"\n", out.String())
			assert.Equal(t, 1, strings.Count(out.String(), "\n"), "an annotation is exactly one line")
		})
	}
}

func TestEmitAnnotationLocal(t *testing.T) {
	tests := []struct {
		name  string
		level AnnotationLevel
		a     Annotation
		want  string
	}{
		{
			name:  "full location",
			level: AnnotationError,
			a:     Annotation{File: "db/migrations/001.sql", Line: 3, Col: 7, Title: "rule", Message: "msg"},
			want:  "db/migrations/001.sql:3:7: error: [rule] msg",
		},
		{
			name:  "line without column",
			level: AnnotationWarning,
			a:     Annotation{File: "a.sql", Line: 3, Message: "msg"},
			want:  "a.sql:3: warning: msg",
		},
		{
			name:  "file only",
			level: AnnotationWarning,
			a:     Annotation{File: "a.sql", Col: 2, Message: "msg"},
			want:  "a.sql: warning: msg",
		},
		{
			name:  "no location",
			level: AnnotationNotice,
			a:     Annotation{Message: "skipped"},
			want:  "notice: skipped",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o, out := testActionsOutput(nil, nil)
			require.NoError(t, o.emitAnnotation(tt.level, tt.a))
			assert.Equal(t, tt.want+"\n", out.String())
		})
	}
}

func TestEmitAnnotationRejectsUnknownLevel(t *testing.T) {
	o, out := testActionsOutput(nil, nil)
	require.ErrorIs(t, o.emitAnnotation("fatal", Annotation{Message: "x"}), errAnnotationLevel)
	assert.Empty(t, out.String())
}

func TestEmitAnnotationAndNoticeWriteToStdout(t *testing.T) {
	t.Setenv("GITHUB_ACTIONS", "true")
	got := captureActionsStdout(t, func() {
		require.NoError(t, EmitAnnotation(AnnotationWarning, Annotation{File: "x.go", Line: 1, Message: "m"}))
		require.NoError(t, Notice("check skipped"))
	})
	assert.Equal(t, "::warning file=x.go,line=1::m\n::notice::check skipped\n", got)
}

func TestAppendStepSummary(t *testing.T) {
	t.Run("no-op outside GitHub Actions", func(t *testing.T) {
		o, out := testActionsOutput(nil, nil)
		require.NoError(t, o.appendStepSummary("## Report"))
		assert.Empty(t, out.String())
	})

	t.Run("appends with a trailing newline", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "summary.md")
		o, _ := testActionsOutput(map[string]string{"GITHUB_STEP_SUMMARY": path}, nil)

		require.NoError(t, o.appendStepSummary("## First"))
		require.NoError(t, o.appendStepSummary("## Second\n"))

		got, err := os.ReadFile(path) //nolint:gosec // G304: path is inside the test's temp dir
		require.NoError(t, err)
		assert.Equal(t, "## First\n## Second\n", string(got))
	})

	t.Run("reports an unwritable summary", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "missing-dir", "summary.md")
		o, _ := testActionsOutput(map[string]string{"GITHUB_STEP_SUMMARY": path}, nil)
		err := o.appendStepSummary("x")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "step summary")
	})

	t.Run("exported helper uses the environment", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "summary.md")
		t.Setenv("GITHUB_STEP_SUMMARY", path)
		require.NoError(t, AppendStepSummary("| a | b |"))
		got, err := os.ReadFile(path) //nolint:gosec // G304: path is inside the test's temp dir
		require.NoError(t, err)
		assert.Equal(t, "| a | b |\n", string(got))
	})
}

func TestExportEnvGitHubActions(t *testing.T) {
	t.Run("writes a heredoc with a random delimiter", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "env")
		o, out := testActionsOutput(map[string]string{"GITHUB_ENV": path}, repeatingReader(0xab))

		require.NoError(t, o.exportEnv("DATABASE_URL", "postgres://u:p@localhost:5432/db"))

		got, err := os.ReadFile(path) //nolint:gosec // G304: path is inside the test's temp dir
		require.NoError(t, err)
		delimiter := "MAGEX_EOF_" + strings.Repeat("ab", 16)
		assert.Equal(t, "DATABASE_URL<<"+delimiter+"\npostgres://u:p@localhost:5432/db\n"+delimiter+"\n", string(got))
		assert.Empty(t, out.String(), "nothing is printed in GitHub Actions")
	})

	t.Run("a newline in the value cannot inject another variable", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "env")
		o, _ := testActionsOutput(map[string]string{"GITHUB_ENV": path}, &sequenceReader{})

		value := "first\nINJECTED=1\nNODE_OPTIONS<<EOF\n--require=evil\nEOF"
		require.NoError(t, o.exportEnv("SAFE", value))
		require.NoError(t, o.exportEnv("NEXT", "ok"))

		got, err := os.ReadFile(path) //nolint:gosec // G304: path is inside the test's temp dir
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"SAFE": value, "NEXT": "ok"}, parseGitHubEnvFile(t, string(got)))
	})

	t.Run("a delimiter that occurs in the value is not used", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "env")
		o, _ := testActionsOutput(map[string]string{"GITHUB_ENV": path}, &sequenceReader{})

		firstDelimiter := "MAGEX_EOF_" + strings.Repeat("00", 16)
		value := "line\n" + firstDelimiter + "\nEVIL=1"
		require.NoError(t, o.exportEnv("TRICKY", value))

		got, err := os.ReadFile(path) //nolint:gosec // G304: path is inside the test's temp dir
		require.NoError(t, err)
		secondDelimiter := "MAGEX_EOF_" + strings.Repeat("01", 16)
		assert.True(t, strings.HasPrefix(string(got), "TRICKY<<"+secondDelimiter+"\n"))
		assert.Equal(t, map[string]string{"TRICKY": value}, parseGitHubEnvFile(t, string(got)))
	})

	t.Run("fails when every delimiter collides", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "env")
		o, _ := testActionsOutput(map[string]string{"GITHUB_ENV": path}, repeatingReader(0x00))

		err := o.exportEnv("TRICKY", "MAGEX_EOF_"+strings.Repeat("00", 16))
		require.ErrorIs(t, err, errHeredocDelimiterClash)
		assert.NoFileExists(t, path)
	})

	t.Run("fails when randomness is unavailable", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "env")
		o, _ := testActionsOutput(map[string]string{"GITHUB_ENV": path}, failingReader{})
		require.ErrorIs(t, o.exportEnv("NAME", "v"), errFakeRandom)
	})

	t.Run("exported helper uses crypto/rand and the environment", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "env")
		t.Setenv("GITHUB_ENV", path)
		require.NoError(t, ExportEnv("PGPORT", "55432"))

		got, err := os.ReadFile(path) //nolint:gosec // G304: path is inside the test's temp dir
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"PGPORT": "55432"}, parseGitHubEnvFile(t, string(got)))
	})
}

func TestExportEnvLocal(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  string
	}{
		{name: "plain", value: "55432", want: "export PGPORT='55432'\n"},
		{name: "empty", value: "", want: "export PGPORT=''\n"},
		{name: "single quote", value: "it's", want: `export PGPORT='it'\''s'` + "\n"},
		{name: "shell syntax stays literal", value: "$(id); `id` $HOME", want: "export PGPORT='$(id); `id` $HOME'\n"},
		{name: "multi-line", value: "a\nb", want: "export PGPORT='a\nb'\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o, out := testActionsOutput(nil, failingReader{})
			require.NoError(t, o.exportEnv("PGPORT", tt.value))
			assert.Equal(t, tt.want, out.String())
		})
	}

	t.Run("exported helper prints to stdout", func(t *testing.T) {
		t.Setenv("GITHUB_ENV", "")
		got := captureActionsStdout(t, func() {
			require.NoError(t, ExportEnv("PGHOST", "localhost"))
		})
		assert.Equal(t, "export PGHOST='localhost'\n", got)
	})
}

func TestExportEnvRejectsNames(t *testing.T) {
	invalid := []string{"", "1ABC", "A-B", "A B", "A=B", "A\nB", "Ä", strings.Repeat("A", 256)}
	for _, name := range invalid {
		t.Run("invalid "+name, func(t *testing.T) {
			o, out := testActionsOutput(nil, nil)
			require.ErrorIs(t, o.exportEnv(name, "v"), errExportNameInvalid)
			assert.Empty(t, out.String())
		})
	}

	reserved := []string{
		"GITHUB_TOKEN", "github_path", "RUNNER_TEMP", "ACTIONS_RUNTIME_TOKEN", "INPUT_VERSION", "STATE_X",
		"GIT_SSH_COMMAND", "LD_PRELOAD", "DYLD_INSERT_LIBRARIES", "PATH", "Path", "HOME", "BASH_ENV",
		"NODE_OPTIONS", "IFS", "PS4",
		// The go command and cgo
		"GOFLAGS", "GOSUMDB", "GONOSUMDB", "GOPROXY", "GOTOOLCHAIN", "GOPRIVATE", "goproxy", "GO111MODULE",
		"GOAMD64", "GO386", "GO_EXTLINK_ENABLED", "go_extlink_enabled", "CGO_ENABLED", "CGO_LDFLAGS", "cgo_cflags",
		// The C toolchain
		"CC", "CXX", "AR", "PKG_CONFIG", "GCCGO", "cc",
		// magex settings, including tool pins
		"MAGE_X_SQUAWK_SHA256_LINUX_AMD64", "MAGE_X_SQUAWK_VERSION", "MAGE_X_BASE_REF", "MAGEX_CI_SKIP_STEP_SUMMARY",
		// Proxies and CA bundles, in any case
		"HTTP_PROXY", "HTTPS_PROXY", "https_proxy", "No_Proxy", "ALL_PROXY", "SSL_CERT_FILE", "SSL_CERT_DIR",
		"CURL_CA_BUNDLE", "REQUESTS_CA_BUNDLE", "NODE_EXTRA_CA_CERTS",
		// Settings that load code or configuration from elsewhere
		"XDG_CONFIG_HOME", "XDG_DATA_DIRS", "JDK_JAVA_OPTIONS", "JAVA_TOOL_OPTIONS", "_JAVA_OPTIONS",
		"GCONV_PATH", "LESSOPEN", "LESSCLOSE", "ZDOTDIR", "ENV", "DOTNET_STARTUP_HOOKS",
		"NPM_CONFIG_REGISTRY", "npm_config_userconfig", "PIP_INDEX_URL", "PIP_CONFIG_FILE",
		"PYTHONPATH", "PYTHONSTARTUP", "PYTHONHOME", "PERL5OPT", "PERL5LIB", "RUBYOPT",
	}
	for _, name := range reserved {
		t.Run("reserved "+name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "env")
			o, _ := testActionsOutput(map[string]string{"GITHUB_ENV": path}, repeatingReader(1))
			require.ErrorIs(t, o.exportEnv(name, "v"), errExportNameReserved)
			assert.NoFileExists(t, path)
		})
	}

	t.Run("allowed names", func(t *testing.T) {
		for _, name := range []string{
			"DATABASE_URL", "_PRIVATE", "pgport", "PGHOST", "GITHUBX", "MAGE_XX", "HTTP_PORT",
			// Other tools' names that only look like Go or C toolchain names
			"GOOGLE_PROJECT", "GOOSE_DBSTRING", "GOOSE_DRIVER", "GO_COVERAGE_PERCENT", "CCACHE_DIR", "ARCH",
		} {
			o, _ := testActionsOutput(nil, nil)
			require.NoError(t, o.exportEnv(name, "v"), name)
		}
	})
}

func TestExportEnvRejectsNULInValue(t *testing.T) {
	o, out := testActionsOutput(nil, nil)
	require.ErrorIs(t, o.exportEnv("NAME", "a\x00b"), errExportValueInvalid)
	assert.Empty(t, out.String())
}

func TestAppendToFileReportsOpenFailure(t *testing.T) {
	err := appendToFile(filepath.Join(t.TempDir(), "missing", "file"), "x", "GITHUB_ENV")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to open GITHUB_ENV file")
}
