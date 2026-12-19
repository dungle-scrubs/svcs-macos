// Owns: fragments loader fixtures — union, provenance, invalid isolation,
// duplicate detection, and the exported-schema fragment contract.
// Does NOT own: apply behavior (reconcile tests).
package fragments

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func writeFrag(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadDir_UnionWithProvenance(t *testing.T) {
	dir := t.TempDir()
	writeFrag(t, dir, "personal.yml", `
version: 1
services:
  sinew:
    command: /opt/homebrew/bin/sinew
`)
	writeFrag(t, dir, "fleet.yml", `
version: 1
services:
  chat-bridge:
    command: /usr/local/bin/chat-bridge
    keepAlive: true
    throttleInterval: 10
    processType: Background
`)

	lr, err := LoadDir(dir)
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	if got := len(lr.Config.Services); got != 2 {
		t.Fatalf("union size = %d, want 2", got)
	}
	if svc := lr.Config.Services["sinew"]; svc == nil || svc.Fragment != "personal" {
		t.Errorf("sinew provenance = %+v, want fragment personal", svc)
	}
	if svc := lr.Config.Services["chat-bridge"]; svc == nil || svc.Fragment != "fleet" || !svc.KeepAlive || svc.ThrottleInterval == nil || *svc.ThrottleInterval != 10 || svc.ProcessType != "Background" {
		t.Errorf("chat-bridge = %+v, want fleet fragment + keepAlive/throttle/processType resolved", svc)
	}
	if len(lr.Invalid) != 0 || len(lr.Duplicates) != 0 || len(lr.Conflicts) != 0 {
		t.Errorf("invalid = %v duplicates = %v conflicts = %v, want none", lr.Invalid, lr.Duplicates, lr.Conflicts)
	}
	if len(lr.Valid) != 2 || lr.Valid[0] != "fleet" || lr.Valid[1] != "personal" {
		t.Errorf("valid = %v, want [fleet personal]", lr.Valid)
	}
}

func TestLoadDir_InvalidFragmentIsolated(t *testing.T) {
	dir := t.TempDir()
	writeFrag(t, dir, "good.yml", "version: 1\nservices:\n  ok:\n    command: /bin/true\n")
	writeFrag(t, dir, "bad.yml", "version: 1\nservices:\n  nope:\n    command: 42\n") // schema: command must be string
	writeFrag(t, dir, "worse.yml", "::: not yaml at all :::")

	lr, err := LoadDir(dir)
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	if got := len(lr.Config.Services); got != 1 {
		t.Fatalf("union size = %d, want 1 (only the valid fragment applies)", got)
	}
	if lr.Config.Services["ok"] == nil {
		t.Error("valid fragment's service missing from union")
	}
	if got := len(lr.Invalid); got != 2 {
		t.Fatalf("invalid count = %d, want 2 (bad schema + bad yaml)", got)
	}
	if lr.Invalid[0].Fragment != "bad" || lr.Invalid[1].Fragment != "worse" {
		t.Errorf("invalid = %+v, want bad + worse sorted", lr.Invalid)
	}
	for _, f := range lr.Invalid {
		if f.Err == nil {
			t.Errorf("invalid fragment %s carries no error", f.Fragment)
		}
	}
	if !lr.HasFragment("bad") || !lr.HasFragment("good") {
		t.Error("HasFragment disagrees with load outcome")
	}
}

func TestLoadDir_DuplicateNameSkippedInBoth(t *testing.T) {
	dir := t.TempDir()
	writeFrag(t, dir, "a.yml", "version: 1\nservices:\n  shared:\n    command: /bin/one\n  only-a:\n    command: /bin/true\n")
	writeFrag(t, dir, "b.yml", "version: 1\nservices:\n  shared:\n    command: /bin/two\n")

	lr, err := LoadDir(dir)
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	if _, present := lr.Config.Services["shared"]; present {
		t.Error("duplicate name must be excluded from the union (skipped in both fragments)")
	}
	if lr.Config.Services["only-a"] == nil {
		t.Error("non-duplicate service must still apply")
	}
	if got := len(lr.Duplicates); got != 1 || lr.Duplicates[0].Name != "shared" {
		t.Fatalf("duplicates = %+v, want shared", lr.Duplicates)
	}
	if frags := lr.Duplicates[0].Fragments; len(frags) != 2 || frags[0] != "a" || frags[1] != "b" {
		t.Errorf("duplicate fragments = %v, want [a b]", frags)
	}
}

func TestLoadDir_MissingDir(t *testing.T) {
	lr, err := LoadDir(filepath.Join(t.TempDir(), "nope"))
	if err == nil || !errors.Is(err, ErrNoFragmentsDir) {
		t.Fatalf("err = %v, want ErrNoFragmentsDir", err)
	}
	if lr != nil {
		t.Error("no LoadResult on directory failure")
	}
}

func TestLoadDir_EmptyDirIsEmptyUnion(t *testing.T) {
	lr, err := LoadDir(t.TempDir())
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	if got := len(lr.Config.Services); got != 0 {
		t.Errorf("union size = %d, want 0", got)
	}
	if len(lr.Invalid) != 0 || len(lr.Duplicates) != 0 {
		t.Errorf("issues in empty dir: %+v %+v", lr.Invalid, lr.Duplicates)
	}
}

// Non-YAML files (editors' droppings) are ignored entirely.
func TestLoadDir_IgnoresNonYamlFiles(t *testing.T) {
	dir := t.TempDir()
	writeFrag(t, dir, "real.yml", "version: 1\nservices:\n  ok:\n    command: /bin/true\n")
	writeFrag(t, dir, "notes.md", "not a fragment")
	writeFrag(t, dir, ".good.yml.swp", "swap")

	lr, err := LoadDir(dir)
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	if got := len(lr.Config.Services); got != 1 {
		t.Errorf("union size = %d, want 1 (only *.yml)", got)
	}
}

// The exported schema is the fragment contract: a full-featured fragment
// (fleet-style app service) validates; an unknown key is rejected. This runs
// the embedded schema that fleet consumes (svcs.schema.json).
func TestLoadDir_SchemaMatchesFragmentContract(t *testing.T) {
	dir := t.TempDir()
	writeFrag(t, dir, "fleet.yml", `
version: 1
services:
  app-serve:
    command: /Users/test/dev/fleet/fleet
    args: ["serve", "app"]
    environment:
      FLEET_MACHINE: pro
    runAtLoad: true
    keepAlive: true
    throttleInterval: 10
    processType: Background
    logs:
      stdout: ~/Library/Logs/fleet/app.log
      stderr: ~/Library/Logs/fleet/app.err.log
`)
	lr, err := LoadDir(dir)
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	svc := lr.Config.Services["app-serve"]
	if svc == nil {
		t.Fatal("contract fragment rejected by embedded schema")
	}
	if svc.Label != "com.svcs.app-serve" {
		t.Errorf("default label = %q, want com.svcs.app-serve (renamed prefix)", svc.Label)
	}

	writeFrag(t, dir, "bogus.yml", "version: 1\nservices:\n  x:\n    command: /bin/true\n    notARealKey: 1\n")
	lr, err = LoadDir(dir)
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	if lr.Config.Services["x"] != nil {
		t.Error("unknown key must fail schema validation")
	}
	found := false
	for _, f := range lr.Invalid {
		if f.Fragment == "bogus" {
			found = true
		}
	}
	if !found {
		t.Errorf("bogus not reported invalid: %+v", lr.Invalid)
	}
}

// Audit finding 4: two names competing for one resolved launchd label. Every
// claimant is skipped and reported (names sorted, fragments aligned); an
// unrelated service still reconciles.
func TestLoadDir_LabelConflictImplicitVsExplicit(t *testing.T) {
	dir := t.TempDir()
	// Fragment stems deliberately invert the service-name order, so the
	// aligned Fragments slice must not be independently sorted.
	writeFrag(t, dir, "zeta.yml", "version: 1\nservices:\n  a:\n    command: /bin/one\n  good:\n    command: /bin/true\n")
	writeFrag(t, dir, "alpha.yml", "version: 1\nservices:\n  b:\n    command: /bin/two\n    label: com.svcs.a\n")

	lr, err := LoadDir(dir)
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	if _, present := lr.Config.Services["a"]; present {
		t.Error("implicit-label claimant must be excluded from the union")
	}
	if _, present := lr.Config.Services["b"]; present {
		t.Error("explicit-label claimant must be excluded from the union")
	}
	if lr.Config.Services["good"] == nil {
		t.Error("unrelated service must still apply")
	}
	if got := len(lr.Conflicts); got != 1 {
		t.Fatalf("conflicts = %+v, want exactly one", lr.Conflicts)
	}
	c := lr.Conflicts[0]
	if c.Label != "com.svcs.a" {
		t.Errorf("Label = %q, want com.svcs.a", c.Label)
	}
	if !slices.Equal(c.Names, []string{"a", "b"}) {
		t.Errorf("Names = %v, want [a b] sorted", c.Names)
	}
	// Fragments[i] is the defining fragment of Names[i]: a -> zeta, b -> alpha.
	if !slices.Equal(c.Fragments, []string{"zeta", "alpha"}) {
		t.Errorf("Fragments = %v, want [zeta alpha] aligned with Names", c.Fragments)
	}
	if len(lr.Invalid) != 0 || len(lr.Duplicates) != 0 {
		t.Errorf("unexpected other issues: %+v %+v", lr.Invalid, lr.Duplicates)
	}
}

// Two explicit labels colliding across files.
func TestLoadDir_LabelConflictExplicitAcrossFiles(t *testing.T) {
	dir := t.TempDir()
	writeFrag(t, dir, "one.yml", "version: 1\nservices:\n  x:\n    command: /bin/x\n    label: com.example.dup\n")
	writeFrag(t, dir, "two.yml", "version: 1\nservices:\n  y:\n    command: /bin/y\n    label: com.example.dup\n")

	lr, err := LoadDir(dir)
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	if len(lr.Config.Services) != 0 {
		t.Errorf("union = %v, want empty", lr.Config.Services)
	}
	if got := len(lr.Conflicts); got != 1 || lr.Conflicts[0].Label != "com.example.dup" {
		t.Fatalf("conflicts = %+v, want com.example.dup", lr.Conflicts)
	}
	if names := lr.Conflicts[0].Names; !slices.Equal(names, []string{"x", "y"}) {
		t.Errorf("Names = %v, want [x y]", names)
	}
	if frags := lr.Conflicts[0].Fragments; !slices.Equal(frags, []string{"one", "two"}) {
		t.Errorf("Fragments = %v, want [one two]", frags)
	}
}

// A collision inside a single fragment skips both services in that file.
func TestLoadDir_LabelConflictWithinOneFile(t *testing.T) {
	dir := t.TempDir()
	writeFrag(t, dir, "one.yml", `version: 1
services:
  x:
    command: /bin/x
    label: com.svcs.dup
  y:
    command: /bin/y
    label: com.svcs.dup
  survivor:
    command: /bin/true
`)

	lr, err := LoadDir(dir)
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	if lr.Config.Services["x"] != nil || lr.Config.Services["y"] != nil {
		t.Errorf("colliding services must be skipped, union = %v", lr.Config.Services)
	}
	if lr.Config.Services["survivor"] == nil {
		t.Error("unrelated service in the same fragment must still apply")
	}
	if len(lr.Conflicts) != 1 {
		t.Fatalf("expected one conflict, got %+v", lr.Conflicts)
	}
	c := lr.Conflicts[0]
	if c.Label != "com.svcs.dup" || len(c.Names) != 2 {
		t.Fatalf("conflict = %+v, want com.svcs.dup with two names", c)
	}
	if !slices.Equal(c.Fragments, []string{"one", "one"}) {
		t.Errorf("Fragments = %v, want [one one]", c.Fragments)
	}
}

// Conflicts are sorted by label; names within a conflict are sorted even
// when defined in the opposite order.
func TestLoadDir_ConflictsSortedByLabel(t *testing.T) {
	dir := t.TempDir()
	writeFrag(t, dir, "f.yml", `version: 1
services:
  zz:
    command: /bin/zz
    label: com.svcs.b-second
  aa:
    command: /bin/aa
    label: com.svcs.b-second
  m:
    command: /bin/m
    label: com.svcs.a-first
  n:
    command: /bin/n
    label: com.svcs.a-first
`)

	lr, err := LoadDir(dir)
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	if got := len(lr.Conflicts); got != 2 {
		t.Fatalf("conflicts = %+v, want two", lr.Conflicts)
	}
	if lr.Conflicts[0].Label != "com.svcs.a-first" || lr.Conflicts[1].Label != "com.svcs.b-second" {
		t.Errorf("conflict order = %v %v, want sorted by label", lr.Conflicts[0].Label, lr.Conflicts[1].Label)
	}
	if names := lr.Conflicts[0].Names; !slices.Equal(names, []string{"m", "n"}) {
		t.Errorf("Names = %v, want [m n] sorted", names)
	}
	if names := lr.Conflicts[1].Names; !slices.Equal(names, []string{"aa", "zz"}) {
		t.Errorf("Names = %v, want [aa zz] sorted", names)
	}
}
