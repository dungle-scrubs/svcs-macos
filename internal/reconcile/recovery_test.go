// Owns replacement and retry tests with a fake launchctl. Never runs jobs.
package reconcile

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dungle-scrubs/svcs-macos/internal/config"
	"github.com/dungle-scrubs/svcs-macos/internal/wrapper"
)

func TestReplacementFailureRecovery(t *testing.T) {
	for _, tc := range []struct {
		name                            string
		daemon, failRecovery, scheduled bool
	}{
		{"daemon wrapper only", true, false, false}, {"recovery failure", true, true, false}, {"one shot", false, false, false}, {"scheduled", true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx, runner := newPruneFixture(t)
			g := &wrapper.Generator{Dir: filepath.Join(fx.stDir, "wrappers")}
			fx.apply.WrapperGen = g
			s := fragService("jobs", "demo", "/bin/sh")
			s.HasSecrets = true
			s.SecretRefs = map[string]string{"REF": "op://example/fixture/field"}
			s.KeepAlive = tc.daemon
			if tc.scheduled {
				s.Schedule = &config.Schedule{Hour: new(int)}
			}
			run := func() *ServiceResult {
				t.Helper()
				res, err := fx.apply.Run(context.Background(), mkConfig(s), Options{})
				if err != nil {
					t.Fatal(err)
				}
				return res.Services[s.Name]
			}
			if got := run(); got.Status != StatusApplied {
				t.Fatal(got)
			}
			read := func(path string) []byte {
				t.Helper()
				b, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				return b
			}
			oldScript, oldJob := read(g.Path(s)), read(fx.plistPath(s))
			s.Args = []string{"new"}
			if tc.failRecovery || !tc.daemon || tc.scheduled {
				s.ProcessType = "Background"
			}
			attempts := 0
			fx.runner.bootstrap = func(path string) (int, string) {
				attempts++
				if attempts == 1 || tc.failRecovery {
					return 64, "fixture rejection"
				}
				return runner.bootstrap(path)
			}
			got := run()
			if got.Status != StatusFailed || got.Error == nil || !strings.Contains(got.Error.Error(), "fixture rejection") || !strings.Contains(got.Reason, "restored") {
				t.Fatalf("missing failure details: %+v", got)
			}
			if !bytes.Equal(oldScript, read(g.Path(s))) || !bytes.Equal(oldJob, read(fx.plistPath(s))) {
				t.Fatal("previous files not restored")
			}
			shouldReload := tc.daemon && !tc.scheduled
			if (attempts == 2) != shouldReload || runner.loaded[s.Label] != (shouldReload && !tc.failRecovery) {
				t.Fatalf("attempts=%d, loaded=%v", attempts, runner.loaded)
			}
			if tc.failRecovery && !strings.Contains(got.Error.Error(), "reload previous job") {
				t.Fatal(got.Error)
			}
			fx.runner.bootstrap = runner.bootstrap
			if got := run(); got.Status != StatusApplied || !runner.loaded[s.Label] || bytes.Equal(oldScript, read(g.Path(s))) {
				t.Fatalf("retry failed: %+v", got)
			}
			if got := run(); got.Status != StatusUnchanged {
				t.Fatal(got)
			}
		})
	}
}

func TestScheduleApplyNeverKickstarts(t *testing.T) {
	fx, r := newPruneFixture(t)
	s := fragService("jobs", "timer", "/bin/echo")
	s.RunAtLoad = false
	s.Schedule = &config.Schedule{Hour: new(int)}
	for _, force := range []bool{false, false, true} {
		res, err := fx.apply.Run(context.Background(), mkConfig(s), Options{Force: force})
		if err != nil || res.AppliedCount() != 1 || slices.Contains(r.verbsFor(s.Label), "kickstart") {
			t.Fatalf("force=%v err=%v calls=%v", force, err, r.calls)
		}
		*s.Schedule.Hour = 5
	}
	if err := fx.apply.Restart(context.Background(), s.Label); err != nil || !slices.Contains(r.verbsFor(s.Label), "kickstart") {
		t.Fatalf("explicit restart: err=%v calls=%v", err, r.calls)
	}
}

func TestMissingLogDirectoryPreservesJob(t *testing.T) {
	fx, r := newPruneFixture(t)
	fx.apply.Prechecker = FSPrechecker{}
	s := fragService("jobs", "logs", "/bin/echo")
	fx.writeRendered(s)
	r.loaded[s.Label] = true
	s.Logs = &config.Logs{Stderr: filepath.Join(fx.dir, "absent", "out.log")}
	res, err := fx.apply.Run(context.Background(), mkConfig(s), Options{})
	if err != nil || res.FailedCount() != 1 || !strings.Contains(res.Services[s.Name].Reason, "log directory") || len(r.calls) > 0 {
		t.Fatalf("precheck failed to preserve job: %+v %v %v", res, err, r.calls)
	}
}

func TestFailedBootstrapWithLoadedLabelKeepsNewFiles(t *testing.T) {
	fx, runner := newPruneFixture(t)
	s := fragService("jobs", "demo", "/bin/sh")
	s.KeepAlive = true
	fx.writeRendered(s)
	runner.loaded[s.Label] = true
	s.Command = "/bin/echo"
	fx.runner.bootstrap = func(path string) (int, string) {
		runner.bootstrap(path)
		return 64, "fixture failure after loading"
	}
	res, err := fx.apply.Run(context.Background(), mkConfig(s), Options{})
	if err != nil {
		t.Fatal(err)
	}
	got := res.Services[s.Name]
	if got.Status != StatusFailed || !strings.Contains(got.Reason, "label still loaded") || got.Error == nil || !strings.Contains(got.Error.Error(), "fixture failure") {
		t.Fatalf("missing load state or failure: %+v", got)
	}
	if calls := runner.verbsFor(s.Label); !slices.Equal(calls, []string{"bootout", "print", "bootstrap", "print"}) {
		t.Fatalf("unexpected recovery: %v", calls)
	}
	data, err := os.ReadFile(fx.plistPath(s))
	if err != nil || !bytes.Contains(data, []byte(s.Command)) || !runner.loaded[s.Label] {
		t.Fatalf("replacement must stay installed and loaded: %v", err)
	}
}
