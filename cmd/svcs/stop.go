// Owns: `svcs stop` command — bootout only; plist NOT deleted.
// (`destroy` is the command that removes plists; that lives in M11.)
// Does NOT own: launchctl invocation, plist mutation.
package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/dungle-scrubs/svcs-macos/internal/launchctl"
	"github.com/dungle-scrubs/svcs-macos/internal/reconcile"
)

func newStopCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "stop <service>",
		Short: "Unload an installed service owned by this installation and keep its plist",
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
			a := reconcile.Apply{LaunchAgentsDir: rc.LaunchAgentsDir, StateDir: rc.StateDir, InstallID: rc.InstallID, LaunchCtl: rc.LaunchCtl}
			outcome, err := a.Stop(cmd.Context(), svc.Label)
			if err != nil {
				return fmt.Errorf("stop: %w", err)
			}
			switch outcome {
			case launchctl.BootoutSuccessWasLoaded:
				fmt.Fprintf(cmd.OutOrStdout(), "stopped %s\n", svc.Label)
			case launchctl.BootoutSuccessNotLoaded:
				fmt.Fprintf(cmd.OutOrStdout(), "%s was already not loaded\n", svc.Label)
			}
			return nil
		},
	}
}
