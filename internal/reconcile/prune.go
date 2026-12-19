// Owns: the post-apply prune pass — removal of services that left their
// fragment — constrained by ownership markers and fragment validity.
// Does NOT own: fragment parsing (fragments), subprocess mechanics (launchctl).
package reconcile

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/dungle-scrubs/svcs-macos/internal/config"
	"github.com/dungle-scrubs/svcs-macos/internal/marker"
)

// PruneAction classifies what the prune pass did with an installed plist
// whose definition is no longer current.
type PruneAction string

const (
	// ActionPruned: an owned install that is no longer the service's current
	// definition — the service left its fragment and is in no other fragment,
	// or its label changed and this plist is the obsolete install —
	// bootout + plist removed. Deleting an entry removes a service once all
	// fragments validate.
	ActionPruned            PruneAction = "pruned"
	ActionConditional       PruneAction = "prune-after-replacement"
	ActionPreservedConflict PruneAction = "preserved-label-conflict"
	// ActionPreservedInvalidFragment: the defining fragment failed to load,
	// or the service is absent from the valid union while any fragment is
	// invalid, so removal is uncertain and the install is left as it is.
	ActionPreservedInvalidFragment PruneAction = "preserved-fragment-invalid"
	// ActionPreservedDuplicate: the service name is defined in two fragments —
	// skipped in both, so the installed definition stays.
	ActionPreservedDuplicate PruneAction = "preserved-duplicate-name"
	// ActionPreservedUnattributed: the plist carries no fragment marker, so
	// no fragment can be blamed for its removal — left alone and reported.
	ActionPreservedUnattributed PruneAction = "preserved-no-fragment-marker"
	// ActionPreservedReplacement: no error-free applied or unchanged result was reported.
	ActionPreservedReplacement PruneAction = "preserved-replacement-unconfirmed"
)

// PruneResult records the prune-pass outcome for one installed plist.
type PruneResult struct {
	ServiceName string // com.svcs.serviceName marker
	Label       string // derived from the plist file name
	Fragment    string // com.svcs.fragment marker ("" when absent)
	PlistPath   string // absolute path
	wrapperPath string
	Action      PruneAction // what happened
	Reason      string      // for ActionPruned: why this install is obsolete
	Err         error       // non-nil when Action == ActionPruned and removal failed
}

// pruneMissing walks LaunchAgentsDir after the apply loop and reconciles
// installed svcs-owned plists against the union config (RFC § svcs: prune by
// fragment).
//
// Ownership constrains pruning: only plists with com.svcs.managed=true AND a
// matching install id are considered. Unmanaged and foreign-managed plists
// are never touched.
func (a *Apply) pruneMissing(ctx context.Context, cfg *config.Config, opts Options, results map[string]*ServiceResult) ([]PruneResult, error) {
	records, err := a.planPrune(cfg, opts, results, false)
	for i := range records {
		r := &records[i]
		if r.Action != ActionPruned {
			continue
		}
		r.Err = a.removeInstalled(ctx, r.Label, r.PlistPath)
		if r.Err == nil && r.wrapperPath != "" && err == nil {
			_, r.Err = a.removeUnusedWrapper(r.wrapperPath)
		}
	}
	return records, err
}

// PreviewPrune uses the same decisions as apply without removing any jobs.
func (a *Apply) PreviewPrune(cfg *config.Config, opts Options) ([]PruneResult, error) {
	if opts.OnlyService != "" {
		return nil, nil
	}
	return a.planPrune(cfg, opts, nil, true)
}

func (a *Apply) planPrune(cfg *config.Config, opts Options, results map[string]*ServiceResult, preview bool) ([]PruneResult, error) {
	entries, err := os.ReadDir(a.LaunchAgentsDir)
	if err != nil {
		// A missing dir is benign: nothing can be installed under it (the
		// CLI creates it before apply runs). Any other scan failure leaves
		// the pass incomplete and must be reported, never swallowed.
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("scan %s: %w", a.LaunchAgentsDir, err)
	}

	invalidFrags := make(map[string]bool, len(opts.InvalidFragments))
	for _, f := range opts.InvalidFragments {
		invalidFrags[f] = true
	}
	dupNames := make(map[string]bool, len(opts.DuplicateNames))
	for _, n := range opts.DuplicateNames {
		dupNames[n] = true
	}

	var out []PruneResult
	var scanErrs []error
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".plist") {
			continue
		}
		path := filepath.Join(a.LaunchAgentsDir, e.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			// Unreadable or unparseable candidates cannot be classified as
			// owned or foreign; report them instead of silently skipping, and
			// never touch them.
			scanErrs = append(scanErrs, fmt.Errorf("read %s: %w", path, err))
			continue
		}
		tup, err := marker.ParseTuple(data)
		if err != nil {
			scanErrs = append(scanErrs, fmt.Errorf("parse markers in %s: %w", path, err))
			continue
		}
		if !tup.IsOwned(a.InstallID) {
			continue
		}
		label := strings.TrimSuffix(e.Name(), ".plist")
		svc, desired := cfg.Services[tup.ServiceName]
		if desired && svc.Label == label {
			continue
		}
		pr := PruneResult{ServiceName: tup.ServiceName, Label: label, Fragment: tup.Fragment, PlistPath: path}
		sr := results[tup.ServiceName]

		switch {
		case slices.Contains(opts.ConflictNames, tup.ServiceName) || slices.Contains(opts.ConflictLabels, label):
			pr.Action = ActionPreservedConflict
		case dupNames[tup.ServiceName]:
			pr.Action = ActionPreservedDuplicate
		case invalidFrags[tup.Fragment]:
			pr.Action = ActionPreservedInvalidFragment
		case tup.Fragment == "":
			pr.Action = ActionPreservedUnattributed
		case desired && preview:
			pr.Action = ActionConditional
			pr.Reason = fmt.Sprintf("only if replacement %q succeeds", svc.Label)
		case desired && !replacementConfirmed(sr):
			pr.Action = ActionPreservedReplacement
		case !desired && len(opts.InvalidFragments) > 0:
			pr.Action = ActionPreservedInvalidFragment
		default:
			pr.Action = ActionPruned
			if desired {
				pr.Reason = fmt.Sprintf("obsolete label for service %q (now %q)", tup.ServiceName, svc.Label)
			} else {
				pr.Reason = fmt.Sprintf("left fragment %q, in no other fragment", tup.Fragment)
			}
			if !preview && a.WrapperGen != nil && tup.ServiceName != "" && filepath.Base(tup.ServiceName) == tup.ServiceName {
				wp := a.WrapperGen.Path(&config.Service{Name: tup.ServiceName, HasSecrets: true})
				if usesWrapper(data, wp) {
					pr.wrapperPath = wp
				}
			}
		}
		out = append(out, pr)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ServiceName < out[j].ServiceName })
	return out, errors.Join(scanErrs...)
}

func replacementConfirmed(sr *ServiceResult) bool {
	return sr != nil && sr.Error == nil && (sr.Status == StatusApplied || sr.Status == StatusUnchanged)
}

// removeInstalled boots the label out and deletes the plist. Bootout of a
// not-loaded label is idempotent success (same classification as Destroy).
func (a *Apply) removeInstalled(ctx context.Context, label, plistPath string) error {
	if _, err := a.LaunchCtl.Bootout(ctx, label); err != nil {
		return fmt.Errorf("bootout: %w", err)
	}
	if err := os.Remove(plistPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove plist: %w", err)
	}
	return nil
}
