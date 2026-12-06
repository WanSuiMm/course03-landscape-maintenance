package platform

import (
	"strings"
	"testing"
)

func TestPasswordHashRoundTripAndSaltUniqueness(t *testing.T) {
	password := "correct horse battery staple"
	first, err := HashPassword(password)
	if err != nil {
		t.Fatalf("HashPassword() error = %v", err)
	}
	second, err := HashPassword(password)
	if err != nil {
		t.Fatalf("HashPassword() second error = %v", err)
	}
	if first == second {
		t.Fatal("independent password hashes unexpectedly matched")
	}
	if !VerifyPassword(password, first) {
		t.Fatal("VerifyPassword() rejected the original password")
	}
	if VerifyPassword("another password", first) {
		t.Fatal("VerifyPassword() accepted a different password")
	}
}

func TestVerifyPasswordRejectsMalformedAndUnboundedEncodings(t *testing.T) {
	for _, encoded := range []string{
		"",
		"pbkdf2-sha256$v2$600000$YWJj$YWJj",
		"pbkdf2-sha256$v1$999999999$YWJj$YWJj",
		"pbkdf2-sha256$v1$600000$YWJj$YWJj",
		strings.Repeat("x", maxPasswordHashBytes+1),
	} {
		if VerifyPassword("password", encoded) {
			t.Fatalf("VerifyPassword() accepted malformed verifier %q", encoded)
		}
	}
}

func TestSessionTokenIsStrongAndOnlyDigestIsStored(t *testing.T) {
	first, err := NewSessionToken()
	if err != nil {
		t.Fatalf("NewSessionToken() error = %v", err)
	}
	second, err := NewSessionToken()
	if err != nil {
		t.Fatalf("NewSessionToken() second error = %v", err)
	}
	if len(first) != 43 || first == second {
		t.Fatalf("unexpected session token shape or collision: length=%d", len(first))
	}
	if len(TokenHash(first)) != 64 || TokenHash(first) == first {
		t.Fatal("TokenHash() did not produce a 64-character digest")
	}
}
