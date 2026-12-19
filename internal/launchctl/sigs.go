package launchctl

// Observed on Darwin 25.3.0. Check both the exit code and stderr when
// verifying launchctl behavior on another macOS release.

const (
	// BootoutExitNotLoaded is the exit code launchctl returns from
	// `launchctl bootout gui/<UID>/<label>` when the label is not loaded.
	// Combined with BootoutStderrNotLoaded it is treated as idempotent
	// success rather than an error. (A-003)
	BootoutExitNotLoaded = 3

	// BootoutStderrNotLoaded is the substring observed in launchctl's stderr
	// when bootout fails because the job is not loaded:
	//   "Boot-out failed: 3: No such process"
	// (A-003)
	BootoutStderrNotLoaded = "No such process"

	// PrintExitLoaded is the exit code from `launchctl print gui/<UID>/<label>`
	// when the label is loaded. (A-002)
	PrintExitLoaded = 0

	// PrintExitNotLoaded is the exit code from `launchctl print gui/<UID>/<label>`
	// when the label is not loaded. The accompanying stderr reads:
	//   "Bad request.\nCould not find service \"<label>\" in domain for user gui: <UID>"
	// (A-002)
	PrintExitNotLoaded = 113

	// PrintStderrNotLoaded is the substring observed in stderr when the
	// service is not loaded; useful for confirming an exit-113 result really
	// is the not-loaded path and not some other launchctl error.
	PrintStderrNotLoaded = "Could not find service"
)
