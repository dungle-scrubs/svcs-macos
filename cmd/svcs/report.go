// Owns: the machine-readable `apply --json` report
// shape that fleet and other automation consume.
// Does NOT own: producing the results (reconcile), fragment loading.
package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/dungle-scrubs/svcs-macos/internal/config"
	"github.com/dungle-scrubs/svcs-macos/internal/fragments"
	"github.com/dungle-scrubs/svcs-macos/internal/reconcile"
)

type jsonService struct {
	Status string `json:"status"`
	Reason string `json:"reason"`
	Error  string `json:"error,omitempty"`
}

type jsonPrune struct {
	Service  string `json:"service"`
	Label    string `json:"label"`
	Fragment string `json:"fragment,omitempty"`
	Action   string `json:"action"`
	Error    string `json:"error,omitempty"`
}

type jsonInvalidFragment struct {
	Fragment string `json:"fragment"`
	Path     string `json:"path"`
	Error    string `json:"error"`
}

type jsonDuplicate struct {
	Name      string   `json:"name"`
	Fragments []string `json:"fragments"`
}

type jsonConflict struct {
	Label     string   `json:"label"`
	Names     []string `json:"names"`
	Fragments []string `json:"fragments"`
}

type jsonSummary struct {
	Applied     int `json:"applied"`
	Unchanged   int `json:"unchanged"`
	Failed      int `json:"failed"`
	Skipped     int `json:"skipped"`
	Pruned      int `json:"pruned"`
	Preserved   int `json:"preserved"`
	PruneFailed int `json:"prune_failed"`
}

type jsonReport struct {
	DuplicateLabels   []jsonConflict         `json:"duplicate_labels,omitempty"`
	Services          map[string]jsonService `json:"services"`
	Pruned            []jsonPrune            `json:"pruned,omitempty"`
	Preserved         []jsonPrune            `json:"preserved,omitempty"`
	InvalidFragments  []jsonInvalidFragment  `json:"invalid_fragments,omitempty"`
	DuplicateServices []jsonDuplicate        `json:"duplicate_services,omitempty"`
	Warnings          []config.Warning       `json:"warnings,omitempty"`
	// PruneScanError is set when the prune pass could not examine the
	// LaunchAgents dir completely; the run is then incomplete and failed.
	PruneScanError string      `json:"prune_scan_error,omitempty"`
	Summary        jsonSummary `json:"summary"`
}

func printFragmentDiagnostics(cmd *cobra.Command, load *fragments.LoadResult) {
	if load == nil {
		return
	}
	for _, invalid := range load.Invalid {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning [invalid-fragment] %s (%s): %v\n", invalid.Fragment, invalid.Path, invalid.Err)
	}
	for _, conflict := range load.Conflicts {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning [duplicate-label] %s: services %v in fragments %v skipped\n", conflict.Label, conflict.Names, conflict.Fragments)
	}
	for _, duplicate := range load.Duplicates {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning [duplicate-service] %s: defined in fragments %v; skipped in all\n", duplicate.Name, duplicate.Fragments)
	}
}

func buildJSONReport(res *reconcile.Result, load *fragments.LoadResult) jsonReport {
	report := jsonReport{
		Services: make(map[string]jsonService, len(res.Services)),
		Summary: jsonSummary{
			Applied:     res.AppliedCount(),
			Unchanged:   res.UnchangedCount(),
			Failed:      res.FailedCount(),
			Skipped:     res.SkippedCount(),
			Pruned:      res.PrunedCount(),
			Preserved:   res.PreservedCount(),
			PruneFailed: res.PruneFailedCount(),
		},
	}
	if res.PruneScanErr != nil {
		report.PruneScanError = res.PruneScanErr.Error()
	}
	if load != nil {
		for _, f := range load.Invalid {
			report.InvalidFragments = append(report.InvalidFragments, jsonInvalidFragment{
				Fragment: f.Fragment, Path: f.Path, Error: f.Err.Error(),
			})
		}
		for _, d := range load.Duplicates {
			report.DuplicateServices = append(report.DuplicateServices, jsonDuplicate{Name: d.Name, Fragments: d.Fragments})
		}
		for _, conflict := range load.Conflicts {
			report.DuplicateLabels = append(report.DuplicateLabels, jsonConflict{conflict.Label, conflict.Names, conflict.Fragments})
		}
		report.Warnings = load.Warnings
	}
	for name, sr := range res.Services {
		js := jsonService{Status: sr.Status.String(), Reason: sr.Reason}
		if sr.Error != nil {
			js.Error = sr.Error.Error()
		}
		report.Services[name] = js
	}
	for _, p := range res.Pruned {
		jp := jsonPrune{Service: p.ServiceName, Label: p.Label, Fragment: p.Fragment, Action: string(p.Action)}
		if p.Err != nil {
			jp.Error = p.Err.Error()
		}
		if p.Action == reconcile.ActionPruned {
			report.Pruned = append(report.Pruned, jp)
		} else {
			report.Preserved = append(report.Preserved, jp)
		}
	}
	return report
}
