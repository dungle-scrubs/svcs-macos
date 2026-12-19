package reconcile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/dungle-scrubs/svcs-macos/internal/config"
)

// Prechecker validates a service definition against the local filesystem
// before any state mutation. Per RFC § Apply-time prechecks (D-010), a
// failure for one service must NOT block reconcile of others — Apply
// records the failure as a per-service Status and continues.
type Prechecker interface {
	Check(svc *config.Service) error
}

// FSPrechecker is the production Prechecker. It verifies the service's
// command is an executable file and (if set) workingDirectory exists as a
// directory.
type FSPrechecker struct{}

// Check implements Prechecker.
func (FSPrechecker) Check(svc *config.Service) error {
	info, err := os.Stat(svc.Command)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("command %q does not exist", svc.Command)
		}
		return fmt.Errorf("stat command %q: %w", svc.Command, err)
	}
	if info.IsDir() {
		return fmt.Errorf("command %q is a directory", svc.Command)
	}
	if info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("command %q is not executable (mode %o)", svc.Command, info.Mode().Perm())
	}

	if svc.Logs != nil {
		for _, path := range []string{svc.Logs.Stdout, svc.Logs.Stderr} {
			if path == "" {
				continue
			}
			dir := filepath.Dir(path)
			info, err := os.Stat(dir)
			if err != nil {
				return fmt.Errorf("log directory %q: %w", dir, err)
			}
			if !info.IsDir() {
				return fmt.Errorf("log directory %q is not a directory", dir)
			}
		}
	}
	if svc.WorkingDirectory != "" {
		wd, err := os.Stat(svc.WorkingDirectory)
		if err != nil {
			return fmt.Errorf("workingDirectory %q: %w", svc.WorkingDirectory, err)
		}
		if !wd.IsDir() {
			return fmt.Errorf("workingDirectory %q is not a directory", svc.WorkingDirectory)
		}
	}
	return nil
}
