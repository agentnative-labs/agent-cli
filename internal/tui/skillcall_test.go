package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/skill"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const (
	userReviewBody = "USER REVIEW BODY"
	deployBody     = "DEPLOY BODY"
)

// writeSkill writes <root>/.agents/skills/<name>/SKILL.md and returns its path.
func writeSkill(t *testing.T, root, name, front, body string) string {
	t.Helper()
	dir := filepath.Join(root, ".agents", "skills", name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, skill.FileName)
	if err := os.WriteFile(path, []byte("---\n"+front+"\n---\n"+body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// skillLoader reads a config for url and skills from temp directories: review at both levels
// (the user level wins), a hidden project skill deploy and a project skill esc whose
// description carries an escape.
func skillLoader(t *testing.T, url string) *agent.Loader {
	t.Helper()
	t.Setenv(config.EnvProfile, "")
	home, cwd := t.TempDir(), t.TempDir()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(fmt.Sprintf("default_model: fake/model-x\nproviders:\n  fake:\n    base_url: %s\n", url)), 0o600); err != nil {
		t.Fatal(err)
	}
	writeSkill(t, home, "review", "description: user review", userReviewBody)
	writeSkill(t, cwd, "review", "description: project review", "PROJECT REVIEW BODY")
	writeSkill(t, cwd, "deploy", "description: ships it\ndisable-model-invocation: true", deployBody)
	writeSkill(t, cwd, "esc", `description: "bad\u001b[31m desc"`, "ESC BODY")
	return &agent.Loader{ConfigPath: path, StateDir: t.TempDir(), Home: home, Cwd: cwd, NewTools: func(*config.Config) *tool.Registry {
		return tool.NewRegistry(tool.Read{Cwd: cwd}, tool.Write{Cwd: cwd}, tool.Edit{Cwd: cwd}, tool.Bash{Cwd: cwd}, &tool.Outline{Cwd: cwd})
	}}
}

// skillHarness runs the default agent with the skills of skillLoader.
func skillHarness(t *testing.T, script ...llmtest.Handler) (*harness, *agent.Loader) {
	t.Helper()
	h := newHarness(t, script...)
	l := skillLoader(t, h.srv.URL)
	h.m.params.Loader, h.m.params.Definition = l, agent.Definition{Name: agent.DefaultName}
	return h, l
}

func skillPath(root, name string) string {
	return filepath.Join(root, ".agents", "skills", name, skill.FileName)
}

// wantBlock is the wrapped body as the model must receive it, written out independently of skillPrompt.
func wantBlock(name, path, body string) string {
	return fmt.Sprintf("%s\n<skill name=%q path=%q bytes=\"%d\">\n%s\n</skill>", skillIntro, name, path, len(body), body)
}

func TestSkillInvocationExpandsPrompt(t *testing.T) {
	for name, c := range map[string]struct{ typed, skill, message, shown string }{
		"message":    {"/skill:review do it", "review", "do it", "❯ /skill:review do it"},
		"no message": {"/skill:review", "review", "", "❯ /skill:review"},
		"multi-line": {"/skill:deploy line one\nline two", "deploy", "line one\nline two", "❯ /skill:deploy line one"},
	} {
		t.Run(name, func(t *testing.T) {
			h, l := skillHarness(t, llmtest.TextReply("ok"))
			h.submit(c.typed)
			h.until("turn end", func() bool { return len(h.srv.Requests()) == 1 && h.idle() })
			home, body := l.Home, userReviewBody
			if c.skill == "deploy" {
				home, body = l.Cwd, deployBody
			}
			want := wantBlock(c.skill, skillPath(home, c.skill), body)
			if c.message != "" {
				want += "\n\n" + c.message
			}
			if got := lastUser(t, h.srv.Requests()[0], 0).Content; got != want {
				t.Fatalf("sent %q\nwant %q", got, want)
			}
			h.inOrder(c.shown, "● ok")
			if printed := strings.Join(h.printed, "\n"); strings.Contains(printed, body) || strings.Contains(printed, skillIntro) {
				t.Fatalf("the skill reached the screen: %q", h.printed)
			}
			stored := h.m.params.Conversation.Messages
			if i := slices.IndexFunc(stored, func(m llm.Message) bool { return m.Role == llm.RoleUser }); i < 0 || stored[i].Content != want {
				t.Fatalf("stored %+v", stored)
			}
		})
	}
}

func TestSkillInvocationRejectsUnknownName(t *testing.T) {
	for typed, notice := range map[string]string{
		"/skill:nope hi": `unknown skill "nope"; nothing was sent`,
		"/skill:nope":    `unknown skill "nope"; nothing was sent`,
		commandSkill:     skillNoName,
		"/skill: hi":     skillNoName,
		// A bad name anywhere blocks the whole message.
		"/skill:review a\n\n/skill:nope b": `unknown skill "nope"; nothing was sent`,
		"fix x\n\n/skill:":                 skillNoName,
	} {
		t.Run(typed, func(t *testing.T) {
			h, _ := skillHarness(t)
			h.submit(typed)
			h.wantPrinted(warningPrefix + notice)
			if h.m.running || len(h.srv.Requests()) != 0 || h.m.input.Value() != typed {
				t.Fatalf("running %v, %d requests, input %q", h.m.running, len(h.srv.Requests()), h.m.input.Value())
			}
		})
	}
}

func TestSkillInvocationQueuedWhileRunning(t *testing.T) {
	h := newHarness(t, slowCall("c1"), llmtest.TextReply("done"))
	h.submit("first")
	h.waitSlowTool()
	// Set only now: the running turn copied its params without a loader, so its tester agent stays.
	l := skillLoader(t, h.srv.URL)
	h.m.params.Loader = l
	h.submit("/skill:nope hi")
	if h.m.input.Value() != "/skill:nope hi" || len(queuedView(h)) != 0 || len(h.m.queue.inbox.Pending()) != 0 {
		t.Fatalf("unknown skill queued: input %q queue %q", h.m.input.Value(), queuedView(h))
	}
	h.wantPrinted(warningPrefix + `unknown skill "nope"; nothing was sent`)
	h.m.input.Reset()
	h.submit("/skill:review steer")
	if got := queuedView(h); len(got) != 2 || got[0] != queuedPrefix+"/skill:review steer" {
		t.Fatalf("queued lines %q", got)
	}
	close(h.slow.release)
	h.until("turn end", h.idle)
	h.inOrder("❯ first", "❯ /skill:review steer", "● done")
	want := wantBlock("review", skillPath(l.Home, "review"), userReviewBody) + "\n\nsteer"
	if got := lastUser(t, h.srv.Requests()[1], 0).Content; got != want {
		t.Fatalf("delivered %q\nwant %q", got, want)
	}
	if strings.Contains(strings.Join(h.printed, "\n"), userReviewBody) {
		t.Fatalf("the body reached the screen: %q", h.printed)
	}
}

func TestSkillInitialPromptIsLiteral(t *testing.T) {
	const prompt = "/skill:review hi"
	h := newHarnessWith(t, Options{Header: []string{"header"}, Prompt: prompt}, nil, llmtest.TextReply("ok"))
	h.m.params.Loader, h.m.params.Definition = skillLoader(t, h.srv.URL), agent.Definition{Name: agent.DefaultName}
	h.until("turn end", func() bool { return len(h.srv.Requests()) == 1 && h.idle() })
	if got := lastUser(t, h.srv.Requests()[0], 0).Content; got != prompt {
		t.Fatalf("sent %q", got)
	}
}

func TestSkillCallsSplitAtParagraphStarts(t *testing.T) {
	for text, want := range map[string]struct {
		preamble string
		calls    []skillCallText
	}{
		"/skill:a":                   {"", []skillCallText{{"a", ""}}},
		"/skill:a  b c":              {"", []skillCallText{{"a", "b c"}}},
		"/skill:a\nb\nc":             {"", []skillCallText{{"a", "b\nc"}}},
		"/skill:":                    {"", []skillCallText{{"", ""}}},
		"x\n\n/skill:a m\n\n/skill:": {"x", []skillCallText{{"a", "m"}, {"", ""}}},
		"x\n \n/skill:a":             {"x", []skillCallText{{"a", ""}}},
		"/skillx":                    {"/skillx", nil},
		"say /skill:a first":         {"say /skill:a first", nil},
		"x\n/skill:a":                {"x\n/skill:a", nil},
		"x\n\n /skill:a":             {"x\n\n /skill:a", nil},
	} {
		preamble, calls := skillCalls(text)
		if preamble != want.preamble || !slices.Equal(calls, want.calls) {
			t.Fatalf("skillCalls(%q) = %q, %q", text, preamble, calls)
		}
	}
}
