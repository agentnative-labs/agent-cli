package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/guard"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

func TestMultiStep(t *testing.T) {
	h := newHarness(t, 10,
		llmtest.ToolReply(llmtest.Call("c1", tool.ReadName, `{"path":"notes.txt"}`)),
		llmtest.TextReply("all done"),
	)
	if err := os.WriteFile(filepath.Join(h.dir, "notes.txt"), []byte("secret plan\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.dir, agentsFile), []byte("use tabs"), 0o644); err != nil {
		t.Fatal(err)
	}
	text, err := h.run(context.Background())
	if err != nil || text != "all done" {
		t.Fatalf("text %q err %v", text, err)
	}
	reqs := h.srv.Requests()
	if len(reqs) != 2 {
		t.Fatalf("requests %d", len(reqs))
	}
	sys := reqs[0].Messages[0]
	if sys.Role != llm.RoleSystem || !strings.Contains(sys.Content, "test prompt") || !strings.Contains(sys.Content, h.dir) || !strings.Contains(sys.Content, "use tabs") {
		t.Fatalf("system prompt %q", sys.Content)
	}
	if len(reqs[0].Tools) != 4 {
		t.Fatalf("tools %d", len(reqs[0].Tools))
	}
	msgs := reqs[1].Messages
	if len(msgs) != 4 || msgs[2].ToolCalls[0].ID != "c1" || msgs[3].ToolCallID != "c1" || !strings.Contains(msgs[3].Content, "secret plan") {
		t.Fatalf("second request messages %+v", msgs)
	}
	if n := len(h.params.Conversation.Messages); n != 5 {
		t.Fatalf("conversation has %d messages", n)
	}

	want := []EventKind{EventRunStarted, EventWaiting, EventStreamingStarted, EventToolStarted, EventToolFinished,
		EventWaiting, EventStreamingStarted, EventTextDelta, EventRunFinished}
	if got := h.kinds(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("events %v\nwant %v", got, want)
	}
	for _, ev := range h.events {
		if ev.RunID == "" || ev.Agent != "tester" || ev.Time.IsZero() {
			t.Fatalf("event missing identity: %+v", ev)
		}
		if ev.Kind == EventToolStarted && (ev.CallID != "c1" || ev.Tool != tool.ReadName || ev.Summary != "notes.txt") {
			t.Fatalf("tool started %+v", ev)
		}
	}
}

func TestResultsInCallOrder(t *testing.T) {
	h := newHarness(t, 10,
		llmtest.ToolReply(probeCall("c1", "slow", 200), probeCall("c2", "fast", 0)),
		llmtest.TextReply("ok"),
	)
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(h.probe.finished) != "[fast slow]" {
		t.Fatalf("finish order %v, want fast first", h.probe.finished)
	}
	msgs := toolMessages(t, h.srv.Requests()[1])
	if len(msgs) != 2 || msgs[0].ToolCallID != "c1" || msgs[0].Content != "probe slow" || msgs[1].ToolCallID != "c2" {
		t.Fatalf("tool messages %+v", msgs)
	}
}

func TestSequentialWhenWriting(t *testing.T) {
	h := newHarness(t, 10,
		llmtest.ToolReply(
			probeCall("c1", "first", 100),
			llmtest.Call("c2", tool.WriteName, `{"path":"out.txt","content":"x"}`),
			probeCall("c3", "third", 0),
		),
		llmtest.TextReply("ok"),
	)
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.probe.peak != 1 || fmt.Sprint(h.probe.finished) != "[first third]" {
		t.Fatalf("peak %d order %v", h.probe.peak, h.probe.finished)
	}
	var order []string
	for _, ev := range h.events {
		if ev.Kind == EventToolStarted || ev.Kind == EventToolFinished {
			order = append(order, string(ev.Kind)+":"+ev.CallID)
		}
	}
	want := "[tool_started:c1 tool_finished:c1 tool_started:c2 tool_finished:c2 tool_started:c3 tool_finished:c3]"
	if fmt.Sprint(order) != want {
		t.Fatalf("order %v", order)
	}
}

func TestBoundedConcurrency(t *testing.T) {
	var calls []llm.ToolCall
	for i := range 20 {
		calls = append(calls, probeCall(fmt.Sprintf("c%d", i), fmt.Sprint(i), 50))
	}
	h := newHarness(t, 10, llmtest.ToolReply(calls...), llmtest.TextReply("ok"))
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.probe.peak != maxParallelTools {
		t.Fatalf("peak concurrency %d, want %d", h.probe.peak, maxParallelTools)
	}
	msgs := toolMessages(t, h.srv.Requests()[1])
	if len(msgs) != len(calls) {
		t.Fatalf("%d tool messages, want %d", len(msgs), len(calls))
	}
	for i, m := range msgs {
		if m.ToolCallID != calls[i].ID {
			t.Fatalf("message %d is for %s", i, m.ToolCallID)
		}
	}
}

func TestMaxSteps(t *testing.T) {
	reply := llmtest.ToolReply(probeCall("c1", "x", 0))
	h := newHarness(t, 3, reply, reply, reply)
	_, err := h.run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "max_steps") || len(h.srv.Requests()) != 3 {
		t.Fatalf("err %v requests %d", err, len(h.srv.Requests()))
	}
	if kinds := h.kinds(); kinds[len(kinds)-1] != EventRunFinished || h.events[len(h.events)-1].Error == "" {
		t.Fatalf("last event %+v", h.events[len(h.events)-1])
	}
}

func TestInvalidArgumentsNotExecuted(t *testing.T) {
	h := newHarness(t, 10,
		llmtest.ToolReply(llmtest.Call("c1", probeName, `{"id":`), llmtest.Call("c2", probeName, `{"sleep_ms":1}`), llmtest.Call("c3", "bash", `{"command":"ls"}`)),
		llmtest.TextReply("ok"),
	)
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(h.probe.started) != 0 {
		t.Fatalf("probe ran: %v", h.probe.started)
	}
	msgs := toolMessages(t, h.srv.Requests()[1])
	wants := []string{"invalid arguments", "missing required field", "not available to this agent"}
	for i, want := range wants {
		if !strings.HasPrefix(msgs[i].Content, errorPrefix) || !strings.Contains(msgs[i].Content, want) {
			t.Fatalf("message %d: %q", i, msgs[i].Content)
		}
	}
}

func TestOutputCutOff(t *testing.T) {
	h := newHarness(t, 10, llmtest.SSE(llmtest.Text("partial"), llmtest.ToolCall(0, "c1", probeName, `{"id":`), llmtest.Finish(llm.FinishLength)))
	_, err := h.run(context.Background())
	if !errors.Is(err, ErrOutputCutOff) {
		t.Fatalf("err %v", err)
	}
	assertHistory(t, h.params.Conversation.Messages)
}

// A cut-off reply with only a tool call leaves no assistant message behind.
func TestOutputCutOffWithoutText(t *testing.T) {
	h := newHarness(t, 10, llmtest.SSE(llmtest.ToolCall(0, "c1", probeName, `{"id":`), llmtest.Finish(llm.FinishLength)))
	if _, err := h.run(context.Background()); !errors.Is(err, ErrOutputCutOff) {
		t.Fatalf("err %v", err)
	}
	followUp(t, h, 0)
	for _, m := range h.srv.Requests()[1].Messages {
		if m.Role == llm.RoleAssistant && m.Content == "" && len(m.ToolCalls) == 0 {
			t.Fatalf("empty assistant message sent: %+v", h.srv.Requests()[1].Messages)
		}
	}
}

func TestCancelDuringTools(t *testing.T) {
	cases := []struct {
		name  string
		calls []llm.ToolCall
	}{
		{"concurrent", func() []llm.ToolCall {
			var calls []llm.ToolCall
			for i := range 10 {
				calls = append(calls, probeCall(fmt.Sprintf("c%d", i), fmt.Sprint(i), 30000))
			}
			return calls
		}()},
		{"sequential", []llm.ToolCall{
			probeCall("c1", "block", 30000),
			llmtest.Call("c2", tool.WriteName, `{"path":"never.txt","content":"x"}`),
			probeCall("c3", "after", 0),
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, 10, llmtest.ToolReply(tc.calls...))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			h.probe.onStart = func(string) { cancel() }
			if _, err := h.run(ctx); !errors.Is(err, context.Canceled) {
				t.Fatalf("err %v", err)
			}
			if _, err := os.Stat(filepath.Join(h.dir, "never.txt")); err == nil {
				t.Fatal("write ran after cancellation")
			}
			kinds := h.kinds()
			if kinds[len(kinds)-1] != EventRunFinished {
				t.Fatalf("last event %v", kinds[len(kinds)-1])
			}
			followUp(t, h, len(tc.calls))
		})
	}
}

func TestCancelDuringStreaming(t *testing.T) {
	stall := func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(llmtest.Events(llmtest.Text("par"), llmtest.ToolCall(0, "c1", probeName, `{"id"`))))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}
	h := newHarness(t, 10, stall)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sink := h.params.Sink
	h.params.Sink = func(ev Event) {
		sink(ev)
		if ev.Kind == EventTextDelta {
			cancel()
		}
	}
	if _, err := h.run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	for _, m := range h.params.Conversation.Messages {
		if m.Role == llm.RoleAssistant {
			t.Fatal("incomplete assistant message was appended")
		}
	}
	h.params.Sink = sink
	followUp(t, h, 0)
}

func TestToolStartedInCallOrder(t *testing.T) {
	var calls []llm.ToolCall
	for i := range maxParallelTools {
		calls = append(calls, probeCall(fmt.Sprintf("c%d", i), fmt.Sprint(i), 0))
	}
	h := newHarness(t, 10, llmtest.ToolReply(calls...), llmtest.TextReply("ok"))
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	var started []string
	for _, ev := range h.events {
		switch ev.Kind {
		case EventToolStarted:
			started = append(started, ev.CallID)
		case EventToolFinished:
			if len(started) != len(calls) {
				t.Fatalf("tool_finished before all tool_started: %v", started)
			}
		}
	}
	for i, id := range started {
		if id != calls[i].ID {
			t.Fatalf("started order %v", started)
		}
	}
}

func TestDurationAlwaysEncoded(t *testing.T) {
	h := newHarness(t, 10, llmtest.ToolReply(probeCall("c1", "fast", 0)), llmtest.TextReply("ok"))
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	zero := int64(0)
	h.events = append(h.events, Event{Kind: EventToolFinished, DurationMS: &zero})
	for _, ev := range h.events {
		if ev.Kind != EventToolFinished && ev.Kind != EventRunFinished {
			continue
		}
		b, err := json.Marshal(ev)
		if err != nil || !strings.Contains(string(b), `"duration_ms":`) {
			t.Fatalf("%s: %s %v", ev.Kind, b, err)
		}
	}
}

func TestDefaultDefinition(t *testing.T) {
	def := builtinDefault
	if !guard.ValidAgentName(def.Name) || len(def.Tools) != len(baseTools) {
		t.Fatalf("%+v", def)
	}
}
