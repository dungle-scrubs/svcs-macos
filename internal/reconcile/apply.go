// Package reconcile is the apply orchestrator: flock + per-service prechecks +
// render + diff + bootout/bootstrap + loaded-state self-heal.
//
// Owns: end-to-end apply loop, ServiceResult bookkeeping, refusal of
// unmanaged or foreign-managed plists.
// Does NOT own: YAML parse (config), plist render (plist), launchctl
// invocation (launchctl), atomic write (atomic), flock (flock), wrapper
// generation (wrapper, M8).
package reconcile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/dungle-scrubs/svcs-macos/internal/atomic"
	"github.com/dungle-scrubs/svcs-macos/internal/config"
	"github.com/dungle-scrubs/svcs-macos/internal/flock"
	"github.com/dungle-scrubs/svcs-macos/internal/launchctl"
	"github.com/dungle-scrubs/svcs-macos/internal/marker"
	"github.com/dungle-scrubs/svcs-macos/internal/plist"
	"github.com/dungle-scrubs/svcs-macos/internal/wrapper"
)

const (
	plistMode    = 0o644
	applyLockExt = "apply.lock"
)

// Options modifies a single Apply.Run invocation.
type Options struct {
	// Force performs bootout-then-bootstrap unconditionally, even when the
	// installed plist matches the desired one (D-005).
	Force bool

	// OnlyService, if non-empty, restricts the run to a single service name
	// (matches the YAML map key). A scoped run never prunes: removal passes
	// only run when the whole union is applied.
	OnlyService string

	// InvalidFragments lists fragment names that failed to load. Services
	// installed from those fragments are preserved, never pruned.
	InvalidFragments []string

	// DuplicateNames lists service names defined in more than one fragment.
	// They are skipped in both fragments and their installs are preserved.
	DuplicateNames                []string
	ConflictNames, ConflictLabels []string
}

// CheckReplacement protects an old label even if the conflicting definitions
// now use a different label. The apply loop runs before the prune pass.
func (o Options) CheckReplacement(data []byte, installID, name string) error {
	installed, err := marker.ParseTuple(data)
	switch {
	case err != nil:
		return fmt.Errorf("could not parse markers in installed plist: %w", err)
	case !installed.Managed:
		return fmt.Errorf("refusing to overwrite unmanaged plist: %w", marker.ErrNotManaged)
	case installID == "":
		return errors.New("cannot verify ownership of installed plist without a local install ID")
	case !installed.IsOwned(installID):
		return fmt.Errorf("refusing to overwrite plist owned by a different install id: %w", marker.ErrInstallIDMismatch)
	}
	old := installed.ServiceName
	if old == "" || old == name {
		return nil
	}
	if o.OnlyService != "" || len(o.InvalidFragments) > 0 || slices.Contains(o.DuplicateNames, old) || slices.Contains(o.ConflictNames, old) {
		return fmt.Errorf("cannot replace installed service %q with %q in a scoped or incomplete apply", old, name)
	}
	return nil
}

// WrapperGenerator produces a wrapper-script path for services with op://
// references. M6 leaves this unset; M8 wires up the real implementation. When
// nil, services with HasSecrets are recorded as Skipped instead of applied.
//
// Path returns the path Generate WOULD use, without writing — needed by diff
// (no side effects) and destroy (cleanup without re-rendering).
type WrapperGenerator interface {
	Generate(svc *config.Service) (path string, err error)
	Path(svc *config.Service) string
}

// Apply orchestrates a reconcile pass.
//
// All filesystem and launchctl interaction goes through the configured
// helpers — tests substitute fakes; production wires up the real defaults.
type Apply struct {
	LaunchAgentsDir string            // typically ~/Library/LaunchAgents
	StateDir        string            // typically ~/.local/share/svcs
	InstallID       string            // from marker.Store
	UID             int               // for launchctl domain (gui/<UID>)
	LaunchCtl       *launchctl.Client // wraps launchctl invocations
	Prechecker      Prechecker        // default FSPrechecker via NewApply
	WrapperGen      WrapperGenerator  // optional; nil → secret services skipped
	UnloadTimeout   time.Duration     // zero uses launchctl.DefaultUnloadTimeout
}

// Run executes a full apply pass.
//
// Returns a Result populated with one ServiceResult per service in cfg
// (subject to OnlyService filtering). A nil error from Run means the
// orchestration completed; per-service failures are reported via
// ServiceResult.Status == StatusFailed without aborting the whole run.
//
// Run returns a non-nil error only when the orchestration itself fails
// before per-service work begins — flock contention, missing state dir, etc.
func (a *Apply) Run(ctx context.Context, cfg *config.Config, opts Options) (*Result, error) {
	if a.Prechecker == nil {
		a.Prechecker = FSPrechecker{}
	}

	lockPath := filepath.Join(a.StateDir, applyLockExt)
	lock, err := flock.Acquire(lockPath)
	if err != nil {
		return nil, fmt.Errorf("acquire apply lock: %w", err)
	}
	defer lock.Release()

	res := &Result{Services: make(map[string]*ServiceResult, len(cfg.Services))}

	// Stable iteration so launchctl call order is reproducible across runs
	// (handy for tests; harmless in production).
	names := make([]string, 0, len(cfg.Services))
	for name := range cfg.Services {
		if opts.OnlyService != "" && name != opts.OnlyService {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		sr := &ServiceResult{Name: name}
		a.applyService(ctx, cfg.Services[name], opts, sr)
		res.Services[name] = sr
	}

	if opts.OnlyService == "" {
		res.Pruned, res.PruneScanErr = a.pruneMissing(ctx, cfg, opts, res.Services)
	}
	return res, nil
}

// FragmentOnly proves that the entire installed job matches after substituting
// its old provenance. A change to any other field still requires a reload.
func FragmentOnly(svc *config.Service, installID, wp string, installed []byte) bool {
	tup, err := marker.ParseTuple(installed)
	if err != nil || tup.Fragment == svc.Fragment {
		return false
	}
	old := *svc
	old.Fragment = tup.Fragment
	prior, err := plist.Render(&old, installID, wp)
	return err == nil && bytes.Equal(installed, prior)
}

func (sr *ServiceResult) fail(reason string, err error) {
	sr.Status, sr.Reason, sr.Error = StatusFailed, reason, err
}

func (a *Apply) applyService(ctx context.Context, svc *config.Service, opts Options, sr *ServiceResult) {
	if err := a.Prechecker.Check(svc); err != nil {
		sr.fail("precheck failed: "+err.Error(), err)
		return
	}
	wp := ""
	if svc.HasSecrets {
		if a.WrapperGen == nil {
			sr.Status, sr.Reason = StatusSkipped, "wrapper generator unavailable"
			return
		}
		wp = a.WrapperGen.Path(svc)
	}
	desired, err := plist.Render(svc, a.InstallID, wp)
	if err != nil {
		sr.fail("render failed", err)
		return
	}
	plistPath := filepath.Join(a.LaunchAgentsDir, svc.Label+".plist")
	installed, exists, err := readInstalled(plistPath)
	if err != nil {
		sr.fail("read installed plist failed", err)
		return
	}
	if exists {
		if err := opts.CheckReplacement(installed, a.InstallID, svc.Name); err != nil {
			sr.fail(fmt.Sprintf("%s: %v", plistPath, err), err)
			return
		}
	}
	previous, scriptChanged, err := wrapper.Inspect(svc, wp)
	if err != nil {
		sr.fail("read wrapper failed", err)
		return
	}

	matches := bytes.Equal(installed, desired)
	metadataOnly := exists && !matches && FragmentOnly(svc, a.InstallID, wp, installed)
	reload := !exists || opts.Force || scriptChanged || (!matches && !metadataOnly)
	mutated := reload || !matches
	wasLoaded := false
	if exists && reload {
		wasLoaded, err = a.bootoutAndWait(ctx, svc.Label)
		if err != nil {
			sr.fail("bootout or unload wait failed", err)
			return
		}
	}
	rollback := previousInstall{
		label: svc.Label, plistPath: plistPath, plist: installed, rewritePlist: !matches && exists,
		wrapperPath: wp, wrapper: previous, rewriteWrapper: scriptChanged, wasLoaded: wasLoaded,
	}
	failUpdate := func(reason string, cause error) {
		sr.fail(reason, cause)
		if reload && (exists || scriptChanged) {
			rollback.restore(ctx, a, sr)
		}
	}
	if svc.HasSecrets {
		if _, err := a.WrapperGen.Generate(svc); err != nil {
			failUpdate("wrapper generation failed", err)
			return
		}
	}
	if !matches {
		if err := atomic.WriteFile(plistPath, desired, plistMode); err != nil {
			failUpdate("write plist failed", err)
			return
		}
	}
	if reload {
		if err := a.LaunchCtl.Bootstrap(ctx, plistPath); err != nil {
			if exists || scriptChanged {
				// Do not overwrite files if launchd may have accepted the new job.
				state, _, probeErr := a.LaunchCtl.Print(ctx, svc.Label)
				if probeErr != nil {
					sr.fail("bootstrap failed after install, load state unknown", errors.Join(err, probeErr))
					return
				}
				if state == launchctl.StateLoaded {
					sr.fail("bootstrap failed after install, label still loaded", err)
					return
				}
			}
			failUpdate("bootstrap failed", err)
			return
		}
	} else if metadataOnly {
		sr.Reason = "updated fragment marker without restarting"
	}

	// Check for an unloaded job even when no files changed.
	state, _, err := a.LaunchCtl.Print(ctx, svc.Label)
	if err != nil {
		sr.Status = StatusFailed
		sr.Error = err
		sr.Reason = "loaded-state check failed"
		return
	}
	if state == launchctl.StateNotLoaded {
		// Heal: bootstrap. No file mutation; this catches interrupted prior applies.
		if err := a.LaunchCtl.Bootstrap(ctx, plistPath); err != nil {
			sr.Status = StatusFailed
			sr.Error = err
			sr.Reason = "loaded-state self-heal bootstrap failed"
			return
		}
		mutated = true
		sr.Reason = "loaded-state self-heal: bootstrapped installed job"
	}

	if mutated {
		sr.Status = StatusApplied
		if sr.Reason == "" {
			sr.Reason = "applied"
		}
	} else {
		sr.Status = StatusUnchanged
		sr.Reason = "matched + loaded"
	}
}

// readInstalled returns the contents of plistPath, a flag indicating whether
// the file exists, and an error if reading failed for any reason other than
// "not exist".
func readInstalled(plistPath string) ([]byte, bool, error) {
	b, err := os.ReadFile(plistPath)
	if err == nil {
		return b, true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	return nil, false, err
}
