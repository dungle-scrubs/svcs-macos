package config

import (
	"strings"
	"testing"
)

const minimalYAML = `
version: 1
services:
  hello:
    command: /bin/echo
    args: [hi]
`

func TestParse_MinimalConfig(t *testing.T) {
	t.Setenv("HOME", "/Users/test")

	cfg, warns, err := Parse([]byte(minimalYAML))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(warns) != 0 {
		t.Errorf("expected no warnings, got %v", warns)
	}
	svc, ok := cfg.Services["hello"]
	if !ok {
		t.Fatalf("missing hello service")
	}
	if svc.Name != "hello" {
		t.Errorf("Name = %q, want hello", svc.Name)
	}
	if svc.Label != "com.svcs.hello" {
		t.Errorf("Label = %q, want default", svc.Label)
	}
	if svc.Command != "/bin/echo" {
		t.Errorf("Command = %q", svc.Command)
	}
	if !svc.RunAtLoad {
		t.Errorf("RunAtLoad default should be true")
	}
	if svc.KeepAlive {
		t.Errorf("KeepAlive default should be false")
	}
	if svc.HasSecrets {
		t.Errorf("HasSecrets should be false")
	}
}

func TestParse_RequiredFieldErrors(t *testing.T) {
	cases := []struct {
		name      string
		yaml      string
		wantPaths []string // substrings expected in the error's field paths
	}{
		{
			"missing version",
			"services: {}\n",
			[]string{"version"},
		},
		{
			"wrong version",
			"version: 2\nservices: {}\n",
			[]string{"version"},
		},
		{
			"missing services",
			"version: 1\n",
			[]string{"services"},
		},
		{
			"service missing command",
			"version: 1\nservices:\n  bad:\n    runAtLoad: true\n",
			[]string{"command"},
		},
		{
			"unknown top-level key",
			"version: 1\nservices: {}\nbogus: 1\n",
			[]string{"bogus"},
		},
		{
			"unknown service key",
			"version: 1\nservices:\n  bad:\n    command: /bin/true\n    bogus: 1\n",
			[]string{"bogus"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, _, err := Parse([]byte(c.yaml))
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			msg := err.Error()
			for _, p := range c.wantPaths {
				if !strings.Contains(msg, p) {
					t.Errorf("error %q should mention %q", msg, p)
				}
			}
		})
	}
}

func TestParse_TildeExpansion(t *testing.T) {
	t.Setenv("HOME", "/Users/test")

	yaml := `
version: 1
services:
  s:
    command: ~/.local/bin/s
    workingDirectory: ~/work
    logs:
      stdout: ~/Library/Logs/s/out.log
      stderr: ~/Library/Logs/s/err.log
`
	cfg, _, err := Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	svc := cfg.Services["s"]
	if svc.Command != "/Users/test/.local/bin/s" {
		t.Errorf("Command = %q", svc.Command)
	}
	if svc.WorkingDirectory != "/Users/test/work" {
		t.Errorf("WorkingDirectory = %q", svc.WorkingDirectory)
	}
	if svc.Logs == nil {
		t.Fatal("Logs is nil")
	}
	if svc.Logs.Stdout != "/Users/test/Library/Logs/s/out.log" {
		t.Errorf("Logs.Stdout = %q", svc.Logs.Stdout)
	}
	if svc.Logs.Stderr != "/Users/test/Library/Logs/s/err.log" {
		t.Errorf("Logs.Stderr = %q", svc.Logs.Stderr)
	}
}

func TestParse_CustomLabelKept(t *testing.T) {
	yaml := `
version: 1
services:
  s:
    label: com.svcs.custom
    command: /bin/true
`
	cfg, warns, err := Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.Services["s"].Label != "com.svcs.custom" {
		t.Errorf("Label = %q", cfg.Services["s"].Label)
	}
	if len(warns) != 0 {
		t.Errorf("compliant prefix should not warn, got %v", warns)
	}
}

func TestParse_LabelPrefixWarning(t *testing.T) {
	yaml := `
version: 1
services:
  s:
    label: org.example.custom
    command: /bin/true
`
	cfg, warns, err := Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.Services["s"].Label != "org.example.custom" {
		t.Errorf("Label = %q (should not be rewritten)", cfg.Services["s"].Label)
	}
	if len(warns) != 1 {
		t.Fatalf("expected 1 warning, got %d: %v", len(warns), warns)
	}
	w := warns[0]
	if w.Code != "label-prefix" {
		t.Errorf("Warning.Code = %q, want label-prefix", w.Code)
	}
	if w.Service != "s" {
		t.Errorf("Warning.Service = %q, want s", w.Service)
	}
	if !strings.Contains(w.Message, "com.svcs.") {
		t.Errorf("Warning.Message %q should mention recommended prefix", w.Message)
	}
}

func TestParse_OpRefDetection(t *testing.T) {
	yaml := `
version: 1
services:
  s:
    command: /opt/homebrew/bin/some-tool
    environment:
      SOME_TOKEN: op://Services/some-tool/token
      PATH: /usr/local/bin:/usr/bin:/bin
      OTHER_TOKEN: op://Vault/item/field
`
	cfg, _, err := Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	svc := cfg.Services["s"]
	if !svc.HasSecrets {
		t.Errorf("HasSecrets should be true")
	}
	if got := svc.SecretRefs["SOME_TOKEN"]; got != "op://Services/some-tool/token" {
		t.Errorf("SecretRefs[SOME_TOKEN] = %q", got)
	}
	if got := svc.SecretRefs["OTHER_TOKEN"]; got != "op://Vault/item/field" {
		t.Errorf("SecretRefs[OTHER_TOKEN] = %q", got)
	}
	if _, ok := svc.SecretRefs["PATH"]; ok {
		t.Errorf("PATH should not be in SecretRefs")
	}
	if got := svc.PlainEnv["PATH"]; got != "/usr/local/bin:/usr/bin:/bin" {
		t.Errorf("PlainEnv[PATH] = %q", got)
	}
	if _, ok := svc.PlainEnv["SOME_TOKEN"]; ok {
		t.Errorf("SOME_TOKEN must NOT appear in PlainEnv")
	}
}

func TestParse_NoSecretsCleansUp(t *testing.T) {
	yaml := `
version: 1
services:
  s:
    command: /bin/true
    environment:
      X: y
`
	cfg, _, err := Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	svc := cfg.Services["s"]
	if svc.HasSecrets {
		t.Errorf("HasSecrets should be false")
	}
	if len(svc.SecretRefs) != 0 {
		t.Errorf("SecretRefs should be empty, got %v", svc.SecretRefs)
	}
	if svc.PlainEnv["X"] != "y" {
		t.Errorf("PlainEnv[X] = %q", svc.PlainEnv["X"])
	}
}

func TestParse_KeepAliveAndRunAtLoad(t *testing.T) {
	yaml := `
version: 1
services:
  always:
    command: /bin/true
    keepAlive: true
  oneshot:
    command: /bin/true
    runAtLoad: false
`
	cfg, _, err := Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !cfg.Services["always"].KeepAlive {
		t.Errorf("always.KeepAlive should be true")
	}
	if !cfg.Services["always"].RunAtLoad {
		t.Errorf("always.RunAtLoad default should be true")
	}
	if cfg.Services["oneshot"].RunAtLoad {
		t.Errorf("oneshot.RunAtLoad should be false (explicit)")
	}
}

func TestParse_KeepAliveConditions(t *testing.T) {
	yaml := `
version: 1
services:
  s:
    command: /bin/true
    keepAlive:
      successfulExit: false
      crashed: true
`
	cfg, _, err := Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	svc := cfg.Services["s"]
	if svc.KeepAlive {
		t.Errorf("KeepAlive bool should remain false when conditions are used")
	}
	if svc.KeepAliveConditions == nil {
		t.Fatal("KeepAliveConditions is nil")
	}
	if svc.KeepAliveConditions.SuccessfulExit == nil || *svc.KeepAliveConditions.SuccessfulExit != false {
		t.Errorf("SuccessfulExit = %v, want *false", svc.KeepAliveConditions.SuccessfulExit)
	}
	if svc.KeepAliveConditions.Crashed == nil || *svc.KeepAliveConditions.Crashed != true {
		t.Errorf("Crashed = %v, want *true", svc.KeepAliveConditions.Crashed)
	}
	if svc.KeepAliveConditions.NetworkState != nil {
		t.Errorf("NetworkState should be nil (unset)")
	}
}

func TestParse_KeepAliveBoolStillWorks(t *testing.T) {
	yaml := `
version: 1
services:
  s:
    command: /bin/true
    keepAlive: true
`
	cfg, _, err := Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	svc := cfg.Services["s"]
	if !svc.KeepAlive {
		t.Errorf("KeepAlive should be true")
	}
	if svc.KeepAliveConditions != nil {
		t.Errorf("KeepAliveConditions should be nil for bool form")
	}
}

func TestParse_ThrottleAndProcessType(t *testing.T) {
	yaml := `
version: 1
services:
  s:
    command: /bin/true
    throttleInterval: 10
    processType: Background
`
	cfg, _, err := Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	svc := cfg.Services["s"]
	if svc.ThrottleInterval == nil || *svc.ThrottleInterval != 10 {
		t.Errorf("ThrottleInterval = %v, want *10", svc.ThrottleInterval)
	}
	if svc.ProcessType != "Background" {
		t.Errorf("ProcessType = %q, want Background", svc.ProcessType)
	}
}

func TestParse_ProcessTypeEnumRejected(t *testing.T) {
	yaml := `
version: 1
services:
  s:
    command: /bin/true
    processType: Bogus
`
	_, _, err := Parse([]byte(yaml))
	if err == nil {
		t.Fatal("expected schema error for invalid processType")
	}
	if !strings.Contains(err.Error(), "processType") {
		t.Errorf("error should mention processType: %v", err)
	}
}

func TestParse_ThrottleIntervalNegativeRejected(t *testing.T) {
	yaml := `
version: 1
services:
  s:
    command: /bin/true
    throttleInterval: -1
`
	_, _, err := Parse([]byte(yaml))
	if err == nil {
		t.Fatal("expected schema error for negative throttleInterval")
	}
}

func TestParse_Schedule(t *testing.T) {
	yaml := `
version: 1
services:
  s:
    command: /bin/true
    schedule:
      hour: 5
      minute: 0
`
	cfg, _, err := Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	svc := cfg.Services["s"]
	if svc.Schedule == nil {
		t.Fatal("Schedule is nil")
	}
	if svc.Schedule.Hour == nil || *svc.Schedule.Hour != 5 {
		t.Errorf("Schedule.Hour = %v, want *5", svc.Schedule.Hour)
	}
	if svc.Schedule.Minute == nil || *svc.Schedule.Minute != 0 {
		t.Errorf("Schedule.Minute = %v, want *0", svc.Schedule.Minute)
	}
	if svc.Schedule.Day != nil {
		t.Errorf("Schedule.Day should be nil (unset), got %v", svc.Schedule.Day)
	}
	if svc.Schedule.Weekday != nil {
		t.Errorf("Schedule.Weekday should be nil (unset), got %v", svc.Schedule.Weekday)
	}
	if svc.Schedule.Month != nil {
		t.Errorf("Schedule.Month should be nil (unset), got %v", svc.Schedule.Month)
	}
}

func TestParse_ScheduleOmittedStaysNil(t *testing.T) {
	yaml := `
version: 1
services:
  s:
    command: /bin/true
`
	cfg, _, err := Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.Services["s"].Schedule != nil {
		t.Errorf("Schedule should be nil when omitted, got %v", cfg.Services["s"].Schedule)
	}
}

func TestParse_ScheduleRangeViolations(t *testing.T) {
	cases := []struct {
		name string
		yaml string
	}{
		{"hour too high", "version: 1\nservices:\n  s:\n    command: /bin/true\n    schedule: {hour: 24}\n"},
		{"minute negative", "version: 1\nservices:\n  s:\n    command: /bin/true\n    schedule: {minute: -1}\n"},
		{"weekday too high", "version: 1\nservices:\n  s:\n    command: /bin/true\n    schedule: {weekday: 8}\n"},
		{"day zero", "version: 1\nservices:\n  s:\n    command: /bin/true\n    schedule: {day: 0}\n"},
		{"month too high", "version: 1\nservices:\n  s:\n    command: /bin/true\n    schedule: {month: 13}\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, _, err := Parse([]byte(c.yaml))
			if err == nil {
				t.Fatal("expected schema error for out-of-range schedule field")
			}
			if !strings.Contains(err.Error(), "schedule") {
				t.Errorf("error should mention schedule: %v", err)
			}
		})
	}
}

func TestParse_ScheduleEmptyRejected(t *testing.T) {
	// schedule: {} would mean "fire every minute of every hour" — almost
	// certainly a typo, so the schema rejects it via minProperties: 1.
	yaml := `
version: 1
services:
  s:
    command: /bin/true
    schedule: {}
`
	_, _, err := Parse([]byte(yaml))
	if err == nil {
		t.Fatal("expected schema error for empty schedule object")
	}
}

func TestParse_ScheduleUnknownFieldRejected(t *testing.T) {
	yaml := `
version: 1
services:
  s:
    command: /bin/true
    schedule:
      hour: 5
      bogus: 1
`
	_, _, err := Parse([]byte(yaml))
	if err == nil {
		t.Fatal("expected schema error for unknown schedule field")
	}
}

func TestParse_HealthDefaults(t *testing.T) {
	yaml := `
version: 1
services:
  s:
    command: /bin/true
    health:
      command: pgrep -x s
`
	cfg, _, err := Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	h := cfg.Services["s"].Health
	if h == nil {
		t.Fatal("Health is nil")
	}
	if h.Command != "pgrep -x s" {
		t.Errorf("Health.Command = %q", h.Command)
	}
	if h.TimeoutSeconds != 5 {
		t.Errorf("Health.TimeoutSeconds default = %v, want 5", h.TimeoutSeconds)
	}
}

// Audit finding 3: a second YAML document after a "---" separator must be a
// fragment error. yaml.Unmarshal silently keeps only the first document, so
// services in the second document would drop out of the desired set and then
// look pruned.
func TestParse_RejectsExtraDocuments(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		want string // substring of the error
	}{
		{
			"valid second document",
			"version: 1\nservices:\n  a:\n    command: /bin/true\n---\nversion: 1\nservices:\n  b:\n    command: /bin/true\n",
			"second document",
		},
		{
			"malformed tail after separator",
			"version: 1\nservices:\n  a:\n    command: /bin/true\n---\nb: [",
			"extra YAML content",
		},
		{
			"trailing separator is a second document",
			"version: 1\nservices:\n  a:\n    command: /bin/true\n---\n",
			"second document",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, _, err := Parse([]byte(c.yaml))
			if err == nil {
				t.Fatal("expected multi-document input to be rejected")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("error = %v, want substring %q", err, c.want)
			}
		})
	}
}

// Single-document inputs that merely carry an end marker or trailing
// comments must keep loading.
func TestParse_AcceptsSingleDocumentTails(t *testing.T) {
	for _, yaml := range []string{
		"version: 1\nservices:\n  a:\n    command: /bin/true\n...\n",
		"version: 1\nservices:\n  a:\n    command: /bin/true\n\n# trailing comment\n",
	} {
		if _, _, err := Parse([]byte(yaml)); err != nil {
			t.Errorf("Parse(%q) = %v, want accepted", yaml, err)
		}
	}
}

// Audit finding 15: a relative command becomes a literal relative path in
// the plist, which launchd resolves against an unpredictable working
// directory. The check applies after ~ expansion and is purely lexical, so
// it does not depend on the CLI's working directory.
func TestParse_RejectsRelativeCommand(t *testing.T) {
	t.Setenv("HOME", "/Users/test")
	for _, command := range []string{
		"bin/tool",
		"./bin/tool",
		"tool",
	} {
		yaml := "version: 1\nservices:\n  s:\n    command: " + command + "\n"
		_, _, err := Parse([]byte(yaml))
		if err == nil {
			t.Errorf("command %q: expected rejection", command)
			continue
		}
		if !strings.Contains(err.Error(), "not an absolute path") {
			t.Errorf("command %q: error = %v, want absolute-path complaint", command, err)
		}
	}
}

func TestParse_AcceptedCommandForms(t *testing.T) {
	t.Setenv("HOME", "/Users/test")
	for _, c := range []struct{ command, want string }{
		{"/usr/bin/tool", "/usr/bin/tool"},
		{"~/.local/bin/tool", "/Users/test/.local/bin/tool"},
	} {
		yaml := "version: 1\nservices:\n  s:\n    command: " + c.command + "\n"
		cfg, _, err := Parse([]byte(yaml))
		if err != nil {
			t.Errorf("command %q: %v", c.command, err)
			continue
		}
		if got := cfg.Services["s"].Command; got != c.want {
			t.Errorf("command %q resolved to %q, want %q", c.command, got, c.want)
		}
	}
}

func TestParse_OpchainIdentity(t *testing.T) {
	yaml := `
version: 1
services:
  s:
    command: /opt/homebrew/bin/some-tool
    opchainIdentity: assistant
    environment:
      SOME_TOKEN: op://Services/some-tool/token
  d:
    command: /opt/homebrew/bin/some-tool
    environment:
      SOME_TOKEN: op://Services/some-tool/token
`
	cfg, warns, err := Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(warns) != 0 {
		t.Errorf("warnings = %+v, want none", warns)
	}
	if got := cfg.Services["s"].OpchainIdentity; got != "assistant" {
		t.Errorf("s.OpchainIdentity = %q, want assistant", got)
	}
	if got := cfg.Services["d"].OpchainIdentity; got != "" {
		t.Errorf("d.OpchainIdentity = %q, want empty (the default)", got)
	}
}

func TestParse_OpchainIdentityWithoutSecretsWarns(t *testing.T) {
	yaml := `
version: 1
services:
  s:
    command: /bin/true
    opchainIdentity: assistant
    environment:
      X: y
`
	_, warns, err := Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(warns) != 1 || warns[0].Code != "opchain-identity-unused" || warns[0].Service != "s" {
		t.Errorf("warnings = %+v, want one opchain-identity-unused for s", warns)
	}
}

func TestParse_OpchainIdentityPatternRejected(t *testing.T) {
	for _, id := range []string{`""`, "Assistant", "'assistant; rm -rf /'", "-assistant"} {
		yaml := `
version: 1
services:
  s:
    command: /bin/true
    opchainIdentity: ` + id + `
    environment:
      T: op://v/i/f
`
		if _, _, err := Parse([]byte(yaml)); err == nil {
			t.Errorf("opchainIdentity %s: Parse returned nil, want a schema error", id)
		}
	}
}
