// Owns: launchctl classification and argv tests; does NOT own real launchd services.
package launchctl

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// fakeRunner is a deterministic Runner for tests. Each call records the
// invocation and returns the next queued response.
type fakeRunner struct {
	calls     []call
	responses []response
}

type call struct {
	name string
	args []string
}

type response struct {
	res RunResult
	err error
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) (RunResult, error) {
	f.calls = append(f.calls, call{name: name, args: append([]string(nil), args...)})
	if len(f.responses) == 0 {
		return RunResult{}, errors.New("fakeRunner: no response queued")
	}
	r := f.responses[0]
	f.responses = f.responses[1:]
	return r.res, r.err
}

func (f *fakeRunner) push(exit int, stdout, stderr string, runErr error) {
	f.responses = append(f.responses, response{
		res: RunResult{ExitCode: exit, Stdout: []byte(stdout), Stderr: []byte(stderr)},
		err: runErr,
	})
}

func newClientWithFake() (*Client, *fakeRunner) {
	f := &fakeRunner{}
	c := NewWithRunner(501, f)
	return c, f
}

// --- Bootout ----------------------------------------------------------------

func TestBootout(t *testing.T) {
	cases := []struct {
		name      string
		exit      int
		stderr    string
		want      BootoutOutcome
		wantErr   bool
		errSubstr string
	}{
		{"success was loaded", 0, "", BootoutSuccessWasLoaded, false, ""},
		{"success not loaded", BootoutExitNotLoaded, "Boot-out failed: 3: No such process", BootoutSuccessNotLoaded, false, ""},
		{"exit 3 with unrelated stderr propagates", BootoutExitNotLoaded, "Boot-out failed: 3: Some other reason", 0, true, "Some other reason"},
		{"non-zero exit propagates", 5, "permission denied", 0, true, "permission denied"},
		{"non-zero exit empty stderr propagates", 9, "", 0, true, "exit code 9"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cli, f := newClientWithFake()
			f.push(c.exit, "", c.stderr, nil)

			got, err := cli.Bootout(context.Background(), "com.svcs.x")
			if c.wantErr {
				if err == nil {
					t.Fatalf("expected error, got outcome=%v", got)
				}
				if c.errSubstr != "" && !strings.Contains(err.Error(), c.errSubstr) {
					t.Errorf("error %q should contain %q", err.Error(), c.errSubstr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != c.want {
				t.Errorf("outcome = %v, want %v", got, c.want)
			}
		})
	}
}

func TestBootout_InvokesCorrectArgs(t *testing.T) {
	cli, f := newClientWithFake()
	f.push(0, "", "", nil)

	if _, err := cli.Bootout(context.Background(), "com.svcs.x"); err != nil {
		t.Fatalf("Bootout: %v", err)
	}
	if len(f.calls) != 1 {
		t.Fatalf("expected 1 call, got %d", len(f.calls))
	}
	c := f.calls[0]
	if c.name != "launchctl" {
		t.Errorf("name = %q", c.name)
	}
	want := []string{"bootout", "gui/501/com.svcs.x"}
	if !equalSlices(c.args, want) {
		t.Errorf("args = %v, want %v", c.args, want)
	}
}

// --- Print ------------------------------------------------------------------

func TestPrint(t *testing.T) {
	cases := []struct {
		name      string
		exit      int
		stderr    string
		stdout    string
		want      LoadedState
		wantErr   bool
		errSubstr string
	}{
		{"loaded", PrintExitLoaded, "", "label = com.svcs.x\n", StateLoaded, false, ""},
		{"not loaded", PrintExitNotLoaded, "Could not find service \"com.svcs.x\" in domain for user gui: 501", "", StateNotLoaded, false, ""},
		{"exit 113 unrelated stderr propagates", PrintExitNotLoaded, "permission denied", "", 0, true, "permission denied"},
		{"other non-zero exit propagates", 5, "boom", "", 0, true, "boom"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cli, f := newClientWithFake()
			f.push(c.exit, c.stdout, c.stderr, nil)

			state, raw, err := cli.Print(context.Background(), "com.svcs.x")
			if c.wantErr {
				if err == nil {
					t.Fatalf("expected error, got state=%v raw=%q", state, raw)
				}
				if c.errSubstr != "" && !strings.Contains(err.Error(), c.errSubstr) {
					t.Errorf("error %q should contain %q", err.Error(), c.errSubstr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if state != c.want {
				t.Errorf("state = %v, want %v", state, c.want)
			}
			if state == StateLoaded && string(raw) != c.stdout {
				t.Errorf("raw = %q, want %q", raw, c.stdout)
			}
		})
	}
}

func TestPrint_InvokesCorrectArgs(t *testing.T) {
	cli, f := newClientWithFake()
	f.push(0, "label = com.svcs.x\n", "", nil)

	if _, _, err := cli.Print(context.Background(), "com.svcs.x"); err != nil {
		t.Fatalf("Print: %v", err)
	}
	c := f.calls[0]
	want := []string{"print", "gui/501/com.svcs.x"}
	if !equalSlices(c.args, want) {
		t.Errorf("args = %v, want %v", c.args, want)
	}
}

// --- Bootstrap --------------------------------------------------------------

func TestBootstrap_Success(t *testing.T) {
	cli, f := newClientWithFake()
	f.push(0, "", "", nil)

	if err := cli.Bootstrap(context.Background(), "/Users/test/Library/LaunchAgents/com.svcs.x.plist"); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	c := f.calls[0]
	want := []string{"bootstrap", "gui/501", "/Users/test/Library/LaunchAgents/com.svcs.x.plist"}
	if !equalSlices(c.args, want) {
		t.Errorf("args = %v, want %v", c.args, want)
	}
}

func TestBootstrap_RetriesTransientInputOutputRace(t *testing.T) {
	oldDelay := bootstrapRetryDelay
	bootstrapRetryDelay = 0
	t.Cleanup(func() { bootstrapRetryDelay = oldDelay })

	cli, f := newClientWithFake()
	f.push(5, "", "Bootstrap failed: 5: Input/output error", nil)
	f.push(0, "", "", nil)

	if err := cli.Bootstrap(context.Background(), "/x.plist"); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	if len(f.calls) != 2 {
		t.Fatalf("calls = %d, want 2", len(f.calls))
	}
}

func TestBootstrap_PropagatesError(t *testing.T) {
	cli, f := newClientWithFake()
	f.push(5, "", "Bootstrap failed: 5: Operation not permitted", nil)

	err := cli.Bootstrap(context.Background(), "/x.plist")
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "Operation not permitted") {
		t.Errorf("err = %v", err)
	}
	if len(f.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(f.calls))
	}
}

// --- Kickstart --------------------------------------------------------------

func TestKickstart_InvokesWithoutKill(t *testing.T) {
	cli, f := newClientWithFake()
	f.push(0, "", "", nil)

	if err := cli.Kickstart(context.Background(), "com.svcs.x"); err != nil {
		t.Fatalf("Kickstart: %v", err)
	}
	c := f.calls[0]
	want := []string{"kickstart", "gui/501/com.svcs.x"}
	if !equalSlices(c.args, want) {
		t.Errorf("args = %v, want %v", c.args, want)
	}
}

func TestKickstart_PropagatesError(t *testing.T) {
	cli, f := newClientWithFake()
	f.push(3, "", "kickstart failed", nil)

	if err := cli.Kickstart(context.Background(), "com.svcs.x"); err == nil {
		t.Fatal("expected error")
	}
}

// --- Domain construction ----------------------------------------------------

func TestDomain(t *testing.T) {
	cli, _ := newClientWithFake()
	if got := cli.Domain(); got != "gui/501" {
		t.Errorf("Domain = %q, want gui/501", got)
	}
}

// --- helpers ---------------------------------------------------------------

func equalSlices(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestWaitUnloaded_PollsUntilNotLoaded(t *testing.T) {
	cli, f := newClientWithFake()
	f.push(0, "", "", nil)
	f.push(0, "", "", nil)
	f.push(PrintExitNotLoaded, "", PrintStderrNotLoaded, nil)
	start := time.Now()
	if err := cli.WaitUnloaded(context.Background(), "com.svcs.x", time.Second); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < 180*time.Millisecond {
		t.Fatalf("polling was too fast: %v", elapsed)
	}
	if len(f.calls) != 3 {
		t.Fatalf("calls = %d, want 3", len(f.calls))
	}
	for _, c := range f.calls {
		if !equalSlices(c.args, []string{"print", "gui/501/com.svcs.x"}) {
			t.Fatalf("unexpected call: %v", c)
		}
	}
}

func TestWaitUnloaded_TimesOut(t *testing.T) {
	cli, f := newClientWithFake()
	for i := 0; i < 100; i++ {
		f.push(0, "", "", nil)
	}
	start := time.Now()
	err := cli.WaitUnloaded(context.Background(), "com.svcs.stuck", 150*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "com.svcs.stuck") {
		t.Fatalf("expected labelled deadline error, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("wait exceeded bound: %v", elapsed)
	}
}

func TestWaitUnloaded_PrintError(t *testing.T) {
	cli, f := newClientWithFake()
	f.push(5, "", "permission denied", nil)
	err := cli.WaitUnloaded(context.Background(), "com.svcs.x", time.Second)
	if err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("err = %v", err)
	}
	if len(f.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(f.calls))
	}
}

func TestWaitUnloaded_Cancelled(t *testing.T) {
	cli, f := newClientWithFake()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := cli.WaitUnloaded(ctx, "com.svcs.x", time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if len(f.calls) != 0 {
		t.Fatalf("unexpected print after cancellation: %v", f.calls)
	}
}
