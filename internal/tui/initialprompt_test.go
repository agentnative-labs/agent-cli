package tui

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/semiherdogan/agent-cli/internal/agent"
	"github.com/semiherdogan/agent-cli/internal/llm"
	"github.com/semiherdogan/agent-cli/internal/llmtest"
	"github.com/semiherdogan/agent-cli/internal/session"
)

const pumpWindow = 150 * time.Millisecond

func TestInitialPromptIsAMessage(t *testing.T) {
	for _, prompt := range []string{"hello", commandClear, commandQuit, commandHelp, "/etc/passwd", "-x --flag", "line one\nline two"} {
		t.Run(prompt, func(t *testing.T) {
			h := newHarnessWith(t, Options{Header: []string{"header"}, Prompt: prompt}, nil, llmtest.TextReply("ok"))
			h.until("turn end", func() bool { return len(h.srv.Requests()) == 1 && h.idle() })
			msgs := h.srv.Requests()[0].Messages
			if got := msgs[len(msgs)-1]; got.Role != llm.RoleUser || got.Content != prompt {
				t.Fatalf("sent %+v, want user message %q", got, prompt)
			}
			if h.quit || len(h.srv.Requests()) != 1 {
				t.Fatalf("quit %v, %d requests", h.quit, len(h.srv.Requests()))
			}
			h.wantPrinted("header"+dim.Render(helpHint), "● ok")
		})
	}
}

// pump delivers the results of started commands for a short while, long enough for a start-up
// message to arrive and be handled if there were one.
func (h *harness) pump() {
	h.t.Helper()
	timer := time.After(pumpWindow)
	for {
		select {
		case msg := <-h.msgs:
			h.handle(msg)
		case <-timer:
			return
		}
	}
}

func TestInitialPromptBlankIgnored(t *testing.T) {
	for _, prompt := range []string{"", " \n\t ", "\x1b\x07"} {
		h := newHarnessWith(t, Options{Header: []string{"header"}, Prompt: prompt}, nil, llmtest.TextReply("unused"))
		h.pump()
		if h.m.running || h.m.turn != 0 || h.m.progress || len(h.srv.Requests()) != 0 {
			t.Fatalf("%q started a turn: running %v requests %d", prompt, h.m.running, len(h.srv.Requests()))
		}
		h.wantPrinted("header" + dim.Render(helpHint))
	}
}

// Text typed before the start-up messages are handled must not start a turn ahead of the prompt.
func TestInitialPromptIsTheFirstSubmission(t *testing.T) {
	h := newHarnessWith(t, Options{Header: []string{"header"}, Prompt: "initial"}, nil, llmtest.TextReply("ok"), llmtest.TextReply("unused"))
	h.submit("typed")
	h.until("turn end", func() bool { return len(h.srv.Requests()) == 1 && h.idle() })
	h.pump()
	reqs := h.srv.Requests()
	if len(reqs) != 1 || h.m.turn != 1 {
		t.Fatalf("%d requests, %d turns", len(reqs), h.m.turn)
	}
	if got := reqs[0].Messages[len(reqs[0].Messages)-1]; got.Content != "initial" {
		t.Fatalf("first turn sent %q", got.Content)
	}
	if h.m.input.Value() != "typed" {
		t.Fatalf("typed text %q was consumed", h.m.input.Value())
	}
}

// What is shown, titled, sent and stored agree, and no control character reaches the terminal.
func TestInitialPromptIsSanitised(t *testing.T) {
	const raw = "a\x1b[31mb\x07\x1b]9;4;0\x07c\x1b]52;c;QUJD\x07d\te\nf\u202e"
	const clean = "a[31mb]9;4;0c]52;c;QUJDd\te\nf"
	rec := &session.Recorder{Store: session.Store{Dir: filepath.Join(t.TempDir(), "sessions")}, Session: session.New("/p", testAgent, time.Now()), Now: time.Now}
	h := newHarnessWith(t, Options{Header: []string{"header"}, Prompt: raw, Recorder: rec}, nil, llmtest.TextReply("ok"))
	h.until("turn end", func() bool { return len(h.srv.Requests()) == 1 && h.idle() })
	msgs := h.srv.Requests()[0].Messages
	if got := msgs[len(msgs)-1].Content; got != clean {
		t.Fatalf("sent %q, want %q", got, clean)
	}
	stored, err := rec.Store.Load(rec.Session.ID)
	if err != nil || stored.Title != "a[31mb]9;4;0c]52;c;QUJDd e f" || stored.Messages[0].Content != clean {
		t.Fatalf("stored %+v: %v", stored, err)
	}
	if strings.ContainsAny(h.m.title, "\x1b\x07") || h.m.title != stored.Title {
		t.Fatalf("title %q", h.m.title)
	}
	if shown := strings.Join(h.printed, "\n"); strings.Contains(shown, "\x1b]") || strings.ContainsRune(shown, '\x07') || strings.ContainsRune(shown, '\u202e') {
		t.Fatalf("printed %q", shown)
	}
}

func TestInitialPromptAfterRecap(t *testing.T) {
	conv := &agent.Conversation{Messages: []llm.Message{
		{Role: llm.RoleUser, Content: "earlier question"},
		{Role: llm.RoleAssistant, Content: "earlier answer"},
	}}
	h := newHarnessWith(t, Options{Header: []string{"header"}, Prompt: "next"}, conv, llmtest.TextReply("later"))
	h.until("turn end", func() bool { return len(h.srv.Requests()) == 1 && h.idle() })
	msgs := h.srv.Requests()[0].Messages
	if len(msgs) != 4 || msgs[1].Content != "earlier question" || msgs[2].Content != "earlier answer" || msgs[3].Content != "next" {
		t.Fatalf("request %+v", msgs)
	}
	h.wantPrinted(dim.Render("> earlier question"), "› next")
}
