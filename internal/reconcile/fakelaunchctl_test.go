// Owns: fake launchctl behavior for lifecycle tests; does NOT own subprocesses.
package reconcile

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dungle-scrubs/svcs-macos/internal/launchctl"
)

// fakeRunner is a verb-dispatched launchctl.Runner. Test setup wires per-verb
// callbacks rather than queuing responses, which makes scenarios easier to
// follow than counting positions in a slice.
type fakeRunner struct {
	t         *testing.T
	bootout   func(label string) (exitCode int, stderr string)
	print     func(label string) (exitCode int, stdout, stderr string)
	bootstrap func(plistPath string) (exitCode int, stderr string)
	kickstart func(label string) (exitCode int, stderr string)

	calls []fakeCall
}

type fakeCall struct {
	verb string // bootout, print, bootstrap, kickstart
	arg  string // label (or plist path for bootstrap)
}

func newFakeRunner(t *testing.T) *fakeRunner {
	t.Helper()
	return &fakeRunner{t: t}
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) (launchctl.RunResult, error) {
	if name != "launchctl" {
		f.t.Fatalf("fakeRunner: unexpected binary %q", name)
	}
	if len(args) == 0 {
		f.t.Fatalf("fakeRunner: empty args")
	}
	verb := args[0]
	switch verb {
	case "bootout":
		// args: bootout gui/<UID>/<label>
		label := strings.TrimPrefix(args[1], "gui/")
		if i := strings.Index(label, "/"); i >= 0 {
			label = label[i+1:]
		}
		f.calls = append(f.calls, fakeCall{verb: "bootout", arg: label})
		if f.bootout == nil {
			f.t.Fatalf("fakeRunner: bootout(%s) not stubbed", label)
		}
		exit, stderr := f.bootout(label)
		return launchctl.RunResult{ExitCode: exit, Stderr: []byte(stderr)}, nil
	case "print":
		label := strings.TrimPrefix(args[1], "gui/")
		if i := strings.Index(label, "/"); i >= 0 {
			label = label[i+1:]
		}
		f.calls = append(f.calls, fakeCall{verb: "print", arg: label})
		if f.print == nil {
			f.t.Fatalf("fakeRunner: print(%s) not stubbed", label)
		}
		exit, stdout, stderr := f.print(label)
		return launchctl.RunResult{ExitCode: exit, Stdout: []byte(stdout), Stderr: []byte(stderr)}, nil
	case "bootstrap":
		// args: bootstrap gui/<UID> <plistPath>
		if len(args) < 3 {
			f.t.Fatalf("fakeRunner: bootstrap needs 3 args, got %v", args)
		}
		plistPath := args[2]
		f.calls = append(f.calls, fakeCall{verb: "bootstrap", arg: plistPath})
		if f.bootstrap == nil {
			f.t.Fatalf("fakeRunner: bootstrap(%s) not stubbed", plistPath)
		}
		exit, stderr := f.bootstrap(plistPath)
		return launchctl.RunResult{ExitCode: exit, Stderr: []byte(stderr)}, nil
	case "kickstart":
		// args: kickstart gui/<UID>/<label>
		if len(args) != 2 {
			f.t.Fatalf("fakeRunner: kickstart must not kill the job, got %v", args)
		}
		target := args[1]
		label := strings.TrimPrefix(target, "gui/")
		if i := strings.Index(label, "/"); i >= 0 {
			label = label[i+1:]
		}
		f.calls = append(f.calls, fakeCall{verb: "kickstart", arg: label})
		if f.kickstart == nil {
			f.t.Fatalf("fakeRunner: kickstart(%s) not stubbed", label)
		}
		exit, stderr := f.kickstart(label)
		return launchctl.RunResult{ExitCode: exit, Stderr: []byte(stderr)}, nil
	}
	f.t.Fatalf("fakeRunner: unknown verb %q", verb)
	return launchctl.RunResult{}, errors.New("unreachable")
}

// callsFor returns the recorded verbs for a given label/path.
func (f *fakeRunner) callsFor(arg string) []string {
	var out []string
	for _, c := range f.calls {
		if c.arg == arg {
			out = append(out, c.verb)
		}
	}
	return out
}

// allVerbs returns the verbs of every recorded call, in order.
func (f *fakeRunner) allVerbs() []string {
	out := make([]string, 0, len(f.calls))
	for _, c := range f.calls {
		out = append(out, c.verb)
	}
	return out
}

// modelTeardown rejects bootstrap with error 5 until Print observes removal.
func (f *fakeRunner) modelTeardown(polls int) {
	pending, loaded, tearingDown := 0, true, false
	f.bootout = func(string) (int, string) {
		pending, tearingDown = polls, true
		return 0, ""
	}
	f.print = func(string) (int, string, string) {
		if tearingDown {
			if pending > 0 {
				pending--
				return 0, "", ""
			}
			loaded, tearingDown = false, false
		}
		if loaded {
			return 0, "", ""
		}
		return launchctl.PrintExitNotLoaded, "", launchctl.PrintStderrNotLoaded
	}
	f.bootstrap = func(string) (int, string) {
		if tearingDown {
			return 5, "Bootstrap failed: 5: Input/output error"
		}
		loaded = true
		return 0, ""
	}
	f.kickstart = func(string) (int, string) { return 0, "" }
}
