// Package doctor performs read-only validation of an svcs config and
// the surrounding runtime state.
//
// Owns: orchestrating per-service + global checks and producing a Report.
// Does NOT own: state mutation. doctor MUST NOT modify any plist, wrapper,
// state file, or launchctl job.
package doctor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/dungle-scrubs/svcs-macos/internal/config"
	"github.com/dungle-scrubs/svcs-macos/internal/launchctl"
	"github.com/dungle-scrubs/svcs-macos/internal/marker"
	"github.com/dungle-scrubs/svcs-macos/internal/plist"
)

// Status is the outcome of one check.
type Status int

const (
	// StatusPass means the check succeeded.
	StatusPass Status = iota
	// StatusFail means the check ran and the system is in a bad state.
	StatusFail
	// StatusSkip means the check did not run because it was inapplicable
	// (e.g., logDir for a service without logs declared).
	StatusSkip
)

func (s Status) String() string {
	switch s {
	case StatusPass:
		return "pass"
	case StatusFail:
		return "fail"
	case StatusSkip:
		return "skip"
	}
	return "unknown"
}

// CheckResult is a single line in the report.
type CheckResult struct {
	Service string // empty for global checks
	Check   string
	Status  Status
	Detail  string
}

// Report is the aggregate doctor output.
type Report struct {
	Results []CheckResult
}

// FailedCount is the number of StatusFail results in the report.
func (r *Report) FailedCount() int {
	n := 0
	for _, x := range r.Results {
		if x.Status == StatusFail {
			n++
		}
	}
	return n
}

// LaunchctlChecker is the subset of launchctl behavior doctor uses.
type LaunchctlChecker interface {
	Print(ctx context.Context, label string) (launchctl.LoadedState, []byte, error)
}

// OpChecker abstracts `op` invocations for testability.
//
// Read MUST NOT return the resolved secret value (RFC § doctor); the
// production implementation should discard the resolved value as soon as it
// confirms the read succeeded.
//
// identity is the service's opchainIdentity; "" means the default.
type OpChecker interface {
	WhoAmI(ctx context.Context, identity string) error
	Read(ctx context.Context, identity, ref string) error
}

// Doctor is the read-only inspector. Build with the production launchctl
// client + ExecOpChecker for normal use; substitute fakes in tests.
type Doctor struct {
	Incomplete      bool
	LaunchAgentsDir string
	InstallID       string
	LaunchCtl       LaunchctlChecker
	Op              OpChecker
}

// Run executes every applicable check across cfg's services and returns a
// Report. Run never mutates state.
func (d *Doctor) Run(ctx context.Context, cfg *config.Config, warns []config.Warning) *Report {
	r := &Report{}

	// Schema is implicit: if cfg parsed, it validated. Surface any warnings
	// as global skip-style entries so the user sees them in the report.
	if d.Incomplete {
		r.add(CheckResult{Check: "schema", Status: StatusFail, Detail: "incomplete configuration, see fragment diagnostics"})
	} else {
		r.add(CheckResult{Check: "schema", Status: StatusPass, Detail: "config validates against the embedded JSON Schema"})
	}
	for _, w := range warns {
		r.add(CheckResult{Service: w.Service, Check: "config-warning [" + w.Code + "]", Status: StatusFail, Detail: w.Message})
	}

	// op whoami: once per identity that a service with secrets uses. When
	// an identity's probe fails, its services' op:// checks are skipped.
	// The default identity reports as "opAuth", a set one as
	// "opAuth.<identity>".
	auth := map[string]bool{}
	for _, s := range cfg.Services {
		if s.HasSecrets {
			auth[s.OpchainIdentity] = false
		}
	}
	identities := make([]string, 0, len(auth))
	for id := range auth {
		identities = append(identities, id)
	}
	sort.Strings(identities)
	for _, id := range identities {
		check := "opAuth"
		if id != "" {
			check += "." + id
		}
		if err := d.Op.WhoAmI(ctx, id); err != nil {
			r.add(CheckResult{Check: check, Status: StatusFail, Detail: "auth probe via " + probePath(id) + " failed: " + err.Error() + " — subsequent op:// checks skipped"})
		} else {
			auth[id] = true
			r.add(CheckResult{Check: check, Status: StatusPass, Detail: "auth probe via " + probePath(id) + " succeeded"})
		}
	}

	names := make([]string, 0, len(cfg.Services))
	for n := range cfg.Services {
		names = append(names, n)
	}
	sort.Strings(names)

	for _, name := range names {
		svc := cfg.Services[name]
		d.checkService(ctx, r, svc, auth)
	}
	return r
}

func (d *Doctor) checkService(ctx context.Context, r *Report, svc *config.Service, auth map[string]bool) {
	r.add(checkExecutable(svc))
	r.add(checkWorkingDirectory(svc))
	for _, c := range checkLogDirs(svc) {
		r.add(c)
	}
	r.add(checkPlistRender(svc, d.InstallID))
	r.add(checkInstalledPlist(svc, d.LaunchAgentsDir, d.InstallID))
	r.add(d.checkLabelVisible(ctx, svc))

	if svc.HasSecrets {
		if !auth[svc.OpchainIdentity] {
			// Subsumed by the identity's opAuth fail message; mark per-service skip.
			r.add(CheckResult{Service: svc.Name, Check: "opResolves", Status: StatusSkip, Detail: "skipped: auth probe unavailable"})
		} else {
			for _, c := range d.checkOpResolves(ctx, svc) {
				r.add(c)
			}
		}
	}

	if svc.Health != nil && svc.Health.Command != "" {
		r.add(checkHealth(ctx, svc))
	} else {
		r.add(CheckResult{Service: svc.Name, Check: "healthCommand", Status: StatusSkip, Detail: "no health.command declared"})
	}
}

func (r *Report) add(c CheckResult) { r.Results = append(r.Results, c) }

// --- individual checks ------------------------------------------------------

func checkExecutable(svc *config.Service) CheckResult {
	res := CheckResult{Service: svc.Name, Check: "executable"}
	info, err := os.Stat(svc.Command)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		res.Status, res.Detail = StatusFail, fmt.Sprintf("command %q does not exist", svc.Command)
	case err != nil:
		res.Status, res.Detail = StatusFail, fmt.Sprintf("stat %q: %v", svc.Command, err)
	case info.IsDir():
		res.Status, res.Detail = StatusFail, fmt.Sprintf("command %q is a directory", svc.Command)
	case info.Mode().Perm()&0o111 == 0:
		res.Status, res.Detail = StatusFail, fmt.Sprintf("command %q is not executable (mode %o)", svc.Command, info.Mode().Perm())
	default:
		res.Status, res.Detail = StatusPass, fmt.Sprintf("%q exists and is executable", svc.Command)
	}
	return res
}

func checkWorkingDirectory(svc *config.Service) CheckResult {
	res := CheckResult{Service: svc.Name, Check: "workingDirectory"}
	if svc.WorkingDirectory == "" {
		res.Status, res.Detail = StatusSkip, "not set"
		return res
	}
	info, err := os.Stat(svc.WorkingDirectory)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		res.Status, res.Detail = StatusFail, fmt.Sprintf("workingDirectory %q does not exist", svc.WorkingDirectory)
	case err != nil:
		res.Status, res.Detail = StatusFail, err.Error()
	case !info.IsDir():
		res.Status, res.Detail = StatusFail, fmt.Sprintf("workingDirectory %q is not a directory", svc.WorkingDirectory)
	default:
		res.Status, res.Detail = StatusPass, fmt.Sprintf("%q exists and is a directory", svc.WorkingDirectory)
	}
	return res
}

func checkLogDirs(svc *config.Service) []CheckResult {
	if svc.Logs == nil || (svc.Logs.Stdout == "" && svc.Logs.Stderr == "") {
		// D-015: skip log dir check when no logs declared.
		return []CheckResult{{Service: svc.Name, Check: "logDir", Status: StatusSkip, Detail: "no logs declared"}}
	}
	out := make([]CheckResult, 0, 2)
	for label, path := range map[string]string{"logDir.stdout": svc.Logs.Stdout, "logDir.stderr": svc.Logs.Stderr} {
		if path == "" {
			continue
		}
		dir := filepath.Dir(path)
		info, err := os.Stat(dir)
		res := CheckResult{Service: svc.Name, Check: label}
		switch {
		case errors.Is(err, fs.ErrNotExist):
			res.Status, res.Detail = StatusFail, fmt.Sprintf("log dir %q does not exist", dir)
		case err != nil:
			res.Status, res.Detail = StatusFail, err.Error()
		case !info.IsDir():
			res.Status, res.Detail = StatusFail, fmt.Sprintf("%q is not a directory", dir)
		default:
			res.Status, res.Detail = StatusPass, fmt.Sprintf("%q exists", dir)
		}
		out = append(out, res)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Check < out[j].Check })
	return out
}

// checkPlistRender confirms plist.Render produces valid bytes for svc.
// Validity is established by the rendered bytes round-tripping through the
// plist parser via marker.ParseTuple — that's a real plist parse.
func checkPlistRender(svc *config.Service, installID string) CheckResult {
	res := CheckResult{Service: svc.Name, Check: "plistValid"}
	wrapperPath := ""
	if svc.HasSecrets {
		// Pretend a wrapper exists for render purposes — the byte-level
		// validity doesn't depend on the wrapper file actually existing.
		wrapperPath = "/dev/null/wrapper.sh"
	}
	b, err := plist.RenderPreview(svc, installID, wrapperPath)
	if err != nil {
		res.Status, res.Detail = StatusFail, "render failed: "+err.Error()
		return res
	}
	if _, err := marker.ParseTuple(b); err != nil {
		res.Status, res.Detail = StatusFail, "rendered plist does not parse: "+err.Error()
		return res
	}
	res.Status, res.Detail = StatusPass, "rendered bytes round-trip through plist parser"
	return res
}

// checkInstalledPlist parses the plist on disk if it exists, and verifies the
// markers belong to this install. Skipped when no plist is installed.
func checkInstalledPlist(svc *config.Service, laDir, installID string) CheckResult {
	res := CheckResult{Service: svc.Name, Check: "installedPlist"}
	path := filepath.Join(laDir, svc.Label+".plist")
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		res.Status, res.Detail = StatusSkip, "no installed plist"
		return res
	}
	if err != nil {
		res.Status, res.Detail = StatusFail, err.Error()
		return res
	}
	tup, err := marker.ParseTuple(b)
	if err != nil {
		res.Status, res.Detail = StatusFail, "installed plist does not parse: "+err.Error()
		return res
	}
	if !tup.Managed {
		res.Status, res.Detail = StatusFail, "installed plist lacks com.svcs.managed marker"
		return res
	}
	if installID == "" {
		res.Status, res.Detail = StatusFail, "cannot verify installed plist without a local install ID"
		return res
	}
	if !tup.IsOwned(installID) {
		res.Status, res.Detail = StatusFail, fmt.Sprintf("installed plist install id %q does not match this machine %q", tup.InstallID, installID)
		return res
	}
	res.Status, res.Detail = StatusPass, "installed plist is owned by this install"
	return res
}

func (d *Doctor) checkLabelVisible(ctx context.Context, svc *config.Service) CheckResult {
	res := CheckResult{Service: svc.Name, Check: "labelVisible"}
	plistPath := filepath.Join(d.LaunchAgentsDir, svc.Label+".plist")
	if _, err := os.Stat(plistPath); errors.Is(err, fs.ErrNotExist) {
		res.Status, res.Detail = StatusSkip, "no installed plist"
		return res
	}
	state, _, err := d.LaunchCtl.Print(ctx, svc.Label)
	switch {
	case err != nil:
		res.Status, res.Detail = StatusFail, "launchctl print errored: "+err.Error()
	case state == launchctl.StateLoaded:
		res.Status, res.Detail = StatusPass, "launchctl print: loaded"
	default:
		res.Status, res.Detail = StatusFail, "launchctl print: not loaded"
	}
	return res
}

func (d *Doctor) checkOpResolves(ctx context.Context, svc *config.Service) []CheckResult {
	out := make([]CheckResult, 0, len(svc.SecretRefs))
	keys := make([]string, 0, len(svc.SecretRefs))
	for k := range svc.SecretRefs {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, key := range keys {
		ref := svc.SecretRefs[key]
		res := CheckResult{Service: svc.Name, Check: "opResolves." + key}
		err := d.Op.Read(ctx, svc.OpchainIdentity, ref)
		if err != nil {
			res.Status, res.Detail = StatusFail, fmt.Sprintf("op run probe for %s failed: %v", key, err)
		} else {
			res.Status, res.Detail = StatusPass, fmt.Sprintf("op run probe for %s succeeded", key)
		}
		out = append(out, res)
	}
	return out
}

func checkHealth(ctx context.Context, svc *config.Service) CheckResult {
	res := CheckResult{Service: svc.Name, Check: "healthCommand"}
	timeout := time.Duration(svc.Health.TimeoutSeconds * float64(time.Second))
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, "/bin/sh", "-c", svc.Health.Command)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		stderrStr := strings.TrimSpace(stderr.String())
		if stderrStr != "" {
			res.Status, res.Detail = StatusFail, fmt.Sprintf("health.command exited non-zero: %s", stderrStr)
		} else {
			res.Status, res.Detail = StatusFail, fmt.Sprintf("health.command failed: %v", err)
		}
		return res
	}
	res.Status, res.Detail = StatusPass, "health.command exited 0"
	return res
}
