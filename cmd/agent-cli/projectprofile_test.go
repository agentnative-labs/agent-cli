package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/agent"
)

// projectDir enters a subdirectory of a fresh git project and returns the project's root.
func projectDir(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "repo")
	for _, dir := range []string{filepath.Join(root, ".git"), filepath.Join(root, "sub")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(filepath.Join(root, "sub"))
	if got := agent.ProjectRoot(filepath.Join(root, "sub")); got != root {
		t.Fatalf("root %q, want %q", got, root)
	}
	return root
}

func TestProfileProjectCommand(t *testing.T) {
	profileEnv(t)
	root := projectDir(t)
	if code, out, errOut := runOut(t, cmdProfile, "--project", "b"); code != exitOK || out != "stored profile for project "+root+": b\n" {
		t.Fatalf("store: %d %q %q", code, out, errOut)
	}
	projects := filepath.Join(filepath.Dir(stateFile()), "projects")
	entries, _ := os.ReadDir(projects)
	if len(entries) != 1 {
		t.Fatalf("project files %v", entries)
	}
	if data, _ := os.ReadFile(filepath.Join(projects, entries[0].Name())); string(data) != "b\n"+root+"\n" {
		t.Fatalf("project file %q", data)
	}
	code, out, _ := runOut(t, cmdProfile)
	if code != exitOK || !strings.HasPrefix(out, "profile: b (project state)\n") || !strings.HasSuffix(out, "\nproject: "+root+"\n") {
		t.Fatalf("show: %q", out)
	}
	want := "stored profile: a\nnote: this project uses profile b from project state; it wins over the stored profile here (agent-cli profile --clear --project removes it)\n"
	if code, out, _ := runOut(t, cmdProfile, "a"); code != exitOK || out != want {
		t.Fatalf("global switch: %q", out)
	}
	if code, _, _ := runOut(t, cmdProfile, "--project"); code != exitUsage {
		t.Fatalf("project alone: %d", code)
	}
	if code, out, _ := runOut(t, cmdProfile, "--clear", "--project"); code != exitOK || out != "project profile cleared for "+root+"\n" {
		t.Fatalf("clear: %d %q", code, out)
	}
	code, out, _ = runOut(t, cmdProfile)
	if code != exitOK || !strings.HasPrefix(out, "profile: a (state file)\n") || strings.Contains(out, "project:") {
		t.Fatalf("show after clear: %q", out)
	}
	if code, out, _ := runOut(t, cmdProfile, "b"); code != exitOK || out != "stored profile: b\n" {
		t.Fatalf("global switch without override: %q", out)
	}
}
