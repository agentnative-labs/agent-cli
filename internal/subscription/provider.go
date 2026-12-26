// Package subscription signs in to subscription services (plan usage instead of an API
// key) with internal/oauth: one Provider description per service and the flows that use it.
package subscription

import (
	"context"
	"fmt"
	"net/http"

	"github.com/agentnative-labs/agent-cli/internal/oauth"
)

const (
	headerAuthorization = "Authorization"
	bearerPrefix        = "Bearer "
)

// Provider describes everything that differs between subscription services.
type Provider struct {
	// Type is the config provider type that selects this description.
	Type string
	// Title is the service's name in user facing text.
	Title string

	AuthorizeURL string
	TokenURL     string
	RevokeURL    string
	// Issuer is the expected iss claim of ID tokens.
	Issuer string
	Scopes []string
	// RequiredScope must be granted, or the sign-in is useless for plan usage.
	RequiredScope string
	// ResourceParam and Resource name the API the tokens are for, sent on every token request.
	ResourceParam string
	Resource      string
	CallbackPath  string

	// The client id: the first sign-in sends DynamicClientID and FirstSignInParams; the
	// callback then carries the issued id in IssuedClientParam, which must start with
	// IssuedClientPrefix. Later sign-ins send the stored id. HostIDParam carries
	// HostIDPrefix plus a random id made once per sign-in name.
	DynamicClientID    string
	FirstSignInParams  map[string]string
	IssuedClientParam  string
	IssuedClientPrefix string
	HostIDParam        string
	HostIDPrefix       string

	ModelsURL string
	// DecodeModels turns a models response into the models offered to the user.
	DecodeModels func(body []byte) ([]Model, error)
	APIBaseURL   string

	// SignInText is printed above the authorization URL; PlanNote and ManageURL after a sign-in.
	SignInText string
	PlanNote   string
	ManageURL  string
}

// Model is one model the subscription offers.
type Model struct {
	Slug        string
	DisplayName string
	// ContextWindow is in tokens; 0 when the service does not say.
	ContextWindow int
}

// Lookup returns the description for a config provider type.
func Lookup(providerType string) (Provider, bool) {
	for _, p := range []Provider{ChatGPT} {
		if p.Type == providerType {
			return p, true
		}
	}
	return Provider{}, false
}

// Models lists the models the signed-in account may use.
func Models(ctx context.Context, p Provider, hc *http.Client, accessToken string) ([]Model, error) {
	ctx, cancel := context.WithTimeout(ctx, oauth.RequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.ModelsURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set(headerAuthorization, bearerPrefix+accessToken)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := oauth.ReadLimited(resp.Body, oauth.MaxResponseBytes)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("models request answered HTTP %d", resp.StatusCode)
	}
	return p.DecodeModels(body)
}
