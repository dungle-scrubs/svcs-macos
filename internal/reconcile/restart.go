// Owns: restart safety checks and lifecycle; does NOT own rendering or subprocess execution.
package reconcile

import (
	"context"
	"fmt"
	"path/filepath"

	hplist "howett.net/plist"

	"github.com/dungle-scrubs/svcs-macos/internal/flock"
	"github.com/dungle-scrubs/svcs-macos/internal/marker"
)

// Restart reloads the installed, owned plist without applying config changes.
// It shares apply's lock and teardown barrier.
func (a *Apply) Restart(ctx context.Context, label string) error {
	lock, err := flock.Acquire(filepath.Join(a.StateDir, applyLockExt))
	if err != nil {
		return fmt.Errorf("acquire apply lock: %w", err)
	}
	defer lock.Release()

	b, err := a.ownedPlist(label)
	if err != nil {
		return err
	}
	plistPath := filepath.Join(a.LaunchAgentsDir, label+".plist")
	// Restart uses installed settings, which may differ from the current YAML.
	var installed struct {
		RunAtLoad bool `plist:"RunAtLoad"`
	}
	if _, err := hplist.Unmarshal(b, &installed); err != nil {
		return fmt.Errorf("read launch settings in %s: %w", plistPath, err)
	}
	if _, err := a.bootoutAndWait(ctx, label); err != nil {
		return err
	}
	if err := a.LaunchCtl.Bootstrap(ctx, plistPath); err != nil {
		return fmt.Errorf("bootstrap: %w", err)
	}
	if err := a.startIfNeeded(ctx, label, installed.RunAtLoad); err != nil {
		return fmt.Errorf("kickstart: %w", err)
	}
	return nil
}

func (a *Apply) ownedPlist(label string) ([]byte, error) {
	plistPath := filepath.Join(a.LaunchAgentsDir, label+".plist")
	b, exists, err := readInstalled(plistPath)
	if err != nil {
		return nil, fmt.Errorf("read plist %s: %w", plistPath, err)
	}
	if !exists {
		return nil, fmt.Errorf("plist not on disk for %s - run `svcs apply` first", label)
	}
	tup, err := marker.ParseTuple(b)
	if err != nil {
		return nil, fmt.Errorf("parse markers in %s: %w", plistPath, err)
	}
	if !tup.IsOwned(a.InstallID) {
		return nil, fmt.Errorf("refusing to change %s - installed plist is not managed by this install id", label)
	}
	return b, nil
}
