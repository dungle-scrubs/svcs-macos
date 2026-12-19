// Owns: regression fixtures for prune-scan failure reporting (K2, fleet #38):
// filesystem failures in the prune scan must surface in the Result and fail
// the run instead of silently claiming a complete cleanup. A missing
// LaunchAgents dir stays benign. Does NOT own: real launchd interaction.
package reconcile

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// K2: an unreadable LaunchAgents dir is reported, not silently skipped.
func TestPrune_ScanFailureReported(t *testing.T) {
	fx, _ := newPruneFixture(t)
	if err := os.Chmod(fx.laDir, 0o000); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(fx.laDir, 0o755) })

	res, err := fx.apply.Run(context.Background(), mkConfig(fragService("alpha", "one", "/bin/sleep")), Options{})
	if err != nil {
		t.Fatalf("run must complete; the scan failure is recorded in the Result: %v", err)
	}
	if res.PruneScanErr == nil {
		t.Fatalf("PruneScanErr = nil, want the ReadDir failure reported (res=%+v)", res)
	}
	if !strings.Contains(res.PruneScanErr.Error(), fx.laDir) {
		t.Errorf("PruneScanErr = %v, want it to name the scanned dir", res.PruneScanErr)
	}
	if len(res.Pruned) != 0 {
		t.Errorf("prune records = %+v, want none from a failed scan", res.Pruned)
	}
}

// K2: a candidate plist that cannot be read or parsed is reported by name
// and never removed; the rest of the scan still runs.
func TestPrune_UnreadableOrUnparseableCandidatesReported(t *testing.T) {
	fx, sr := newPruneFixture(t)
	// An owned, prunable service plus two problem candidates.
	if _, err := fx.apply.Run(context.Background(), mkConfig(fragService("alpha", "one", "/bin/sleep")), Options{}); err != nil {
		t.Fatalf("first apply: %v", err)
	}
	junkPath := filepath.Join(fx.laDir, "com.example.junk.plist")
	if err := os.WriteFile(junkPath, []byte("not a plist at all"), 0o644); err != nil {
		t.Fatal(err)
	}
	lockedPath := filepath.Join(fx.laDir, "com.example.locked.plist")
	if err := os.WriteFile(lockedPath, []byte("any bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(lockedPath, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(lockedPath, 0o644) })

	res, err := fx.apply.Run(context.Background(), mkConfig(), Options{})
	if err != nil {
		t.Fatalf("run must complete; scan failures are recorded in the Result: %v", err)
	}
	if res.PruneScanErr == nil {
		t.Fatalf("PruneScanErr = nil, want read/parse failures reported (res=%+v)", res)
	}
	for _, name := range []string{"com.example.junk.plist", "com.example.locked.plist"} {
		if !strings.Contains(res.PruneScanErr.Error(), name) {
			t.Errorf("PruneScanErr = %v, want it to name %s", res.PruneScanErr, name)
		}
	}
	// Problem candidates are never removed.
	for _, p := range []string{junkPath, lockedPath} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s must remain on disk: %v", p, err)
		}
	}
	// The scannable, owned, gone service still prunes.
	if got := res.PrunedCount(); got != 1 || res.Pruned[0].ServiceName != "one" {
		t.Errorf("pruned = %+v, want one pruned despite the unreadable candidates", res.Pruned)
	}
	if got := sr.verbsFor("com.example.junk"); len(got) != 0 {
		t.Errorf("junk candidate verbs = %v, want none", got)
	}
}

// K2 boundary: a missing LaunchAgents dir is benign — nothing can be
// installed under a dir that does not exist.
func TestPrune_MissingLaunchAgentsDirBenign(t *testing.T) {
	fx, _ := newPruneFixture(t)
	if err := os.RemoveAll(fx.laDir); err != nil {
		t.Fatal(err)
	}
	res, err := fx.apply.Run(context.Background(), mkConfig(), Options{})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.PruneScanErr != nil {
		t.Errorf("PruneScanErr = %v, want nil for a missing dir", res.PruneScanErr)
	}
	if len(res.Pruned) != 0 {
		t.Errorf("prune records = %+v, want none", res.Pruned)
	}
}
