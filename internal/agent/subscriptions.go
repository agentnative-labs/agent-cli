package agent

import (
	"errors"
	"fmt"

	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/llm"
)

const errNoSignIn = "provider %s (type %s) signs in instead of using an API key, and sign-in support is not available in this run"

// Subscriptions resolves providers that sign in instead of using an API key. It is
// declared here so the run loop needs only this method: internal/subscription's Sources
// satisfies it, and tests pass a fake without a credential store.
type Subscriptions interface {
	// Endpoint is false for a provider type without sign-in, which then uses its API key.
	Endpoint(providerName, providerType string) (llm.Endpoint, bool)
}

// endpoint resolves where requests for m go and how they authenticate.
func (r *run) endpoint(m config.Model) (llm.Endpoint, error) {
	if r.Subscriptions != nil {
		if ep, ok := r.Subscriptions.Endpoint(m.ProviderName, m.Provider.Type); ok {
			return ep, nil
		}
	}
	// Only key providers have a base_url; the Claude Code bridge needs none.
	if m.Provider.BaseURL == "" && m.Provider.Type != config.ProviderClaudeCode {
		return llm.Endpoint{}, fmt.Errorf(errNoSignIn, m.ProviderName, m.Provider.Type)
	}
	key, err := m.Provider.APIKey()
	if err != nil {
		return llm.Endpoint{}, fmt.Errorf("provider %s: %w", m.ProviderName, err)
	}
	return llm.Endpoint{BaseURL: m.Provider.BaseURL, APIKey: key, Headers: m.Provider.ExpandedHeaders()}, nil
}

// adviseSignIn names the provider in a refused sign-in, which the client reports without
// knowing it, and adds the advice the token source gives for a missing or ended sign-in.
func (r *run) adviseSignIn(err error) error {
	if !errors.Is(err, llm.ErrSignInRefused) {
		return err
	}
	m, rerr := r.Config.ResolveModel(r.modelRef())
	if rerr != nil {
		return err
	}
	return fmt.Errorf("provider %s: %w; %s", m.ProviderName, err, llm.SignInHint(m.ProviderName))
}

// dropTurnState removes what only its turn needs: images, and encrypted reasoning, which
// the Responses encoder replays for the current turn only.
func dropTurnState(msgs []llm.Message) []llm.Message {
	msgs = llm.WithoutImages(msgs)
	for i := range msgs {
		msgs[i].Reasoning = nil
	}
	return msgs
}
