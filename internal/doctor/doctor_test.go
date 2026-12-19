package doctor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dungle-scrubs/svcs-macos/internal/config"
	"github.com/dungle-scrubs/svcs-macos/internal/launchctl"
	"github.com/dungle-scrubs/svcs-macos/internal/plist"
)

const docTestInstallID = "11111111-2222-4333-8444-555555555555"

// fakeLaunchctl returns a fixed state per label.
type fakeLaunchctl struct {
	results map[string]struct {
		state launchctl.LoadedState
		err   error
	}
}

func (f *fakeLaunchctl) Print(_ context.Context, label string) (launchctl.LoadedState, []byte, error) {
	r, ok := f.results[label]
	if !ok {
		return 0, nil, errors.New("no result for " + label)
	}
	return r.state, nil, r.err
}

// fakeOp returns predetermined whoami / read outcomes and records the
// identity each probe ran under.
type fakeOp struct {
	whoamiErr   error
	whoamiErrOf map[string]error // keyed by identity; overrides whoamiErr
	readErr     map[string]error // keyed by ref; nil-or-missing → success
	whoamis     []string         // identities, in call order
	reads       []string         // "identity ref", in call order
}

func (f *fakeOp) WhoAmI(_ context.Context, identity string) error {
	f.whoamis = append(f.whoamis, identity)
	if e, ok := f.whoamiErrOf[identity]; ok {
		return e
	}
	return f.whoamiErr
}
func (f *fakeOp) Read(_ context.Context, identity, ref string) error {
	f.reads = append(f.reads, identity+" "+ref)
	if e, ok := f.readErr[ref]; ok {
		return e
	}
	return nil
}

// makeExe creates an executable file at path with mode 0755 and returns path.
func makeExe(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// findResults filters report by service+check.
func findResults(r *Report, service, check string) []CheckResult {
	out := []CheckResult{}
	for _, x := range r.Results {
		if x.Service == service && x.Check == check {
			out = append(out, x)
		}
	}
	return out
}

func mkSvc(name, command string) *config.Service {
	return &config.Service{
		Name:      name,
		Label:     "com.svcs." + name,
		Command:   command,
		RunAtLoad: true,
	}
}

func mkCfg(svcs ...*config.Service) *config.Config {
	m := make(map[string]*config.Service, len(svcs))
	for _, s := range svcs {
		m[s.Name] = s
	}
	return &config.Config{Version: 1, Services: m}
}

// --- executable -------------------------------------------------------------

func TestExecutable_PassesWhenFileExists(t *testing.T) {
	dir := t.TempDir()
	bin := makeExe(t, dir, "ok")
	cfg := mkCfg(mkSvc("a", bin))

	d := &Doctor{LaunchCtl: &fakeLaunchctl{}, Op: &fakeOp{}, LaunchAgentsDir: t.TempDir(), InstallID: docTestInstallID}
	r := d.Run(context.Background(), cfg, nil)

	got := findResults(r, "a", "executable")
	if len(got) != 1 || got[0].Status != StatusPass {
		t.Errorf("executable not pass: %+v", got)
	}
}

func TestExecutable_FailsOnMissing(t *testing.T) {
	cfg := mkCfg(mkSvc("a", "/no/such/binary"))
	d := newDoc(t)
	r := d.Run(context.Background(), cfg, nil)

	got := findResults(r, "a", "executable")
	if len(got) != 1 || got[0].Status != StatusFail {
		t.Errorf("executable not fail: %+v", got)
	}
}

func TestExecutable_FailsOnNonExecutable(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "not-exec")
	if err := os.WriteFile(p, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := mkCfg(mkSvc("a", p))

	d := newDoc(t)
	r := d.Run(context.Background(), cfg, nil)
	got := findResults(r, "a", "executable")
	if len(got) != 1 || got[0].Status != StatusFail {
		t.Errorf("executable not fail: %+v", got)
	}
	if !strings.Contains(got[0].Detail, "not executable") {
		t.Errorf("detail = %q", got[0].Detail)
	}
}

// --- workingDirectory -------------------------------------------------------

func TestWorkingDirectory_SkipWhenUnset(t *testing.T) {
	cfg := mkCfg(mkSvc("a", "/bin/echo"))
	d := newDoc(t)
	r := d.Run(context.Background(), cfg, nil)

	got := findResults(r, "a", "workingDirectory")
	if len(got) != 1 || got[0].Status != StatusSkip {
		t.Errorf("workingDirectory should skip when unset: %+v", got)
	}
}

func TestWorkingDirectory_PassExist_FailMissing(t *testing.T) {
	dir := t.TempDir()
	good := mkSvc("good", "/bin/echo")
	good.WorkingDirectory = dir
	bad := mkSvc("bad", "/bin/echo")
	bad.WorkingDirectory = "/no/such/dir"

	cfg := mkCfg(good, bad)
	d := newDoc(t)
	r := d.Run(context.Background(), cfg, nil)

	if findResults(r, "good", "workingDirectory")[0].Status != StatusPass {
		t.Errorf("good workingDirectory not pass")
	}
	if findResults(r, "bad", "workingDirectory")[0].Status != StatusFail {
		t.Errorf("bad workingDirectory not fail")
	}
}

// --- logDir -----------------------------------------------------------------

func TestLogDir_SkipWhenNoLogs(t *testing.T) {
	cfg := mkCfg(mkSvc("a", "/bin/echo"))
	d := newDoc(t)
	r := d.Run(context.Background(), cfg, nil)

	got := findResults(r, "a", "logDir")
	if len(got) != 1 || got[0].Status != StatusSkip {
		t.Errorf("logDir should skip when no logs declared: %+v", got)
	}
}

func TestLogDir_PassExist_FailMissing(t *testing.T) {
	tmp := t.TempDir()
	exists := filepath.Join(tmp, "logs")
	_ = os.MkdirAll(exists, 0o755)

	a := mkSvc("a", "/bin/echo")
	a.Logs = &config.Logs{
		Stdout: filepath.Join(exists, "out.log"),
		Stderr: "/no/such/dir/err.log",
	}
	cfg := mkCfg(a)
	d := newDoc(t)
	r := d.Run(context.Background(), cfg, nil)

	if findResults(r, "a", "logDir.stdout")[0].Status != StatusPass {
		t.Errorf("logDir.stdout should pass")
	}
	if findResults(r, "a", "logDir.stderr")[0].Status != StatusFail {
		t.Errorf("logDir.stderr should fail")
	}
}

// --- opAuth + opResolves ----------------------------------------------------

func TestOpAuth_SkipsWhenNoSecrets(t *testing.T) {
	cfg := mkCfg(mkSvc("a", "/bin/echo"))
	d := newDoc(t)
	r := d.Run(context.Background(), cfg, nil)

	for _, x := range r.Results {
		if x.Check == "opAuth" {
			t.Errorf("opAuth should not appear when no service has secrets: %+v", x)
		}
	}
}

func TestOpAuth_FailShortCircuitsOpResolves(t *testing.T) {
	a := mkSvc("a", "/bin/echo")
	a.HasSecrets = true
	a.SecretRefs = map[string]string{"X": "op://v/i/f"}
	cfg := mkCfg(a)

	d := newDoc(t)
	d.Op = &fakeOp{whoamiErr: errors.New("not signed in")}
	r := d.Run(context.Background(), cfg, nil)

	auth := findGlobal(r, "opAuth")
	if auth == nil || auth.Status != StatusFail {
		t.Errorf("opAuth should fail")
	}
	resolves := findResults(r, "a", "opResolves")
	if len(resolves) != 1 || resolves[0].Status != StatusSkip {
		t.Errorf("opResolves should skip when auth fails: %+v", resolves)
	}
}

func TestOpResolves_PassFail(t *testing.T) {
	a := mkSvc("a", "/bin/echo")
	a.HasSecrets = true
	a.SecretRefs = map[string]string{
		"OK":  "op://v/i/ok",
		"BAD": "op://v/i/bad",
	}
	cfg := mkCfg(a)

	d := newDoc(t)
	d.Op = &fakeOp{
		readErr: map[string]error{"op://v/i/bad": errors.New("not found")},
	}
	r := d.Run(context.Background(), cfg, nil)

	if findResults(r, "a", "opResolves.OK")[0].Status != StatusPass {
		t.Errorf("opResolves.OK should pass")
	}
	if findResults(r, "a", "opResolves.BAD")[0].Status != StatusFail {
		t.Errorf("opResolves.BAD should fail")
	}
}

// Each identity a service with secrets uses gets its own auth probe; a
// failed one skips only its own services' op:// checks, and each Read runs
// under its service's identity.
func TestOpAuth_PerIdentity(t *testing.T) {
	a := mkSvc("a", "/bin/echo")
	a.HasSecrets = true
	a.SecretRefs = map[string]string{"X": "op://v/i/a"}
	b := mkSvc("b", "/bin/echo")
	b.HasSecrets = true
	b.OpchainIdentity = "assistant"
	b.SecretRefs = map[string]string{"Y": "op://v/i/b"}
	c := mkSvc("c", "/bin/echo")
	c.HasSecrets = true
	c.OpchainIdentity = "other"
	c.SecretRefs = map[string]string{"Z": "op://v/i/c"}
	cfg := mkCfg(a, b, c)

	d := newDoc(t)
	op := &fakeOp{whoamiErrOf: map[string]error{"other": errors.New("no such identity")}}
	d.Op = op
	r := d.Run(context.Background(), cfg, nil)

	if got := strings.Join(op.whoamis, ","); got != ",assistant,other" {
		t.Errorf("whoami identities = %q, want one probe each, sorted", got)
	}
	for check, want := range map[string]Status{"opAuth": StatusPass, "opAuth.assistant": StatusPass, "opAuth.other": StatusFail} {
		if got := findGlobal(r, check); got == nil || got.Status != want {
			t.Errorf("%s = %+v, want %s", check, got, want)
		}
	}
	if findResults(r, "a", "opResolves.X")[0].Status != StatusPass {
		t.Errorf("a's opResolves.X should pass")
	}
	if findResults(r, "b", "opResolves.Y")[0].Status != StatusPass {
		t.Errorf("b's opResolves.Y should pass")
	}
	if res := findResults(r, "c", "opResolves"); len(res) != 1 || res[0].Status != StatusSkip {
		t.Errorf("c's opResolves should skip when its identity's auth fails: %+v", res)
	}
	if got := strings.Join(op.reads, ","); got != " op://v/i/a,assistant op://v/i/b" {
		t.Errorf("reads = %q, want each under its service's identity", got)
	}
}

// --- plistValid + installedPlist + labelVisible ----------------------------

func TestPlistValid_PassForNormalService(t *testing.T) {
	cfg := mkCfg(mkSvc("a", "/bin/echo"))
	d := newDoc(t)
	r := d.Run(context.Background(), cfg, nil)
	if findResults(r, "a", "plistValid")[0].Status != StatusPass {
		t.Errorf("plistValid should pass")
	}
}

func TestInstalledPlist_SkipWhenAbsent_PassWhenPresent(t *testing.T) {
	laDir := t.TempDir()
	svc := mkSvc("a", "/bin/echo")
	cfg := mkCfg(svc)

	d := newDoc(t)
	d.LaunchAgentsDir = laDir
	r := d.Run(context.Background(), cfg, nil)
	if findResults(r, "a", "installedPlist")[0].Status != StatusSkip {
		t.Errorf("installedPlist should skip when absent")
	}

	// Install a managed plist.
	rendered, _ := plist.Render(svc, docTestInstallID, "")
	_ = os.WriteFile(filepath.Join(laDir, svc.Label+".plist"), rendered, 0o644)

	r = d.Run(context.Background(), cfg, nil)
	if findResults(r, "a", "installedPlist")[0].Status != StatusPass {
		t.Errorf("installedPlist should pass when managed plist installed")
	}
}

func TestInstalledPlist_FailOnInstallIDMismatch(t *testing.T) {
	laDir := t.TempDir()
	svc := mkSvc("a", "/bin/echo")
	cfg := mkCfg(svc)

	rendered, _ := plist.Render(svc, "ffffffff-ffff-4fff-8fff-ffffffffffff", "")
	_ = os.WriteFile(filepath.Join(laDir, svc.Label+".plist"), rendered, 0o644)

	d := newDoc(t)
	d.LaunchAgentsDir = laDir
	r := d.Run(context.Background(), cfg, nil)
	got := findResults(r, "a", "installedPlist")
	if got[0].Status != StatusFail {
		t.Errorf("installedPlist should fail on install id mismatch")
	}
}

func TestLabelVisible_LoadedFailNotLoaded(t *testing.T) {
	laDir := t.TempDir()
	svc := mkSvc("a", "/bin/echo")
	cfg := mkCfg(svc)
	rendered, _ := plist.Render(svc, docTestInstallID, "")
	_ = os.WriteFile(filepath.Join(laDir, svc.Label+".plist"), rendered, 0o644)

	d := newDoc(t)
	d.LaunchAgentsDir = laDir

	// Loaded → pass
	d.LaunchCtl = &fakeLaunchctl{results: map[string]struct {
		state launchctl.LoadedState
		err   error
	}{svc.Label: {state: launchctl.StateLoaded}}}
	r := d.Run(context.Background(), cfg, nil)
	if findResults(r, "a", "labelVisible")[0].Status != StatusPass {
		t.Errorf("labelVisible should pass when loaded")
	}

	// Not loaded → fail
	d.LaunchCtl = &fakeLaunchctl{results: map[string]struct {
		state launchctl.LoadedState
		err   error
	}{svc.Label: {state: launchctl.StateNotLoaded}}}
	r = d.Run(context.Background(), cfg, nil)
	if findResults(r, "a", "labelVisible")[0].Status != StatusFail {
		t.Errorf("labelVisible should fail when not loaded")
	}
}

// --- healthCommand ----------------------------------------------------------

func TestHealth_SkipWhenUnset(t *testing.T) {
	cfg := mkCfg(mkSvc("a", "/bin/echo"))
	d := newDoc(t)
	r := d.Run(context.Background(), cfg, nil)
	if findResults(r, "a", "healthCommand")[0].Status != StatusSkip {
		t.Errorf("healthCommand should skip when unset")
	}
}

func TestHealth_PassFail(t *testing.T) {
	good := mkSvc("good", "/bin/echo")
	good.Health = &config.Health{Command: "true", TimeoutSeconds: 5}
	bad := mkSvc("bad", "/bin/echo")
	bad.Health = &config.Health{Command: "false", TimeoutSeconds: 5}

	cfg := mkCfg(good, bad)
	d := newDoc(t)
	r := d.Run(context.Background(), cfg, nil)

	if findResults(r, "good", "healthCommand")[0].Status != StatusPass {
		t.Errorf("good health should pass")
	}
	if findResults(r, "bad", "healthCommand")[0].Status != StatusFail {
		t.Errorf("bad health should fail")
	}
}

// --- helpers ---------------------------------------------------------------

func newDoc(t *testing.T) *Doctor {
	t.Helper()
	return &Doctor{
		LaunchAgentsDir: t.TempDir(),
		InstallID:       docTestInstallID,
		LaunchCtl:       &fakeLaunchctl{},
		Op:              &fakeOp{},
	}
}

func findGlobal(r *Report, check string) *CheckResult {
	for i := range r.Results {
		if r.Results[i].Service == "" && r.Results[i].Check == check {
			return &r.Results[i]
		}
	}
	return nil
}
