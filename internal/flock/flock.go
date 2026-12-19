// Package flock provides a non-blocking exclusive file lock around BSD flock(2).
//
// Owns: open + flock LOCK_EX|LOCK_NB on a lock file; release on close.
// Does NOT own: directory creation, retry semantics, advisory file content.
//
// flock(2) on macOS is BSD-style: locks are tied to the open file description.
// Two distinct os.Open calls on the same path produce different open file
// descriptions and conflict, which is exactly what we need for D-001 (refuse
// concurrent `apply` runs across separate processes — and across separate
// invocations within the same process for tests).
package flock

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"syscall"
)

// ErrLocked is returned when the lock is held by another open file description.
// Callers can match it via errors.Is.
var ErrLocked = errors.New("lock is held by another process")

// Lock represents an acquired exclusive flock. Callers must Release when done;
// Release is idempotent.
type Lock struct {
	f    *os.File
	path string

	once sync.Once
	err  error
}

// Acquire opens path (creating it if missing) and takes an exclusive flock
// non-blockingly. If the lock is held elsewhere, Acquire returns ErrLocked.
//
// The lock file itself is mode 0600. The caller is responsible for the parent
// directory mode.
func Acquire(path string) (*Lock, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("flock: open %s: %w", path, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("flock %s: %w", path, ErrLocked)
		}
		return nil, fmt.Errorf("flock %s: %w", path, err)
	}
	return &Lock{f: f, path: path}, nil
}

// Release drops the flock and closes the underlying file. Subsequent calls are
// no-ops and return the original Release error (if any).
func (l *Lock) Release() error {
	if l == nil {
		return nil
	}
	l.once.Do(func() {
		// Closing the fd implicitly releases the flock per flock(2), but we
		// unlock explicitly so the call is symmetric with Acquire.
		if err := syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN); err != nil {
			l.err = fmt.Errorf("flock unlock %s: %w", l.path, err)
		}
		if err := l.f.Close(); err != nil && l.err == nil {
			l.err = fmt.Errorf("flock close %s: %w", l.path, err)
		}
	})
	return l.err
}
