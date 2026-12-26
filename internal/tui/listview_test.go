package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/agent"
)

func TestViewListHiddenIdleUnlessFocused(t *testing.T) {
	h := runningHarness(t)
	h.m.params.Sink(event(subA, "p", "explorer", agent.EventRunFinished, took(2*time.Second, false)))
	h.send(tickMsg{turn: h.m.turn})
	h.m.Update(turnDoneMsg{turn: h.m.turn})
	if strings.ContainsAny(strings.Join(viewLines(h), ""), markerDone+markerSub+markerPrimary) {
		t.Fatal("agent list shown while idle without focus")
	}
	h.send(keyDownMsg)
	if got := strings.Join(viewLines(h), "\n"); !strings.Contains(got, markerDone+" explorer") || !strings.HasSuffix(strings.TrimSpace(got), "2s · 0") || strings.Contains(got, "reviewer") {
		t.Fatalf("idle list with focus:\n%s", got)
	}
}
