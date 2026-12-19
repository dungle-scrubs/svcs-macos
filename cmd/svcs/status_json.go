// Owns: versioned JSON status reports and bounded health collection; does NOT own: launchctl parsing or config loading.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/dungle-scrubs/svcs-macos/internal/config"
	"github.com/dungle-scrubs/svcs-macos/internal/launchctl"
)

type statusJSONReport struct {
	Version  int                 `json:"version"`
	Services []statusJSONService `json:"services"`
}

type statusJSONService struct {
	Name         string              `json:"name"`
	Label        string              `json:"label"`
	Fragment     string              `json:"fragment"`
	File         string              `json:"file"`
	Loaded       bool                `json:"loaded"`
	Kind         string              `json:"kind"`
	Schedule     *statusJSONSchedule `json:"schedule,omitempty"`
	State        string              `json:"state"`
	PID          *int                `json:"pid"`
	Runs         int                 `json:"runs"`
	LastExitCode *int                `json:"lastExitCode"`
	Health       string              `json:"health"`
	CheckedAt    string              `json:"checkedAt"`
}

type statusJSONSchedule struct {
	Minute  *int `json:"minute,omitempty"`
	Hour    *int `json:"hour,omitempty"`
	Day     *int `json:"day,omitempty"`
	Weekday *int `json:"weekday,omitempty"`
	Month   *int `json:"month,omitempty"`
}

type statusJSONError struct {
	Version int `json:"version"`
	Error   struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func runStatusJSON(cmd *cobra.Command, args []string, raw bool, load func(*cobra.Command) (*runCtx, error)) error {
	report, err := readStatusJSON(cmd, args, raw, load)
	enc := json.NewEncoder(cmd.OutOrStdout())
	enc.SetIndent("", "  ")
	if err != nil {
		failure := statusJSONError{Version: 1}
		failure.Error.Code = "status-read"
		failure.Error.Message = err.Error()
		if writeErr := enc.Encode(failure); writeErr != nil {
			return fmt.Errorf("%w; write status error: %v", err, writeErr)
		}
		return err
	}
	return enc.Encode(report)
}

func readStatusJSON(cmd *cobra.Command, args []string, raw bool, load func(*cobra.Command) (*runCtx, error)) (statusJSONReport, error) {
	if raw {
		return statusJSONReport{}, fmt.Errorf("--json and --raw cannot be combined")
	}
	rc, err := load(cmd)
	if err != nil {
		return statusJSONReport{}, err
	}
	printWarnings(cmd, rc.Warnings)
	if err := reportIncomplete(cmd, rc.Load); err != nil {
		return statusJSONReport{}, err
	}
	only := ""
	if len(args) == 1 {
		only = args[0]
	}
	return buildJSONStatuses(cmd.Context(), rc.Config, rc.LaunchAgentsDir, rc.LaunchCtl, only, time.Now)
}

func buildJSONStatuses(ctx context.Context, cfg *config.Config, laDir string, lc printer, only string, now func() time.Time) (statusJSONReport, error) {
	report := statusJSONReport{Version: 1, Services: make([]statusJSONService, 0, len(cfg.Services))}
	if only != "" && cfg.Services[only] == nil {
		return report, fmt.Errorf("service %q is not in the fragment union", only)
	}
	names := make([]string, 0, len(cfg.Services))
	for name := range cfg.Services {
		if only == "" || only == name {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		svc := cfg.Services[name]
		r := statusJSONService{
			Name: name, Label: svc.Label, Fragment: svc.FragmentPath,
			File: "present", Kind: "at-load", State: "not running",
		}
		if _, err := os.Stat(filepath.Join(laDir, svc.Label+".plist")); os.IsNotExist(err) {
			r.File = "missing"
		} else if err != nil {
			return report, fmt.Errorf("stat plist %s: %w", svc.Label, err)
		}
		switch {
		case svc.Schedule != nil:
			r.Kind = "schedule"
			s := svc.Schedule
			r.Schedule = &statusJSONSchedule{Minute: s.Minute, Hour: s.Hour, Day: s.Day, Weekday: s.Weekday, Month: s.Month}
		case svc.KeepAlive || svc.KeepAliveConditions != nil:
			r.Kind = "daemon"
		}
		state, raw, err := lc.Print(ctx, svc.Label)
		if err != nil {
			return report, err
		}
		r.Loaded = state == launchctl.StateLoaded
		if r.Loaded {
			runtime, err := launchctl.ParseRuntimeStatus(raw)
			if err != nil {
				return report, fmt.Errorf("read status %s: %w", svc.Label, err)
			}
			r.State, r.PID, r.Runs, r.LastExitCode = runtime.State, runtime.PID, runtime.Runs, runtime.LastExitCode
		}
		report.Services = append(report.Services, r)
	}
	collectStatusHealth(ctx, cfg, report.Services, runHealthStatus, now)
	return report, nil
}

func collectStatusHealth(ctx context.Context, cfg *config.Config, records []statusJSONService, check func(context.Context, *config.Service) healthDisplay, now func() time.Time) {
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range min(4, len(records)) {
		wg.Go(func() {
			for i := range jobs {
				r := &records[i]
				switch check(ctx, cfg.Services[r.Name]) {
				case healthNotConfigured:
					r.Health = "none"
				case healthOK:
					r.Health = "ok"
				default:
					r.Health = "fail"
				}
				r.CheckedAt = now().UTC().Format(time.RFC3339)
			}
		})
	}
	for i := range records {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
}
