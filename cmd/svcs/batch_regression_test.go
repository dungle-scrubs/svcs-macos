// Owns: isolated public CLI regressions; does NOT own live launchd state.
package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

const batchInstallID = "11111111-2222-4333-8444-555555555555"

const batchLaunchctlShim = `#!/bin/sh
set -eu
state="$SVCS_SHIM_STATE"
printf 'launchctl %s\n' "$*" >>"$SVCS_SHIM_LOG"
verb="$1"
shift
case "$verb" in
bootstrap) label="${2##*/}"; label="${label%.plist}" ;;
*) label="${1##*/}" ;;
esac
loaded="$state/$label.loaded"
case "$verb" in
bootout)
  if [ ! -f "$loaded" ]; then
    echo 'Boot-out failed: 3: No such process' >&2; exit 3
  fi
  rm "$loaded"
  ;;
print)
  if [ -f "$loaded" ]; then echo 'fixture loaded'; exit 0; fi
  echo 'Could not find service' >&2; exit 113
  ;;
bootstrap)
  if [ -f "$loaded" ]; then
    echo 'Bootstrap failed: 5: Input/output error' >&2; exit 5
  fi
  touch "$loaded"
  ;;
kickstart) ;;
*) exit 64 ;;
esac
`

type batchCLI struct {
	t                 *testing.T
	agents, fragments string
	loaded, log, shim string
}

func newBatchCLI(t *testing.T) *batchCLI {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	f := &batchCLI{
		t:         t,
		agents:    filepath.Join(home, "Library", "LaunchAgents"),
		fragments: filepath.Join(root, "fragments"),
		loaded:    filepath.Join(root, "loaded"),
		log:       filepath.Join(root, "launchctl.log"),
		shim:      filepath.Join(root, "shimbin"),
	}
	state := filepath.Join(home, ".local", "share", "svcs")
	for _, dir := range []string{f.agents, f.fragments, f.loaded, f.shim, state} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f.write(filepath.Join(state, "install-id"), []byte(batchInstallID), 0o600)
	f.write(filepath.Join(f.shim, "launchctl"), []byte(batchLaunchctlShim), 0o755)
	f.write(f.log, nil, 0o600)
	t.Setenv("HOME", home)
	t.Setenv("PATH", f.shim+":/usr/bin:/bin")
	t.Setenv("SVCS_SHIM_STATE", f.loaded)
	t.Setenv("SVCS_SHIM_LOG", f.log)
	return f
}

func (f *batchCLI) write(path string, data []byte, mode os.FileMode) {
	f.t.Helper()
	if err := os.WriteFile(path, data, mode); err != nil {
		f.t.Fatal(err)
	}
}

func (f *batchCLI) read(path string) []byte {
	f.t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		f.t.Fatal(err)
	}
	return data
}

func (f *batchCLI) config(names ...string) {
	f.t.Helper()
	text := "version: 1\nservices:\n"
	for _, name := range names {
		text += "  " + name + ":\n    command: /bin/sleep\n    args: [\"999\"]\n    runAtLoad: true\n"
	}
	f.write(filepath.Join(f.fragments, "personal.yml"), []byte(text), 0o600)
}

func (f *batchCLI) call(verb string, args ...string) (string, string, error) {
	f.t.Helper()
	cmd := newRootCmd()
	var out, diag bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&diag)
	cmd.SetArgs(append([]string{verb, "--fragments", f.fragments}, args...))
	err := cmd.Execute()
	return out.String(), diag.String(), err
}

func batchJSON(t *testing.T, out string) map[string]any {
	t.Helper()
	var report map[string]any
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("JSON: %v; stdout=%s", err, out)
	}
	return report
}

func TestBatchR8TextReportsInvalidAndDuplicateFragments(t *testing.T) {
	for _, verb := range []string{"apply"} {
		t.Run(verb, func(t *testing.T) {
			f := newBatchCLI(t)
			f.config("alpha", "duplicate")
			f.write(filepath.Join(f.fragments, "broken.yml"), []byte("services: [\n"), 0o600)
			f.write(filepath.Join(f.fragments, "other.yml"), []byte("version: 1\nservices:\n  duplicate:\n    command: /bin/sleep\n"), 0o600)
			out, diag, err := f.call(verb)
			if err != nil || !strings.Contains(diag, "invalid-fragment") || !strings.Contains(diag, "broken") || !strings.Contains(diag, "parse") || !strings.Contains(diag, "duplicate") || !strings.Contains(diag, "personal") || !strings.Contains(diag, "other") {
				t.Fatalf("missing fragment diagnostics: %v\n%s\n%s", err, out, diag)
			}
			if _, err := os.Stat(filepath.Join(f.loaded, "com.svcs.alpha.loaded")); err != nil {
				t.Fatalf("valid service suppressed: %v", err)
			}
			if strings.Contains(string(f.read(f.log)), "com.svcs.duplicate") {
				t.Fatal("duplicate service started")
			}
			out, diag, err = f.call(verb, "--json")
			if err != nil || strings.Contains(diag, "invalid-fragment") {
				t.Fatalf("structured behavior changed: %v\n%s\n%s", err, out, diag)
			}
			if report := batchJSON(t, out); report["invalid_fragments"] == nil || report["duplicate_services"] == nil {
				t.Fatalf("JSON diagnostics missing: %s", out)
			}
		})
	}
}

func TestBatchR10UniqueCommandTreeAndHelp(t *testing.T) {
	root := newRootCmd()
	var names []string
	for _, cmd := range root.Commands() {
		names = append(names, cmd.Name())
	}
	sort.Strings(names)
	want := []string{"apply", "destroy", "diff", "doctor", "logs", "restart", "status", "stop"}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("registered command tree = %v, want %v", names, want)
	}
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, line := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "apply ") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("apply appears %d times in help, want 1", n)
	}
}
