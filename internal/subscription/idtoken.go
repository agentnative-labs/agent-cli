package subscription

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

const (
	jwtParts = 3
	// idTokenLeeway absorbs clock skew between this machine and the issuer.
	idTokenLeeway = time.Minute
)

type idClaims struct {
	Issuer   string   `json:"iss"`
	Audience audience `json:"aud"`
	Expiry   int64    `json:"exp"`
	Nonce    string   `json:"nonce"`
	Email    string   `json:"email"`
	Subject  string   `json:"sub"`
}

// audience accepts the aud claim as a string or a list.
type audience []string

func (a *audience) UnmarshalJSON(b []byte) error {
	var one string
	if json.Unmarshal(b, &one) == nil {
		*a = audience{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*a = many
	return nil
}

// jwtPayload decodes the claims of a JWT without verifying its signature.
func jwtPayload(token string, v any) error {
	parts := strings.Split(token, ".")
	if len(parts) != jwtParts {
		return errors.New("not a JWT")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return errors.New("JWT payload is not base64url")
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return errors.New("JWT payload is not JSON")
	}
	return nil
}

// checkIDToken validates the claims of an ID token received straight from the token
// endpoint over TLS, which is why its signature is not verified. An empty nonce skips
// the nonce check, for refreshes. Errors never contain the token.
func checkIDToken(p Provider, token, clientID, nonce string, now time.Time) (idClaims, error) {
	var c idClaims
	if err := jwtPayload(token, &c); err != nil {
		return idClaims{}, errors.New("ID token unreadable: " + err.Error())
	}
	switch {
	case c.Issuer != p.Issuer:
		return idClaims{}, errors.New("ID token has an unexpected issuer")
	case !slices.Contains(c.Audience, clientID):
		return idClaims{}, errors.New("ID token is not for this client")
	case !now.Before(time.Unix(c.Expiry, 0).Add(idTokenLeeway)):
		return idClaims{}, errors.New("ID token has expired")
	case nonce != "" && c.Nonce != nonce:
		return idClaims{}, errors.New("ID token nonce does not match this sign-in")
	}
	return c, nil
}

// accessExpiry is the exp claim of a JWT access token, for servers that send no expires_in.
func accessExpiry(token string) time.Time {
	var c struct {
		Expiry int64 `json:"exp"`
	}
	if jwtPayload(token, &c) != nil || c.Expiry == 0 {
		return time.Time{}
	}
	return time.Unix(c.Expiry, 0)
}
