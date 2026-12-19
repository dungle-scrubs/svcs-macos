package doctor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/dungle-scrubs/svcs-macos/internal/redact"
	"github.com/dungle-scrubs/svcs-macos/internal/wrapper"
)

// ExecOpChecker shells out for the auth + resolution probes behind the
// opAuth and opResolves checks.
//
// It mirrors the wrapper's launch path: when `opchain` is on PATH it
// probes through `opchain <identity> --read op ...`, because that is what
// the wrapper will run at launch. Bare `op` is the fallback only for the
// default identity when opchain is absent - matching the wrapper's
// `command -v opchain` branch; a set identity has no fallback.
//
// The resolution probe runs `op run` exactly like the wrapper: the op://
// reference travels in the environment and `op run` injects the resolved
// value into a no-op child, which discards it. Only the success/failure of
// the probe is propagated, matching RFC § doctor's "MUST discard the
// returned value immediately" requirement.
type ExecOpChecker struct {
	Bin string // path to op; defaults to "op"
}

// opProbeEnv is the environment variable the Read probe exports so `op
// run` has a reference to resolve, mirroring how wrappers carry refs.
const opProbeEnv = "SVCS_OP_PROBE"

// probeNoOp is the no-op program the Read probe launches through `op run`;
// it runs only after every reference resolved and prints nothing.
const probeNoOp = "/usr/bin/true"

// identityOf returns the opchain identity a service's probes run under:
// its own, or the default when it sets none.
func identityOf(identity string) string {
	if identity == "" {
		return wrapper.DefaultOpchainIdentity
	}
	return identity
}

// opchainCommand returns the argv that runs `op <args...>` through opchain
// under identity (the default when ""), or nil when opchain is not on PATH.
func opchainCommand(identity string, args ...string) []string {
	bin, err := exec.LookPath("opchain")
	if err != nil {
		return nil
	}
	return append([]string{bin, identityOf(identity), "--read", "op"}, args...)
}

// probePath describes the command WhoAmI/Read run for identity, for check
// details: "opchain primary --read op", "op", or, for a set identity with
// no opchain, the missing opchain.
func probePath(identity string) string {
	switch {
	case opchainCommand(identity) != nil:
		return "opchain " + identityOf(identity) + " --read op"
	case identity != "":
		return "opchain " + identity + " (opchain not on PATH)"
	default:
		return "op"
	}
}

// errNoOpchain is the probe outcome for a set identity without opchain:
// the wrapper refuses to start such a service, so the probe fails too.
var errNoOpchain = errors.New("opchain is not on PATH; a service that sets opchainIdentity never falls back to bare op")

// probe runs `op <args...>` the way the wrapper launches a service under
// identity: through opchain when it is on PATH; through bare op only for
// the default identity.
func (e ExecOpChecker) probe(ctx context.Context, identity string, extraEnv []string, args ...string) error {
	if argv := opchainCommand(identity, args...); argv != nil {
		return e.run(ctx, argv, extraEnv...)
	}
	if identity != "" {
		return errNoOpchain
	}
	return e.run(ctx, append([]string{e.opBin()}, args...), extraEnv...)
}

// WhoAmI runs the auth probe (`whoami`) under identity through the
// wrapper's launch path and returns nil on exit 0.
func (e ExecOpChecker) WhoAmI(ctx context.Context, identity string) error {
	return e.probe(ctx, identity, nil, "whoami")
}

// Read probes that ref resolves under identity, using the wrapper's exact
// mechanism: `op run -- <no-op>` with ref exported in the environment.
// `op run` exits non-zero without starting the child when the reference
// does not resolve; when it does, the resolved value lands only in the
// no-op child's environment and is never returned to anyone.
func (e ExecOpChecker) Read(ctx context.Context, identity, ref string) error {
	return e.probe(ctx, identity, []string{opProbeEnv + "=" + ref}, "run", "--", probeNoOp)
}

func (e ExecOpChecker) opBin() string {
	if e.Bin != "" {
		return e.Bin
	}
	return "op"
}

// run executes argv, scrubbing op:// references out of any stderr the
// child produces so error messages cannot leak vault/item names. extraEnv
// entries are appended to the inherited environment (used to hand the Read
// probe's reference to `op run`).
func (e ExecOpChecker) run(ctx context.Context, argv []string, extraEnv ...string) error {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	var stderr strings.Builder
	cmd.Stderr = redactWriter{&stderr}
	// Drain stdout to /dev/null implicitly: we don't set cmd.Stdout, so
	// exec.Cmd discards it.
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("%s: %s", err, msg)
		}
		return err
	}
	return nil
}

// redactWriter is an io.Writer that scrubs op:// references on the fly.
// Used for stderr so error messages from `op` cannot leak vault/item names.
type redactWriter struct {
	*strings.Builder
}

func (w redactWriter) Write(p []byte) (int, error) {
	w.Builder.WriteString(redact.Redact(string(p)))
	return len(p), nil
}
