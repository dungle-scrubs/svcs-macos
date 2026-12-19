// Owns: JSON status contract tests; does NOT own: live launchctl state.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/dungle-scrubs/svcs-macos/internal/config"
	"github.com/dungle-scrubs/svcs-macos/internal/fragments"
	"github.com/dungle-scrubs/svcs-macos/internal/launchctl"
)

type statusFixtureRunner struct {
	dir string
}

func (r statusFixtureRunner) Run(_ context.Context, name string, args ...string) (launchctl.RunResult, error) {
	if name != "launchctl" || len(args) != 2 || args[0] != "print" {
		return launchctl.RunResult{}, fmt.Errorf("unexpected invocation: %s %v", name, args)
	}
	service := strings.TrimPrefix(filepath.Base(args[1]), "com.svcs.")
	if service == "missing" {
		return launchctl.RunResult{ExitCode: 113, Stderr: []byte("Could not find service")}, nil
	}
	b, err := os.ReadFile(filepath.Join(r.dir, service+".print"))
	return launchctl.RunResult{Stdout: b}, err
}

func statusFixtureContext(t *testing.T) (*runCtx, string) {
	t.Helper()
	dir, err := filepath.Abs("testdata/status-json")
	if err != nil {
		t.Fatal(err)
	}
	load, err := fragments.LoadDir(filepath.Join(dir, "fragments"))
	if err != nil || len(load.Invalid) != 0 {
		t.Fatalf("load fixture: %v, %+v", err, load)
	}
	laDir := t.TempDir()
	for name, svc := range load.Config.Services {
		if name != "missing" {
			if err := os.WriteFile(filepath.Join(laDir, svc.Label+".plist"), []byte("fixture"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	return &runCtx{Load: load, Config: load.Config, LaunchAgentsDir: laDir,
		LaunchCtl: launchctl.NewWithRunner(501, statusFixtureRunner{dir: dir})}, dir
}

func statusTestCommand(load func(*cobra.Command) (*runCtx, error)) *cobra.Command {
	root := newRootCmd()
	status, _, _ := root.Find([]string{"status"})
	root.RemoveCommand(status)
	root.AddCommand(newStatusCmdWithLoader(load))
	return root
}

func TestStatusJSONGolden(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"all", []string{"--json"}},
		{"single", []string{"schedule", "--json"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rc, dir := statusFixtureContext(t)
			cmd := statusTestCommand(func(*cobra.Command) (*runCtx, error) { return rc, nil })
			var stdout, stderr bytes.Buffer
			cmd.SetOut(&stdout)
			cmd.SetErr(&stderr)
			cmd.SetArgs(append([]string{"status"}, tc.args...))
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			if stderr.Len() != 0 {
				t.Fatalf("unexpected diagnostics: %s", &stderr)
			}
			var report statusJSONReport
			if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
				t.Fatal(err)
			}
			for _, svc := range report.Services {
				if svc.Fragment != filepath.Join(dir, "fragments/services.yaml") {
					t.Errorf("source path = %q", svc.Fragment)
				}
				if _, err := time.Parse(time.RFC3339, svc.CheckedAt); err != nil {
					t.Errorf("checkedAt: %v", err)
				}
			}
			got := strings.ReplaceAll(stdout.String(), dir, "<fixtures>")
			got = regexp.MustCompile(`"checkedAt": "[^"]+"`).ReplaceAllString(got, `"checkedAt": "2026-12-03T12:00:00Z"`)
			want, err := os.ReadFile(filepath.Join(dir, tc.name+".golden.json"))
			if err != nil {
				t.Fatal(err)
			}
			if got != string(want) {
				t.Fatalf("JSON mismatch\ngot:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

func TestStatusJSONReadErrors(t *testing.T) {
	for _, cause := range []string{"load", "unknown", "launchctl", "malformed", "stat", "invalid", "duplicate", "raw"} {
		t.Run(cause, func(t *testing.T) {
			rc, _ := statusFixtureContext(t)
			args := []string{"--json"}
			var loadErr error
			switch cause {
			case "load":
				loadErr = errors.New("cannot read fragments")
			case "unknown":
				args = append(args, "unknown")
			case "launchctl":
				rc.LaunchCtl = launchctl.NewWithRunner(501, statusFixtureRunner{dir: t.TempDir()})
			case "malformed":
				dir := t.TempDir()
				if err := os.WriteFile(filepath.Join(dir, "crashed.print"), []byte("unrecognized output"), 0o600); err != nil {
					t.Fatal(err)
				}
				rc.LaunchCtl = launchctl.NewWithRunner(501, statusFixtureRunner{dir: dir})
			case "stat":
				rc.LaunchAgentsDir = filepath.Join(rc.LaunchAgentsDir, "not-a-directory")
				if err := os.WriteFile(rc.LaunchAgentsDir, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			case "invalid":
				rc.Load.Invalid = []fragments.InvalidFragment{{Fragment: "broken", Err: errors.New("invalid config")}}
			case "duplicate":
				rc.Load.Duplicates = []fragments.DuplicateService{{Name: "daemon", Fragments: []string{"a", "b"}}}
			case "raw":
				args = append(args, "--raw", "daemon")
			}
			cmd := statusTestCommand(func(*cobra.Command) (*runCtx, error) { return rc, loadErr })
			var stdout, stderr bytes.Buffer
			cmd.SetOut(&stdout)
			cmd.SetErr(&stderr)
			cmd.SetArgs(append([]string{"status"}, args...))
			if err := cmd.Execute(); err == nil {
				t.Fatal("expected failure to read status")
			}
			var failure statusJSONError
			if err := json.Unmarshal(stdout.Bytes(), &failure); err != nil {
				t.Fatalf("error document: %v, output %s", err, &stdout)
			}
			if failure.Version != 1 || failure.Error.Code != "status-read" || failure.Error.Message == "" {
				t.Fatalf("error document = %+v", failure)
			}
		})
	}
}

func TestStatusJSONReadOnlyEmpty(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cmd := newRootCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"status", "--json", "--fragments", t.TempDir()})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(stdout.String()) != "{\n  \"version\": 1,\n  \"services\": []\n}" {
		t.Fatalf("empty report = %s", &stdout)
	}
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 0 {
		t.Fatalf("status mutated home: %v, %v", entries, err)
	}
}

func TestStatusHealthConcurrency(t *testing.T) {
	cfg := &config.Config{Services: map[string]*config.Service{}}
	records := make([]statusJSONService, 12)
	for i := range records {
		name := fmt.Sprintf("svc-%d", i)
		records[i].Name = name
		cfg.Services[name] = &config.Service{Name: name}
	}
	var active, peak atomic.Int32
	started := make(chan struct{}, len(records))
	release := make(chan struct{})
	done := make(chan struct{})
	check := func(context.Context, *config.Service) healthDisplay {
		n := active.Add(1)
		for old := peak.Load(); n > old && !peak.CompareAndSwap(old, n); old = peak.Load() {
		}
		started <- struct{}{}
		<-release
		active.Add(-1)
		return healthOK
	}
	go func() {
		collectStatusHealth(context.Background(), cfg, records, check, time.Now)
		close(done)
	}()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for range 4 {
		select {
		case <-started:
		case <-timer.C:
			close(release)
			<-done
			t.Fatal("health commands did not run concurrently")
		}
	}
	close(release)
	<-done
	if peak.Load() != 4 {
		t.Fatalf("peak health concurrency = %d, want 4", peak.Load())
	}
	for _, r := range records {
		if r.Health != "ok" || r.CheckedAt == "" {
			t.Fatalf("incomplete health record: %+v", r)
		}
	}
}

func TestStatusJSONHealthTimeout(t *testing.T) {
	svc := mkSvc("timeout", "/bin/echo")
	svc.Health = &config.Health{Command: "exec sleep 10", TimeoutSeconds: 0.01}
	records := []statusJSONService{{Name: svc.Name}}
	collectStatusHealth(context.Background(), mkCfg(svc), records, runHealthStatus, time.Now)
	if records[0].Health != "fail" {
		t.Fatalf("timeout health = %s", records[0].Health)
	}
}
