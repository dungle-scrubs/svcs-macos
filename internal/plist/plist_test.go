package plist

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	hplist "howett.net/plist"

	"github.com/dungle-scrubs/svcs-macos/internal/config"
)

var update = flag.Bool("update", false, "regenerate golden plist fixtures")

const fixedInstallID = "11111111-2222-4333-8444-555555555555"

func TestRender_Minimal(t *testing.T) {
	svc := &config.Service{
		Name:      "hello",
		Label:     "com.svcs.hello",
		Command:   "/bin/echo",
		Args:      []string{"hi"},
		RunAtLoad: true,
		KeepAlive: false,
	}

	got, err := Render(svc, fixedInstallID, "")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}

	parsed := parsePlist(t, got)

	wantKeys := []string{
		"Label",
		"ProgramArguments",
		"RunAtLoad",
		"KeepAlive",
		"com.svcs.managed",
		"com.svcs.installID",
		"com.svcs.serviceName",
	}
	assertKeys(t, parsed, wantKeys, nil)

	if got, want := parsed["Label"], "com.svcs.hello"; got != want {
		t.Errorf("Label = %v, want %v", got, want)
	}
	if got := parsed["ProgramArguments"]; !reflect.DeepEqual(got, []any{"/bin/echo", "hi"}) {
		t.Errorf("ProgramArguments = %#v", got)
	}
	if got := parsed["RunAtLoad"]; got != true {
		t.Errorf("RunAtLoad = %v, want true", got)
	}
	if got := parsed["KeepAlive"]; got != false {
		t.Errorf("KeepAlive = %v, want false", got)
	}
	if got := parsed["com.svcs.managed"]; got != true {
		t.Errorf("com.svcs.managed = %v, want true", got)
	}
	if got := parsed["com.svcs.installID"]; got != fixedInstallID {
		t.Errorf("com.svcs.installID = %v", got)
	}
	if got := parsed["com.svcs.serviceName"]; got != "hello" {
		t.Errorf("com.svcs.serviceName = %v", got)
	}

	checkGolden(t, "minimal.plist", got)
}

func TestRender_WithLogsAndPlainEnv(t *testing.T) {
	svc := &config.Service{
		Name:             "sinew",
		Label:            "com.svcs.sinew",
		Command:          "/Users/test/.local/bin/sinew",
		Args:             nil,
		WorkingDirectory: "/Users/test/work",
		RunAtLoad:        true,
		KeepAlive:        true,
		PlainEnv: map[string]string{
			"PATH":  "/usr/local/bin:/usr/bin:/bin",
			"DEBUG": "1",
		},
		Logs: &config.Logs{
			Stdout: "/Users/test/Library/Logs/sinew/out.log",
			Stderr: "/Users/test/Library/Logs/sinew/err.log",
		},
	}

	got, err := Render(svc, fixedInstallID, "")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	parsed := parsePlist(t, got)

	assertKeys(t, parsed, []string{
		"Label",
		"ProgramArguments",
		"RunAtLoad",
		"KeepAlive",
		"WorkingDirectory",
		"EnvironmentVariables",
		"StandardOutPath",
		"StandardErrorPath",
		"com.svcs.managed",
		"com.svcs.installID",
		"com.svcs.serviceName",
	}, nil)

	if got := parsed["WorkingDirectory"]; got != "/Users/test/work" {
		t.Errorf("WorkingDirectory = %v", got)
	}
	if got := parsed["StandardOutPath"]; got != "/Users/test/Library/Logs/sinew/out.log" {
		t.Errorf("StandardOutPath = %v", got)
	}
	if got := parsed["StandardErrorPath"]; got != "/Users/test/Library/Logs/sinew/err.log" {
		t.Errorf("StandardErrorPath = %v", got)
	}

	env, ok := parsed["EnvironmentVariables"].(map[string]any)
	if !ok {
		t.Fatalf("EnvironmentVariables type = %T", parsed["EnvironmentVariables"])
	}
	if env["PATH"] != "/usr/local/bin:/usr/bin:/bin" {
		t.Errorf("env[PATH] = %v", env["PATH"])
	}
	if env["DEBUG"] != "1" {
		t.Errorf("env[DEBUG] = %v", env["DEBUG"])
	}

	if got := parsed["ProgramArguments"]; !reflect.DeepEqual(got, []any{"/Users/test/.local/bin/sinew"}) {
		t.Errorf("ProgramArguments = %#v", got)
	}
}

func TestRender_OpSecretUsesWrapper(t *testing.T) {
	svc := &config.Service{
		Name:       "secret-svc",
		Label:      "com.svcs.secret-svc",
		Command:    "/opt/homebrew/bin/some-tool",
		Args:       []string{"start"},
		RunAtLoad:  true,
		KeepAlive:  false,
		HasSecrets: true,
		SecretRefs: map[string]string{
			"SOME_TOKEN": "op://Services/some-tool/token",
		},
		// Even a plain env var should be omitted when the wrapper is in play —
		// the wrapper is responsible for exporting the full environment.
		PlainEnv: map[string]string{
			"PATH": "/usr/local/bin:/usr/bin:/bin",
		},
	}

	wrapperPath := "/Users/test/.local/share/svcs/wrappers/secret-svc.sh"
	got, err := Render(svc, fixedInstallID, wrapperPath)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	parsed := parsePlist(t, got)

	if got := parsed["ProgramArguments"]; !reflect.DeepEqual(got, []any{wrapperPath}) {
		t.Errorf("ProgramArguments = %#v, want [%q]", got, wrapperPath)
	}
	if _, ok := parsed["EnvironmentVariables"]; ok {
		t.Errorf("EnvironmentVariables MUST be omitted when wrapper is used, got %v", parsed["EnvironmentVariables"])
	}

	// Markers always present.
	for _, k := range []string{"com.svcs.managed", "com.svcs.installID", "com.svcs.serviceName"} {
		if _, ok := parsed[k]; !ok {
			t.Errorf("missing marker key %q", k)
		}
	}
}

func TestRender_AllThreeMarkersAlwaysPresent(t *testing.T) {
	cases := []struct {
		name string
		svc  *config.Service
		wrap string
	}{
		{
			"minimal",
			&config.Service{Name: "a", Label: "com.svcs.a", Command: "/bin/true", RunAtLoad: true},
			"",
		},
		{
			"non-prefix label still gets markers",
			&config.Service{Name: "b", Label: "org.example.b", Command: "/bin/true", RunAtLoad: true},
			"",
		},
		{
			"wrapper path",
			&config.Service{Name: "c", Label: "com.svcs.c", Command: "/bin/true", RunAtLoad: true, HasSecrets: true, SecretRefs: map[string]string{"X": "op://v/i/f"}},
			"/tmp/wrap.sh",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b, err := Render(c.svc, fixedInstallID, c.wrap)
			if err != nil {
				t.Fatalf("Render: %v", err)
			}
			parsed := parsePlist(t, b)
			if parsed["com.svcs.managed"] != true {
				t.Errorf("com.svcs.managed = %v, want true", parsed["com.svcs.managed"])
			}
			if parsed["com.svcs.installID"] != fixedInstallID {
				t.Errorf("com.svcs.installID = %v", parsed["com.svcs.installID"])
			}
			if parsed["com.svcs.serviceName"] != c.svc.Name {
				t.Errorf("com.svcs.serviceName = %v, want %q", parsed["com.svcs.serviceName"], c.svc.Name)
			}
		})
	}
}

func TestRender_OmitsWorkingDirectoryWhenUnset(t *testing.T) {
	svc := &config.Service{
		Name:      "x",
		Label:     "com.svcs.x",
		Command:   "/bin/true",
		RunAtLoad: true,
	}
	b, err := Render(svc, fixedInstallID, "")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	parsed := parsePlist(t, b)
	if _, ok := parsed["WorkingDirectory"]; ok {
		t.Errorf("WorkingDirectory must be omitted when unset; got %v", parsed["WorkingDirectory"])
	}
}

func TestRender_KeepAliveDictForm(t *testing.T) {
	successfulExit := false
	crashed := true
	throttle := 10
	svc := &config.Service{
		Name:      "tool-proxy",
		Label:     "com.svcs.tool-proxy",
		Command:   "/Users/test/dev/tool-proxy/launchd/start-tool-proxy-host.sh",
		RunAtLoad: true,
		KeepAliveConditions: &config.KeepAliveConditions{
			SuccessfulExit: &successfulExit,
			Crashed:        &crashed,
		},
		ThrottleInterval: &throttle,
		ProcessType:      "Background",
	}

	got, err := Render(svc, fixedInstallID, "")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	parsed := parsePlist(t, got)

	assertKeys(t, parsed, []string{
		"Label",
		"ProgramArguments",
		"RunAtLoad",
		"KeepAlive",
		"ThrottleInterval",
		"ProcessType",
		"com.svcs.managed",
		"com.svcs.installID",
		"com.svcs.serviceName",
	}, nil)

	ka, ok := parsed["KeepAlive"].(map[string]any)
	if !ok {
		t.Fatalf("KeepAlive type = %T, want map", parsed["KeepAlive"])
	}
	if ka["SuccessfulExit"] != false {
		t.Errorf("KeepAlive.SuccessfulExit = %v, want false", ka["SuccessfulExit"])
	}
	if ka["Crashed"] != true {
		t.Errorf("KeepAlive.Crashed = %v, want true", ka["Crashed"])
	}
	if _, present := ka["NetworkState"]; present {
		t.Errorf("NetworkState should be omitted when nil; got %v", ka["NetworkState"])
	}

	// howett.net/plist round-trips integer keys as uint64.
	switch v := parsed["ThrottleInterval"].(type) {
	case uint64:
		if v != 10 {
			t.Errorf("ThrottleInterval = %d, want 10", v)
		}
	case int64:
		if v != 10 {
			t.Errorf("ThrottleInterval = %d, want 10", v)
		}
	default:
		t.Errorf("ThrottleInterval type = %T, want integer", parsed["ThrottleInterval"])
	}
	if parsed["ProcessType"] != "Background" {
		t.Errorf("ProcessType = %v, want Background", parsed["ProcessType"])
	}

	checkGolden(t, "tool-proxy.plist", got)
}

func TestRender_Schedule(t *testing.T) {
	hour := 5
	minute := 0
	svc := &config.Service{
		Name:      "maintenance",
		Label:     "com.svcs.maintenance",
		Command:   "/Users/test/dev/maintenance/.venv/bin/maintenance",
		Args:      []string{"run"},
		RunAtLoad: true,
		Schedule: &config.Schedule{
			Hour:   &hour,
			Minute: &minute,
		},
	}
	got, err := Render(svc, fixedInstallID, "")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	parsed := parsePlist(t, got)

	sci, ok := parsed["StartCalendarInterval"].(map[string]any)
	if !ok {
		t.Fatalf("StartCalendarInterval type = %T, want map", parsed["StartCalendarInterval"])
	}
	// howett.net/plist decodes integers as uint64 by default.
	assertSCIInt(t, sci, "Hour", 5)
	assertSCIInt(t, sci, "Minute", 0)
	for _, omit := range []string{"Day", "Weekday", "Month"} {
		if _, present := sci[omit]; present {
			t.Errorf("StartCalendarInterval.%s should be omitted when unset, got %v", omit, sci[omit])
		}
	}
}

func TestRender_OmitsStartCalendarIntervalWhenUnset(t *testing.T) {
	svc := &config.Service{
		Name:      "x",
		Label:     "com.svcs.x",
		Command:   "/bin/true",
		RunAtLoad: true,
	}
	got, err := Render(svc, fixedInstallID, "")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	parsed := parsePlist(t, got)
	if _, ok := parsed["StartCalendarInterval"]; ok {
		t.Errorf("StartCalendarInterval must be omitted when Schedule is nil")
	}
}

func assertSCIInt(t *testing.T, sci map[string]any, key string, want int) {
	t.Helper()
	v, ok := sci[key]
	if !ok {
		t.Errorf("StartCalendarInterval.%s missing", key)
		return
	}
	switch n := v.(type) {
	case uint64:
		if n != uint64(want) {
			t.Errorf("StartCalendarInterval.%s = %d, want %d", key, n, want)
		}
	case int64:
		if n != int64(want) {
			t.Errorf("StartCalendarInterval.%s = %d, want %d", key, n, want)
		}
	default:
		t.Errorf("StartCalendarInterval.%s type = %T, want integer", key, v)
	}
}

func TestRender_OmitsThrottleAndProcessTypeWhenUnset(t *testing.T) {
	svc := &config.Service{
		Name:      "x",
		Label:     "com.svcs.x",
		Command:   "/bin/true",
		RunAtLoad: true,
	}
	got, err := Render(svc, fixedInstallID, "")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	parsed := parsePlist(t, got)
	if _, ok := parsed["ThrottleInterval"]; ok {
		t.Errorf("ThrottleInterval must be omitted when unset")
	}
	if _, ok := parsed["ProcessType"]; ok {
		t.Errorf("ProcessType must be omitted when unset")
	}
}

func TestRender_Deterministic(t *testing.T) {
	svc := &config.Service{
		Name:      "d",
		Label:     "com.svcs.d",
		Command:   "/bin/true",
		Args:      []string{"a", "b"},
		RunAtLoad: true,
		KeepAlive: true,
		PlainEnv:  map[string]string{"A": "1", "Z": "9", "M": "5"},
	}
	a, err := Render(svc, fixedInstallID, "")
	if err != nil {
		t.Fatalf("Render a: %v", err)
	}
	b, err := Render(svc, fixedInstallID, "")
	if err != nil {
		t.Fatalf("Render b: %v", err)
	}
	if !bytes.Equal(a, b) {
		t.Errorf("Render not deterministic across calls")
	}
}

// --- helpers -----------------------------------------------------------------

func parsePlist(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if _, err := hplist.Unmarshal(b, &out); err != nil {
		t.Fatalf("plist parse: %v\n--- bytes ---\n%s", err, b)
	}
	return out
}

func assertKeys(t *testing.T, m map[string]any, must, mustNot []string) {
	t.Helper()
	got := make(map[string]bool, len(m))
	for k := range m {
		got[k] = true
	}
	wantSet := make(map[string]bool, len(must))
	for _, k := range must {
		wantSet[k] = true
		if !got[k] {
			t.Errorf("missing required key %q", k)
		}
	}
	for _, k := range mustNot {
		if got[k] {
			t.Errorf("unexpected key %q present", k)
		}
	}
	// Surface unexpected keys (anything not in `must` and not in `mustNot`).
	extras := []string{}
	for k := range got {
		if !wantSet[k] {
			extras = append(extras, k)
		}
	}
	if len(extras) > 0 {
		sort.Strings(extras)
		t.Errorf("unexpected keys: %v", extras)
	}
}

func checkGolden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir testdata: %v", err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
		t.Logf("updated golden %s", path)
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s: %v (run with -update to create)", path, err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("golden mismatch for %s:\n--- got ---\n%s\n--- want ---\n%s", path, got, want)
	}
}
