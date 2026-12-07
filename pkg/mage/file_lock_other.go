//go:build !(darwin || linux || freebsd || netbsd || openbsd || dragonfly || windows)

package mage

import "os"

// tryLockFile always succeeds on platforms without flock or LockFileEx, where
// magex cannot serialize processes and runs without the lock.
func tryLockFile(_ *os.File) (bool, error) {
	return true, nil
}

// unlockFile has nothing to release on these platforms.
func unlockFile(_ *os.File) error {
	return nil
}
