package main

import (
	"bufio"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

func TestRunJSONPlanUsage(t *testing.T) {
	state := signinEnv(t, oneChatGPT)
	f := newFakeAuthServer(t)
	s := f.signin(state, nil)
	if code := loginWith(nil, io.Discard, io.Discard, s); code != exitOK {
		t.Fatalf("login exit %d", code)
	}
	f.respHeaders = map[string]string{
		llm.HeaderPrimaryUsedPercent: "42", llm.HeaderPrimaryWindowMinutes: "300", llm.HeaderPrimaryResetAt: "1797935400",
		llm.HeaderSecondaryUsedPercent: "18", llm.HeaderSecondaryWindowMinutes: "10080",
	}
	reply := llmtest.Events(llmtest.RespTextDelta("m1", "plan answer"), llmtest.RespItemDone(llmtest.RespMessageItem("m1", "plan answer")), llmtest.RespCompleted(1, 1))
	f.responses = []string{reply, reply}
	code, out, errOut := runPlan(t, s, t.TempDir(), "--json", "hi")
	if code != exitOK {
		t.Fatalf("exit %d err %q", code, errOut)
	}
	var line string
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		var ev agent.Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err == nil && ev.Kind == agent.EventPlanUsage {
			line = sc.Text()
		}
	}
	want := `"provider":"plan","windows":[{"minutes":300,"used_percent":42,"resets_at":"`
	if !strings.Contains(line, want) || !strings.Contains(line, `{"minutes":10080,"used_percent":18}]`) {
		t.Fatalf("plan_usage line %q in %q", line, out)
	}

	code, out, errOut = runPlan(t, s, t.TempDir(), "hi")
	if code != exitOK || out != "plan answer\n" || strings.Contains(errOut, "10080") {
		t.Fatalf("plain run: exit %d out %q err %q", code, out, errOut)
	}
}
