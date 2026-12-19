package atomic

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteFile_HappyPath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.plist")

	if err := WriteFile(path, []byte("hello"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(got) != "hello" {
		t.Errorf("contents = %q", got)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o644 {
		t.Errorf("mode = %o, want 0644", mode)
	}
}

func TestWriteFile_AtomicReplace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.plist")

	if err := os.WriteFile(path, []byte("old contents"), 0o644); err != nil {
		t.Fatalf("seed file: %v", err)
	}
	if err := WriteFile(path, []byte("new contents"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != "new contents" {
		t.Errorf("contents = %q", got)
	}
}

// 0700-ish modes also round-trip — we must not silently widen.
func TestWriteFile_RestrictiveMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secret")

	if err := WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("mode = %o, want 0600", mode)
	}
}

func TestWriteFile_CleansUpTempOnRenameFailure(t *testing.T) {
	dir := t.TempDir()

	// Force rename to fail by making the target a directory: rename(file, dir)
	// fails with ENOTDIR / EISDIR depending on OS, which is the kind of failure
	// we want to verify cleanup against.
	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatalf("create target dir: %v", err)
	}

	err := WriteFile(target, []byte("x"), 0o644)
	if err == nil {
		t.Fatal("expected error when rename target is a directory, got nil")
	}

	// Confirm no leftover .tmp files in the parent directory.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") || strings.Contains(e.Name(), ".svcs.") {
			t.Errorf("temp file left behind: %s", e.Name())
		}
	}
}

func TestWriteFile_MissingParentReturnsError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "no", "such", "dir", "f")

	err := WriteFile(path, []byte("x"), 0o644)
	if err == nil {
		t.Fatal("expected error when parent dir is missing")
	}
}
