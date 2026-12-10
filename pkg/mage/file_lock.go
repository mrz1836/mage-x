package mage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mrz1836/mage-x/pkg/common/fileops"
)

const (
	// fileLockPollInterval is how often a waiting process retries a busy lock.
	fileLockPollInterval = 250 * time.Millisecond

	// fileLockNoteLimit caps how much of the holder's note a waiter reads.
	fileLockNoteLimit = 256
)

// errFileLockTimeout is returned when a lock stays busy for the whole timeout.
var errFileLockTimeout = errors.New("timed out waiting for a lock")

// fileLock is an exclusive lock on a file, shared by every process on the
// machine: flock on Unix, LockFileEx on Windows. The operating system releases
// it when the holder exits, so a crashed process never leaves it held.
type fileLock struct {
	f *os.File
}

// lockFile takes the exclusive lock on path, creating the file and its
// directory if needed.
//
// While another process holds it, lockFile retries every
// fileLockPollInterval until it gets the lock, ctx is done, or timeout passes.
// onWait, when set, is called once the first time the lock is busy, with the
// note the holder left ("pid 123 since 2026-12-06T20:30:00Z"), so the caller
// can say what it is waiting for. The holder's note is written into the file
// after the lock is taken.
func lockFile(ctx context.Context, path string, timeout time.Duration, onWait func(holder string)) (*fileLock, error) {
	if err := os.MkdirAll(filepath.Dir(path), fileops.PermDir); err != nil { //nolint:gosec // G301: per-user cache directory, created with the same mode as the other cache directories; the lock file inside is owner-only
		return nil, fmt.Errorf("create lock directory for %s: %w", path, err)
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, fileops.PermFileSensitive) //nolint:gosec // G304: path is built by the caller from the cache directory and a validated name
	if err != nil {
		return nil, fmt.Errorf("open lock file %s: %w", path, err)
	}

	deadline := time.Now().Add(timeout)
	waited := false
	for {
		locked, lockErr := tryLockFile(f)
		if lockErr != nil {
			return nil, errors.Join(fmt.Errorf("lock %s: %w", path, lockErr), f.Close())
		}
		if locked {
			break
		}
		if !waited && onWait != nil {
			onWait(readLockNote(f))
		}
		waited = true
		if !time.Now().Before(deadline) {
			return nil, errors.Join(fmt.Errorf("%w: %s is still held after %s (%s)", errFileLockTimeout, path, timeout, readLockNote(f)), f.Close())
		}
		if sleepErr := sleepContext(ctx, fileLockPollInterval); sleepErr != nil {
			return nil, errors.Join(fmt.Errorf("wait for lock %s: %w", path, sleepErr), f.Close())
		}
	}

	writeLockNote(f)
	return &fileLock{f: f}, nil
}

// writeLockNote records this process as the holder. The note only helps
// waiters explain the wait, so a failed write does not matter.
func writeLockNote(f *os.File) {
	note := "pid " + strconv.Itoa(os.Getpid()) + " since " + time.Now().UTC().Format(time.RFC3339)
	if err := f.Truncate(0); err != nil {
		return
	}
	if _, err := f.WriteAt([]byte(note), 0); err != nil {
		return
	}
}

// Unlock releases the lock and closes the file. The file stays in place:
// removing it would let two processes lock two different files of one name.
func (l *fileLock) Unlock() error {
	return errors.Join(unlockFile(l.f), l.f.Close())
}

// readLockNote returns the holder's note, or "unknown holder".
func readLockNote(f *os.File) string {
	buf := make([]byte, fileLockNoteLimit)
	n, err := f.ReadAt(buf, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return "unknown holder"
	}
	if note := strings.TrimSpace(string(buf[:n])); note != "" {
		return note
	}
	return "unknown holder"
}
