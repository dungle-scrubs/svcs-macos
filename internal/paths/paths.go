// Package paths handles ~ expansion and path canonicalization for svcs.
//
// Owns: leading-tilde expansion, filepath.Clean wrapping.
// Does NOT own: any IO, fs.Stat, file existence checks.
package paths

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Expand replaces a leading "~" or "~/" with the user's home directory.
// "~user" form is rejected explicitly. Absolute paths are returned unchanged.
// Empty input returns empty.
func Expand(p string) (string, error) {
	if p == "" {
		return "", nil
	}
	if p[0] != '~' {
		return p, nil
	}
	if len(p) > 1 && p[1] != '/' {
		return "", fmt.Errorf("~user form not supported: %q", p)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home dir: %w", err)
	}
	if p == "~" || p == "~/" {
		return home, nil
	}
	return filepath.Join(home, strings.TrimPrefix(p, "~/")), nil
}

// Canonicalize expands ~ and runs filepath.Clean. It does not touch the
// filesystem (no symlink resolution).
func Canonicalize(p string) (string, error) {
	expanded, err := Expand(p)
	if err != nil {
		return "", err
	}
	if expanded == "" {
		return "", nil
	}
	return filepath.Clean(expanded), nil
}
