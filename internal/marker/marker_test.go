package marker

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

var testUUIDRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestInstallID_FirstCallCreatesFileAndDir(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "svcs")

	s := New(dir, root)
	id, err := s.InstallID()
	if err != nil {
		t.Fatalf("InstallID: %v", err)
	}
	if !testUUIDRe.MatchString(id) {
		t.Errorf("install id %q is not a valid UUID4", id)
	}

	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat dir: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o700 {
		t.Errorf("dir mode = %o, want 0700", mode)
	}

	idPath := filepath.Join(dir, "install-id")
	data, err := os.ReadFile(idPath)
	if err != nil {
		t.Fatalf("read install-id: %v", err)
	}
	if string(data) != id {
		t.Errorf("file content %q != returned id %q", data, id)
	}
}

func TestInstallID_StableAcrossCalls(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "svcs")

	s := New(dir, root)
	first, err := s.InstallID()
	if err != nil {
		t.Fatalf("first call: %v", err)
	}
	second, err := s.InstallID()
	if err != nil {
		t.Fatalf("second call: %v", err)
	}
	if first != second {
		t.Errorf("install id changed: %q -> %q", first, second)
	}

	// New Store on same dir must also return the persisted id.
	s2 := New(dir, root)
	third, err := s2.InstallID()
	if err != nil {
		t.Fatalf("fresh store: %v", err)
	}
	if first != third {
		t.Errorf("install id not stable across stores: %q vs %q", first, third)
	}
}

func TestInstallID_RefusesNon0700Parent(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "svcs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("setup dir: %v", err)
	}

	s := New(dir, root)
	_, err := s.InstallID()
	if err == nil {
		t.Fatal("expected error on non-0700 parent dir, got nil")
	}
}

func TestInstallID_CorruptFileReturnsError(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "svcs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("setup dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "install-id"), []byte("not-a-uuid"), 0o600); err != nil {
		t.Fatalf("seed corrupt id: %v", err)
	}

	s := New(dir, root)
	_, err := s.InstallID()
	if err == nil {
		t.Fatal("expected error on corrupt install-id, got nil")
	}
}
