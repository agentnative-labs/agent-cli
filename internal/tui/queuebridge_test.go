package tui

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/claudecodetest"
)

// newBridgedHarness runs the chat's primary through the fake claude.
func newBridgedHarness(t *testing.T) *harness {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	h := newHarnessWith(t, Options{}, nil)
	h.m.params.Config = parseConfig(t, fmt.Sprintf("default_model: claude/cc\nproviders:\n  claude:\n    type: claude-code\n    command: %s\n", claudecodetest.Install(t)))
	return h
}

func slowTurn(await int) claudecodetest.Turn {
	return claudecodetest.Turn{Calls: []claudecodetest.Call{{Name: slowName, Args: json.RawMessage(`{}`)}}, AwaitLines: await}
}

// queueDuringSlowTool submits first, waits for the slow tool and queues a message.
func queueDuringSlowTool(t *testing.T, h *harness, first, queued string) {
	t.Helper()
	h.submit(first)
	h.waitSlowTool()
	h.submit(queued)
	if h.m.input.Value() != "" || len(queuedView(h)) != 2 {
		t.Fatalf("not queued: input %q, view %q", h.m.input.Value(), queuedView(h))
	}
}

func TestBridgedQueueDeliveredInTurn(t *testing.T) {
	h := newBridgedHarness(t)
	first, queued := ccScript(slowTurn(1), claudecodetest.Turn{Text: "never"}), ccScript(claudecodetest.Turn{Text: "two"})
	queueDuringSlowTool(t, h, first, queued)
	close(h.slow.release)
	h.until("turn end", h.idle)
	h.inOrder("❯ "+first, "slow", "❯ "+queued, "● two")
	if h.m.turn != 1 || len(queuedView(h)) != 0 {
		t.Fatalf("turn %d, queued view %q", h.m.turn, queuedView(h))
	}
}

func TestBridgedSecondEnterInterrupts(t *testing.T) {
	h := newBridgedHarness(t)
	first, queued := ccScript(slowTurn(0), claudecodetest.Turn{Text: "never"}), ccScript(claudecodetest.Turn{Text: "now"})
	queueDuringSlowTool(t, h, first, queued)
	h.send(keyEnterMsg)
	h.until("turn end", h.idle)
	h.inOrder("❯ "+first, "❯ "+queued, "● now")
	if h.m.turn != 1 || slices.ContainsFunc(plainAll(h.printed), func(l string) bool { return l == "● never" }) {
		t.Fatalf("turn %d, printed %q", h.m.turn, h.printed)
	}
}

// A message Claude Code never takes up is sent as the next turn once the run gives up on it.
func TestBridgedUnconfirmedBecomesNextTurn(t *testing.T) {
	h := newBridgedHarness(t)
	cwd := h.m.params.Cwd
	first := claudecodetest.Prompt(claudecodetest.Script{IgnoreLines: true, Turns: []claudecodetest.Turn{slowTurn(1), {Text: "one"}}})
	queued := ccScript(claudecodetest.Turn{Text: "two"})
	queueDuringSlowTool(t, h, first, queued)
	close(h.slow.release)
	h.until("queued turn", func() bool { return h.idle() && h.m.turn == 2 })
	h.inOrder("● one", "❯ "+queued, "● two")
	if r := recordFor(t, cwd, queued); r.Flag("--resume") == "" {
		t.Fatalf("queued turn did not continue the session: %q", r.Args)
	}
}
