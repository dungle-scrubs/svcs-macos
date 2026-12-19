// Owns: status command wiring and text output; does NOT own: launchctl invocation or runtime parsing.
package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/dungle-scrubs/svcs-macos/internal/config"
	"github.com/dungle-scrubs/svcs-macos/internal/launchctl"
)

// fileState is whether the plist exists on disk.
type fileState int

const (
	filePresent fileState = iota
	fileAbsent
)

func (f fileState) String() string {
	switch f {
	case filePresent:
		return "present"
	case fileAbsent:
		return "missing"
	}
	return "unknown"
}

// loadedState is the launchctl print outcome rendered for the user.
type loadedDisplay int

const (
	loadedYes     loadedDisplay = iota // launchctl print exit 0
	loadedNo                           // launchctl print exit 113 (not loaded)
	loadedUnknown                      // launchctl call errored
)

func (l loadedDisplay) String() string {
	switch l {
	case loadedYes:
		return "yes"
	case loadedNo:
		return "no"
	case loadedUnknown:
		return "?"
	}
	return ""
}

// statusRecord is a single row in the compact status output.
type statusRecord struct {
	Name     string
	Label    string
	File     fileState
	Loaded   loadedDisplay
	Health   healthDisplay
	Schedule string
}

// healthDisplay is the configured service health command outcome.
type healthDisplay int

const (
	healthNotConfigured healthDisplay = iota
	healthOK
	healthFail
	healthUnknown
)

func (h healthDisplay) String() string {
	switch h {
	case healthNotConfigured:
		return "--"
	case healthOK:
		return "ok"
	case healthFail:
		return "fail"
	case healthUnknown:
		return "?"
	}
	return ""
}

// scheduleSummary describes how a service is triggered: a calendar cadence
// ("daily 05:00"), a long-running daemon ("daemon"), a one-time run at load
// ("at-load"), or manual ("manual").
func scheduleSummary(svc *config.Service) string {
	if svc.Schedule != nil {
		return formatCadence(svc.Schedule)
	}
	if svc.KeepAlive || svc.KeepAliveConditions != nil {
		return "daemon"
	}
	if svc.RunAtLoad {
		return "at-load"
	}
	return "manual"
}

// formatCadence renders a StartCalendarInterval as a short human cadence.
// Unset fields mean "any", so the coarsest set field decides the period.
// Simple unambiguous shapes keep the compact wording; anything that would
// hide a constraint (wildcard minute, month, combined date fields) falls
// back to naming the configured fields explicitly.
func formatCadence(s *config.Schedule) string {
	weekdays := []string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}
	months := []string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}
	weekday := func(w int) string { return weekdays[(w%7+7)%7] } // 0 and 7 both mean Sunday

	// Time of day. An unset minute stays a wildcard: Hour=5 alone fires every
	// minute of hour 5, so it must never render as "05:00".
	when := ""
	switch {
	case s.Hour != nil && s.Minute != nil:
		when = fmt.Sprintf("%02d:%02d", *s.Hour, *s.Minute)
	case s.Hour != nil:
		when = fmt.Sprintf("%02d:*", *s.Hour)
	case s.Minute != nil:
		when = fmt.Sprintf(":%02d", *s.Minute)
	}

	// Compact wording only for shapes where nothing configured is hidden.
	switch {
	case s.Weekday == nil && s.Day == nil && s.Month == nil && s.Hour != nil:
		return "daily " + when
	case s.Weekday == nil && s.Day == nil && s.Month == nil && s.Minute != nil:
		return "hourly " + when
	case s.Weekday != nil && s.Day == nil && s.Month == nil:
		return strings.TrimSpace("weekly " + weekday(*s.Weekday) + " " + when)
	case s.Day != nil && s.Month == nil && s.Weekday == nil:
		return strings.TrimSpace(fmt.Sprintf("monthly d%d %s", *s.Day, when))
	case s.Day != nil && s.Month != nil && s.Weekday == nil:
		return strings.TrimSpace(fmt.Sprintf("yearly %s d%d %s", months[*s.Month-1], *s.Day, when))
	}

	// Fallback: list every configured field explicitly, date first.
	var parts []string
	if s.Month != nil {
		parts = append(parts, "month="+months[*s.Month-1])
	}
	if s.Day != nil {
		parts = append(parts, fmt.Sprintf("day=%d", *s.Day))
	}
	if s.Weekday != nil {
		parts = append(parts, "weekday="+weekday(*s.Weekday))
	}
	if s.Hour != nil {
		parts = append(parts, fmt.Sprintf("hour=%d", *s.Hour))
	}
	if s.Minute != nil {
		parts = append(parts, fmt.Sprintf("minute=%d", *s.Minute))
	}
	if len(parts) == 0 {
		return "scheduled"
	}
	return "scheduled " + strings.Join(parts, " ")
}

// printer abstracts launchctl.Client so tests can substitute a fake.
type printer interface {
	Print(ctx context.Context, label string) (launchctl.LoadedState, []byte, error)
}

func newStatusCmd() *cobra.Command {
	return newStatusCmdWithLoader(loadReadCtx)
}

func newStatusCmdWithLoader(load func(*cobra.Command) (*runCtx, error)) *cobra.Command {
	var raw, asJSON bool
	c := &cobra.Command{
		Use:   "status [<service>]",
		Short: "Show service status (compact summary, --json, or --raw launchctl print)",
		Long: "Show service status. Compact and JSON output run configured shell health commands. --json writes a versioned document to stdout.\n" +
			"Exit 0 includes failing services and health checks; exit 1 means status could not be read.\n" +
			"--json and --raw cannot be combined. Diagnostics go to stderr.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if asJSON {
				return runStatusJSON(cmd, args, raw, load)
			}
			rc, err := load(cmd)
			if err != nil {
				return err
			}
			printWarnings(cmd, rc.Warnings)
			incomplete := reportIncomplete(cmd, rc.Load)

			if raw {
				if len(args) != 1 {
					return fmt.Errorf("--raw requires a service argument")
				}
				return errors.Join(incomplete, runStatusRaw(cmd, rc, args[0]))
			}
			return errors.Join(incomplete, runStatusCompact(cmd, rc, args))
		},
	}
	c.Flags().BoolVar(&raw, "raw", false, "passthrough launchctl print for the given service")
	c.Flags().BoolVar(&asJSON, "json", false, "machine-readable status on stdout")
	return c
}

func runStatusRaw(cmd *cobra.Command, rc *runCtx, name string) error {
	svc, err := rc.requireService(name)
	if err != nil {
		return err
	}
	state, raw, err := rc.LaunchCtl.Print(cmd.Context(), svc.Label)
	if err != nil {
		return err
	}
	if state == launchctl.StateNotLoaded {
		return fmt.Errorf("%s is not loaded. Apply will load it again", svc.Label)
	}
	_, _ = cmd.OutOrStdout().Write(raw)
	return nil
}

func runStatusCompact(cmd *cobra.Command, rc *runCtx, args []string) error {
	only := ""
	if len(args) == 1 {
		only = args[0]
	}
	records, err := buildStatuses(context.Background(), rc.Config, rc.LaunchAgentsDir, rc.LaunchCtl, only)
	if err != nil {
		return err
	}
	printStatuses(cmd, records)
	return nil
}

// buildStatuses returns one record per service in cfg (filtered by `only`).
// Pure-ish: reads the filesystem and calls launchctl Print, but otherwise
// has no side effects.
func buildStatuses(ctx context.Context, cfg *config.Config, laDir string, lc printer, only string) ([]statusRecord, error) {
	names := make([]string, 0, len(cfg.Services))
	for n := range cfg.Services {
		if only != "" && n != only {
			continue
		}
		names = append(names, n)
	}
	sort.Strings(names)
	if only != "" && len(names) == 0 {
		return nil, fmt.Errorf("service %q is not in the config", only)
	}

	out := make([]statusRecord, 0, len(names))
	for _, name := range names {
		svc := cfg.Services[name]
		r := statusRecord{Name: name, Label: svc.Label, Schedule: scheduleSummary(svc)}

		switch _, err := os.Stat(laDir + "/" + svc.Label + ".plist"); {
		case err == nil:
			r.File = filePresent
		case errors.Is(err, fs.ErrNotExist):
			r.File = fileAbsent
		default:
			return nil, fmt.Errorf("stat plist %s: %w", svc.Label, err)
		}

		state, _, err := lc.Print(ctx, svc.Label)
		switch {
		case err != nil:
			r.Loaded = loadedUnknown
		case state == launchctl.StateLoaded:
			r.Loaded = loadedYes
		default:
			r.Loaded = loadedNo
		}
		r.Health = runHealthStatus(ctx, svc)
		out = append(out, r)
	}
	return out, nil
}

func runHealthStatus(ctx context.Context, svc *config.Service) healthDisplay {
	if svc.Health == nil || svc.Health.Command == "" {
		return healthNotConfigured
	}
	timeout := time.Duration(svc.Health.TimeoutSeconds * float64(time.Second))
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	err := exec.CommandContext(cctx, "/bin/sh", "-c", svc.Health.Command).Run()
	if err == nil {
		return healthOK
	}
	if cctx.Err() != nil {
		return healthUnknown
	}
	return healthFail
}

func printStatuses(cmd *cobra.Command, records []statusRecord) {
	w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tLABEL\tFILE\tLOADED\tHEALTH\tSCHEDULE")
	for _, r := range records {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", r.Name, r.Label, r.File, r.Loaded, r.Health, r.Schedule)
	}
	_ = w.Flush()
}
