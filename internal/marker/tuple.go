package marker

import (
	"errors"
	"fmt"

	hplist "howett.net/plist"
)

// Plist marker key names. Mirror the constants in internal/plist to avoid an
// import cycle (plist imports config, marker is below both).
const (
	keyManaged     = "com.svcs.managed"
	keyInstallID   = "com.svcs.installID"
	keyServiceName = "com.svcs.serviceName"
	keyFragment    = "com.svcs.fragment"
)

// Tuple is the per-plist ownership signature.
//
// A plist is treated as svcs-managed iff Managed == true AND InstallID
// matches this machine's install id. ServiceName carries the YAML map key;
// Fragment carries the defining fragment file stem for prune decisions.
type Tuple struct {
	Managed     bool
	InstallID   string
	ServiceName string
	Fragment    string
}

// ParseTuple extracts the com.svcs.* marker keys from a plist. Missing keys
// are reported as zero values (Managed=false, InstallID="",
// ServiceName="", Fragment=""). A malformed plist returns an error.
func ParseTuple(plistBytes []byte) (Tuple, error) {
	var raw map[string]any
	if _, err := hplist.Unmarshal(plistBytes, &raw); err != nil {
		return Tuple{}, fmt.Errorf("parse plist: %w", err)
	}
	t := Tuple{}
	if v, ok := raw[keyManaged]; ok {
		b, ok := v.(bool)
		if !ok {
			return Tuple{}, fmt.Errorf("%s is not a boolean: %T", keyManaged, v)
		}
		t.Managed = b
	}
	var err error
	if t.InstallID, err = stringKey(raw, keyInstallID); err != nil {
		return Tuple{}, err
	}
	if t.ServiceName, err = stringKey(raw, keyServiceName); err != nil {
		return Tuple{}, err
	}
	if t.Fragment, err = stringKey(raw, keyFragment); err != nil {
		return Tuple{}, err
	}
	return t, nil
}

// stringKey returns raw[key] as a string, "" when absent.
func stringKey(raw map[string]any, key string) (string, error) {
	v, ok := raw[key]
	if !ok {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%s is not a string: %T", key, v)
	}
	return s, nil
}

// IsOwned reports whether t belongs to the svcs install with installID.
// Managed plists with a non-matching install id are foreign-managed and MUST
// NOT be touched.
func (t Tuple) IsOwned(installID string) bool {
	if !t.Managed {
		return false
	}
	if t.InstallID == "" || installID == "" {
		return false
	}
	return t.InstallID == installID
}

// ErrNotManaged is returned by destroy paths when a plist lacks the managed
// marker. Callers compare with errors.Is.
var ErrNotManaged = errors.New("plist is not svcs-managed")

// ErrInstallIDMismatch is returned when a managed plist belongs to a different
// install (e.g., synced from another machine).
var ErrInstallIDMismatch = errors.New("plist install id does not match this machine")
