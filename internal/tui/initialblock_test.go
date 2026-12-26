package tui

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"

	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

const initialPrompt = "initial-prompt-text"

// The header must come first and the working sequence must be written once, while the turn runs.
func TestInitialPromptOrderOnRealProgram(t *testing.T) {
	const header = "header-line"
	for range orderRuns {
		p := startProgramWith(t, Options{Header: []string{header}, Prompt: initialPrompt}, nil, slowCall("c1"))
		<-p.slow.started
		p.wait("working sequence", func() bool { return strings.Contains(p.out.String(), workingBytes) })
		out := p.quit()
		h, w, u := strings.Index(out, header), strings.Index(out, workingBytes), strings.Index(out, initialPrompt)
		if h < 0 || u < h || w < h {
			t.Fatalf("header %d, working %d, prompt %d in %q", h, w, u, out)
		}
		wantProgress(t, out, workingBytes, idleBytes)
	}
}

func TestInitialPromptIsPaddedAtTheKnownWidth(t *testing.T) {
	h := newHarnessWith(t, Options{Header: []string{"header"}, Prompt: "hi"}, nil, llmtest.TextReply("ok"))
	if len(h.printed) != 0 || h.m.turn != 0 {
		t.Fatalf("started before the size: printed %q", h.printed)
	}
	h.firstSize(blockWidth)
	h.until("turn end", func() bool { return len(h.srv.Requests()) == 1 && h.idle() })
	rows := plainAll(h.printed)
	if rows[0] != "header"+helpHint || rows[1] != "" || lipgloss.Width(rows[2]) != blockWidth || !strings.HasPrefix(rows[2], "❯ hi") {
		t.Fatalf("printed %q", rows)
	}
	if !strings.Contains(h.printed[2], darkBgSeq) {
		t.Fatalf("no background in %q", h.printed[2])
	}
}

func TestInitialPromptIsReleasedUnpaddedWithoutASize(t *testing.T) {
	h := newHarnessWith(t, Options{Header: []string{"header"}, Prompt: "hi"}, nil, llmtest.TextReply("ok"))
	h.send(replayWaitMsg{})
	h.until("turn end", func() bool { return len(h.srv.Requests()) == 1 && h.idle() })
	rows := plainAll(h.printed)
	if rows[0] != "header"+helpHint || rows[2] != "❯ hi" {
		t.Fatalf("printed %q", rows)
	}
}

func TestKeyPressBeforeTheInitialPromptStartsNoTurn(t *testing.T) {
	h := newHarnessWith(t, Options{Header: []string{"header"}, Prompt: initialPrompt}, nil, llmtest.TextReply("ok"), llmtest.TextReply("unused"))
	h.submit("typed")
	if h.m.running || h.m.turn != 0 || h.m.input.Value() != "typed" {
		t.Fatalf("running %v, turn %d, input %q", h.m.running, h.m.turn, h.m.input.Value())
	}
	h.firstSize(blockWidth)
	h.until("turn end", func() bool { return len(h.srv.Requests()) == 1 && h.idle() })
	h.pump()
	reqs := h.srv.Requests()
	if len(reqs) != 1 || h.m.turn != 1 || h.m.input.Value() != "typed" {
		t.Fatalf("%d requests, %d turns, input %q", len(reqs), h.m.turn, h.m.input.Value())
	}
}
