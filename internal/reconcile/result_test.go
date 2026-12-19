// Owns: regression fixtures for truthful prune aggregates (K4, fleet #38):
// counts must mean what they say — pruned counts successful removals only,
// failed removals are counted separately, preserved counts preserved
// actions only.
package reconcile

import (
	"errors"
	"testing"
)

func TestResult_PruneCountsTruthful(t *testing.T) {
	res := &Result{
		Services: map[string]*ServiceResult{
			"ok": {Name: "ok", Status: StatusApplied},
		},
		Pruned: []PruneResult{
			{ServiceName: "gone", Action: ActionPruned},                                    // removed OK
			{ServiceName: "stuck", Action: ActionPruned, Err: errors.New("bootout: boom")}, // removal failed
			{ServiceName: "dup", Action: ActionPreservedDuplicate},
			{ServiceName: "invalid", Action: ActionPreservedInvalidFragment},
		},
	}
	if got := res.PrunedCount(); got != 1 {
		t.Errorf("PrunedCount() = %d, want 1 (failed removals are not pruned)", got)
	}
	if got := res.PruneFailedCount(); got != 1 {
		t.Errorf("PruneFailedCount() = %d, want 1", got)
	}
	if got := res.PreservedCount(); got != 2 {
		t.Errorf("PreservedCount() = %d, want 2 (failed removals are not preserved)", got)
	}
	if got := res.FailedCount(); got != 0 {
		t.Errorf("FailedCount() = %d, want 0 (service failures only)", got)
	}
}

func TestResult_PruneFailedCountIncludesScanError(t *testing.T) {
	// A scan failure is one failed prune operation: the count must reflect
	// it so a single aggregate answers "did the prune pass fail?".
	res := &Result{PruneScanErr: errors.New("scan: permission denied")}
	if got := res.PruneFailedCount(); got != 1 {
		t.Errorf("PruneFailedCount() = %d, want 1 with a scan error", got)
	}
}

func TestNilResultCounts(t *testing.T) {
	var res *Result
	if res.PrunedCount() != 0 || res.PruneFailedCount() != 0 || res.PreservedCount() != 0 {
		t.Errorf("nil Result prune counts must be 0")
	}
}
