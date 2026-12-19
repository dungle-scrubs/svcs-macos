package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/dungle-scrubs/svcs-macos/internal/config"
	"github.com/dungle-scrubs/svcs-macos/internal/launchctl"
)

// stubPrinter is a launchctl Print stub keyed by label.
type stubPrinter struct {
	results map[string]struct {
		state launchctl.LoadedState
		err   error
	}
}

func (s *stubPrinter) Print(_ context.Context, label string) (launchctl.LoadedState, []byte, error) {
	r, ok := s.results[label]
	if !ok {
		return 0, nil, errors.New("stubPrinter: no result for " + label)
	}
	return r.state, nil, r.err
}

func TestBuildStatuses_AllStates(t *testing.T) {
	dir := t.TempDir()

	loadedSvc := mkSvc("loaded", "/bin/echo")
	missingSvc := mkSvc("missing", "/bin/echo")
	notLoadedSvc := mkSvc("not-loaded", "/bin/echo")
	errSvc := mkSvc("errored", "/bin/echo")
	cfg := mkCfg(loadedSvc, missingSvc, notLoadedSvc, errSvc)

	// Two of the four have plist files on disk.
	for _, s := range []string{loadedSvc.Label, notLoadedSvc.Label, errSvc.Label} {
		if err := os.WriteFile(filepath.Join(dir, s+".plist"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	stub := &stubPrinter{results: map[string]struct {
		state launchctl.LoadedState
		err   error
	}{
		loadedSvc.Label:    {state: launchctl.StateLoaded},
		missingSvc.Label:   {state: launchctl.StateNotLoaded},
		notLoadedSvc.Label: {state: launchctl.StateNotLoaded},
		errSvc.Label:       {err: errors.New("boom")},
	}}

	records, err := buildStatuses(context.Background(), cfg, dir, stub, "")
	if err != nil {
		t.Fatalf("buildStatuses: %v", err)
	}
	if len(records) != 4 {
		t.Fatalf("len = %d, want 4", len(records))
	}
	got := map[string]statusRecord{}
	for _, r := range records {
		got[r.Name] = r
	}
	if got["loaded"].File != filePresent || got["loaded"].Loaded != loadedYes {
		t.Errorf("loaded = %+v", got["loaded"])
	}
	if got["missing"].File != fileAbsent || got["missing"].Loaded != loadedNo {
		t.Errorf("missing = %+v", got["missing"])
	}
	if got["not-loaded"].File != filePresent || got["not-loaded"].Loaded != loadedNo {
		t.Errorf("not-loaded = %+v", got["not-loaded"])
	}
	if got["errored"].File != filePresent || got["errored"].Loaded != loadedUnknown {
		t.Errorf("errored = %+v", got["errored"])
	}
	for name, record := range got {
		if record.Health != healthNotConfigured {
			t.Errorf("%s health = %v, want not configured", name, record.Health)
		}
	}
}

func TestBuildStatuses_FilterByName(t *testing.T) {
	dir := t.TempDir()
	cfg := mkCfg(mkSvc("a", "/bin/echo"), mkSvc("b", "/bin/echo"))
	stub := &stubPrinter{results: map[string]struct {
		state launchctl.LoadedState
		err   error
	}{
		"com.svcs.a": {state: launchctl.StateLoaded},
		"com.svcs.b": {state: launchctl.StateLoaded},
	}}

	records, err := buildStatuses(context.Background(), cfg, dir, stub, "b")
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].Name != "b" {
		t.Errorf("expected only b, got %v", records)
	}
}

func TestBuildStatuses_UnknownService(t *testing.T) {
	cfg := mkCfg(mkSvc("a", "/bin/echo"))
	stub := &stubPrinter{}
	_, err := buildStatuses(context.Background(), cfg, t.TempDir(), stub, "missing")
	if err == nil {
		t.Fatal("expected error for unknown service filter")
	}
}

func TestBuildStatuses_HealthStates(t *testing.T) {
	dir := t.TempDir()
	okSvc := mkSvc("ok", "/bin/echo")
	okSvc.Health = &config.Health{Command: "true", TimeoutSeconds: 5}
	failSvc := mkSvc("fail", "/bin/echo")
	failSvc.Health = &config.Health{Command: "false", TimeoutSeconds: 5}
	unknownSvc := mkSvc("unknown", "/bin/echo")
	unknownSvc.Health = &config.Health{Command: "sleep 1", TimeoutSeconds: 0.01}
	cfg := mkCfg(okSvc, failSvc, unknownSvc)

	for _, s := range []*config.Service{okSvc, failSvc, unknownSvc} {
		if err := os.WriteFile(filepath.Join(dir, s.Label+".plist"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	stub := &stubPrinter{results: map[string]struct {
		state launchctl.LoadedState
		err   error
	}{
		okSvc.Label:      {state: launchctl.StateLoaded},
		failSvc.Label:    {state: launchctl.StateLoaded},
		unknownSvc.Label: {state: launchctl.StateLoaded},
	}}

	records, err := buildStatuses(context.Background(), cfg, dir, stub, "")
	if err != nil {
		t.Fatalf("buildStatuses: %v", err)
	}
	got := map[string]statusRecord{}
	for _, r := range records {
		got[r.Name] = r
	}
	if got["ok"].Health != healthOK {
		t.Errorf("ok health = %v", got["ok"].Health)
	}
	if got["fail"].Health != healthFail {
		t.Errorf("fail health = %v", got["fail"].Health)
	}
	if got["unknown"].Health != healthUnknown {
		t.Errorf("unknown health = %v", got["unknown"].Health)
	}
}
