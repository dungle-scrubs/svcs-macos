// Owns: fixtures for the apply run-failure decision (K4, fleet #38): prune
// removal failures and prune scan failures must fail the run (non-zero
// exit), not only per-service failures.
package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/dungle-scrubs/svcs-macos/internal/reconcile"
)

func TestRunFailure_CleanRun(t *testing.T) {
	res := &reconcile.Result{Services: map[string]*reconcile.ServiceResult{
		"ok": {Name: "ok", Status: reconcile.StatusUnchanged},
	}}
	if err := runFailure(res); err != nil {
		t.Errorf("runFailure = %v, want nil on a clean run", err)
	}
}

func TestRunFailure_ServiceFailures(t *testing.T) {
	res := &reconcile.Result{Services: map[string]*reconcile.ServiceResult{
		"bad": {Name: "bad", Status: reconcile.StatusFailed},
	}}
	err := runFailure(res)
	if err == nil || !strings.Contains(err.Error(), "failed") {
		t.Errorf("runFailure = %v, want a service-failure error", err)
	}
}

func TestRunFailure_PruneRemovalFailure(t *testing.T) {
	res := &reconcile.Result{
		Services: map[string]*reconcile.ServiceResult{
			"ok": {Name: "ok", Status: reconcile.StatusUnchanged},
		},
		Pruned: []reconcile.PruneResult{
			{ServiceName: "stuck", Action: reconcile.ActionPruned, Err: errors.New("bootout: boom")},
		},
	}
	err := runFailure(res)
	if err == nil {
		t.Fatal("runFailure = nil, want an error when a prune removal failed")
	}
	if !strings.Contains(err.Error(), "prune") {
		t.Errorf("runFailure = %v, want it to name the prune failure", err)
	}
}

func TestRunFailure_PruneScanError(t *testing.T) {
	res := &reconcile.Result{
		Services:     map[string]*reconcile.ServiceResult{},
		PruneScanErr: errors.New("scan /x: permission denied"),
	}
	err := runFailure(res)
	if err == nil {
		t.Fatal("runFailure = nil, want an error when the prune scan failed")
	}
	if !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("runFailure = %v, want it to carry the scan error detail", err)
	}
}
