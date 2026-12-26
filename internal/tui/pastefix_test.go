package tui

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

const (
	placeholderOne = "[Pasted text #1 +6 lines]"
	placeholderTwo = "[Pasted text #2 +7 lines]"
	blankLines     = "\n\n\n\n\n\n"
)

func TestInitialPromptLeavesPendingPastesAndImages(t *testing.T) {
	clip, data := threeImages(t)
	opts := Options{Header: []string{"header"}, Prompt: "next", Clipboard: clip, ImageDir: filepath.Join(t.TempDir(), "images")}
	conv := &agent.Conversation{Messages: []llm.Message{userMsg("earlier"), assistantMsg("answer")}}
	h := newHarnessWith(t, opts, conv, llmtest.TextReply("one"), llmtest.TextReply("two"))
	pasted := numberedLines(6)
	h.paste(pasted)
	h.send(keyCtrlVMsg)
	h.settled()
	want := placeholderOne + "[Image #1]"
	if got := h.m.input.Value(); got != want {
		t.Fatalf("input %q, want %q", got, want)
	}
	h.firstSize(replayWidth)
	h.until("initial turn", func() bool { return len(h.srv.Requests()) == 1 && h.idle() })
	first := h.srv.Requests()[0]
	if got := first.Messages[len(first.Messages)-1]; got.Content != "next" || len(got.Images) != 0 {
		t.Fatalf("initial prompt %+v", got)
	}
	if h.m.input.Value() != want || len(h.m.attach.texts) != 1 || len(h.m.attach.items) != 1 {
		t.Fatalf("pending lost: input %q, %d texts, %d images", h.m.input.Value(), len(h.m.attach.texts), len(h.m.attach.items))
	}
	h.send(keyEnterMsg)
	h.until("second turn", func() bool { return len(h.srv.Requests()) == 2 && h.idle() })
	reqs := h.srv.Requests()
	second := reqs[1].Messages[len(reqs[1].Messages)-1]
	if !strings.HasPrefix(second.Content, pasted+"[Image #1]\n") || len(second.Images) != 1 || !bytes.Equal(second.Images[0].Data, data[0]) {
		t.Fatalf("second message %+v", second)
	}
}

func TestBlankPasteSendsNothingAndKeepsInput(t *testing.T) {
	h := newHarness(t)
	h.paste(blankLines)
	if got := h.m.input.Value(); got != placeholderOne {
		t.Fatalf("input %q", got)
	}
	printed := len(h.printed)
	h.send(keyEnterMsg)
	if h.m.running || len(h.srv.Requests()) != 0 || len(h.printed) != printed {
		t.Fatalf("a blank message was sent: running %v, %d requests", h.m.running, len(h.srv.Requests()))
	}
	if h.m.input.Value() != placeholderOne || len(h.m.attach.texts) != 1 || h.m.title != "" {
		t.Fatalf("input %q, %d texts, title %q", h.m.input.Value(), len(h.m.attach.texts), h.m.title)
	}
}

func TestPastedTextIsTrimmedAtTheMessageEdgesOnly(t *testing.T) {
	h, dir := recordedHarness(t, llmtest.TextReply("ok"))
	h.paste("\n\n  a\n\n\tb\nc\nd\ne\n\n  ")
	h.send(keyEnterMsg)
	want := "a\n\n\tb\nc\nd\ne"
	if got := h.sentText(); got != want {
		t.Fatalf("sent %q, want %q", got, want)
	}
	h.wantPrinted(h.m.reducer.userLines(want)...)
	if stored := storedSession(t, dir); !strings.Contains(stored, `"content": "a\n\n\tb\nc\nd\ne"`) && !strings.Contains(stored, `"content":"a\n\n\tb\nc\nd\ne"`) {
		t.Fatalf("session file %s", stored)
	}
}

func TestPlaceholdersInTheOppositeOrderExpandInPlace(t *testing.T) {
	h := newHarness(t, llmtest.TextReply("ok"))
	a, b := numberedLines(6), numberedLines(7)
	h.paste(a)
	h.paste(b)
	h.m.input.SetValue(placeholderTwo + " then " + placeholderOne)
	h.send(keyEnterMsg)
	if got, want := h.sentText(), b+" then "+a; got != want {
		t.Fatalf("sent %q, want %q", got, want)
	}
}

func TestPastedImagePlaceholderTextAttachesNothing(t *testing.T) {
	clip, _ := threeImages(t)
	h := attachHarness(t, clip, llmtest.TextReply("ok"))
	h.attachN(1)
	h.m.input.Reset()
	pasted := "[Image #1]\n" + numberedLines(6)
	h.paste(pasted)
	h.send(keyEnterMsg)
	h.until("turn end", func() bool { return h.idle() && len(h.srv.Requests()) == 1 })
	req := h.srv.Requests()[0]
	last := req.Messages[len(req.Messages)-1]
	if last.Content != pasted || len(last.Images) != 0 {
		t.Fatalf("message %+v", last)
	}
}

func TestDeferredSubmitExpandsPastedTexts(t *testing.T) {
	clip, _ := threeImages(t)
	clip.gate = make(chan struct{})
	h := attachHarness(t, clip, llmtest.TextReply("ok"))
	pasted := numberedLines(6)
	h.paste(pasted)
	h.send(keyCtrlVMsg)
	h.send(keyEnterMsg)
	if h.m.running || len(h.srv.Requests()) != 0 {
		t.Fatal("submitted before the attachment was ready")
	}
	close(clip.gate)
	h.until("turn end", func() bool { return h.idle() && len(h.srv.Requests()) == 1 })
	req := h.srv.Requests()[0]
	last := req.Messages[len(req.Messages)-1]
	if !strings.HasPrefix(last.Content, pasted+"[Image #1]\n") || strings.Contains(last.Content, "Pasted text") || len(last.Images) != 1 {
		t.Fatalf("message %+v", last)
	}
}

func TestLongPasteInTheAgentListReturnsFocusToTheInput(t *testing.T) {
	h := runningHarness(t)
	h.send(keyDownMsg)
	if !h.m.focusList {
		t.Fatal("the list did not take focus")
	}
	h.paste(numberedLines(6))
	if h.m.focusList || !h.m.input.Focused() || h.m.input.Value() != placeholderOne {
		t.Fatalf("focusList %v, input %q", h.m.focusList, h.m.input.Value())
	}
}

func TestEditedPlaceholderIsNotExpanded(t *testing.T) {
	h := newHarness(t, llmtest.TextReply("ok"))
	h.paste(numberedLines(6))
	edited := strings.Replace(placeholderOne, "lines", "line", 1)
	h.m.input.SetValue("keep " + edited)
	h.send(keyEnterMsg)
	if got, want := h.sentText(), "keep "+edited; got != want {
		t.Fatalf("sent %q, want %q", got, want)
	}
	if len(h.m.attach.texts) != 0 {
		t.Fatalf("%d texts left", len(h.m.attach.texts))
	}
}

func TestLongPasteInTheMiddleOfMultiLineInput(t *testing.T) {
	h := newHarness(t)
	h.m.input.SetValue("one\ntwo\nthree")
	h.send(keyUpMsg)
	h.send(tea.KeyPressMsg{Code: tea.KeyLeft})
	h.paste(numberedLines(6))
	want := fmt.Sprintf("one\ntw%so\nthree", placeholderOne)
	if got := h.m.input.Value(); got != want {
		t.Fatalf("input %q, want %q", got, want)
	}
}
