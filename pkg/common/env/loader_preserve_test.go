package env

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// unsetForTest unsets name for the rest of the test and restores it afterwards.
func unsetForTest(t *testing.T, name string) {
	t.Helper()
	t.Setenv(name, "")
	require.NoError(t, os.Unsetenv(name))
}

func TestLoadEnvFilesPreservesListedVariables(t *testing.T) {
	tmpDir := t.TempDir()
	envFile := filepath.Join(tmpDir, ".env")
	require.NoError(t, os.WriteFile(envFile, []byte(
		"PRESERVE_TEST_SET=from-file\n"+
			"PRESERVE_TEST_UNSET=from-file\n"+
			"PRESERVE_TEST_UNLISTED=from-file\n"+
			"PRESERVE_TEST_LATE=from-file\n"+
			"MAGE_X_ENV_PRESERVE=PRESERVE_TEST_LATE\n"+
			"PRESERVE_TEST_EXPANDED=${PRESERVE_TEST_SET}\n",
	), 0o600))

	t.Setenv(EnvPreserve, " PRESERVE_TEST_SET, PRESERVE_TEST_UNSET ,,")
	t.Setenv("PRESERVE_TEST_SET", "from-process")
	t.Setenv("PRESERVE_TEST_UNLISTED", "from-process")
	unsetForTest(t, "PRESERVE_TEST_UNSET")
	unsetForTest(t, "PRESERVE_TEST_LATE")
	unsetForTest(t, "PRESERVE_TEST_EXPANDED")

	require.NoError(t, LoadEnvFiles(tmpDir))

	assert.Equal(t, "from-process", os.Getenv("PRESERVE_TEST_SET"), "a listed variable that is set keeps its value")
	assert.Equal(t, "from-file", os.Getenv("PRESERVE_TEST_UNSET"), "a listed variable that is not set loads as usual")
	assert.Equal(t, "from-file", os.Getenv("PRESERVE_TEST_UNLISTED"), "unlisted variables keep the usual precedence")
	assert.Equal(t, " PRESERVE_TEST_SET, PRESERVE_TEST_UNSET ,,", os.Getenv(EnvPreserve), "the list is never set from a file")
	assert.Equal(t, "from-file", os.Getenv("PRESERVE_TEST_LATE"), "a file cannot extend the list")
	assert.Equal(t, "from-process", os.Getenv("PRESERVE_TEST_EXPANDED"), "expansions see the preserved value")

	_, ok := LoadedFrom("PRESERVE_TEST_SET")
	assert.False(t, ok, "a preserved variable was not set from a file")
	_, ok = LoadedFrom(EnvPreserve)
	assert.False(t, ok)
	path, ok := LoadedFrom("PRESERVE_TEST_UNSET")
	assert.True(t, ok)
	assert.Equal(t, envFile, path)
}

func TestLoadEnvFilesPreserveListIsCapturedBeforeLoading(t *testing.T) {
	tmpDir := t.TempDir()
	envDir := filepath.Join(tmpDir, ".github", "env")
	require.NoError(t, os.MkdirAll(envDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(envDir, "00-first.env"), []byte("PRESERVE_TEST_ORDER=first\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(envDir, "10-second.env"), []byte("PRESERVE_TEST_ORDER=second\n"), 0o600))
	t.Setenv(EnvPreserve, "PRESERVE_TEST_ORDER")
	unsetForTest(t, "PRESERVE_TEST_ORDER")

	require.NoError(t, LoadEnvFiles(tmpDir))

	assert.Equal(t, "second", os.Getenv("PRESERVE_TEST_ORDER"),
		"a variable set only by an earlier file is not preserved against a later one")
	path, ok := LoadedFrom("PRESERVE_TEST_ORDER")
	assert.True(t, ok)
	assert.Equal(t, filepath.Join(envDir, "10-second.env"), path)
}

func TestLoadEnvDirPreservesListedVariables(t *testing.T) {
	envDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(envDir, "00-core.env"), []byte("PRESERVE_TEST_DIR=from-file\n"), 0o600))
	t.Setenv(EnvPreserve, "PRESERVE_TEST_DIR")
	t.Setenv("PRESERVE_TEST_DIR", "from-process")

	require.NoError(t, LoadEnvDir(envDir, false))

	assert.Equal(t, "from-process", os.Getenv("PRESERVE_TEST_DIR"))
}

func TestLoadEnvFilesWithoutPreserveListOverridesProcessValues(t *testing.T) {
	tmpDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, ".env"), []byte("PRESERVE_TEST_DEFAULT=from-file\n"), 0o600))
	unsetForTest(t, EnvPreserve)
	t.Setenv("PRESERVE_TEST_DEFAULT", "from-process")

	require.NoError(t, LoadEnvFiles(tmpDir))

	assert.Equal(t, "from-file", os.Getenv("PRESERVE_TEST_DEFAULT"), "the general precedence is unchanged")
	_, ok := LoadedFrom("PRESERVE_TEST_NEVER_SET")
	assert.False(t, ok)
}
