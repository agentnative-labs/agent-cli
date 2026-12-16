package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestAgentsCommandInstructionsAndProjectAgents(t *testing.T) {
	_, cwd, home := setupWith(t)
	t.Setenv("XDG_CONFIG_HOME", home)
	writeAgents(t, cwd, map[string]string{
		"helper.md": helperAgent,
		"quiet.md":  "---\ninstructions: false\ntools: []\ncatalog: false\n---\nq",
		"bad.md":    "---\ninstructions: maybe\n---\nx",
		"boss.md":   "---\ndescription: boss\ntools: \"read, agent(project:*)\"\n---\nx",
	})
	var stdout, stderr bytes.Buffer
	if code := run([]string{cmdAgents, "--cwd", cwd}, nil, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"quiet (project)\n    model: fake/model\n    tools: \n    subagents: \n    catalog: off\n    instructions: off\n",
		"boss (project)\n    model: fake/model\n    tools: read, outline, agent\n    subagents: helper\n",
		"bad.md: instructions: must be true or false; skipped",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "instructions: off") != 1 {
		t.Errorf("want one instructions: off line:\n%s", out)
	}
}
