package agent

import (
	"context"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/claudecodetest"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

var planHeaders = map[string]string{
	llm.HeaderPrimaryUsedPercent:   "42",
	llm.HeaderPrimaryWindowMinutes: "300",
	llm.HeaderPrimaryResetAt:       "1797935400",
}

// planEvents returns the plan_usage events of the primary and of its subagents.
func (h *harness) planEvents() (primary, sub []Event) {
	for _, ev := range h.eventsCopy() {
		switch {
		case ev.Kind != EventPlanUsage:
		case ev.ParentRunID == "":
			primary = append(primary, ev)
		default:
			sub = append(sub, ev)
		}
	}
	return primary, sub
}

func assertPlanEvents(t *testing.T, h *harness, provider string, minutes int) {
	t.Helper()
	primary, sub := h.planEvents()
	if len(primary) == 0 || len(sub) == 0 {
		t.Fatalf("%d primary and %d subagent plan_usage events", len(primary), len(sub))
	}
	for _, ev := range append(primary, sub...) {
		if ev.Provider != provider || len(ev.Windows) != 1 || ev.Windows[0].Minutes != minutes {
			t.Fatalf("event %+v", ev)
		}
	}
	for _, ev := range h.eventsCopy() {
		if ev.Kind == EventRunStarted && ev.Provider != provider {
			t.Fatalf("run_started provider %q, want %q", ev.Provider, provider)
		}
	}
}

func TestPlanUsageOnResponsesLoop(t *testing.T) {
	h := newPlanHarness(t)
	parent := Definition{Name: parentName, Prompt: "test prompt", Callable: []string{"helper"}}
	helper := Definition{Name: "helper", Description: "helps", Prompt: "helper prompt", Model: "plan/gpt-sub"}
	h.params.Catalog = &Catalog{Agents: map[string]Definition{parentName: parent, "helper": helper}}
	h.params.Definition = parent
	h.srv.Route(llmtest.ByModel("gpt-sub"), llmtest.WithHeaders(planHeaders, llmtest.RespTextReply("sub done")))
	call := llmtest.RespItemDone(llmtest.RespCallItem("fc_c1", agentCall("c1", "helper", "task", "")))
	h.srv.Enqueue(llmtest.WithHeaders(planHeaders, llmtest.RespStream(call, llmtest.RespCompleted(1, 1))), llmtest.RespTextReply("all done"))
	if text, err := h.run(context.Background()); err != nil || text != "all done" {
		t.Fatalf("text %q err %v", text, err)
	}
	assertPlanEvents(t, h, "plan", 300)
}

func TestPlanUsageOnBridge(t *testing.T) {
	h := newRateLimitHarness(t)
	info := map[string]any{"status": "allowed", "unifiedWindows": map[string]any{"seven_day": map[string]any{"utilization": 0.1, "resetsAt": 1798383600}}}
	helper := rateScript(claudecodetest.Script{RateLimitInfo: info, Turns: []claudecodetest.Turn{{Text: "helped"}}})
	prompt := rateScript(claudecodetest.Script{RateLimitInfo: info, Turns: []claudecodetest.Turn{{Calls: []claudecodetest.Call{delegate(rateHelper, helper)}}, {Text: "done"}}})
	if text, err := h.runPrompt(context.Background(), prompt); err != nil || text != "done" {
		t.Fatalf("%q %v", text, err)
	}
	assertPlanEvents(t, h, "claude", 10080)
	if got := h.warningsWith(rateLimitMarker); got != 0 {
		t.Fatalf("%d rate limit warnings for status allowed", got)
	}
}
