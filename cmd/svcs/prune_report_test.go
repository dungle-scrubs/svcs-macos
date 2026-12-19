// Owns: JSON-report fixtures for prune failures (K4, fleet #38): truthful
// prune/preserved/prune_failed summary counts and a top-level prune scan
// error, so automation cannot read pruned=1/success after a failed removal.
package main

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/dungle-scrubs/svcs-macos/internal/reconcile"
)

func TestBuildJSONReport_PruneFailureCounts(t *testing.T) {
	res := &reconcile.Result{
		Services: map[string]*reconcile.ServiceResult{
			"ok": {Name: "ok", Status: reconcile.StatusUnchanged, Reason: "matched + loaded"},
		},
		Pruned: []reconcile.PruneResult{
			{ServiceName: "gone", Label: "com.svcs.gone", Fragment: "alpha", Action: reconcile.ActionPruned, Reason: `left fragment "alpha", in no other fragment`},
			{ServiceName: "stuck", Label: "com.svcs.stuck", Fragment: "alpha", Action: reconcile.ActionPruned, Err: errors.New("bootout: launchctl bootout com.svcs.stuck: exit code 9")},
			{ServiceName: "kept", Label: "com.svcs.kept", Fragment: "broken", Action: reconcile.ActionPreservedInvalidFragment},
		},
	}

	raw, err := json.Marshal(buildJSONReport(res, nil))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("report is not valid JSON: %v\n%s", err, raw)
	}

	summary := doc["summary"].(map[string]any)
	if summary["pruned"] != float64(1) {
		t.Errorf("summary.pruned = %v, want 1 (only the successful removal)", summary["pruned"])
	}
	if summary["prune_failed"] != float64(1) {
		t.Errorf("summary.prune_failed = %v, want 1 (the failed removal)", summary["prune_failed"])
	}
	if summary["preserved"] != float64(1) {
		t.Errorf("summary.preserved = %v, want 1 (failed removals are not preserved)", summary["preserved"])
	}
	if summary["failed"] != float64(0) {
		t.Errorf("summary.failed = %v, want 0 (no service failed)", summary["failed"])
	}

	pruned := doc["pruned"].([]any)
	if len(pruned) != 2 {
		t.Fatalf("pruned array = %v, want both removal attempts (success + failure)", pruned)
	}
	var stuck map[string]any
	for _, e := range pruned {
		m := e.(map[string]any)
		if m["service"] == "stuck" {
			stuck = m
		}
	}
	if stuck == nil || stuck["error"] == nil || stuck["error"].(string) == "" {
		t.Errorf("failed removal entry = %v, want error string set", stuck)
	}
}

func TestBuildJSONReport_PruneScanError(t *testing.T) {
	res := &reconcile.Result{
		Services:     map[string]*reconcile.ServiceResult{},
		PruneScanErr: errors.New("read /x/com.example.junk.plist: permission denied"),
	}
	raw, err := json.Marshal(buildJSONReport(res, nil))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	scanErr, present := doc["prune_scan_error"]
	if !present || scanErr.(string) == "" {
		t.Errorf("prune_scan_error = %v (present=%v), want the scan failure string", scanErr, present)
	}
	summary := doc["summary"].(map[string]any)
	if summary["prune_failed"] != float64(1) {
		t.Errorf("summary.prune_failed = %v, want 1 with a scan error", summary["prune_failed"])
	}
}

func TestBuildJSONReport_CleanRunHasNoPruneScanError(t *testing.T) {
	res := &reconcile.Result{Services: map[string]*reconcile.ServiceResult{
		"ok": {Name: "ok", Status: reconcile.StatusUnchanged},
	}}
	raw, err := json.Marshal(buildJSONReport(res, nil))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "" && containsKey(raw, "prune_scan_error") {
		t.Errorf("clean run must omit prune_scan_error: %s", raw)
	}
}

func containsKey(raw []byte, key string) bool {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return false
	}
	_, ok := doc[key]
	return ok
}
