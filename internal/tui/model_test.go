package tui

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

func TestModelSubmitCommitsText(t *testing.T) {
	h := newHarness(t, llmtest.SSE(llmtest.Text("line one\nline "), llmtest.Text("two"), llmtest.Usage(12, 3), llmtest.Finish(llm.FinishStop)))
	h.send(tea.PasteMsg{Content: "hello"})
	h.send(keyCtrlJMsg)
	h.send(tea.PasteMsg{Content: "world"})
	if got := h.m.input.Value(); got != "hello\nworld" {
		t.Fatalf("input %q", got)
	}
	h.send(keyEnterMsg)
	if h.m.input.Value() != "" || !h.m.running {
		t.Fatalf("not submitted: input %q running %v", h.m.input.Value(), h.m.running)
	}
	h.clock.advance(1500 * time.Millisecond)
	h.until("turn end", h.idle)
	h.wantPrinted("header"+dim.Render(helpHint), "❯ hello", "  world", "● line one", "  line two", dim.Render("1.5s · 12 in · 3 out"))
	if got := h.srv.Requests()[0].Messages; got[len(got)-1].Content != "hello\nworld" {
		t.Fatalf("prompt %q", got[len(got)-1].Content)
	}
}

func TestModelCancelAndFollowUp(t *testing.T) {
	h := newHarness(t, slowCall("c1"), llmtest.TextReply("after"))
	h.submit("first")
	h.waitSlowTool()

	h.submit("queued")
	if h.m.input.Value() != "" || len(h.srv.Requests()) != 1 {
		t.Fatalf("enter while running: input %q, %d requests", h.m.input.Value(), len(h.srv.Requests()))
	}
	h.send(keyEscMsg)
	h.until("cancelled turn", h.idle)
	h.wantPrinted("cancelled", queueRestored)
	if h.m.input.Value() != "queued" {
		t.Fatalf("queued message not returned to the input: %q", h.m.input.Value())
	}
	if !slices.ContainsFunc(plainAll(h.printed), func(s string) bool {
		return strings.HasPrefix(s, "slow      "+longPath) && strings.HasSuffix(s, errorMarker)
	}) {
		t.Fatalf("no failed tool line in %q", h.printed)
	}
	if got := rowTexts(h.m.reducer, h.clock.Now(), 0); len(got) != 0 {
		t.Fatalf("status after cancel %q", got)
	}
	h.send(keyEscMsg) // no effect when idle

	h.m.input.Reset()
	h.submit("second")
	h.until("follow-up turn", h.idle)
	h.wantPrinted("● after")
	msgs := h.srv.Requests()[1].Messages
	roles := make([]string, len(msgs))
	for i, m := range msgs {
		roles[i] = m.Role
	}
	if fmt.Sprint(roles) != "[system user assistant tool user]" {
		t.Fatalf("roles %v", roles)
	}
	if msgs[2].ToolCalls[0].ID != "c1" || msgs[3].ToolCallID != "c1" || msgs[4].Content != "second" {
		t.Fatalf("history %+v", msgs)
	}
}

func TestModelClear(t *testing.T) {
	h := newHarness(t, llmtest.TextReply("one"), llmtest.TextReply("two"))
	h.submit("a")
	h.until("first turn", h.idle)
	h.submit(commandClear)
	h.wantPrinted(clearedNotice)
	h.submit("b")
	h.until("second turn", h.idle)
	msgs := h.srv.Requests()[1].Messages
	if len(msgs) != 2 || msgs[0].Role != llm.RoleSystem || msgs[1].Content != "b" {
		t.Fatalf("request after clear %+v", msgs)
	}
	if len(h.srv.Requests()) != 2 {
		t.Fatalf("%d requests; /clear must not be sent", len(h.srv.Requests()))
	}
}

func TestModelCtrlCAndQuit(t *testing.T) {
	h := newHarness(t, slowCall("c1"), slowCall("c2"))
	h.submit("go")
	h.waitSlowTool()
	h.send(keyCtrlCMsg)
	h.until("cancelled turn", h.idle)
	if h.quit {
		t.Fatal("ctrl+c while running quit")
	}

	// Quitting during a turn cancels it and quits only after the run returned.
	h.m.input.Reset()
	h.submit("again")
	h.waitSlowTool()
	h.send(keyCtrlDMsg)
	if h.quit {
		t.Fatal("quit before the run returned")
	}
	h.until("quit", func() bool { return h.quit })
	if h.m.running {
		t.Fatal("quit while running")
	}
	if n := slices.Index(h.printed, cancelledLine); n < 0 || slices.Index(h.printed[n+1:], cancelledLine) < 0 {
		t.Fatalf("second turn not committed before quit: %q", h.printed)
	}

	idle := newHarness(t)
	idle.send(keyCtrlCMsg)
	idle.until("quit", func() bool { return idle.quit })

	cmd := newHarness(t)
	cmd.submit(commandQuit)
	cmd.until("quit", func() bool { return cmd.quit })
}

func TestModelResizeTruncatesStatus(t *testing.T) {
	h := newHarness(t, slowCall("c1"))
	h.submit("go")
	h.waitSlowTool()
	status := func() string {
		return rowTexts(h.m.reducer, h.clock.Now(), h.m.width)[0]
	}
	if full := rowTexts(h.m.reducer, h.clock.Now(), 0)[0]; !strings.HasPrefix(full, markerPrimary+" "+testAgent) || !strings.Contains(full, "  "+slowName+": "+longPath) {
		t.Fatalf("status %q", full)
	}
	h.send(tea.WindowSizeMsg{Width: 40, Height: 20})
	if w := lipgloss.Width(status()); w != 40 {
		t.Fatalf("status width %d: %q", w, status())
	}
	if w := lipgloss.Width(strings.Split(h.m.View().Content, "\n")[0]); w != 40 {
		t.Fatalf("rule width %d", w)
	}
	for _, line := range strings.Split(h.m.View().Content, "\n") {
		if w := lipgloss.Width(line); w > 40 {
			t.Fatalf("view line wider than 40 (%d): %q", w, line)
		}
	}
	h.send(keyCtrlCMsg)
	h.until("cancelled turn", h.idle)
}

func TestViewLayoutOrder(t *testing.T) {
	h := newHarness(t)
	h.send(tea.PasteMsg{Content: "draft"})
	h.m.running, h.m.cancel = true, func() {}
	for _, ev := range []agent.Event{
		{Kind: agent.EventRunStarted, RunID: "p", Agent: testAgent},
		{Kind: agent.EventStreamingStarted, RunID: "p", Agent: testAgent},
		{Kind: agent.EventTextDelta, RunID: "p", Agent: testAgent, Text: "done line\npartial answer"},
	} {
		h.m.params.Sink(ev)
	}
	h.send(tickMsg{turn: h.m.turn})
	h.wantPrinted("● done line")

	v := h.m.View()
	order := []string{"partial answer", ruleGlyph, "draft", ruleGlyph, testAgent, markerPrimary + " " + testAgent + "  " + phaseResponding + "  0.0s"}
	pos := -1
	for _, part := range order {
		i := strings.Index(plain(v.Content)[max(pos, 0):], part) + max(pos, 0)
		if i <= pos {
			t.Fatalf("%q missing or out of order in:\n%s", part, v.Content)
		}
		pos = i
	}
}

func TestSinkConcurrentIntake(t *testing.T) {
	const producers, perProducer = 32, 200
	h := newHarness(t)
	h.m.running, h.m.cancel = true, func() {}
	done := make(chan struct{})
	var wg sync.WaitGroup
	for range producers {
		wg.Go(func() {
			for range perProducer {
				h.m.params.Sink(agent.Event{Kind: agent.EventTextDelta, RunID: "p", Agent: testAgent, Text: "x\n"})
			}
		})
	}
	go func() {
		wg.Wait()
		close(done)
	}()
	for ticking := true; ticking; {
		select {
		case <-done:
			ticking = false
		default:
		}
		h.m.Update(tickMsg{turn: h.m.turn})
	}
	h.m.Update(turnDoneMsg{turn: h.m.turn})
	if n := strings.Count(strings.Join(h.printed, "\n"), "x"); n != producers*perProducer {
		t.Fatalf("committed %d lines, want %d", n, producers*perProducer)
	}
}
