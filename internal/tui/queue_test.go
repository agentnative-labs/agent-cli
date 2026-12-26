package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

// inOrder fails unless every want starts a printed line after the line the one before it started.
func (h *harness) inOrder(want ...string) {
	h.t.Helper()
	got := plainUserRows(h.printed)
	at := -1
	for _, w := range want {
		i := slices.IndexFunc(got[at+1:], func(l string) bool { return strings.HasPrefix(l, w) })
		if i < 0 {
			h.t.Fatalf("%q not printed after line %d: %q", w, at, got)
		}
		at += i + 1
	}
}

// queuedView is the queued and hint lines of the view.
func queuedView(h *harness) []string {
	var out []string
	for _, l := range viewLines(h) {
		if strings.HasPrefix(l, queuedPrefix) || strings.HasPrefix(l, keyEnter+" again") {
			out = append(out, l)
		}
	}
	return out
}

// lastUser is the content of the request's last message, which must be a user message.
func lastUser(t *testing.T, req llmtest.Request, back int) llm.Message {
	t.Helper()
	m := req.Messages[len(req.Messages)-1-back]
	if m.Role != llm.RoleUser {
		t.Fatalf("message %d from the end is %s: %+v", back, m.Role, req.Messages)
	}
	return m
}

func TestQueueWhileRunningDeliversInOrder(t *testing.T) {
	const width = 24
	h := newHarness(t, slowCall("c1"), llmtest.TextReply("done"))
	h.send(tea.WindowSizeMsg{Width: width, Height: 20})
	h.submit("first")
	h.waitSlowTool()
	h.submit("steer one\nmore")
	h.submit("steer two")
	if h.m.input.Value() != "" || len(h.srv.Requests()) != 1 {
		t.Fatalf("not queued: input %q", h.m.input.Value())
	}
	lines := queuedView(h)
	if len(lines) != 3 || lines[0] != queuedPrefix+"steer one" || lines[1] != queuedPrefix+"steer two" {
		t.Fatalf("queued lines %q", lines)
	}
	view := viewLines(h)
	if i := slices.Index(view, lines[2]); i < 3 || !allRule(view[i-3], width) || !strings.HasPrefix(view[i+1], infoIndent+testAgent) {
		t.Fatalf("queue not between the bottom rule and the info line:\n%s", strings.Join(view, "\n"))
	}
	for _, l := range view {
		if lipgloss.Width(l) > width {
			t.Fatalf("line wider than %d: %q", width, l)
		}
	}
	close(h.slow.release)
	h.until("turn end", h.idle)
	h.inOrder("❯ first", "slow      "+longPath[:10], "❯ steer one", "  more", "❯ steer two", "● done")
	if len(queuedView(h)) != 0 {
		t.Fatalf("queue still shown: %q", queuedView(h))
	}
	req := h.srv.Requests()[1]
	if lastUser(t, req, 1).Content != "steer one\nmore" || lastUser(t, req, 0).Content != "steer two" {
		t.Fatalf("delivered %+v", req.Messages)
	}
}

func TestEmptyEnterSendsQueuedNow(t *testing.T) {
	h := newHarness(t, slowCall("c1"), llmtest.TextReply("done"))
	h.submit("first")
	h.waitSlowTool()
	h.send(keyEnterMsg)
	start := h.m.frame
	h.until("a few ticks", func() bool { return h.m.frame >= start+3 })
	if len(h.srv.Requests()) != 1 || !h.m.running {
		t.Fatal("an empty enter with nothing queued interrupted the turn")
	}
	h.submit("now")
	h.send(keyEnterMsg)
	h.until("turn end", h.idle)
	req := h.srv.Requests()[1]
	if lastUser(t, req, 0).Content != "now" {
		t.Fatalf("delivered %+v", req.Messages)
	}
	if tm := req.Messages[len(req.Messages)-2]; tm.Role != llm.RoleTool || !strings.HasSuffix(tm.Content, "interrupted by user") {
		t.Fatalf("tool message %+v", tm)
	}
	h.wantPrinted("● done")
}

func TestEscReturnsQueuedToInput(t *testing.T) {
	clip, _ := threeImages(t)
	h := attachHarness(t, clip, slowCall("c1"))
	h.submit("first")
	h.waitSlowTool()
	h.attachN(1)
	h.paste(" look")
	h.send(keyEnterMsg)
	h.submit("second")
	h.paste("typed meanwhile")
	h.send(keyEscMsg)
	h.until("cancelled turn", h.idle)
	if want := "typed meanwhile\n\n[Image #1] look\n\nsecond"; h.m.input.Value() != want {
		t.Fatalf("input %q, want %q", h.m.input.Value(), want)
	}
	h.inOrder(cancelledLine, queueRestored, warningPrefix+queueImagesLost)
	if len(h.srv.Requests()) != 1 || len(queuedView(h)) != 0 {
		t.Fatal("queued messages were sent or still shown after the cancel")
	}
}

// holdTurnDone handles messages until the run has returned and keeps its turnDoneMsg back, so
// the model still marks the turn running while the loop has already closed its inbox.
func (h *harness) holdTurnDone() turnDoneMsg {
	h.t.Helper()
	deadline := time.After(waitTimeout)
	for {
		select {
		case msg := <-h.msgs:
			if done, ok := msg.(turnDoneMsg); ok {
				return done
			}
			h.handle(msg)
		case <-deadline:
			h.t.Fatal("the run did not return")
		}
	}
}

func TestLeftoversStartTheNextTurnMerged(t *testing.T) {
	h := newHarness(t, llmtest.TextReply("one"), llmtest.TextReply("two"))
	h.submit("first")
	done := h.holdTurnDone()
	h.submit("late one")
	h.submit("late two")
	if got := queuedView(h); len(got) != 3 || !h.m.running {
		t.Fatalf("rejected pushes not shown as queued: %q", got)
	}
	h.send(done)
	h.until("turn end", h.idle)
	if got := lastUser(t, h.srv.Requests()[1], 0).Content; got != "late one\n\nlate two" {
		t.Fatalf("next turn %q", got)
	}
	h.inOrder("● one", "❯ late one", "  late two", "● two")
	if len(queuedView(h)) != 0 {
		t.Fatal("queue shown after the turns")
	}
}

func TestQueuedAfterPendingAttachmentAndPaste(t *testing.T) {
	clip, _ := threeImages(t)
	clip.gate = make(chan struct{})
	h := attachHarness(t, clip, slowCall("c1"), llmtest.TextReply("done"))
	h.submit("first")
	h.waitSlowTool()
	h.send(keyCtrlVMsg)
	h.send(tea.PasteMsg{Content: "see "})
	h.send(keyEnterMsg)
	if !h.m.attach.submitWhenReady || h.m.input.Value() != "see " {
		t.Fatalf("enter with a pending attachment was not held: %q", h.m.input.Value())
	}
	close(clip.gate)
	h.settled()
	if h.m.input.Value() != "" || len(queuedView(h)) != 2 {
		t.Fatalf("held submit not queued: input %q", h.m.input.Value())
	}
	long := strings.Repeat("pasted line\n", pasteMaxLines+1)
	h.paste(long)
	h.send(keyEnterMsg)
	close(h.slow.release)
	h.until("turn end", h.idle)
	req := h.srv.Requests()[1]
	img := lastUser(t, req, 1)
	if len(img.Images) != 1 || len(img.Images[0].Data) == 0 || !strings.HasPrefix(img.Content, "see [Image #1]\n[Image #1]: ") {
		t.Fatalf("image message %q with %d images", img.Content, len(img.Images))
	}
	if got := lastUser(t, req, 0).Content; got != strings.TrimSpace(long) {
		t.Fatalf("collapsed paste not expanded: %q", got)
	}
	h.inOrder("❯ see [Image #1]", "  [Image #1] ")
}
