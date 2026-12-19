// Owns: runtime print parser tests; does NOT own: live launchctl invocation.
package launchctl

import "testing"

func TestParseRuntimeStatus(t *testing.T) {
	for _, tc := range []struct {
		name, fields, state string
		pid, runs, exit     *int
		wantErr             bool
	}{
		{name: "running", fields: "\tstate = running\n\truns = 9\n\tpid = 42\n\tlast exit code = 0", state: "running", pid: intPtr(42), runs: intPtr(9), exit: intPtr(0)},
		{name: "never exited", fields: "\tstate = waiting\n\truns = 0\n\tlast exit code = (never exited)", state: "waiting", runs: intPtr(0)},
		{name: "no exit field", fields: "\tstate = running\n\truns = 1\n\tpid = 42", state: "running", pid: intPtr(42), runs: intPtr(1)},
		{name: "backoff", fields: "\tstate = spawn scheduled\n\truns = 5\n\tlast exit code = 1", state: "waiting", runs: intPtr(5), exit: intPtr(1)},
		{name: "signal death", fields: "\tstate = not running\n\truns = 1\n\tlast terminating signal = Terminated: 15", state: "not running", runs: intPtr(1)},
		{name: "nested values", fields: "\tstate = waiting\n\truns = 0\n\tenvironment = {\n\t\tstate = running\n\t\tpid = 999\n\t\truns = 99\n\t\tlast exit code = 99\n\t}", state: "waiting", runs: intPtr(0)},
		{name: "empty", wantErr: true},
		{name: "missing runs", fields: "\tstate = waiting", wantErr: true},
		{name: "missing state", fields: "\truns = 1", wantErr: true},
		{name: "bad pid", fields: "\tstate = running\n\truns = 1\n\tpid = nope", wantErr: true},
		{name: "negative runs", fields: "\tstate = waiting\n\truns = -1", wantErr: true},
		{name: "bad exit", fields: "\tstate = waiting\n\truns = 1\n\tlast exit code = nope", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseRuntimeStatus([]byte("gui/501/com.svcs.test = {\n" + tc.fields + "\n}\n"))
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tc.wantErr)
			}
			if tc.wantErr {
				return
			}
			if got.State != tc.state || got.Runs != *tc.runs || !sameInt(got.PID, tc.pid) || !sameInt(got.LastExitCode, tc.exit) {
				t.Fatalf("status = %+v, want %+v", got, tc)
			}
		})
	}
}

func intPtr(n int) *int { return &n }

func sameInt(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
