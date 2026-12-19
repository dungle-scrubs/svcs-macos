package wrapper

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dungle-scrubs/svcs-macos/internal/config"
)

// Shell-level tests for the generated wrapper. The wrapper produced by
// Generator.Generate is executed for real, with hermetic fake `opchain` /
// `op` binaries first on PATH. The fakes model the real tools' contract:
// `op run` reads op:// references from the environment, delivers resolved
// values to the child process, and exits non-zero without starting the
// child when resolution fails. Seams settled by the caller: Generator.Generate
// plus execution of the generated shell with fake tools.

// fakeRunInject is the shared body of the fake op tools: resolveFailure via
// FAKE_RESOLVE_FAIL, env injection of op:// values, then exec the program.
const fakeRunInject = `
if [ -n "${FAKE_RESOLVE_FAIL:-}" ]; then
  echo "fake op run: resolution failed (simulated)" >&2
  exit 42
fi
# Model ` + "`op run`" + ` env injection: every exported variable holding an
# op:// reference is replaced with a resolved fake value for the child.
for v in $(compgen -e); do
  val="${!v}"
  case "$val" in
    op://*) export "$v=resolved:$val" ;;
  esac
done
exec "$@"
`

// writeFakeOpchain writes a fake `opchain` that accepts exactly
// `<identity> --read op run -- <program...>`, the identity being
// $FAKE_IDENTITY or primary, and then behaves like masked `op run` (see
// fakeRunInject). Every invocation is logged to $OP_LOG.
func writeFakeOpchain(t *testing.T, dir string) {
	t.Helper()
	script := `#!/usr/bin/env bash
printf 'opchain' >> "$OP_LOG"
printf ' [%s]' "$@" >> "$OP_LOG"
printf '\n' >> "$OP_LOG"
if [ "$1" != "${FAKE_IDENTITY:-primary}" ] || [ "$2" != --read ] || [ "$3" != op ] || [ "$4" != run ] || [ "$5" != -- ]; then
  echo "fake opchain: unexpected argv shape: $*" >&2
  exit 3
fi
shift 5
` + fakeRunInject
	writeTool(t, filepath.Join(dir, "opchain"), script)
}

// writeFakeOp writes a fake `op` that accepts exactly `run -- <program...>`
// and then behaves like masked `op run`.
func writeFakeOp(t *testing.T, dir string) {
	t.Helper()
	script := `#!/usr/bin/env bash
printf 'op' >> "$OP_LOG"
printf ' [%s]' "$@" >> "$OP_LOG"
printf '\n' >> "$OP_LOG"
if [ "$1" != run ] || [ "$2" != -- ]; then
  echo "fake op: unexpected argv shape: $*" >&2
  exit 3
fi
shift 2
` + fakeRunInject
	writeTool(t, filepath.Join(dir, "op"), script)
}

// writeProbeProgram writes the service's command: a program that records its
// argv, environment, and PID so the tests can assert what the wrapper
// actually delivered. Builtins only: the hermetic PATH holds no coreutils.
func writeProbeProgram(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "probe-program")
	script := `#!/usr/bin/env bash
printf '%s\n' "$@" > "$PROBE_ARGV"
for v in $(compgen -e); do printf '%s=%s\n' "$v" "${!v}"; done > "$PROBE_ENV"
echo $$ > "$PROBE_PID"
`
	writeTool(t, path, script)
	return path
}

func writeTool(t *testing.T, path, script string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write tool %s: %v", path, err)
	}
}

// execTestService returns a service with two op:// references, plain env,
// and quoting-hostile args, running the probe program.
func execTestService(probePath string) *config.Service {
	return &config.Service{
		Name:       "exec-svc",
		Label:      "com.svcs.exec-svc",
		Command:    probePath,
		Args:       []string{"start", "two words", "it's"},
		PlainEnv:   map[string]string{"DEBUG": "1", "NOTICE": "plain-value"},
		HasSecrets: true,
		SecretRefs: map[string]string{
			"SOME_TOKEN":  "op://Services/some-tool/token",
			"OTHER_TOKEN": "op://Services/other-tool/token",
		},
	}
}

// setupBinDir creates the hermetic fake-tool bin directory: a bash
// symlink so `#!/usr/bin/env bash` shebangs resolve inside a PATH that
// contains nothing but the fakes (a real opchain on the developer's PATH
// must never leak into a test).
func setupBinDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatalf("find bash: %v", err)
	}
	if err := os.Symlink(bash, filepath.Join(binDir, "bash")); err != nil {
		t.Fatalf("symlink bash into bin dir: %v", err)
	}
	return binDir
}

// runWrapper executes the wrapper with a minimal hermetic environment:
// PATH contains only binDir (which carries a bash symlink plus the fake
// tools) plus the given extra entries.
func runWrapper(t *testing.T, path, binDir string, extraEnv ...string) int {
	t.Helper()
	env := append([]string{
		"PATH=" + binDir,
		"HOME=" + os.Getenv("HOME"),
	}, extraEnv...)
	cmd := exec.Command(path)
	cmd.Env = env
	err := cmd.Run()
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	t.Fatalf("run wrapper %s: %v", path, err)
	return -1
}

func readOut(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

// envHasLine reports whether the probe's recorded environment contains
// want as a complete line.
func envHasLine(env, want string) bool {
	for _, line := range strings.Split(strings.TrimRight(env, "\n"), "\n") {
		if line == want {
			return true
		}
	}
	return false
}

// With opchain on PATH the wrapper must launch exactly once through
// `opchain primary --read op run -- <program args>`: resolved values are
// delivered into the program environment, plain env survives, argv survives
// quoting, and no per-reference `op read` subprocess ever runs.
func TestExec_OpchainRunDeliversResolvedSecrets(t *testing.T) {
	dir := t.TempDir()
	binDir := setupBinDir(t)
	writeFakeOpchain(t, binDir)
	writeFakeOp(t, binDir) // must not be used; would log an "op" line if it were
	probe := writeProbeProgram(t, dir)

	probeArgv := filepath.Join(dir, "probe.argv")
	probeEnv := filepath.Join(dir, "probe.env")
	probePID := filepath.Join(dir, "probe.pid")
	opLog := filepath.Join(dir, "op.log")

	g := &Generator{Dir: filepath.Join(dir, "wrappers")}
	wrapperPath, err := g.Generate(execTestService(probe))
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}

	code := runWrapper(t, wrapperPath, binDir, "OP_LOG="+opLog, "PROBE_ARGV="+probeArgv, "PROBE_ENV="+probeEnv, "PROBE_PID="+probePID)
	if code != 0 {
		t.Fatalf("wrapper exited %d; want 0", code)
	}

	argv := readOut(t, probeArgv)
	if want := "start\ntwo words\nit's\n"; argv != want {
		t.Errorf("program argv = %q; want %q (shell quoting must survive op run)", argv, want)
	}

	env := readOut(t, probeEnv)
	for _, want := range []string{
		"SOME_TOKEN=resolved:op://Services/some-tool/token",
		"OTHER_TOKEN=resolved:op://Services/other-tool/token",
		"DEBUG=1",
		"NOTICE=plain-value",
	} {
		if !envHasLine(env, want) {
			t.Errorf("program env missing line %q\n--- env ---\n%s", want, env)
		}
	}

	log := readOut(t, opLog)
	if strings.Count(log, "\n") != 1 || !strings.HasPrefix(log, "opchain [primary] [--read] [op] [run] [--]") {
		t.Errorf("op invocation log = %q; want exactly one opchain op run launch", log)
	}
	if strings.Contains(log, "[read]") {
		t.Errorf("per-reference op read ran; log = %q", log)
	}
	if !strings.Contains(log, "["+probe+"]") {
		t.Errorf("launch log missing program path; log = %q", log)
	}
}

// When `op run` cannot resolve a reference it must exit non-zero without
// starting the program: the wrapper inherits that failure (fail-closed
// down-loop instead of running the service without its secrets).
func TestExec_ResolutionFailureNeverStartsProgram(t *testing.T) {
	dir := t.TempDir()
	binDir := setupBinDir(t)
	writeFakeOpchain(t, binDir)
	writeFakeOp(t, binDir)
	probe := writeProbeProgram(t, dir)

	probeArgv := filepath.Join(dir, "probe.argv")
	probeEnv := filepath.Join(dir, "probe.env")
	probePID := filepath.Join(dir, "probe.pid")
	opLog := filepath.Join(dir, "op.log")

	g := &Generator{Dir: filepath.Join(dir, "wrappers")}
	wrapperPath, err := g.Generate(execTestService(probe))
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}

	code := runWrapper(t, wrapperPath, binDir,
		"OP_LOG="+opLog, "PROBE_ARGV="+probeArgv, "PROBE_ENV="+probeEnv, "PROBE_PID="+probePID,
		"FAKE_RESOLVE_FAIL=1")
	if code == 0 {
		t.Fatal("wrapper exited 0; want non-zero when resolution fails")
	}
	if code != 42 {
		t.Errorf("wrapper exited %d; want the resolver's exit code 42 propagated via exec", code)
	}
	for _, path := range []string{probeArgv, probeEnv, probePID} {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("program ran despite failed resolution (%s exists)", path)
		}
	}
}

// Without opchain the wrapper must fall back to bare `op run` and still
// deliver resolved values.
func TestExec_FallsBackToBareOpRun(t *testing.T) {
	dir := t.TempDir()
	binDir := setupBinDir(t)
	writeFakeOp(t, binDir) // no opchain on PATH
	probe := writeProbeProgram(t, dir)

	probeArgv := filepath.Join(dir, "probe.argv")
	probeEnv := filepath.Join(dir, "probe.env")
	probePID := filepath.Join(dir, "probe.pid")
	opLog := filepath.Join(dir, "op.log")

	g := &Generator{Dir: filepath.Join(dir, "wrappers")}
	wrapperPath, err := g.Generate(execTestService(probe))
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}

	code := runWrapper(t, wrapperPath, binDir, "OP_LOG="+opLog, "PROBE_ARGV="+probeArgv, "PROBE_ENV="+probeEnv, "PROBE_PID="+probePID)
	if code != 0 {
		t.Fatalf("wrapper exited %d; want 0", code)
	}

	env := readOut(t, probeEnv)
	if !envHasLine(env, "SOME_TOKEN=resolved:op://Services/some-tool/token") {
		t.Errorf("program env missing resolved secret\n--- env ---\n%s", env)
	}

	log := readOut(t, opLog)
	if strings.Count(log, "\n") != 1 || !strings.HasPrefix(log, "op [run] [--]") {
		t.Errorf("op invocation log = %q; want exactly one bare op run launch", log)
	}
}

// The wrapper must exec (not fork) its launcher. These fake tools exec
// the probe, so matching PIDs detects a wrapper that forks its launcher.
// Real `op run` starts the service in a subprocess, not in the launcher's PID.
func TestExec_ReplacesWrapperProcessWithLauncher(t *testing.T) {
	dir := t.TempDir()
	binDir := setupBinDir(t)
	writeFakeOpchain(t, binDir)
	writeFakeOp(t, binDir)
	probe := writeProbeProgram(t, dir)

	probePID := filepath.Join(dir, "probe.pid")
	opLog := filepath.Join(dir, "op.log")
	pidFile := filepath.Join(dir, "wrapper.pid")

	g := &Generator{Dir: filepath.Join(dir, "wrappers")}
	wrapperPath, err := g.Generate(execTestService(probe))
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}

	// Record the shell PID, then exec the wrapper in that same PID. If the
	// wrapper and the op tools all exec, the probe sees the same PID.
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatalf("find bash: %v", err)
	}
	cmd := exec.Command(bash, "-c", `echo $$ > "$1"; exec "$2"`, "bash", pidFile, wrapperPath)
	env := []string{
		"PATH=" + binDir,
		"HOME=" + os.Getenv("HOME"),
		"OP_LOG=" + opLog, "PROBE_ARGV=" + filepath.Join(dir, "probe.argv"),
		"PROBE_ENV=" + filepath.Join(dir, "probe.env"), "PROBE_PID=" + probePID,
	}
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("run wrapper: %v\n%s", err, out)
	}

	recorded := strings.TrimSpace(readOut(t, pidFile))
	probeRecorded := strings.TrimSpace(readOut(t, probePID))
	if recorded != probeRecorded {
		t.Errorf("wrapper did not exec its launcher: shell PID %s != fake launcher PID %s", recorded, probeRecorded)
	}
}

// A service with a set opchainIdentity launches exactly once through
// `opchain <identity> --read op run`, with its secrets resolved, and never
// through bare op.
func TestExec_SetIdentityRunsThroughOpchain(t *testing.T) {
	dir := t.TempDir()
	binDir := setupBinDir(t)
	writeFakeOpchain(t, binDir)
	writeFakeOp(t, binDir) // must not be used
	probe := writeProbeProgram(t, dir)
	probeVars := filepath.Join(dir, "probe-environ")
	opLog := filepath.Join(dir, "op.log")

	svc := execTestService(probe)
	svc.OpchainIdentity = "assistant"
	g := &Generator{Dir: filepath.Join(dir, "wrappers")}
	wrapperPath, err := g.Generate(svc)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}

	code := runWrapper(t, wrapperPath, binDir, "FAKE_IDENTITY=assistant", "OP_LOG="+opLog,
		"PROBE_ARGV="+filepath.Join(dir, "probe.argv"), "PROBE_ENV="+probeVars, "PROBE_PID="+filepath.Join(dir, "probe.pid"))
	if code != 0 {
		t.Fatalf("wrapper exit = %d, want 0", code)
	}
	log := strings.Split(strings.TrimRight(readOut(t, opLog), "\n"), "\n")
	if len(log) != 1 || !strings.HasPrefix(log[0], "opchain [assistant] [--read] [op] [run] [--]") {
		t.Errorf("op log = %q, want one opchain assistant op run line", log)
	}
	if vars := readOut(t, probeVars); !envHasLine(vars, "SOME_TOKEN=resolved:op://Services/some-tool/token") {
		t.Errorf("SOME_TOKEN not resolved into the program environment:\n%s", vars)
	}
}

// Without opchain, a service with a set identity does not start: the
// wrapper exits 127 and neither bare op nor the program runs.
func TestExec_SetIdentityWithoutOpchainRefuses(t *testing.T) {
	dir := t.TempDir()
	binDir := setupBinDir(t)
	writeFakeOp(t, binDir) // present, and must still not run
	probe := writeProbeProgram(t, dir)
	probeArgv := filepath.Join(dir, "probe.argv")
	opLog := filepath.Join(dir, "op.log")

	svc := execTestService(probe)
	svc.OpchainIdentity = "assistant"
	g := &Generator{Dir: filepath.Join(dir, "wrappers")}
	wrapperPath, err := g.Generate(svc)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}

	code := runWrapper(t, wrapperPath, binDir, "OP_LOG="+opLog, "PROBE_ARGV="+probeArgv,
		"PROBE_ENV="+filepath.Join(dir, "probe-environ"), "PROBE_PID="+filepath.Join(dir, "probe.pid"))
	if code != 127 {
		t.Errorf("wrapper exit = %d, want 127", code)
	}
	for _, p := range []string{opLog, probeArgv} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s exists (err %v): bare op or the program ran", p, err)
		}
	}
}
