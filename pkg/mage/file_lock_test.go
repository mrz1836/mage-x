package mage

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLockFileExcludesOtherHolders(t *testing.T) {
	if runtime.GOOS != OSLinux && runtime.GOOS != OSDarwin && runtime.GOOS != OSWindows {
		t.Skip("no file locking on this platform")
	}
	path := filepath.Join(t.TempDir(), "locks", "magex-pg-test.lock")

	first, err := lockFile(t.Context(), path, time.Second, nil)
	require.NoError(t, err)

	// A second open of the same file conflicts like another process would.
	var holder string
	waits := 0
	_, err = lockFile(t.Context(), path, 300*time.Millisecond, func(h string) {
		waits++
		holder = h
	})
	require.ErrorIs(t, err, errFileLockTimeout)
	assert.Equal(t, 1, waits, "onWait is called once")
	assert.Contains(t, holder, "pid "+strconv.Itoa(os.Getpid())+" since ")
	assert.Contains(t, err.Error(), "pid "+strconv.Itoa(os.Getpid()))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = lockFile(ctx, path, time.Minute, nil)
	require.ErrorIs(t, err, context.Canceled)

	require.NoError(t, first.Unlock())
	second, err := lockFile(t.Context(), path, time.Second, func(string) { t.Error("the lock is free") })
	require.NoError(t, err)
	require.NoError(t, second.Unlock())
}

func TestLockFileWaitsForRelease(t *testing.T) {
	if runtime.GOOS != OSLinux && runtime.GOOS != OSDarwin && runtime.GOOS != OSWindows {
		t.Skip("no file locking on this platform")
	}
	path := filepath.Join(t.TempDir(), "magex-pg-test.lock")
	first, err := lockFile(t.Context(), path, time.Second, nil)
	require.NoError(t, err)

	released := make(chan error, 1)
	waiting := make(chan struct{})
	go func() {
		<-waiting
		released <- first.Unlock()
	}()

	second, err := lockFile(t.Context(), path, 10*time.Second, func(string) { close(waiting) })
	require.NoError(t, err)
	require.NoError(t, <-released)
	require.NoError(t, second.Unlock())
}

func TestLockFileReportsUnusablePath(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	_, err := lockFile(t.Context(), filepath.Join(file, "sub", "x.lock"), time.Second, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "create lock directory")
}

func TestPostgresStateDir(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("HOME", cache)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(cache, ".cache"))
	t.Setenv("LocalAppData", filepath.Join(cache, "AppData"))
	userCache, err := os.UserCacheDir()
	require.NoError(t, err)

	assert.Equal(t, filepath.Join(userCache, "magex", "locks"), postgresStateDir())
}
