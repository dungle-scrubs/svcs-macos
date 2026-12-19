// Package plist renders svcs service definitions to launchd plist XML.
//
// Owns: building the plist key map and encoding it as XML via howett.net/plist.
// Does NOT own: YAML parsing, secret resolution, filesystem mutation, launchctl.
//
// The three com.svcs.* marker keys are always present so ownership is
// detectable from the plist alone, with no separate ledger file.
package plist

import (
	"bytes"
	"fmt"

	hplist "howett.net/plist"

	"github.com/dungle-scrubs/svcs-macos/internal/config"
)

// Marker key names. Stable across versions — used for ownership and prune
// decisions.
const (
	MarkerManaged     = "com.svcs.managed"
	MarkerInstallID   = "com.svcs.installID"
	MarkerServiceName = "com.svcs.serviceName"
	MarkerFragment    = "com.svcs.fragment"
)

// RenderPreview uses a descriptive marker on first use. The marker belongs
// only in the rendered bytes and must never establish ownership.
func RenderPreview(svc *config.Service, installID, wrapperPath string) ([]byte, error) {
	if installID == "" {
		installID = "assigned on first apply"
	}
	return Render(svc, installID, wrapperPath)
}

// Render serializes svc into a launchd plist (XML format).
//
// installID stamps the per-machine ownership marker. wrapperPath, if non-empty,
// causes ProgramArguments to point at the wrapper script and EnvironmentVariables
// to be omitted entirely (the wrapper is responsible for the runtime
// environment, including resolved secrets).
func Render(svc *config.Service, installID, wrapperPath string) ([]byte, error) {
	if svc == nil {
		return nil, fmt.Errorf("plist.Render: nil service")
	}
	if svc.Label == "" {
		return nil, fmt.Errorf("plist.Render: service %q has empty Label", svc.Name)
	}
	if installID == "" {
		return nil, fmt.Errorf("plist.Render: empty installID")
	}

	b := newBuilder()
	b.set("Label", svc.Label)
	b.set("ProgramArguments", programArguments(svc, wrapperPath))
	b.set("RunAtLoad", svc.RunAtLoad)
	if svc.KeepAliveConditions != nil {
		b.set("KeepAlive", keepAliveDict(svc.KeepAliveConditions))
	} else {
		b.set("KeepAlive", svc.KeepAlive)
	}
	if svc.ThrottleInterval != nil {
		b.set("ThrottleInterval", *svc.ThrottleInterval)
	}
	if svc.ProcessType != "" {
		b.set("ProcessType", svc.ProcessType)
	}
	if svc.Schedule != nil {
		b.set("StartCalendarInterval", scheduleDict(svc.Schedule))
	}

	if svc.WorkingDirectory != "" {
		b.set("WorkingDirectory", svc.WorkingDirectory)
	}

	// EnvironmentVariables: only when there is no wrapper. With a wrapper,
	// the wrapper exports the plain values and the op:// references, which
	// op run resolves at runtime.
	if wrapperPath == "" && len(svc.PlainEnv) > 0 {
		b.set("EnvironmentVariables", toAnyMap(svc.PlainEnv))
	}

	if svc.Logs != nil {
		if svc.Logs.Stdout != "" {
			b.set("StandardOutPath", svc.Logs.Stdout)
		}
		if svc.Logs.Stderr != "" {
			b.set("StandardErrorPath", svc.Logs.Stderr)
		}
	}

	// Marker keys — always present; fragment only when known (fragment
	// files always set it; bare config.Parse output does not).
	b.set(MarkerManaged, true)
	b.set(MarkerInstallID, installID)
	b.set(MarkerServiceName, svc.Name)
	if svc.Fragment != "" {
		b.set(MarkerFragment, svc.Fragment)
	}

	return b.encode()
}

func programArguments(svc *config.Service, wrapperPath string) []string {
	if wrapperPath != "" {
		return []string{wrapperPath}
	}
	out := make([]string, 0, 1+len(svc.Args))
	out = append(out, svc.Command)
	out = append(out, svc.Args...)
	return out
}

func toAnyMap(in map[string]string) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// keepAliveDict translates Conditions sub-fields into launchd's plist key names.
// Only non-nil sub-fields are emitted, matching launchd's "missing key = default"
// semantics so an unset condition doesn't accidentally lock in a default.
func keepAliveDict(c *config.KeepAliveConditions) map[string]any {
	out := map[string]any{}
	if c.SuccessfulExit != nil {
		out["SuccessfulExit"] = *c.SuccessfulExit
	}
	if c.Crashed != nil {
		out["Crashed"] = *c.Crashed
	}
	if c.NetworkState != nil {
		out["NetworkState"] = *c.NetworkState
	}
	if c.AfterInitialDemand != nil {
		out["AfterInitialDemand"] = *c.AfterInitialDemand
	}
	return out
}

// scheduleDict translates a Schedule into launchd's StartCalendarInterval plist
// key names. Only non-nil fields are emitted — a missing key tells launchd
// "any value matches," so omitting fields is how you express "every hour" or
// "every day of month."
func scheduleDict(s *config.Schedule) map[string]any {
	out := map[string]any{}
	if s.Minute != nil {
		out["Minute"] = *s.Minute
	}
	if s.Hour != nil {
		out["Hour"] = *s.Hour
	}
	if s.Day != nil {
		out["Day"] = *s.Day
	}
	if s.Weekday != nil {
		out["Weekday"] = *s.Weekday
	}
	if s.Month != nil {
		out["Month"] = *s.Month
	}
	return out
}

// builder collects keyed values and encodes them as a deterministic plist.
//
// howett.net/plist encodes map keys in alphabetical order, so a map[string]any
// is naturally deterministic — we don't need to track insertion order.
type builder struct {
	m map[string]any
}

func newBuilder() *builder { return &builder{m: map[string]any{}} }

func (b *builder) set(key string, value any) { b.m[key] = value }

func (b *builder) encode() ([]byte, error) {
	var buf bytes.Buffer
	enc := hplist.NewEncoderForFormat(&buf, hplist.XMLFormat)
	enc.Indent("\t")
	if err := enc.Encode(b.m); err != nil {
		return nil, fmt.Errorf("encode plist: %w", err)
	}
	return buf.Bytes(), nil
}
