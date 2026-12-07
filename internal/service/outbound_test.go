package service

import (
	"strings"
	"testing"
)

func TestSecretBoxRoundTripAndPlaintextCompat(t *testing.T) {
	box := NewSecretBox("super-random-test-key-0123456789abcdef")
	plain := "ghp_exampleTokenSecretValue12345"

	enc, err := box.Encrypt(plain)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if !strings.HasPrefix(enc, encryptedSecretPrefix) {
		t.Fatalf("expected prefix %q, got %q", encryptedSecretPrefix, enc)
	}
	if strings.Contains(enc, plain) {
		t.Fatal("ciphertext must not contain plaintext")
	}

	got, err := box.Decrypt(enc)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if got != plain {
		t.Fatalf("round-trip mismatch: got %q want %q", got, plain)
	}

	// Legacy plaintext values decrypt transparently.
	legacy, err := box.Decrypt("legacy-plaintext-token")
	if err != nil || legacy != "legacy-plaintext-token" {
		t.Fatalf("legacy plaintext failed: got=%q err=%v", legacy, err)
	}
}

func TestValidateOutboundURL_BlocksPrivateAndRequiresHTTPSForCreds(t *testing.T) {
	blocked := []struct {
		url          string
		requireHTTPS bool
	}{
		{"http://127.0.0.1:8080/hook", false},
		{"http://localhost:3000/hook", false},
		{"http://169.254.169.254/latest/meta-data", false},
		{"https://10.0.0.5/repo.git", true},
		{"http://github.com/org/repo.git", true},
		{"ftp://github.com/org/repo.git", false},
	}
	for _, tc := range blocked {
		if err := ValidateOutboundURL(tc.url, tc.requireHTTPS, false); err == nil {
			t.Errorf("expected ValidateOutboundURL(%q, requireHTTPS=%v) to fail", tc.url, tc.requireHTTPS)
		}
	}

	if err := ValidateOutboundURL("https://github.com/odvcencio/Orchard.git", true, false); err != nil {
		t.Errorf("expected valid public HTTPS mirror URL to pass, got %v", err)
	}
	if err := ValidateOutboundURL("http://127.0.0.1:8080/hook", false, true); err != nil {
		t.Errorf("expected loopback URL to pass when allowPrivate=true, got %v", err)
	}
}
