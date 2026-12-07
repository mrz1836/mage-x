//go:build windows

package mage

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// fileLockOffset is the byte LockFileEx locks: far past the holder's note, so
// waiters can still read the note while the lock is held.
const fileLockOffset = 1 << 30

// tryLockFile takes an exclusive LockFileEx lock on f without blocking. It
// reports false when another handle holds it.
func tryLockFile(f *os.File) (bool, error) {
	overlapped := windows.Overlapped{Offset: fileLockOffset}
	err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &overlapped)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, windows.ERROR_LOCK_VIOLATION):
		return false, nil
	default:
		return false, err
	}
}

// unlockFile releases the LockFileEx lock on f.
func unlockFile(f *os.File) error {
	overlapped := windows.Overlapped{Offset: fileLockOffset}
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &overlapped)
}
