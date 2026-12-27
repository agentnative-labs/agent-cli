package agent

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/claudecodetest"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

var clockStart = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// tickingClock moves one second per reading, so every stamp is distinct and ordered.
func tickingClock() func() time.Time {
	var mu sync.Mutex
	now := clockStart
	return func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(time.Second)
		return now
	}
}

// assertTimes checks that every message but the system message is stamped later than the
// one before it, which the ticking clock makes the exact order.
func assertTimes(t *testing.T, msgs []llm.Message) {
	t.Helper()
	last := clockStart
	for i, m := range msgs {
		if m.Role == llm.RoleSystem {
			continue
		}
		if !m.Time.After(last) {
			t.Errorf("message %d (%s %q) at %v, the one before at %v", i, m.Role, m.Content, m.Time, last)
		}
		last = m.Time
	}
}

func TestLoopStampsMessages(t *testing.T) {
	h := newHarness(t, 10, llmtest.ToolReply(probeCall("c1", "p1", 0)), llmtest.TextReply("steered"), llmtest.TextReply("done"))
	h.params.Now = tickingClock()
	inbox := withInbox(h)
	h.probe.onStart = func(string) { inbox.Push(item("queued")) }
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	msgs := h.params.Conversation.Messages
	// system, prompt, call, result, queued message, answer
	if len(msgs) != 6 {
		t.Fatalf("conversation %+v", msgs)
	}
	assertTimes(t, msgs)
}

// Parallel results are stored in call order, each with the time its own call returned.
func TestLoopStampsParallelResults(t *testing.T) {
	h := newHarness(t, 10, llmtest.ToolReply(probeCall("c1", "slow", 0), probeCall("c2", "fast", 0)), llmtest.TextReply("done"))
	// The clock is read for the prompt, the model's calls and then each returned result,
	// so the third reading is the fast call's stamp while the slow call is still held.
	const firstResultReading = 3
	tick, fastStamped := tickingClock(), make(chan struct{})
	var readings atomic.Int32
	h.params.Now = func() time.Time {
		now := tick()
		if readings.Add(1) == firstResultReading {
			close(fastStamped)
		}
		return now
	}
	h.probe.onStart = func(id string) {
		if id == "slow" {
			<-fastStamped
		}
	}
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	msgs := h.params.Conversation.Messages
	slow, fast := msgs[3], msgs[4]
	if slow.ToolCallID != "c1" || !fast.Time.Before(slow.Time) || !fast.Time.After(msgs[2].Time) {
		t.Fatalf("slow %v fast %v call %v", slow.Time, fast.Time, msgs[2].Time)
	}
}

func TestBridgeStampsMessages(t *testing.T) {
	h := newBridgeHarness(t, "")
	h.params.Now = tickingClock()
	inbox := withInbox(h)
	queued := script(claudecodetest.Turn{Text: "second"})
	pushOnText(h, inbox, "first", queued)
	if _, err := chat(t, h, script(claudecodetest.Turn{Text: "first", AwaitLines: 1})); err != nil {
		t.Fatal(err)
	}
	msgs := h.params.Conversation.Messages
	if len(msgs) != 4 || msgs[2].Content != queued {
		t.Fatalf("conversation %q", transcript(h))
	}
	assertTimes(t, msgs)
}

// A message steered into a running tool call is stored before the turn's only answer.
func TestBridgeStampsSteeredMessage(t *testing.T) {
	h := newBridgeHarness(t, "")
	h.params.Now = tickingClock()
	inbox := withInbox(h)
	queued := script(claudecodetest.Turn{Text: "steered"})
	h.probe.onStart = func(string) {
		inbox.Push(item(queued))
		waitLines(t, h.dir, 1)
	}
	if _, err := chat(t, h, script(probeTurn(0, 1), claudecodetest.Turn{Text: "never"})); err != nil {
		t.Fatal(err)
	}
	if msgs := h.params.Conversation.Messages; len(msgs) != 3 {
		t.Fatalf("conversation %q", transcript(h))
	}
	assertTimes(t, h.params.Conversation.Messages)
}

func TestBridgeStampsFailedAndCancelledTurns(t *testing.T) {
	h := newBridgeHarness(t, "")
	h.params.Now = tickingClock()
	if _, err := chat(t, h, claudecodetest.Prompt(claudecodetest.Script{Result: &claudecodetest.Result{Subtype: "error_during_execution", IsError: true, Text: "boom"}})); err == nil {
		t.Fatal("no error")
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.probe.onStart = func(string) { cancel() }
	h.params.Prompt = script(probeTurn(10_000, 0))
	if _, err := h.run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	if msgs := h.params.Conversation.Messages; len(msgs) != 4 || msgs[3].Content != cancelledResult {
		t.Fatalf("conversation %q", transcript(h))
	}
	assertTimes(t, h.params.Conversation.Messages)
}
