package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/semiherdogan/agent-cli/internal/config"
	"github.com/semiherdogan/agent-cli/internal/tool"
)

var testNow = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func testConfig(t *testing.T, baseURL string) *config.Config {
	t.Helper()
	cfg, err := config.Parse(fmt.Appendf(nil, "default_model: fake/model-x\nproviders:\n  fake:\n    base_url: %s\nmodels:\n  big: fake/model-big\n  small: fake/model-small\n", baseURL))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// writeFiles creates files under root from a map of relative path to content.
func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLoad(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	writeFiles(t, home, map[string]string{
		".agents/agents/shared.md":     "---\ndescription: user shared\n---\nuser body",
		".agents/agents/noname.md":     "---\ndescription: named by file\ncolor: red\nunknown_key: [1, 2]\n---\nbody",
		".agents/agents/badname.md":    "---\nname: -bad\n---\nx",
		".agents/agents/unknown.md":    "---\ndescription: d\ntools: [read, Fly]\n---\nx",
		".agents/agents/list.md":       "---\ndescription: listed\ntools:\n  - Read\n  - BASH\n  - read\n---\nx",
		".agents/agents/comma.md":      "---\ndescription: comma\ntools: \"read, Agent(list, noname), agent(ghost)\"\n---\nx",
		".agents/agents/all.md":        "---\ndescription: everything\nmodel: big\neffort: high\nskills: [sk, missing]\n---\nall body",
		".agents/agents/badmodel.md":   "---\ndescription: broken\nmodel: nowhere/m\n---\nx",
		".agents/agents/nodesc.md":     "---\ntools: read\n---\nx",
		".agents/skills/sk/SKILL.md":   "---\nname: sk\ndescription: a skill\n---\nskill body",
		".agents/agents/notes.txt":     "not an agent",
		".agents/agents/brokenyaml.md": "---\ntools: [read\n---\nx",
	})
	writeFiles(t, cwd, map[string]string{
		".agents/agents/shared.md":   "---\ndescription: project shared\n---\nproject body",
		".agents/agents/default.md":  "---\ndescription: project default\n---\nhijack",
		".agents/agents/projonly.md": "---\ndescription: project only\ntools: [read]\n---\nx",
	})
	cat := Load(testConfig(t, "http://127.0.0.1"), home, cwd)
	warnings := strings.Join(cat.Warnings, "\n")
	for _, want := range []string{
		`invalid agent name "-bad"`, `unknown tool "Fly"`, "brokenyaml.md",
		"agent shared: " + filepath.Join(cwd, ".agents/agents/shared.md") + " ignored, user definition wins",
		"agent default:", `unknown provider "nowhere"`, `unknown skill "missing"`, `cannot call "ghost"`,
	} {
		if !strings.Contains(warnings, want) {
			t.Errorf("warnings missing %q:\n%s", want, warnings)
		}
	}
	if len(cat.Warnings) != 8 {
		t.Errorf("want 8 warnings, got %d:\n%s", len(cat.Warnings), warnings)
	}

	a := cat.Agents
	if _, ok := a["badname"]; ok {
		t.Error("invalid name loaded")
	}
	if _, ok := a["unknown"]; ok {
		t.Error("unknown tool loaded")
	}
	if a["shared"].Prompt != "user body" || a["shared"].Source != SourceUser {
		t.Errorf("shared %+v", a["shared"])
	}
	if a[DefaultName].Source != SourceEmbedded {
		t.Errorf("project replaced default: %+v", a[DefaultName])
	}
	if a["projonly"].Source != SourceProject {
		t.Errorf("projonly %+v", a["projonly"])
	}
	if d := a["noname"]; d.Description != "named by file" || !d.callAll {
		t.Errorf("noname %+v", d)
	}
	if d := a["list"]; fmt.Sprint(d.Tools) != "[read bash]" || len(d.Callable) != 0 {
		t.Errorf("list %+v", d)
	}
	if d := a["comma"]; fmt.Sprint(d.Tools) != "[read]" || fmt.Sprint(d.Callable) != "[list noname]" {
		t.Errorf("comma %+v", d)
	}
	d := a["all"]
	if fmt.Sprint(d.Tools) != fmt.Sprint(baseTools) || d.Effort != "high" || d.ModelRef(nil) != "big" || d.Prompt != "all body\n\nskill body" {
		t.Errorf("all %+v", d)
	}
	// Callable excludes itself, agents without description, and agents that failed to load.
	if want := "[comma default list noname projonly shared]"; fmt.Sprint(d.Callable) != want {
		t.Errorf("all callable %v, want %s", d.Callable, want)
	}
	if a["badmodel"].Err == nil || slices.Contains(cat.Usable(), "badmodel") {
		t.Error("bad model not reported")
	}
	if !slices.Contains(a[DefaultName].Callable, "all") {
		t.Errorf("default callable %v", a[DefaultName].Callable)
	}
}

func TestLoadInvalidYAMLSkipped(t *testing.T) {
	home := t.TempDir()
	writeFiles(t, home, map[string]string{".agents/agents/colon.md": "---\ndescription: Reviews code: bugs first\n---\nbody"})
	cat := Load(testConfig(t, "http://127.0.0.1"), home, t.TempDir())
	if _, ok := cat.Agents["colon"]; ok || len(cat.Warnings) != 1 {
		t.Fatalf("agents %v warnings %q", cat.Agents, cat.Warnings)
	}
	for _, want := range []string{"colon.md: frontmatter is not valid YAML (", "mapping values", "quote values that contain a colon; skipped"} {
		if !strings.Contains(cat.Warnings[0], want) {
			t.Errorf("warning missing %q: %s", want, cat.Warnings[0])
		}
	}
}

func TestLoadUserDefaultAndHomeAsCwd(t *testing.T) {
	home := t.TempDir()
	writeFiles(t, home, map[string]string{".agents/agents/default.md": "---\ntools: [read]\n---\nmine"})
	cat := Load(testConfig(t, "http://127.0.0.1"), home, home)
	if d := cat.Agents[DefaultName]; d.Source != SourceUser || d.Prompt != "mine" {
		t.Fatalf("default %+v", d)
	}
	if len(cat.Warnings) != 0 {
		t.Fatalf("loading home as cwd produced warnings: %v", cat.Warnings)
	}
}

func TestSystemPrompt(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	writeFiles(t, home, map[string]string{
		".agents/AGENTS.md":              "USER-RULES",
		".agents/skills/pre/SKILL.md":    "---\nname: pre\ndescription: preloaded\n---\nPRELOADED",
		".agents/skills/cat/SKILL.md":    "---\nname: cat\ndescription: in catalog\n---\nnot inlined",
		".agents/skills/manual/SKILL.md": "---\nname: manual\ndescription: hidden\ndisable-model-invocation: true\n---\nm",
		".agents/agents/reader.md":       "---\ntools: [read]\nskills: [pre]\n---\nBODY",
		".agents/agents/shell.md":        "---\ntools: [bash]\n---\nSHELL",
	})
	writeFiles(t, cwd, map[string]string{"AGENTS.md": "PROJECT-RULES"})
	cat := Load(testConfig(t, "http://127.0.0.1"), home, cwd)

	got := SystemPrompt(cat.Agents["reader"], cwd, testNow, cat)
	group := fmt.Sprintf(skillsGroupFormat, filepath.Join(home, ".agents/skills"))
	catLine := fmt.Sprintf(skillsLineFormat, "cat", "in catalog")
	order := []string{"BODY", "PRELOADED", "<env>", cwd, parallelCallsHint, "USER-RULES", "PROJECT-RULES", skillsCatalogHint, group, catLine}
	pos := -1
	for _, part := range order {
		i := strings.Index(got, part)
		if i <= pos {
			t.Fatalf("%q missing or out of order in:\n%s", part, got)
		}
		pos = i
	}
	if strings.Contains(got, "manual") || strings.Contains(got, "not inlined") || strings.Contains(got, "- pre:") {
		t.Fatalf("hidden skill or skill body in catalog:\n%s", got)
	}
	if shell := SystemPrompt(cat.Agents["shell"], cwd, testNow, cat); strings.Contains(shell, skillsCatalogHint) {
		t.Fatal("catalog offered to an agent without read")
	}
	if !slices.Contains(cat.Agents["reader"].Tools, tool.ReadName) {
		t.Fatal("reader lost read")
	}
}
