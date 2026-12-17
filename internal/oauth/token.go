package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	ParamGrantType     = "grant_type"
	ParamClientID      = "client_id"
	ParamCode          = "code"
	ParamCodeVerifier  = "code_verifier"
	ParamRedirectURI   = "redirect_uri"
	ParamRefreshToken  = "refresh_token"
	ParamToken         = "token"
	ParamTokenTypeHint = "token_type_hint"

	GrantAuthorizationCode = "authorization_code"
	GrantRefreshToken      = "refresh_token"
	TokenTypeRefresh       = "refresh_token"

	// RequestTimeout bounds every token, refresh and revoke request.
	RequestTimeout = 30 * time.Second
	// MaxResponseBytes bounds what is read from an authorization server; tokens are a few KiB.
	MaxResponseBytes = 1 << 20

	contentTypeForm = "application/x-www-form-urlencoded"
	headerAccept    = "Accept"
	contentTypeJSON = "application/json"
)

// ErrResponseTooLarge means a server answered with more than MaxResponseBytes.
var ErrResponseTooLarge = errors.New("authorization server response is too large")

// Token is what a token endpoint grants.
type Token struct {
	AccessToken  string
	RefreshToken string
	IDToken      string
	// Expiry is zero when the server sent no lifetime.
	Expiry time.Time
	// Scopes is nil when the server did not say which scopes it granted.
	Scopes []string
}

// TokenError is an error answer of a token or revoke endpoint. Only the OAuth error code
// and a cleaned description are kept, never the body.
type TokenError struct {
	Status      int
	Code        string
	Description string
}

func (e *TokenError) Error() string {
	switch {
	case e.Code == "":
		return fmt.Sprintf("authorization server answered HTTP %d", e.Status)
	case e.Description == "":
		return fmt.Sprintf("authorization server error %s (HTTP %d)", e.Code, e.Status)
	}
	return fmt.Sprintf("authorization server error %s (HTTP %d): %s", e.Code, e.Status, e.Description)
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token"`
	ExpiresIn    int64  `json:"expires_in"`
	Scope        string `json:"scope"`
}

// Exchange trades an authorization code for tokens; extra carries provider parameters.
func Exchange(ctx context.Context, hc *http.Client, tokenURL, clientID, code, verifier, redirectURI string, extra url.Values, now time.Time) (Token, error) {
	form := withExtra(extra)
	form.Set(ParamGrantType, GrantAuthorizationCode)
	form.Set(ParamClientID, clientID)
	form.Set(ParamCode, code)
	form.Set(ParamCodeVerifier, verifier)
	form.Set(ParamRedirectURI, redirectURI)
	return requestToken(ctx, hc, tokenURL, form, now)
}

// Refresh redeems a refresh token. A response without a new refresh token keeps the old one.
func Refresh(ctx context.Context, hc *http.Client, tokenURL, clientID, refreshToken string, extra url.Values, now time.Time) (Token, error) {
	form := withExtra(extra)
	form.Set(ParamGrantType, GrantRefreshToken)
	form.Set(ParamClientID, clientID)
	form.Set(ParamRefreshToken, refreshToken)
	t, err := requestToken(ctx, hc, tokenURL, form, now)
	if err == nil && t.RefreshToken == "" {
		t.RefreshToken = refreshToken
	}
	return t, err
}

// Revoke asks the server to revoke a refresh token (RFC 7009).
func Revoke(ctx context.Context, hc *http.Client, revokeURL, clientID, refreshToken string) error {
	form := url.Values{}
	form.Set(ParamToken, refreshToken)
	form.Set(ParamTokenTypeHint, TokenTypeRefresh)
	form.Set(ParamClientID, clientID)
	_, err := postForm(ctx, hc, revokeURL, form)
	return err
}

func withExtra(extra url.Values) url.Values {
	form := url.Values{}
	for k, v := range extra {
		form[k] = append([]string(nil), v...)
	}
	return form
}

func requestToken(ctx context.Context, hc *http.Client, tokenURL string, form url.Values, now time.Time) (Token, error) {
	body, err := postForm(ctx, hc, tokenURL, form)
	if err != nil {
		return Token{}, err
	}
	var r tokenResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return Token{}, errors.New("token endpoint answered with invalid JSON")
	}
	if r.AccessToken == "" {
		return Token{}, errors.New("token endpoint answered without an access token")
	}
	t := Token{AccessToken: r.AccessToken, RefreshToken: r.RefreshToken, IDToken: r.IDToken}
	if r.ExpiresIn > 0 {
		t.Expiry = now.Add(time.Duration(r.ExpiresIn) * time.Second)
	}
	if r.Scope != "" {
		t.Scopes = strings.Fields(r.Scope)
	}
	return t, nil
}

// postForm sends form and returns the body of a 2xx answer. Errors never contain the
// form or the body, because both may hold secrets.
func postForm(ctx context.Context, hc *http.Client, endpoint string, form url.Values) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("invalid endpoint URL %s", endpoint)
	}
	req.Header.Set("Content-Type", contentTypeForm)
	req.Header.Set(headerAccept, contentTypeJSON)
	resp, err := hc.Do(req)
	if err != nil {
		// The transport error names only the URL and the network failure; the form is in the body.
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := ReadLimited(resp.Body, MaxResponseBytes)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		return nil, tokenError(resp.StatusCode, body)
	}
	return body, nil
}

// ReadLimited reads at most limit bytes and fails beyond that.
func ReadLimited(r io.Reader, limit int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, errors.New("read authorization server response failed")
	}
	if int64(len(body)) > limit {
		return nil, ErrResponseTooLarge
	}
	return body, nil
}

func tokenError(status int, body []byte) error {
	var e struct {
		Code        string `json:"error"`
		Description string `json:"error_description"`
	}
	_ = json.Unmarshal(body, &e)
	return &TokenError{Status: status, Code: Clean(e.Code), Description: Clean(e.Description)}
}
