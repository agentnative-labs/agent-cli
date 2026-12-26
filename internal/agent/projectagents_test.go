package agent

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

func projectTokenFixture(t *testing.T) *Catalog {
	t.Helper()
	home, cwd := t.TempDir(), t.TempDir()
	writeFiles(t, home, map[string]string{
		".agents/agents/mixed.md":      "---\ndescription: mixed\ntools: \"read, agent(userhelper, proj-b, project:*, proj-b)\"\n---\nx",
		".agents/agents/alone.md":      "---\ndescription: alone\ntools: agent(project:*)\n---\nx",
		".agents/agents/unknown.md":    "---\ndescription: unknown\ntools: agent(other:*, proj-a)\n---\nx",
		".agents/agents/explicit.md":   "---\ndescription: explicit\ntools: agent(proj-a)\n---\nx",
		".agents/agents/userhelper.md": "---\ndescription: user helper\n---\nx",
		".agents/agents/shared.md":     "---\ndescription: user shared\n---\nx",
	})
	writeFiles(t, cwd, map[string]string{
		".agents/agents/proj-a.md":      "---\ndescription: project a\n---\nx",
		".agents/agents/proj-b.md":      "---\ndescription: project b\n---\nx",
		".agents/agents/proj-nodesc.md": "---\ntools: read\n---\nx",
		".agents/agents/shared.md":      "---\ndescription: project shared\n---\nx",
		".agents/agents/selfish.md":     "---\ndescription: selfish\ntools: agent(project:*)\n---\nx",
	})
	return Load(testConfig(t, "http://127.0.0.1"), home, cwd)
}

func TestProjectAgentsToken(t *testing.T) {
	cat := projectTokenFixture(t)
	for name, want := range map[string]string{
		"mixed":    "[userhelper proj-b proj-a selfish]",
		"alone":    "[proj-a proj-b selfish]",
		"selfish":  "[proj-a proj-b]",
		"explicit": "[proj-a]",
		"unknown":  "[proj-a]",
	} {
		if got := fmt.Sprint(cat.Agents[name].Callable); got != want {
			t.Errorf("%s callable %s, want %s", name, got, want)
		}
	}
	if cat.Agents["shared"].Source != SourceUser {
		t.Fatalf("project file replaced a user agent: %+v", cat.Agents["shared"])
	}
	warnings := strings.Join(cat.Warnings, "\n")
	if !strings.Contains(warnings, `agent unknown: cannot call "other:*"`) || !strings.Contains(warnings, "shared.md ignored, user definition wins") {
		t.Errorf("warnings:\n%s", warnings)
	}
	if strings.Count(warnings, "cannot call") != 1 {
		t.Errorf("only other:* should be dropped:\n%s", warnings)
	}
}

func TestProjectAgentsTokenAppliesOnNextRun(t *testing.T) {
	h := newReloadHarness(t)
	home := t.TempDir()
	h.params.Loader.Home = home
	writeAtomic(t, filepath.Join(home, ".agents", "agents", "boss.md"), "---\ndescription: boss\ntools: \"read, agent(project:*)\"\n---\nboss prompt")
	h.params.Definition = Definition{Name: "boss"}
	h.srv.Enqueue(llmtest.TextReply("one"), llmtest.TextReply("two"))

	h.mustRun("first")
	h.writeAgent("helper", "---\ndescription: helps with chores\n---\nh")
	h.mustRun("second")

	reqs := h.srv.Requests()
	if hasTool(reqs[0], tool.AgentName) {
		t.Fatal("agent tool offered before a project agent existed")
	}
	var desc string
	for _, d := range reqs[1].Tools {
		if d.Function.Name == tool.AgentName {
			desc = d.Function.Description
		}
	}
	if !strings.Contains(desc, "\n- helper: helps with chores") {
		t.Fatalf("agent tool description %q", desc)
	}
	h.srv.Enqueue(llmtest.ToolReply(agentCall("c1", "helper", "do it", "")), llmtest.TextReply("helped"), llmtest.TextReply("all done"))
	h.params.Prompt = "third"
	if text, err := h.run(context.Background()); err != nil || text != "all done" {
		t.Fatalf("%q %v", text, err)
	}
	if got := toolMessages(t, h.srv.Requests()[4]); len(got) != 1 || got[0].Content != "helped" {
		t.Fatalf("subagent result %+v", got)
	}
}
