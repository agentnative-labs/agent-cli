package agent

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/oauth"
	"github.com/agentnative-labs/agent-cli/internal/subscription"
)

const (
	planToken  = "at-PLAN-SECRET-71d3"
	planConfig = "default_model: plan/gpt-main\nproviders:\n  plan:\n    type: chatgpt\n  fake:\n    base_url: %s\n    api_key_env: AGENT_TEST_KEY\nlimits:\n  max_steps: 10\n"
	testKey    = "sk-agent-test-key"
)

// staticAuth hands out one token and never refreshes.
type staticAuth struct{ token string }

func (a staticAuth) Token(context.Context) (string, error) { return a.token, nil }
func (a staticAuth) ForceRefresh(context.Context, string) (string, error) {
	return a.token, nil
}

// fakeSubscriptions serves every chatgpt provider from the fake server and records the lookups.
type fakeSubscriptions struct {
	url string
	mu  sync.Mutex
	// asked holds "name type" per call.
	asked []string
}

func (f *fakeSubscriptions) Endpoint(name, typ string) (llm.Endpoint, bool) {
	f.mu.Lock()
	f.asked = append(f.asked, name+" "+typ)
	f.mu.Unlock()
	if typ != config.ProviderChatGPT {
		return llm.Endpoint{}, false
	}
	return llm.Endpoint{BaseURL: f.url, Protocol: llm.ProtocolResponses, Auth: staticAuth{planToken}}, true
}

func newPlanHarness(t *testing.T, script ...llmtest.Handler) *harness {
	t.Helper()
	h := newHarness(t, 10, script...)
	h.params.Config = parseConfig(t, fmt.Sprintf(planConfig, h.srv.URL))
	h.params.Subscriptions = &fakeSubscriptions{url: h.srv.URL}
	t.Setenv("AGENT_TEST_KEY", testKey)
	return h
}

func respToolReply(c llm.ToolCall) llmtest.Handler {
	return llmtest.RespStream(llmtest.RespItemDone(llmtest.RespCallItem("fc_"+c.ID, c)), llmtest.RespCompleted(1, 1))
}

func TestPlanProviderRunsWithSubagent(t *testing.T) {
	h := newPlanHarness(t)
	parent := Definition{Name: parentName, Prompt: "test prompt", Tools: []string{probeName}, Callable: []string{"helper"}}
	helper := Definition{Name: "helper", Description: "helps", Prompt: "helper prompt", Model: "plan/gpt-sub", Tools: []string{probeName}}
	h.params.Catalog = &Catalog{Agents: map[string]Definition{parentName: parent, "helper": helper}}
	h.params.Definition = parent
	h.srv.Route(llmtest.ByModel("gpt-sub"), respToolReply(probeCall("s1", "sub", 0)), llmtest.RespTextReply("sub done"))
	thinking := llmtest.RespItemDone(llmtest.RespReasoningItem("rs_1", "enc-parent"))
	call := llmtest.RespItemDone(llmtest.RespCallItem("fc_c1", agentCall("c1", "helper", "task", "")))
	h.srv.Enqueue(llmtest.RespStream(thinking, call, llmtest.RespCompleted(1, 1)), llmtest.RespTextReply("all done"))
	text, err := h.run(context.Background())
	if err != nil || text != "all done" {
		t.Fatalf("text %q err %v", text, err)
	}
	reqs := h.srv.Requests()
	if len(reqs) != 4 {
		t.Fatalf("%d requests", len(reqs))
	}
	for i, r := range reqs {
		if r.Path != "/responses" || r.Header.Get("Authorization") != "Bearer "+planToken {
			t.Fatalf("request %d: path %q auth %q", i, r.Path, r.Header.Get("Authorization"))
		}
	}
	sub := requestsFor(h, "gpt-sub")
	if len(sub) != 2 || !strings.Contains(string(sub[1].Keys["input"]), "probe sub") {
		t.Fatalf("subagent requests %v", sub)
	}
	main := requestsFor(h, "gpt-main")
	if len(main) != 2 || !strings.Contains(string(main[1].Keys["input"]), "sub done") || !strings.Contains(string(main[1].Keys["input"]), "enc-parent") {
		t.Fatalf("parent requests %v", main)
	}
	for _, ev := range h.eventsCopy() {
		if strings.Contains(ev.Error+ev.Text+ev.Prompt, planToken) {
			t.Fatalf("token in event %+v", ev)
		}
	}
	for _, m := range h.params.Conversation.Messages {
		if m.Reasoning != nil {
			t.Fatal("reasoning kept after the turn")
		}
	}
}

func TestPlanProviderWithoutSubscriptions(t *testing.T) {
	h := newPlanHarness(t)
	h.params.Subscriptions = nil
	_, err := h.run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "provider plan (type chatgpt)") || !strings.Contains(err.Error(), "not available in this run") {
		t.Fatalf("err %v", err)
	}
	if n := len(h.srv.Requests()); n != 0 {
		t.Fatalf("%d requests", n)
	}
}

func TestPlanProviderNotSignedIn(t *testing.T) {
	h := newPlanHarness(t)
	h.params.Subscriptions = &subscription.Sources{Store: oauth.FileStore{Dir: t.TempDir()}, LockDir: t.TempDir(), HTTP: &http.Client{}, Now: time.Now}
	_, err := h.run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "provider plan: not signed in; sign in with /login plan in chat or agent-cli login plan") {
		t.Fatalf("err %v", err)
	}
	if n := len(h.srv.Requests()); n != 0 {
		t.Fatalf("%d requests", n)
	}
}

func TestPlanProviderRefusedTwice(t *testing.T) {
	refused := llmtest.Status(http.StatusUnauthorized, nil, `{"error":{"message":"bad token"}}`)
	h := newPlanHarness(t, refused, refused)
	_, err := h.run(context.Background())
	want := "provider plan: the sign-in was refused (HTTP 401); sign in with /login plan in chat or agent-cli login plan"
	if err == nil || err.Error() != want {
		t.Fatalf("err %v", err)
	}
	last := h.eventsCopy()[len(h.eventsCopy())-1]
	if last.Kind != EventRunFinished || last.Error != want {
		t.Fatalf("last event %+v", last)
	}
}

func TestKeyProviderIgnoresSubscriptions(t *testing.T) {
	h := newPlanHarness(t, llmtest.TextReply("ok"))
	h.params.Model = "fake/model-k"
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	r := h.srv.Requests()[0]
	if r.Path != "/chat/completions" || r.Header.Get("Authorization") != "Bearer "+testKey {
		t.Fatalf("path %q auth %q", r.Path, r.Header.Get("Authorization"))
	}
	subs := h.params.Subscriptions.(*fakeSubscriptions)
	if len(subs.asked) != 1 || subs.asked[0] != "fake "+config.ProviderOpenAI {
		t.Fatalf("asked %q", subs.asked)
	}
}
