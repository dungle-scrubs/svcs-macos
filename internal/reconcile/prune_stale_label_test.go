// Owns: regression fixtures for obsolete owned-label pruning (K1, fleet #38):
// a service whose label changes must not leave its old owned install behind,
// while invalid-fragment and duplicate-name protections still hold.
// Does NOT own: real launchd interaction.
package reconcile

import (
	"context"
	"os"
	"testing"

	"github.com/dungle-scrubs/svcs-macos/internal/config"
)

func labeledService(fragment, name, label, command string) *config.Service {
	svc := fragService(fragment, name, command)
	svc.Label = label
	return svc
}

// K1: changing a service's label prunes the obsolete owned install instead
// of leaving it as a loaded duplicate.
func TestPrune_LabelChangeRemovesObsoleteInstall(t *testing.T) {
	fx, sr := newPruneFixture(t)
	oldSvc := labeledService("alpha", "web", "com.example.web-old", "/bin/sleep")
	if _, err := fx.apply.Run(context.Background(), mkConfig(oldSvc), Options{}); err != nil {
		t.Fatalf("first apply: %v", err)
	}
	if _, err := os.Stat(fx.laDir + "/com.example.web-old.plist"); err != nil {
		t.Fatalf("old-label plist missing after first apply: %v", err)
	}

	// Same service name, new label.
	newSvc := labeledService("alpha", "web", "com.example.web-new", "/bin/sleep")
	sr.calls = nil
	res, err := fx.apply.Run(context.Background(), mkConfig(newSvc), Options{})
	if err != nil {
		t.Fatalf("second apply: %v", err)
	}

	if got := res.PrunedCount(); got != 1 {
		t.Fatalf("pruned count = %d, want 1 (obsolete owned label must prune): %+v", got, res.Pruned)
	}
	pr := res.Pruned[0]
	if pr.ServiceName != "web" || pr.Label != "com.example.web-old" {
		t.Errorf("prune record = %+v, want web/com.example.web-old", pr)
	}
	if pr.Action != ActionPruned || pr.Err != nil {
		t.Errorf("prune record = %+v, want ActionPruned without error", pr)
	}
	if _, err := os.Stat(fx.laDir + "/com.example.web-old.plist"); !os.IsNotExist(err) {
		t.Errorf("obsolete owned plist still on disk")
	}
	if sr.loaded["com.example.web-old"] {
		t.Errorf("obsolete label still loaded after prune")
	}
	if got := sr.verbsFor("com.example.web-old"); len(got) != 1 || got[0] != "bootout" {
		t.Errorf("old label verbs = %v, want exactly [bootout]", got)
	}
	if got := sr.verbsFor("com.example.web-new"); len(got) == 0 {
		t.Errorf("new label verbs = %v, want its apply calls", got)
	}
	if _, err := os.Stat(fx.laDir + "/com.example.web-new.plist"); err != nil {
		t.Fatalf("new-label plist missing: %v", err)
	}
}

// K1 protection: a stale-label install whose defining fragment is now
// invalid is preserved (the invalid-fragment protection is keyed on the
// installed plist's fragment marker, not on the service's new definition).
func TestPrune_StaleLabelWithInvalidFragmentPreserved(t *testing.T) {
	fx, _ := newPruneFixture(t)
	oldSvc := labeledService("alpha", "web", "com.example.web-old", "/bin/sleep")
	if _, err := fx.apply.Run(context.Background(), mkConfig(oldSvc), Options{}); err != nil {
		t.Fatalf("first apply: %v", err)
	}

	newSvc := labeledService("alpha", "web", "com.example.web-new", "/bin/sleep")
	res, err := fx.apply.Run(context.Background(), mkConfig(newSvc), Options{InvalidFragments: []string{"alpha"}})
	if err != nil {
		t.Fatalf("second apply: %v", err)
	}
	if len(res.Pruned) != 1 || res.Pruned[0].Action != ActionPreservedInvalidFragment {
		t.Fatalf("prune records = %+v, want stale label preserved-fragment-invalid", res.Pruned)
	}
	if _, err := os.Stat(fx.laDir + "/com.example.web-old.plist"); err != nil {
		t.Fatalf("stale-label plist must remain while its fragment is invalid: %v", err)
	}
}

// K1 protection: a stale-label install for a duplicate-named service is
// preserved.
func TestPrune_StaleLabelDuplicateNamePreserved(t *testing.T) {
	fx, _ := newPruneFixture(t)
	oldSvc := labeledService("alpha", "web", "com.example.web-old", "/bin/sleep")
	if _, err := fx.apply.Run(context.Background(), mkConfig(oldSvc), Options{}); err != nil {
		t.Fatalf("first apply: %v", err)
	}

	newSvc := labeledService("beta", "web", "com.example.web-new", "/bin/sleep")
	res, err := fx.apply.Run(context.Background(), mkConfig(newSvc), Options{DuplicateNames: []string{"web"}})
	if err != nil {
		t.Fatalf("second apply: %v", err)
	}
	if len(res.Pruned) != 1 || res.Pruned[0].Action != ActionPreservedDuplicate {
		t.Fatalf("prune records = %+v, want stale label preserved-duplicate-name", res.Pruned)
	}
	if _, err := os.Stat(fx.laDir + "/com.example.web-old.plist"); err != nil {
		t.Fatalf("stale-label plist must remain for a duplicate-named service: %v", err)
	}
}
