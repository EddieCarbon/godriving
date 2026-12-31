package auth

import (
	"strings"
	"testing"
)

func TestHashAndVerifyPassword(t *testing.T) {
	hash, err := HashPassword("super-secret-password-123")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if hash == "" || hash == "super-secret-password-123" {
		t.Fatalf("expected bcrypt hash, got %q", hash)
	}
	if !VerifyPassword("super-secret-password-123", hash) {
		t.Fatalf("expected VerifyPassword to succeed for matching password")
	}
	if VerifyPassword("wrong-password", hash) {
		t.Fatalf("expected VerifyPassword to fail for wrong password")
	}
	if VerifyPassword("super-secret-password-123", "not-a-valid-bcrypt-hash") {
		t.Fatalf("expected VerifyPassword to fail for malformed hash")
	}
}

func TestGenerateOpaqueTokenAndHashToken(t *testing.T) {
	raw1, hash1, err := GenerateOpaqueToken("gdext_")
	if err != nil {
		t.Fatalf("GenerateOpaqueToken 1: %v", err)
	}
	raw2, hash2, err := GenerateOpaqueToken("gdext_")
	if err != nil {
		t.Fatalf("GenerateOpaqueToken 2: %v", err)
	}

	if !strings.HasPrefix(raw1, "gdext_") {
		t.Fatalf("expected prefix gdext_, got %q", raw1)
	}
	if len(hash1) != 64 {
		t.Fatalf("expected 64-char SHA-256 hex digest, got len=%d", len(hash1))
	}
	if HashToken(raw1) != hash1 {
		t.Fatalf("HashToken(raw1) = %q, want %q", HashToken(raw1), hash1)
	}
	if raw1 == raw2 || hash1 == hash2 {
		t.Fatalf("expected distinct random tokens on consecutive calls")
	}
}
