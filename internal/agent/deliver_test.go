package agent

import (
	"context"
	"image/color"
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

// withInbox gives the harness's primary an inbox.
func withInbox(h *harness) *Inbox {
	h.params.Inbox = &Inbox{}
	return h.params.Inbox
}

// pushing answers with next after pushing texts, as if typed while the request was in flight.
func pushing(b *Inbox, next llmtest.Handler, texts ...string) llmtest.Handler {
	return func(w http.ResponseWriter, r *http.Request) {
		for _, text := range texts {
			b.Push(item(text))
		}
		next(w, r)
	}
}

// eventIndex is the position of the first event of kind after from, or -1.
func eventIndex(evs []Event, from int, kind EventKind) int {
	for i := max(from, 0); i < len(evs); i++ {
		if evs[i].Kind == kind {
			return i
		}
	}
	return -1
}

// userTexts are the contents of the request's non-synthetic user messages after the first prompt.
func userTexts(req llmtest.Request) []string {
	var out []string
	for _, m := range req.Messages[1:] {
		if m.Role == llm.RoleUser && m.Content != "" {
			out = append(out, m.Content)
		}
	}
	return out[1:]
}

func TestMessageDeliveredAfterToolAndImageMessages(t *testing.T) {
	h := newHarness(t, 10, llmtest.ToolReply(probeCall("c1", "p1", 0), readCall("c2", "a.png")), llmtest.TextReply("done"))
	writePNG(t, h.dir, "a.png", color.RGBA{R: 255, A: 255})
	inbox := withInbox(h)
	h.probe.onStart = func(string) { inbox.Push(item("steer")) }
	if text, err := h.run(context.Background()); err != nil || text != "done" {
		t.Fatalf("%q %v", text, err)
	}
	req := h.srv.Requests()[1]
	n := len(req.Messages)
	if roles := []string{req.Messages[n-4].Role, req.Messages[n-3].Role}; !slices.Equal(roles, []string{llm.RoleTool, llm.RoleTool}) {
		t.Fatalf("tool messages not before the image and the message: %v", roles)
	}
	if im := req.Messages[n-2]; im.Role != llm.RoleUser || len(im.Images) != 1 {
		t.Fatalf("image message %+v", im)
	}
	if last := req.Messages[n-1]; last.Role != llm.RoleUser || last.Content != "steer" || req.Parts[n-1] != nil {
		t.Fatalf("queued message %+v", last)
	}
	assertHistory(t, req.Messages)
	evs := h.eventsCopy()
	finished := eventIndex(evs, 0, EventToolFinished)
	delivered := eventIndex(evs, finished, EventUserMessage)
	if delivered < 0 || evs[delivered].Text != "steer" || evs[delivered].Source != InboxFromUser || eventIndex(evs, delivered, EventWaiting) < 0 {
		t.Fatalf("user_message event missing or out of order: %v", h.kinds())
	}
	assertNoImages(t, h.params.Conversation.Messages)
}

func TestMessageDuringFinalAnswerContinuesTheTurn(t *testing.T) {
	h := newHarness(t, 10)
	inbox := withInbox(h)
	h.srv.Enqueue(pushing(inbox, llmtest.TextReply("first answer"), "one more thing"), llmtest.TextReply("second answer"))
	if text, err := h.run(context.Background()); err != nil || text != "second answer" {
		t.Fatalf("%q %v", text, err)
	}
	reqs := h.srv.Requests()
	if len(reqs) != 2 {
		t.Fatalf("%d requests", len(reqs))
	}
	msgs := reqs[1].Messages
	if n := len(msgs); msgs[n-2].Content != "first answer" || msgs[n-1].Content != "one more thing" || msgs[n-1].Role != llm.RoleUser {
		t.Fatalf("history %+v", msgs)
	}
	assertHistory(t, h.params.Conversation.Messages)
}

func TestTwoMessagesDeliveredInOrder(t *testing.T) {
	h := newHarness(t, 10, llmtest.ToolReply(probeCall("c1", "p1", 0)), llmtest.TextReply("done"))
	inbox := withInbox(h)
	h.probe.onStart = func(string) { inbox.Push(item("first")); inbox.Push(item("second")) }
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := userTexts(h.srv.Requests()[1]); !slices.Equal(got, []string{"first", "second"}) {
		t.Fatalf("delivered %q", got)
	}
	var texts []string
	for _, ev := range h.eventsCopy() {
		if ev.Kind == EventUserMessage {
			texts = append(texts, ev.Text)
		}
	}
	if !slices.Equal(texts, []string{"first", "second"}) {
		t.Fatalf("events %q", texts)
	}
}

func TestPushAfterTheTurnEndedIsRejected(t *testing.T) {
	h := newHarness(t, 10, llmtest.TextReply("done"))
	inbox := withInbox(h)
	sink := h.params.Sink
	accepted := true
	h.params.Sink = func(ev Event) {
		sink(ev)
		if ev.Kind == EventRunFinished {
			accepted = inbox.Push(item("too late"))
		}
	}
	if text, err := h.run(context.Background()); err != nil || text != "done" {
		t.Fatalf("%q %v", text, err)
	}
	if accepted || len(inbox.Pending()) != 0 {
		t.Fatal("a push after the end of the turn was accepted")
	}
}

func TestLastStepLeavesTheMessageWaiting(t *testing.T) {
	h := newHarness(t, 1)
	inbox := withInbox(h)
	h.srv.Enqueue(pushing(inbox, llmtest.TextReply("answer"), "late"))
	if text, err := h.run(context.Background()); err != nil || text != "answer" {
		t.Fatalf("%q %v", text, err)
	}
	if n := len(h.srv.Requests()); n != 1 {
		t.Fatalf("%d requests", n)
	}
	if got := inbox.Pending(); !slices.Equal(got, []string{"late"}) {
		t.Fatalf("pending %q", got)
	}
}

func TestLastToolStepLeavesTheMessageWaiting(t *testing.T) {
	h := newHarness(t, 1, llmtest.ToolReply(probeCall("c1", "p1", 0)))
	inbox := withInbox(h)
	h.probe.onStart = func(string) { inbox.Push(item("late")) }
	if _, err := h.run(context.Background()); err == nil {
		t.Fatal("no step limit error")
	}
	if len(inbox.Pending()) != 1 || slices.ContainsFunc(h.params.Conversation.Messages, func(m llm.Message) bool { return m.Content == "late" }) {
		t.Fatal("a message was delivered with no request left to answer it")
	}
}

// Without an inbox, or with one never pushed to, the requests are exactly what they were.
func TestUnusedInboxChangesNoRequest(t *testing.T) {
	script := []llmtest.Handler{llmtest.ToolReply(probeCall("c1", "p1", 0)), llmtest.TextReply("done")}
	h := newHarness(t, 10, script...)
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.params.Conversation = &Conversation{}
	withInbox(h)
	h.srv.Enqueue(script...)
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	reqs := h.srv.Requests()
	for i := range 2 {
		if !reflect.DeepEqual(reqs[i].Keys, reqs[i+2].Keys) {
			t.Fatalf("request %d differs:\n%s\n%s", i, reqs[i].Keys["messages"], reqs[i+2].Keys["messages"])
		}
	}
	if slices.Contains(h.kinds(), EventUserMessage) {
		t.Fatal("user_message without a message")
	}
}

func TestCancelledRunLeavesTheMessagesWaiting(t *testing.T) {
	h := newHarness(t, 10, llmtest.ToolReply(probeCall("c1", "p1", 10_000)))
	inbox := withInbox(h)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.probe.onStart = func(string) { inbox.Push(item("kept")); cancel() }
	if _, err := h.run(ctx); err == nil {
		t.Fatal("no error after cancellation")
	}
	if got := inbox.Pending(); !slices.Equal(got, []string{"kept"}) {
		t.Fatalf("pending %q", got)
	}
	assertHistory(t, h.params.Conversation.Messages)
	if slices.ContainsFunc(h.params.Conversation.Messages, func(m llm.Message) bool { return m.Content == "kept" }) {
		t.Fatal("a message was delivered into a cancelled turn")
	}
}
