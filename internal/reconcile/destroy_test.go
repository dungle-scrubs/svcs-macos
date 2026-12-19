package reconcile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dungle-scrubs/svcs-macos/internal/config"
	"github.com/dungle-scrubs/svcs-macos/internal/launchctl"
	"github.com/dungle-scrubs/svcs-macos/internal/marker"
	"github.com/dungle-scrubs/svcs-macos/internal/plist"
)

// destroyFixture extends the apply fixture with a dirCheckers helper for
// asserting wrapper-file presence/absence. Reuses the same fixture struct
// and constructors from apply_test.go.

func TestDestroy_NoPlistOnDisk(t *testing.T) {
	fx := newFixture(t)
	svc := mkService("hello", "/bin/echo")

	_, err := fx.apply.Destroy(context.Background(), svc)
	if err == nil {
		t.Fatal("expected error when plist not on disk")
	}
	if !strings.Contains(err.Error(), "plist") {
		t.Errorf("err = %q, expected mention of plist", err)
	}
}

func TestDestroy_RefusesNonMarkerPlist(t *testing.T) {
	fx := newFixture(t)
	svc := mkService("hello", "/bin/echo")

	handrolled := `<?xml version="1.0"?><plist version="1.0"><dict>
<key>Label</key><string>com.svcs.hello</string>
</dict></plist>`
	if err := os.WriteFile(fx.plistPath(svc), []byte(handrolled), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := fx.apply.Destroy(context.Background(), svc)
	if err == nil {
		t.Fatal("expected error refusing unmanaged plist")
	}
	if !errors.Is(err, marker.ErrNotManaged) {
		t.Errorf("err = %v, want ErrNotManaged", err)
	}
	// Plist must remain.
	if _, statErr := os.Stat(fx.plistPath(svc)); statErr != nil {
		t.Errorf("plist removed despite refusal: %v", statErr)
	}
}

func TestDestroy_RefusesInstallIDMismatch(t *testing.T) {
	fx := newFixture(t)
	svc := mkService("hello", "/bin/echo")

	foreign, err := plist.Render(svc, "ffffffff-ffff-4fff-8fff-ffffffffffff", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fx.plistPath(svc), foreign, 0o644); err != nil {
		t.Fatal(err)
	}

	_, err = fx.apply.Destroy(context.Background(), svc)
	if err == nil {
		t.Fatal("expected error refusing foreign install-id plist")
	}
	if !errors.Is(err, marker.ErrInstallIDMismatch) {
		t.Errorf("err = %v, want ErrInstallIDMismatch", err)
	}
	if _, statErr := os.Stat(fx.plistPath(svc)); statErr != nil {
		t.Errorf("plist removed despite refusal: %v", statErr)
	}
}

func TestDestroy_RefusesBootoutFailure(t *testing.T) {
	fx := newFixture(t)
	svc := mkService("hello", "/bin/echo")
	fx.writeRendered(svc)

	fx.runner.bootout = func(string) (int, string) {
		return 5, "permission denied"
	}

	_, err := fx.apply.Destroy(context.Background(), svc)
	if err == nil {
		t.Fatal("expected error when bootout fails non-not-loaded")
	}
	if !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("err = %q, expected propagation of stderr", err)
	}
	// Plist MUST remain after refused destroy (D-003).
	if _, statErr := os.Stat(fx.plistPath(svc)); statErr != nil {
		t.Errorf("plist removed despite bootout failure: %v", statErr)
	}
}

func TestDestroy_SucceedsWasLoaded(t *testing.T) {
	fx := newFixture(t)
	svc := mkService("hello", "/bin/echo")
	fx.writeRendered(svc)

	fx.runner.bootout = func(string) (int, string) { return 0, "" }

	res, err := fx.apply.Destroy(context.Background(), svc)
	if err != nil {
		t.Fatalf("Destroy: %v", err)
	}
	if res.BootoutOutcome != launchctl.BootoutSuccessWasLoaded {
		t.Errorf("BootoutOutcome = %v, want SuccessWasLoaded", res.BootoutOutcome)
	}
	if !res.PlistRemoved {
		t.Errorf("PlistRemoved = false, want true")
	}
	if _, statErr := os.Stat(fx.plistPath(svc)); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("plist still on disk: stat err = %v", statErr)
	}
}

func TestDestroy_SucceedsNotLoaded(t *testing.T) {
	fx := newFixture(t)
	svc := mkService("hello", "/bin/echo")
	fx.writeRendered(svc)

	fx.runner.bootout = func(string) (int, string) {
		return launchctl.BootoutExitNotLoaded, "Boot-out failed: 3: No such process"
	}

	res, err := fx.apply.Destroy(context.Background(), svc)
	if err != nil {
		t.Fatalf("Destroy: %v", err)
	}
	if res.BootoutOutcome != launchctl.BootoutSuccessNotLoaded {
		t.Errorf("BootoutOutcome = %v, want SuccessNotLoaded", res.BootoutOutcome)
	}
	if !res.PlistRemoved {
		t.Errorf("PlistRemoved = false, want true")
	}
}

func TestDestroy_DeletesWrapperWhenHasSecrets(t *testing.T) {
	fx := newFixture(t)
	wrapDir := filepath.Join(fx.stDir, "wrappers")
	wrapPath := filepath.Join(wrapDir, "secret.sh")
	if err := os.MkdirAll(wrapDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wrapPath, []byte("#!/usr/bin/env bash\necho stub"), 0o700); err != nil {
		t.Fatal(err)
	}
	fx.apply.WrapperGen = &fakeWrapperGen{path: wrapPath}

	svc := &config.Service{
		Name:       "secret",
		Label:      "com.svcs.secret",
		Command:    "/bin/true",
		RunAtLoad:  true,
		HasSecrets: true,
		SecretRefs: map[string]string{"X": "op://v/i/f"},
	}
	rendered, err := plist.Render(svc, fx.apply.InstallID, wrapPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fx.plistPath(svc), rendered, 0o644); err != nil {
		t.Fatal(err)
	}

	fx.runner.bootout = func(string) (int, string) { return 0, "" }

	res, err := fx.apply.Destroy(context.Background(), svc)
	if err != nil {
		t.Fatalf("Destroy: %v", err)
	}
	if !res.PlistRemoved {
		t.Errorf("PlistRemoved should be true")
	}
	if !res.WrapperRemoved {
		t.Errorf("WrapperRemoved should be true")
	}
	if _, err := os.Stat(wrapPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("wrapper file still on disk: %v", err)
	}
}

func TestDestroy_NoWrapperGen_NoSecretsService(t *testing.T) {
	fx := newFixture(t)
	svc := mkService("plain", "/bin/echo")
	fx.writeRendered(svc)
	fx.runner.bootout = func(string) (int, string) { return 0, "" }

	res, err := fx.apply.Destroy(context.Background(), svc)
	if err != nil {
		t.Fatalf("Destroy: %v", err)
	}
	if res.WrapperPath != "" {
		t.Errorf("WrapperPath = %q, want empty for no-secrets service", res.WrapperPath)
	}
	if res.WrapperRemoved {
		t.Errorf("WrapperRemoved should be false for no-secrets service")
	}
}
