package platform

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"hash"
	"strconv"
	"strings"

	"crypto/pbkdf2"
)

const (
	passwordHashScheme    = "pbkdf2-sha256"
	passwordHashVersion   = "v1"
	passwordIterations    = 600_000
	passwordMinIterations = 100_000
	passwordMaxIterations = 1_000_000
	passwordSaltBytes     = 16
	passwordKeyBytes      = 32
	maxPasswordHashBytes  = 256
)

// HashPassword derives a versioned PBKDF2-HMAC-SHA256 verifier. The random salt
// and bounded parameter format are intentionally local to the Go service; they
// do not imply compatibility with another service's password records.
func HashPassword(password string) (string, error) {
	salt := make([]byte, passwordSaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate password salt: %w", err)
	}
	derived, err := pbkdf2.Key[hash.Hash](sha256.New, password, salt, passwordIterations, passwordKeyBytes)
	if err != nil {
		return "", fmt.Errorf("derive password verifier: %w", err)
	}
	return strings.Join([]string{
		passwordHashScheme,
		passwordHashVersion,
		strconv.Itoa(passwordIterations),
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(derived),
	}, "$"), nil
}

// VerifyPassword validates the bounded encoding before doing any key
// derivation, then compares verifiers in constant time.
func VerifyPassword(password, encoded string) bool {
	if len(encoded) == 0 || len(encoded) > maxPasswordHashBytes {
		return false
	}
	parts := strings.Split(encoded, "$")
	if len(parts) != 5 || parts[0] != passwordHashScheme || parts[1] != passwordHashVersion {
		return false
	}
	iterations, err := strconv.Atoi(parts[2])
	if err != nil || iterations < passwordMinIterations || iterations > passwordMaxIterations {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil || len(salt) != passwordSaltBytes {
		return false
	}
	expected, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(expected) != passwordKeyBytes {
		return false
	}
	actual, err := pbkdf2.Key[hash.Hash](sha256.New, password, salt, iterations, passwordKeyBytes)
	if err != nil || len(actual) != len(expected) {
		return false
	}
	return subtle.ConstantTimeCompare(actual, expected) == 1
}

// NewSessionToken returns 256 bits of cryptographically secure bearer-token
// material in URL-safe, unpadded base64 form.
func NewSessionToken() (string, error) {
	material := make([]byte, 32)
	if _, err := rand.Read(material); err != nil {
		return "", fmt.Errorf("generate session token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(material), nil
}

// TokenHash returns the lowercase hexadecimal SHA-256 digest stored for a
// bearer token. Raw session tokens must not be persisted.
func TokenHash(token string) string {
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:])
}
