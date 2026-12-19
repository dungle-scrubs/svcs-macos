// Package atomic provides crash-safe file replacement via the standard
// temp-file + fsync + rename + parent-fsync sequence.
//
// Owns: WriteFile. Single function, single responsibility.
// Does NOT own: directory creation, mode-of-parent enforcement, locking.
//
// The parent-directory fsync (D-017) is what makes the rename durable across
// power loss: rename(2) is atomic in the filesystem journal, but the new
// directory entry is not committed to disk until the directory's metadata is
// fsynced.
package atomic

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// WriteFile writes data to path atomically: a temp file in the same directory
// is created, fsync'd, renamed onto path, and the parent directory is fsync'd.
// If any step fails, the temp file is removed before returning the error.
//
// The parent directory MUST exist; WriteFile does not create directories.
func WriteFile(path string, data []byte, mode fs.FileMode) (retErr error) {
	dir := filepath.Dir(path)

	// Confirm parent exists up front so we get a clear error rather than the
	// less-obvious "create temp file" failure.
	if info, err := os.Stat(dir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("atomic.WriteFile %s: parent directory does not exist", path)
		}
		return fmt.Errorf("atomic.WriteFile %s: stat parent: %w", path, err)
	} else if !info.IsDir() {
		return fmt.Errorf("atomic.WriteFile %s: parent %s is not a directory", path, dir)
	}

	tmp, err := os.CreateTemp(dir, ".svcs-"+filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("atomic.WriteFile %s: create temp: %w", path, err)
	}
	tmpPath := tmp.Name()

	// Cleanup helper for the failure paths. We swap the implementation to a
	// no-op once the rename succeeds.
	cleanup := func() { _ = os.Remove(tmpPath) }
	defer func() {
		if retErr != nil {
			cleanup()
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("atomic.WriteFile %s: write temp: %w", path, err)
	}

	// Set the requested mode explicitly (CreateTemp uses 0600 by default).
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("atomic.WriteFile %s: chmod temp: %w", path, err)
	}

	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("atomic.WriteFile %s: fsync temp: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("atomic.WriteFile %s: close temp: %w", path, err)
	}

	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("atomic.WriteFile %s: rename: %w", path, err)
	}
	// Rename succeeded — the temp file is the target file now. Don't remove it.
	cleanup = func() {}

	// fsync the parent directory so the new directory entry is durable.
	if err := fsyncDir(dir); err != nil {
		return fmt.Errorf("atomic.WriteFile %s: fsync parent: %w", path, err)
	}

	return nil
}

func fsyncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
