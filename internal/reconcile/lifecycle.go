// Owns: shared job replacement sequencing; does NOT own subprocess mechanics.
package reconcile

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	hplist "howett.net/plist"

	"github.com/dungle-scrubs/svcs-macos/internal/flock"
	"github.com/dungle-scrubs/svcs-macos/internal/launchctl"
	"github.com/dungle-scrubs/svcs-macos/internal/marker"
)

func Initialize(agentsDir, stateDir string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(agentsDir, 0755); err != nil {
		return "", fmt.Errorf("ensure LaunchAgents dir: %w", err)
	}
	return marker.New(stateDir, home).InstallID()
}

func (a *Apply) Stop(ctx context.Context, label string) (launchctl.BootoutOutcome, error) {
	lock, err := flock.Acquire(filepath.Join(a.StateDir, applyLockExt))
	if err != nil {
		return 0, fmt.Errorf("acquire apply lock: %w", err)
	}
	defer lock.Release()
	if _, err := a.ownedPlist(label); err != nil {
		return 0, err
	}
	return a.LaunchCtl.Bootout(ctx, label)
}

// Only an unconditional daemon can be reloaded automatically without
// replaying a scheduled or one-shot task.
func restartableDaemon(data []byte) bool {
	var job struct {
		KeepAlive             bool
		StartCalendarInterval map[string]any
	}
	_, err := hplist.Unmarshal(data, &job)
	return err == nil && job.KeepAlive && job.StartCalendarInterval == nil
}

func (a *Apply) bootoutAndWait(ctx context.Context, label string) (bool, error) {
	outcome, err := a.LaunchCtl.Bootout(ctx, label)
	if err != nil {
		return false, fmt.Errorf("bootout: %w", err)
	}
	if outcome == launchctl.BootoutSuccessWasLoaded {
		return true, a.LaunchCtl.WaitUnloaded(ctx, label, a.UnloadTimeout)
	}
	return false, nil
}

func (a *Apply) startIfNeeded(ctx context.Context, label string, runAtLoad bool) error {
	if runAtLoad {
		return nil
	}
	// Plain kickstart is safe even if KeepAlive already started the job.
	return a.LaunchCtl.Kickstart(ctx, label)
}
