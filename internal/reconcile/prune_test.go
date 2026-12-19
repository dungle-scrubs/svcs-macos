// Owns: acceptance fixtures for prune-by-fragment, fragment isolation,
// duplicate handling, and ownership-constrained pruning (fleet #38).
// Does NOT own: real launchd interaction — a stateful fake models load state.
package reconcile

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	hplist "howett.net/plist"

	"github.com/dungle-scrubs/svcs-macos/internal/config"
	"github.com/dungle-scrubs/svcs-macos/internal/launchctl"
	"github.com/dungle-scrubs/svcs-macos/internal/marker"
	"github.com/dungle-scrubs/svcs-macos/internal/plist"
)

// statefulRunner models loaded labels + bootstrap so prune/move flows behave
// like a real user domain. Plists on disk are real files in fx.laDir.
type statefulRunner struct {
	fx      *fixture
	loaded  map[string]bool
	calls   []string // "verb:label" in order
	bootErr map[string]int
}

func (r *statefulRunner) bootout(label string) (int, string) {
	r.calls = append(r.calls, "bootout:"+label)
	if r.loaded[label] {
		delete(r.loaded, label)
		return 0, ""
	}
	return launchctl.BootoutExitNotLoaded, launchctl.BootoutStderrNotLoaded
}

func (r *statefulRunner) print(label string) (int, string, string) {
	r.calls = append(r.calls, "print:"+label)
	if r.loaded[label] {
		return launchctl.PrintExitLoaded, "", ""
	}
	return launchctl.PrintExitNotLoaded, "", launchctl.PrintStderrNotLoaded
}

func (r *statefulRunner) bootstrap(plistPath string) (int, string) {
	label := strings.TrimSuffix(filepath.Base(plistPath), ".plist")
	r.calls = append(r.calls, "bootstrap:"+label)
	r.loaded[label] = true
	return 0, ""
}

func (r *statefulRunner) kickstart(label string) (int, string) {
	r.calls = append(r.calls, "kickstart:"+label)
	return 0, ""
}

func (r *statefulRunner) verbsFor(label string) []string {
	var out []string
	for _, c := range r.calls {
		if strings.HasSuffix(c, ":"+label) {
			out = append(out, strings.SplitN(c, ":", 2)[0])
		}
	}
	return out
}

func newPruneFixture(t *testing.T) (*fixture, *statefulRunner) {
	fx := newFixture(t)
	sr := &statefulRunner{fx: fx, loaded: map[string]bool{}}
	fx.runner.bootout = sr.bootout
	fx.runner.print = sr.print
	fx.runner.bootstrap = sr.bootstrap
	fx.runner.kickstart = sr.kickstart
	return fx, sr
}

func fragService(fragment, name, command string) *config.Service {
	svc := mkService(name, command)
	svc.Fragment = fragment
	return svc
}

func writeRawPlist(dir, name string, m map[string]any) error {
	var buf bytes.Buffer
	enc := hplist.NewEncoderForFormat(&buf, hplist.XMLFormat)
	if err := enc.Encode(m); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, name), buf.Bytes(), 0o644)
}

func readTuple(t *testing.T, path string) marker.Tuple {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	tup, err := marker.ParseTuple(b)
	if err != nil {
		t.Fatalf("parse tuple %s: %v", path, err)
	}
	return tup
}

// Acceptance F1a: deleting an entry prunes only that service.
func TestPrune_EntryRemovalPrunesOnlyItsService(t *testing.T) {
	fx, sr := newPruneFixture(t)
	cfg1 := mkConfig(
		fragService("alpha", "one", "/bin/sleep"),
		fragService("alpha", "two", "/bin/sleep"),
		fragService("beta", "three", "/bin/sleep"),
	)
	if _, err := fx.apply.Run(context.Background(), cfg1, Options{}); err != nil {
		t.Fatalf("first apply: %v", err)
	}
	for _, l := range []string{"com.svcs.one", "com.svcs.two", "com.svcs.three"} {
		if !sr.loaded[l] {
			t.Fatalf("%s not loaded after first apply", l)
		}
	}

	// "two" is deleted from fragment alpha.
	cfg2 := mkConfig(fragService("alpha", "one", "/bin/sleep"), fragService("beta", "three", "/bin/sleep"))
	sr.calls = nil
	res, err := fx.apply.Run(context.Background(), cfg2, Options{})
	if err != nil {
		t.Fatalf("second apply: %v", err)
	}

	if got := res.PrunedCount(); got != 1 {
		t.Fatalf("pruned count = %d, want 1 (prunes: %+v)", got, res.Pruned)
	}
	pr := res.Pruned[0]
	if pr.ServiceName != "two" || pr.Label != "com.svcs.two" || pr.Fragment != "alpha" || pr.Action != ActionPruned || pr.Err != nil {
		t.Errorf("prune record = %+v, want two/com.svcs.two/alpha/ActionPruned", pr)
	}
	if _, err := os.Stat(fx.plistPath(mkService("two", ""))); !os.IsNotExist(err) {
		t.Errorf("two plist still on disk")
	}
	if sr.loaded["com.svcs.two"] {
		t.Errorf("two still loaded after prune")
	}
	// Survivors untouched: no reload, only the loaded-state print.
	for _, name := range []string{"one", "three"} {
		if got := res.Services[name].Status; got != StatusUnchanged {
			t.Errorf("%s status = %v, want Unchanged (reason %q)", name, got, res.Services[name].Reason)
		}
		if got := sr.verbsFor("com.svcs." + name); len(got) != 1 || got[0] != "print" {
			t.Errorf("%s launchctl verbs = %v, want exactly [print]", name, got)
		}
	}
	if got := sr.verbsFor("com.svcs.two"); len(got) != 1 || got[0] != "bootout" {
		t.Errorf("two verbs = %v, want exactly [bootout]", got)
	}
}

// Acceptance F1b: moving between fragments preserves the service.
func TestPrune_MoveBetweenFragmentsPreservesService(t *testing.T) {
	fx, _ := newPruneFixture(t)
	if _, err := fx.apply.Run(context.Background(), mkConfig(fragService("alpha", "one", "/bin/sleep")), Options{}); err != nil {
		t.Fatalf("first apply: %v", err)
	}

	// "one" moves alpha -> beta; definition itself unchanged.
	res, err := fx.apply.Run(context.Background(), mkConfig(fragService("beta", "one", "/bin/sleep")), Options{})
	if err != nil {
		t.Fatalf("second apply: %v", err)
	}
	if got := res.PrunedCount(); got != 0 {
		t.Fatalf("pruned count = %d, want 0 (must not prune a moved service): %+v", got, res.Pruned)
	}
	sr := res.Services["one"]
	if sr.Status == StatusFailed {
		t.Fatalf("one failed: %v (%s)", sr.Error, sr.Reason)
	}
	path := fx.plistPath(mkService("one", ""))
	if b, err := os.ReadFile(path); err != nil || len(b) == 0 {
		t.Fatalf("one plist missing after move: %v", err)
	}
	if tup := readTuple(t, path); tup.Fragment != "beta" {
		t.Errorf("fragment marker = %q, want beta (re-attributed to the new fragment)", tup.Fragment)
	}
}

// Acceptance F1c: unchanged definitions do not reload.
func TestPrune_UnchangedDefinitionsDoNotReload(t *testing.T) {
	fx, sr := newPruneFixture(t)
	cfg := mkConfig(fragService("alpha", "one", "/bin/sleep"), fragService("beta", "two", "/bin/sleep"))
	if _, err := fx.apply.Run(context.Background(), cfg, Options{}); err != nil {
		t.Fatalf("first apply: %v", err)
	}

	sr.calls = nil
	res, err := fx.apply.Run(context.Background(), cfg, Options{})
	if err != nil {
		t.Fatalf("second apply: %v", err)
	}
	for _, name := range []string{"one", "two"} {
		if got := res.Services[name].Status; got != StatusUnchanged {
			t.Errorf("%s status = %v, want Unchanged", name, got)
		}
		if got := sr.verbsFor("com.svcs." + name); len(got) != 1 || got[0] != "print" {
			t.Errorf("%s verbs = %v, want exactly [print] (no reload)", name, got)
		}
	}
	if got := res.PrunedCount(); got != 0 {
		t.Errorf("pruned = %d, want 0", got)
	}
}

// Acceptance F2a: an invalid fragment preserves its existing services; the
// other fragments still apply.
func TestPrune_InvalidFragmentPreservesItsServices(t *testing.T) {
	fx, _ := newPruneFixture(t)
	cfg1 := mkConfig(fragService("alpha", "one", "/bin/sleep"), fragService("broken", "two", "/bin/sleep"))
	if _, err := fx.apply.Run(context.Background(), cfg1, Options{}); err != nil {
		t.Fatalf("first apply: %v", err)
	}

	// Fragment "broken" now fails to load (loader reports it; union drops it).
	cfg2 := mkConfig(fragService("alpha", "one", "/bin/sleep"), fragService("alpha", "three", "/bin/sleep"))
	res, err := fx.apply.Run(context.Background(), cfg2, Options{InvalidFragments: []string{"broken"}})
	if err != nil {
		t.Fatalf("second apply: %v", err)
	}

	if got := res.PrunedCount(); got != 0 {
		t.Fatalf("pruned = %d, want 0 (invalid fragment's services must be preserved): %+v", got, res.Pruned)
	}
	if len(res.Pruned) != 1 {
		t.Fatalf("prune records = %d, want 1 (two preserved)", len(res.Pruned))
	}
	pr := res.Pruned[0]
	if pr.ServiceName != "two" || pr.Action != ActionPreservedInvalidFragment {
		t.Errorf("prune record = %+v, want two/ActionPreservedInvalidFragment", pr)
	}
	if _, err := os.Stat(fx.plistPath(mkService("two", ""))); err != nil {
		t.Fatalf("two plist must remain on disk: %v", err)
	}
	if got := res.Services["three"].Status; got != StatusApplied {
		t.Errorf("three (valid fragment) status = %v, want Applied — other fragments still apply", got)
	}
}

// Acceptance F2b: a duplicate service name is skipped in both fragments, and
// the already-installed definition is preserved (cannot go live while the old
// definition remains).
func TestPrune_DuplicateNameSkippedInBothPreservesInstall(t *testing.T) {
	fx, _ := newPruneFixture(t)
	cfg1 := mkConfig(fragService("alpha", "one", "/bin/sleep"))
	if _, err := fx.apply.Run(context.Background(), cfg1, Options{}); err != nil {
		t.Fatalf("first apply: %v", err)
	}

	// Loader outcome when "one" appears in alpha AND beta: excluded from the
	// union entirely, reported as duplicate.
	res, err := fx.apply.Run(context.Background(), mkConfig(), Options{DuplicateNames: []string{"one"}})
	if err != nil {
		t.Fatalf("second apply: %v", err)
	}
	if len(res.Pruned) != 1 || res.Pruned[0].Action != ActionPreservedDuplicate || res.Pruned[0].ServiceName != "one" {
		t.Fatalf("prune records = %+v, want one/ActionPreservedDuplicate", res.Pruned)
	}
	if got := res.PrunedCount(); got != 0 {
		t.Errorf("pruned = %d, want 0", got)
	}
	if _, err := os.Stat(fx.plistPath(mkService("one", ""))); err != nil {
		t.Fatalf("one plist must remain on disk: %v", err)
	}
}

// Acceptance F3a: ownership markers constrain pruning. Unmanaged and
// foreign-managed plists are never touched, even for gone services.
func TestPrune_OwnershipMarkersConstrainPruning(t *testing.T) {
	fx, sr := newPruneFixture(t)
	managed := fragService("alpha", "one", "/bin/sleep")
	if _, err := fx.apply.Run(context.Background(), mkConfig(managed), Options{}); err != nil {
		t.Fatalf("first apply: %v", err)
	}

	// Unmanaged plist: no markers at all.
	unmanaged := map[string]any{
		"Label":            "com.svcs.stranger",
		"ProgramArguments": []string{"/bin/sleep"},
	}
	// Foreign-managed: svcs markers but a different install id.
	foreignSvc := fragService("other", "foreign", "/bin/sleep")
	foreignBytes, err := plist.Render(foreignSvc, "99999999-8888-4333-8444-555555555555", "")
	if err != nil {
		t.Fatal(err)
	}

	if err := writeRawPlist(fx.laDir, "com.svcs.stranger.plist", unmanaged); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fx.laDir, "com.svcs.foreign.plist"), foreignBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	// "one" leaves the config; only it may be pruned.
	sr.calls = nil
	res, err := fx.apply.Run(context.Background(), mkConfig(), Options{})
	if err != nil {
		t.Fatalf("second apply: %v", err)
	}
	if got := res.PrunedCount(); got != 1 || res.Pruned[0].ServiceName != "one" {
		t.Fatalf("pruned = %+v, want only one pruned", res.Pruned)
	}
	for _, name := range []string{"com.svcs.stranger", "com.svcs.foreign"} {
		if _, err := os.Stat(filepath.Join(fx.laDir, name+".plist")); err != nil {
			t.Errorf("%s.plist was touched by pruning: %v", name, err)
		}
		if got := sr.verbsFor(name); len(got) != 0 {
			t.Errorf("%s verbs = %v, want none", name, got)
		}
	}
}
