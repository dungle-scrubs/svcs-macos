// Owns: subprocess execution and diagnostics; does NOT own reconciliation.
package launchctl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"time"
)

// Runner abstracts subprocess execution so launchctl invocations are
// unit-testable without spawning real processes.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (RunResult, error)
}

// RunResult is the outcome of a subprocess invocation.
//
// A non-zero ExitCode is reported in RunResult, not as a Go error. err is
// reserved for execution failures, cancellation, timeouts, and signal deaths.
type RunResult struct {
	ExitCode int
	Stdout   []byte
	Stderr   []byte
}

// DefaultRunTimeout caps how long a single launchctl invocation may run.
// Tuned to be longer than launchctl's typical sub-second response and short
// enough that a wedged subprocess does not stall apply indefinitely.
const DefaultRunTimeout = 30 * time.Second

// ExecRunner is the production Runner. It uses exec.CommandContext with a
// timeout and captures stdout/stderr into separate buffers.
type ExecRunner struct {
	// Timeout overrides DefaultRunTimeout. Zero means "use default".
	// Negative means "no timeout".
	Timeout time.Duration
}

// Run executes name with args and returns the captured output.
func (r ExecRunner) Run(ctx context.Context, name string, args ...string) (RunResult, error) {
	timeout := r.Timeout
	if timeout == 0 {
		timeout = DefaultRunTimeout
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	cmd := exec.CommandContext(ctx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	res := RunResult{Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}

	if err == nil {
		return res, nil
	}
	if ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return res, fmt.Errorf("%s: timed out: %w", name, ctx.Err())
		}
		return res, fmt.Errorf("%s: cancelled: %w", name, ctx.Err())
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if status, ok := exitErr.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return res, fmt.Errorf("%s: terminated by signal %s: %w", name, status.Signal(), err)
		}
		res.ExitCode = exitErr.ExitCode()
		return res, nil
	}
	return res, err
}
