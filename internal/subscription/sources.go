package subscription

import (
	"net/http"
	"sync"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/oauth"
)

// Sources is the per-process cache of token sources, one per provider name, so every
// run, subagent and chat turn shares one in-memory token and refreshes it once. It is
// not a provider registry (D73): which config types sign in is still answered by the
// description lookup alone, and a source is made on first use, so a provider added by a
// live config reload works without anything being registered.
type Sources struct {
	Store oauth.Store
	// LockDir holds the record lock files, normally the state directory.
	LockDir string
	HTTP    *http.Client
	Now     func() time.Time
	// Describe finds the description of a config type; nil means Lookup. Tests point it at fake servers.
	Describe func(providerType string) (Provider, bool)

	mu      sync.Mutex
	sources map[string]*Source
}

// Endpoint returns the Responses endpoint of a provider that signs in; ok is false for a
// type without a description, which then takes the API key path.
func (c *Sources) Endpoint(providerName, providerType string) (llm.Endpoint, bool) {
	describe := c.Describe
	if describe == nil {
		describe = Lookup
	}
	p, ok := describe(providerType)
	if !ok {
		return llm.Endpoint{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	src := c.sources[providerName]
	// A reload may have given the name another type; its source would hold the wrong description.
	if src == nil || src.Provider.Type != p.Type {
		src = &Source{Provider: p, Store: c.Store, Name: providerName, HTTP: c.HTTP, Now: c.Now, LockDir: c.LockDir}
		if c.sources == nil {
			c.sources = map[string]*Source{}
		}
		c.sources[providerName] = src
	}
	return llm.Endpoint{BaseURL: p.APIBaseURL, Protocol: llm.ProtocolResponses, Auth: src}, true
}

// Forget drops the cached source of providerName, so the next request reads the store
// again; called after a sign-in or sign-out in this process.
func (c *Sources) Forget(providerName string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.sources, providerName)
}
