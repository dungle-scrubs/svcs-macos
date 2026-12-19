// Owns: `svcs apply` command wiring — flag parsing, JSON/text result
// rendering, prune summary formatting.
// Does NOT own: the apply algorithm itself — delegates to reconcile.Apply.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/dungle-scrubs/svcs-macos/internal/launchctl"
	"github.com/dungle-scrubs/svcs-macos/internal/reconcile"
)

func newApplyCmd() *cobra.Command {
	var (
		force         bool
		service       string
		unloadTimeout time.Duration
		asJSON        bool
	)
	c := &cobra.Command{
		Use:   "apply",
		Args:  cobra.NoArgs,
		Short: "Reconcile the fragment union to launchd",
		Long:  "Apply the complete fragment directory and prune missing managed jobs.\nUse --service NAME to change only one job without pruning.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if unloadTimeout <= 0 {
				return fmt.Errorf("--unload-timeout must be positive")
			}
			rc, err := loadCtx(cmd)
			if err != nil {
				return err
			}
			if !asJSON {
				printWarnings(cmd, rc.Warnings)
				printFragmentDiagnostics(cmd, rc.Load)
			}

			apply := &reconcile.Apply{
				LaunchAgentsDir: rc.LaunchAgentsDir,
				StateDir:        rc.StateDir,
				InstallID:       rc.InstallID,
				UID:             rc.UID,
				LaunchCtl:       rc.LaunchCtl,
				WrapperGen:      rc.WrapperGen,
				UnloadTimeout:   unloadTimeout,
			}
			res, err := apply.Run(cmd.Context(), rc.Config, rc.applyOptions(force, service))
			if err != nil {
				return err
			}

			if asJSON {
				printJSON(cmd, buildJSONReport(res, rc.Load))
			} else {
				printApplyResult(cmd, res)
			}
			if len(rc.Load.Conflicts) > 0 {
				return errors.Join(runFailure(res), fmt.Errorf("conflicting launchd labels"))
			}
			return runFailure(res)
		},
	}
	c.Flags().DurationVar(&unloadTimeout, "unload-timeout", launchctl.DefaultUnloadTimeout, "maximum wait for the old job to unload; must exceed its exit timeout")
	c.Flags().BoolVar(&force, "force", false, "bootout-then-bootstrap unconditionally, even on no diff")
	c.Flags().StringVar(&service, "service", "", "restrict to a single service (YAML map key)")
	c.Flags().BoolVar(&asJSON, "json", false, "machine-readable result on stdout (consumed by fleet)")
	return c
}

func printJSON(cmd *cobra.Command, report any) {
	enc := json.NewEncoder(cmd.OutOrStdout())
	enc.SetIndent("", "  ")
	_ = enc.Encode(report)
}

// runFailure returns the error that fails the apply run: per-service
// failures, prune removal failures, and prune scan failures. A nil return
// means every part of the run — services and prune pass — succeeded.
func runFailure(res *reconcile.Result) error {
	var errs []error
	if n := res.FailedCount(); n > 0 {
		errs = append(errs, fmt.Errorf("%d service(s) failed", n))
	}
	if n := res.PruneFailedCount(); n > 0 {
		errs = append(errs, fmt.Errorf("%d prune operation(s) failed", n))
	}
	if err := res.PruneScanErr; err != nil {
		errs = append(errs, fmt.Errorf("prune scan failed: %w", err))
	}
	return errors.Join(errs...)
}

func printApplyResult(cmd *cobra.Command, res *reconcile.Result) {
	stdout := cmd.OutOrStdout()
	stderr := cmd.ErrOrStderr()

	names := make([]string, 0, len(res.Services))
	for n := range res.Services {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		sr := res.Services[n]
		line := fmt.Sprintf("%-12s %s — %s\n", sr.Status, n, sr.Reason)
		if sr.Status == reconcile.StatusFailed {
			_, _ = stderr.Write([]byte(line))
			if sr.Error != nil && !strings.Contains(sr.Reason, sr.Error.Error()) {
				fmt.Fprintf(stderr, "  %v\n", sr.Error)
			}
		} else {
			_, _ = stdout.Write([]byte(line))
		}
	}
	preserved := res.PreservedCount()
	for _, p := range res.Pruned {
		if p.Action == reconcile.ActionPruned {
			if p.Err != nil {
				fmt.Fprintf(stderr, "pruned       %s — removal failed: %v\n", p.ServiceName, p.Err)
				continue
			}
			fmt.Fprintf(stdout, "pruned       %s — %s\n", p.ServiceName, p.Reason)
			continue
		}
		fmt.Fprintf(stderr, "preserved    %s — %s (fragment %q)\n", p.ServiceName, p.Action, p.Fragment)
	}
	if res.PruneScanErr != nil {
		fmt.Fprintf(stderr, "prune scan failed: %v\n", res.PruneScanErr)
	}
	fmt.Fprintf(stdout, "\nsummary: applied=%d unchanged=%d failed=%d skipped=%d pruned=%d preserved=%d prune_failed=%d\n",
		res.AppliedCount(), res.UnchangedCount(), res.FailedCount(), res.SkippedCount(), res.PrunedCount(), preserved, res.PruneFailedCount())
}
