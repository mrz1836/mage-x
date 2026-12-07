package env

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestProcessValue tests the processValue function with various input formats.
// literal marks values that must not be expanded (single-quoted values).
func TestProcessValue(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
		literal  bool
	}{
		{
			name:     "plain_value",
			input:    "hello",
			expected: "hello",
		},
		{
			name:     "double_quoted",
			input:    `"hello world"`,
			expected: "hello world",
		},
		{
			name:     "single_quoted",
			input:    `'hello world'`,
			expected: "hello world",
			literal:  true,
		},
		{
			name:     "inline_comment_space",
			input:    "value # comment",
			expected: "value",
		},
		{
			name:     "inline_comment_tab",
			input:    "value\t# comment",
			expected: "value",
		},
		{
			name:     "hash_no_space_not_comment",
			input:    "value#notcomment",
			expected: "value#notcomment",
		},
		{
			name:     "url_preserved",
			input:    "https://example.com/path#anchor",
			expected: "https://example.com/path#anchor",
		},
		{
			name:     "empty_string",
			input:    "",
			expected: "",
		},
		{
			name:     "whitespace_only",
			input:    "   ",
			expected: "",
		},
		{
			name:     "empty_double_quotes",
			input:    `""`,
			expected: "",
		},
		{
			name:     "empty_single_quotes",
			input:    `''`,
			expected: "",
			literal:  true,
		},
		{
			name:     "hash_in_double_quotes",
			input:    `"value # with hash"`,
			expected: "value # with hash",
		},
		{
			name:     "hash_in_single_quotes",
			input:    `'value # with hash'`,
			expected: "value # with hash",
			literal:  true,
		},
		{
			name:     "single_quoted_reference",
			input:    `'${HOME}'`,
			expected: "${HOME}",
			literal:  true,
		},
		{
			name:     "single_quoted_inline_comment",
			input:    `'value' # comment`,
			expected: "value",
			literal:  true,
		},
		{
			name:     "single_quoted_inline_comment_tab",
			input:    "'value'\t# comment",
			expected: "value",
			literal:  true,
		},
		{
			name:     "single_quoted_inline_comment_with_quote",
			input:    `'value' # it's a comment`,
			expected: "value",
			literal:  true,
		},
		{
			name:     "double_quoted_inline_comment",
			input:    `"value" # comment`,
			expected: "value",
		},
		{
			name:     "escaped_quote_and_hash_inside_double_quotes",
			input:    `"foo \" # bar"`,
			expected: `foo \" # bar`,
		},
		{
			name:     "escaped_quotes_inside_double_quotes",
			input:    `"say \"hi\""`,
			expected: `say \"hi\"`,
		},
		{
			name:     "escaped_quote_inside_double_quotes_inline_comment",
			input:    `"foo \" bar" # comment`,
			expected: `foo \" bar`,
		},
		{
			name:     "escaped_backslash_before_closing_double_quote",
			input:    `"value\\" # comment`,
			expected: `value\\`,
		},
		{
			name:     "backslash_does_not_escape_in_single_quotes",
			input:    `'value\' # comment`,
			expected: `value\`,
			literal:  true,
		},
		{
			name:     "apostrophe_inside_single_quotes",
			input:    `'it's'`,
			expected: "it's",
			literal:  true,
		},
		{
			name:     "double_quotes_inside_single_quotes",
			input:    `'say "hi"'`,
			expected: `say "hi"`,
			literal:  true,
		},
		{
			name:     "single_quotes_inside_double_quotes",
			input:    `"it's"`,
			expected: "it's",
		},
		{
			name:     "unterminated_single_quote_unquoted",
			input:    `'value`,
			expected: `'value`,
		},
		{
			name:     "lone_single_quote_unquoted",
			input:    `'`,
			expected: `'`,
		},
		{
			name:     "mismatched_quotes_unquoted",
			input:    `'value"`,
			expected: `'value"`,
		},
		{
			name:     "text_after_closing_quote_unquoted",
			input:    `'value' more`,
			expected: `'value' more`,
		},
		{
			name:     "hash_directly_after_closing_quote_unquoted",
			input:    `'value'#tag`,
			expected: `'value'#tag`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, expand := processValue(tt.input)
			require.Equal(t, tt.expected, result)
			require.Equal(t, !tt.literal, expand, "expand flag for %q", tt.input)
		})
	}
}

// TestIsCILoader tests the isCI function with various CI environment variable states.
func TestIsCILoader(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		setEnv   bool
		expected bool
	}{
		{
			name:     "ci_true",
			envValue: "true",
			setEnv:   true,
			expected: true,
		},
		{
			name:     "ci_false",
			envValue: "false",
			setEnv:   true,
			expected: false,
		},
		{
			name:     "ci_unset",
			setEnv:   false,
			expected: false,
		},
		{
			name:     "ci_empty",
			envValue: "",
			setEnv:   true,
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Save and restore CI env var
			origCI, hadCI := os.LookupEnv("CI")
			t.Cleanup(func() {
				if hadCI {
					require.NoError(t, os.Setenv("CI", origCI))
				} else {
					require.NoError(t, os.Unsetenv("CI"))
				}
			})

			if tt.setEnv {
				require.NoError(t, os.Setenv("CI", tt.envValue))
			} else {
				require.NoError(t, os.Unsetenv("CI"))
			}

			require.Equal(t, tt.expected, isCI())
		})
	}
}

// TestHasEnvFiles tests the hasEnvFiles function.
func TestHasEnvFiles(t *testing.T) {
	t.Run("with_env_files", func(t *testing.T) {
		tmpDir := t.TempDir()
		err := os.WriteFile(filepath.Join(tmpDir, "00-core.env"), []byte("KEY=val"), 0o600)
		require.NoError(t, err)

		require.True(t, hasEnvFiles(tmpDir))
	})

	t.Run("empty_directory", func(t *testing.T) {
		tmpDir := t.TempDir()
		require.False(t, hasEnvFiles(tmpDir))
	})

	t.Run("nonexistent_directory", func(t *testing.T) {
		require.False(t, hasEnvFiles("/nonexistent/path/env"))
	})

	t.Run("file_not_directory", func(t *testing.T) {
		tmpDir := t.TempDir()
		filePath := filepath.Join(tmpDir, "notadir")
		err := os.WriteFile(filePath, []byte("data"), 0o600)
		require.NoError(t, err)

		require.False(t, hasEnvFiles(filePath))
	})

	t.Run("non_env_files_only", func(t *testing.T) {
		tmpDir := t.TempDir()
		err := os.WriteFile(filepath.Join(tmpDir, "readme.md"), []byte("# readme"), 0o600)
		require.NoError(t, err)

		require.False(t, hasEnvFiles(tmpDir))
	})
}

// TestFindEnvDir tests the findEnvDir function.
func TestFindEnvDir(t *testing.T) {
	t.Run("found", func(t *testing.T) {
		tmpDir := t.TempDir()
		envDir := filepath.Join(tmpDir, ".github", "env")
		require.NoError(t, os.MkdirAll(envDir, 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(envDir, "00-core.env"), []byte("KEY=val"), 0o600))

		result := findEnvDir(tmpDir)
		require.Equal(t, envDir, result)
	})

	t.Run("not_found", func(t *testing.T) {
		tmpDir := t.TempDir()
		result := findEnvDir(tmpDir)
		require.Empty(t, result)
	})

	t.Run("dir_without_env_files", func(t *testing.T) {
		tmpDir := t.TempDir()
		envDir := filepath.Join(tmpDir, ".github", "env")
		require.NoError(t, os.MkdirAll(envDir, 0o750))
		// Directory exists but has no .env files
		require.NoError(t, os.WriteFile(filepath.Join(envDir, "readme.txt"), []byte("not an env"), 0o600))

		result := findEnvDir(tmpDir)
		require.Empty(t, result)
	})
}

// TestLoadEnvDir tests the LoadEnvDir function.
func TestLoadEnvDir(t *testing.T) {
	t.Run("sort_order", func(t *testing.T) {
		tmpDir := t.TempDir()
		// Create files in reverse order to test sorting
		require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "20-tools.env"), []byte("TOOL_VAR=tools"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "00-core.env"), []byte("CORE_VAR=core\nTOOL_VAR=from_core"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "10-build.env"), []byte("BUILD_VAR=build"), 0o600))

		t.Cleanup(func() {
			require.NoError(t, os.Unsetenv("CORE_VAR"))
			require.NoError(t, os.Unsetenv("BUILD_VAR"))
			require.NoError(t, os.Unsetenv("TOOL_VAR"))
		})

		err := LoadEnvDir(tmpDir, false)
		require.NoError(t, err)

		require.Equal(t, "core", os.Getenv("CORE_VAR"))
		require.Equal(t, "build", os.Getenv("BUILD_VAR"))
		// 20-tools.env loads after 00-core.env, so "tools" wins over "from_core"
		require.Equal(t, "tools", os.Getenv("TOOL_VAR"))
	})

	t.Run("skip_local_true", func(t *testing.T) {
		tmpDir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "00-core.env"), []byte("SKIP_CORE=core"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "99-local.env"), []byte("SKIP_LOCAL=local"), 0o600))

		t.Cleanup(func() {
			require.NoError(t, os.Unsetenv("SKIP_CORE"))
			require.NoError(t, os.Unsetenv("SKIP_LOCAL"))
		})

		err := LoadEnvDir(tmpDir, true)
		require.NoError(t, err)

		require.Equal(t, "core", os.Getenv("SKIP_CORE"))
		require.Empty(t, os.Getenv("SKIP_LOCAL"), "99-local.env should be skipped when skipLocal=true")
	})

	t.Run("skip_local_false", func(t *testing.T) {
		tmpDir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "00-core.env"), []byte("NOSKIP_CORE=core"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "99-local.env"), []byte("NOSKIP_LOCAL=local"), 0o600))

		t.Cleanup(func() {
			require.NoError(t, os.Unsetenv("NOSKIP_CORE"))
			require.NoError(t, os.Unsetenv("NOSKIP_LOCAL"))
		})

		err := LoadEnvDir(tmpDir, false)
		require.NoError(t, err)

		require.Equal(t, "core", os.Getenv("NOSKIP_CORE"))
		require.Equal(t, "local", os.Getenv("NOSKIP_LOCAL"), "99-local.env should be loaded when skipLocal=false")
	})

	t.Run("not_directory", func(t *testing.T) {
		tmpDir := t.TempDir()
		filePath := filepath.Join(tmpDir, "afile")
		require.NoError(t, os.WriteFile(filePath, []byte("data"), 0o600))

		err := LoadEnvDir(filePath, false)
		require.Error(t, err)
		require.ErrorIs(t, err, ErrNotDirectory)
	})

	t.Run("no_env_files", func(t *testing.T) {
		tmpDir := t.TempDir()
		// Empty directory
		err := LoadEnvDir(tmpDir, false)
		require.Error(t, err)
		require.ErrorIs(t, err, ErrNoEnvFiles)
	})

	t.Run("nonexistent_directory", func(t *testing.T) {
		err := LoadEnvDir("/nonexistent/path/env", false)
		require.Error(t, err)
	})

	t.Run("non_env_files_ignored", func(t *testing.T) {
		tmpDir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "00-core.env"), []byte("IGN_VAR=present"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "readme.md"), []byte("# readme"), 0o600))

		t.Cleanup(func() {
			require.NoError(t, os.Unsetenv("IGN_VAR"))
		})

		err := LoadEnvDir(tmpDir, false)
		require.NoError(t, err)
		require.Equal(t, "present", os.Getenv("IGN_VAR"))
	})

	t.Run("cross_file_variable_expansion", func(t *testing.T) {
		tmpDir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "00-core.env"), []byte("XBASE=/opt/app"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "10-paths.env"), []byte("XPATH=${XBASE}/bin"), 0o600))

		t.Cleanup(func() {
			require.NoError(t, os.Unsetenv("XBASE"))
			require.NoError(t, os.Unsetenv("XPATH"))
		})

		err := LoadEnvDir(tmpDir, false)
		require.NoError(t, err)
		require.Equal(t, "/opt/app", os.Getenv("XBASE"))
		require.Equal(t, "/opt/app/bin", os.Getenv("XPATH"))
	})
}

// TestLoadEnvFiles_ModularPreferred tests that LoadEnvFiles prefers modular env over legacy.
func TestLoadEnvFiles_ModularPreferred(t *testing.T) {
	t.Run("modular_preferred_over_legacy", func(t *testing.T) {
		tmpDir := t.TempDir()

		// Create modular env dir
		envDir := filepath.Join(tmpDir, ".github", "env")
		require.NoError(t, os.MkdirAll(envDir, 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(envDir, "00-core.env"), []byte("MOD_PREF_VAR=modular"), 0o600))

		// Create legacy .env file with a different value
		require.NoError(t, os.WriteFile(filepath.Join(tmpDir, ".env"), []byte("MOD_PREF_VAR=legacy"), 0o600))

		t.Cleanup(func() {
			require.NoError(t, os.Unsetenv("MOD_PREF_VAR"))
		})

		err := LoadEnvFiles(tmpDir)
		require.NoError(t, err)
		require.Equal(t, "modular", os.Getenv("MOD_PREF_VAR"),
			"modular env dir should be preferred over legacy files")
	})

	t.Run("legacy_fallback", func(t *testing.T) {
		tmpDir := t.TempDir()

		// No modular dir, only legacy .env
		require.NoError(t, os.WriteFile(filepath.Join(tmpDir, ".env"), []byte("LEG_FB_VAR=legacy"), 0o600))

		t.Cleanup(func() {
			require.NoError(t, os.Unsetenv("LEG_FB_VAR"))
		})

		err := LoadEnvFiles(tmpDir)
		require.NoError(t, err)
		require.Equal(t, "legacy", os.Getenv("LEG_FB_VAR"),
			"should fall back to legacy when no modular dir exists")
	})

	t.Run("ci_skips_local", func(t *testing.T) {
		tmpDir := t.TempDir()

		// Create modular env dir with 99-local.env
		envDir := filepath.Join(tmpDir, ".github", "env")
		require.NoError(t, os.MkdirAll(envDir, 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(envDir, "00-core.env"), []byte("CI_CORE=core"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(envDir, "99-local.env"), []byte("CI_LOCAL=local"), 0o600))

		// Save and restore CI env var
		origCI, hadCI := os.LookupEnv("CI")
		t.Cleanup(func() {
			if hadCI {
				require.NoError(t, os.Setenv("CI", origCI))
			} else {
				require.NoError(t, os.Unsetenv("CI"))
			}
			require.NoError(t, os.Unsetenv("CI_CORE"))
			require.NoError(t, os.Unsetenv("CI_LOCAL"))
		})

		require.NoError(t, os.Setenv("CI", "true"))

		err := LoadEnvFiles(tmpDir)
		require.NoError(t, err)
		require.Equal(t, "core", os.Getenv("CI_CORE"))
		require.Empty(t, os.Getenv("CI_LOCAL"),
			"99-local.env should be skipped in CI")
	})
}

// TestLoadEnvFile tests the loadEnvFile function with various input formats.
// This validates the core .env parsing logic including comments, whitespace,
// and special characters.
func TestLoadEnvFile(t *testing.T) {
	tests := []struct {
		name     string
		content  string
		expected map[string]string
		wantErr  bool
	}{
		{
			name:    "basic_key_value",
			content: "KEY=value",
			expected: map[string]string{
				"KEY": "value",
			},
		},
		{
			name:    "inline_comment",
			content: "KEY=value # this is a comment",
			expected: map[string]string{
				"KEY": "value",
			},
		},
		{
			name:    "equals_in_value",
			content: "KEY=a=b=c",
			expected: map[string]string{
				"KEY": "a=b=c",
			},
		},
		{
			name:    "empty_value",
			content: "KEY=",
			expected: map[string]string{
				"KEY": "",
			},
		},
		{
			name:     "no_separator_skipped",
			content:  "KEYONLY",
			expected: map[string]string{},
		},
		{
			name:     "blank_line_skipped",
			content:  "\n\n",
			expected: map[string]string{},
		},
		{
			name:     "comment_line_skipped",
			content:  "# this is a comment",
			expected: map[string]string{},
		},
		{
			name:    "whitespace_trimmed",
			content: "  KEY  =  value  ",
			expected: map[string]string{
				"KEY": "value",
			},
		},
		{
			name:    "unicode_value",
			content: "KEY=日本語", //nolint:gosmopolitan // Intentional Unicode test
			expected: map[string]string{
				"KEY": "日本語", //nolint:gosmopolitan // Intentional Unicode test
			},
		},
		{
			name:    "crlf_line_endings",
			content: "KEY=value\r\n",
			expected: map[string]string{
				"KEY": "value",
			},
		},
		{
			name: "multiple_variables",
			content: `VAR1=value1
VAR2=value2
VAR3=value3`,
			expected: map[string]string{
				"VAR1": "value1",
				"VAR2": "value2",
				"VAR3": "value3",
			},
		},
		{
			name: "mixed_content",
			content: `# Header comment
VAR1=value1

# Another comment
VAR2=value2 # inline comment

EMPTY=
INVALID_LINE
VAR3=has=equals=signs`,
			expected: map[string]string{
				"VAR1":  "value1",
				"VAR2":  "value2",
				"EMPTY": "",
				"VAR3":  "has=equals=signs",
			},
		},
		{
			name:    "hash_at_start_of_value",
			content: "KEY=#startswithash",
			expected: map[string]string{
				"KEY": "#startswithash",
			},
		},
		{
			name:    "special_characters_in_key",
			content: "MY_VAR_123=value",
			expected: map[string]string{
				"MY_VAR_123": "value",
			},
		},
		{
			name:    "spaces_around_equals",
			content: "KEY = value",
			expected: map[string]string{
				"KEY": "value",
			},
		},
		{
			name:    "export_prefix",
			content: "export MY_KEY=exported_value",
			expected: map[string]string{
				"MY_KEY": "exported_value",
			},
		},
		{
			name:    "export_prefix_with_spaces",
			content: "export  MY_KEY2 = spaced_export",
			expected: map[string]string{
				"MY_KEY2": "spaced_export",
			},
		},
		{
			name:    "double_quoted_value",
			content: `KEY="hello world"`,
			expected: map[string]string{
				"KEY": "hello world",
			},
		},
		{
			name:    "single_quoted_value",
			content: `KEY='hello world'`,
			expected: map[string]string{
				"KEY": "hello world",
			},
		},
		{
			name:    "double_quoted_with_hash",
			content: `KEY="value # not a comment"`,
			expected: map[string]string{
				"KEY": "value # not a comment",
			},
		},
		{
			name:    "single_quoted_with_hash",
			content: `KEY='value # not a comment'`,
			expected: map[string]string{
				"KEY": "value # not a comment",
			},
		},
		{
			name:    "hash_without_space_preserved",
			content: "URL=https://example.com/path#section",
			expected: map[string]string{
				"URL": "https://example.com/path#section",
			},
		},
		{
			name:    "tab_before_comment",
			content: "KEY=value\t# tab comment",
			expected: map[string]string{
				"KEY": "value",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create temp file with test content
			tmpDir := t.TempDir()
			envFile := filepath.Join(tmpDir, ".env")
			err := os.WriteFile(envFile, []byte(tt.content), 0o600)
			require.NoError(t, err, "failed to create test env file")

			// Clear any existing test vars and track what we set
			for key := range tt.expected {
				require.NoError(t, os.Unsetenv(key))
			}
			t.Cleanup(func() {
				for key := range tt.expected {
					require.NoError(t, os.Unsetenv(key))
				}
			})

			// Load the env file
			err = loadEnvFile(envFile)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)

			// Verify expected values
			for key, expectedValue := range tt.expected {
				actualValue := os.Getenv(key)
				require.Equal(t, expectedValue, actualValue,
					"key %s: expected %q, got %q", key, expectedValue, actualValue)
			}
		})
	}
}

// TestLoadEnvFile_NonExistentFile verifies that loading a non-existent file
// returns an error (not nil).
func TestLoadEnvFile_NonExistentFile(t *testing.T) {
	err := loadEnvFile("/nonexistent/path/.env")
	require.Error(t, err, "loading non-existent file should return error")
}

// TestExpandVariables tests variable expansion in .env values.
// This validates both ${VAR} and $VAR formats, as well as local var priority.
func TestExpandVariables(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		localVars map[string]string
		envVars   map[string]string
		expected  string
	}{
		{
			name:      "brace_format_from_env",
			input:     "${TEST_HOME}",
			localVars: map[string]string{},
			envVars:   map[string]string{"TEST_HOME": "/home/test"},
			expected:  "/home/test",
		},
		{
			name:      "brace_format_from_local",
			input:     "${TEST_DB}",
			localVars: map[string]string{"TEST_DB": "local_value"},
			envVars:   map[string]string{"TEST_DB": "env_value"},
			expected:  "local_value",
		},
		{
			name:      "dollar_simple_from_env",
			input:     "$TEST_PATH",
			localVars: map[string]string{},
			envVars:   map[string]string{"TEST_PATH": "/usr/bin"},
			expected:  "/usr/bin",
		},
		{
			name:      "dollar_simple_from_local",
			input:     "$TEST_VAR",
			localVars: map[string]string{"TEST_VAR": "local"},
			envVars:   map[string]string{"TEST_VAR": "env"},
			expected:  "local",
		},
		{
			name:      "mixed_text_with_braces",
			input:     "path/${TEST_DIR}/file",
			localVars: map[string]string{"TEST_DIR": "subdir"},
			envVars:   map[string]string{},
			expected:  "path/subdir/file",
		},
		{
			name:      "multiple_brace_expansions",
			input:     "${TEST_A}${TEST_B}",
			localVars: map[string]string{"TEST_A": "hello", "TEST_B": "world"},
			envVars:   map[string]string{},
			expected:  "helloworld",
		},
		{
			name:      "undefined_variable",
			input:     "${TEST_MISSING}",
			localVars: map[string]string{},
			envVars:   map[string]string{},
			expected:  "",
		},
		{
			name:      "unclosed_brace",
			input:     "${TEST_OPEN",
			localVars: map[string]string{},
			envVars:   map[string]string{},
			// Unclosed brace falls through to $VAR handling, which treats
			// "{TEST_OPEN" as varName and looks it up (returns empty)
			expected: "",
		},
		{
			name:      "dollar_with_space_not_expanded",
			input:     "$TEST_VAR some text",
			localVars: map[string]string{"TEST_VAR": "value"},
			envVars:   map[string]string{},
			expected:  "$TEST_VAR some text",
		},
		{
			name:      "no_variables",
			input:     "plain text value",
			localVars: map[string]string{},
			envVars:   map[string]string{},
			expected:  "plain text value",
		},
		{
			name:      "empty_input",
			input:     "",
			localVars: map[string]string{},
			envVars:   map[string]string{},
			expected:  "",
		},
		{
			name:      "nested_braces_sequential",
			input:     "prefix_${TEST_X}_middle_${TEST_Y}_suffix",
			localVars: map[string]string{"TEST_X": "first", "TEST_Y": "second"},
			envVars:   map[string]string{},
			expected:  "prefix_first_middle_second_suffix",
		},
		{
			name:      "dollar_only",
			input:     "$",
			localVars: map[string]string{},
			envVars:   map[string]string{},
			// Single "$" triggers $VAR handling with empty varName,
			// os.Getenv("") returns empty string
			expected: "",
		},
		{
			name:      "dollar_brace_only",
			input:     "${}",
			localVars: map[string]string{},
			envVars:   map[string]string{},
			expected:  "",
		},
		{
			name:      "substituted_reference_not_reexpanded",
			input:     "run ${TEST_CMD}",
			localVars: map[string]string{"TEST_CMD": "migrate ${TEST_URL} up"},
			envVars:   map[string]string{"TEST_URL": "postgres://db"},
			expected:  "run migrate ${TEST_URL} up",
		},
		{
			name:      "self_reference_terminates",
			input:     "${TEST_SELF}",
			localVars: map[string]string{"TEST_SELF": "${TEST_SELF}"},
			envVars:   map[string]string{},
			expected:  "${TEST_SELF}",
		},
		{
			name:      "substituted_bare_dollar_not_reexpanded",
			input:     "${TEST_SECRET}",
			localVars: map[string]string{},
			envVars:   map[string]string{"TEST_SECRET": "$TEST_PATH", "TEST_PATH": "/usr/bin"},
			expected:  "$TEST_PATH",
		},
		{
			name:      "empty_substitution_then_bare_reference",
			input:     "${TEST_MISSING}$TEST_PATH",
			localVars: map[string]string{},
			envVars:   map[string]string{"TEST_PATH": "/usr/bin"},
			expected:  "/usr/bin",
		},
		{
			name:      "bare_reference_then_empty_substitution",
			input:     "$TEST_PATH${TEST_MISSING}",
			localVars: map[string]string{},
			envVars:   map[string]string{"TEST_PATH": "/usr/bin"},
			expected:  "/usr/bin",
		},
		{
			name:      "bare_reference_with_inserted_text_kept",
			input:     "$TEST_PATH${TEST_DIR}",
			localVars: map[string]string{"TEST_DIR": "sub"},
			envVars:   map[string]string{"TEST_PATH": "/usr/bin"},
			// The name would include substituted text, so the bare form does not apply
			expected: "$TEST_PATHsub",
		},
		{
			name:      "dollar_not_at_start_kept",
			input:     "prefix$TEST_VAR",
			localVars: map[string]string{"TEST_VAR": "value"},
			envVars:   map[string]string{},
			expected:  "prefix$TEST_VAR",
		},
		{
			name:      "dollar_with_suffix_uses_whole_rest_as_name",
			input:     "$TEST_HOME/bin",
			localVars: map[string]string{"TEST_HOME": "/home/test"},
			envVars:   map[string]string{},
			// The bare form takes everything after "$" as the name ("TEST_HOME/bin"),
			// which is unset; ${TEST_HOME}/bin is the supported spelling
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Set up environment variables
			for key, value := range tt.envVars {
				require.NoError(t, os.Setenv(key, value))
			}
			t.Cleanup(func() {
				for key := range tt.envVars {
					require.NoError(t, os.Unsetenv(key))
				}
			})

			result := expandVariables(tt.input, tt.localVars)
			require.Equal(t, tt.expected, result,
				"expandVariables(%q) = %q, want %q", tt.input, result, tt.expected)
		})
	}
}

// TestLoadEnvFiles tests the public LoadEnvFiles function.
// This validates file loading order, priority, and error handling.
func TestLoadEnvFiles(t *testing.T) {
	t.Run("single_file", func(t *testing.T) {
		tmpDir := t.TempDir()

		// Create .env file
		envContent := "SINGLE_TEST_VAR=single_value"
		err := os.WriteFile(filepath.Join(tmpDir, ".env"), []byte(envContent), 0o600)
		require.NoError(t, err)

		t.Cleanup(func() {
			require.NoError(t, os.Unsetenv("SINGLE_TEST_VAR"))
		})

		err = LoadEnvFiles(tmpDir)
		require.NoError(t, err)
		require.Equal(t, "single_value", os.Getenv("SINGLE_TEST_VAR"))
	})

	t.Run("priority_ordering", func(t *testing.T) {
		tmpDir := t.TempDir()

		// Create .env.base (lowest priority)
		err := os.WriteFile(filepath.Join(tmpDir, ".env.base"),
			[]byte("PRIORITY_TEST=base"), 0o600)
		require.NoError(t, err)

		// Create .env (highest priority)
		err = os.WriteFile(filepath.Join(tmpDir, ".env"),
			[]byte("PRIORITY_TEST=highest"), 0o600)
		require.NoError(t, err)

		t.Cleanup(func() {
			require.NoError(t, os.Unsetenv("PRIORITY_TEST"))
		})

		err = LoadEnvFiles(tmpDir)
		require.NoError(t, err)
		require.Equal(t, "highest", os.Getenv("PRIORITY_TEST"),
			".env should override .env.base")
	})

	t.Run("multiple_base_paths", func(t *testing.T) {
		tmpDir1 := t.TempDir()
		tmpDir2 := t.TempDir()

		// Create .env in first directory
		err := os.WriteFile(filepath.Join(tmpDir1, ".env"),
			[]byte("MULTI_PATH_VAR1=dir1"), 0o600)
		require.NoError(t, err)

		// Create .env in second directory
		err = os.WriteFile(filepath.Join(tmpDir2, ".env"),
			[]byte("MULTI_PATH_VAR2=dir2"), 0o600)
		require.NoError(t, err)

		t.Cleanup(func() {
			require.NoError(t, os.Unsetenv("MULTI_PATH_VAR1"))
			require.NoError(t, os.Unsetenv("MULTI_PATH_VAR2"))
		})

		err = LoadEnvFiles(tmpDir1, tmpDir2)
		require.NoError(t, err)
		require.Equal(t, "dir1", os.Getenv("MULTI_PATH_VAR1"))
		require.Equal(t, "dir2", os.Getenv("MULTI_PATH_VAR2"))
	})

	t.Run("nonexistent_files_no_error", func(t *testing.T) {
		tmpDir := t.TempDir()
		// Don't create any .env files

		err := LoadEnvFiles(tmpDir)
		require.NoError(t, err, "should not error when no .env files exist")
	})

	t.Run("default_cwd_when_no_paths", func(t *testing.T) {
		// Save and restore working directory
		originalWd, err := os.Getwd()
		require.NoError(t, err)

		tmpDir := t.TempDir()
		err = os.Chdir(tmpDir)
		require.NoError(t, err)
		t.Cleanup(func() {
			require.NoError(t, os.Chdir(originalWd))
			require.NoError(t, os.Unsetenv("CWD_TEST_VAR"))
		})

		// Create .env in temp directory (now cwd)
		err = os.WriteFile(filepath.Join(tmpDir, ".env"),
			[]byte("CWD_TEST_VAR=cwd_value"), 0o600)
		require.NoError(t, err)

		err = LoadEnvFiles() // No paths = use cwd
		require.NoError(t, err)
		require.Equal(t, "cwd_value", os.Getenv("CWD_TEST_VAR"))
	})

	t.Run("variable_expansion_between_files", func(t *testing.T) {
		tmpDir := t.TempDir()

		// Create .env.base with base variable
		err := os.WriteFile(filepath.Join(tmpDir, ".env.base"),
			[]byte("BASE_VAR=base"), 0o600)
		require.NoError(t, err)

		// Create .env that references the base variable
		err = os.WriteFile(filepath.Join(tmpDir, ".env"),
			[]byte("EXPANDED_VAR=prefix_${BASE_VAR}_suffix"), 0o600)
		require.NoError(t, err)

		t.Cleanup(func() {
			require.NoError(t, os.Unsetenv("BASE_VAR"))
			require.NoError(t, os.Unsetenv("EXPANDED_VAR"))
		})

		err = LoadEnvFiles(tmpDir)
		require.NoError(t, err)
		require.Equal(t, "prefix_base_suffix", os.Getenv("EXPANDED_VAR"))
	})

	t.Run("github_env_directory", func(t *testing.T) {
		tmpDir := t.TempDir()

		// Create .github directory
		githubDir := filepath.Join(tmpDir, ".github")
		err := os.MkdirAll(githubDir, 0o750)
		require.NoError(t, err)

		// Create .github/.env.base
		err = os.WriteFile(filepath.Join(githubDir, ".env.base"),
			[]byte("GITHUB_BASE_VAR=github_base"), 0o600)
		require.NoError(t, err)

		t.Cleanup(func() {
			require.NoError(t, os.Unsetenv("GITHUB_BASE_VAR"))
		})

		err = LoadEnvFiles(tmpDir)
		require.NoError(t, err)
		require.Equal(t, "github_base", os.Getenv("GITHUB_BASE_VAR"))
	})
}

// TestLoadStartupEnv tests the LoadStartupEnv convenience function.
// This validates parent directory searching and priority.
func TestLoadStartupEnv(t *testing.T) {
	t.Run("loads_from_cwd", func(t *testing.T) {
		// Save original working directory
		originalWd, err := os.Getwd()
		require.NoError(t, err)

		// Create nested directory structure
		tmpDir := t.TempDir()
		childDir := filepath.Join(tmpDir, "child")
		err = os.MkdirAll(childDir, 0o750)
		require.NoError(t, err)

		// Create .env in child directory
		err = os.WriteFile(filepath.Join(childDir, ".env"),
			[]byte("STARTUP_CWD_VAR=cwd_value"), 0o600)
		require.NoError(t, err)

		// Change to child directory
		err = os.Chdir(childDir)
		require.NoError(t, err)
		t.Cleanup(func() {
			require.NoError(t, os.Chdir(originalWd))
			require.NoError(t, os.Unsetenv("STARTUP_CWD_VAR"))
		})

		err = LoadStartupEnv()
		require.NoError(t, err)
		require.Equal(t, "cwd_value", os.Getenv("STARTUP_CWD_VAR"))
	})

	t.Run("searches_parent_directories", func(t *testing.T) {
		originalWd, err := os.Getwd()
		require.NoError(t, err)

		// Create nested directory structure
		tmpDir := t.TempDir()
		level1 := filepath.Join(tmpDir, "level1")
		level2 := filepath.Join(level1, "level2")
		level3 := filepath.Join(level2, "level3")
		err = os.MkdirAll(level3, 0o750)
		require.NoError(t, err)

		// Create .env only in tmpDir (3 levels up)
		err = os.WriteFile(filepath.Join(tmpDir, ".env"),
			[]byte("PARENT_SEARCH_VAR=found_in_parent"), 0o600)
		require.NoError(t, err)

		// Change to deepest directory
		err = os.Chdir(level3)
		require.NoError(t, err)
		t.Cleanup(func() {
			require.NoError(t, os.Chdir(originalWd))
			require.NoError(t, os.Unsetenv("PARENT_SEARCH_VAR"))
		})

		err = LoadStartupEnv()
		require.NoError(t, err)
		require.Equal(t, "found_in_parent", os.Getenv("PARENT_SEARCH_VAR"))
	})

	t.Run("local_overrides_parent", func(t *testing.T) {
		originalWd, err := os.Getwd()
		require.NoError(t, err)

		// Create nested directory structure
		tmpDir := t.TempDir()
		childDir := filepath.Join(tmpDir, "child")
		err = os.MkdirAll(childDir, 0o750)
		require.NoError(t, err)

		// Create .env in parent with one value
		err = os.WriteFile(filepath.Join(tmpDir, ".env"),
			[]byte("OVERRIDE_VAR=parent_value"), 0o600)
		require.NoError(t, err)

		// Create .env in child with different value
		err = os.WriteFile(filepath.Join(childDir, ".env"),
			[]byte("OVERRIDE_VAR=child_value"), 0o600)
		require.NoError(t, err)

		// Change to child directory
		err = os.Chdir(childDir)
		require.NoError(t, err)
		t.Cleanup(func() {
			require.NoError(t, os.Chdir(originalWd))
			require.NoError(t, os.Unsetenv("OVERRIDE_VAR"))
		})

		err = LoadStartupEnv()
		require.NoError(t, err)
		// Parent directories load first, so the current directory's value wins
		require.Equal(t, "child_value", os.Getenv("OVERRIDE_VAR"))
	})

	t.Run("no_env_files_no_error", func(t *testing.T) {
		originalWd, err := os.Getwd()
		require.NoError(t, err)

		tmpDir := t.TempDir()
		err = os.Chdir(tmpDir)
		require.NoError(t, err)
		t.Cleanup(func() {
			require.NoError(t, os.Chdir(originalWd))
		})

		// No .env files created
		err = LoadStartupEnv()
		require.NoError(t, err, "should not error when no .env files exist")
	})
}

// TestLoadEnvFile_VariableExpansionWithinFile tests that variables defined
// earlier in the same file can be referenced by later variables.
func TestLoadEnvFile_VariableExpansionWithinFile(t *testing.T) {
	tmpDir := t.TempDir()
	envFile := filepath.Join(tmpDir, ".env")

	content := `BASE_DIR=/opt/app
LOG_DIR=${BASE_DIR}/logs
CONFIG_DIR=${BASE_DIR}/config`

	err := os.WriteFile(envFile, []byte(content), 0o600)
	require.NoError(t, err)

	t.Cleanup(func() {
		require.NoError(t, os.Unsetenv("BASE_DIR"))
		require.NoError(t, os.Unsetenv("LOG_DIR"))
		require.NoError(t, os.Unsetenv("CONFIG_DIR"))
	})

	err = loadEnvFile(envFile)
	require.NoError(t, err)

	require.Equal(t, "/opt/app", os.Getenv("BASE_DIR"))
	require.Equal(t, "/opt/app/logs", os.Getenv("LOG_DIR"))
	require.Equal(t, "/opt/app/config", os.Getenv("CONFIG_DIR"))
}

// unsetEnvForTest unsets the given variables for the rest of the test and
// restores their previous values when the test ends.
func unsetEnvForTest(t *testing.T, keys ...string) {
	t.Helper()
	for _, key := range keys {
		t.Setenv(key, "")
		require.NoError(t, os.Unsetenv(key))
	}
}

// writeEnvFiles writes each file, keyed by its slash-separated path relative to
// root, creating parent directories as needed.
func writeEnvFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		path := filepath.Join(root, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}
}

// TestLoadEnvFileQuotingAndExpansion verifies that single-quoted values are kept
// literally while double-quoted and unquoted values expand variable references.
func TestLoadEnvFileQuotingAndExpansion(t *testing.T) {
	tests := []struct {
		name     string
		content  string
		expected map[string]string
	}{
		{
			name:     "single_quoted_brace_reference_is_literal",
			content:  `LQ_VALUE='${LQ_REF}'`,
			expected: map[string]string{"LQ_VALUE": "${LQ_REF}"},
		},
		{
			name:     "single_quoted_bare_reference_is_literal",
			content:  `LQ_VALUE='$LQ_REF'`,
			expected: map[string]string{"LQ_VALUE": "$LQ_REF"},
		},
		{
			name:     "single_quoted_embedded_reference_is_literal",
			content:  `LQ_VALUE='a ${LQ_REF} b'`,
			expected: map[string]string{"LQ_VALUE": "a ${LQ_REF} b"},
		},
		{
			name:     "single_quoted_unset_reference_is_literal",
			content:  `LQ_VALUE='${LQ_UNSET}'`,
			expected: map[string]string{"LQ_VALUE": "${LQ_UNSET}"},
		},
		{
			name:     "single_quoted_command_line_is_literal",
			content:  `LQ_VALUE='migrate -path db/migrations -database ${DATABASE_URL} up'`,
			expected: map[string]string{"LQ_VALUE": "migrate -path db/migrations -database ${DATABASE_URL} up"},
		},
		{
			name:     "single_quoted_reference_to_earlier_key_is_literal",
			content:  "LQ_FIRST=first\nLQ_VALUE='${LQ_FIRST}'",
			expected: map[string]string{"LQ_FIRST": "first", "LQ_VALUE": "${LQ_FIRST}"},
		},
		{
			name:     "export_single_quoted_is_literal",
			content:  `export LQ_VALUE='${LQ_REF}'`,
			expected: map[string]string{"LQ_VALUE": "${LQ_REF}"},
		},
		{
			name:     "double_quoted_brace_reference_expands",
			content:  `LQ_VALUE="${LQ_REF}"`,
			expected: map[string]string{"LQ_VALUE": "ref"},
		},
		{
			name:     "double_quoted_bare_reference_expands",
			content:  `LQ_VALUE="$LQ_REF"`,
			expected: map[string]string{"LQ_VALUE": "ref"},
		},
		{
			name:     "double_quoted_embedded_reference_expands",
			content:  `LQ_VALUE="a ${LQ_REF} b"`,
			expected: map[string]string{"LQ_VALUE": "a ref b"},
		},
		{
			name:     "unquoted_brace_reference_expands",
			content:  `LQ_VALUE=${LQ_REF}`,
			expected: map[string]string{"LQ_VALUE": "ref"},
		},
		{
			name:     "unquoted_bare_reference_expands",
			content:  `LQ_VALUE=$LQ_REF`,
			expected: map[string]string{"LQ_VALUE": "ref"},
		},
		{
			name:     "unquoted_embedded_reference_expands",
			content:  `LQ_VALUE=a ${LQ_REF} b`,
			expected: map[string]string{"LQ_VALUE": "a ref b"},
		},
		{
			name:     "unquoted_bare_reference_with_space_kept",
			content:  `LQ_VALUE=$LQ_REF b`,
			expected: map[string]string{"LQ_VALUE": "$LQ_REF b"},
		},
		{
			name:     "unquoted_unset_reference_is_empty",
			content:  `LQ_VALUE=${LQ_UNSET}`,
			expected: map[string]string{"LQ_VALUE": ""},
		},
		{
			name:     "unquoted_unset_reference_then_bare_reference_expands",
			content:  `LQ_VALUE=${LQ_UNSET}$LQ_REF`,
			expected: map[string]string{"LQ_VALUE": "ref"},
		},
		{
			name:     "empty_single_quotes",
			content:  `LQ_VALUE=''`,
			expected: map[string]string{"LQ_VALUE": ""},
		},
		{
			name:     "double_quotes_inside_single_quotes_are_literal",
			content:  `LQ_VALUE='say "${LQ_REF}"'`,
			expected: map[string]string{"LQ_VALUE": `say "${LQ_REF}"`},
		},
		{
			name:     "single_quote_inside_double_quotes_expands",
			content:  `LQ_VALUE="it's ${LQ_REF}"`,
			expected: map[string]string{"LQ_VALUE": "it's ref"},
		},
		{
			name:     "single_quoted_inline_comment_is_literal",
			content:  `LQ_VALUE='${LQ_REF}' # run-time expansion`,
			expected: map[string]string{"LQ_VALUE": "${LQ_REF}"},
		},
		{
			name:     "single_quoted_hash_inside_is_literal",
			content:  `LQ_VALUE='a # ${LQ_REF}'`,
			expected: map[string]string{"LQ_VALUE": "a # ${LQ_REF}"},
		},
		{
			name:     "double_quoted_inline_comment_expands",
			content:  `LQ_VALUE="${LQ_REF}" # expanded at load time`,
			expected: map[string]string{"LQ_VALUE": "ref"},
		},
		{
			name:     "double_quoted_escaped_quote_and_hash_expands",
			content:  `LQ_VALUE="foo \" # ${LQ_REF}"`,
			expected: map[string]string{"LQ_VALUE": `foo \" # ref`},
		},
		{
			name:     "unterminated_single_quote_expands",
			content:  `LQ_VALUE='${LQ_REF}`,
			expected: map[string]string{"LQ_VALUE": "'ref"},
		},
		{
			name:     "literal_value_not_reexpanded_when_referenced",
			content:  "LQ_FIRST='${LQ_REF}'\nLQ_VALUE=${LQ_FIRST}",
			expected: map[string]string{"LQ_FIRST": "${LQ_REF}", "LQ_VALUE": "${LQ_REF}"},
		},
		{
			name:     "literal_bare_reference_not_reexpanded_when_referenced",
			content:  "LQ_FIRST='$LQ_REF'\nLQ_VALUE=${LQ_FIRST}",
			expected: map[string]string{"LQ_FIRST": "$LQ_REF", "LQ_VALUE": "$LQ_REF"},
		},
		{
			name:     "literal_self_reference_terminates",
			content:  "LQ_FIRST='${LQ_FIRST}'\nLQ_VALUE=${LQ_FIRST}",
			expected: map[string]string{"LQ_FIRST": "${LQ_FIRST}", "LQ_VALUE": "${LQ_FIRST}"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("LQ_REF", "ref")
			unsetEnvForTest(t, "LQ_UNSET")
			for key := range tt.expected {
				unsetEnvForTest(t, key)
			}

			envFile := filepath.Join(t.TempDir(), ".env")
			require.NoError(t, os.WriteFile(envFile, []byte(tt.content), 0o600))

			require.NoError(t, loadEnvFile(envFile))
			for key, want := range tt.expected {
				require.Equal(t, want, os.Getenv(key), "key %s", key)
			}
		})
	}
}

// TestLoadStartupEnvNearestDirectoryWins verifies that LoadStartupEnv loads parent
// directories before the current directory, so the nearest definition of a variable
// wins and variables defined only in a parent are still loaded.
func TestLoadStartupEnvNearestDirectoryWins(t *testing.T) {
	// The test runs from childDir, so LoadStartupEnv covers childDir, "grand/parent",
	// "grand", and the temporary root directory itself
	const childDir = "grand/parent/child"

	tests := []struct {
		name     string
		files    map[string]string
		expected map[string]string
	}{
		{
			name: "child_overrides_parent",
			files: map[string]string{
				"grand/parent/.env":       "LP_VALUE=parent",
				"grand/parent/child/.env": "LP_VALUE=child",
			},
			expected: map[string]string{"LP_VALUE": "child"},
		},
		{
			name: "parent_only_key_still_loaded",
			files: map[string]string{
				"grand/parent/.env":       "LP_PARENT_ONLY=parent\nLP_VALUE=parent",
				"grand/parent/child/.env": "LP_VALUE=child",
			},
			expected: map[string]string{"LP_PARENT_ONLY": "parent", "LP_VALUE": "child"},
		},
		{
			name: "nearest_parent_overrides_farther_parents",
			files: map[string]string{
				".env":              "LP_ROOT_ONLY=root\nLP_VALUE=root",
				"grand/.env":        "LP_VALUE=grand",
				"grand/parent/.env": "LP_VALUE=parent",
			},
			expected: map[string]string{"LP_ROOT_ONLY": "root", "LP_VALUE": "parent"},
		},
		{
			name: "modular_child_overrides_legacy_parent",
			files: map[string]string{
				"grand/parent/.env":                          "LP_VALUE=parent",
				"grand/parent/child/.github/env/00-core.env": "LP_VALUE=child",
			},
			expected: map[string]string{"LP_VALUE": "child"},
		},
		{
			name: "lowest_priority_child_file_overrides_modular_parent",
			files: map[string]string{
				"grand/parent/.github/env/90-project.env": "LP_VALUE=parent",
				"grand/parent/child/.github/.env.base":    "LP_VALUE=child",
			},
			expected: map[string]string{"LP_VALUE": "child"},
		},
		{
			name: "child_value_references_parent_value",
			files: map[string]string{
				"grand/parent/.env":       "LP_BASE=/opt/app",
				"grand/parent/child/.env": "LP_VALUE=${LP_BASE}/bin",
			},
			expected: map[string]string{"LP_BASE": "/opt/app", "LP_VALUE": "/opt/app/bin"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			cwd := filepath.Join(root, filepath.FromSlash(childDir))
			require.NoError(t, os.MkdirAll(cwd, 0o750))
			writeEnvFiles(t, root, tt.files)
			for key := range tt.expected {
				unsetEnvForTest(t, key)
			}
			t.Chdir(cwd)

			require.NoError(t, LoadStartupEnv())
			for key, want := range tt.expected {
				require.Equal(t, want, os.Getenv(key), "key %s", key)
			}
		})
	}
}

// TestLoadStartupEnvLegacyOrderWithinDirectory verifies that the legacy flat files
// within one directory still load from lowest to highest priority.
func TestLoadStartupEnvLegacyOrderWithinDirectory(t *testing.T) {
	tests := []struct {
		name     string
		files    []string
		expected string
	}{
		{
			name:     "env_base_overrides_github_env_base",
			files:    []string{".github/.env.base", ".env.base"},
			expected: ".env.base",
		},
		{
			name:     "github_env_custom_overrides_env_base",
			files:    []string{".env.base", ".github/.env.custom"},
			expected: ".github/.env.custom",
		},
		{
			name:     "env_custom_overrides_github_env_custom",
			files:    []string{".github/.env.custom", ".env.custom"},
			expected: ".env.custom",
		},
		{
			name:     "env_local_overrides_env_custom",
			files:    []string{".env.custom", ".env.local"},
			expected: ".env.local",
		},
		{
			name:     "env_overrides_env_local",
			files:    []string{".env.local", ".env"},
			expected: ".env",
		},
		{
			name:     "env_overrides_all_legacy_files",
			files:    []string{".github/.env.base", ".env.base", ".github/.env.custom", ".env.custom", ".env.local", ".env"},
			expected: ".env",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			files := make(map[string]string, len(tt.files))
			for _, name := range tt.files {
				files[name] = "LL_VALUE=" + name
			}
			writeEnvFiles(t, dir, files)
			unsetEnvForTest(t, "LL_VALUE")
			t.Chdir(dir)

			require.NoError(t, LoadStartupEnv())
			require.Equal(t, tt.expected, os.Getenv("LL_VALUE"))
		})
	}
}

// TestLoadStartupEnvModularOrderWithinDirectory verifies that the modular
// .github/env files within one directory still load in lexicographic order.
func TestLoadStartupEnvModularOrderWithinDirectory(t *testing.T) {
	tests := []struct {
		name     string
		ci       string
		files    map[string]string
		expected string
	}{
		{
			name: "later_file_overrides_earlier",
			ci:   "false",
			files: map[string]string{
				"00-core.env":   "LM_VALUE=core",
				"10-mage-x.env": "LM_VALUE=mage-x",
			},
			expected: "mage-x",
		},
		{
			name: "project_file_overrides_tool_files",
			ci:   "false",
			files: map[string]string{
				"00-core.env":    "LM_VALUE=core",
				"10-mage-x.env":  "LM_VALUE=mage-x",
				"90-project.env": "LM_VALUE=project",
			},
			expected: "project",
		},
		{
			name: "local_file_overrides_project_outside_ci",
			ci:   "false",
			files: map[string]string{
				"90-project.env": "LM_VALUE=project",
				"99-local.env":   "LM_VALUE=local",
			},
			expected: "local",
		},
		{
			name: "local_file_skipped_in_ci",
			ci:   "true",
			files: map[string]string{
				"90-project.env": "LM_VALUE=project",
				"99-local.env":   "LM_VALUE=local",
			},
			expected: "project",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			files := make(map[string]string, len(tt.files))
			for name, content := range tt.files {
				files[".github/env/"+name] = content
			}
			writeEnvFiles(t, dir, files)
			unsetEnvForTest(t, "LM_VALUE")
			t.Setenv("CI", tt.ci)
			t.Chdir(dir)

			require.NoError(t, LoadStartupEnv())
			require.Equal(t, tt.expected, os.Getenv("LM_VALUE"))
		})
	}
}

// TestLoadStartupEnvBrokenParentDirectory verifies that a parent directory whose
// modular env files fail to load does not keep nearer directories from loading,
// and that every failure is still reported.
func TestLoadStartupEnvBrokenParentDirectory(t *testing.T) {
	// The test runs from childDir; a line over bufio.MaxScanTokenSize fails to scan
	const childDir = "grand/parent/child"
	longLine := "LB_LONG=" + strings.Repeat("x", 70*1024)

	tests := []struct {
		name        string
		files       map[string]string
		dirs        []string
		errContains []string
	}{
		{
			name: "directory_named_like_env_file",
			files: map[string]string{
				"grand/parent/.github/env/00-core.env":       "LB_VALUE=parent",
				"grand/parent/child/.github/env/00-core.env": "LB_VALUE=child",
			},
			dirs:        []string{"grand/parent/.github/env/50-broken.env"},
			errContains: []string{"50-broken.env"},
		},
		{
			name: "line_longer_than_scanner_limit",
			files: map[string]string{
				"grand/parent/.github/env/50-long.env":       longLine,
				"grand/parent/child/.github/env/00-core.env": "LB_VALUE=child",
			},
			errContains: []string{"50-long.env"},
		},
		{
			name: "legacy_child_still_loads",
			files: map[string]string{
				"grand/parent/.github/env/50-long.env": longLine,
				"grand/parent/child/.env":              "LB_VALUE=child",
			},
			errContains: []string{"50-long.env"},
		},
		{
			name: "every_broken_directory_reported",
			files: map[string]string{
				"grand/.github/env/50-long.env":              longLine,
				"grand/parent/child/.github/env/00-core.env": "LB_VALUE=child",
			},
			dirs:        []string{"grand/parent/.github/env/50-broken.env"},
			errContains: []string{"50-long.env", "50-broken.env"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			cwd := filepath.Join(root, filepath.FromSlash(childDir))
			require.NoError(t, os.MkdirAll(cwd, 0o750))
			writeEnvFiles(t, root, tt.files)
			for _, dir := range tt.dirs {
				require.NoError(t, os.MkdirAll(filepath.Join(root, filepath.FromSlash(dir)), 0o750))
			}
			unsetEnvForTest(t, "LB_VALUE", "LB_LONG")
			t.Chdir(cwd)

			err := LoadStartupEnv()
			require.Error(t, err)
			for _, want := range tt.errContains {
				require.ErrorContains(t, err, want)
			}
			require.Equal(t, "child", os.Getenv("LB_VALUE"))
		})
	}
}

// Benchmark tests

func BenchmarkLoadEnvFile(b *testing.B) {
	tmpDir := b.TempDir()
	envFile := filepath.Join(tmpDir, ".env")

	// Create a file with 100 variables
	content := ""
	for i := 0; i < 100; i++ {
		content += "VAR_" + string(rune('A'+i%26)) + "=value_" + string(rune('0'+i%10)) + "\n"
	}
	err := os.WriteFile(envFile, []byte(content), 0o600)
	if err != nil {
		b.Fatal(err)
	}

	b.ResetTimer()
	for b.Loop() {
		_ = loadEnvFile(envFile) //nolint:errcheck // Benchmark intentionally ignores return value
	}
}

func BenchmarkExpandVariables(b *testing.B) {
	localVars := map[string]string{
		"VAR1": "value1",
		"VAR2": "value2",
		"VAR3": "value3",
	}
	input := "prefix_${VAR1}_${VAR2}_${VAR3}_suffix"

	b.ResetTimer()
	for b.Loop() {
		_ = expandVariables(input, localVars)
	}
}

func BenchmarkLoadEnvDir(b *testing.B) {
	tmpDir := b.TempDir()

	// Create 5 env files with 20 vars each
	for i := 0; i < 5; i++ {
		var content string
		for j := 0; j < 20; j++ {
			content += fmt.Sprintf("BENCH_%d_%d=value_%d_%d\n", i, j, i, j)
		}
		fileName := fmt.Sprintf("%02d-file.env", i*10)
		if err := os.WriteFile(filepath.Join(tmpDir, fileName), []byte(content), 0o600); err != nil {
			b.Fatal(err)
		}
	}

	b.ResetTimer()
	for b.Loop() {
		_ = LoadEnvDir(tmpDir, false) //nolint:errcheck // Benchmark intentionally ignores return value
	}
}
