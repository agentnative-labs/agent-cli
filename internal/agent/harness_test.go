package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/guard"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const probeName = "probe"

// probe records start and finish order and peak concurrency; it sleeps sleep_ms or until cancelled.
type probe struct {
	mu       sync.Mutex
	active   int
	peak     int
	started  []string
	finished []string
	onStart  func(id string)
}

type probeArgs struct {
	ID      string `json:"id"`
	SleepMS int    `json:"sleep_ms"`
}

func (p *probe) Name() string        { return probeName }
func (p *probe) Description() string { return "test probe" }
func (p *probe) Schema() tool.Schema {
	return tool.Schema{
		Properties: map[string]tool.Property{"id": {Type: tool.TypeString}, "sleep_ms": {Type: tool.TypeInteger}},
		Required:   []string{"id"},
	}
}

func (p *probe) Run(ctx context.Context, call tool.Call) tool.Result {
	var a probeArgs
	if err := json.Unmarshal(call.Args, &a); err != nil {
		return tool.Result{Text: err.Error(), IsError: true}
	}
	p.mu.Lock()
	p.active++
	p.peak = max(p.peak, p.active)
	p.started = append(p.started, a.ID)
	onStart := p.onStart
	p.mu.Unlock()
	if onStart != nil {
		onStart(a.ID)
	}
	res := tool.Result{Text: "probe " + a.ID}
	select {
	case <-time.After(time.Duration(a.SleepMS) * time.Millisecond):
	case <-ctx.Done():
		res = tool.Result{Text: "cancelled", IsError: true}
	}
	p.mu.Lock()
	p.active--
	p.finished = append(p.finished, a.ID)
	p.mu.Unlock()
	return res
}

// parseConfig loads src as a config file in a fresh directory.
func parseConfig(t *testing.T, src string) *config.Config {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

type harness struct {
	srv    *llmtest.Server
	dir    string
	probe  *probe
	params RunParams
	mu     sync.Mutex
	events []Event
}

func newHarness(t *testing.T, maxSteps int, script ...llmtest.Handler) *harness {
	t.Helper()
	h := &harness{srv: llmtest.New(t, script...), dir: t.TempDir(), probe: &probe{}}
	cfg := parseConfig(t, fmt.Sprintf("default_model: fake/model-x\nproviders:\n  fake:\n    base_url: %s\nlimits:\n  max_steps: %d\n", h.srv.URL, maxSteps))
	h.params = RunParams{
		Definition: Definition{
			Name:   "tester",
			Prompt: "test prompt",
			Tools:  []string{tool.ReadName, tool.WriteName, tool.EditName, probeName},
		},
		Conversation: &Conversation{},
		Prompt:       "do it",
		Tools: tool.NewRegistry(
			tool.Read{Cwd: h.dir}, tool.Write{Cwd: h.dir}, tool.Edit{Cwd: h.dir},
			tool.Bash{Cwd: h.dir, Guard: guard.Guard{Command: "/usr/bin/true", Timeout: time.Second}, Timeout: time.Second, MaxTimeout: time.Second},
			&tool.Outline{Cwd: h.dir},
			h.probe,
		),
		Config: cfg,
		Client: llm.NewClient(),
		Sink: func(ev Event) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.events = append(h.events, ev)
		},
		Cwd: h.dir,
	}
	return h
}

func (h *harness) run(ctx context.Context) (string, error) {
	return Run(ctx, h.params)
}

func (h *harness) kinds() []EventKind {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]EventKind, len(h.events))
	for i, ev := range h.events {
		out[i] = ev.Kind
	}
	return out
}

func probeCall(id, probeID string, sleepMS int) llm.ToolCall {
	return llmtest.Call(id, probeName, fmt.Sprintf(`{"id":%q,"sleep_ms":%d}`, probeID, sleepMS))
}

// toolMessages returns the tool message contents of the last request, keyed by call id.
func toolMessages(t *testing.T, req llmtest.Request) []llm.Message {
	t.Helper()
	var out []llm.Message
	for _, m := range req.Messages {
		if m.Role == llm.RoleTool {
			out = append(out, m)
		}
	}
	return out
}

// assertHistory checks that every assistant tool call id has exactly one tool message, before the next assistant turn.
func assertHistory(t *testing.T, msgs []llm.Message) {
	t.Helper()
	pending := map[string]int{}
	for _, m := range msgs {
		switch m.Role {
		case llm.RoleAssistant, llm.RoleUser:
			for id, n := range pending {
				if n != 1 {
					t.Fatalf("tool call %s has %d results", id, n)
				}
			}
			pending = map[string]int{}
			for _, c := range m.ToolCalls {
				pending[c.ID] = 0
			}
		case llm.RoleTool:
			if _, ok := pending[m.ToolCallID]; !ok {
				t.Fatalf("tool message for unknown call %s", m.ToolCallID)
			}
			pending[m.ToolCallID]++
		}
	}
	for id, n := range pending {
		if n != 1 {
			t.Fatalf("tool call %s has %d results", id, n)
		}
	}
}

// followUp runs another turn on the same conversation and checks the request history.
func followUp(t *testing.T, h *harness, wantToolMessages int) {
	t.Helper()
	h.srv.Enqueue(llmtest.TextReply("continued"))
	h.params.Prompt = "continue"
	text, err := h.run(context.Background())
	if err != nil || text != "continued" {
		t.Fatalf("follow-up: %q %v", text, err)
	}
	reqs := h.srv.Requests()
	last := reqs[len(reqs)-1]
	assertHistory(t, last.Messages)
	if n := len(toolMessages(t, last)); n != wantToolMessages {
		t.Fatalf("tool messages %d, want %d", n, wantToolMessages)
	}
	if last.Messages[0].Role != llm.RoleSystem || strings.Count(fmt.Sprint(last.Messages), "test prompt") != 1 {
		t.Fatal("system prompt missing or duplicated")
	}
}
