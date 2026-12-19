package paths

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestExpand(t *testing.T) {
	t.Setenv("HOME", "/Users/test")

	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty stays empty", "", ""},
		{"absolute unchanged", "/usr/local/bin/foo", "/usr/local/bin/foo"},
		{"bare tilde", "~", "/Users/test"},
		{"tilde slash", "~/", "/Users/test"},
		{"tilde with subpath", "~/.local/bin/foo", "/Users/test/.local/bin/foo"},
		{"tilde inside path is literal", "/etc/~/foo", "/etc/~/foo"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Expand(c.in)
			if err != nil {
				t.Fatalf("Expand(%q) error: %v", c.in, err)
			}
			if got != c.want {
				t.Errorf("Expand(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestExpand_TildeUserNotSupported(t *testing.T) {
	t.Setenv("HOME", "/Users/test")
	// We do not support ~user/ form; document the failure mode.
	_, err := Expand("~someoneelse/bin")
	if err == nil {
		t.Fatal("expected error for ~user form, got nil")
	}
	if !strings.Contains(err.Error(), "~user") {
		t.Errorf("error %q should mention ~user", err.Error())
	}
}

func TestCanonicalize(t *testing.T) {
	t.Setenv("HOME", "/Users/test")
	got, err := Canonicalize("~/foo/../bar")
	if err != nil {
		t.Fatalf("Canonicalize error: %v", err)
	}
	want := filepath.Clean("/Users/test/bar")
	if got != want {
		t.Errorf("Canonicalize = %q, want %q", got, want)
	}
}
