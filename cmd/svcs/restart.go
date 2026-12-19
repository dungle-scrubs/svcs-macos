// Owns: restart argument parsing and output; does NOT own lifecycle orchestration.
package main

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/dungle-scrubs/svcs-macos/internal/launchctl"
	"github.com/dungle-scrubs/svcs-macos/internal/reconcile"
)

func newRestartCmd() *cobra.Command {
	var unloadTimeout time.Duration
	c := &cobra.Command{
		Use:   "restart <service>",
		Short: "Restart a service after waiting for its old job to unload",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if unloadTimeout <= 0 {
				return fmt.Errorf("--unload-timeout must be positive")
			}
			rc, err := loadCtx(cmd)
			if err != nil {
				return err
			}
			printWarnings(cmd, rc.Warnings)
			svc, err := rc.requireService(args[0])
			if err != nil {
				return err
			}
			a := &reconcile.Apply{
				LaunchAgentsDir: rc.LaunchAgentsDir,
				StateDir:        rc.StateDir,
				InstallID:       rc.InstallID,
				LaunchCtl:       rc.LaunchCtl,
				UnloadTimeout:   unloadTimeout,
			}
			if err := a.Restart(cmd.Context(), svc.Label); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "restarted %s\n", svc.Label)
			return nil
		},
	}
	c.Flags().DurationVar(&unloadTimeout, "unload-timeout", launchctl.DefaultUnloadTimeout, "maximum wait for the old job to unload; must exceed its exit timeout")
	return c
}
