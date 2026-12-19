// Owns: subprocess diagnostic regression tests; does NOT own launchd services.
package launchctl

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestExecRunner_Timeout(t *testing.T) {
	_, err := (ExecRunner{Timeout: 200 * time.Millisecond}).Run(context.Background(), "sleep", "5")
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout wrapping DeadlineExceeded, got %v", err)
	}
}

func TestExecRunner_Signal(t *testing.T) {
	_, err := (ExecRunner{}).Run(context.Background(), "sh", "-c", "kill -TERM $$")
	if err == nil || !strings.Contains(err.Error(), "signal terminated") || strings.Contains(err.Error(), "exit code -1") {
		t.Fatalf("expected signal diagnostic, got %v", err)
	}
}

func TestExecRunner_OrdinaryExit(t *testing.T) {
	res, err := (ExecRunner{}).Run(context.Background(), "sh", "-c", "printf output; printf problem >&2; exit 7")
	if err != nil || res.ExitCode != 7 || string(res.Stdout) != "output" || string(res.Stderr) != "problem" {
		t.Fatalf("result=%+v, err=%v", res, err)
	}
}

func TestExecRunner_Cancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := (ExecRunner{}).Run(ctx, "sleep", "5")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestExecRunner_ParentDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := (ExecRunner{Timeout: -1}).Run(ctx, "sleep", "5")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected parent deadline, got %v", err)
	}
}
