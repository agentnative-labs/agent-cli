package agent

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

// steer pushes a message and asks for it to be delivered now.
func steer(t *testing.T, b *Inbox, text string) {
	t.Helper()
	if !b.Push(item(text)) || !b.RequestInterrupt() {
		t.Error("push or interrupt rejected while the turn runs")
	}
}

func writeCall(id, path, content string) llm.ToolCall {
	return llmtest.Call(id, tool.WriteName, fmt.Sprintf(`{"path":%q,"content":%q}`, path, content))
}

func TestInterruptDuringSlowTool(t *testing.T) {
	h := newHarness(t, 10,
		llmtest.ToolReply(writeCall("c1", "out.txt", "data"), probeCall("c2", "slow", 10_000), probeCall("c3", "never", 0)),
		llmtest.TextReply("done"))
	inbox := withInbox(h)
	h.probe.onStart = func(string) { steer(t, inbox, "change of plan") }
	ctx := context.Background()
	if text, err := h.run(ctx); err != nil || text != "done" {
		t.Fatalf("%q %v", text, err)
	}
	if h.probe.started[0] != "slow" || len(h.probe.started) != 1 {
		t.Fatalf("probes started %v", h.probe.started)
	}
	req := h.srv.Requests()[1]
	assertHistory(t, req.Messages)
	tools := toolMessages(t, req)
	if len(tools) != 3 || strings.Contains(tools[0].Content, interruptedResult) || strings.HasPrefix(tools[0].Content, errorPrefix) {
		t.Fatalf("the completed write lost its result: %+v", tools)
	}
	if want := errorPrefix + "cancelled\n" + interruptedResult; tools[1].Content != want {
		t.Fatalf("cut short call %q, want %q", tools[1].Content, want)
	}
	if want := errorPrefix + interruptedResult; tools[2].Content != want {
		t.Fatalf("never started call %q, want %q", tools[2].Content, want)
	}
	if last := req.Messages[len(req.Messages)-1]; last.Role != llm.RoleUser || last.Content != "change of plan" {
		t.Fatalf("last message %+v", last)
	}
}

func TestInterruptStopsParallelSubagents(t *testing.T) {
	h := newSubHarness(t, []string{"alpha", "beta"}, sub("alpha", "model-a"), sub("beta", "model-b"))
	inbox := withInbox(h)
	h.srv.Route(llmtest.ByModel("model-a"), llmtest.ToolReply(probeCall("a1", "a", 10_000)))
	h.srv.Route(llmtest.ByModel("model-b"), llmtest.ToolReply(probeCall("b1", "b", 10_000)))
	h.srv.Enqueue(llmtest.ToolReply(agentCall("c1", "alpha", "task A", ""), agentCall("c2", "beta", "task B", "")), llmtest.TextReply("primary done"))
	var mu sync.Mutex
	started := 0
	h.probe.onStart = func(string) {
		mu.Lock()
		defer mu.Unlock()
		if started++; started == 2 {
			steer(t, inbox, "stop them")
		}
	}
	if text, err := h.run(context.Background()); err != nil || text != "primary done" {
		t.Fatalf("%q %v", text, err)
	}
	if len(h.probe.finished) != 2 {
		t.Fatalf("subagent tools finished %v", h.probe.finished)
	}
	req := requestsFor(h, "model-x")
	last := req[len(req)-1]
	for _, m := range toolMessages(t, last) {
		if !strings.HasSuffix(m.Content, "\n"+interruptedResult) {
			t.Fatalf("subagent result does not say interrupted: %q", m.Content)
		}
	}
	if msg := last.Messages[len(last.Messages)-1]; msg.Content != "stop them" {
		t.Fatalf("last message %+v", msg)
	}
	runs := 0
	for _, ev := range h.eventsCopy() {
		if ev.Kind == EventRunFinished && ev.ParentRunID != "" && ev.IsError {
			runs++
		}
	}
	if runs != 2 {
		t.Fatalf("%d subagent runs ended with an error", runs)
	}
}

func TestInterruptDuringStreaming(t *testing.T) {
	h := newHarness(t, 1)
	inbox := withInbox(h)
	stall := func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(llmtest.Events(llmtest.Text("partial"))))
		w.(http.Flusher).Flush()
		steer(t, inbox, "actually do this")
		<-r.Context().Done()
	}
	h.srv.Enqueue(stall, llmtest.TextReply("final"))
	if text, err := h.run(context.Background()); err != nil || text != "final" {
		t.Fatalf("%q %v (the re-request must not count as a step)", text, err)
	}
	reqs := h.srv.Requests()
	msgs := reqs[1].Messages
	if len(reqs) != 2 || len(msgs) != 3 || msgs[1].Content != "do it" || msgs[2].Content != "actually do this" {
		t.Fatalf("re-request %+v", msgs)
	}
	for _, m := range h.params.Conversation.Messages {
		if strings.Contains(m.Content, "partial") {
			t.Fatal("the partial reply was kept")
		}
	}
	kinds := h.kinds()
	interrupted := slices.Index(kinds, EventInterrupted)
	if interrupted < 0 || eventIndex(h.eventsCopy(), interrupted, EventUserMessage) < 0 {
		t.Fatalf("events %v", kinds)
	}
}

// A request consumed by a take cannot cancel the tools of the next step.
func TestStaleInterruptDoesNotCancelLaterStep(t *testing.T) {
	h := newHarness(t, 10,
		llmtest.ToolReply(probeCall("c1", "first", 10_000)),
		llmtest.ToolReply(probeCall("c2", "second", 50)),
		llmtest.TextReply("done"))
	inbox := withInbox(h)
	h.probe.onStart = func(id string) {
		if id == "first" {
			steer(t, inbox, "now")
		}
	}
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	tools := toolMessages(t, h.srv.Requests()[2])
	if got := tools[len(tools)-1].Content; got != "probe second" {
		t.Fatalf("second step result %q", got)
	}
	if inbox.RequestInterrupt() {
		t.Fatal("interrupt accepted with nothing waiting")
	}
}
