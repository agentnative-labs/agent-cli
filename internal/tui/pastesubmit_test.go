package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/session"
)

// sentText finishes the turn and returns the user message the fake server received.
func (h *harness) sentText() string {
	h.t.Helper()
	h.until("turn end", func() bool { return h.idle() && len(h.srv.Requests()) == 1 })
	req := h.srv.Requests()[0]
	return req.Messages[len(req.Messages)-1].Content
}

func recordedHarness(t *testing.T, script ...llmtest.Handler) (*harness, string) {
	t.Helper()
	dir := t.TempDir()
	rec := &session.Recorder{Store: session.Store{Dir: dir}, Session: session.New("/work", testAgent, time.Unix(0, 0)), Now: func() time.Time { return time.Unix(1, 0) }}
	return newHarnessWith(t, Options{Header: []string{"header"}, Recorder: rec}, nil, script...), dir
}

func storedSession(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("session files %v %v", entries, err)
	}
	data, err := os.ReadFile(filepath.Join(dir, entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSubmitExpandsPastedText(t *testing.T) {
	h, dir := recordedHarness(t, llmtest.TextReply("ok"))
	pasted := "first\n\tindented\nthree\nfour\nfive\nsix"
	h.paste("before ")
	h.paste(pasted)
	h.paste(" after")
	input := h.m.input.Value()
	h.send(keyEnterMsg)
	want := "before " + pasted + " after"
	got := h.sentText()
	t.Logf("input %q\nsubmitted %q", input, got)
	if input != "before [Pasted text #1 +6 lines] after" || got != want {
		t.Fatalf("input %q, sent %q", input, got)
	}
	h.wantPrinted(h.m.reducer.userLines(want)...)
	if strings.Contains(strings.Join(h.printed, "\n"), "Pasted text") {
		t.Fatalf("placeholder in scrollback: %q", h.printed)
	}
	stored := storedSession(t, dir)
	if strings.Contains(stored, "Pasted text") || !strings.Contains(stored, `\tindented`) || !strings.Contains(stored, "before first") {
		t.Fatalf("session file %s", stored)
	}
	if len(h.m.attach.texts) != 0 || h.m.input.Value() != "" {
		t.Fatalf("after submit: %d texts, input %q", len(h.m.attach.texts), h.m.input.Value())
	}
}

func TestSubmitMixesPastedTextsAndImages(t *testing.T) {
	clip, _ := threeImages(t)
	h := attachHarness(t, clip, llmtest.TextReply("ok"))
	a, b := numberedLines(6), strings.Repeat("b", 700)
	h.paste("x ")
	h.paste(a)
	h.send(keyCtrlVMsg)
	h.settled()
	h.paste(" y ")
	h.paste(b)
	h.paste(" z ")
	h.send(keyCtrlVMsg)
	h.settled()
	paths := h.attachedPaths()
	if got, want := h.m.input.Value(), "x [Pasted text #1 +6 lines][Image #1] y [Pasted text #2 700 chars] z [Image #2]"; got != want {
		t.Fatalf("input %q, want %q", got, want)
	}
	h.send(keyEnterMsg)
	line := func(n int, path string) string {
		return fmt.Sprintf("[Image #%d]: %s (shown during this turn only; read the file to see it again)", n, path)
	}
	want := "x " + a + "[Image #1] y " + b + " z [Image #2]\n" + line(1, paths[0]) + "\n" + line(2, paths[1])
	if got := h.sentText(); got != want {
		t.Fatalf("sent %q, want %q", got, want)
	}
}

func TestDeletedHandTypedAndDuplicatedPlaceholders(t *testing.T) {
	h := newHarness(t, llmtest.TextReply("ok"))
	a, b := numberedLines(6), numberedLines(7)
	h.paste(a)
	h.paste(b)
	// #1 is deleted, #2 is copied, and a placeholder with no paste is typed by hand.
	h.m.input.SetValue("[Pasted text #2 +7 lines] and [Pasted text #2 +7 lines] and [Pasted text #9 +3 lines]")
	h.send(keyEnterMsg)
	want := b + " and [Pasted text #2 +7 lines] and [Pasted text #9 +3 lines]"
	if got := h.sentText(); got != want {
		t.Fatalf("sent %q, want %q", got, want)
	}
	if len(h.m.attach.texts) != 0 {
		t.Fatalf("%d texts left", len(h.m.attach.texts))
	}
}

func TestSanitisedPaste(t *testing.T) {
	h, dir := recordedHarness(t, llmtest.TextReply("ok"))
	bidi := string([]rune{bidiEmbedFirst, bidiIsolateFirst})
	hostile := "x\x1b[31m\x07y\rz" + bidi + "\t" + idleBytes + workingBytes + "w\x1b]52;c;QUJD\x07\n" + numberedLines(5)
	h.paste(hostile)
	h.send(keyEnterMsg)
	want := "x[31my\nz\t]9;4;0]9;4;3w]52;c;QUJD\n" + numberedLines(5)
	if got := h.sentText(); got != want {
		t.Fatalf("sent %q, want %q", got, want)
	}
	shown := strings.Join(h.printed, "\n")
	for _, bad := range []string{"\x1b]", "\x07", "\r", bidi[:3], bidi[3:]} {
		if strings.Contains(shown, bad) || strings.Contains(storedSession(t, dir), bad) {
			t.Fatalf("%q survived: %q", bad, shown)
		}
	}
	h.wantPrinted(h.m.reducer.userLines(want)...)
}

func TestSanitisedPasteReachesNoProgramOutput(t *testing.T) {
	p := startProgram(t, "", llmtest.TextReply("done"))
	p.wait("header", func() bool { return strings.Contains(p.out.String(), "header") })
	hostile := "a" + idleBytes + "\x1b]52;c;QUJD\x07\x07\n" + numberedLines(6)
	p.send("\x1b[200~" + hostile + "\x1b[201~\r")
	p.wait("idle sequence", p.idleSeen)
	out := p.quit()
	wantProgress(t, out, workingBytes, idleBytes)
	if strings.Contains(out, "\x1b]52") || strings.Count(strings.ReplaceAll(out, bgQuery, ""), "\x07") != 2 {
		t.Fatalf("escape reached the output: %q", out)
	}
}

func TestMessageOfOnlyAPlaceholderIsSent(t *testing.T) {
	h := newHarness(t, llmtest.TextReply("ok"))
	pasted := numberedLines(8)
	h.paste(pasted)
	h.send(keyEnterMsg)
	if got := h.sentText(); got != pasted {
		t.Fatalf("sent %q", got)
	}
}

func TestPastedSlashIsTextAndTypedSlashIsACommand(t *testing.T) {
	h := newHarness(t, llmtest.TextReply("ok"))
	pasted := commandClear + "\n" + numberedLines(6)
	h.paste(pasted)
	h.send(keyEnterMsg)
	if got := h.sentText(); got != pasted {
		t.Fatalf("sent %q", got)
	}
	if len(h.m.params.Conversation.Messages) == 0 {
		t.Fatal("pasted /clear cleared the conversation")
	}
	h.paste(numberedLines(6))
	if h.m.attach.textSeq != 2 {
		t.Fatalf("seq %d", h.m.attach.textSeq)
	}
	h.m.input.Reset()
	h.submit(commandClear)
	if len(h.m.params.Conversation.Messages) != 0 || h.m.attach.textSeq != 0 || len(h.m.attach.texts) != 0 {
		t.Fatalf("typed /clear: %d messages, seq %d", len(h.m.params.Conversation.Messages), h.m.attach.textSeq)
	}
}

func TestPastedPlaceholderLikeTextIsNotExpandedTwice(t *testing.T) {
	h := newHarness(t, llmtest.TextReply("ok"))
	first := "[Pasted text #2 +6 lines]\n" + numberedLines(5)
	h.paste(first)
	h.paste(numberedLines(6))
	h.send(keyEnterMsg)
	want := first + numberedLines(6)
	if got := h.sentText(); got != want {
		t.Fatalf("sent %q, want %q", got, want)
	}
}
