// Owns: uncertain-removal regressions through Apply.Run; does NOT own real launchd interaction.
package reconcile

import (
	"bytes"
	"context"
	"os"
	"reflect"
	"testing"
)

func TestPrune_InvalidMoveDefersAbsentServiceAndAppliesValidService(t *testing.T) {
	fx, runner := newPruneFixture(t)
	alpha := fragService("personal", "alpha", "/bin/sleep")
	beta := fragService("personal", "beta", "/bin/sleep")
	if res, err := fx.apply.Run(context.Background(), mkConfig(alpha, beta), Options{}); err != nil || res.AppliedCount() != 2 {
		t.Fatalf("initial apply: result=%+v error=%v", res, err)
	}
	before, err := os.ReadFile(fx.plistPath(alpha))
	if err != nil {
		t.Fatal(err)
	}

	gamma := fragService("personal", "gamma", "/bin/sleep")
	runner.calls = nil
	res, err := fx.apply.Run(context.Background(), mkConfig(beta, gamma), Options{InvalidFragments: []string{"fleet"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.PruneScanErr != nil || res.AppliedCount() != 1 || res.UnchangedCount() != 1 || res.FailedCount() != 0 || res.PrunedCount() != 0 || res.PreservedCount() != 1 || res.PruneFailedCount() != 0 {
		t.Errorf("counts: applied=%d unchanged=%d failed=%d pruned=%d preserved=%d prune_failed=%d scan=%v", res.AppliedCount(), res.UnchangedCount(), res.FailedCount(), res.PrunedCount(), res.PreservedCount(), res.PruneFailedCount(), res.PruneScanErr)
	}
	if len(res.Pruned) != 1 {
		t.Fatalf("prune records = %+v, want one preserved install", res.Pruned)
	}
	pr := res.Pruned[0]
	if pr.ServiceName != "alpha" || pr.Label != "com.svcs.alpha" || pr.Fragment != "personal" || pr.Action != ActionPreservedInvalidFragment || pr.Err != nil {
		t.Errorf("prune record = %+v, want alpha/com.svcs.alpha/personal preserved while fleet is invalid", pr)
	}
	if got, err := os.ReadFile(fx.plistPath(alpha)); err != nil || !bytes.Equal(got, before) {
		t.Errorf("uncertain absent service's plist changed or removed: %v", err)
	}
	if !runner.loaded[alpha.Label] {
		t.Error("uncertain absent service was unloaded")
	}
	if got := runner.verbsFor(alpha.Label); len(got) != 0 {
		t.Errorf("uncertain absent service's launchctl calls = %v, want none", got)
	}
	if got := res.Services["gamma"]; got.Status != StatusApplied || got.Error != nil || !runner.loaded[gamma.Label] {
		t.Errorf("valid new service not applied: result=%+v loaded=%v", got, runner.loaded)
	}
	if got := readTuple(t, fx.plistPath(gamma)); got.ServiceName != "gamma" || got.Fragment != "personal" {
		t.Errorf("new service markers = %+v, want gamma from personal", got)
	}
	if got := runner.verbsFor(gamma.Label); !reflect.DeepEqual(got, []string{"bootstrap", "print"}) {
		t.Errorf("valid new service's launchctl calls = %v, want [bootstrap print]", got)
	}
	if got := runner.verbsFor(beta.Label); !reflect.DeepEqual(got, []string{"print"}) {
		t.Errorf("valid unchanged service's launchctl calls = %v, want [print]", got)
	}
}

func TestPrune_InvalidMoveRepairedFragmentReattributesService(t *testing.T) {
	fx, runner := newPruneFixture(t)
	alpha := fragService("personal", "alpha", "/bin/sleep")
	beta := fragService("personal", "beta", "/bin/sleep")
	if res, err := fx.apply.Run(context.Background(), mkConfig(alpha, beta), Options{}); err != nil || res.AppliedCount() != 2 {
		t.Fatalf("initial apply: result=%+v error=%v", res, err)
	}
	before, err := os.ReadFile(fx.plistPath(alpha))
	if err != nil {
		t.Fatal(err)
	}
	res, err := fx.apply.Run(context.Background(), mkConfig(beta), Options{InvalidFragments: []string{"fleet"}})
	if err != nil || res.PrunedCount() != 0 || res.PreservedCount() != 1 {
		t.Fatalf("uncertain move: result=%+v error=%v", res, err)
	}
	if got, err := os.ReadFile(fx.plistPath(alpha)); err != nil || !bytes.Equal(got, before) || !runner.loaded[alpha.Label] {
		t.Fatalf("install did not survive uncertain move: error=%v loaded=%v", err, runner.loaded)
	}

	moved := fragService("fleet", "alpha", "/bin/sleep")
	runner.calls = nil
	res, err = fx.apply.Run(context.Background(), mkConfig(moved, beta), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.PruneScanErr != nil || res.AppliedCount() != 1 || res.UnchangedCount() != 1 || res.FailedCount() != 0 || len(res.Pruned) != 0 || !runner.loaded[moved.Label] {
		t.Errorf("repaired move: result=%+v loaded=%v", res, runner.loaded)
	}
	if got := res.Services["alpha"]; got.Status != StatusApplied || got.Error != nil {
		t.Errorf("moved service result = %+v, want applied without error", got)
	}
	if got := readTuple(t, fx.plistPath(moved)); got.Fragment != "fleet" || got.ServiceName != "alpha" || !got.IsOwned(fx.apply.InstallID) {
		t.Errorf("repaired move markers = %+v, want owned alpha from fleet", got)
	}
	if got := runner.verbsFor(moved.Label); !reflect.DeepEqual(got, []string{"print"}) {
		t.Errorf("repaired move launchctl calls = %v, want only the loaded-state check", got)
	}

	runner.calls = nil
	res, err = fx.apply.Run(context.Background(), mkConfig(moved, beta), Options{})
	if err != nil || res.UnchangedCount() != 2 || res.AppliedCount() != 0 || len(res.Pruned) != 0 || res.PruneScanErr != nil {
		t.Fatalf("repaired move re-apply: result=%+v error=%v", res, err)
	}
	if got := runner.verbsFor(moved.Label); !reflect.DeepEqual(got, []string{"print"}) {
		t.Errorf("repaired move re-apply calls = %v, want [print]", got)
	}
}

func TestPrune_InvalidMoveConfirmedDeletionPrunesAfterValidation(t *testing.T) {
	fx, runner := newPruneFixture(t)
	alpha := fragService("personal", "alpha", "/bin/sleep")
	beta := fragService("personal", "beta", "/bin/sleep")
	if res, err := fx.apply.Run(context.Background(), mkConfig(alpha, beta), Options{}); err != nil || res.AppliedCount() != 2 {
		t.Fatalf("initial apply: result=%+v error=%v", res, err)
	}
	before, err := os.ReadFile(fx.plistPath(beta))
	if err != nil {
		t.Fatal(err)
	}
	res, err := fx.apply.Run(context.Background(), mkConfig(beta), Options{InvalidFragments: []string{"fleet"}})
	if err != nil || res.PrunedCount() != 0 || res.PreservedCount() != 1 || !runner.loaded[alpha.Label] {
		t.Fatalf("uncertain deletion: result=%+v error=%v loaded=%v", res, err, runner.loaded)
	}
	if _, err := os.Stat(fx.plistPath(alpha)); err != nil {
		t.Fatalf("uncertain deletion removed plist: %v", err)
	}

	runner.calls = nil
	res, err = fx.apply.Run(context.Background(), mkConfig(beta), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.PruneScanErr != nil || res.UnchangedCount() != 1 || res.AppliedCount() != 0 || res.FailedCount() != 0 || res.PrunedCount() != 1 || res.PreservedCount() != 0 || res.PruneFailedCount() != 0 {
		t.Errorf("confirmed deletion: result=%+v", res)
	}
	if len(res.Pruned) != 1 {
		t.Fatalf("prune records = %+v, want one confirmed deletion", res.Pruned)
	}
	pr := res.Pruned[0]
	if pr.ServiceName != "alpha" || pr.Label != "com.svcs.alpha" || pr.Fragment != "personal" || pr.Action != ActionPruned || pr.Err != nil {
		t.Errorf("confirmed deletion record = %+v, want alpha pruned without error", pr)
	}
	if _, err := os.Stat(fx.plistPath(alpha)); !os.IsNotExist(err) || runner.loaded[alpha.Label] {
		t.Errorf("confirmed deletion left install: error=%v loaded=%v", err, runner.loaded)
	}
	if got := runner.verbsFor(alpha.Label); !reflect.DeepEqual(got, []string{"bootout"}) {
		t.Errorf("confirmed deletion calls = %v, want [bootout]", got)
	}
	if got, err := os.ReadFile(fx.plistPath(beta)); err != nil || !bytes.Equal(got, before) || !runner.loaded[beta.Label] {
		t.Errorf("valid survivor changed: error=%v loaded=%v", err, runner.loaded)
	}
	if got := runner.verbsFor(beta.Label); !reflect.DeepEqual(got, []string{"print"}) {
		t.Errorf("valid survivor calls = %v, want [print]", got)
	}

	runner.calls = nil
	res, err = fx.apply.Run(context.Background(), mkConfig(beta), Options{})
	if err != nil || res.UnchangedCount() != 1 || len(res.Pruned) != 0 || res.PruneScanErr != nil {
		t.Fatalf("confirmed deletion re-apply: result=%+v error=%v", res, err)
	}
	if got := runner.verbsFor(alpha.Label); len(got) != 0 {
		t.Errorf("confirmed deletion repeated launchctl removal: %v", got)
	}
}

func TestPrune_InvalidMoveConfirmedReplacementStillCleansOldLabel(t *testing.T) {
	for _, status := range []Status{StatusApplied, StatusUnchanged} {
		t.Run(status.String(), func(t *testing.T) {
			fx, runner := newPruneFixture(t)
			old := labeledService("personal", "web", "com.example.web-old", "/bin/sleep")
			absent := fragService("personal", "absent", "/bin/sleep")
			if res, err := fx.apply.Run(context.Background(), mkConfig(old, absent), Options{}); err != nil || res.AppliedCount() != 2 {
				t.Fatalf("initial apply: result=%+v error=%v", res, err)
			}
			before, err := os.ReadFile(fx.plistPath(absent))
			if err != nil {
				t.Fatal(err)
			}
			replacement := labeledService("personal", "web", "com.example.web-new", "/bin/sleep")
			if status == StatusUnchanged {
				res, err := fx.apply.Run(context.Background(), mkConfig(replacement), Options{OnlyService: "web"})
				if err != nil || res.AppliedCount() != 1 || len(res.Pruned) != 0 || !runner.loaded[old.Label] {
					t.Fatalf("prepare current replacement through scoped apply: result=%+v error=%v loaded=%v", res, err, runner.loaded)
				}
			}

			runner.calls = nil
			res, err := fx.apply.Run(context.Background(), mkConfig(replacement), Options{InvalidFragments: []string{"fleet"}})
			if err != nil {
				t.Fatal(err)
			}
			if res.PruneScanErr != nil || res.FailedCount() != 0 || res.PrunedCount() != 1 || res.PreservedCount() != 1 || res.PruneFailedCount() != 0 {
				t.Errorf("confirmed replacement with unrelated invalid fragment: result=%+v", res)
			}
			if got := res.Services["web"]; got.Status != status || got.Error != nil || !runner.loaded[replacement.Label] {
				t.Errorf("replacement result = %+v, want %s without error and loaded", got, status)
			}
			if len(res.Pruned) != 2 {
				t.Fatalf("prune records = %+v, want absent preserved and obsolete web pruned", res.Pruned)
			}
			if pr := res.Pruned[0]; pr.ServiceName != "absent" || pr.Action != ActionPreservedInvalidFragment || pr.Err != nil {
				t.Errorf("uncertain absent install = %+v, want preserved", pr)
			}
			if pr := res.Pruned[1]; pr.ServiceName != "web" || pr.Label != old.Label || pr.Action != ActionPruned || pr.Err != nil {
				t.Errorf("confirmed obsolete label = %+v, want pruned", pr)
			}
			if _, err := os.Stat(fx.plistPath(old)); !os.IsNotExist(err) || runner.loaded[old.Label] {
				t.Errorf("confirmed obsolete label remains: error=%v loaded=%v", err, runner.loaded)
			}
			if got := runner.verbsFor(old.Label); !reflect.DeepEqual(got, []string{"bootout"}) {
				t.Errorf("obsolete label calls = %v, want [bootout]", got)
			}
			if got, err := os.ReadFile(fx.plistPath(absent)); err != nil || !bytes.Equal(got, before) || !runner.loaded[absent.Label] {
				t.Errorf("uncertain absent install changed: error=%v loaded=%v", err, runner.loaded)
			}
			if got := runner.verbsFor(absent.Label); len(got) != 0 {
				t.Errorf("uncertain absent install calls = %v, want none", got)
			}
			if got := readTuple(t, fx.plistPath(replacement)); got.ServiceName != "web" || got.Fragment != "personal" || !got.IsOwned(fx.apply.InstallID) {
				t.Errorf("replacement markers = %+v, want owned web from personal", got)
			}
		})
	}
}
