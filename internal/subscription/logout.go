package subscription

import (
	"context"

	"github.com/semiherdogan/agent-cli/internal/oauth"
)

// LogoutResult reports what Logout did.
type LogoutResult struct {
	// WasSignedIn is false when there was nothing to sign out of.
	WasSignedIn bool
	// RevokeErr is a failed revocation; the local sign-in is removed anyway.
	RevokeErr error
}

// Logout revokes the refresh token and rewrites the record without access and refresh
// tokens, keeping the client id, host id and ID token for the next sign-in.
func Logout(ctx context.Context, p Provider, store oauth.Store, name string, env Env) (LogoutResult, error) {
	rec, found, err := loadRecord(store, name)
	if err != nil || !found || rec.RefreshToken == "" {
		return LogoutResult{}, err
	}
	res := LogoutResult{WasSignedIn: true}
	res.RevokeErr = oauth.Revoke(ctx, env.HTTP, p.RevokeURL, rec.ClientID, rec.RefreshToken)
	return res, saveRecord(store, name, rec.signedOut())
}
