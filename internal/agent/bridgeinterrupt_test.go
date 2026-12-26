package agent

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/claudecodetest"
)

const (
	inputUser      = "user"
	inputInterrupt = "control_request"
)

// steerOnStart pushes texts and requests an interrupt when the n-th probe call starts.
func steerOnStart(t *testing.T, h *harness, inbox *Inbox, n int, texts ...string) {
	var mu sync.Mutex
	started := 0
	h.probe.onStart = func(string) {
		mu.Lock()
		defer mu.Unlock()
		if started++; started != n {
			return
		}
		for _, s := range texts {
			inbox.Push(item(s))
		}
		if !inbox.RequestInterrupt() {
			t.Error("interrupt rejected while a message waits")
		}
	}
}

// assertInterrupted checks one interrupt that delivered its messages in a new turn, with
// nothing of Claude Code's interruption texts shown or recorded.
func assertInterrupted(t *testing.T, h *harness, prompt string, delivered []string, reply string) {
	t.Helper()
	want := []string{"user:" + prompt}
	for _, d := range delivered {
		want = append(want, "user:"+d)
	}
	if got := transcript(h); !slices.Equal(got, append(want, "assistant:"+reply)) {
		t.Fatalf("conversation %q", got)
	}
	evs := h.eventsCopy()
	interrupted := eventIndex(evs, 0, EventInterrupted)
	if countKind(evs, EventInterrupted) != 1 || eventIndex(evs, interrupted, EventUserMessage) < 0 || evs[len(evs)-1].Kind != EventRunFinished || evs[len(evs)-1].IsError {
		t.Fatalf("events %v", h.kinds())
	}
	for _, text := range eventTexts(evs, EventTextDelta) {
		if strings.Contains(text, claudecodetest.InterruptedForToolUse) || strings.Contains(text, claudecodetest.InterruptedWhileStreamed) {
			t.Fatalf("interruption text shown: %q", text)
		}
	}
	if got := eventTexts(evs, EventUserMessage); !slices.Equal(got, delivered) {
		t.Fatalf("deliveries %q", got)
	}
}

func TestBridgedInterruptCancelsCalls(t *testing.T) {
	h := newBridgeHarness(t, "")
	inbox := withInbox(h)
	queued := script(claudecodetest.Turn{Text: "steered"})
	steerOnStart(t, h, inbox, 2, queued)
	announced := ccCall(probeName, probeArgs{ID: "a", SleepMS: 10_000})
	silent := ccCall(probeName, probeArgs{ID: "b", SleepMS: 10_000})
	silent.NoCancel = true
	prompt := script(claudecodetest.Turn{Parallel: true, Calls: []claudecodetest.Call{announced, silent}}, claudecodetest.Turn{Text: "never"})
	start := time.Now()
	if text, err := chat(t, h, prompt); err != nil || text != "steered" {
		t.Fatalf("%q %v", text, err)
	}
	if elapsed := time.Since(start); elapsed >= 5*time.Second {
		t.Fatalf("the interrupted calls kept running: %v", elapsed)
	}
	assertInterrupted(t, h, prompt, []string{queued}, "steered")
	rec := takeRecords(t, h)
	if len(rec) != 1 || !slices.Equal(rec[0].Input, []string{inputUser, inputUser, inputInterrupt}) || rec[0].Interrupts != 1 {
		t.Fatalf("stdin %+v", rec)
	}
	// Both calls were cancelled while the process ran, the silent one by agent-cli itself.
	if got := rec[0].Results; len(got) != 2 || got[0] != "error: cancelled" || got[1] != "error: cancelled" {
		t.Fatalf("results %q", got)
	}
	// The init request of each turn; the interrupted calls' synthetic results start none.
	if n := countKind(h.eventsCopy(), EventWaiting); n != 2 {
		t.Fatalf("%d waiting events", n)
	}
}

func TestBridgedInterruptWithTwoHeldLines(t *testing.T) {
	h := newBridgeHarness(t, "")
	inbox := withInbox(h)
	second := script(claudecodetest.Turn{Text: "both seen"})
	steerOnStart(t, h, inbox, 1, "first steer", second)
	prompt := script(probeTurn(10_000, 0), claudecodetest.Turn{Text: "never"})
	if text, err := chat(t, h, prompt); err != nil || text != "both seen" {
		t.Fatalf("%q %v", text, err)
	}
	assertInterrupted(t, h, prompt, []string{"first steer", second}, "both seen")
	if rec := takeRecords(t, h); len(rec) != 1 || !slices.Equal(rec[0].Input, []string{inputUser, inputUser, inputUser, inputInterrupt}) {
		t.Fatalf("stdin %+v", rec)
	}
}

func TestBridgedInterruptWhileStreaming(t *testing.T) {
	h := newBridgeHarness(t, "")
	inbox := withInbox(h)
	queued := script(claudecodetest.Turn{Text: "after"})
	sink := h.params.Sink
	h.params.Sink = func(ev Event) {
		sink(ev)
		if ev.Kind == EventTextDelta && ev.Text == "partial" {
			steer(t, inbox, queued)
		}
	}
	prompt := script(claudecodetest.Turn{Text: "partial", AwaitLines: 2})
	if text, err := chat(t, h, prompt); err != nil || text != "after" {
		t.Fatalf("%q %v", text, err)
	}
	assertInterrupted(t, h, prompt, []string{queued}, "after")
	evs := h.eventsCopy()
	if partial := slices.Index(eventTexts(evs, EventTextDelta), "partial"); partial < 0 || eventIndex(evs, 0, EventInterrupted) < 0 {
		t.Fatalf("events %v", h.kinds())
	}
}

// An error_during_execution result is a failure unless an interrupt asked for it.
func TestBridgedExecutionErrorWithoutInterrupt(t *testing.T) {
	h := newBridgeHarness(t, "")
	withInbox(h)
	_, err := chat(t, h, claudecodetest.Prompt(claudecodetest.Script{Result: &claudecodetest.Result{Subtype: "error_during_execution", IsError: true}}))
	if err == nil || !strings.Contains(err.Error(), "error_during_execution") || slices.Contains(h.kinds(), EventInterrupted) {
		t.Fatalf("err %v, events %v", err, h.kinds())
	}
	if msgs := transcript(h); !strings.HasPrefix(msgs[len(msgs)-1], "assistant:"+errorPrefix) {
		t.Fatalf("conversation %q", msgs)
	}
}

// assertWaitingUnsent checks that a written, undelivered message is back in the inbox as
// not written, and that the fake process is gone.
func assertWaitingUnsent(t *testing.T, h *harness, inbox *Inbox, text string) {
	t.Helper()
	if got := inbox.Pending(); !slices.Equal(got, []string{text}) || len(inbox.send()) != 1 {
		t.Fatalf("pending %q", got)
	}
	rec := takeRecords(t, h)
	if len(rec) != 1 || !slices.Equal(rec[0].Lines, []string{text}) {
		t.Fatalf("records %+v", rec)
	}
	if err := syscall.Kill(rec[0].PID, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("fake process %d still exists: %v", rec[0].PID, err)
	}
}

func TestBridgedCancelKeepsWrittenMessage(t *testing.T) {
	h := newBridgeHarness(t, "")
	inbox := withInbox(h)
	inbox.Push(item("queued"))
	ctx, cancel := context.WithCancel(context.Background())
	h.probe.onStart = func(string) { cancel() }
	h.params.Prompt, h.params.Interactive = script(claudecodetest.Turn{Text: "x", AwaitLines: 1}, probeTurn(10_000, 0)), true
	if _, err := h.run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	assertWaitingUnsent(t, h, inbox, "queued")
}

func TestBridgedCrashKeepsWrittenMessage(t *testing.T) {
	h := newBridgeHarness(t, "")
	inbox := withInbox(h)
	inbox.Push(item("queued"))
	_, err := chat(t, h, claudecodetest.Prompt(claudecodetest.Script{NoResult: true, ExitCode: 1, Turns: []claudecodetest.Turn{{Text: "x", AwaitLines: 1}}}))
	if err == nil || !strings.Contains(err.Error(), "exited without a result") {
		t.Fatalf("err %v", err)
	}
	if cc := h.params.Conversation.ClaudeCode; cc != nil {
		t.Fatalf("session %+v kept although Claude Code took nothing", cc)
	}
	assertWaitingUnsent(t, h, inbox, "queued")
}

// A crash after completed turns leaves them in Claude Code's session: the session is kept
// with every recorded message counted as seen, and the next turn resumes without a transcript.
func TestBridgedCrashAfterTurnsKeepsSession(t *testing.T) {
	h := newBridgeHarness(t, "")
	inbox := withInbox(h)
	second := script(claudecodetest.Turn{Text: "two", AwaitLines: 2})
	third := claudecodetest.Prompt(claudecodetest.Script{NoResult: true, ExitCode: 1, Turns: []claudecodetest.Turn{{Text: "three", AwaitLines: 3}}})
	pushOnText(h, inbox, "one", second)
	pushOnText(h, inbox, "two", third)
	pushOnText(h, inbox, "three", "left")
	prompt := script(claudecodetest.Turn{Text: "one", AwaitLines: 1})
	_, err := chat(t, h, prompt)
	if err == nil || !strings.Contains(err.Error(), "exited without a result") {
		t.Fatalf("err %v", err)
	}
	cc := h.params.Conversation.ClaudeCode
	want := []string{"user:" + prompt, "assistant:one", "user:" + second, "assistant:two", "user:" + third, "assistant:" + errorPrefix + err.Error()}
	if got := transcript(h); !slices.Equal(got, want) || cc == nil || cc.Seen != len(want) {
		t.Fatalf("conversation %q session %+v", got, cc)
	}
	if got := inbox.Pending(); !slices.Equal(got, []string{"left"}) || len(inbox.send()) != 1 {
		t.Fatalf("pending %q", got)
	}
	if rec := takeRecords(t, h); len(rec) != 1 || rec[0].Flag("--session-id") != cc.ID || !slices.Equal(rec[0].Lines, []string{second, third, "left"}) {
		t.Fatalf("records %+v", rec)
	}
	inbox.Take()
	next := script(claudecodetest.Turn{Text: "four"})
	if text, err := chat(t, h, next); err != nil || text != "four" {
		t.Fatalf("%q %v", text, err)
	}
	if rec := takeRecords(t, h); len(rec) != 1 || rec[0].Flag("--resume") != cc.ID || rec[0].Prompt != next || h.params.Conversation.ClaudeCode.Seen != len(want)+2 {
		t.Fatalf("records %+v", rec)
	}
}

func TestBridgedResumeFallbackWritesQueued(t *testing.T) {
	h := newBridgeHarness(t, "")
	if _, err := chat(t, h, script(claudecodetest.Turn{Text: "one"})); err != nil {
		t.Fatal(err)
	}
	old := h.params.Conversation.ClaudeCode.ID
	takeRecords(t, h)
	if err := os.Remove(claudecodetest.SessionPath(os.Getenv("HOME"), old)); err != nil {
		t.Fatal(err)
	}
	inbox := withInbox(h)
	queued := script(claudecodetest.Turn{Text: "three"})
	inbox.Push(item(queued))
	prompt := script(claudecodetest.Turn{Text: "two"})
	if text, err := chat(t, h, prompt); err != nil || text != "three" {
		t.Fatalf("%q %v", text, err)
	}
	cc := h.params.Conversation.ClaudeCode
	var started []claudecodetest.Record
	for _, r := range takeRecords(t, h) {
		if r.Flag("--session-id") == cc.ID {
			started = append(started, r)
		}
	}
	if len(started) != 1 || !slices.Equal(started[0].Lines, []string{queued}) || len(inbox.Pending()) != 0 {
		t.Fatalf("new session %+v, pending %q", started, inbox.Pending())
	}
	if got := transcript(h); !slices.Equal(got[2:], []string{"user:" + prompt, "assistant:two", "user:" + queued, "assistant:three"}) || cc.Seen != 6 {
		t.Fatalf("conversation %q seen %d", got, cc.Seen)
	}
	if got := eventTexts(h.eventsCopy(), EventUserMessage); !slices.Equal(got, []string{queued}) {
		t.Fatalf("deliveries %q", got)
	}
}
