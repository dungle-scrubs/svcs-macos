package reconcile

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	hplist "howett.net/plist"

	"github.com/dungle-scrubs/svcs-macos/internal/config"
	"github.com/dungle-scrubs/svcs-macos/internal/flock"
	"github.com/dungle-scrubs/svcs-macos/internal/launchctl"
	"github.com/dungle-scrubs/svcs-macos/internal/marker"
)

// DestroyResult records the per-service outcome of Destroy.
type DestroyResult struct {
	Service        string
	PlistPath      string
	PlistRemoved   bool
	WrapperPath    string // empty if svc has no secrets
	WrapperRemoved bool
	BootoutOutcome launchctl.BootoutOutcome
}

// Destroy strictly removes a managed plist for svc, per RFC § Removal (D-003).
//
// The contract:
//   - The plist MUST be on disk; otherwise return error.
//   - The plist MUST carry com.svcs.managed=true; otherwise refuse with
//     marker.ErrNotManaged.
//   - The plist's com.svcs.installID MUST match this install id;
//     otherwise refuse with marker.ErrInstallIDMismatch.
//   - Bootout is attempted. Exit 0 (was loaded) and exit 3 + "No such process"
//     (was not loaded) are both treated as success. Any other failure is
//     propagated as error and the plist is NOT deleted.
//   - On success, the plist is deleted. If svc has secrets, the wrapper
//     script is also deleted (best-effort — missing wrapper is not an error).
func (a *Apply) Destroy(ctx context.Context, svc *config.Service) (*DestroyResult, error) {
	lockPath := filepath.Join(a.StateDir, applyLockExt)
	lock, err := flock.Acquire(lockPath)
	if err != nil {
		return nil, fmt.Errorf("acquire apply lock: %w", err)
	}
	defer lock.Release()

	plistPath := filepath.Join(a.LaunchAgentsDir, svc.Label+".plist")
	res := &DestroyResult{Service: svc.Name, PlistPath: plistPath}

	installed, err := os.ReadFile(plistPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("destroy %s: plist not on disk at %s", svc.Name, plistPath)
	}
	if err != nil {
		return nil, fmt.Errorf("destroy %s: read plist %s: %w", svc.Name, plistPath, err)
	}

	tup, err := marker.ParseTuple(installed)
	if err != nil {
		return nil, fmt.Errorf("destroy %s: parse markers in %s: %w", svc.Name, plistPath, err)
	}
	if !tup.Managed {
		return nil, fmt.Errorf("destroy %s at %s: %w", svc.Name, plistPath, marker.ErrNotManaged)
	}
	if !tup.IsOwned(a.InstallID) {
		return nil, fmt.Errorf("destroy %s at %s: %w (got %q, want %q)",
			svc.Name, plistPath, marker.ErrInstallIDMismatch, tup.InstallID, a.InstallID)
	}

	// Strict bootout. Both was-loaded and not-loaded count as success per
	// the launchctl client's classification; anything else is fatal.
	outcome, err := a.LaunchCtl.Bootout(ctx, svc.Label)
	if err != nil {
		return nil, fmt.Errorf("destroy %s: bootout: %w", svc.Name, err)
	}
	res.BootoutOutcome = outcome

	if err := os.Remove(plistPath); err != nil {
		return nil, fmt.Errorf("destroy %s: remove plist %s: %w", svc.Name, plistPath, err)
	}
	res.PlistRemoved = true

	if a.WrapperGen != nil && tup.ServiceName == svc.Name {
		wrapped := *svc
		wrapped.HasSecrets = true
		wp := a.WrapperGen.Path(&wrapped)
		if usesWrapper(installed, wp) {
			res.WrapperPath = wp
			res.WrapperRemoved, err = a.removeUnusedWrapper(wp)
			if err != nil {
				return nil, err
			}
		}
	}
	return res, nil
}

func usesWrapper(data []byte, path string) bool {
	var job struct{ ProgramArguments []string }
	_, err := hplist.Unmarshal(data, &job)
	return path != "" && err == nil && len(job.ProgramArguments) == 1 && job.ProgramArguments[0] == path
}

// A replacement label or a preserved job can still point to the same script.
func (a *Apply) removeUnusedWrapper(path string) (bool, error) {
	entries, err := os.ReadDir(a.LaunchAgentsDir)
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".plist") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(a.LaunchAgentsDir, e.Name()))
		if err != nil {
			return false, err
		}
		var job struct{ ProgramArguments []string }
		if _, err := hplist.Unmarshal(data, &job); err != nil {
			return false, fmt.Errorf("check %s before wrapper cleanup: %w", e.Name(), err)
		}
		if len(job.ProgramArguments) > 0 && job.ProgramArguments[0] == path {
			return false, nil
		}
	}
	if err := os.Remove(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("remove wrapper %s: %w", path, err)
	}
	return true, nil
}
