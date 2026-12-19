// Owns: marker tuple fixtures for the com.svcs.* scheme.
package marker

import (
	"testing"

	hplist "howett.net/plist"
)

func encodeTuple(t *testing.T, m map[string]any) []byte {
	t.Helper()
	b, err := hplist.Marshal(m, hplist.XMLFormat)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseTuple_FragmentKey(t *testing.T) {
	b := encodeTuple(t, map[string]any{
		keyManaged:     true,
		keyInstallID:   "id-1",
		keyServiceName: "sinew",
		keyFragment:    "personal",
	})
	tup, err := ParseTuple(b)
	if err != nil {
		t.Fatalf("ParseTuple: %v", err)
	}
	if !tup.Managed || tup.InstallID != "id-1" || tup.ServiceName != "sinew" || tup.Fragment != "personal" {
		t.Errorf("tuple = %+v, want full svcs tuple with fragment", tup)
	}
}

func TestParseTuple_MissingFragmentIsZero(t *testing.T) {
	b := encodeTuple(t, map[string]any{keyManaged: true, keyInstallID: "id-1", keyServiceName: "x"})
	tup, err := ParseTuple(b)
	if err != nil {
		t.Fatal(err)
	}
	if tup.Fragment != "" {
		t.Errorf("fragment = %q, want empty", tup.Fragment)
	}
}
