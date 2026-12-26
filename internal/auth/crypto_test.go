package auth

import "testing"

func TestHashDeviceIDDeterministicAndKeyed(t *testing.T) {
	h1 := HashDeviceID("device-123", "pepper-a")
	h2 := HashDeviceID(" device-123 ", "pepper-a")
	h3 := HashDeviceID("device-123", "pepper-b")

	if h1 != h2 {
		t.Fatalf("expected trimmed device IDs to produce same hash: %q vs %q", h1, h2)
	}
	if h1 == h3 {
		t.Fatalf("expected different peppers to produce different hashes")
	}
}

func TestPasswordHashAndVerify(t *testing.T) {
	encoded, err := HashPassword("correct-horse-battery")
	if err != nil {
		t.Fatalf("HashPassword failed: %v", err)
	}

	ok, err := VerifyPassword("correct-horse-battery", encoded)
	if err != nil || !ok {
		t.Fatalf("expected password verification to succeed, ok=%v err=%v", ok, err)
	}

	ok, err = VerifyPassword("wrong-password", encoded)
	if err != nil {
		t.Fatalf("VerifyPassword unexpected error: %v", err)
	}
	if ok {
		t.Fatalf("expected wrong password to fail verification")
	}
}

func TestGenerateSessionToken(t *testing.T) {
	t1, err := GenerateSessionToken()
	if err != nil {
		t.Fatalf("GenerateSessionToken failed: %v", err)
	}
	t2, err := GenerateSessionToken()
	if err != nil {
		t.Fatalf("GenerateSessionToken failed: %v", err)
	}
	if t1 == "" || t1 == t2 {
		t.Fatalf("expected unique non-empty session tokens")
	}
}
