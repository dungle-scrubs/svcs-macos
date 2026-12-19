// Owns: `svcs doctor` command — read-only validation of config and
// runtime state. Aggregates per-service + global checks into a single report.
// Does NOT own: state mutation. doctor MUST NOT modify any plist, wrapper,
// state file, or launchctl job.
package main

import (
	"context"
	"fmt"
	"sort"

	"github.com/spf13/cobra"

	"github.com/dungle-scrubs/svcs-macos/internal/doctor"
)

func newDoctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check configuration and runtime state, including configured shell health commands",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			rc, err := loadInspection(cmd)
			if err != nil {
				return err
			}
			incomplete := reportIncomplete(cmd, rc.Load)
			d := &doctor.Doctor{
				Incomplete:      incomplete != nil,
				LaunchAgentsDir: rc.LaunchAgentsDir,
				InstallID:       rc.InstallID,
				LaunchCtl:       rc.LaunchCtl,
				Op:              doctor.ExecOpChecker{},
			}
			report := d.Run(context.Background(), rc.Config, rc.Warnings)
			printDoctorReport(cmd, report)
			if report.FailedCount() > 0 {
				return fmt.Errorf("%d check(s) failed", report.FailedCount())
			}
			return nil
		},
	}
}

func printDoctorReport(cmd *cobra.Command, r *doctor.Report) {
	stdout := cmd.OutOrStdout()

	// Group results by service ("" = global).
	byService := map[string][]doctor.CheckResult{}
	order := []string{}
	for _, x := range r.Results {
		if _, ok := byService[x.Service]; !ok {
			order = append(order, x.Service)
		}
		byService[x.Service] = append(byService[x.Service], x)
	}
	sort.Strings(order)

	pass, fail, skip := 0, 0, 0
	for _, svc := range order {
		header := svc
		if header == "" {
			header = "(global)"
		}
		fmt.Fprintf(stdout, "%s\n", header)
		for _, c := range byService[svc] {
			marker := "?"
			switch c.Status {
			case doctor.StatusPass:
				marker = "✓"
				pass++
			case doctor.StatusFail:
				marker = "✗"
				fail++
			case doctor.StatusSkip:
				marker = "-"
				skip++
			}
			fmt.Fprintf(stdout, "  %s %-22s %s\n", marker, c.Check, c.Detail)
		}
	}
	fmt.Fprintf(stdout, "\nsummary: pass=%d fail=%d skip=%d\n", pass, fail, skip)
}
