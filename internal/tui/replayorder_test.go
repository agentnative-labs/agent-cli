package tui

import (
	"fmt"
	"image/color"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/semiherdogan/agent-cli/internal/agent"
	"github.com/semiherdogan/agent-cli/internal/llm"
	"github.com/semiherdogan/agent-cli/internal/llmtest"
)

const orderRuns = 20

// The harness records a print when its command is created, so only the real program can show
// the order in which the header, the replay and the separator reach the terminal.
func TestReplayOrderOnRealProgram(t *testing.T) {
	const first, last, header = "replay-first", "replay-last", "header-line"
	msgs := []llm.Message{assistantMsg(first), assistantMsg(last)}
	for range orderRuns {
		p := startProgramWith(t, Options{Header: []string{header}}, &agent.Conversation{Messages: msgs})
		p.wait("separator", func() bool { return strings.Contains(p.out.String(), resumedLabel) })
		out := p.quit()
		h, f, l, r := strings.Index(out, header), strings.Index(out, first), strings.LastIndex(out, last), strings.Index(out, resumedLabel)
		if h < 0 || h > f || f > l || l > r {
			t.Fatalf("header %d, first %d, last %d, separator %d in %q", h, f, l, r, out)
		}
	}
}

func TestReplayWaitsForSizeProfileAndBackground(t *testing.T) {
	msgs := []llm.Message{userMsg("hi"), assistantMsg("hello")}
	size, profile, bg := tea.WindowSizeMsg{Width: replayWidth}, tea.ColorProfileMsg{Profile: colorprofile.ANSI}, tea.BackgroundColorMsg{Color: color.Black}
	for name, order := range map[string][]tea.Msg{
		"size first":       {size, profile, bg},
		"profile first":    {profile, size, bg},
		"background first": {bg, profile, size},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarnessWith(t, Options{Header: []string{"header"}}, &agent.Conversation{Messages: msgs})
			h.send(order[0])
			h.send(order[1])
			if len(h.printed) != 0 {
				t.Fatalf("printed after two of the three messages: %q", h.printed)
			}
			h.send(order[2])
			if len(h.printed) == 0 || h.m.profile != colorprofile.ANSI {
				t.Fatalf("printed %q with profile %v", h.printed, h.m.profile)
			}
		})
	}
	t.Run("wait releases", func(t *testing.T) {
		h := newHarnessWith(t, Options{Header: []string{"header"}}, &agent.Conversation{Messages: msgs})
		h.send(tea.WindowSizeMsg{Width: replayWidth})
		h.send(replayWaitMsg{})
		if got := plainAll(h.printed); got[0] != "header"+helpHint || got[len(got)-1] != resumedRule(replayWidth) {
			t.Fatalf("printed %q", got)
		}
	})
}

func TestReplayHeaderComesFirstInOnePrint(t *testing.T) {
	var prints []string
	h := newHarnessWith(t, Options{Header: []string{"header", "warning"}}, &agent.Conversation{Messages: []llm.Message{userMsg("hi")}})
	h.m.print = func(s string) tea.Cmd {
		prints = append(prints, s)
		return nil
	}
	h.firstSize(replayWidth)
	if len(prints) != 1 {
		t.Fatalf("%d prints: %q", len(prints), prints)
	}
	got := plainUserRows(strings.Split(prints[0], "\n"))
	if want := []string{"header" + helpHint, "warning", "", "❯ hi", resumedRule(replayWidth)}; !slices.Equal(got, want) {
		t.Fatalf("printed %q, want %q", got, want)
	}
}

func TestReplayToolNameStaysOneLine(t *testing.T) {
	name := "bash\n" + resumedRule(replayWidth)
	_, got := resumedHarness(t, Options{}, []llm.Message{userMsg("go"), assistantMsg("", llmtest.Call("c1", name, `{"command":"ls"}`))})
	calls, rules := 0, 0
	for _, l := range got {
		if strings.HasPrefix(l, "[bash") {
			calls++
		}
		if l == resumedRule(replayWidth) {
			rules++
		}
	}
	if calls != 1 || rules != 1 || len(got) != 4 {
		t.Fatalf("replay %q", got)
	}
}

func TestToolHeadCapsName(t *testing.T) {
	if got := toolHead("a\r\nb\tc", "s"); got != "[a b c] s" {
		t.Fatalf("toolHead %q", got)
	}
	if got := toolHead(strings.Repeat("n", toolNameMaxWidth+10), "s"); got != "["+strings.Repeat("n", toolNameMaxWidth)+"] s" {
		t.Fatalf("toolHead %q", got)
	}
}

func TestReplayBlankLineAfterOmittedCount(t *testing.T) {
	build := func(skipped []llm.Message, pair func(i int) []llm.Message) []llm.Message {
		msgs := skipped
		for i := range replayMaxMessages / 2 {
			msgs = append(msgs, pair(i)...)
		}
		return msgs
	}
	omitted := fmt.Sprintf(omittedFormat, 1)
	t.Run("assistant first", func(t *testing.T) {
		msgs := build([]llm.Message{userMsg("gone")}, func(i int) []llm.Message {
			return []llm.Message{assistantMsg(fmt.Sprintf("a%d", i)), userMsg(fmt.Sprintf("q%d", i))}
		})
		_, got := resumedHarness(t, Options{}, msgs)
		if got[0] != omitted || got[1] != "" || got[2] != "● a0" {
			t.Fatalf("first lines %q", got[:3])
		}
	})
	t.Run("user first", func(t *testing.T) {
		msgs := build([]llm.Message{assistantMsg("gone")}, func(i int) []llm.Message {
			return []llm.Message{userMsg(fmt.Sprintf("q%d", i)), assistantMsg(fmt.Sprintf("a%d", i))}
		})
		_, got := resumedHarness(t, Options{}, msgs)
		if got[0] != omitted || got[1] != "" || got[2] != "❯ q0" {
			t.Fatalf("first lines %q", got[:3])
		}
	})
}
