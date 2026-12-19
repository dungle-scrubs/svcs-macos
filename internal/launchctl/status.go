// Owns: parsing runtime fields from launchctl print; does NOT own: subprocesses or service configuration.
package launchctl

import (
	"fmt"
	"strconv"
	"strings"
)

// RuntimeStatus contains only the service's top-level runtime fields.
// Print is diagnostic output rather than an Apple API, so missing or malformed
// required fields are errors instead of fabricated successful observations.
type RuntimeStatus struct {
	State        string
	PID          *int
	Runs         int
	LastExitCode *int
}

// ParseRuntimeStatus reads the same output that status --raw displays.
func ParseRuntimeStatus(raw []byte) (RuntimeStatus, error) {
	var result RuntimeStatus
	var haveState, haveRuns bool
	for _, line := range strings.Split(string(raw), "\n") {
		// launchctl indents service fields one tab. Nested dictionaries, such
		// as environment and endpoints, must never supply runtime values.
		if !strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "\t\t") {
			continue
		}
		key, value, ok := strings.Cut(strings.TrimPrefix(line, "\t"), " = ")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch key {
		case "state":
			haveState = value != ""
			switch value {
			case "running":
				result.State = "running"
			case "waiting", "spawn scheduled":
				result.State = "waiting"
			default:
				result.State = "not running"
			}
		case "pid", "runs", "last exit code":
			if key == "last exit code" && value == "(never exited)" {
				continue
			}
			n, err := strconv.Atoi(value)
			if err != nil || (key != "last exit code" && n < 0) {
				return RuntimeStatus{}, fmt.Errorf("invalid launchctl %s", key)
			}
			switch key {
			case "pid":
				if n > 0 {
					result.PID = &n
				}
			case "runs":
				result.Runs, haveRuns = n, true
			case "last exit code":
				result.LastExitCode = &n
			}
		}
	}
	if !haveState || !haveRuns {
		return RuntimeStatus{}, fmt.Errorf("launchctl print is missing state or runs")
	}
	return result, nil
}
