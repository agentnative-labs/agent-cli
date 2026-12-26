package tui

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/snapshot"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

func TestReviewedMovesBaseline(t *testing.T) {
	var c *tool.Changes
	h := newHarnessTweaked(t, Options{}, nil, func(p *agent.RunParams) {
		c = &tool.Changes{Store: &snapshot.Store{StateDir: t.TempDir()}, Root: p.Cwd}
		p.Tools = tool.NewRegistry(c)
	})
	ctx, path := context.Background(), filepath.Join(c.Root, "a.txt")
	writeFile(t, path, "1\n")
	base, err := c.Store.Take(ctx, c.Root)
	if err == nil {
		err = c.Store.SetBaseline(ctx, c.Root, base)
	}
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, "2\n")
	h.submit(commandReviewed)
	h.until("marked", func() bool { return slices.Contains(plainAll(h.printed), "marked 1 changed files as reviewed") })
	now, err := c.Store.Take(ctx, c.Root)
	if moved, _, _ := c.Store.Baseline(ctx, c.Root); err != nil || moved != now || moved == base {
		t.Fatalf("baseline %s, tree %s, base %s, %v", moved, now, base, err)
	}
	h.submit(commandReviewed)
	h.until("nothing", func() bool { return slices.Contains(plainAll(h.printed), reviewedNothing) })
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReviewedWithoutTracking(t *testing.T) {
	h := newHarness(t)
	h.submit(commandReviewed)
	h.until("warning", func() bool {
		return slices.Contains(plainAll(h.printed), warningPrefix+"review tracking is not available")
	})
}

func TestReviewGateNudgeIsNotUserText(t *testing.T) {
	r := NewReducer(newFakeClock().Now)
	nudge := "Unreviewed changes in 1 files: a.txt.\a"
	out := plainAll(r.Apply(event("p", "", testAgent, agent.EventUserMessage, text(nudge), func(e *agent.Event) { e.Source = agent.InboxFromReviewGate }), nil))
	if !slices.Contains(out, reviewGateLabel+"Unreviewed changes in 1 files: a.txt.") {
		t.Fatalf("lines %q", out)
	}
	for _, l := range out {
		if strings.HasPrefix(l, promptPrefix) {
			t.Fatalf("rendered as a user message: %q", out)
		}
	}
}

// A nudge Claude Code never took up must not start the next turn as the user's message.
func TestLeftoverNudgeIsDropped(t *testing.T) {
	h := newHarness(t, llmtest.TextReply("one"))
	h.submit("first")
	done := h.holdTurnDone()
	h.m.queue.held = append(h.m.queue.held, agent.InboxItem{Text: "Unreviewed changes", Source: agent.InboxFromReviewGate})
	h.send(done)
	h.until("turn end", h.idle)
	if n := len(h.srv.Requests()); n != 1 || h.m.input.Value() != "" {
		t.Fatalf("%d requests, input %q", n, h.m.input.Value())
	}
}
