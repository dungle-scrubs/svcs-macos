// Owns CLI scope and inspection regressions. Never contacts live launchd.
package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dungle-scrubs/svcs-macos/internal/flock"
)

func (f *batchCLI) mustCall(verb string, args ...string) string {
	f.t.Helper()
	out, diag, err := f.call(verb, args...)
	if err != nil {
		f.t.Fatalf("%s %v: %v\n%s\n%s", verb, args, err, out, diag)
	}
	return out
}

func TestRejectBadScopeBeforeInitialization(t *testing.T) {
	for _, verb := range []string{"apply", "diff"} {
		for _, args := range [][]string{{"a"}, {"--service="}, {"--service", "typo"}} {
			t.Run(verb+strings.Join(args, "-"), func(t *testing.T) {
				f := newBatchCLI(t)
				f.config("a", "b")
				home := t.TempDir()
				t.Setenv("HOME", home)
				_, _, err := f.call(verb, args...)
				if err == nil {
					t.Error("reject positional, empty and unknown selectors before processing services")
				}
				assertUntouched(t, home, f)
			})
		}
	}
}

func assertUntouched(t *testing.T, home string, f *batchCLI) {
	t.Helper()
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Errorf("use read-only loading before mutation: entries=%v err=%v", entries, err)
	}
	if calls := f.read(f.log); len(calls) != 0 {
		t.Errorf("unexpected launchctl calls: %s", calls)
	}
}

func TestReadOnlyCommandsDoNotInitialize(t *testing.T) {
	for _, verb := range []string{"doctor", "diff", "logs", "status"} {
		t.Run(verb, func(t *testing.T) {
			f := newBatchCLI(t)
			f.config("a")
			home := t.TempDir()
			t.Setenv("HOME", home)
			switch verb {
			case "logs":
				if _, _, err := f.call(verb, "a"); err == nil {
					t.Fatal("missing log paths")
				}
			case "status":
				f.mustCall(verb)
				if calls := string(f.read(f.log)); strings.Count(calls, "\n") != 1 || !strings.HasPrefix(calls, "launchctl print ") {
					t.Fatalf("status must only print: %s", calls)
				}
				f.write(f.log, nil, 0600)
			default:
				out, diag, err := f.call(verb)
				if err != nil || !strings.Contains(out+diag, "not initialized") {
					t.Errorf("missing first-run diagnostic: %s %s %v", out, diag, err)
				}
			}
			assertUntouched(t, home, f)
		})
	}
}

func TestStopUsesLifecycleLock(t *testing.T) {
	f := newBatchCLI(t)
	f.config("a")
	f.mustCall("apply")
	f.write(f.log, nil, 0600)
	lock, err := flock.Acquire(filepath.Join(os.Getenv("HOME"), ".local/share/svcs/apply.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	if _, _, err := f.call("stop", "a"); err == nil || !strings.Contains(err.Error(), "lock") || len(f.read(f.log)) != 0 {
		t.Fatalf("stop must acquire the reconcile lock before bootout: %v", err)
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	f.mustCall("stop", "a")
	if len(f.read(filepath.Join(f.agents, "com.svcs.a.plist"))) == 0 {
		t.Fatal("lost plist")
	}
	if _, _, err := f.call("status", "--raw", "a"); err == nil || !strings.Contains(err.Error(), "not loaded") {
		t.Errorf("expected explicit unloaded result: %v", err)
	}
}

func TestPreviewRemovalAndScopedSmoke(t *testing.T) {
	f := newBatchCLI(t)
	f.config("a", "b")
	f.mustCall("apply")
	f.config("a")
	f.write(f.log, nil, 0600)
	if out := f.mustCall("diff"); !strings.Contains(out, "prune") || !strings.Contains(out, "com.svcs.b") || !strings.Contains(out, "personal") || strings.Contains(out, "all services match") {
		t.Errorf("missing removal in preview: %s", out)
	}
	if out := f.mustCall("diff", "--service", "a"); strings.Contains(out, "com.svcs.b") {
		t.Fatalf("scoped preview shows removal: %s", out)
	}
	if len(f.read(f.log)) != 0 {
		t.Fatal("diff contacted launchctl")
	}
	f.fragments = filepath.Join("..", "..", "testdata", "smoke", "fragments")
	if err := os.MkdirAll(filepath.Join(os.Getenv("HOME"), "Library/Logs/svcs-test"), 0700); err != nil {
		t.Fatal(err)
	}
	instructions := string(f.read(filepath.Join("..", "..", "AGENTS.md")))
	count := 0
	for _, line := range strings.Split(instructions, "\n") {
		if !strings.HasPrefix(line, "./svcs apply ") {
			continue
		}
		if line != "./svcs apply --service test-helloworld --fragments testdata/smoke/fragments" {
			t.Fatalf("scope the smoke apply to test-helloworld: %s", line)
		}
		if count == 2 {
			f.mustCall("stop", "test-helloworld")
		}
		out := f.mustCall("apply", "--service", "test-helloworld")
		if count == 2 && !strings.Contains(out, "loaded-state self-heal") {
			t.Fatalf("unloaded fixture was not restored: %s", out)
		}
		count++
	}
	if count != 3 {
		t.Fatalf("checked %d smoke applies, want 3", count)
	}
	f.mustCall("destroy", "test-helloworld")
	for _, name := range []string{"a", "b"} {
		if bytes.Contains(f.read(f.log), []byte("com.svcs."+name)) {
			t.Fatalf("smoke touched %s", name)
		}
		f.read(filepath.Join(f.agents, "com.svcs."+name+".plist"))
	}
}

func TestIncompleteInspection(t *testing.T) {
	for _, problem := range []struct{ body, diag string }{
		{"bad: [", "invalid-fragment"},
		{"version: 1\nservices:\n  a: {command: /bin/sh}\n", "duplicate-service"},
		{"version: 1\nservices:\n  other: {command: /bin/sh, label: com.svcs.a}\n", "duplicate-label"},
	} {
		t.Run(problem.diag, func(t *testing.T) {
			f := newBatchCLI(t)
			f.config("a", "good")
			f.mustCall("apply")
			f.write(filepath.Join(f.fragments, "second.yml"), []byte(problem.body), 0600)
			for _, verb := range []string{"diff", "doctor", "status"} {
				out, diag, err := f.call(verb)
				if err == nil || !strings.Contains(diag, problem.diag) || !strings.Contains(out, "good") || strings.Contains(out, "all services match") || strings.Contains(out, "config validates") {
					t.Errorf("incomplete %s: %v %s %s", verb, err, out, diag)
				}
			}
			if _, _, err := f.call("status", "--json"); err == nil {
				t.Error("incomplete status JSON succeeded")
			}
			if problem.diag == "duplicate-label" {
				f.write(f.log, nil, 0600)
				out, _, err := f.call("apply", "--json")
				if err == nil || batchJSON(t, out)["duplicate_labels"] == nil || bytes.Contains(f.read(f.log), []byte("com.svcs.a")) || !bytes.Contains(f.read(f.log), []byte("com.svcs.good")) {
					t.Errorf("conflicted labels must be isolated: %v %s %s", err, out, f.read(f.log))
				}
				f.read(filepath.Join(f.agents, "com.svcs.a.plist"))
			}
		})
	}
}

func TestWrapperPreviewReloadAndRemoval(t *testing.T) {
	f := newBatchCLI(t)
	source := filepath.Join(f.fragments, "personal.yml")
	wrapper := filepath.Join(os.Getenv("HOME"), ".local/share/svcs/wrappers/a.sh")
	config := func(arg, extra string) {
		f.write(source, []byte("version: 1\nservices:\n  a:\n    command: /bin/echo\n    args: ["+arg+"]\n    environment: {REF: 'op://example/fixture/field'}\n"+extra), 0600)
	}
	config("one", "")
	f.mustCall("apply")
	before := f.read(wrapper)
	config("two", "")
	f.write(f.log, nil, 0600)
	if out := f.mustCall("diff"); !strings.Contains(out, "wrapper changed") || strings.Contains(out, "example/fixture") || !bytes.Equal(before, f.read(wrapper)) {
		t.Fatalf("unsafe or missing wrapper preview: %s", out)
	}
	f.mustCall("apply")
	if calls := string(f.read(f.log)); strings.Count(calls, "bootout") != 1 || strings.Count(calls, "bootstrap") != 1 || bytes.Equal(before, f.read(wrapper)) {
		t.Fatalf("expected one reload: %s", calls)
	}
	info, err := os.Stat(wrapper)
	if err != nil {
		t.Fatal(err)
	}
	f.write(f.log, nil, 0600)
	f.mustCall("apply")
	after, err := os.Stat(wrapper)
	if err != nil || !os.SameFile(info, after) || bytes.Contains(f.read(f.log), []byte("bootstrap")) {
		t.Fatal("repeat apply replaced matching wrapper or job")
	}
	if err := os.Remove(wrapper); err != nil {
		t.Fatal(err)
	}
	if out := f.mustCall("diff"); !strings.Contains(out, "wrapper changed") {
		t.Fatal(out)
	}
	f.mustCall("apply")
	f.read(wrapper)
	config("two", "    label: com.svcs.new\n")
	if out := f.mustCall("diff"); !strings.Contains(out, "prune-after-replacement") || !strings.Contains(out, "com.svcs.new") {
		t.Fatal(out)
	}
	f.mustCall("apply")
	f.read(wrapper)
	f.write(source, []byte("bad: ["), 0600)
	f.mustCall("apply")
	f.read(wrapper)
	f.write(source, []byte("version: 1\nservices: {}\n"), 0600)
	f.mustCall("apply")
	if _, err := os.Stat(wrapper); !os.IsNotExist(err) {
		t.Fatalf("unused wrapper remains: %v", err)
	}
}

func TestMultipleDocumentsPreserveInstalledService(t *testing.T) {
	f := newBatchCLI(t)
	f.config("b")
	f.mustCall("apply")
	f.write(f.log, nil, 0600)
	f.write(filepath.Join(f.fragments, "personal.yml"), []byte("version: 1\nservices: {}\n---\nversion: 1\nservices:\n  b: {command: /bin/sh}\n"), 0600)
	f.write(filepath.Join(f.fragments, "other.yml"), []byte("version: 1\nservices:\n  c: {command: /bin/sh}\n"), 0600)
	if out := f.mustCall("apply", "--json"); batchJSON(t, out)["invalid_fragments"] == nil || bytes.Contains(f.read(f.log), []byte("com.svcs.b")) {
		t.Fatal(out)
	}
	for _, name := range []string{"b", "c"} {
		f.read(filepath.Join(f.agents, "com.svcs."+name+".plist"))
	}
}

func TestConflictsProtectPreviousLabels(t *testing.T) {
	for _, tc := range []struct{ name, original, second string }{
		{"label collision", "version: 1\nservices:\n  a: {command: /bin/sh, label: com.svcs.shared}\n  b: {command: /bin/sh, label: com.svcs.shared}\n", ""},
		{"duplicate name", "version: 1\nservices:\n  a: {command: /bin/sh}\n", "version: 1\nservices:\n  a: {command: /bin/sh}\n"},
		{"invalid source", "bad: [", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBatchCLI(t)
			f.config("a")
			f.mustCall("apply")
			path := filepath.Join(f.agents, "com.svcs.a.plist")
			before := f.read(path)
			f.write(f.log, nil, 0600)
			f.write(filepath.Join(f.fragments, "personal.yml"), []byte(tc.original), 0600)
			if tc.second != "" {
				f.write(filepath.Join(f.fragments, "other.yml"), []byte(tc.second), 0600)
			}
			f.write(filepath.Join(f.fragments, "next.yml"), []byte("version: 1\nservices:\n  c: {command: /bin/echo, label: com.svcs.a}\n"), 0600)
			for _, verb := range []string{"diff", "apply"} {
				out, diag, err := f.call(verb)
				if err == nil || !strings.Contains(out+diag, "installed service \"a\"") || len(f.read(f.log)) != 0 || !bytes.Equal(before, f.read(path)) {
					t.Fatalf("%s failed to protect original job: %s %s %v", verb, out, diag, err)
				}
			}
		})
	}
}

func TestPreviewOwnershipMatchesApply(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
	}{
		{"lost state", "install ID"},
		{"foreign", "install id"},
		{"unmanaged", "unmanaged"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBatchCLI(t)
			f.config("a")
			f.mustCall("apply")
			f.write(f.log, nil, 0600)
			state := filepath.Join(os.Getenv("HOME"), ".local/share/svcs")
			job := filepath.Join(f.agents, "com.svcs.a.plist")
			switch tc.name {
			case "lost state":
				if err := os.Rename(state, state+".previous"); err != nil {
					t.Fatal(err)
				}
			case "foreign":
				f.write(filepath.Join(state, "install-id"), []byte("ffffffff-ffff-4fff-8fff-ffffffffffff"), 0600)
			case "unmanaged":
				f.write(job, []byte("<plist><dict><key>Label</key><string>com.svcs.a</string></dict></plist>"), 0644)
			}
			before := f.read(job)
			out, diag, err := f.call("diff")
			if err == nil || !strings.Contains(out, "blocked") || !strings.Contains(out, tc.reason) || strings.Contains(out, "pending install ID") {
				t.Errorf("preview must report blocked replacement: %s %s %v", out, diag, err)
			}
			if tc.name == "lost state" {
				if _, err := os.Stat(state); !os.IsNotExist(err) {
					t.Fatal("inspection initialized missing state")
				}
			}
			if _, _, err := f.call("apply"); err == nil || !bytes.Equal(before, f.read(job)) || len(f.read(f.log)) != 0 {
				t.Fatalf("apply must preserve the installed job: %v", err)
			}
		})
	}
}

func TestEmptyFragmentDirectory(t *testing.T) {
	f := newBatchCLI(t)
	f.config("a", "b")
	f.mustCall("apply")
	f.fragments = t.TempDir()
	f.write(f.log, nil, 0600)
	f.mustCall("doctor")
	f.mustCall("status")
	if out := f.mustCall("diff"); strings.Count(out, "prune ") != 2 || strings.Contains(out, "all services match") || len(f.read(f.log)) != 0 {
		t.Fatalf("empty directory preview: %s", out)
	}
	if out := f.mustCall("apply"); !strings.Contains(out, "pruned=2") {
		t.Fatal(out)
	}
	if out := f.mustCall("diff"); !strings.Contains(out, "all services match") {
		t.Fatal(out)
	}
}

func TestStopRequiresInstalledPlist(t *testing.T) {
	f := newBatchCLI(t)
	f.config("a")
	if _, _, err := f.call("stop", "a"); err == nil || !strings.Contains(err.Error(), "plist not on disk") || len(f.read(f.log)) != 0 {
		t.Fatalf("stop must require an installed job: %v", err)
	}
	f.mustCall("apply")
	f.mustCall("stop", "a")
	if out := f.mustCall("stop", "a"); !strings.Contains(out, "already not loaded") {
		t.Fatal(out)
	}
}

func TestCompactStatusShowsScheduleConstraints(t *testing.T) {
	f := newBatchCLI(t)
	f.write(filepath.Join(f.fragments, "jobs.yml"), []byte(`version: 1
services:
  wildcard: {command: /bin/echo, schedule: {hour: 5}}
  annual: {command: /bin/echo, schedule: {month: 1, day: 20, hour: 5, minute: 0}}
`), 0600)
	for name, want := range map[string]string{"wildcard": "daily 05:*", "annual": "yearly Jan d20 05:00"} {
		if out := f.mustCall("status", name); !strings.Contains(out, want) {
			t.Errorf("%s: missing %q in %s", name, want, out)
		}
	}
}
