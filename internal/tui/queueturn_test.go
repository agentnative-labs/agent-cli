package tui

import (
	"net/http"
	"slices"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

func TestInterruptedStreamIsMarked(t *testing.T) {
	stall := func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(llmtest.Events(llmtest.Text("partial"))))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}
	h := newHarness(t, stall, llmtest.TextReply("final"))
	h.submit("first")
	h.until("partial text", func() bool { return h.m.reducer.Tail() == "partial" })
	h.submit("now")
	h.send(keyEnterMsg)
	h.until("turn end", h.idle)
	h.inOrder("❯ first", "● partial", "  "+interruptedMark, "❯ now", "● final")
	reqs := h.srv.Requests()
	if len(reqs) != 2 || lastUser(t, reqs[1], 0).Content != "now" {
		t.Fatalf("re-request %+v", reqs[len(reqs)-1].Messages)
	}
}

// A delivery while the full-screen view is shown is held and printed in order when it is left.
func TestDeliveryWhileFullScreen(t *testing.T) {
	h := openFull(t, 60, 20)
	sink := h.m.params.Sink
	sink(event("p", "", testAgent, agent.EventTextDelta, text("before\n")))
	sink(event("p", "", testAgent, agent.EventUserMessage, text("steer")))
	sink(event("p", "", testAgent, agent.EventTextDelta, text("after\n")))
	printed := len(h.printed)
	h.send(tickMsg{turn: h.m.turn})
	if len(h.printed) != printed {
		t.Fatalf("printed while the view is shown: %q", h.printed[printed:])
	}
	h.send(keyEscMsg)
	if h.m.full.on() {
		t.Fatal("esc did not leave the view")
	}
	h.inOrder("● before", "❯ steer", "● after")
}

func TestSlashCommandsWhileRunningAreNotQueued(t *testing.T) {
	h := newHarness(t, slowCall("c1"))
	h.submit("first")
	h.waitSlowTool()
	for _, cmd := range []string{commandClear, commandQuit} {
		h.submit(cmd)
		if h.m.input.Value() != cmd || len(queuedView(h)) != 0 || h.m.quitting || !h.m.running {
			t.Fatalf("%s while running: input %q, queued %q", cmd, h.m.input.Value(), queuedView(h))
		}
		h.m.input.Reset()
	}
	h.send(keyEscMsg)
	h.until("cancelled turn", h.idle)
	if len(h.srv.Requests()) != 1 || h.m.input.Value() != "" || slices.Contains(plainAll(h.printed), queueRestored) {
		t.Fatalf("a command reached the queue: input %q", h.m.input.Value())
	}
}

func TestQuitDropsQueuedMessages(t *testing.T) {
	h := newHarness(t, slowCall("c1"))
	h.submit("first")
	h.waitSlowTool()
	h.submit("never sent")
	h.send(keyCtrlDMsg)
	h.until("quit", func() bool { return h.quit })
	if h.m.running || len(h.srv.Requests()) != 1 || slices.Contains(plainAll(h.printed), queueRestored) {
		t.Fatalf("queued message not dropped on quit: %d requests", len(h.srv.Requests()))
	}
}
