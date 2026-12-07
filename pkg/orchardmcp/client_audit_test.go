package orchardmcp

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAuditPass2_ResolveAuthSnakeCaseAndStrictOriginBinding(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ORCHARD_URL", "")
	t.Setenv("ORCHARD_TOKEN", "")

	cfgJSON := `{
  "orchard_url": "https://orchard.m31labs.dev",
  "token": "prod-secret-token",
  "orchard_profiles": {
    "https://staging.example.com:8443": {
      "token": "staging-token"
    }
  }
}`
	if err := os.WriteFile(filepath.Join(home, ".graftconfig"), []byte(cfgJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	// Default URL uses canonical snake_case fields.
	u, tok, err := resolveAuth()
	if err != nil {
		t.Fatalf("resolveAuth default: %v", err)
	}
	if u != "https://orchard.m31labs.dev" || tok != "prod-secret-token" {
		t.Fatalf("got (%q, %q)", u, tok)
	}

	// Exact profile origin match works.
	t.Setenv("ORCHARD_URL", "https://staging.example.com:8443/")
	u, tok, err = resolveAuth()
	if err != nil {
		t.Fatalf("resolveAuth profile: %v", err)
	}
	if tok != "staging-token" {
		t.Fatalf("expected staging-token, got %q", tok)
	}

	// Different origin MUST NOT receive prod-secret-token!
	t.Setenv("ORCHARD_URL", "https://evil.example.com")
	if _, tok, err := resolveAuth(); err == nil || tok != "" {
		t.Fatalf("leaked token %q across origin boundary (err=%v)", tok, err)
	}
}
