package agent

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/claudecodetest"
)

const (
	rateLimitMarker = "rate limit status"
	versionMarker   = "older than the tested version"
	oldVersion      = "2.0.9"
	statusWarning   = "allowed_warning"
	statusRejected  = "rejected"
	rateBoss        = "boss"
	rateHelper      = "alpha"
)

// newRateLimitHarness runs a bridged boss that may call the bridged helper, with one
// shared Loader as in a chat.
func newRateLimitHarness(t *testing.T) *harness {
	t.Helper()
	h := newBridgeHarness(t, "")
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeAtomic(t, path, fmt.Sprintf("default_model: claude/m\nproviders:\n  claude:\n    type: claude-code\n    command: %s\n", claudecodetest.Install(t)))
	writeFiles(t, h.dir, map[string]string{
		".agents/agents/boss.md":  "---\ndescription: boss\nmodel: claude/boss-model\ntools: agent(alpha)\n---\nboss",
		".agents/agents/alpha.md": "---\ndescription: helper\nmodel: claude/alpha-model\ntools: read\n---\nalpha",
	})
	h.params.Loader = &Loader{ConfigPath: path, Home: t.TempDir(), Cwd: h.dir}
	h.params.Definition = Definition{Name: rateBoss}
	return h
}

func (h *harness) warningsWith(marker string) int {
	n := 0
	for _, ev := range h.eventsCopy() {
		if ev.Kind == EventWarning && strings.Contains(ev.Text, marker) {
			n++
		}
	}
	return n
}

func rateScript(s claudecodetest.Script) string { return claudecodetest.Prompt(s) }

func TestBridgedRateLimitWarningRepeatsSilentUntilChanged(t *testing.T) {
	h := newRateLimitHarness(t)
	helper := rateScript(claudecodetest.Script{RateLimit: statusWarning, Turns: []claudecodetest.Turn{{Text: "helped"}}})
	delegating := rateScript(claudecodetest.Script{RateLimit: statusWarning, Turns: []claudecodetest.Turn{
		{Calls: []claudecodetest.Call{delegate(rateHelper, helper)}}, {Text: "one"},
	}})
	if _, err := chat(t, h, delegating); err != nil {
		t.Fatal(err)
	}
	if _, err := chat(t, h, rateScript(claudecodetest.Script{RateLimit: statusWarning, Turns: []claudecodetest.Turn{{Text: "two"}}})); err != nil {
		t.Fatal(err)
	}
	if got := h.warningsWith(rateLimitMarker); got != 1 {
		t.Fatalf("%d rate limit warnings after identical reports, want 1", got)
	}
	if _, err := chat(t, h, rateScript(claudecodetest.Script{RateLimit: statusRejected, Turns: []claudecodetest.Turn{{Text: "three"}}})); err != nil {
		t.Fatal(err)
	}
	if got := h.warningsWith(rateLimitMarker); got != 2 {
		t.Fatalf("%d rate limit warnings after a changed status, want 2", got)
	}
}

func TestBridgedRateLimitWarningShownAgainAfterFlipBack(t *testing.T) {
	h := newRateLimitHarness(t)
	for i, status := range []string{statusWarning, statusRejected, statusWarning} {
		if _, err := chat(t, h, rateScript(claudecodetest.Script{RateLimit: status, Turns: []claudecodetest.Turn{{Text: "ok"}}})); err != nil {
			t.Fatal(err)
		}
		if got := h.warningsWith(rateLimitMarker); got != i+1 {
			t.Fatalf("%d rate limit warnings after report %d (%s), want %d", got, i+1, status, i+1)
		}
	}
}

func TestBridgedOtherWarningsRepeat(t *testing.T) {
	h := newRateLimitHarness(t)
	for range 2 {
		if _, err := chat(t, h, rateScript(claudecodetest.Script{Version: oldVersion, Turns: []claudecodetest.Turn{{Text: "ok"}}})); err != nil {
			t.Fatal(err)
		}
	}
	if got := h.warningsWith(versionMarker); got != 2 {
		t.Fatalf("%d version warnings, want 2", got)
	}
}

func TestBridgedConcurrentSubagentsShowRateLimitOnce(t *testing.T) {
	h := newRateLimitHarness(t)
	helper := rateScript(claudecodetest.Script{RateLimit: statusWarning, Turns: []claudecodetest.Turn{{Text: "helped"}}})
	var calls []claudecodetest.Call
	for range maxBridgedSubagents {
		calls = append(calls, delegate(rateHelper, helper))
	}
	prompt := rateScript(claudecodetest.Script{RateLimit: statusWarning, Turns: []claudecodetest.Turn{{Parallel: true, Calls: calls}, {Text: "done"}}})
	if text, err := h.runPrompt(context.Background(), prompt); err != nil || text != "done" {
		t.Fatalf("%q %v", text, err)
	}
	if got := h.warningsWith(rateLimitMarker); got != 1 {
		t.Fatalf("%d rate limit warnings from concurrent subagents, want 1", got)
	}
}

func (h *harness) runPrompt(ctx context.Context, prompt string) (string, error) {
	h.params.Prompt = prompt
	return h.run(ctx)
}
