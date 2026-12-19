package plist

import (
	"testing"

	"github.com/dungle-scrubs/svcs-macos/internal/config"
	"github.com/dungle-scrubs/svcs-macos/internal/marker"
)

// Gate 2→3 round-trip: YAML → config.Parse → plist.Render → marker.ParseTuple.
// Confirms the marker tuple survives a full encode/decode cycle.
func TestRoundTrip_YAMLToPlistToMarkerTuple(t *testing.T) {
	t.Setenv("HOME", "/Users/test")

	yaml := `
version: 1
services:
  sinew:
    command: ~/.local/bin/sinew
    runAtLoad: true
    keepAlive: true
    logs:
      stdout: ~/Library/Logs/sinew/out.log
      stderr: ~/Library/Logs/sinew/err.log
`
	cfg, _, err := config.Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	svc := cfg.Services["sinew"]
	if svc == nil {
		t.Fatal("missing sinew service")
	}

	const installID = "11111111-2222-4333-8444-555555555555"
	rendered, err := Render(svc, installID, "")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}

	tup, err := marker.ParseTuple(rendered)
	if err != nil {
		t.Fatalf("marker.ParseTuple: %v", err)
	}
	if !tup.Managed {
		t.Error("Tuple.Managed should be true")
	}
	if tup.InstallID != installID {
		t.Errorf("Tuple.InstallID = %q, want %q", tup.InstallID, installID)
	}
	if tup.ServiceName != "sinew" {
		t.Errorf("Tuple.ServiceName = %q, want %q", tup.ServiceName, "sinew")
	}
	if !tup.IsOwned(installID) {
		t.Error("Tuple.IsOwned should be true with matching install id")
	}
}

// Round-trip with op:// secrets: wrapper path is in ProgramArguments,
// EnvironmentVariables omitted, markers still recover.
func TestRoundTrip_OpSecretsViaWrapper(t *testing.T) {
	t.Setenv("HOME", "/Users/test")

	yaml := `
version: 1
services:
  with-secret:
    command: /opt/homebrew/bin/some-tool
    args: [start]
    environment:
      SOME_TOKEN: op://Services/some-tool/token
      PATH: /usr/local/bin:/usr/bin:/bin
`
	cfg, _, err := config.Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	svc := cfg.Services["with-secret"]
	if !svc.HasSecrets {
		t.Fatal("expected HasSecrets=true after Parse")
	}

	const installID = "22222222-3333-4444-8555-666666666666"
	const wrapperPath = "/Users/test/.local/share/svcs/wrappers/with-secret.sh"
	rendered, err := Render(svc, installID, wrapperPath)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}

	tup, err := marker.ParseTuple(rendered)
	if err != nil {
		t.Fatalf("ParseTuple: %v", err)
	}
	if tup.ServiceName != "with-secret" || !tup.IsOwned(installID) {
		t.Errorf("tuple did not survive round-trip: %+v", tup)
	}
}
