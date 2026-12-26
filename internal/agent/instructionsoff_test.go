package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/claudecodetest"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

const (
	userRules    = "USER-RULES-MARKER"
	projectRules = "PROJECT-RULES-MARKER"
)

func instructionsFixture(t *testing.T, cwd string) *Catalog {
	t.Helper()
	home := t.TempDir()
	writeFiles(t, home, map[string]string{
		".agents/AGENTS.md":              userRules,
		".agents/skills/sk/SKILL.md":     skillFile("sk", "a skill", ""),
		".agents/skills/listed/SKILL.md": skillFile("listed", "listed skill", ""),
		".agents/agents/off.md":          "---\ninstructions: false\ntools: [read]\nskills: [sk]\n---\nOFF-BODY",
		".agents/agents/on.md":           "---\ninstructions: true\ntools: [read]\n---\nON-BODY",
		".agents/agents/plain.md":        "---\ntools: [read]\n---\nPLAIN-BODY",
		".agents/agents/offnocatalog.md": "---\ninstructions: false\ncatalog: false\ntools: [read]\n---\nNOCAT-BODY",
		".agents/agents/notbool.md":      "---\ninstructions: \"no\"\n---\nx",
	})
	writeFiles(t, cwd, map[string]string{".git/HEAD": "ref", "AGENTS.md": projectRules})
	return Load(testConfig(t, "http://127.0.0.1"), home, cwd)
}

func TestInstructionsOff(t *testing.T) {
	cwd := t.TempDir()
	cat := instructionsFixture(t, cwd)
	off := SystemPrompt(cat.Agents["off"], cwd, testNow, cat)
	for _, banned := range []string{userRules, projectRules, "instructions from"} {
		if strings.Contains(off, banned) {
			t.Errorf("prompt contains %q:\n%s", banned, off)
		}
	}
	for _, want := range []string{"OFF-BODY", "BODY-sk", "<env>\ncwd: " + cwd, parallelCallsHint, skillsCatalogHint, "listed skill"} {
		if !strings.Contains(off, want) {
			t.Errorf("prompt lacks %q:\n%s", want, off)
		}
	}
	if !cat.Agents["offnocatalog"].InstructionsOff || strings.Contains(SystemPrompt(cat.Agents["offnocatalog"], cwd, testNow, cat), skillsCatalogHint) {
		t.Error("catalog: false must stay independent of instructions: false")
	}
	for _, name := range []string{"on", "plain"} {
		got := SystemPrompt(cat.Agents[name], cwd, testNow, cat)
		if cat.Agents[name].InstructionsOff || !strings.Contains(got, userRules) || !strings.Contains(got, projectRules) {
			t.Errorf("%s lost its instructions:\n%s", name, got)
		}
	}
	if _, ok := cat.Agents["notbool"]; ok || !strings.Contains(strings.Join(cat.Warnings, "\n"), "notbool.md: instructions: must be true or false; skipped") {
		t.Errorf("non-boolean not skipped with a warning: %v", cat.Warnings)
	}
}

func TestInstructionsOffBridgedPrompt(t *testing.T) {
	for name, wantRules := range map[string]bool{"off": false, "plain": true} {
		t.Run(name, func(t *testing.T) {
			h := newBridgeHarness(t, "")
			cat := instructionsFixture(t, h.dir)
			h.params.Catalog, h.params.Definition = cat, cat.Agents[name]
			h.params.Definition.Model = ""
			h.params.Prompt = script(claudecodetest.Turn{Text: "done"})
			if text, err := h.run(context.Background()); err != nil || text != "done" {
				t.Fatalf("%q %v", text, err)
			}
			sys := recordsFor(t, h, bridgedModel)[0].Flag("--append-system-prompt")
			if got := strings.Contains(sys, userRules) && strings.Contains(sys, projectRules); got != wantRules {
				t.Fatalf("rules present %v, want %v:\n%s", got, wantRules, sys)
			}
			if !strings.Contains(sys, strings.ToUpper(name)+"-BODY") {
				t.Fatalf("body missing:\n%s", sys)
			}
		})
	}
}

func TestEmptyToolsListSendsNoTools(t *testing.T) {
	for name, front := range map[string]string{"list": "tools: []", "string": `tools: ""`} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, 10, llmtest.ToolReply(agentCall("c1", "helper", "go", "")), llmtest.TextReply("plain answer"))
			home := t.TempDir()
			writeFiles(t, home, map[string]string{
				".agents/agents/notools.md":  "---\n" + front + "\n---\nNO-TOOLS-BODY",
				".agents/agents/helper.md":   "---\ndescription: helps\n---\nh",
				".agents/skills/sk/SKILL.md": skillFile("sk", "a skill", ""),
			})
			cat := Load(h.params.Config, home, h.dir)
			def := cat.Agents["notools"]
			if len(def.Tools) != 0 || len(def.Callable) != 0 || def.callAll {
				t.Fatalf("definition has tools: %+v", def)
			}
			h.params.Catalog, h.params.Definition = cat, def
			text, err := h.run(context.Background())
			if err != nil || text != "plain answer" {
				t.Fatalf("%q %v", text, err)
			}
			for i, req := range h.srv.Requests() {
				if _, ok := req.Keys["tools"]; ok {
					t.Errorf("request %d sent a tools key: %s", i, req.Keys["tools"])
				}
			}
			reqs := h.srv.Requests()
			if sys := reqs[0].Messages[0].Content; !strings.Contains(sys, "NO-TOOLS-BODY") || strings.Contains(sys, skillsCatalogHint) {
				t.Errorf("system prompt %q", sys)
			}
			if got := toolMessages(t, reqs[1]); len(got) != 1 || !strings.HasPrefix(got[0].Content, errorPrefix) {
				t.Errorf("a subagent call must fail without an agent tool: %+v", got)
			}
		})
	}
}

func TestEmptyToolsListBridged(t *testing.T) {
	h := newBridgeHarness(t, "")
	home := t.TempDir()
	writeFiles(t, home, map[string]string{".agents/agents/notools.md": "---\ntools: []\n---\nNO-TOOLS-BODY"})
	cat := Load(h.params.Config, home, h.dir)
	h.params.Catalog, h.params.Definition = cat, cat.Agents["notools"]
	h.params.Prompt = script(claudecodetest.Turn{Text: "done"})
	if text, err := h.run(context.Background()); err != nil || text != "done" {
		t.Fatalf("%q %v", text, err)
	}
	if rec := recordsFor(t, h, bridgedModel)[0]; len(rec.Tools) != 0 {
		t.Fatalf("offered tools %q", rec.Tools)
	}
}
