// Package oauth holds the provider independent parts of a browser sign-in: PKCE, the
// loopback callback, token requests and credential storage.
package oauth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"unicode"
)

const (
	// ChallengeMethod is the only PKCE method offered; plain would expose the verifier.
	ChallengeMethod = "S256"

	verifierBytes = 32
	randomBytes   = 32

	// maxCleanRunes bounds text that comes from a server before it reaches the terminal.
	maxCleanRunes = 200
)

// PKCE is one verifier and its S256 challenge (RFC 7636).
type PKCE struct {
	Verifier  string
	Challenge string
}

// NewPKCE draws a fresh verifier.
func NewPKCE() PKCE {
	v := RandomString(verifierBytes)
	return PKCE{Verifier: v, Challenge: challengeS256(v)}
}

func challengeS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// RandomString returns n random bytes as unpadded base64url, for state and nonce values.
func RandomString(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // crypto/rand.Read never fails
	return base64.RawURLEncoding.EncodeToString(b)
}

// NewState returns a random state or nonce value.
func NewState() string { return RandomString(randomBytes) }

// Clean removes control characters and bounds the length of server supplied text.
func Clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	if r := []rune(s); len(r) > maxCleanRunes {
		s = string(r[:maxCleanRunes])
	}
	return strings.TrimSpace(s)
}
