package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/claudecodetest"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

// TestBridgedAgentCallsReleaseSlots runs more failing and cancelled agent calls than
// the cap one after another; a leaked slot would block the call after the fourth.
func TestBridgedAgentCallsReleaseSlots(t *testing.T) {
	const wait = 10 * time.Second
	h := newBridgedParent(t, sub("alpha", "model-a"))
	n := maxBridgedSubagents + 1
	arrived := make(chan struct{}, n)
	stall := func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-r.Context().Done()
	}
	h.srv.Route(llmtest.ByModel("model-a"), slices.Repeat([]llmtest.Handler{stall}, n)...)
	slots := make(chan struct{}, maxBridgedSubagents)
	call := (&run{RunParams: h.params, allowed: map[string]bool{tool.AgentName: true}}).bridgedCall(slots)
	failing, _ := json.Marshal(map[string]string{tool.ArgAgent: "nobody", tool.ArgPrompt: "x"})
	stalling, _ := json.Marshal(map[string]string{tool.ArgAgent: "alpha", tool.ArgPrompt: "x"})
	for i := range n {
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		res := call(ctx, tool.AgentName, failing)
		cancel()
		if !strings.Contains(res.Text, "not callable") {
			t.Fatalf("failing call %d: %+v", i, res)
		}
	}
	for i := range n {
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			select {
			case <-arrived:
			case <-time.After(wait):
			}
			cancel()
		}()
		res := call(ctx, tool.AgentName, stalling)
		cancel()
		if !strings.Contains(res.Text, "subagent alpha failed") {
			t.Fatalf("cancelled call %d: %+v", i, res)
		}
	}
	if got := len(requestsFor(h, "model-a")); got != n || len(slots) != 0 {
		t.Fatalf("%d subagent requests, %d slots held", got, len(slots))
	}
}

func TestBridgedToolOutsideAgentToolsIsRefused(t *testing.T) {
	h := newBridgeHarness(t, "")
	h.params.Definition.Tools = []string{tool.ReadName}
	h.params.Prompt = script(
		claudecodetest.Turn{Calls: []claudecodetest.Call{ccCall(tool.WriteName, map[string]string{tool.ArgPath: "x.txt", tool.ArgContent: "written"})}},
		claudecodetest.Turn{Text: "done"},
	)
	if text, err := h.run(context.Background()); err != nil || text != "done" {
		t.Fatalf("%q %v", text, err)
	}
	if _, err := os.Stat(filepath.Join(h.dir, "x.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("write ran: %v", err)
	}
	if res := recordsFor(t, h, bridgedModel)[0].Results; len(res) != 1 || !strings.Contains(res[0], "not available") {
		t.Fatalf("results %q", res)
	}
}

// TestBridgedCancelledToolDuration checks that a tool cancelled mid-run reports the
// time it ran, in exactly one started and one finished event.
func TestBridgedCancelledToolDuration(t *testing.T) {
	const ran = 300 * time.Millisecond
	h := newBridgeHarness(t, "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.probe.onStart = func(string) { time.AfterFunc(ran, cancel) }
	h.params.Prompt = script(claudecodetest.Turn{Calls: []claudecodetest.Call{ccCall(probeName, probeArgs{ID: "p", SleepMS: 30_000})}}, claudecodetest.Turn{Text: "never"})
	if _, err := h.run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	var started, finished []Event
	for _, ev := range h.eventsCopy() {
		switch {
		case ev.Kind == EventToolStarted && ev.Tool == probeName:
			started = append(started, ev)
		case ev.Kind == EventToolFinished && ev.Tool == probeName:
			finished = append(finished, ev)
		}
	}
	if len(started) != 1 || len(finished) != 1 || finished[0].CallID != started[0].CallID || !finished[0].IsError ||
		finished[0].DurationMS == nil || *finished[0].DurationMS < ran.Milliseconds() {
		t.Fatalf("started %+v finished %+v", started, finished)
	}
}
