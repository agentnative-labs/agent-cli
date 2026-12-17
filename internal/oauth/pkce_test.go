package oauth

import (
	"encoding/base64"
	"strings"
	"testing"
)

// RFC 7636 appendix B.
func TestChallengeRFC7636Vector(t *testing.T) {
	octets := []byte{116, 24, 223, 180, 151, 153, 224, 37, 79, 250, 96, 125, 216, 173,
		187, 186, 22, 212, 37, 77, 105, 214, 191, 240, 91, 88, 5, 88, 83,
		132, 141, 121}
	verifier := base64.RawURLEncoding.EncodeToString(octets)
	if verifier != "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk" {
		t.Fatalf("verifier %q", verifier)
	}
	if got := challengeS256(verifier); got != "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM" {
		t.Fatalf("challenge %q", got)
	}
}

func TestNewPKCE(t *testing.T) {
	a, b := NewPKCE(), NewPKCE()
	if a.Verifier == b.Verifier || len(a.Verifier) < 43 || len(a.Verifier) > 128 {
		t.Fatalf("verifiers %q %q", a.Verifier, b.Verifier)
	}
	if a.Challenge != challengeS256(a.Verifier) {
		t.Fatal("challenge does not match verifier")
	}
	if s1, s2 := NewState(), NewState(); s1 == s2 {
		t.Fatal("state repeats")
	}
}

func TestClean(t *testing.T) {
	got := Clean("bad\x1b[31m red\nline\u0007" + strings.Repeat("x", 500))
	if strings.ContainsAny(got, "\x1b\n\u0007") || len([]rune(got)) > maxCleanRunes {
		t.Fatalf("not cleaned: %q", got)
	}
}
