package subscription

import (
	"context"

	"github.com/agentnative-labs/agent-cli/internal/oauth"
)

// LogoutResult reports what Logout did.
type LogoutResult struct {
	// WasSignedIn is false when there was nothing to sign out of.
	WasSignedIn bool
	// RevokeErr is a failed revocation; the local sign-in is removed anyway.
	RevokeErr error
}

// Logout revokes the refresh token and rewrites the record without access and refresh
// tokens, keeping the client id, host id and ID token for the next sign-in. It holds the
// record lock throughout, so a refresh running elsewhere finishes first and its rotated
// token is the one revoked, and no refresh can save tokens over the signed-out record.
func Logout(ctx context.Context, p Provider, store oauth.Store, name string, env Env) (LogoutResult, error) {
	unlock, err := lockRecord(ctx, env.LockDir, name)
	if err != nil {
		return LogoutResult{}, err
	}
	defer unlock()
	rec, found, err := loadRecord(store, name)
	if err != nil || !found || rec.RefreshToken == "" {
		return LogoutResult{}, err
	}
	res := LogoutResult{WasSignedIn: true}
	res.RevokeErr = oauth.Revoke(ctx, env.HTTP, p.RevokeURL, rec.ClientID, rec.RefreshToken)
	return res, saveRecord(store, name, rec.signedOut())
}
