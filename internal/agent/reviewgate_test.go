package agent

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/claudecodetest"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/snapshot"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const gateMark = "Unreviewed changes in"

// newGateHarness is the review harness as the chat runs it.
func newGateHarness(t *testing.T, review bool) *harness {
	t.Helper()
	h, _ := newReviewHarness(t, review, map[string]string{"a.txt": "1\n"})
	h.params.Interactive = true
	return h
}

func writeReply(id, path string) llmtest.Handler {
	return llmtest.ToolReply(writeCall(id, path, id+"\n"))
}

func reviewerCall(id string) llmtest.Handler {
	return llmtest.ToolReply(agentCall(id, "reviewer", "review it", ""))
}

// nudges are the gate's deliveries to the primary.
func nudges(h *harness) []Event {
	var out []Event
	for _, ev := range h.eventsCopy() {
		if ev.Kind == EventUserMessage && ev.Source == InboxFromReviewGate {
			out = append(out, ev)
		}
	}
	return out
}

func gateWarnings(h *harness) []string {
	var out []string
	for _, w := range warningsOf(h) {
		if strings.HasPrefix(w, gateMark) {
			out = append(out, w)
		}
	}
	return out
}

func runGate(t *testing.T, h *harness, want string) {
	t.Helper()
	if text, err := h.run(context.Background()); err != nil || text != want {
		t.Fatalf("%q %v", text, err)
	}
}

func TestGateNudgesUntilReviewed(t *testing.T) {
	h := newGateHarness(t, true)
	h.srv.Route(llmtest.ByModel(reviewerModel), changesCall("r1", ""), llmtest.TextReply("fine"))
	h.srv.Enqueue(writeReply("w1", "a.txt"), llmtest.TextReply("done"), reviewerCall("p1"), llmtest.TextReply("reviewed"))
	runGate(t, h, "reviewed")

	n := nudges(h)
	if len(n) != 1 || !strings.Contains(n[0].Text, gateMark+" 1 files: a.txt.") || !strings.Contains(n[0].Text, "(reviewer)") {
		t.Fatalf("nudges %+v", n)
	}
	if w := warningsOf(h); len(w) != 0 {
		t.Fatalf("warnings %q", w)
	}
	reqs := requestsFor(h, "model-x")
	if len(reqs) != 4 || lastUserText(reqs[2]) != n[0].Text {
		t.Fatalf("the nudge did not reach the model as a user message: %d requests", len(reqs))
	}
	// The nudge is synthetic: gone from the conversation that is stored and replayed.
	for _, m := range h.params.Conversation.Messages {
		if strings.Contains(m.Content, gateMark) {
			t.Fatalf("nudge kept in the conversation: %+v", m)
		}
	}
	assertHistory(t, h.params.Conversation.Messages)
}

func lastUserText(req llmtest.Request) string {
	m := req.Messages[len(req.Messages)-1]
	if m.Role != llm.RoleUser {
		return ""
	}
	return m.Content
}

func TestGateQuietWithoutChangesThisTurn(t *testing.T) {
	h := newGateHarness(t, true)
	// The second turn starts with the first one's unreviewed change and the user's own edit.
	h.srv.Enqueue(writeReply("w1", "a.txt"), llmtest.TextReply("done"), llmtest.TextReply("still done"))
	runGate(t, h, "still done")
	before, warned := len(nudges(h)), len(warningsOf(h))
	writeFiles(t, h.dir, map[string]string{"b.txt": "mine\n"})
	h.srv.Enqueue(llmtest.TextReply("hi"))
	runGate(t, h, "hi")
	if before != 1 || len(nudges(h)) != before || len(warningsOf(h)) != warned {
		t.Fatalf("gate fired: %+v %q", nudges(h), warningsOf(h))
	}
	h.srv.Enqueue(writeReply("w2", "c.txt"), llmtest.TextReply("done"), llmtest.TextReply("still done"))
	runGate(t, h, "still done")
	if n := nudges(h); len(n) != before+1 || !strings.Contains(n[before].Text, gateMark+" 1 files: c.txt.") {
		t.Fatalf("nudges %+v", n)
	}
}

func TestGateSilentAfterReviewerRan(t *testing.T) {
	h := newGateHarness(t, true)
	h.srv.Route(llmtest.ByModel(reviewerModel), changesCall("r1", ""), llmtest.TextReply("fine"))
	// The correction after the review leaves unreviewed changes; the primary decides to stop.
	h.srv.Enqueue(writeReply("w1", "a.txt"), llmtest.TextReply("d1"),
		reviewerCall("p1"), writeReply("w2", "a.txt"), llmtest.TextReply("final"))
	runGate(t, h, "final")
	if len(nudges(h)) != 1 || len(warningsOf(h)) != 0 {
		t.Fatalf("nudges %d, warnings %q", len(nudges(h)), warningsOf(h))
	}
}

func TestGateReviewCap(t *testing.T) {
	const limit = 2
	h := newGateHarness(t, true)
	h.params.Config.Limits.MaxReviews = limit
	h.srv.Route(llmtest.ByModel(reviewerModel), llmtest.TextReply("fine"), llmtest.TextReply("fine"), llmtest.TextReply("fine"))
	calls := []llm.ToolCall{
		agentCall("p1", "reviewer", "review it", ""),
		agentCall("p2", "reviewer", "review it", ""),
		agentCall("p3", "reviewer", "review it", ""),
	}
	h.srv.Enqueue(llmtest.ToolReply(calls...), llmtest.TextReply("done"))
	runGate(t, h, "done")
	if n := len(requestsFor(h, reviewerModel)); n != limit {
		t.Fatalf("%d reviewer runs, want %d", n, limit)
	}
	refused := 0
	for _, m := range requestsFor(h, "model-x")[1].Messages {
		if m.Role == llm.RoleTool && strings.Contains(m.Content, "review limit reached (2 per user message, limits.max_reviews)") {
			refused++
		}
	}
	if refused != 1 {
		t.Fatalf("%d refused calls, want 1", refused)
	}
}

func TestGateIgnoredNudgeWarnsOnce(t *testing.T) {
	h := newGateHarness(t, true)
	h.srv.Enqueue(writeReply("w1", "a.txt"), llmtest.TextReply("done"), llmtest.TextReply("still done"))
	runGate(t, h, "still done")
	w := gateWarnings(h)
	if len(nudges(h)) != 1 || !slices.Equal(w, []string{gateMark + " 1 files: a.txt (review was not run). Review them manually."}) {
		t.Fatalf("nudges %d, warnings %q", len(nudges(h)), w)
	}
}

// A reviewer run that failed or never read the changes is no review: the gate still nudges
// once, then warns.
func TestGateReviewerWithoutReviewDoesNotSilence(t *testing.T) {
	cases := []struct {
		name     string
		reviewer []llmtest.Handler
	}{
		{"failed run", []llmtest.Handler{llmtest.Status(http.StatusBadRequest, nil, `{"error":"bad"}`)}},
		{"no changes call", []llmtest.Handler{llmtest.TextReply("looks fine")}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newGateHarness(t, true)
			h.srv.Route(llmtest.ByModel(reviewerModel), c.reviewer...)
			h.srv.Enqueue(writeReply("w1", "a.txt"), reviewerCall("p1"), llmtest.TextReply("done"), llmtest.TextReply("still done"))
			runGate(t, h, "still done")
			w := gateWarnings(h)
			if len(nudges(h)) != 1 || len(w) != 1 || !strings.Contains(w[0], "a.txt (review was not run)") {
				t.Fatalf("nudges %d, warnings %q", len(nudges(h)), w)
			}
		})
	}
}

func TestGateInactive(t *testing.T) {
	cases := []struct {
		name        string
		interactive bool
		review      bool
	}{
		{"headless run", false, true},
		{"no review agent callable", true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newGateHarness(t, tc.review)
			h.params.Interactive = tc.interactive
			h.srv.Enqueue(writeReply("w1", "a.txt"), llmtest.TextReply("done"))
			runGate(t, h, "done")
			if len(nudges(h)) != 0 || len(gateWarnings(h)) != 0 {
				t.Fatalf("gate active: %+v %q", nudges(h), gateWarnings(h))
			}
		})
	}
}

func TestGateSkipsSubagents(t *testing.T) {
	h := newGateHarness(t, true)
	h.params.Catalog.Agents["helper"] = Definition{Name: "helper", Description: "helps", Prompt: "help", Model: "fake/model-h", Tools: []string{tool.WriteName}}
	h.params.Definition.Callable = append(h.params.Definition.Callable, "helper")
	h.srv.Route(llmtest.ByModel("model-h"), writeReply("hw", "b.txt"), llmtest.TextReply("helped"))
	h.srv.Enqueue(llmtest.ToolReply(agentCall("p1", "helper", "write b", "")), llmtest.TextReply("done"), llmtest.TextReply("done again"))
	runGate(t, h, "done again")
	n := nudges(h)
	if len(requestsFor(h, "model-h")) != 2 || len(n) != 1 || n[0].ParentRunID != "" || !strings.Contains(n[0].Text, "b.txt") {
		t.Fatalf("nudges %+v", n)
	}
	if w := gateWarnings(h); len(w) != 1 {
		t.Fatalf("warnings %q", w)
	}
}

func TestGateBridgedNudgeThroughInbox(t *testing.T) {
	reviewer := Definition{Name: "reviewer", Description: "reviews", Prompt: "review", Model: "fake/" + reviewerModel, Tools: []string{tool.ChangesName}, Review: true}
	h := newBridgedParent(t, reviewer)
	c := &tool.Changes{Store: &snapshot.Store{StateDir: t.TempDir()}, Root: h.dir}
	h.params.Definition.Tools = []string{tool.WriteName, probeName}
	h.params.Tools = tool.NewRegistry(tool.Write{Cwd: h.dir}, h.probe, c)
	prompt := script(
		claudecodetest.Turn{Calls: []claudecodetest.Call{ccCall(tool.WriteName, map[string]string{"path": "a.txt", "content": "x\n"})}},
		claudecodetest.Turn{Text: "done"},
	)
	if _, err := chat(t, h, prompt); err != nil {
		t.Fatal(err)
	}
	n := nudges(h)
	if len(n) != 1 || !strings.Contains(n[0].Text, "a.txt") {
		t.Fatalf("nudges %+v", n)
	}
	if rec := takeRecords(t, h); len(rec) != 1 || !slices.Equal(rec[0].Lines, []string{n[0].Text}) {
		t.Fatalf("records %+v", rec)
	}
	if w := gateWarnings(h); len(w) != 1 || !strings.Contains(w[0], "(review was not run)") {
		t.Fatalf("warnings %q", w)
	}
	if got := transcript(h); slices.Contains(got, string(llm.RoleUser)+":"+n[0].Text) {
		t.Fatalf("nudge recorded as the user's text: %q", got)
	}
}
