// Owns: `svcs destroy <service>` command — strict removal of the
// managed plist and wrapper for one service.
// Does NOT own: the destroy algorithm — delegates to reconcile.Apply.Destroy.
package main

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/dungle-scrubs/svcs-macos/internal/launchctl"
	"github.com/dungle-scrubs/svcs-macos/internal/reconcile"
)

func newDestroyCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "destroy <service>",
		Short: "Strictly remove a managed service: bootout + delete plist + delete wrapper",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			rc, err := loadCtx(cmd)
			if err != nil {
				return err
			}
			printWarnings(cmd, rc.Warnings)

			svc, err := rc.requireService(args[0])
			if err != nil {
				return err
			}
			apply := &reconcile.Apply{
				LaunchAgentsDir: rc.LaunchAgentsDir,
				StateDir:        rc.StateDir,
				InstallID:       rc.InstallID,
				UID:             rc.UID,
				LaunchCtl:       rc.LaunchCtl,
				WrapperGen:      rc.WrapperGen,
			}
			res, err := apply.Destroy(context.Background(), svc)
			if err != nil {
				return err
			}
			printDestroyResult(cmd, res)
			return nil
		},
	}
}

func printDestroyResult(cmd *cobra.Command, r *reconcile.DestroyResult) {
	stdout := cmd.OutOrStdout()
	verb := "was loaded"
	if r.BootoutOutcome == launchctl.BootoutSuccessNotLoaded {
		verb = "was already not loaded"
	}
	fmt.Fprintf(stdout, "destroyed %s — %s; plist removed: %v", r.Service, verb, r.PlistRemoved)
	if r.WrapperPath != "" {
		fmt.Fprintf(stdout, "; wrapper removed: %v (%s)", r.WrapperRemoved, r.WrapperPath)
	}
	fmt.Fprintln(stdout)
}
