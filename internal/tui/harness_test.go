package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const (
	slowName    = "slow"
	testAgent   = "tester"
	waitTimeout = 10 * time.Second
	longPath    = "a/very/long/path/that/does/not/fit/into/a/narrow/terminal.go"
)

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

// slowTool blocks until its context is cancelled, like a long shell command.
// A test can also end it early by closing release.
type slowTool struct{ started, release chan struct{} }

func (s slowTool) Name() string        { return slowName }
func (s slowTool) Description() string { return "blocks until cancelled" }
func (s slowTool) Schema() tool.Schema {
	return tool.Schema{Properties: map[string]tool.Property{tool.ArgPath: {Type: tool.TypeString}}}
}

func (s slowTool) Run(ctx context.Context, _ tool.Call) tool.Result {
	s.started <- struct{}{}
	select {
	case <-s.release:
		return tool.Result{Text: "released"}
	case <-ctx.Done():
		return tool.Result{Text: "cancelled", IsError: true}
	}
}

var (
	keyEnterMsg = tea.KeyPressMsg{Code: tea.KeyEnter}
	keyEscMsg   = tea.KeyPressMsg{Code: tea.KeyEscape}
	keyCtrlCMsg = tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	keyCtrlDMsg = tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl}
	keyCtrlJMsg = tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl}
	keyUpMsg    = tea.KeyPressMsg{Code: tea.KeyUp}
	keyDownMsg  = tea.KeyPressMsg{Code: tea.KeyDown}
	keyXMsg     = tea.KeyPressMsg{Code: 'x', Text: "x"}

	keyShiftEnterMsg = tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift}
)

// harness drives the model through Update on the test goroutine and runs commands
// in goroutines, feeding their messages back like the Bubble Tea runtime does.
type harness struct {
	t       *testing.T
	srv     *llmtest.Server
	m       *Model
	clock   *fakeClock
	slow    slowTool
	msgs    chan tea.Msg
	printed []string
	// prints counts calls of the print function, one per printLines write.
	prints int
	quit   bool
}

func newHarness(t *testing.T, script ...llmtest.Handler) *harness {
	t.Helper()
	return newHarnessWith(t, Options{Header: []string{"header"}}, nil, script...)
}

// newHarnessWith starts the model with opts on conv; a nil conv starts a new conversation.
func newHarnessWith(t *testing.T, opts Options, conv *agent.Conversation, script ...llmtest.Handler) *harness {
	t.Helper()
	return newHarnessTweaked(t, opts, conv, nil, script...)
}

// newHarnessTweaked is newHarnessWith with a change to the run parameters before the model starts.
func newHarnessTweaked(t *testing.T, opts Options, conv *agent.Conversation, tweak func(*agent.RunParams), script ...llmtest.Handler) *harness {
	t.Helper()
	h := &harness{t: t, srv: llmtest.New(t, script...), clock: newFakeClock(), slow: slowTool{started: make(chan struct{}, 4), release: make(chan struct{})}, msgs: make(chan tea.Msg, 256)}
	cfg := parseConfig(t, fmt.Sprintf("default_model: fake/model-x\nproviders:\n  fake:\n    base_url: %s\ncontext:\n  fake/model-x: 1000\n", h.srv.URL))
	params := agent.RunParams{
		Definition:   agent.Definition{Name: testAgent, Prompt: "test prompt", Tools: []string{slowName}},
		Conversation: conv,
		Tools:        tool.NewRegistry(h.slow),
		Config:       cfg,
		Client:       llm.NewClient(),
		Cwd:          t.TempDir(),
	}
	if tweak != nil {
		tweak(&params)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		h.m.guard.closeAndWait()
	})
	h.m = newModel(ctx, params, opts, h.clock.Now)
	h.m.print = func(s string) tea.Cmd {
		// The library loses a print made while the alternate screen is shown.
		if h.m.full.on() {
			t.Errorf("print while the full-screen view is shown: %q", s)
		}
		h.prints++
		h.printed = append(h.printed, strings.Split(s, "\n")...)
		return nil
	}
	h.exec(h.m.Init())
	return h
}

func (h *harness) send(msg tea.Msg) {
	_, cmd := h.m.Update(msg)
	h.exec(cmd)
}

func (h *harness) exec(cmd tea.Cmd) {
	if cmd != nil {
		go func() { h.msgs <- cmd() }()
	}
}

func (h *harness) handle(msg tea.Msg) {
	switch msg := msg.(type) {
	case nil:
	case tea.BatchMsg:
		for _, c := range msg {
			h.exec(c)
		}
	case tea.QuitMsg:
		h.quit = true
	default:
		// tea.Sequence yields an unexported slice of commands that must run in order.
		if v := reflect.ValueOf(msg); v.Kind() == reflect.Slice {
			for i := range v.Len() {
				if c, ok := v.Index(i).Interface().(tea.Cmd); ok && c != nil {
					h.handle(c())
				}
			}
			return
		}
		h.send(msg)
	}
}

func (h *harness) until(what string, cond func() bool) {
	h.t.Helper()
	deadline := time.After(waitTimeout)
	for !cond() {
		select {
		case msg := <-h.msgs:
			h.handle(msg)
		case <-deadline:
			h.t.Fatalf("timed out waiting for %s; printed %q", what, h.printed)
		}
	}
}

func (h *harness) idle() bool { return !h.m.running }

func (h *harness) submit(text string) {
	h.t.Helper()
	h.paste(text)
	h.send(keyEnterMsg)
}

// paste sends a paste and waits for the text to reach the input: a paste that has the
// shape of an absolute path, such as "/clear", is checked in a command first.
func (h *harness) paste(text string) {
	h.t.Helper()
	h.send(tea.PasteMsg{Content: text})
	h.settled()
}

func (h *harness) waitSlowTool() {
	h.t.Helper()
	h.until("the slow tool", func() bool { return len(h.slow.started) > 0 })
	<-h.slow.started
	// One more tick so the tool_started event is applied.
	h.until("tool status", func() bool {
		return strings.Contains(strings.Join(rowTexts(h.m.reducer, h.clock.Now(), 0), "\n"), slowName+": ")
	})
}

func (h *harness) wantPrinted(want ...string) {
	h.t.Helper()
	shown := plainAll(h.printed)
	for _, w := range want {
		if !slices.Contains(shown, plain(w)) {
			h.t.Fatalf("printed %q, missing %q", h.printed, w)
		}
	}
}

func (row listRow) plain() string {
	var b strings.Builder
	for _, g := range row.segs {
		b.WriteString(g.text)
	}
	return b.String()
}

// rowTexts is the plain text of the agent list rows.
func rowTexts(r *Reducer, now time.Time, width int) []string {
	rows := r.Rows(now, width)
	out := make([]string, len(rows))
	for i, row := range rows {
		out[i] = row.plain()
	}
	return out
}

func slowCall(id string) llmtest.Handler {
	return llmtest.ToolReply(llmtest.Call(id, slowName, `{"path":"`+longPath+`"}`))
}
