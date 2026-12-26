package agent

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const projectCannotCallUser = "project agents cannot call user-level agents"

func agentToolText(t *testing.T, req llmtest.Request) string {
	t.Helper()
	for _, d := range req.Tools {
		if d.Function.Name == tool.AgentName {
			return d.Function.Description
		}
	}
	t.Fatal("agent tool not offered")
	return ""
}

func projectCallFixture(t *testing.T, h *harness) *Catalog {
	t.Helper()
	home := t.TempDir()
	writeFiles(t, home, map[string]string{
		".agents/agents/boss.md":       "---\ndescription: boss\ntools: agent(project:*)\n---\nboss prompt",
		".agents/agents/userhelper.md": "---\ndescription: user helper\ntools: read\n---\nuser prompt",
	})
	writeFiles(t, h.dir, map[string]string{
		".agents/agents/pa.md":    "---\ndescription: project a\ntools: agent\n---\npa prompt",
		".agents/agents/pb.md":    "---\ndescription: project b\ntools: read\n---\npb prompt",
		".agents/agents/named.md": "---\ndescription: names a user agent\ntools: agent(userhelper, pb, default)\n---\nnamed prompt",
	})
	return Load(h.params.Config, home, h.dir)
}

func TestProjectAgentsCallOnlyProjectAgents(t *testing.T) {
	h := newHarness(t, 10)
	cat := projectCallFixture(t, h)
	if got := fmt.Sprint(cat.Agents["pa"].Callable); got != "[named pb]" {
		t.Errorf("bare agent on a project agent: %s", got)
	}
	if got := fmt.Sprint(cat.Agents["named"].Callable); got != "[pb]" {
		t.Errorf("named callable %s", got)
	}
	if got := fmt.Sprint(cat.Agents["boss"].Callable); got != "[named pa pb]" {
		t.Errorf("user agent with project:* %s", got)
	}
	warnings := strings.Join(cat.Warnings, "\n")
	for _, n := range []string{"userhelper", "default"} {
		if !strings.Contains(warnings, fmt.Sprintf("agent named: cannot call %q: %s", n, projectCannotCallUser)) {
			t.Errorf("no warning for %s:\n%s", n, warnings)
		}
	}
}

func TestProjectAgentCallToUserAgentRefusedAtRunTime(t *testing.T) {
	h := newHarness(t, 10, llmtest.ToolReply(agentCall("c1", "userhelper", "go", "")), llmtest.TextReply("done"))
	cat := projectCallFixture(t, h)
	h.params.Catalog, h.params.Definition = cat, cat.Agents["named"]
	if text, err := h.run(context.Background()); err != nil || text != "done" {
		t.Fatalf("%q %v", text, err)
	}
	reqs := h.srv.Requests()
	if len(reqs) != 2 {
		t.Fatalf("a user agent ran: %d requests", len(reqs))
	}
	if strings.Contains(agentToolText(t, reqs[0]), "userhelper") {
		t.Error("user agent listed in the tool description")
	}
	if got := toolMessages(t, reqs[1]); len(got) != 1 || !strings.HasPrefix(got[0].Content, errorPrefix) {
		t.Fatalf("call not refused: %+v", got)
	}
}

func TestProjectChainWithinDepthLimit(t *testing.T) {
	h := newHarness(t, 10,
		llmtest.ToolReply(agentCall("c1", "pa", "to pa", "")),
		llmtest.ToolReply(agentCall("c2", "pb", "to pb", "")),
		llmtest.TextReply("pb-done"),
		llmtest.TextReply("pa-done"),
		llmtest.TextReply("boss-done"),
	)
	cat := projectCallFixture(t, h)
	h.params.Catalog, h.params.Definition = cat, cat.Agents["boss"]
	if text, err := h.run(context.Background()); err != nil || text != "boss-done" {
		t.Fatalf("%q %v", text, err)
	}
	reqs := h.srv.Requests()
	if got := toolMessages(t, reqs[3]); len(got) != 1 || got[0].Content != "pb-done" {
		t.Fatalf("pa did not get pb's answer: %+v", got)
	}
	if got := toolMessages(t, reqs[4]); len(got) != 1 || got[0].Content != "pa-done" {
		t.Fatalf("boss did not get pa's answer: %+v", got)
	}
}

func TestProjectAgentWithUnresolvedModelNotCallable(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	writeFiles(t, home, map[string]string{".agents/agents/boss.md": "---\ndescription: boss\ntools: agent(project:*)\n---\nx"})
	writeFiles(t, cwd, map[string]string{
		".agents/agents/good.md": "---\ndescription: good\n---\nx",
		".agents/agents/bad.md":  "---\ndescription: bad\nmodel: nowhere/m\n---\nx",
	})
	cat := Load(testConfig(t, "http://127.0.0.1"), home, cwd)
	if got := fmt.Sprint(cat.Agents["boss"].Callable); got != "[good]" {
		t.Errorf("callable %s", got)
	}
}

func TestProjectTokenInHomeDirectoryAddsNothing(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		".agents/agents/boss.md":  "---\ndescription: boss\ntools: agent(project:*)\n---\nx",
		".agents/agents/mixed.md": "---\ndescription: mixed\ntools: agent(other, project:*)\n---\nx",
		".agents/agents/other.md": "---\ndescription: other\n---\nx",
	})
	cat := Load(testConfig(t, "http://127.0.0.1"), dir, dir)
	if got := cat.Agents["boss"].Callable; len(got) != 0 {
		t.Errorf("project:* added %v", got)
	}
	if got := fmt.Sprint(cat.Agents["mixed"].Callable); got != "[other]" {
		t.Errorf("mixed callable %s", got)
	}
	if cat.Agents["other"].Source != SourceUser {
		t.Errorf("source %s", cat.Agents["other"].Source)
	}
}

func TestToolsKeyForms(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		".agents/agents/empty.md": "---\ndescription: d\ntools:\n---\nx",
		".agents/agents/tilde.md": "---\ndescription: d\ntools: ~\n---\nx",
		".agents/agents/blank.md": "---\ndescription: d\ntools: \"   \"\n---\nx",
	})
	cat := Load(testConfig(t, "http://127.0.0.1"), dir, t.TempDir())
	for _, name := range []string{"empty", "tilde"} {
		if d := cat.Agents[name]; len(d.Tools) != len(baseTools) || !d.callAll {
			t.Errorf("%s: want all tools, got %+v", name, d)
		}
	}
	if d := cat.Agents["blank"]; len(d.Tools) != 0 || d.callAll || len(d.Callable) != 0 {
		t.Errorf("blank: want no tools, got %+v", d)
	}
}

func TestListedAgentDescriptionIsCapped(t *testing.T) {
	h := newSubHarness(t, []string{"helper"})
	long := sub("helper", "model-x")
	long.Description = strings.Repeat("x", 3*maxListedDescriptionWidth)
	h.params.Catalog.Agents["helper"] = long
	h.srv.Enqueue(llmtest.TextReply("ok"))
	if _, err := h.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	desc := agentToolText(t, h.srv.Requests()[0])
	_, line, _ := strings.Cut(desc, "\n- helper: ")
	if utf8.RuneCountInString(line) != maxListedDescriptionWidth || !strings.HasSuffix(line, "…") {
		t.Fatalf("description line has %d runes: %q", utf8.RuneCountInString(line), line)
	}
}
