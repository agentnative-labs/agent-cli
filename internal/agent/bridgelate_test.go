package agent

import (
	"slices"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/claudecodetest"
)

// unconfirmedWait mirrors the driver's bound on waiting for Claude Code while idle.
const unconfirmedWait = 5 * time.Second

// An interrupt Claude Code acts on only after the turn it was sent for ended normally still
// counts as requested when it ends the next turn. The first turn waits for the queued line and
// the request, so the request is sent while that turn still runs.
func TestBridgedInterruptLandsOnNextTurn(t *testing.T) {
	h := newBridgeHarness(t, "")
	inbox := withInbox(h)
	sink := h.params.Sink
	h.params.Sink = func(ev Event) {
		sink(ev)
		if ev.Kind == EventTextDelta && ev.Text == "first" {
			steer(t, inbox, "queued")
		}
	}
	prompt := claudecodetest.Prompt(claudecodetest.Script{LateInterrupt: true, Turns: []claudecodetest.Turn{{Text: "first", AwaitLines: 2}}})
	if text, err := chat(t, h, prompt); err != nil || text != "first" {
		t.Fatalf("%q %v", text, err)
	}
	if got, want := transcript(h), []string{"user:" + prompt, "assistant:first", "user:queued"}; !slices.Equal(got, want) {
		t.Fatalf("conversation %q, want %q", got, want)
	}
	evs := h.eventsCopy()
	if countKind(evs, EventInterrupted) != 1 || !slices.Equal(eventTexts(evs, EventUserMessage), []string{"queued"}) || len(inbox.Pending()) != 0 {
		t.Fatalf("events %v, pending %q", h.kinds(), inbox.Pending())
	}
	if rec := takeRecords(t, h); len(rec) != 1 || rec[0].Interrupts != 1 || !slices.Equal(rec[0].Lines, []string{"queued"}) {
		t.Fatalf("records %+v", rec)
	}
}

// An interrupt Claude Code never answers does not hang the run. It waits the real bound,
// since the driver's timers are deliberately not adjustable.
func TestBridgedUnansweredInterrupt(t *testing.T) {
	h := newBridgeHarness(t, "")
	inbox := withInbox(h)
	queued := script(claudecodetest.Turn{Text: "steered"})
	steerOnStart(t, h, inbox, 1, queued)
	prompt := claudecodetest.Prompt(claudecodetest.Script{LateInterrupt: true, Turns: []claudecodetest.Turn{probeTurn(100, 1), {Text: "never"}}})
	start := time.Now()
	if text, err := chat(t, h, prompt); err != nil || text != "steered" {
		t.Fatalf("%q %v", text, err)
	}
	if elapsed := time.Since(start); elapsed < unconfirmedWait {
		t.Fatalf("finished after %v while the interrupt was unanswered", elapsed)
	}
	evs := h.eventsCopy()
	if countKind(evs, EventInterrupted) != 0 || !slices.Equal(eventTexts(evs, EventUserMessage), []string{queued}) || len(inbox.Pending()) != 0 {
		t.Fatalf("events %v, pending %q", h.kinds(), inbox.Pending())
	}
	if rec := takeRecords(t, h); len(rec) != 1 || rec[0].Interrupts != 1 {
		t.Fatalf("records %+v", rec)
	}
}

// A line given up on is still delivered, once, when Claude Code takes it up after stdin closed.
func TestBridgedLateTakeUpAfterGiveUp(t *testing.T) {
	h := newBridgeHarness(t, "")
	inbox := withInbox(h)
	queued := script(claudecodetest.Turn{Text: "late reply"})
	pushOnText(h, inbox, "only", queued)
	prompt := claudecodetest.Prompt(claudecodetest.Script{LateTakeUp: true, Turns: []claudecodetest.Turn{{Text: "only", AwaitLines: 1}}})
	start := time.Now()
	if text, err := chat(t, h, prompt); err != nil || text != "late reply" {
		t.Fatalf("%q %v", text, err)
	}
	if elapsed := time.Since(start); elapsed < unconfirmedWait {
		t.Fatalf("gave up after %v", elapsed)
	}
	if got, want := transcript(h), []string{"user:" + prompt, "assistant:only", "user:" + queued, "assistant:late reply"}; !slices.Equal(got, want) {
		t.Fatalf("conversation %q, want %q", got, want)
	}
	if got := eventTexts(h.eventsCopy(), EventUserMessage); !slices.Equal(got, []string{queued}) || len(inbox.Pending()) != 0 {
		t.Fatalf("deliveries %q, pending %q", got, inbox.Pending())
	}
	if rec := takeRecords(t, h); len(rec) != 1 || !slices.Equal(rec[0].Lines, []string{queued}) || !rec[0].StdinClosed {
		t.Fatalf("records %+v", rec)
	}
}
