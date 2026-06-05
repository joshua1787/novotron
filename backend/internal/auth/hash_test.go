package auth

import "testing"

func TestHashPasswordVerifyRoundTrip(t *testing.T) {
	hash, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}

	if err := VerifyPassword("correct horse battery staple", hash); err != nil {
		t.Fatalf("VerifyPassword: %v", err)
	}
	if err := VerifyPassword("wrong password", hash); err == nil {
		t.Fatal("VerifyPassword with wrong password: expected error")
	}
}

func TestHashPINVerifyRoundTrip(t *testing.T) {
	hash, err := HashPIN("493827")
	if err != nil {
		t.Fatalf("HashPIN: %v", err)
	}

	if err := VerifyPIN("493827", hash); err != nil {
		t.Fatalf("VerifyPIN: %v", err)
	}
	if err := VerifyPIN("000000", hash); err == nil {
		t.Fatal("VerifyPIN with wrong PIN: expected error")
	}
}

func TestVerifySecretRejectsMalformedHash(t *testing.T) {
	if err := VerifyPassword("password", "not-an-argon2id-hash"); err == nil {
		t.Fatal("VerifyPassword malformed hash: expected error")
	}
}
