package subscription

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/llm"
)

func newSources(f *fakeAuth, store *memStore) *Sources {
	return &Sources{Store: store, LockDir: f.lockDir, HTTP: f.srv.Client(), Now: func() time.Time { return testNow },
		Describe: func(typ string) (Provider, bool) {
			if _, ok := Lookup(typ); !ok {
				return Provider{}, false
			}
			return f.provider(), true
		}}
}

func token(t *testing.T, ep llm.Endpoint) string {
	t.Helper()
	tok, err := ep.Auth.Token(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestSourcesUnknownType(t *testing.T) {
	f := newFakeAuth(t)
	for _, typ := range []string{config.ProviderOpenAI, config.ProviderClaudeCode, ""} {
		if _, ok := newSources(f, newMemStore()).Endpoint("plan", typ); ok {
			t.Fatalf("type %q has an endpoint", typ)
		}
	}
	if _, ok := (&Sources{}).Endpoint("plan", config.ProviderOpenAI); ok {
		t.Fatal("the default lookup knows openai")
	}
}

func TestSourcesOneSourcePerName(t *testing.T) {
	f := newFakeAuth(t)
	c := newSources(f, signedIn(t, testNow.Add(time.Hour)))
	const callers = 8
	eps := make([]llm.Endpoint, callers)
	var wg sync.WaitGroup
	for i := range callers {
		wg.Go(func() { eps[i], _ = c.Endpoint("plan", config.ProviderChatGPT) })
	}
	wg.Wait()
	for i, ep := range eps {
		if ep.Auth == nil || ep.Auth != eps[0].Auth || ep.Protocol != llm.ProtocolResponses || ep.BaseURL != chatGPTAPIBaseURL || ep.APIKey != "" {
			t.Fatalf("caller %d: %+v", i, ep)
		}
	}
	if other, _ := c.Endpoint("work", config.ProviderChatGPT); other.Auth == eps[0].Auth {
		t.Fatal("two provider names share a source")
	}
}

func TestSourcesForgetRereadsTheStore(t *testing.T) {
	f := newFakeAuth(t)
	store := signedIn(t, testNow.Add(time.Hour))
	c := newSources(f, store)
	ep, _ := c.Endpoint("plan", config.ProviderChatGPT)
	if got := token(t, ep); got != fakeAccess+"-old" {
		t.Fatalf("token %q", got)
	}
	rec := store.record(t, "plan")
	rec.AccessToken = fakeAccess + "-new"
	if err := saveRecord(store, "plan", rec); err != nil {
		t.Fatal(err)
	}
	ep, _ = c.Endpoint("plan", config.ProviderChatGPT)
	if got := token(t, ep); got != fakeAccess+"-old" {
		t.Fatalf("cached source reread the store: %q", got)
	}
	c.Forget("plan")
	ep, _ = c.Endpoint("plan", config.ProviderChatGPT)
	if got := token(t, ep); got != fakeAccess+"-new" {
		t.Fatalf("token after Forget %q", got)
	}
	if f.refreshCount() != 0 {
		t.Fatalf("%d refreshes", f.refreshCount())
	}
}
