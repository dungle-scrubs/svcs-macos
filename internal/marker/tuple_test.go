package marker

import (
	"errors"
	"testing"
)

const samplePlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key><string>com.svcs.x</string>
    <key>com.svcs.managed</key><true/>
    <key>com.svcs.installID</key><string>11111111-2222-4333-8444-555555555555</string>
    <key>com.svcs.serviceName</key><string>x</string>
</dict>
</plist>`

const unmanagedPlist = `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
    <key>Label</key><string>org.example.handrolled</string>
</dict>
</plist>`

func TestParseTuple_Managed(t *testing.T) {
	got, err := ParseTuple([]byte(samplePlist))
	if err != nil {
		t.Fatalf("ParseTuple: %v", err)
	}
	if !got.Managed {
		t.Error("Managed = false, want true")
	}
	if got.InstallID != "11111111-2222-4333-8444-555555555555" {
		t.Errorf("InstallID = %q", got.InstallID)
	}
	if got.ServiceName != "x" {
		t.Errorf("ServiceName = %q", got.ServiceName)
	}
}

func TestParseTuple_Unmanaged(t *testing.T) {
	got, err := ParseTuple([]byte(unmanagedPlist))
	if err != nil {
		t.Fatalf("ParseTuple: %v", err)
	}
	if got.Managed {
		t.Error("Managed should be false")
	}
	if got.InstallID != "" || got.ServiceName != "" {
		t.Errorf("expected empty fields, got %+v", got)
	}
}

func TestParseTuple_Malformed(t *testing.T) {
	_, err := ParseTuple([]byte("not a plist"))
	if err == nil {
		t.Fatal("expected error on malformed plist")
	}
}

func TestIsOwned(t *testing.T) {
	t.Run("matching id is owned", func(t *testing.T) {
		got, _ := ParseTuple([]byte(samplePlist))
		if !got.IsOwned("11111111-2222-4333-8444-555555555555") {
			t.Error("IsOwned should be true")
		}
	})
	t.Run("non-matching id is not owned", func(t *testing.T) {
		got, _ := ParseTuple([]byte(samplePlist))
		if got.IsOwned("00000000-0000-4000-8000-000000000000") {
			t.Error("IsOwned should be false on mismatch")
		}
	})
	t.Run("empty install id never owned", func(t *testing.T) {
		got, _ := ParseTuple([]byte(samplePlist))
		if got.IsOwned("") {
			t.Error("empty install id must not own")
		}
	})
	t.Run("unmanaged plist never owned", func(t *testing.T) {
		got, _ := ParseTuple([]byte(unmanagedPlist))
		if got.IsOwned("11111111-2222-4333-8444-555555555555") {
			t.Error("unmanaged plist must not be owned")
		}
	})
}

func TestSentinelErrors(t *testing.T) {
	if !errors.Is(ErrNotManaged, ErrNotManaged) {
		t.Error("ErrNotManaged should be its own target")
	}
	if !errors.Is(ErrInstallIDMismatch, ErrInstallIDMismatch) {
		t.Error("ErrInstallIDMismatch should be its own target")
	}
}
