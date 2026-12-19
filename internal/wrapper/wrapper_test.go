package wrapper

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dungle-scrubs/svcs-macos/internal/config"
)

var update = flag.Bool("update", false, "regenerate golden wrapper fixtures")

func TestGenerate_NoSecretsReturnsEmptyPath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "wrappers")
	g := &Generator{Dir: dir}
	svc := &config.Service{
		Name:     "plain",
		Label:    "com.svcs.plain",
		Command:  "/bin/echo",
		PlainEnv: map[string]string{"PATH": "/usr/bin"},
	}
	path, err := g.Generate(svc)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if path != "" {
		t.Errorf("Generate returned %q; want empty path for service with no secrets", path)
	}
	// Wrappers dir should not be created if no wrapper was needed.
	if _, err := os.Stat(dir); err == nil {
		t.Error("wrappers dir was created for a no-secrets service")
	}
}

// A service whose op:// references were removed keeps any stale wrapper
// from an older apply byte-for-byte: Generate returns "" and touches
// nothing on disk.
func TestGenerate_NoSecretsPreservesStaleWrapper(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "wrappers")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dir, "plain.sh")
	staleBytes := []byte("#!/usr/bin/env bash\n# stale wrapper from an older config\nexit 9\n")
	if err := os.WriteFile(stale, staleBytes, 0o700); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(stale)
	if err != nil {
		t.Fatal(err)
	}

	g := &Generator{Dir: dir}
	svc := &config.Service{
		Name:    "plain",
		Label:   "com.svcs.plain",
		Command: "/bin/echo",
	}
	path, err := g.Generate(svc)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if path != "" {
		t.Errorf("Generate returned %q; want empty path for service with no secrets", path)
	}

	got, err := os.ReadFile(stale)
	if err != nil {
		t.Fatalf("read stale wrapper: %v", err)
	}
	if !bytes.Equal(got, staleBytes) {
		t.Errorf("stale wrapper was modified:\n--- got ---\n%s\n--- want ---\n%s", got, staleBytes)
	}
	after, err := os.Stat(stale)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Error("stale wrapper was rewritten (mtime changed); no-secrets Generate must not mutate it")
	}
}

func TestGenerate_WritesFileWithMode0700(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "wrappers")
	g := &Generator{Dir: dir}
	svc := secretService()

	path, err := g.Generate(svc)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	want := filepath.Join(dir, "secret-svc.sh")
	if path != want {
		t.Errorf("path = %q, want %q", path, want)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat wrapper: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o700 {
		t.Errorf("file mode = %o, want 0700", mode)
	}

	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat dir: %v", err)
	}
	if mode := dirInfo.Mode().Perm(); mode != 0o700 {
		t.Errorf("dir mode = %o, want 0700", mode)
	}
}

func TestGenerate_ChmodsParentDirOnDrift(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "wrappers")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	g := &Generator{Dir: dir}

	if _, err := g.Generate(secretService()); err != nil {
		t.Fatalf("Generate: %v", err)
	}

	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o700 {
		t.Errorf("parent mode after drift = %o, want 0700 (re-set on every apply)", mode)
	}
}

// The wrapper must launch through `op run` (which injects op:// references
// as secrets into the child environment), preferring opchain when it is on
// PATH and falling back to bare `op`. Both branches replace the wrapper
// with the launcher. Command and args stay shell quoted in both branches.
func TestGenerate_ExecFormWithFallback(t *testing.T) {
	g := &Generator{Dir: filepath.Join(t.TempDir(), "wrappers")}
	path, err := g.Generate(secretService())
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	body := string(data)

	if !strings.Contains(body, "if command -v opchain >/dev/null 2>&1; then") {
		t.Errorf("missing runtime opchain detection\n--- script ---\n%s", body)
	}
	if !strings.Contains(body, "exec opchain "+DefaultOpchainIdentity+" --read op run -- '/opt/homebrew/bin/some-tool' 'start'") {
		t.Errorf("missing exec opchain op run line\n--- script ---\n%s", body)
	}
	if !strings.Contains(body, "exec op run -- '/opt/homebrew/bin/some-tool' 'start'") {
		t.Errorf("missing bare op run fallback line\n--- script ---\n%s", body)
	}

	// The exec branch is the last thing in the script: nothing may follow
	// the closing fi.
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	if last != "fi" {
		t.Errorf("last line = %q; want the closing fi of the exec branch (D-016)", last)
	}
}

func TestGenerate_ExportsBothPlainAndOpEnv(t *testing.T) {
	g := &Generator{Dir: filepath.Join(t.TempDir(), "wrappers")}
	svc := secretService()
	svc.PlainEnv = map[string]string{
		"PATH":  "/usr/local/bin:/usr/bin:/bin",
		"DEBUG": "1",
	}
	path, err := g.Generate(svc)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	body := string(data)

	if !strings.Contains(body, `export PATH='/usr/local/bin:/usr/bin:/bin'`) {
		t.Errorf("missing plain PATH export\n--- script ---\n%s", body)
	}
	if !strings.Contains(body, `export DEBUG='1'`) {
		t.Errorf("missing plain DEBUG export\n--- script ---\n%s", body)
	}
	// op:// references are exported as literal shell-quoted values, exactly
	// like plain env; `op run` resolves them into the child at launch time.
	if !strings.Contains(body, `export SOME_TOKEN='op://Services/some-tool/token'`) {
		t.Errorf("missing literal op:// export\n--- script ---\n%s", body)
	}
}

// Wrappers never resolve secrets per-reference at the shell level: no
// `op read` subprocess, no resolve helper. Resolution is `op run`'s job.
func TestGenerate_NoPerReferenceOpRead(t *testing.T) {
	g := &Generator{Dir: filepath.Join(t.TempDir(), "wrappers")}
	path, err := g.Generate(secretService())
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	body := string(data)

	for _, banned := range []string{"op read", "$(resolve", "resolve()"} {
		if strings.Contains(body, banned) {
			t.Errorf("wrapper contains %q; per-reference resolution must not exist\n--- script ---\n%s", banned, body)
		}
	}
}

func TestGenerate_DeterministicOutput(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "wrappers")
	g := &Generator{Dir: dir}
	svc := secretService()
	svc.PlainEnv = map[string]string{"Z": "9", "A": "1", "M": "5"}
	svc.SecretRefs = map[string]string{
		"BETA":  "op://x/b/2",
		"ALPHA": "op://x/a/1",
		"GAMMA": "op://x/c/3",
	}

	path, err := g.Generate(svc)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Generate(svc); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	second, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Error("wrapper content is not deterministic across calls")
	}
}

func TestGenerate_ShellQuoteSafety(t *testing.T) {
	g := &Generator{Dir: filepath.Join(t.TempDir(), "wrappers")}
	svc := secretService()
	// Single quotes inside plain env values must be escaped using the
	// classic '...'\''...' pattern (close-quote, escape-quote, reopen-quote).
	svc.PlainEnv = map[string]string{"WEIRD": "a'b"}
	path, err := g.Generate(svc)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `export WEIRD='a'\''b'`) {
		t.Errorf("single quote in env value not escaped safely\n--- script ---\n%s", data)
	}
}

func TestGenerate_GoldenFixture(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "wrappers")
	g := &Generator{Dir: dir}
	svc := secretService()

	path, err := g.Generate(svc)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	golden := filepath.Join("testdata", "secret-svc.sh")
	if *update {
		if err := os.MkdirAll(filepath.Dir(golden), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("updated golden %s", golden)
		return
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden %s: %v (run with -update)", golden, err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("golden mismatch\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

// --- helper -----------------------------------------------------------------

func secretService() *config.Service {
	return &config.Service{
		Name:       "secret-svc",
		Label:      "com.svcs.secret-svc",
		Command:    "/opt/homebrew/bin/some-tool",
		Args:       []string{"start"},
		HasSecrets: true,
		SecretRefs: map[string]string{"SOME_TOKEN": "op://Services/some-tool/token"},
	}
}

// A service that sets opchainIdentity launches only through opchain under
// that identity: no bare-op fallback, since bare op is signed in as another
// account. The script refuses with 127 when opchain is missing, and the
// exec line is its last.
func TestGenerate_SetIdentityHasNoFallback(t *testing.T) {
	g := &Generator{Dir: filepath.Join(t.TempDir(), "wrappers")}
	svc := secretService()
	svc.OpchainIdentity = "assistant"
	path, err := g.Generate(svc)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	body := string(data)

	if !strings.Contains(body, "if ! command -v opchain >/dev/null 2>&1; then") {
		t.Errorf("missing opchain presence check\n--- script ---\n%s", body)
	}
	if !strings.Contains(body, "  exit 127\nfi\n") {
		t.Errorf("missing refusal when opchain is absent\n--- script ---\n%s", body)
	}
	if strings.Contains(body, "exec op run") {
		t.Errorf("a set identity must not fall back to bare op\n--- script ---\n%s", body)
	}
	if strings.Contains(body, DefaultOpchainIdentity) {
		t.Errorf("a set identity must not name the default identity\n--- script ---\n%s", body)
	}
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	want := "exec opchain 'assistant' --read op run -- '/opt/homebrew/bin/some-tool' 'start'"
	if last := lines[len(lines)-1]; last != want {
		t.Errorf("last line = %q, want %q", last, want)
	}
}
