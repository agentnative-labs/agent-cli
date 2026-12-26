package tui

import (
	"slices"
	"testing"

	"charm.land/lipgloss/v2"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

func TestBannerRows(t *testing.T) {
	var want []string
	for _, row := range []string{"  ▄███▄  ", "▄▄█████▄▄", "  █▄█▄█  "} {
		want = append(want, styleAccent.Render(row))
	}
	got := bannerRows()
	if !slices.Equal(got, want) {
		t.Fatalf("rows %q, want %q", got, want)
	}
	for _, row := range got {
		if w := lipgloss.Width(row); w != 9 {
			t.Errorf("row %q is %d cells wide", row, w)
		}
	}
}

func TestBannerHeader(t *testing.T) {
	rows := bannerRows()
	hint := dim.Render(helpHint)
	for name, tc := range map[string]struct {
		opts Options
		want []string
	}{
		"four lines": {
			Options{Header: []string{"one", "two", "three", "four"}, Banner: true},
			[]string{"", rows[0] + bannerSpace + "one" + hint, rows[1] + bannerSpace + "two", rows[2] + bannerSpace + "three", "four", "", ""},
		},
		"one line": {
			Options{Header: []string{"one"}, Banner: true},
			[]string{"", rows[0] + bannerSpace + "one" + hint, rows[1], rows[2], "", ""},
		},
		"no banner": {
			Options{Header: []string{"one", "two"}},
			[]string{"one" + hint, "two"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarnessWith(t, tc.opts, nil)
			h.until("the header", func() bool { return h.m.printing == 0 })
			if !slices.Equal(h.printed, tc.want) || h.prints != 1 {
				t.Fatalf("%d prints %q, want %q", h.prints, h.printed, tc.want)
			}
		})
	}
}

func TestBannerGapPrecedesInitialPrompt(t *testing.T) {
	h := newHarnessWith(t, Options{Header: []string{"one"}, Banner: true, Prompt: "first\nsecond"}, nil, llmtest.TextReply("ok"))
	h.send(replayWaitMsg{})
	h.until("turn end", func() bool { return len(h.srv.Requests()) == 1 && h.idle() })
	rows := bannerRows()
	// Line 1 is literal so that a change of the figure or of its gap shows up here.
	want := plainAll([]string{"", "  ▄███▄  " + "  " + "one" + helpHint, rows[1], rows[2], "", "", "", "❯ first", "  second"})
	if got := plainAll(h.printed); len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
		t.Fatalf("printed %q, want the prefix %q", got, want)
	}
}

func TestBannerGapPrecedesResumedMessages(t *testing.T) {
	conv := &agent.Conversation{Messages: []llm.Message{{Role: llm.RoleUser, Content: "earlier"}}}
	h := newHarnessWith(t, Options{Header: []string{"one"}, Banner: true}, conv)
	h.send(replayWaitMsg{})
	h.until("the replay", func() bool { return h.m.printing == 0 })
	rows := bannerRows()
	// The third blank row after the figure is the one every user message starts with.
	want := plainAll([]string{"", rows[0] + bannerSpace + "one" + helpHint, rows[1], rows[2], "", "", "", "❯ earlier"})
	if got := plainAll(h.printed); h.prints != 1 || len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
		t.Fatalf("%d prints %q, want the prefix %q", h.prints, got, want)
	}
}
