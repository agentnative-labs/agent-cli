package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/oauth"
	"github.com/agentnative-labs/agent-cli/internal/subscription"
)

const (
	modelsTimeout = 30 * time.Second
	modelsPath    = "/models"
	// modelsMaxBytes is above oauth.MaxResponseBytes because a gateway such as OpenRouter lists hundreds of models with long descriptions.
	modelsMaxBytes = 8 << 20

	headerAccept        = "Accept"
	headerAuthorization = "Authorization"
	bearerPrefix        = "Bearer "
	mimeJSON            = "application/json"
	errModelsJSON       = "models response is not the expected JSON"
)

// liveModel is one model a provider offers; window is in tokens and 0 when unknown.
type liveModel struct {
	id     string
	name   string
	window int
}

// listing is the result for one provider: models or err, or note for a type without a list.
type listing struct {
	name   string
	typ    string
	models []liveModel
	note   string
	err    error
}

func (l listing) listed() bool { return l.err == nil }

// fetch asks one provider; a failure stays in the listing so the others still print.
func (s signin) fetch(ctx context.Context, cfg *config.Config, name, stateDir string, stateErr error) listing {
	p := cfg.Providers[name]
	l := listing{name: name, typ: p.Type}
	if p.Type == config.ProviderClaudeCode {
		l.note = claudeModelsNote
		return l
	}
	if desc, ok := s.describe(p.Type); ok {
		if stateErr != nil {
			l.err = stateErr
			return l
		}
		l.models, l.err = s.signinModels(ctx, desc, name, stateDir)
	} else {
		l.models, l.err = s.apiModels(ctx, p)
	}
	slices.SortFunc(l.models, func(a, b liveModel) int { return strings.Compare(a.id, b.id) })
	return l
}

func (s signin) signinModels(ctx context.Context, desc subscription.Provider, name, stateDir string) ([]liveModel, error) {
	src := &subscription.Source{Provider: desc, Store: s.store(stateDir), Name: name, HTTP: s.http, Now: s.now, LockDir: stateDir}
	token, err := src.Token(ctx)
	if err != nil {
		return nil, err
	}
	models, err := subscription.Models(ctx, desc, s.http, token)
	if err != nil {
		return nil, err
	}
	out := make([]liveModel, 0, len(models))
	for _, m := range models {
		out = append(out, liveModel{id: m.Slug, name: m.DisplayName, window: m.ContextWindow})
	}
	return out, nil
}

// apiModels sends the key and headers a chat request would send, to the models endpoint beside it.
func (s signin) apiModels(ctx context.Context, p config.Provider) ([]liveModel, error) {
	key, err := p.APIKey()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, modelsTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(p.BaseURL, "/")+modelsPath, nil)
	if err != nil {
		return nil, llm.ErrInvalidBaseURL
	}
	req.Header.Set(headerAccept, mimeJSON)
	if key != "" {
		req.Header.Set(headerAuthorization, bearerPrefix+key)
	}
	for k, v := range p.ExpandedHeaders() {
		req.Header.Set(k, v)
	}
	// A copy, so the shared client of the sign-in flows keeps its own redirect policy.
	client := *s.http
	client.CheckRedirect = llm.RefuseCrossHostRedirect
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("models request failed: %w", llm.WithoutURL(err))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("models request answered HTTP %d", resp.StatusCode)
	}
	body, err := oauth.ReadLimited(resp.Body, modelsMaxBytes)
	if errors.Is(err, oauth.ErrResponseTooLarge) {
		return nil, errors.New("models response is too large")
	}
	if err != nil {
		return nil, errors.New("reading the models response failed")
	}
	return decodeAPIModels(body)
}

// decodeAPIModels reads the OpenAI list shape; OpenRouter adds name and context_length, others only id.
func decodeAPIModels(body []byte) ([]liveModel, error) {
	var r struct {
		Data []struct {
			ID            string `json:"id"`
			Name          string `json:"name"`
			ContextLength int    `json:"context_length"`
			ContextWindow int    `json:"context_window"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &r); err != nil || r.Data == nil {
		return nil, errors.New(errModelsJSON)
	}
	out := make([]liveModel, 0, len(r.Data))
	for _, m := range r.Data {
		if m.ID == "" {
			continue
		}
		window := m.ContextLength
		if window == 0 {
			window = m.ContextWindow
		}
		out = append(out, liveModel{id: m.ID, name: m.Name, window: window})
	}
	return out, nil
}
