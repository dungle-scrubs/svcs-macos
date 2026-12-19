package redact

import "testing"

func TestRedact(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"plain text untouched", "no secrets here", "no secrets here"},
		{"single ref mid-line", "API_KEY=op://Services/api/key", "API_KEY=" + Placeholder},
		{"single ref word-bounded", "Use op://Vault/item/field for auth", "Use " + Placeholder + " for auth"},
		{"trailing period preserved", "ref op://Vault/Item/Field.", "ref " + Placeholder + "."},
		{"trailing comma preserved", "x=op://a/b/c, y=42", "x=" + Placeholder + ", y=42"},
		{"multiple refs", "a=op://x/y/z, b=op://w/u/v", "a=" + Placeholder + ", b=" + Placeholder},
		{"hyphens and underscores", "ref op://My-Vault/My_Item/api-key end", "ref " + Placeholder + " end"},
		{"in single quotes", "val='op://Vault/Item/Field'", "val='" + Placeholder + "'"},
		{"in double quotes", `val="op://Vault/Item/Field"`, `val="` + Placeholder + `"`},
		{"plain http url left alone", "https://example.com/op-something", "https://example.com/op-something"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Redact(c.in); got != c.want {
				t.Errorf("Redact(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestRedactBytes(t *testing.T) {
	in := []byte("some op://Vault/item/field stderr\n")
	got := RedactBytes(in)
	want := []byte("some " + Placeholder + " stderr\n")
	if string(got) != string(want) {
		t.Errorf("RedactBytes = %q, want %q", got, want)
	}
}

// Placeholder must NEVER itself match the redaction regex (no infinite-loop
// risk if Redact is applied twice).
func TestRedact_PlaceholderIsIdempotent(t *testing.T) {
	once := Redact("op://a/b/c")
	twice := Redact(once)
	if once != twice {
		t.Errorf("Redact not idempotent: once=%q twice=%q", once, twice)
	}
	if once != Placeholder {
		t.Errorf("first Redact = %q, want %q", once, Placeholder)
	}
}
