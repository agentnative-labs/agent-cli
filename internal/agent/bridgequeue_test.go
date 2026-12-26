package agent

import (
	"slices"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/claudecodetest"
	"github.com/agentnative-labs/agent-cli/internal/llm"
)

const flagReplay = "--replay-user-messages"

// waitLines waits until a fake in dir has received n user lines after its prompt.
func waitLines(t *testing.T, dir string, n int) {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		for _, r := range claudecodetest.Records(t, dir) {
			if len(r.Lines) >= n {
				return
			}
		}
	}
	t.Errorf("the fake never received %d lines", n)
}

// transcript is the conversation as role:content lines.
func transcript(h *harness) []string {
	var out []string
	for _, m := range h.params.Conversation.Messages {
		out = append(out, string(m.Role)+":"+m.Content)
	}
	return out
}

func countKind(evs []Event, kind EventKind) int {
	n := 0
	for _, ev := range evs {
		if ev.Kind == kind {
			n++
		}
	}
	return n
}

func eventTexts(evs []Event, kind EventKind) []string {
	var out []string
	for _, ev := range evs {
		if ev.Kind == kind {
			out = append(out, ev.Text)
		}
	}
	return out
}

// pushOnText pushes text to the inbox once the primary streams the delta at.
func pushOnText(h *harness, inbox *Inbox, at string, texts ...string) {
	sink := h.params.Sink
	h.params.Sink = func(ev Event) {
		sink(ev)
		if ev.Kind == EventTextDelta && ev.Text == at {
			for _, s := range texts {
				inbox.Push(item(s))
			}
		}
	}
}

func probeTurn(sleepMS, await int) claudecodetest.Turn {
	return claudecodetest.Turn{Calls: []claudecodetest.Call{ccCall(probeName, probeArgs{ID: "p", SleepMS: sleepMS})}, AwaitLines: await}
}

func TestBridgedQueuedDuringToolCall(t *testing.T) {
	h := newBridgeHarness(t, "")
	inbox := withInbox(h)
	queued := script(claudecodetest.Turn{Text: "steered"})
	var pendingWhileWritten []string
	h.probe.onStart = func(string) {
		inbox.Push(item(queued))
		waitLines(t, h.dir, 1)
		pendingWhileWritten = inbox.Pending()
	}
	prompt := script(probeTurn(0, 1), claudecodetest.Turn{Text: "never"})
	if text, err := chat(t, h, prompt); err != nil || text != "steered" {
		t.Fatalf("%q %v", text, err)
	}
	if !slices.Equal(pendingWhileWritten, []string{queued}) {
		t.Fatalf("a written message left the inbox before its delivery: %q", pendingWhileWritten)
	}
	if got, want := transcript(h), []string{"user:" + prompt, "user:" + queued, "assistant:steered"}; !slices.Equal(got, want) {
		t.Fatalf("conversation %q, want %q", got, want)
	}
	evs := h.eventsCopy()
	finished, delivered := eventIndex(evs, 0, EventToolFinished), eventIndex(evs, 0, EventUserMessage)
	if finished < 0 || delivered < finished || evs[delivered].Text != queued || evs[delivered].Source != InboxFromUser || countKind(evs, EventUserMessage) != 1 {
		t.Fatalf("delivery event %d after tool %d: %+v", delivered, finished, evs)
	}
	// One turn: the init's request and the one after the tool result.
	if n := countKind(evs, EventWaiting); n != 2 {
		t.Fatalf("%d waiting events", n)
	}
	rec := takeRecords(t, h)
	if len(rec) != 1 || !slices.Contains(rec[0].Args, flagReplay) || !slices.Equal(rec[0].Lines, []string{queued}) || !rec[0].StdinClosed {
		t.Fatalf("records %+v", rec)
	}
	if len(inbox.Pending()) != 0 || inbox.Push(item("late")) {
		t.Fatal("the finished run left the inbox open or not empty")
	}
}

func TestBridgedQueuedWhileStreaming(t *testing.T) {
	h := newBridgeHarness(t, "")
	inbox := withInbox(h)
	queued := script(claudecodetest.Turn{Text: "second"})
	pushOnText(h, inbox, "first", queued)
	prompt := claudecodetest.Prompt(claudecodetest.Script{Version: "2.0.9", Turns: []claudecodetest.Turn{{Text: "first", AwaitLines: 1}}})
	if text, err := chat(t, h, prompt); err != nil || text != "second" {
		t.Fatalf("%q %v", text, err)
	}
	if got, want := transcript(h), []string{"user:" + prompt, "assistant:first", "user:" + queued, "assistant:second"}; !slices.Equal(got, want) {
		t.Fatalf("conversation %q, want %q", got, want)
	}
	evs := h.eventsCopy()
	if w, u, warn := countKind(evs, EventWaiting), countKind(evs, EventUsage), countKind(evs, EventWarning); w != 2 || u != 2 || warn != 1 {
		t.Fatalf("waiting %d usage %d warnings %d, want 2, 2 and 1", w, u, warn)
	}
	cc := h.params.Conversation.ClaudeCode
	if rec := takeRecords(t, h); len(rec) != 1 || cc == nil || cc.Seen != 4 {
		t.Fatalf("%d processes, session %+v", len(rec), cc)
	}
	next := script(claudecodetest.Turn{Text: "third"})
	if text, err := chat(t, h, next); err != nil || text != "third" {
		t.Fatalf("%q %v", text, err)
	}
	if rec := takeRecords(t, h); len(rec) != 1 || rec[0].Flag("--resume") != cc.ID || rec[0].Prompt != next || h.params.Conversation.ClaudeCode.Seen != 6 {
		t.Fatalf("following turn %+v", rec)
	}
}

func TestBridgedQueuedMessagesMerge(t *testing.T) {
	h := newBridgeHarness(t, "")
	inbox := withInbox(h)
	second := script(claudecodetest.Turn{Text: "merged"})
	h.probe.onStart = func(string) {
		inbox.Push(item("first steer"))
		inbox.Push(item(second))
	}
	prompt := script(probeTurn(0, 2), claudecodetest.Turn{Text: "never"})
	if text, err := chat(t, h, prompt); err != nil || text != "merged" {
		t.Fatalf("%q %v", text, err)
	}
	if got, want := transcript(h), []string{"user:" + prompt, "user:first steer", "user:" + second, "assistant:merged"}; !slices.Equal(got, want) {
		t.Fatalf("conversation %q, want %q", got, want)
	}
	if got := eventTexts(h.eventsCopy(), EventUserMessage); !slices.Equal(got, []string{"first steer", second}) {
		t.Fatalf("deliveries %q", got)
	}
}

func TestBridgedLateCompletion(t *testing.T) {
	h := newBridgeHarness(t, "")
	inbox := withInbox(h)
	queued := script(claudecodetest.Turn{Text: "done late"})
	h.probe.onStart = func(string) { inbox.Push(item(queued)) }
	start := time.Now()
	prompt := claudecodetest.Prompt(claudecodetest.Script{LateCompletion: true, Turns: []claudecodetest.Turn{probeTurn(0, 1)}})
	if text, err := chat(t, h, prompt); err != nil || text != "done late" {
		t.Fatalf("%q %v", text, err)
	}
	if elapsed := time.Since(start); elapsed >= 5*time.Second {
		t.Fatalf("the run waited %v for a confirmation that came", elapsed)
	}
	if len(inbox.Pending()) != 0 || inbox.Push(item("late")) {
		t.Fatal("the run did not finish with an empty, closed inbox")
	}
}

// A message Claude Code never takes up does not hang the run; it is left waiting for the caller.
func TestBridgedUnconfirmedLine(t *testing.T) {
	h := newBridgeHarness(t, "")
	inbox := withInbox(h)
	pushOnText(h, inbox, "only", "never taken")
	start := time.Now()
	prompt := claudecodetest.Prompt(claudecodetest.Script{IgnoreLines: true, Turns: []claudecodetest.Turn{{Text: "only", AwaitLines: 1}}})
	if text, err := chat(t, h, prompt); err != nil || text != "only" {
		t.Fatalf("%q %v", text, err)
	}
	if elapsed := time.Since(start); elapsed < 5*time.Second {
		t.Fatalf("gave up after %v", elapsed)
	}
	if got := inbox.Pending(); !slices.Equal(got, []string{"never taken"}) || len(inbox.send()) != 1 {
		t.Fatalf("the unconfirmed message is not waiting unsent: %q", got)
	}
	if got := transcript(h); len(got) != 2 || got[1] != string(llm.RoleAssistant)+":only" || countKind(h.eventsCopy(), EventUserMessage) != 0 {
		t.Fatalf("conversation %q", got)
	}
}
