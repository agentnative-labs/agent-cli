package tui

import (
	"slices"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/clipboard"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

// wantPrintedPart fails unless a printed line contains part.
func (h *harness) wantPrintedPart(part string) {
	h.t.Helper()
	if !slices.ContainsFunc(plainAll(h.printed), func(l string) bool { return strings.Contains(l, part) }) {
		h.t.Fatalf("printed %q, missing %q", h.printed, part)
	}
}

func TestCompletionTab(t *testing.T) {
	h, _ := agentHarness(t)
	h.typeText("/he")
	h.send(keyTabMsg)
	if got := h.m.input.Value(); got != commandHelp {
		t.Fatalf("tab on /he gave %q", got)
	}
	h.m.input.Reset()
	h.typeText("/ag")
	h.send(keyTabMsg)
	if got := h.m.input.Value(); got != commandAgent+" " {
		t.Fatalf("tab on /ag gave %q", got)
	}
	if got := menuLabels(h); !slices.Equal(got, []string{"default", "reviewer", "writer"}) {
		t.Fatalf("names after tab %q", got)
	}
	h.typeText("re")
	h.send(keyTabMsg)
	if got := h.m.input.Value(); got != commandAgent+" reviewer" || len(h.printed) != 1 {
		t.Fatalf("tab on a name gave %q, printed %q", got, h.printed)
	}
}

func TestCompletionEnterRunsSelected(t *testing.T) {
	h, _ := agentHarness(t)
	h.typeText("/he")
	h.send(keyEnterMsg)
	h.wantPrintedPart(helpShowHelp)
	if h.m.input.Value() != "" {
		t.Fatalf("input %q after /help", h.m.input.Value())
	}
	h.typeText(commandAgent + " re")
	h.send(keyEnterMsg)
	h.wantPrinted("agent: reviewer")
	if h.m.params.Definition.Name != "reviewer" || h.m.running {
		t.Fatalf("agent %q running %v", h.m.params.Definition.Name, h.m.running)
	}
	h.typeText("/ag")
	h.send(keyEnterMsg)
	h.wantPrintedPart(agentCurrentMark + "reviewer")
	h.typeText(commandClear)
	h.send(keyEnterMsg)
	h.wantPrinted(clearedNotice)
	if len(h.srv.Requests()) != 0 {
		t.Fatalf("a command reached the model: %d requests", len(h.srv.Requests()))
	}
}

func TestCompletionEnterUsesMovedSelection(t *testing.T) {
	h, _ := agentHarness(t)
	h.typeText(commandAgent + " ")
	h.send(keyEnterMsg)
	h.wantPrintedPart(agentCurrentMark + agent.DefaultName)
	h.typeText(commandAgent + " ")
	h.send(keyDownMsg)
	h.send(keyEnterMsg)
	h.wantPrinted("agent: reviewer")
	if h.m.params.Definition.Name != "reviewer" {
		t.Fatalf("agent %q", h.m.params.Definition.Name)
	}
	// The third command is /agent, whose listing now marks reviewer.
	printed := len(h.printed)
	h.typeText(commandPrefix)
	h.send(keyDownMsg)
	h.send(keyDownMsg)
	h.send(keyEnterMsg)
	if listed := strings.Join(plainAll(h.printed[printed:]), "\n"); commandTable[2].name != commandAgent || !strings.Contains(listed, agentCurrentMark+"reviewer") {
		t.Fatalf("enter after two downs printed %q", listed)
	}
}

func TestCompletionEnterSkillSelection(t *testing.T) {
	h, l := skillHarness(t, llmtest.TextReply("ok"))
	h.typeText(commandSkill)
	h.send(keyEnterMsg)
	h.wantPrinted(warningPrefix + skillNoName)
	h.m.input.Reset()
	h.typeText(commandSkill)
	h.send(keyDownMsg)
	h.send(keyEnterMsg)
	h.until("turn end", func() bool { return len(h.srv.Requests()) == 1 && h.idle() })
	// The names are deploy, esc, review: one down selects esc.
	if got := lastUser(t, h.srv.Requests()[0], 0).Content; got != wantBlock("esc", skillPath(l.Cwd, "esc"), "ESC BODY") {
		t.Fatalf("sent %q", got)
	}
}

func TestCompletionEnterDuringTurn(t *testing.T) {
	h := newHarness(t, slowCall("c1"))
	h.submit("go")
	h.waitSlowTool()
	printed := len(h.printed)
	h.typeText("/cl")
	h.send(keyEnterMsg)
	if got := h.m.input.Value(); got != commandClear || !h.m.running || len(h.printed) != printed {
		t.Fatalf("input %q running %v printed %q", got, h.m.running, h.printed[printed:])
	}
	h.m.input.Reset()
	h.typeText("/he")
	h.send(keyEnterMsg)
	h.wantPrintedPart(helpShowHelp)
	if !h.m.running || h.m.input.Value() != "" {
		t.Fatalf("running %v input %q", h.m.running, h.m.input.Value())
	}
}

func TestCompletionEscClosesOnly(t *testing.T) {
	h := newHarness(t, slowCall("c1"))
	h.submit("go")
	h.waitSlowTool()
	h.typeText("/he")
	h.send(keyEscMsg)
	if !h.m.running || menuLabels(h) != nil || h.m.input.Value() != "/he" {
		t.Fatalf("esc: running %v menu %q input %q", h.m.running, menuLabels(h), h.m.input.Value())
	}
	h.typeText("l")
	if got := menuLabels(h); !slices.Equal(got, []string{commandHelp}) {
		t.Fatalf("menu did not reopen: %q", got)
	}
	h.send(keyEscMsg)
	h.send(keyEscMsg)
	h.until("the cancelled turn", h.idle)
}

func TestCompletionEscKeepsAttachment(t *testing.T) {
	clip := &fakeClipboard{imgs: []clipboard.Image{{Data: []byte("not an image")}}, gate: make(chan struct{})}
	h := attachHarness(t, clip, llmtest.TextReply("never"))
	h.typeText("/he")
	h.send(keyCtrlVMsg)
	h.send(keyEscMsg)
	if !h.m.attach.pending() || menuLabels(h) != nil {
		t.Fatalf("esc with the menu open: pending %v menu %q", h.m.attach.pending(), menuLabels(h))
	}
	h.send(keyEscMsg)
	if h.m.attach.pending() {
		t.Fatal("second esc kept the pending attachment")
	}
	close(clip.gate)
	h.settled()
}
