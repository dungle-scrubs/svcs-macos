// Owns: apply orchestration regression tests; does NOT own real launchd services.
package reconcile

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dungle-scrubs/svcs-macos/internal/config"
	"github.com/dungle-scrubs/svcs-macos/internal/flock"
	"github.com/dungle-scrubs/svcs-macos/internal/launchctl"
	"github.com/dungle-scrubs/svcs-macos/internal/plist"
)

const testInstallID = "11111111-2222-4333-8444-555555555555"

// allowAllPrechecker passes every service. Used when prechecks are not the
// focus of the test.
type allowAllPrechecker struct{}

func (allowAllPrechecker) Check(*config.Service) error { return nil }

// labelDenyPrechecker denies services whose name appears in deny.
type labelDenyPrechecker struct{ deny map[string]error }

func (p labelDenyPrechecker) Check(svc *config.Service) error { return p.deny[svc.Name] }

type fixture struct {
	t      *testing.T
	dir    string
	laDir  string
	stDir  string
	runner *fakeRunner
	apply  *Apply
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	laDir := filepath.Join(dir, "LaunchAgents")
	stDir := filepath.Join(dir, "state")
	if err := os.MkdirAll(laDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(stDir, 0o700); err != nil {
		t.Fatal(err)
	}
	runner := newFakeRunner(t)
	return &fixture{
		t:      t,
		dir:    dir,
		laDir:  laDir,
		stDir:  stDir,
		runner: runner,
		apply: &Apply{
			LaunchAgentsDir: laDir,
			StateDir:        stDir,
			InstallID:       testInstallID,
			UID:             501,
			LaunchCtl:       launchctl.NewWithRunner(501, runner),
			Prechecker:      allowAllPrechecker{},
		},
	}
}

func mkService(name, command string) *config.Service {
	return &config.Service{
		Name:      name,
		Label:     "com.svcs." + name,
		Command:   command,
		RunAtLoad: true,
	}
}

func mkConfig(svcs ...*config.Service) *config.Config {
	m := make(map[string]*config.Service, len(svcs))
	for _, s := range svcs {
		m[s.Name] = s
	}
	return &config.Config{Version: 1, Services: m}
}

func (fx *fixture) plistPath(svc *config.Service) string {
	return filepath.Join(fx.laDir, svc.Label+".plist")
}

func (fx *fixture) writeRendered(svc *config.Service) {
	fx.t.Helper()
	b, err := plist.Render(svc, testInstallID, "")
	if err != nil {
		fx.t.Fatalf("render: %v", err)
	}
	if err := os.WriteFile(fx.plistPath(svc), b, 0o644); err != nil {
		fx.t.Fatalf("write: %v", err)
	}
}

// ---- Scenarios -------------------------------------------------------------

func TestApply_CleanApply(t *testing.T) {
	fx := newFixture(t)
	svc := mkService("hello", "/bin/echo")
	cfg := mkConfig(svc)

	// No existing plist → write + bootstrap (no kickstart on fresh).
	fx.runner.bootstrap = func(p string) (int, string) { return 0, "" }
	fx.runner.print = func(string) (int, string, string) { return launchctl.PrintExitLoaded, "", "" }

	res, err := fx.apply.Run(context.Background(), cfg, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	sr := res.Services["hello"]
	if sr.Status != StatusApplied {
		t.Errorf("Status = %v, want Applied; reason=%q err=%v", sr.Status, sr.Reason, sr.Error)
	}

	if _, err := os.Stat(fx.plistPath(svc)); err != nil {
		t.Errorf("plist not on disk: %v", err)
	}
	if got, want := fx.runner.allVerbs(), []string{"bootstrap", "print"}; !reflect.DeepEqual(got, want) {
		t.Errorf("verbs = %v, want %v", got, want)
	}
}

func TestApply_NoOpIdempotent(t *testing.T) {
	fx := newFixture(t)
	svc := mkService("hello", "/bin/echo")
	cfg := mkConfig(svc)

	// Existing plist matches what would be rendered.
	fx.writeRendered(svc)

	fx.runner.print = func(string) (int, string, string) { return launchctl.PrintExitLoaded, "", "" }

	res, err := fx.apply.Run(context.Background(), cfg, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	sr := res.Services["hello"]
	if sr.Status != StatusUnchanged {
		t.Errorf("Status = %v, want Unchanged; reason=%q err=%v", sr.Status, sr.Reason, sr.Error)
	}
	if got, want := fx.runner.allVerbs(), []string{"print"}; !reflect.DeepEqual(got, want) {
		t.Errorf("verbs = %v, want %v (idempotent should only call print)", got, want)
	}
}

func TestApply_WithDiff(t *testing.T) {
	fx := newFixture(t)
	svc := mkService("hello", "/bin/echo")
	cfg := mkConfig(svc)

	// Stale managed plist on disk (same install, different content). This is
	// the realistic diff: a previous svcs apply wrote a different version.
	stale := *svc
	stale.Args = []string{"old-arg"}
	staleBytes, err := plist.Render(&stale, testInstallID, "")
	if err != nil {
		t.Fatalf("render stale: %v", err)
	}
	if err := os.WriteFile(fx.plistPath(svc), staleBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	fx.runner.modelTeardown(0)

	res, err := fx.apply.Run(context.Background(), cfg, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	sr := res.Services["hello"]
	if sr.Status != StatusApplied {
		t.Errorf("Status = %v, want Applied; reason=%q err=%v", sr.Status, sr.Reason, sr.Error)
	}
	if got, want := fx.runner.allVerbs(), []string{"bootout", "print", "bootstrap", "print"}; !reflect.DeepEqual(got, want) {
		t.Errorf("verbs = %v, want %v", got, want)
	}
}

func TestApply_ForceTriggersBootoutEvenWithMatch(t *testing.T) {
	fx := newFixture(t)
	svc := mkService("hello", "/bin/echo")
	cfg := mkConfig(svc)

	fx.writeRendered(svc) // exact match on disk

	fx.runner.modelTeardown(0)

	res, err := fx.apply.Run(context.Background(), cfg, Options{Force: true})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	sr := res.Services["hello"]
	if sr.Status != StatusApplied {
		t.Errorf("Status = %v, want Applied (force); reason=%q err=%v", sr.Status, sr.Reason, sr.Error)
	}
	if got, want := fx.runner.allVerbs(), []string{"bootout", "print", "bootstrap", "print"}; !reflect.DeepEqual(got, want) {
		t.Errorf("verbs = %v, want %v (--force should bootout-then-bootstrap regardless of diff)", got, want)
	}
}

func TestApply_PrecheckFailureIsolated(t *testing.T) {
	fx := newFixture(t)
	bad := mkService("bad", "/no/such/binary")
	good := mkService("good", "/bin/echo")
	cfg := mkConfig(bad, good)
	fx.apply.Prechecker = labelDenyPrechecker{deny: map[string]error{
		"bad": errors.New("command not found"),
	}}

	fx.runner.bootstrap = func(string) (int, string) { return 0, "" }
	fx.runner.print = func(string) (int, string, string) { return launchctl.PrintExitLoaded, "", "" }

	res, err := fx.apply.Run(context.Background(), cfg, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := res.Services["bad"]; got.Status != StatusFailed {
		t.Errorf("bad.Status = %v, want Failed", got.Status)
	} else if !strings.Contains(got.Reason, "precheck") {
		t.Errorf("bad.Reason = %q, want mention of precheck", got.Reason)
	}
	if got := res.Services["good"]; got.Status != StatusApplied {
		t.Errorf("good.Status = %v, want Applied; reason=%q err=%v", got.Status, got.Reason, got.Error)
	}
	// Bad must not have produced any launchctl calls.
	for _, c := range fx.runner.calls {
		if strings.Contains(c.arg, "bad") {
			t.Errorf("unexpected launchctl call for failed-precheck service: %v", c)
		}
	}
}

func TestApply_LoadedStateSelfHeal(t *testing.T) {
	fx := newFixture(t)
	svc := mkService("hello", "/bin/echo")
	cfg := mkConfig(svc)

	// Plist matches but the job is not loaded (e.g., previous apply was interrupted
	// after writing the file but before bootstrap).
	fx.writeRendered(svc)

	printCalls := 0
	fx.runner.print = func(string) (int, string, string) {
		printCalls++
		if printCalls == 1 {
			return launchctl.PrintExitNotLoaded, "", "Could not find service \"com.svcs.hello\" in domain for user gui: 501"
		}
		return launchctl.PrintExitLoaded, "label = com.svcs.hello\n", ""
	}
	fx.runner.bootstrap = func(string) (int, string) { return 0, "" }

	res, err := fx.apply.Run(context.Background(), cfg, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	sr := res.Services["hello"]
	if sr.Status != StatusApplied {
		t.Errorf("Status = %v, want Applied (self-heal); reason=%q err=%v", sr.Status, sr.Reason, sr.Error)
	}
	if !strings.Contains(sr.Reason, "self-heal") {
		t.Errorf("Reason = %q, expected mention of self-heal", sr.Reason)
	}
	// No file mutation expected: just print → bootstrap.
	if got, want := fx.runner.allVerbs(), []string{"print", "bootstrap"}; !reflect.DeepEqual(got, want) {
		t.Errorf("verbs = %v, want %v", got, want)
	}
}

// Apply must refuse to overwrite a plist that lacks the svcs-managed
// marker (i.e., a hand-rolled plist that happens to share the label).
func TestApply_RefusesUnmanagedPlist(t *testing.T) {
	fx := newFixture(t)
	svc := mkService("hello", "/bin/echo")
	cfg := mkConfig(svc)

	// Hand-rolled plist that lacks com.svcs.managed.
	handrolled := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>Label</key><string>com.svcs.hello</string>
<key>ProgramArguments</key><array><string>/bin/true</string></array>
</dict></plist>`
	if err := os.WriteFile(fx.plistPath(svc), []byte(handrolled), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := fx.apply.Run(context.Background(), cfg, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	sr := res.Services["hello"]
	if sr.Status != StatusFailed {
		t.Errorf("Status = %v, want Failed", sr.Status)
	}
	if !strings.Contains(sr.Reason, "unmanaged") && !strings.Contains(sr.Reason, "marker") {
		t.Errorf("Reason = %q, expected mention of unmanaged/marker", sr.Reason)
	}
	for _, v := range fx.runner.allVerbs() {
		if v == "bootstrap" || v == "kickstart" || v == "bootout" {
			t.Errorf("must not invoke %q against unmanaged plist", v)
		}
	}
}

// Apply must refuse to overwrite a managed plist that belongs to a different
// install id (cross-machine dotfile sync safety).
func TestApply_RefusesForeignManagedPlist(t *testing.T) {
	fx := newFixture(t)
	svc := mkService("hello", "/bin/echo")
	cfg := mkConfig(svc)

	// Managed plist with a different install id.
	foreign, err := plist.Render(svc, "ffffffff-ffff-4fff-8fff-ffffffffffff", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fx.plistPath(svc), foreign, 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := fx.apply.Run(context.Background(), cfg, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	sr := res.Services["hello"]
	if sr.Status != StatusFailed {
		t.Errorf("Status = %v, want Failed", sr.Status)
	}
	if !strings.Contains(sr.Reason, "install") {
		t.Errorf("Reason = %q, expected mention of install id mismatch", sr.Reason)
	}
}

func TestApply_LockContention(t *testing.T) {
	fx := newFixture(t)
	svc := mkService("hello", "/bin/echo")
	cfg := mkConfig(svc)

	// Pre-acquire the lock — simulates a concurrent apply run.
	held, err := flock.Acquire(filepath.Join(fx.stDir, "apply.lock"))
	if err != nil {
		t.Fatalf("seed lock: %v", err)
	}
	defer held.Release()

	_, err = fx.apply.Run(context.Background(), cfg, Options{})
	if err == nil {
		t.Fatal("expected error when lock is held")
	}
	if !errors.Is(err, flock.ErrLocked) {
		t.Errorf("err = %v, want ErrLocked", err)
	}
}

// fakeWrapperGen returns a fixed path and records the service name it saw.
type fakeWrapperGen struct {
	path string
	seen string
}

func (f *fakeWrapperGen) Generate(svc *config.Service) (string, error) {
	f.seen = svc.Name
	return f.path, nil
}

func (f *fakeWrapperGen) Path(*config.Service) string { return f.path }

// When a wrapper generator is wired up, secret services apply normally and
// the rendered plist's ProgramArguments points at the wrapper path.
func TestApply_WithWrapperGenerator(t *testing.T) {
	fx := newFixture(t)
	wrapPath := filepath.Join(fx.stDir, "wrappers", "secret.sh")
	fx.apply.WrapperGen = &fakeWrapperGen{path: wrapPath}

	svc := &config.Service{
		Name:       "secret",
		Label:      "com.svcs.secret",
		Command:    "/bin/true",
		RunAtLoad:  true,
		HasSecrets: true,
		SecretRefs: map[string]string{"X": "op://v/i/f"},
	}
	cfg := mkConfig(svc)

	fx.runner.bootstrap = func(string) (int, string) { return 0, "" }
	fx.runner.print = func(string) (int, string, string) { return launchctl.PrintExitLoaded, "", "" }

	res, err := fx.apply.Run(context.Background(), cfg, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	sr := res.Services["secret"]
	if sr.Status != StatusApplied {
		t.Errorf("Status = %v, want Applied; reason=%q err=%v", sr.Status, sr.Reason, sr.Error)
	}

	// Plist on disk should reference the wrapper path, not /bin/true.
	written, err := os.ReadFile(fx.plistPath(svc))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(written), wrapPath) {
		t.Errorf("rendered plist does not reference wrapper path %q\n--- plist ---\n%s", wrapPath, written)
	}
	if strings.Contains(string(written), "op://") {
		t.Errorf("rendered plist must NOT contain op:// references")
	}
}

// HasSecrets services without a wrapper generator are skipped (M8 wires up
// the wrapper). They must not bootstrap a wrapperless plist by mistake.
func TestApply_SkipsServicesWithSecretsWhenNoWrapperGen(t *testing.T) {
	fx := newFixture(t)
	svc := &config.Service{
		Name:       "secret",
		Label:      "com.svcs.secret",
		Command:    "/bin/true",
		RunAtLoad:  true,
		HasSecrets: true,
		SecretRefs: map[string]string{"X": "op://v/i/f"},
	}
	cfg := mkConfig(svc)

	res, err := fx.apply.Run(context.Background(), cfg, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	sr := res.Services["secret"]
	if sr.Status != StatusSkipped {
		t.Errorf("Status = %v, want Skipped", sr.Status)
	}
	if got := fx.runner.allVerbs(); len(got) != 0 {
		t.Errorf("expected no launchctl calls for skipped service, got %v", got)
	}
	// File must not exist on disk.
	if _, err := os.Stat(fx.plistPath(svc)); err == nil {
		t.Error("plist should not have been written for skipped secret service")
	}
}

// --- Result helpers ---------------------------------------------------------

func TestResult_Counts(t *testing.T) {
	r := &Result{Services: map[string]*ServiceResult{
		"a": {Status: StatusApplied},
		"b": {Status: StatusUnchanged},
		"c": {Status: StatusFailed},
		"d": {Status: StatusSkipped},
		"e": {Status: StatusApplied},
	}}
	if got, want := r.AppliedCount(), 2; got != want {
		t.Errorf("AppliedCount = %d, want %d", got, want)
	}
	if got, want := r.UnchangedCount(), 1; got != want {
		t.Errorf("UnchangedCount = %d, want %d", got, want)
	}
	if got, want := r.FailedCount(), 1; got != want {
		t.Errorf("FailedCount = %d, want %d", got, want)
	}
	if got, want := r.SkippedCount(), 1; got != want {
		t.Errorf("SkippedCount = %d, want %d", got, want)
	}
}

// dummy so unused-import fmt isn't needed elsewhere
var _ = fmt.Sprintf

func TestApply_WaitsForTeardown(t *testing.T) {
	fx := newFixture(t)
	svc := mkService("hello", "/bin/echo")
	svc.RunAtLoad = false
	fx.writeRendered(svc)
	svc.Args = []string{"changed"}
	fx.runner.modelTeardown(5)
	res, err := fx.apply.Run(context.Background(), mkConfig(svc), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if sr := res.Services[svc.Name]; sr.Status != StatusApplied {
		t.Fatalf("apply failed: %v (%s)", sr.Error, sr.Reason)
	}
	want := []string{"bootout", "print", "print", "print", "print", "print", "print", "bootstrap", "print"}
	if got := fx.runner.allVerbs(); !reflect.DeepEqual(got, want) {
		t.Fatalf("verbs = %v, want %v", got, want)
	}
}
