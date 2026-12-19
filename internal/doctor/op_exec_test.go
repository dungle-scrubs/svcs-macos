package doctor

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dungle-scrubs/svcs-macos/internal/wrapper"
)

// stubProbeBin writes an executable stub named name into dir that appends
// each argv argument to argvFile, one per line, appends the SVCS_OP_PROBE
// environment variable (when set) to envFile, and exits with code.
func stubProbeBin(t *testing.T, dir, name, argvFile, envFile string, code int) string {
	t.Helper()
	stub := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$@\" >> '%s'\nprintf '%%s\\n' \"${SVCS_OP_PROBE:-}\" >> '%s'\nexit %d\n", argvFile, envFile, code)
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(stub), 0o755); err != nil {
		t.Fatalf("write stub %s: %v", name, err)
	}
	return path
}

func readArgv(t *testing.T, argvFile string) []string {
	t.Helper()
	data, err := os.ReadFile(argvFile)
	if err != nil {
		t.Fatalf("read argv log: %v", err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func readEnvLog(t *testing.T, envFile string) []string {
	t.Helper()
	data, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatalf("read env log: %v", err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		out = append(out, line)
	}
	return out
}

// Doctor must probe through opchain when it is on PATH, mirroring the
// wrapper's launch path - bare `op` is never signed in on this fleet. The
// Read probe mirrors the wrapper exactly: `op run -- <no-op>` with the
// reference exported in the environment, never `op read <ref>` on argv.
func TestExecOpChecker_PrefersOpchainWhenOnPath(t *testing.T) {
	dir := t.TempDir()
	argvFile := filepath.Join(dir, "argv.log")
	envFile := filepath.Join(dir, "env.log")
	stubProbeBin(t, dir, "opchain", argvFile, envFile, 0)
	// A bare-op stub that would fail the test if used.
	opStub := stubProbeBin(t, dir, "op", filepath.Join(dir, "op-should-not-run.log"), filepath.Join(dir, "op-env.log"), 42)
	t.Setenv("PATH", dir)

	c := ExecOpChecker{Bin: opStub}
	if err := c.WhoAmI(context.Background(), ""); err != nil {
		t.Fatalf("WhoAmI: %v", err)
	}
	if err := c.Read(context.Background(), "", "op://Services/svc/ref"); err != nil {
		t.Fatalf("Read: %v", err)
	}

	argv := readArgv(t, argvFile)
	want := []string{
		"primary", "--read", "op", "whoami",
		"primary", "--read", "op", "run", "--", "/usr/bin/true",
	}
	if strings.Join(argv, " ") != strings.Join(want, " ") {
		t.Errorf("argv = %q, want %q", argv, want)
	}
	for _, a := range argv {
		if a == "read" || strings.HasPrefix(a, "op://") {
			t.Errorf("per-reference op read on argv: %q in %q", a, argv)
		}
	}

	// The reference reaches `op run` through the environment, exactly as
	// the wrapper delivers it: empty on the whoami probe, the ref on Read.
	env := readEnvLog(t, envFile)
	wantEnv := []string{"", "op://Services/svc/ref"}
	if strings.Join(env, "\n") != strings.Join(wantEnv, "\n") {
		t.Errorf("SVCS_OP_PROBE log = %q, want %q", env, wantEnv)
	}

	if probePath("") != "opchain "+wrapper.DefaultOpchainIdentity+" --read op" {
		t.Errorf("probePath() = %q, want opchain %s --read op", probePath(""), wrapper.DefaultOpchainIdentity)
	}
}

// Without opchain, the checker falls back to bare `op` - matching the
// wrapper's else-branch.
func TestExecOpChecker_FallsBackToBareOp(t *testing.T) {
	dir := t.TempDir()
	argvFile := filepath.Join(dir, "argv.log")
	envFile := filepath.Join(dir, "env.log")
	opStub := stubProbeBin(t, dir, "op", argvFile, envFile, 0)
	t.Setenv("PATH", dir) // no opchain present

	c := ExecOpChecker{Bin: opStub}
	if err := c.WhoAmI(context.Background(), ""); err != nil {
		t.Fatalf("WhoAmI: %v", err)
	}
	if err := c.Read(context.Background(), "", "op://Services/svc/ref"); err != nil {
		t.Fatalf("Read: %v", err)
	}

	argv := readArgv(t, argvFile)
	want := []string{"whoami", "run", "--", "/usr/bin/true"}
	if strings.Join(argv, " ") != strings.Join(want, " ") {
		t.Errorf("argv = %q, want %q", argv, want)
	}
	env := readEnvLog(t, envFile)
	wantEnv := []string{"", "op://Services/svc/ref"}
	if strings.Join(env, "\n") != strings.Join(wantEnv, "\n") {
		t.Errorf("SVCS_OP_PROBE log = %q, want %q", env, wantEnv)
	}
	if probePath("") != "op" {
		t.Errorf("probePath() = %q, want op", probePath(""))
	}
}

// A probe that exits non-zero (op run failed to resolve the reference)
// must surface as a Read error.
func TestExecOpChecker_ReadFailsWhenProbeFails(t *testing.T) {
	dir := t.TempDir()
	argvFile := filepath.Join(dir, "argv.log")
	envFile := filepath.Join(dir, "env.log")
	stubProbeBin(t, dir, "opchain", argvFile, envFile, 7)
	t.Setenv("PATH", dir)

	c := ExecOpChecker{}
	if err := c.Read(context.Background(), "", "op://Services/svc/ref"); err == nil {
		t.Error("Read returned nil; want error when the op run probe fails")
	}
}

// A set identity probes through opchain under that identity.
func TestExecOpChecker_SetIdentityUsesIt(t *testing.T) {
	dir := t.TempDir()
	argvFile := filepath.Join(dir, "argv.log")
	stubProbeBin(t, dir, "opchain", argvFile, filepath.Join(dir, "probe.log"), 0)
	t.Setenv("PATH", dir)

	c := ExecOpChecker{}
	if err := c.WhoAmI(context.Background(), "assistant"); err != nil {
		t.Fatalf("WhoAmI: %v", err)
	}
	if err := c.Read(context.Background(), "assistant", "op://Services/svc/ref"); err != nil {
		t.Fatalf("Read: %v", err)
	}
	want := []string{
		"assistant", "--read", "op", "whoami",
		"assistant", "--read", "op", "run", "--", "/usr/bin/true",
	}
	if got := readArgv(t, argvFile); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("argv = %q, want %q", got, want)
	}
	if probePath("assistant") != "opchain assistant --read op" {
		t.Errorf("probePath(assistant) = %q", probePath("assistant"))
	}
}

// Without opchain, a set identity fails its probes and never runs bare op,
// matching the wrapper's refusal.
func TestExecOpChecker_SetIdentityWithoutOpchainFails(t *testing.T) {
	dir := t.TempDir()
	opLog := filepath.Join(dir, "op-should-not-run.log")
	opStub := stubProbeBin(t, dir, "op", opLog, filepath.Join(dir, "probe.log"), 0)
	t.Setenv("PATH", dir)

	c := ExecOpChecker{Bin: opStub}
	if err := c.WhoAmI(context.Background(), "assistant"); err == nil {
		t.Error("WhoAmI returned nil; want an error without opchain")
	}
	if err := c.Read(context.Background(), "assistant", "op://Services/svc/ref"); err == nil {
		t.Error("Read returned nil; want an error without opchain")
	}
	if _, err := os.Stat(opLog); !os.IsNotExist(err) {
		t.Errorf("bare op ran for a set identity (err %v)", err)
	}
}
