package subscription

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/oauth"
	"github.com/agentnative-labs/agent-cli/internal/session"
)

const (
	paramResponseType      = "response_type"
	paramScope             = "scope"
	paramCodeChallenge     = "code_challenge"
	paramChallengeMethod   = "code_challenge_method"
	paramNonce             = "nonce"
	responseTypeCode       = "code"
	scopeSeparator         = " "
	errPlanScopeNotGranted = "%s plan usage was not granted (scope %s missing); the account or plan may not allow it"
)

// Env is what a sign-in needs from its surroundings.
type Env struct {
	// Out receives the instructions and the authorization URL.
	Out  io.Writer
	Open oauth.Opener
	HTTP *http.Client
	Now  func() time.Time
	// Timeout bounds the wait for the browser.
	Timeout time.Duration
	// LockDir holds the record lock files, the same directory Source uses.
	LockDir string
}

// signIn is the state of one sign-in attempt.
type signIn struct {
	p        Provider
	rec      Record
	first    bool
	pkce     oauth.PKCE
	state    string
	nonce    string
	redirect string
}

// Login runs the browser sign-in for the provider description p and stores the result
// under name. Nothing is stored unless the browser comes back with a valid response.
func Login(ctx context.Context, p Provider, store oauth.Store, name string, env Env) (Account, error) {
	rec, _, err := loadRecord(store, name)
	if err != nil {
		return Account{}, err
	}
	s := &signIn{p: p, rec: rec, first: rec.ClientID == "", pkce: oauth.NewPKCE(), state: oauth.NewState(), nonce: oauth.NewState()}
	if s.rec.HostID == "" {
		s.rec.HostID = session.NewID()
	}
	cb, err := oauth.Listen(p.CallbackPath, s.state)
	if err != nil {
		return Account{}, err
	}
	defer cb.Close()
	s.redirect = cb.RedirectURI()
	authURL := s.authorizeURL()
	_, _ = fmt.Fprintf(env.Out, "%s\n%s\n", p.SignInText, authURL)
	_ = env.Open(authURL)
	values, err := cb.Wait(ctx, env.Timeout)
	if err != nil {
		return Account{}, err
	}
	if err := s.takeClientID(values); err != nil {
		return Account{}, err
	}
	// The issued client id is kept even if the exchange fails, so a retry reuses it.
	if _, err := s.save(ctx, store, name, env.LockDir, false); err != nil {
		return Account{}, err
	}
	code := values.Get(oauth.ParamCode)
	if code == "" {
		return Account{}, errors.New("the sign-in response has no authorization code")
	}
	now := env.Now()
	tok, err := oauth.Exchange(ctx, env.HTTP, p.TokenURL, s.rec.ClientID, code, s.pkce.Verifier, s.redirect, p.tokenParams(), now)
	if err != nil {
		return Account{}, err
	}
	if err := s.accept(tok, now); err != nil {
		return Account{}, err
	}
	saved, err := s.save(ctx, store, name, env.LockDir, true)
	if err != nil {
		return Account{}, err
	}
	return saved.account(), nil
}

// save writes this sign-in under the record lock onto the record as stored now, not as
// read before the browser wait: a refresh of the old grant holding the lock finishes
// first and is then replaced, instead of overwriting the new grant afterwards. The lock
// is never held while waiting for the browser.
func (s *signIn) save(ctx context.Context, store oauth.Store, name, lockDir string, withTokens bool) (Record, error) {
	unlock, err := lockRecord(ctx, lockDir, name)
	if err != nil {
		return Record{}, err
	}
	defer unlock()
	cur, _, err := loadRecord(store, name)
	if err != nil {
		return Record{}, err
	}
	out := cur
	if withTokens {
		out = s.rec
	} else if cur.ClientID != "" {
		// Another sign-in may have stored its own client id and tokens meanwhile; pairing
		// them with this id would break them if this login fails. Success writes both.
		return cur, nil
	}
	// The new tokens belong to this client id; a host id is made once per name.
	out.ClientID, out.HostID = s.rec.ClientID, cmp.Or(cur.HostID, s.rec.HostID)
	return out, saveRecord(store, name, out)
}

func (s *signIn) authorizeURL() string {
	p := s.p
	q := url.Values{}
	q.Set(paramResponseType, responseTypeCode)
	q.Set(oauth.ParamRedirectURI, s.redirect)
	q.Set(paramScope, strings.Join(p.Scopes, scopeSeparator))
	q.Set(p.ResourceParam, p.Resource)
	q.Set(paramCodeChallenge, s.pkce.Challenge)
	q.Set(paramChallengeMethod, oauth.ChallengeMethod)
	q.Set(oauth.ParamState, s.state)
	q.Set(paramNonce, s.nonce)
	q.Set(p.HostIDParam, p.HostIDPrefix+s.rec.HostID)
	if s.first {
		q.Set(oauth.ParamClientID, p.DynamicClientID)
		for k, v := range p.FirstSignInParams {
			q.Set(k, v)
		}
	} else {
		// No id_token_hint: the URL is printed and passed to the browser opener's
		// command line, where an ID token must not appear.
		q.Set(oauth.ParamClientID, s.rec.ClientID)
	}
	return p.AuthorizeURL + "?" + q.Encode()
}

// takeClientID reads the issued client id of a first sign-in; the callback has already
// checked the state, so the value comes from this sign-in.
func (s *signIn) takeClientID(values url.Values) error {
	if !s.first {
		return nil
	}
	id := values.Get(s.p.IssuedClientParam)
	if id == "" {
		return fmt.Errorf("the sign-in response carries no issued client id (%s)", s.p.IssuedClientParam)
	}
	if !strings.HasPrefix(id, s.p.IssuedClientPrefix) {
		return fmt.Errorf("the sign-in response's client id does not start with %s", s.p.IssuedClientPrefix)
	}
	s.rec.ClientID = id
	return nil
}

// accept checks the granted scope and the ID token and copies the tokens into the record.
func (s *signIn) accept(tok oauth.Token, now time.Time) error {
	if tok.Scopes == nil {
		// RFC 6749 5.1: an omitted scope is the requested one.
		tok.Scopes = s.p.Scopes
	}
	if !slices.Contains(tok.Scopes, s.p.RequiredScope) {
		return fmt.Errorf(errPlanScopeNotGranted, s.p.Title, s.p.RequiredScope)
	}
	if tok.IDToken == "" {
		return errors.New("the token response has no ID token")
	}
	claims, err := checkIDToken(s.p, tok.IDToken, s.rec.ClientID, s.nonce, now)
	if err != nil {
		return err
	}
	s.rec.Subject, s.rec.Email = claims.Subject, claims.Email
	s.rec.apply(tok)
	return nil
}

// apply stores a token response in the record.
func (r *Record) apply(tok oauth.Token) {
	r.AccessToken, r.RefreshToken = tok.AccessToken, tok.RefreshToken
	r.Expiry = tok.Expiry
	if r.Expiry.IsZero() {
		r.Expiry = accessExpiry(tok.AccessToken)
	}
	if tok.IDToken != "" {
		r.IDToken = tok.IDToken
	}
	if tok.Scopes != nil {
		r.Scopes = tok.Scopes
	}
}

func (p Provider) tokenParams() url.Values {
	return url.Values{p.ResourceParam: {p.Resource}}
}
