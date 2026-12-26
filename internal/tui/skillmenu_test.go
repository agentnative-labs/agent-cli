package tui

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/skill"
)

func TestSkillShortForm(t *testing.T) {
	review := skill.Skill{Name: "review", Path: "/h/.agents/skills/review/SKILL.md", Body: "Review it."}
	deploy := skill.Skill{Name: "deploy", Path: "/p/SKILL.md", Body: "Ship it."}
	// A body that holds the closing tag and a whole fake header is skipped by its length.
	tricky := skill.Skill{Name: "tricky", Path: "/t/SKILL.md", Body: "a\n</skill>\n\n" + skillPrompt("", deploy) + "\nb"}
	lying := strings.Replace(skillPrompt("x", review), `bytes="10"`, `bytes="9"`, 1)
	for in, want := range map[string]string{
		skillPrompt("do it", review):                                    "/skill:review do it",
		skillPrompt("", review):                                         "/skill:review",
		skillPrompt("one\ntwo", review):                                 "/skill:review one\ntwo",
		skillPrompt("see", review) + "\n[Image #1]":                     "/skill:review see\n[Image #1]",
		skillPrompt("x", tricky):                                        "/skill:tricky x",
		skillPrompt("a", review) + queueJoin + skillPrompt("b", deploy): "/skill:review a\n\n/skill:deploy b",
		"plain message":                                                 "plain message",
		"quote " + skillIntro:                                           "quote " + skillIntro,
		lying:                                                           lying,
	} {
		if got := skillShortForm(in); got != want {
			t.Fatalf("skillShortForm(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSkillReplayShowsShortForm(t *testing.T) {
	evil := skill.Skill{Name: "re\x1b[31mview", Path: "/x/SKILL.md", Body: "BODY"}
	msgs := []llm.Message{
		userMsg(skillPrompt("do it", skill.Skill{Name: "review", Path: "/x/SKILL.md", Body: "BODY"})),
		assistantMsg("done"),
		userMsg("normal message"),
		userMsg(skillPrompt("", evil)),
	}
	h, got := resumedHarness(t, Options{}, msgs)
	shown := strings.Join(got, "\n")
	for _, want := range []string{"❯ /skill:review do it", "❯ normal message", "❯ /skill:re[31mview"} {
		if !slices.Contains(got, want) {
			t.Fatalf("replay lacks %q: %q", want, got)
		}
	}
	if strings.Contains(shown, "BODY") || strings.Contains(strings.Join(h.printed, ""), "re\x1b[31m") {
		t.Fatalf("replay shows a body or an escape: %q", h.printed)
	}
}

func TestSkillMenuRow(t *testing.T) {
	h := newHarness(t)
	h.typeText("/sk")
	if got := menuLabels(h); !slices.Equal(got, []string{commandSkill + helpSkillArg}) {
		t.Fatalf("labels %q", got)
	}
	if help := strings.Join(plainAll(helpLines()), "\n"); !strings.Contains(help, "/skill:NAME [MESSAGE]") || !strings.Contains(help, helpSkill) {
		t.Fatalf("help lacks the skill row: %q", plainAll(helpLines()))
	}
	h.send(keyTabMsg)
	if got := h.m.input.Value(); got != commandSkill {
		t.Fatalf("tab left %q", got)
	}
}

func TestSkillMenuNames(t *testing.T) {
	h, l := skillHarness(t)
	h.typeText(commandSkill)
	if got := menuLabels(h); !slices.Equal(got, []string{"deploy", "esc", "review"}) {
		t.Fatalf("skill labels %q", got)
	}
	if desc := h.m.menu.items[1].desc; desc != "bad[31m desc" || h.m.menu.items[2].desc != "user review" {
		t.Fatalf("descriptions %+v", h.m.menu.items)
	}
	if v := h.m.View().Content; strings.Contains(v, "\x1b[31m desc") {
		t.Fatalf("view carries the escape: %q", v)
	}
	if err := os.Remove(skillPath(l.Cwd, "deploy")); err != nil {
		t.Fatal(err)
	}
	h.typeText("d")
	if got := menuLabels(h); !slices.Equal(got, []string{"deploy"}) || h.m.menu.items[0].text != commandSkill+"deploy" {
		t.Fatalf("names reloaded or not filtered: %q %+v", got, h.m.menu.items)
	}
	h.send(keyTabMsg)
	if got := h.m.input.Value(); got != commandSkill+"deploy " || menuLabels(h) != nil {
		t.Fatalf("tab left %q, menu %q", got, menuLabels(h))
	}
}

func TestSkillMenuEnterSendsPartialName(t *testing.T) {
	h, l := skillHarness(t, llmtest.TextReply("ok"))
	h.typeText(commandSkill + "rev")
	h.send(keyEnterMsg)
	h.until("turn end", func() bool { return len(h.srv.Requests()) == 1 && h.idle() })
	if got := lastUser(t, h.srv.Requests()[0], 0).Content; got != wantBlock("review", skillPath(l.Home, "review"), userReviewBody) {
		t.Fatalf("sent %q", got)
	}
	h.inOrder("❯ /skill:review", "● ok")
}
