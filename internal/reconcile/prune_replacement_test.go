// Owns: replacement-outcome pruning regressions; does NOT own real launchd interaction.
package reconcile

import (
	"context"
	"errors"
	"os"
	"reflect"
	"testing"

	"github.com/dungle-scrubs/svcs-macos/internal/config"
)

func TestPrune_ReplacementFailurePreservesOldInstallAndPrunesUnrelated(t *testing.T) {
	fx, runner := newPruneFixture(t)
	oldWeb := labeledService("alpha", "web", "com.example.web-old", "/bin/sleep")
	oldAPI := labeledService("alpha", "api", "com.example.api-old", "/bin/sleep")
	gone := fragService("alpha", "gone", "/bin/sleep")
	if res, err := fx.apply.Run(context.Background(), mkConfig(oldWeb, oldAPI, gone), Options{}); err != nil || res.AppliedCount() != 3 {
		t.Fatalf("initial apply: result=%+v error=%v", res, err)
	}
	oldBytes, err := os.ReadFile(fx.plistPath(oldWeb))
	if err != nil {
		t.Fatal(err)
	}

	newWeb := labeledService("alpha", "web", "com.example.web-new", "/bin/sleep")
	newAPI := labeledService("alpha", "api", "com.example.api-new", "/bin/sleep")
	runner.calls = nil
	fx.runner.bootstrap = func(path string) (int, string) {
		if path == fx.plistPath(newWeb) {
			runner.calls = append(runner.calls, "bootstrap:"+newWeb.Label)
			return 78, "injected replacement bootstrap failure"
		}
		return runner.bootstrap(path)
	}
	res, err := fx.apply.Run(context.Background(), mkConfig(newWeb, newAPI), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Services["web"]; got.Status != StatusFailed || got.Error == nil || got.Reason != "bootstrap failed" {
		t.Errorf("web result = %+v, want bootstrap failure", got)
	}
	if got := res.Services["api"].Status; got != StatusApplied {
		t.Errorf("api status = %v, want applied", got)
	}
	if got, err := os.ReadFile(fx.plistPath(oldWeb)); err != nil || string(got) != string(oldBytes) {
		t.Errorf("old web plist changed or removed after failed replacement: %v", err)
	}
	if !runner.loaded[oldWeb.Label] || runner.loaded[newWeb.Label] {
		t.Errorf("loaded web labels = %v, want only old web loaded", runner.loaded)
	}
	if got := runner.verbsFor(oldWeb.Label); len(got) != 0 {
		t.Errorf("old web launchctl calls = %v, want none", got)
	}
	for _, svc := range []*config.Service{oldAPI, gone} {
		if _, err := os.Stat(fx.plistPath(svc)); !os.IsNotExist(err) {
			t.Errorf("unrelated obsolete install %s not removed: %v", svc.Label, err)
		}
		if runner.loaded[svc.Label] {
			t.Errorf("unrelated obsolete install %s still loaded", svc.Label)
		}
		if got := runner.verbsFor(svc.Label); !reflect.DeepEqual(got, []string{"bootout"}) {
			t.Errorf("%s verbs = %v, want [bootout]", svc.Label, got)
		}
	}
	if !runner.loaded[newAPI.Label] {
		t.Error("successful API replacement not loaded")
	}
	if res.AppliedCount() != 1 || res.FailedCount() != 1 || res.SkippedCount() != 0 || res.PrunedCount() != 2 || res.PreservedCount() != 1 || res.PruneFailedCount() != 0 {
		t.Errorf("counts: applied=%d failed=%d skipped=%d pruned=%d preserved=%d prune_failed=%d", res.AppliedCount(), res.FailedCount(), res.SkippedCount(), res.PrunedCount(), res.PreservedCount(), res.PruneFailedCount())
	}
	if len(res.Pruned) != 3 {
		t.Fatalf("prune records = %+v, want three classified installs", res.Pruned)
	}
	pr := res.Pruned[2]
	if pr.ServiceName != "web" || pr.Label != oldWeb.Label || pr.Action != "preserved-replacement-unconfirmed" || pr.Err != nil {
		t.Errorf("old web prune result = %+v, want replacement preservation", pr)
	}
}

func TestPrune_ReplacementSkippedPreservesOldInstall(t *testing.T) {
	fx, runner := newPruneFixture(t)
	old := labeledService("alpha", "web", "com.example.web-old", "/bin/sleep")
	gone := fragService("beta", "gone", "/bin/sleep")
	if res, err := fx.apply.Run(context.Background(), mkConfig(old, gone), Options{}); err != nil || res.AppliedCount() != 2 {
		t.Fatalf("initial apply: result=%+v error=%v", res, err)
	}
	newSvc := labeledService("alpha", "web", "com.example.web-new", "/bin/sleep")
	newSvc.HasSecrets = true
	runner.calls = nil
	res, err := fx.apply.Run(context.Background(), mkConfig(newSvc), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Services["web"].Status != StatusSkipped || res.SkippedCount() != 1 || res.FailedCount() != 0 || res.PrunedCount() != 1 || res.PreservedCount() != 1 || res.PruneFailedCount() != 0 {
		t.Fatalf("result = %+v, want skipped replacement and unrelated prune", res)
	}
	if _, err := os.Stat(fx.plistPath(old)); err != nil || !runner.loaded[old.Label] {
		t.Errorf("old install not preserved: error=%v loaded=%v", err, runner.loaded)
	}
	if _, err := os.Stat(fx.plistPath(newSvc)); !os.IsNotExist(err) {
		t.Errorf("skipped replacement wrote a plist: %v", err)
	}
	if got := runner.verbsFor(old.Label); len(got) != 0 {
		t.Errorf("old label calls = %v, want none", got)
	}
	if _, err := os.Stat(fx.plistPath(gone)); !os.IsNotExist(err) || runner.loaded[gone.Label] {
		t.Errorf("unrelated removed service remains: error=%v loaded=%v", err, runner.loaded)
	}
	if len(res.Pruned) != 2 || res.Pruned[1].Action != ActionPreservedReplacement {
		t.Errorf("prune records = %+v, want skipped replacement preserved", res.Pruned)
	}
}

func TestPrune_ReplacementUnchangedAllowsOldLabelCleanup(t *testing.T) {
	fx, runner := newPruneFixture(t)
	newSvc := labeledService("alpha", "web", "com.example.web-new", "/bin/sleep")
	if res, err := fx.apply.Run(context.Background(), mkConfig(newSvc), Options{}); err != nil || res.AppliedCount() != 1 {
		t.Fatalf("initial apply: result=%+v error=%v", res, err)
	}
	old := labeledService("alpha", "web", "com.example.web-old", "/bin/sleep")
	fx.writeRendered(old)
	runner.loaded[old.Label] = true
	runner.calls = nil
	res, err := fx.apply.Run(context.Background(), mkConfig(newSvc), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.UnchangedCount() != 1 || res.PrunedCount() != 1 || res.PreservedCount() != 0 || res.PruneFailedCount() != 0 {
		t.Errorf("result = %+v, want unchanged replacement and successful obsolete-label prune", res)
	}
	if got := runner.verbsFor(newSvc.Label); !reflect.DeepEqual(got, []string{"print"}) {
		t.Errorf("new label calls = %v, want only [print]", got)
	}
	if got := runner.verbsFor(old.Label); !reflect.DeepEqual(got, []string{"bootout"}) {
		t.Errorf("old label calls = %v, want [bootout]", got)
	}
	if _, err := os.Stat(fx.plistPath(old)); !os.IsNotExist(err) || runner.loaded[old.Label] || !runner.loaded[newSvc.Label] {
		t.Errorf("label states: error=%v loaded=%v", err, runner.loaded)
	}
}

func TestPrune_ReplacementRetainsProtections(t *testing.T) {
	cases := []struct {
		name     string
		fragment string
		opts     Options
		action   PruneAction
	}{
		{name: "invalid fragment", fragment: "alpha", opts: Options{InvalidFragments: []string{"alpha"}}, action: ActionPreservedInvalidFragment},
		{name: "duplicate name", fragment: "alpha", opts: Options{DuplicateNames: []string{"web"}}, action: ActionPreservedDuplicate},
		{name: "unattributed", action: ActionPreservedUnattributed},
	}
	for _, status := range []Status{StatusApplied, StatusFailed} {
		for _, tc := range cases {
			t.Run(status.String()+"/"+tc.name, func(t *testing.T) {
				fx, runner := newPruneFixture(t)
				old := labeledService(tc.fragment, "web", "com.example.web-old", "/bin/sleep")
				fx.writeRendered(old)
				runner.loaded[old.Label] = true
				before, err := os.ReadFile(fx.plistPath(old))
				if err != nil {
					t.Fatal(err)
				}
				for _, label := range []string{"com.example.web-foreign", "com.example.web-unmanaged"} {
					if err := writeRawPlist(fx.laDir, label+".plist", map[string]any{
						"Label": label, "com.svcs.managed": label == "com.example.web-foreign",
						"com.svcs.installID":   "99999999-8888-4333-8444-555555555555",
						"com.svcs.serviceName": "web", "com.svcs.fragment": "alpha",
					}); err != nil {
						t.Fatal(err)
					}
					runner.loaded[label] = true
				}
				newSvc := labeledService("beta", "web", "com.example.web-new", "/bin/sleep")
				prunes, err := fx.apply.pruneMissing(context.Background(), mkConfig(newSvc), tc.opts, map[string]*ServiceResult{"web": {Status: status}})
				if err != nil {
					t.Fatal(err)
				}
				if len(prunes) != 1 || prunes[0].Label != old.Label || prunes[0].Action != tc.action || prunes[0].Err != nil {
					t.Errorf("records = %+v, want original protection action %s", prunes, tc.action)
				}
				if data, err := os.ReadFile(fx.plistPath(old)); err != nil || string(data) != string(before) || !runner.loaded[old.Label] {
					t.Errorf("protected old install changed: error=%v loaded=%v", err, runner.loaded)
				}
				for _, label := range []string{old.Label, "com.example.web-foreign", "com.example.web-unmanaged"} {
					if _, err := os.Stat(fx.laDir + "/" + label + ".plist"); err != nil || !runner.loaded[label] {
						t.Errorf("protected install %s changed: error=%v loaded=%v", label, err, runner.loaded)
					}
					if got := runner.verbsFor(label); len(got) != 0 {
						t.Errorf("protected label %s calls = %v, want none", label, got)
					}
				}
			})
		}
	}
}

func TestPrune_ReplacementRequiresConfirmedOutcome(t *testing.T) {
	failure := errors.New("injected failure")
	cases := []struct {
		name    string
		results map[string]*ServiceResult
		prune   bool
	}{
		{name: "nil results"},
		{name: "missing result", results: map[string]*ServiceResult{"other": {Status: StatusApplied}}},
		{name: "nil result", results: map[string]*ServiceResult{"web": nil}},
		{name: "failed", results: map[string]*ServiceResult{"web": {Status: StatusFailed, Error: failure}}},
		{name: "skipped", results: map[string]*ServiceResult{"web": {Status: StatusSkipped}}},
		{name: "unknown", results: map[string]*ServiceResult{"web": {Status: Status(-1)}}},
		{name: "applied with error", results: map[string]*ServiceResult{"web": {Status: StatusApplied, Error: failure}}},
		{name: "unchanged with error", results: map[string]*ServiceResult{"web": {Status: StatusUnchanged, Error: failure}}},
		{name: "applied", results: map[string]*ServiceResult{"web": {Status: StatusApplied}}, prune: true},
		{name: "unchanged", results: map[string]*ServiceResult{"web": {Status: StatusUnchanged}}, prune: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx, runner := newPruneFixture(t)
			old := labeledService("alpha", "web", "com.example.web-old", "/bin/sleep")
			gone := fragService("beta", "gone", "/bin/sleep")
			fx.writeRendered(old)
			fx.writeRendered(gone)
			runner.loaded[old.Label], runner.loaded[gone.Label] = true, true
			oldBytes, err := os.ReadFile(fx.plistPath(old))
			if err != nil {
				t.Fatal(err)
			}
			newSvc := labeledService("alpha", "web", "com.example.web-new", "/bin/sleep")
			prunes, err := fx.apply.pruneMissing(context.Background(), mkConfig(newSvc), Options{}, tc.results)
			if err != nil {
				t.Fatal(err)
			}
			if len(prunes) != 2 {
				t.Fatalf("records = %+v, want gone and old web", prunes)
			}
			if prunes[0].ServiceName != "gone" || prunes[0].Action != ActionPruned || prunes[0].Err != nil {
				t.Errorf("unrelated removal = %+v, want successful prune", prunes[0])
			}
			if _, err := os.Stat(fx.plistPath(gone)); !os.IsNotExist(err) || runner.loaded[gone.Label] {
				t.Errorf("unrelated install not removed: error=%v loaded=%v", err, runner.loaded)
			}
			pr := prunes[1]
			if pr.ServiceName != "web" || pr.Label != old.Label || pr.Err != nil {
				t.Fatalf("web record = %+v, want old owned install", pr)
			}
			if tc.prune {
				if pr.Action != ActionPruned {
					t.Errorf("action = %s, want pruned for confirmed replacement", pr.Action)
				}
				if _, err := os.Stat(fx.plistPath(old)); !os.IsNotExist(err) || runner.loaded[old.Label] {
					t.Errorf("obsolete install remains: error=%v loaded=%v", err, runner.loaded)
				}
				if got := runner.verbsFor(old.Label); !reflect.DeepEqual(got, []string{"bootout"}) {
					t.Errorf("old label calls = %v, want [bootout]", got)
				}
			} else {
				if pr.Action != ActionPreservedReplacement {
					t.Errorf("action = %s, want replacement preservation", pr.Action)
				}
				if data, err := os.ReadFile(fx.plistPath(old)); err != nil || string(data) != string(oldBytes) || !runner.loaded[old.Label] {
					t.Errorf("old install changed: error=%v loaded=%v", err, runner.loaded)
				}
				if got := runner.verbsFor(old.Label); len(got) != 0 {
					t.Errorf("old label calls = %v, want none", got)
				}
			}
		})
	}
}
