// Package wrapper generates the bash wrapper scripts svcs uses to launch
// services that carry op:// secret references.
//
// Owns: writing the wrapper script atomically with mode 0700, enforcing
// 0700 on the wrappers directory, ensuring `exec` is the final form, and
// ensuring the wrapper text carries op:// references only - never
// resolved secret values.
// Does NOT own: actually resolving secrets (that's `op run` at runtime),
// launchctl invocation, plist rendering.
package wrapper

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/dungle-scrubs/svcs-macos/internal/atomic"
	"github.com/dungle-scrubs/svcs-macos/internal/config"
)

const wrapperMode = 0o700

// DefaultOpchainIdentity is the opchain identity wrappers and doctor use
// to resolve a service's op:// secrets when its fragment sets no
// opchainIdentity. opchain requires an explicit identity; "primary" is the
// read/write service-account identity on this fleet.
const DefaultOpchainIdentity = "primary"

// Generator writes per-service wrapper scripts under Dir.
type Generator struct {
	// Dir is the wrappers directory, typically
	// ~/.local/share/svcs/wrappers. It is created at mode 0700 on
	// demand and re-chmod'd on every Generate call (D-009 + RFC § Secret
	// resolution rule 3).
	Dir string
}

// Path returns the wrapper-script path Generate WOULD use for svc, without
// writing anything. Returns "" for services without op:// references —
// matches Generate's empty-path semantics.
//
// Used by `svcs diff` so it can render the desired plist with the
// correct ProgramArguments without side-effecting wrapper generation.
func (g *Generator) Path(svc *config.Service) string {
	if !svc.HasSecrets {
		return ""
	}
	return filepath.Join(g.Dir, svc.Name+".sh")
}

// Inspect compares the desired script in memory. No script contents go to CLI output.
func Inspect(svc *config.Service, path string) (previous []byte, changed bool, err error) {
	if path == "" {
		return nil, false, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	return data, !bytes.Equal(data, []byte(buildScript(svc))), nil
}

// Generate writes (or updates) the wrapper script for svc and returns the
// absolute path. If svc has no op:// references, it returns ("", nil) and
// does not create Dir.
func (g *Generator) Generate(svc *config.Service) (string, error) {
	if !svc.HasSecrets {
		return "", nil
	}

	if err := g.ensureDir(); err != nil {
		return "", err
	}

	path := filepath.Join(g.Dir, svc.Name+".sh")
	_, changed, err := Inspect(svc, path)
	if err != nil {
		return "", err
	}
	if !changed {
		info, err := os.Stat(path)
		if err != nil {
			return "", err
		}
		if info.Mode().Perm() != wrapperMode {
			return path, os.Chmod(path, wrapperMode)
		}
		return path, nil
	}
	body := buildScript(svc)
	if err := atomic.WriteFile(path, []byte(body), wrapperMode); err != nil {
		return "", fmt.Errorf("wrapper.Generate %s: %w", svc.Name, err)
	}
	return path, nil
}

// ensureDir creates Dir at 0700 if missing and re-chmod's it to 0700
// otherwise. On every apply, the mode is re-set so manual chmod drift can't
// weaken the protection that keeps wrappers private.
func (g *Generator) ensureDir() error {
	info, err := os.Stat(g.Dir)
	if err != nil {
		if !errOf(err, fs.ErrNotExist) {
			return fmt.Errorf("wrapper.Generator: stat %s: %w", g.Dir, err)
		}
		if err := os.MkdirAll(g.Dir, wrapperMode); err != nil {
			return fmt.Errorf("wrapper.Generator: mkdir %s: %w", g.Dir, err)
		}
		// MkdirAll respects umask; force 0700 explicitly.
		return os.Chmod(g.Dir, wrapperMode)
	}
	if !info.IsDir() {
		return fmt.Errorf("wrapper.Generator: %s exists but is not a directory", g.Dir)
	}
	if info.Mode().Perm() != wrapperMode {
		return os.Chmod(g.Dir, wrapperMode)
	}
	return nil
}

func errOf(err error, target error) bool {
	return err != nil && target != nil && err.Error() == target.Error() ||
		// For os.Stat errors, check via os.IsNotExist as well.
		os.IsNotExist(err)
}

// buildScript renders the deterministic wrapper text for svc.
//
// The script:
//   - sets `set -euo pipefail`;
//   - exports plain env and op:// references alike as literal,
//     shell-quoted values, in alphabetical order;
//   - ends with `exec op run -- <command> <args...>` (through opchain
//     when it is on PATH) so `op run` resolves the exported references
//     into the child environment. The wrapper is replaced by the launcher;
//     `op run` starts the service as a subprocess and exits non-zero
//     without starting it when a reference does not resolve.
//   - for a service that sets opchainIdentity, runs only through opchain
//     under that identity and exits 127 when opchain is missing: bare op
//     is signed in as another account, so it never stands in.
func buildScript(svc *config.Service) string {
	var b strings.Builder

	b.WriteString("#!/usr/bin/env bash\n")
	fmt.Fprintf(&b, "# svcs wrapper for service %q\n", svc.Name)
	b.WriteString("# DO NOT EDIT — regenerated on every `svcs apply`.\n")
	b.WriteString("set -euo pipefail\n")

	if len(svc.PlainEnv) > 0 {
		b.WriteString("\n# Plain environment\n")
		keys := sortedKeys(svc.PlainEnv)
		for _, k := range keys {
			fmt.Fprintf(&b, "export %s=%s\n", k, shellSingleQuote(svc.PlainEnv[k]))
		}
	}

	if len(svc.SecretRefs) > 0 {
		b.WriteString("\n# Secrets: op:// references exported as literals; `op run` below\n")
		b.WriteString("# resolves them into the child environment, never into this file.\n")
		keys := sortedKeys(svc.SecretRefs)
		for _, k := range keys {
			fmt.Fprintf(&b, "export %s=%s\n", k, shellSingleQuote(svc.SecretRefs[k]))
		}
	}

	// Final exec form through `op run`. Quote each argv member to survive
	// whitespace and quoting metacharacters; `op run` receives them
	// verbatim after the `--` separator.
	if svc.OpchainIdentity != "" {
		missing := fmt.Sprintf("svcs: opchain is not on PATH; service %q resolves its secrets only through opchain identity %q", svc.Name, svc.OpchainIdentity)
		b.WriteString("\nif ! command -v opchain >/dev/null 2>&1; then\n")
		fmt.Fprintf(&b, "  echo %s >&2\n  exit 127\nfi\n", shellSingleQuote(missing))
		fmt.Fprintf(&b, "exec opchain %s --read op run -- %s\n", shellSingleQuote(svc.OpchainIdentity), execArgv(svc))
		return b.String()
	}
	// The default identity prefers opchain when installed.
	b.WriteString("\nif command -v opchain >/dev/null 2>&1; then\n")
	fmt.Fprintf(&b, "  exec opchain %s --read op run -- %s\n", DefaultOpchainIdentity, execArgv(svc))
	fmt.Fprintf(&b, "else\n  exec op run -- %s\nfi\n", execArgv(svc))

	return b.String()
}

// execArgv renders svc's command and args as shell-quoted argv words.
func execArgv(svc *config.Service) string {
	q := shellSingleQuote(svc.Command)
	for _, a := range svc.Args {
		q += " " + shellSingleQuote(a)
	}
	return q
}

// shellSingleQuote returns s wrapped in single quotes with any embedded
// single quote escaped via the standard close-quote / backslash-quote /
// reopen-quote pattern:
//
//	'...'\''...'
func shellSingleQuote(s string) string {
	if !strings.Contains(s, "'") {
		return "'" + s + "'"
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
