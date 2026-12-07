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

// resetPreserveCapture makes the next load capture MAGE_X_ENV_PRESERVE anew,
// as the first load of a process would, and does so again after the test.
// Call it after setting up the environment.
func resetPreserveCapture(t *testing.T) {
	t.Helper()
	reset := func() {
		preserveCapture.Lock()
		defer preserveCapture.Unlock()
		preserveCapture.captured = false
		preserveCapture.names = nil
	}
	reset()
	t.Cleanup(reset)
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
	resetPreserveCapture(t)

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
	resetPreserveCapture(t)

	require.NoError(t, LoadEnvFiles(tmpDir))

	assert.Equal(t, "second", os.Getenv("PRESERVE_TEST_ORDER"),
		"a variable set only by an earlier file is not preserved against a later one")
	path, ok := LoadedFrom("PRESERVE_TEST_ORDER")
	assert.True(t, ok)
	assert.Equal(t, filepath.Join(envDir, "10-second.env"), path)
}

func TestLoadEnvFilesPreserveListIsCapturedOncePerProcess(t *testing.T) {
	// magex loads env files at startup and again when it reads its
	// configuration, possibly from other directories. A listed variable that
	// the first load set must not count as preserved in the second.
	first := t.TempDir()
	second := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(first, ".env"), []byte("PRESERVE_TEST_TWICE=first\nPRESERVE_TEST_KEPT=first\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(second, ".env"), []byte("PRESERVE_TEST_TWICE=second\nPRESERVE_TEST_KEPT=second\n"), 0o600))
	t.Setenv(EnvPreserve, "PRESERVE_TEST_TWICE,PRESERVE_TEST_KEPT")
	unsetForTest(t, "PRESERVE_TEST_TWICE")
	t.Setenv("PRESERVE_TEST_KEPT", "from-process")
	resetPreserveCapture(t)

	require.NoError(t, LoadEnvFiles(first))
	require.NoError(t, LoadEnvFiles(second))

	assert.Equal(t, "second", os.Getenv("PRESERVE_TEST_TWICE"), "unset at the first load, so later loads apply as usual")
	assert.Equal(t, "from-process", os.Getenv("PRESERVE_TEST_KEPT"), "set at the first load, so kept by every load")
}

func TestLoadEnvFilesPreserveAcrossDirectoriesAndFailures(t *testing.T) {
	// Farthest directory first, as LoadStartupEnv passes them: a modular
	// directory, a directory whose modular files fail to load, and a nearest
	// directory with legacy files.
	far := t.TempDir()
	farEnv := filepath.Join(far, ".github", "env")
	require.NoError(t, os.MkdirAll(farEnv, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(farEnv, "00-core.env"),
		[]byte("PRESERVE_MULTI_KEPT=far\nPRESERVE_MULTI_WON=far\n"), 0o600))

	broken := t.TempDir()
	brokenEnv := filepath.Join(broken, ".github", "env")
	require.NoError(t, os.MkdirAll(brokenEnv, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(brokenEnv, "00-core.env"), []byte("PRESERVE_MULTI_KEPT=broken\n"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(brokenEnv, "10-unreadable.env"), 0o750))

	near := t.TempDir()
	nearFile := filepath.Join(near, ".env")
	require.NoError(t, os.WriteFile(nearFile, []byte("PRESERVE_MULTI_KEPT=near\nPRESERVE_MULTI_WON='near'\n"), 0o600))

	t.Setenv(EnvPreserve, "PRESERVE_MULTI_KEPT")
	t.Setenv("PRESERVE_MULTI_KEPT", "from-process")
	unsetForTest(t, "PRESERVE_MULTI_WON")
	resetPreserveCapture(t)

	err := LoadEnvFiles(far, broken, near)

	require.Error(t, err, "the broken directory is reported")
	assert.Equal(t, "from-process", os.Getenv("PRESERVE_MULTI_KEPT"),
		"no directory, broken or not, replaces a preserved variable")
	_, ok := LoadedFrom("PRESERVE_MULTI_KEPT")
	assert.False(t, ok)
	assert.Equal(t, "near", os.Getenv("PRESERVE_MULTI_WON"), "the nearest directory wins")
	path, ok := LoadedFrom("PRESERVE_MULTI_WON")
	assert.True(t, ok)
	assert.Equal(t, nearFile, path, "LoadedFrom names the file whose value won")
}

func TestLoadEnvDirPreservesListedVariables(t *testing.T) {
	envDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(envDir, "00-core.env"), []byte("PRESERVE_TEST_DIR=from-file\n"), 0o600))
	t.Setenv(EnvPreserve, "PRESERVE_TEST_DIR")
	t.Setenv("PRESERVE_TEST_DIR", "from-process")
	resetPreserveCapture(t)

	require.NoError(t, LoadEnvDir(envDir, false))

	assert.Equal(t, "from-process", os.Getenv("PRESERVE_TEST_DIR"))
}

func TestLoadEnvFilesWithoutPreserveListOverridesProcessValues(t *testing.T) {
	tmpDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, ".env"), []byte("PRESERVE_TEST_DEFAULT=from-file\n"), 0o600))
	unsetForTest(t, EnvPreserve)
	t.Setenv("PRESERVE_TEST_DEFAULT", "from-process")
	resetPreserveCapture(t)

	require.NoError(t, LoadEnvFiles(tmpDir))

	assert.Equal(t, "from-file", os.Getenv("PRESERVE_TEST_DEFAULT"), "the general precedence is unchanged")
	_, ok := LoadedFrom("PRESERVE_TEST_NEVER_SET")
	assert.False(t, ok)
}

func TestPreserveListMatchesNamesLikeTheOperatingSystem(t *testing.T) {
	t.Setenv(EnvPreserve, "Database_Url")
	t.Setenv("Database_Url", "from-process")

	windows := capturePreserved("windows")
	assert.True(t, skipFileKey("windows", windows, "DATABASE_URL"), "Windows names are case-insensitive")
	assert.True(t, skipFileKey("windows", windows, "database_url"))
	assert.True(t, skipFileKey("windows", windows, "mage_x_env_preserve"), "the list itself, in any case")

	linux := capturePreserved("linux")
	assert.True(t, skipFileKey("linux", linux, "Database_Url"))
	assert.False(t, skipFileKey("linux", linux, "DATABASE_URL"), "other systems compare names exactly")
	assert.True(t, skipFileKey("linux", linux, EnvPreserve))
	assert.False(t, skipFileKey("linux", linux, "mage_x_env_preserve"))
}
