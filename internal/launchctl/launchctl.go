// Package launchctl wraps the macOS `launchctl` binary with classified
// outcomes and a mockable subprocess runner.
//
// Owns: subprocess invocation, exit-code/stderr classification per the spike
// signatures in sigs.go.
// Does NOT own: plist rendering, filesystem mutation, apply orchestration.
package launchctl

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"time"
)

// Client invokes launchctl against a fixed user domain (gui/<UID>).
type Client struct {
	uid    int
	runner Runner
}

// New returns a Client backed by the production ExecRunner.
func New(uid int) *Client {
	return &Client{uid: uid, runner: ExecRunner{}}
}

// NewWithRunner returns a Client backed by a custom Runner. Used in tests.
func NewWithRunner(uid int, r Runner) *Client {
	return &Client{uid: uid, runner: r}
}

// Domain returns the launchctl domain string for this client, e.g. "gui/501".
func (c *Client) Domain() string {
	return fmt.Sprintf("gui/%d", c.uid)
}

func (c *Client) target(label string) string {
	return c.Domain() + "/" + label
}

// BootoutOutcome distinguishes "teardown requested for a loaded job" from
// "the job was already not loaded" - the latter is idempotent success per the
// classifier in spike A-003.
type BootoutOutcome int

const (
	// BootoutSuccessWasLoaded means launchctl bootout returned exit 0; the job
	// was loaded, but teardown may still be pending.
	BootoutSuccessWasLoaded BootoutOutcome = iota
	// BootoutSuccessNotLoaded means launchctl bootout returned exit 3 with the
	// "No such process" stderr signature; the job was already not loaded.
	// Treated as idempotent success per RFC § Reconciliation.
	BootoutSuccessNotLoaded
)

// LoadedState is the result of `launchctl print` classification.
type LoadedState int

const (
	// StateLoaded means the label is currently loaded in the user's domain.
	StateLoaded LoadedState = iota
	// StateNotLoaded means the label is not loaded (exit 113 + stderr signature).
	StateNotLoaded
)

const bootstrapRetryAttempts = 4

// bootstrapRetryDelay spaces retries after launchd reports transient I/O during
// immediate bootout → bootstrap restart flows. Tests override this to avoid
// sleeping.
var bootstrapRetryDelay = 250 * time.Millisecond

// Bootout runs `launchctl bootout gui/<UID>/<label>`.
//
// Classification (A-003):
//   - exit 0                                 → BootoutSuccessWasLoaded
//   - exit 3 + stderr "No such process"      → BootoutSuccessNotLoaded
//   - anything else                          → error (stderr included verbatim)
func (c *Client) Bootout(ctx context.Context, label string) (BootoutOutcome, error) {
	res, err := c.runner.Run(ctx, "launchctl", "bootout", c.target(label))
	if err != nil {
		return 0, fmt.Errorf("launchctl bootout %s: %w", label, err)
	}
	if res.ExitCode == 0 {
		return BootoutSuccessWasLoaded, nil
	}
	if res.ExitCode == BootoutExitNotLoaded && bytes.Contains(res.Stderr, []byte(BootoutStderrNotLoaded)) {
		return BootoutSuccessNotLoaded, nil
	}
	return 0, classifyError("bootout", label, res)
}

// Print runs `launchctl print gui/<UID>/<label>`.
//
// Classification (A-002):
//   - exit 0   → StateLoaded; raw stdout is returned for `status --raw` passthrough
//   - exit 113 + stderr "Could not find service" → StateNotLoaded
//   - anything else → error
func (c *Client) Print(ctx context.Context, label string) (LoadedState, []byte, error) {
	res, err := c.runner.Run(ctx, "launchctl", "print", c.target(label))
	if err != nil {
		return 0, nil, fmt.Errorf("launchctl print %s: %w", label, err)
	}
	if res.ExitCode == PrintExitLoaded {
		return StateLoaded, res.Stdout, nil
	}
	if res.ExitCode == PrintExitNotLoaded && bytes.Contains(res.Stderr, []byte(PrintStderrNotLoaded)) {
		return StateNotLoaded, nil, nil
	}
	return 0, nil, classifyError("print", label, res)
}

// DefaultUnloadTimeout allows five seconds beyond the observed five-second
// launchd exit timeout. Callers can override it for slower teardown.
const DefaultUnloadTimeout = 10 * time.Second

// WaitUnloaded polls Print every 100 ms until launchd removes the label.
// Zero timeout uses DefaultUnloadTimeout.
func (c *Client) WaitUnloaded(ctx context.Context, label string, timeout time.Duration) error {
	if timeout == 0 {
		timeout = DefaultUnloadTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("wait for %s to unload: %w", label, err)
		}
		state, _, err := c.Print(ctx, label)
		if err != nil {
			return fmt.Errorf("wait for %s to unload: %w", label, err)
		}
		if state == StateNotLoaded {
			return nil
		}
		if err := sleepContext(ctx, 100*time.Millisecond); err != nil {
			return fmt.Errorf("wait for %s to unload: %w", label, err)
		}
	}
}

// Bootstrap runs `launchctl bootstrap gui/<UID> <plistPath>`.
//
// Any non-zero exit is propagated as an error. Use Print afterwards to verify
// the loaded state if recovery is needed.
func (c *Client) Bootstrap(ctx context.Context, plistPath string) error {
	var last RunResult
	for attempt := 1; attempt <= bootstrapRetryAttempts; attempt++ {
		res, err := c.runner.Run(ctx, "launchctl", "bootstrap", c.Domain(), plistPath)
		if err != nil {
			return fmt.Errorf("launchctl bootstrap %s: %w", plistPath, err)
		}
		if res.ExitCode == 0 {
			return nil
		}
		last = res
		if !isTransientBootstrapRace(res) || attempt == bootstrapRetryAttempts {
			break
		}
		if err := sleepContext(ctx, bootstrapRetryDelay*time.Duration(attempt)); err != nil {
			return fmt.Errorf("launchctl bootstrap %s: %w", plistPath, err)
		}
	}
	return classifyError("bootstrap", plistPath, last)
}

// isTransientBootstrapRace reports whether launchd returned the generic I/O
// error seen when bootstrap races a just-booted-out job teardown.
func isTransientBootstrapRace(res RunResult) bool {
	return res.ExitCode == 5 && bytes.Contains(res.Stderr, []byte("Bootstrap failed: 5: Input/output error"))
}

// sleepContext sleeps unless the caller's context is cancelled first.
func sleepContext(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Kickstart starts a loaded job without killing an already-running instance.
func (c *Client) Kickstart(ctx context.Context, label string) error {
	res, err := c.runner.Run(ctx, "launchctl", "kickstart", c.target(label))
	if err != nil {
		return fmt.Errorf("launchctl kickstart %s: %w", label, err)
	}
	if res.ExitCode != 0 {
		return classifyError("kickstart", label, res)
	}
	return nil
}

// classifyError formats a non-zero-exit launchctl invocation as an error,
// preserving the trimmed stderr so callers can match on the substring.
func classifyError(verb, target string, res RunResult) error {
	stderr := strings.TrimSpace(string(res.Stderr))
	if stderr == "" {
		return fmt.Errorf("launchctl %s %s: exit code %d (no stderr)", verb, target, res.ExitCode)
	}
	return fmt.Errorf("launchctl %s %s: exit code %d: %s", verb, target, res.ExitCode, stderr)
}
