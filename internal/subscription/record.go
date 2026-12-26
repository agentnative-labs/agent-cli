package subscription

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/oauth"
)

var (
	// ErrNotSignedIn means no usable sign-in is stored for the provider.
	ErrNotSignedIn = errors.New("not signed in")
	// ErrSignInAgain means the server ended the sign-in (revoked, expired or reused refresh token).
	ErrSignInAgain = errors.New("the sign-in has ended")
)

// signInError names the provider and adds the advice every sign-in failure shares.
func signInError(name string, err error) error {
	return fmt.Errorf("provider %s: %w; %s", name, err, llm.SignInHint(name))
}

// Record is what is stored per provider name; the store sees it as one opaque blob.
type Record struct {
	// ClientID is the client id issued at the first sign-in; HostID identifies this installation to the service.
	ClientID     string    `json:"client_id,omitempty"`
	HostID       string    `json:"host_id,omitempty"`
	Subject      string    `json:"subject,omitempty"`
	Email        string    `json:"email,omitempty"`
	IDToken      string    `json:"id_token,omitempty"`
	AccessToken  string    `json:"access_token,omitempty"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	Expiry       time.Time `json:"expiry,omitzero"`
	Scopes       []string  `json:"scopes,omitempty"`
}

// signedOut keeps what identifies the client and the account and drops what grants access.
func (r Record) signedOut() Record {
	r.AccessToken, r.RefreshToken, r.Expiry = "", "", time.Time{}
	return r
}

// Account is the non-secret part of a stored sign-in.
type Account struct {
	SignedIn bool
	Email    string
	// Expiry is when the current access token expires; it is refreshed on use.
	Expiry time.Time
}

// AccountOf reads the non-secret part of the record stored under name.
func AccountOf(store oauth.Store, name string) (Account, error) {
	rec, _, err := loadRecord(store, name)
	if err != nil {
		return Account{}, err
	}
	return rec.account(), nil
}

func (r Record) account() Account {
	return Account{SignedIn: r.RefreshToken != "", Email: r.Email, Expiry: r.Expiry}
}

func loadRecord(store oauth.Store, name string) (Record, bool, error) {
	data, found, err := store.Load(name)
	if err != nil || !found {
		return Record{}, found, err
	}
	var rec Record
	if err := json.Unmarshal(data, &rec); err != nil {
		return Record{}, false, fmt.Errorf("stored sign-in for %s is damaged; run agent-cli login %s", name, name)
	}
	return rec, true, nil
}

func saveRecord(store oauth.Store, name string, rec Record) error {
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return store.Save(name, data)
}
