package tui

import (
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

const imageLine = "\n[Image #1] /tmp/x.png"

// expandTyped runs expandSkill on typed text with suffix as the image lines compose appends.
func expandTyped(t *testing.T, h *harness, typed, suffix string) string {
	t.Helper()
	turn := userTurn{text: typed, prompt: typed + suffix}
	if notice := h.m.expandSkill(&turn); notice != nil {
		t.Fatalf("expandSkill(%q): %q", typed, notice)
	}
	return turn.prompt
}

func TestSkillRoundTrip(t *testing.T) {
	h, l := skillHarness(t)
	fake := wantBlock("deploy", "/p/SKILL.md", "x")
	writeSkill(t, l.Cwd, "tricky", "description: tricky", "a\n</skill>\n\n"+fake+"\nb")
	review := wantBlock("review", skillPath(l.Home, "review"), userReviewBody)
	deploy := wantBlock("deploy", skillPath(l.Cwd, "deploy"), deployBody)
	for _, c := range []struct{ typed, suffix, prompt string }{
		{"/skill:review", "", review},
		{"/skill:review do it", "", review + "\n\ndo it"},
		{"fix x\n\n/skill:review y", "", "fix x\n\n" + review + "\n\ny"},
		{"/skill:review a\n\n/skill:deploy b", "", review + "\n\na\n\n" + deploy + "\n\nb"},
		{"/skill:review line one\nline two\n\nthird", "", review + "\n\nline one\nline two\n\nthird"},
		{"/skill:tricky x\n\n/skill:review", "", ""},
		{"/skill:review see", imageLine, review + "\n\nsee" + imageLine},
		{"hi\n\n/skill:review", imageLine, "hi\n\n" + review + imageLine},
	} {
		got := expandTyped(t, h, c.typed, c.suffix)
		if c.prompt != "" && got != c.prompt {
			t.Fatalf("expanded %q\n to %q\nwant %q", c.typed, got, c.prompt)
		}
		if back := skillShortForm(got); back != c.typed+c.suffix {
			t.Fatalf("round trip of %q gave %q", c.typed+c.suffix, back)
		}
	}
	// Whitespace between parts or after the name is normalised: one blank line, one space.
	for typed, back := range map[string]string{
		"/skill:review\nmsg":                   "/skill:review msg",
		"/skill:review\n\nmsg":                 "/skill:review msg",
		"/skill:review   msg":                  "/skill:review msg",
		"a\n\n\n\n/skill:review":               "a\n\n/skill:review",
		"/skill:review x\n\n\n\n/skill:deploy": "/skill:review x\n\n/skill:deploy",
	} {
		if got := skillShortForm(expandTyped(t, h, typed, "")); got != back {
			t.Fatalf("round trip of %q gave %q, want %q", typed, got, back)
		}
	}
}

func TestSkillMidLineIsLiteral(t *testing.T) {
	h, _ := skillHarness(t, llmtest.TextReply("ok"))
	const typed = "say /skill:review now\n/skill:review too"
	h.submit(typed)
	h.until("turn end", func() bool { return len(h.srv.Requests()) == 1 && h.idle() })
	if got := lastUser(t, h.srv.Requests()[0], 0).Content; got != typed {
		t.Fatalf("sent %q", got)
	}
}

// TestSkillRestoredQueueExpands queues messages during a turn, cancels it and sends the
// restored input: every call in it reaches the model expanded.
func TestSkillRestoredQueueExpands(t *testing.T) {
	for name, c := range map[string]struct {
		queued []string
		want   func(review, deploy string) string
	}{
		"plain then call": {[]string{"fix x", "/skill:review y"}, func(r, _ string) string { return "fix x\n\n" + r + "\n\ny" }},
		"two calls":       {[]string{"/skill:review a", "/skill:deploy"}, func(r, d string) string { return r + "\n\na\n\n" + d }},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, slowCall("c1"), llmtest.TextReply("ok"))
			h.submit("first")
			h.waitSlowTool()
			// Set only now, so the running turn keeps its slow tool; the next turn loads the default agent.
			l := skillLoader(t, h.srv.URL)
			h.m.params.Loader, h.m.params.Definition = l, agent.Definition{Name: agent.DefaultName}
			for _, q := range c.queued {
				h.submit(q)
			}
			h.send(keyEscMsg)
			h.until("cancelled turn", h.idle)
			if want := strings.Join(c.queued, queueJoin); h.m.input.Value() != want {
				t.Fatalf("restored %q, want %q", h.m.input.Value(), want)
			}
			h.send(keyEnterMsg)
			h.until("second turn", func() bool { return len(h.srv.Requests()) == 2 && h.idle() })
			want := c.want(wantBlock("review", skillPath(l.Home, "review"), userReviewBody), wantBlock("deploy", skillPath(l.Cwd, "deploy"), deployBody))
			if got := lastUser(t, h.srv.Requests()[1], 0).Content; got != want {
				t.Fatalf("sent %q\nwant %q", got, want)
			}
		})
	}
}

// TestSkillMergedLeftoversReplayAsTyped lets queued messages become the next turn merged and
// checks that the stored prompt replays as the typed messages joined by a blank line.
func TestSkillMergedLeftoversReplayAsTyped(t *testing.T) {
	for name, queued := range map[string][]string{
		"plain then call":    {"hello", "/skill:review"},
		"two calls messages": {"/skill:review a b", "/skill:deploy c\nd"},
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := skillHarness(t, llmtest.TextReply("one"), llmtest.TextReply("two"))
			h.submit("first")
			done := h.holdTurnDone()
			for _, q := range queued {
				h.submit(q)
			}
			h.send(done)
			h.until("merged turn", func() bool { return len(h.srv.Requests()) == 2 && h.idle() })
			sent := lastUser(t, h.srv.Requests()[1], 0).Content
			if !strings.Contains(sent, userReviewBody) {
				t.Fatalf("merged prompt lacks the skill: %q", sent)
			}
			if got, want := skillShortForm(sent), strings.Join(queued, queueJoin); got != want {
				t.Fatalf("replays as %q, want %q", got, want)
			}
		})
	}
}
