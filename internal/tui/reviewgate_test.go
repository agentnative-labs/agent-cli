package tui

import (
	"slices"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

func TestReviewGateNudgeIsNotUserText(t *testing.T) {
	r := NewReducer(newFakeClock().Now)
	nudge := "Unreviewed changes in 1 files: a.txt.\a"
	out := plainAll(r.Apply(event("p", "", testAgent, agent.EventUserMessage, text(nudge), func(e *agent.Event) { e.Source = agent.InboxFromReviewGate }), nil))
	if !slices.Contains(out, reviewGateLabel+"Unreviewed changes in 1 files: a.txt.") {
		t.Fatalf("lines %q", out)
	}
	for _, l := range out {
		if strings.HasPrefix(l, promptPrefix) {
			t.Fatalf("rendered as a user message: %q", out)
		}
	}
}

// A nudge Claude Code never took up must not start the next turn as the user's message.
func TestLeftoverNudgeIsDropped(t *testing.T) {
	h := newHarness(t, llmtest.TextReply("one"))
	h.submit("first")
	done := h.holdTurnDone()
	h.m.queue.held = append(h.m.queue.held, agent.InboxItem{Text: "Unreviewed changes", Source: agent.InboxFromReviewGate})
	h.send(done)
	h.until("turn end", h.idle)
	if n := len(h.srv.Requests()); n != 1 || h.m.input.Value() != "" {
		t.Fatalf("%d requests, input %q", n, h.m.input.Value())
	}
}
