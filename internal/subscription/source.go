package subscription

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/semiherdogan/agent-cli/internal/oauth"
)

const (
	// RefreshMargin refreshes an access token this long before it expires, so a request
	// started with it does not fail mid-flight.
	RefreshMargin = 2 * time.Minute

	lockSuffix = ".lock"
)

// grantGone are the refresh errors after which only a new sign-in helps.
var grantGone = []string{
	"invalid_grant", "invalid_refresh_token", "token_expired",
	"refresh_token_expired", "refresh_token_invalidated", "refresh_token_reused",
}

// Source hands out valid access tokens for one signed-in provider name. It is safe for
// concurrent use; across processes a lock file in LockDir serialises refreshes.
type Source struct {
	Provider Provider
	Store    oauth.Store
	Name     string
	HTTP     *http.Client
	Now      func() time.Time
	// LockDir holds the lock file, normally the state directory.
	LockDir string

	mu  sync.Mutex
	rec *Record
}

// Token returns an access token valid for at least RefreshMargin, refreshing it first when needed.
func (s *Source) Token(ctx context.Context) (string, error) {
	return s.token(ctx, "")
}

// ForceRefresh is for after the API refused rejected (HTTP 401): it refreshes unless
// another caller already replaced that token.
func (s *Source) ForceRefresh(ctx context.Context, rejected string) (string, error) {
	return s.token(ctx, rejected)
}

func (s *Source) token(ctx context.Context, rejected string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rec == nil {
		if err := s.reload(); err != nil {
			return "", err
		}
	}
	if s.usable(rejected) {
		return s.rec.AccessToken, nil
	}
	unlock, err := lockFile(ctx, filepath.Join(s.LockDir, s.Name+lockSuffix))
	if err != nil {
		return "", err
	}
	defer unlock()
	// Another process may have refreshed while this one waited for the lock.
	if err := s.reload(); err != nil {
		return "", err
	}
	if s.usable(rejected) {
		return s.rec.AccessToken, nil
	}
	return s.refresh(ctx)
}

func (s *Source) reload() error {
	rec, _, err := loadRecord(s.Store, s.Name)
	if err != nil {
		return err
	}
	s.rec = &rec
	return nil
}

// usable reports whether the held access token can be returned; an unknown expiry
// counts as valid until the API refuses the token.
func (s *Source) usable(rejected string) bool {
	r := s.rec
	if r.AccessToken == "" || r.AccessToken == rejected {
		return false
	}
	return r.Expiry.IsZero() || s.Now().Add(RefreshMargin).Before(r.Expiry)
}

func (s *Source) refresh(ctx context.Context) (string, error) {
	r := *s.rec
	if r.RefreshToken == "" {
		return "", fmt.Errorf("provider %s: %w %s", s.Name, ErrNotSignedIn, s.Name)
	}
	now := s.Now()
	tok, err := oauth.Refresh(ctx, s.HTTP, s.Provider.TokenURL, r.ClientID, r.RefreshToken, s.Provider.tokenParams(), now)
	var te *oauth.TokenError
	if errors.As(err, &te) && slices.Contains(grantGone, te.Code) {
		out := r.signedOut()
		if serr := saveRecord(s.Store, s.Name, out); serr != nil {
			return "", serr
		}
		s.rec = &out
		return "", fmt.Errorf("provider %s: %w", s.Name, ErrSignInAgain)
	}
	if err != nil {
		return "", fmt.Errorf("provider %s: refresh the sign-in: %w", s.Name, err)
	}
	if tok.IDToken != "" {
		claims, err := checkIDToken(s.Provider, tok.IDToken, r.ClientID, "", now)
		if err != nil {
			return "", fmt.Errorf("provider %s: %w", s.Name, err)
		}
		r.Email = claims.Email
	}
	r.apply(tok)
	// Refresh tokens rotate: the new one must be stored before the access token is used.
	if err := saveRecord(s.Store, s.Name, r); err != nil {
		return "", err
	}
	s.rec = &r
	return r.AccessToken, nil
}
