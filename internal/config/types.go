// Package config parses and validates svcs fragments.
//
// Owns: YAML parse (single document per fragment), JSON-Schema validation,
// ~ expansion, absolute-command enforcement, label defaulting, op://
// detection. Returns a fully-resolved Config + non-fatal Warnings.
// Does NOT own: filesystem mutation, plist rendering, launchctl.
package config

// Config is the top-level resolved configuration. All defaults are applied
// and all paths are ~-expanded by the time Parse returns.
type Config struct {
	Version  int
	Services map[string]*Service
}

// Service is a fully-resolved service definition.
type Service struct {
	Name                string // YAML map key
	Label               string // resolved (default if not specified)
	Fragment            string // defining fragment (file stem); set by the fragments loader
	FragmentPath        string // absolute source path; set by the fragments loader
	Command             string // ~ expanded
	Args                []string
	WorkingDirectory    string               // ~ expanded; "" if unset
	RunAtLoad           bool                 // default true
	KeepAlive           bool                 // bool form; default false
	KeepAliveConditions *KeepAliveConditions // dict form; non-nil overrides KeepAlive
	ThrottleInterval    *int                 // launchd ThrottleInterval; nil → omit
	ProcessType         string               // launchd ProcessType; "" → omit
	Schedule            *Schedule            // launchd StartCalendarInterval; nil → omit
	Environment         map[string]string    // raw, includes op:// values
	// OpchainIdentity is the opchain identity that resolves SecretRefs; ""
	// means the default (primary, with a bare-op fallback). A set identity
	// never falls back to bare op, whose sign-in is another account's.
	OpchainIdentity string

	Logs   *Logs
	Health *Health

	// Derived from Environment:
	HasSecrets bool              // true if any env value matches op://
	SecretRefs map[string]string // env-var -> op:// reference (NOT resolved values)
	PlainEnv   map[string]string // env-var -> non-secret value (op:// values excluded)
}

// KeepAliveConditions mirrors launchd's KeepAlive-as-dict form.
// Each non-nil field becomes a sub-key in the rendered plist.
type KeepAliveConditions struct {
	SuccessfulExit     *bool
	Crashed            *bool
	NetworkState       *bool
	AfterInitialDemand *bool
}

// Schedule mirrors launchd's StartCalendarInterval dict form. Each non-nil
// field becomes a sub-key in the rendered plist; missing fields are
// interpreted by launchd as "any" (e.g., Hour=5 + Minute=0 fires daily at
// 05:00, every day of every month).
type Schedule struct {
	Minute  *int
	Hour    *int
	Day     *int
	Weekday *int
	Month   *int
}

type Logs struct {
	Stdout string // ~ expanded
	Stderr string // ~ expanded
}

type Health struct {
	Command        string
	TimeoutSeconds float64 // default 5
}

// Warning is a non-fatal issue surfaced during parse. The agent / CLI is
// expected to print these to stderr; they MUST NOT block apply.
type Warning struct {
	Code    string // machine-readable, e.g., "label-prefix"
	Service string // service name, or "" for top-level warnings
	Message string // human-readable
}
