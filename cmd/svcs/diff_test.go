package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dungle-scrubs/svcs-macos/internal/config"
	"github.com/dungle-scrubs/svcs-macos/internal/plist"
	"github.com/dungle-scrubs/svcs-macos/internal/reconcile"
	"github.com/dungle-scrubs/svcs-macos/internal/redact"
)

const diffTestInstallID = "11111111-2222-4333-8444-555555555555"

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

func noWrapperPath(*config.Service) string { return "" }

func TestRenderDiffs_Missing(t *testing.T) {
	dir := t.TempDir()
	svc := mkSvc("hello", "/bin/echo")
	cfg := mkCfg(svc)

	records, err := renderDiffs(cfg, diffTestInstallID, dir, noWrapperPath, reconcile.Options{})
	if err != nil {
		t.Fatalf("renderDiffs: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("len=%d", len(records))
	}
	if records[0].Status != diffMissing {
		t.Errorf("Status = %v, want missing", records[0].Status)
	}
	if !strings.Contains(records[0].UnifiedDiff, "com.svcs.hello") {
		t.Errorf("missing diff should mention the desired plist content")
	}
}

func TestRenderDiffs_Match(t *testing.T) {
	dir := t.TempDir()
	svc := mkSvc("hello", "/bin/echo")
	cfg := mkCfg(svc)

	desired, err := plist.Render(svc, diffTestInstallID, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, svc.Label+".plist"), desired, 0o644); err != nil {
		t.Fatal(err)
	}

	records, err := renderDiffs(cfg, diffTestInstallID, dir, noWrapperPath, reconcile.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if records[0].Status != diffMatch {
		t.Errorf("Status = %v, want match", records[0].Status)
	}
	if records[0].UnifiedDiff != "" {
		t.Errorf("match should produce no diff text, got %q", records[0].UnifiedDiff)
	}
}

func TestRenderDiffs_Differs(t *testing.T) {
	dir := t.TempDir()
	svc := mkSvc("hello", "/bin/echo")
	cfg := mkCfg(svc)

	stale := *svc
	stale.Args = []string{"old-arg"}
	staleBytes, err := plist.Render(&stale, diffTestInstallID, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, svc.Label+".plist"), staleBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	records, err := renderDiffs(cfg, diffTestInstallID, dir, noWrapperPath, reconcile.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if records[0].Status != diffDiffers {
		t.Errorf("Status = %v, want differs", records[0].Status)
	}
	if !strings.Contains(records[0].UnifiedDiff, "old-arg") {
		t.Errorf("diff text should mention removed arg")
	}
}

// Multi-service: filter by --service.
func TestRenderDiffs_OnlyFilter(t *testing.T) {
	dir := t.TempDir()
	a := mkSvc("a", "/bin/echo")
	b := mkSvc("b", "/bin/echo")
	cfg := mkCfg(a, b)

	records, err := renderDiffs(cfg, diffTestInstallID, dir, noWrapperPath, reconcile.Options{OnlyService: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 {
		t.Fatalf("expected 1 record (only b), got %d", len(records))
	}
	if records[0].Name != "b" {
		t.Errorf("Name = %q, want b", records[0].Name)
	}
}

// op:// references in diff output must be redacted (D-009).
// Build a desired plist that has no env (op:// would be excluded by plist.Render),
// but install a bogus plist that DOES contain op:// to simulate a leak source.
func TestRenderDiffs_RedactsOpRefsInDiffText(t *testing.T) {
	dir := t.TempDir()
	svc := mkSvc("leaky", "/bin/echo")
	cfg := mkCfg(svc)

	bogus := []byte(`<?xml version="1.0"?><plist><dict>
<key>com.svcs.managed</key><true/>
<key>com.svcs.installID</key><string>` + diffTestInstallID + `</string>
<key>X</key><string>op://Vault/item/field</string></dict></plist>` + "\n")
	if err := os.WriteFile(filepath.Join(dir, svc.Label+".plist"), bogus, 0o644); err != nil {
		t.Fatal(err)
	}

	records, err := renderDiffs(cfg, diffTestInstallID, dir, noWrapperPath, reconcile.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if records[0].Status != diffDiffers {
		t.Fatalf("Status = %v, want differs", records[0].Status)
	}
	if strings.Contains(records[0].UnifiedDiff, "op://Vault/item/field") {
		t.Errorf("diff text contains the bare op:// reference; redaction failed:\n%s", records[0].UnifiedDiff)
	}
	if !strings.Contains(records[0].UnifiedDiff, redact.Placeholder) {
		t.Errorf("diff text missing redaction placeholder")
	}
}
