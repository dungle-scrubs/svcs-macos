// Owns: `svcs diff` command wiring + unified-diff rendering.
// Does NOT own: plist rendering (delegates to internal/plist), redaction
// (delegates to internal/redact), or filesystem mutation.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"

	"github.com/pmezard/go-difflib/difflib"
	"github.com/spf13/cobra"

	"github.com/dungle-scrubs/svcs-macos/internal/config"
	"github.com/dungle-scrubs/svcs-macos/internal/plist"
	"github.com/dungle-scrubs/svcs-macos/internal/reconcile"
	"github.com/dungle-scrubs/svcs-macos/internal/redact"
	"github.com/dungle-scrubs/svcs-macos/internal/wrapper"
)

type diffStatus int

const (
	diffMatch   diffStatus = iota // installed bytes == desired bytes
	diffMissing                   // no installed plist on disk
	diffDiffers                   // installed differs from desired
	diffMetadata
	diffBlocked
)

func (s diffStatus) String() string {
	switch s {
	case diffMatch:
		return "match"
	case diffMissing:
		return "missing"
	case diffDiffers:
		return "differs"
	case diffBlocked:
		return "blocked"
	case diffMetadata:
		return "metadata"
	}
	return "unknown"
}

// diffRecord is a per-service diff outcome.
type diffRecord struct {
	Name        string
	Status      diffStatus
	UnifiedDiff string // empty unless Status == diffDiffers (or diffMissing — full add)
}

// wrapperPathFn returns the wrapper path for a service. Pure function with
// no side effects (does NOT create the wrapper file).
type wrapperPathFn func(*config.Service) string

func newDiffCmd() *cobra.Command {
	var only string
	c := &cobra.Command{
		Use:   "diff",
		Args:  cobra.NoArgs,
		Short: "Preview plist changes, wrapper changes and removals",
		RunE: func(cmd *cobra.Command, args []string) error {
			rc, err := loadInspection(cmd)
			if err != nil {
				return err
			}
			printWarnings(cmd, rc.Warnings)
			incomplete := reportIncomplete(cmd, rc.Load)

			opts := rc.applyOptions(false, only)
			records, err := renderDiffs(rc.Config, rc.InstallID, rc.LaunchAgentsDir, rc.WrapperGen.Path, opts)
			if err != nil {
				return err
			}
			a := reconcile.Apply{LaunchAgentsDir: rc.LaunchAgentsDir, InstallID: rc.InstallID}
			prunes, scanErr := a.PreviewPrune(rc.Config, opts)
			printDiffs(cmd, records, len(prunes) == 0 && incomplete == nil && scanErr == nil)
			for _, p := range prunes {
				action := string(p.Action)
				if p.Action == reconcile.ActionPruned {
					action = "prune"
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s %s (label %s, fragment %q) %s\n", action, p.ServiceName, p.Label, p.Fragment, p.Reason)
			}
			for _, record := range records {
				if record.Status == diffBlocked {
					return errors.Join(incomplete, scanErr, errors.New("one or more replacements blocked"))
				}
			}
			return errors.Join(incomplete, scanErr)
		},
	}
	c.Flags().StringVar(&only, "service", "", "restrict to a single service (YAML map key)")
	return c
}

// renderDiffs computes a per-service diff record. Pure function — does not
// write to disk. Op:// references in the diff output are redacted.
func renderDiffs(cfg *config.Config, installID, laDir string, wrapperPath wrapperPathFn, opts reconcile.Options) ([]diffRecord, error) {
	names := make([]string, 0, len(cfg.Services))
	for n := range cfg.Services {
		if opts.OnlyService != "" && n != opts.OnlyService {
			continue
		}
		names = append(names, n)
	}
	sort.Strings(names)

	out := make([]diffRecord, 0, len(names))
	for _, name := range names {
		svc := cfg.Services[name]
		wp := wrapperPath(svc)
		_, scriptChanged, err := wrapper.Inspect(svc, wp)
		if err != nil {
			return nil, err
		}
		desired, err := plist.RenderPreview(svc, installID, wp)
		if err != nil {
			return nil, fmt.Errorf("render %s: %w", name, err)
		}
		installedPath := laDir + "/" + svc.Label + ".plist"
		installed, err := os.ReadFile(installedPath)
		if errors.Is(err, fs.ErrNotExist) {
			// Whole desired = addition; show it as a diff.
			text, derr := unifiedDiff([]byte{}, desired, "(none)", "desired")
			if derr != nil {
				return nil, derr
			}
			out = append(out, diffRecord{
				Name:        name,
				Status:      diffMissing,
				UnifiedDiff: redact.Redact(text),
			})
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read installed %s: %w", installedPath, err)
		}
		if err := opts.CheckReplacement(installed, installID, name); err != nil {
			out = append(out, diffRecord{Name: name, Status: diffBlocked, UnifiedDiff: redact.Redact(err.Error()) + "\n"})
			continue
		}
		if bytes.Equal(installed, desired) && !scriptChanged {
			out = append(out, diffRecord{Name: name, Status: diffMatch})
			continue
		}
		status := diffDiffers
		if !scriptChanged && reconcile.FragmentOnly(svc, installID, wp, installed) {
			status = diffMetadata
		}
		text, err := unifiedDiff(installed, desired, "installed", "desired")
		if err != nil {
			return nil, err
		}
		if scriptChanged {
			text += "wrapper changed (contents omitted)\n"
		}
		out = append(out, diffRecord{
			Name:        name,
			Status:      status,
			UnifiedDiff: redact.Redact(text),
		})
	}
	return out, nil
}

func unifiedDiff(a, b []byte, aLabel, bLabel string) (string, error) {
	d := difflib.UnifiedDiff{
		A:        difflib.SplitLines(string(a)),
		B:        difflib.SplitLines(string(b)),
		FromFile: aLabel,
		ToFile:   bLabel,
		Context:  3,
	}
	return difflib.GetUnifiedDiffString(d)
}

func printDiffs(cmd *cobra.Command, records []diffRecord, complete bool) {
	stdout := cmd.OutOrStdout()
	any := false
	for _, r := range records {
		if r.Status == diffMatch {
			fmt.Fprintf(stdout, "%-10s %s\n", r.Status, r.Name)
			continue
		}
		any = true
		fmt.Fprintf(stdout, "\n%-10s %s\n", r.Status, r.Name)
		_, _ = stdout.Write([]byte(r.UnifiedDiff))
	}
	if !any && complete {
		fmt.Fprintln(stdout, "\nall services match installed plists")
	}
}
