// Owns: fixtures for the machine-readable apply report (`apply --json`),
// including partial-failure exposure (fleet #38).
package main

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/dungle-scrubs/svcs-macos/internal/fragments"
	"github.com/dungle-scrubs/svcs-macos/internal/reconcile"
)

func TestBuildJSONReport_PartialFailureAndIssues(t *testing.T) {
	res := &reconcile.Result{
		Services: map[string]*reconcile.ServiceResult{
			"good": {Name: "good", Status: reconcile.StatusUnchanged, Reason: "matched + loaded"},
			"bad":  {Name: "bad", Status: reconcile.StatusFailed, Reason: "bootstrap failed", Error: errors.New("launchctl bootstrap: exit code 5")},
			"gone": {Name: "gone", Status: reconcile.StatusApplied, Reason: "applied"},
		},
		Pruned: []reconcile.PruneResult{
			{ServiceName: "left", Label: "com.svcs.left", Fragment: "personal", Action: reconcile.ActionPruned},
			{ServiceName: "kept", Label: "com.svcs.kept", Fragment: "broken", Action: reconcile.ActionPreservedInvalidFragment},
		},
	}
	load := &fragments.LoadResult{
		Invalid: []fragments.InvalidFragment{
			{Fragment: "broken", Path: "/tmp/broken.yml", Err: errors.New("config validation failed")},
		},
		Duplicates: []fragments.DuplicateService{
			{Name: "shared", Fragments: []string{"a", "b"}},
		},
	}

	raw, err := json.Marshal(buildJSONReport(res, load))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("report is not valid JSON: %v\n%s", err, raw)
	}

	// Partial failure exposed per service.
	svc := doc["services"].(map[string]any)["bad"].(map[string]any)
	if svc["status"] != "failed" || svc["error"] == "" {
		t.Errorf("bad service entry = %v, want status=failed with error string", svc)
	}

	// Pruned vs preserved separated.
	pruned := doc["pruned"].([]any)
	if len(pruned) != 1 || pruned[0].(map[string]any)["service"] != "left" {
		t.Errorf("pruned = %v, want [left]", pruned)
	}
	preserved := doc["preserved"].([]any)
	if len(preserved) != 1 || preserved[0].(map[string]any)["action"] != "preserved-fragment-invalid" {
		t.Errorf("preserved = %v, want kept/preserved-fragment-invalid", preserved)
	}

	// Fragment issues surfaced.
	if inv := doc["invalid_fragments"].([]any); len(inv) != 1 || inv[0].(map[string]any)["fragment"] != "broken" {
		t.Errorf("invalid_fragments = %v", inv)
	}
	if dup := doc["duplicate_services"].([]any); len(dup) != 1 || dup[0].(map[string]any)["name"] != "shared" {
		t.Errorf("duplicate_services = %v", dup)
	}

	// Summary counts.
	summary := doc["summary"].(map[string]any)
	if summary["applied"] != float64(1) || summary["unchanged"] != float64(1) || summary["failed"] != float64(1) {
		t.Errorf("summary = %v", summary)
	}
	if summary["pruned"] != float64(1) || summary["preserved"] != float64(1) {
		t.Errorf("summary prune counts = %v", summary)
	}
}

func TestBuildJSONReport_CleanRunOmitsEmptySections(t *testing.T) {
	res := &reconcile.Result{Services: map[string]*reconcile.ServiceResult{
		"ok": {Name: "ok", Status: reconcile.StatusUnchanged, Reason: "matched + loaded"},
	}}
	raw, err := json.Marshal(buildJSONReport(res, nil))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for _, absent := range []string{"pruned", "preserved", "invalid_fragments", "duplicate_services", "warnings"} {
		if _, present := doc[absent]; present {
			t.Errorf("clean run must omit %q: %s", absent, raw)
		}
	}
}
