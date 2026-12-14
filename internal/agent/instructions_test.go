package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func promptFor(t *testing.T, cwd string) string {
	t.Helper()
	cat := Load(testConfig(t, "http://127.0.0.1"), t.TempDir(), cwd)
	return SystemPrompt(cat.Agents[DefaultName], cwd, testNow, cat)
}

func assertOrder(t *testing.T, got string, parts ...string) {
	t.Helper()
	pos := -1
	for _, part := range parts {
		i := strings.Index(got, part)
		if i <= pos {
			t.Fatalf("%q missing or out of order in:\n%s", part, got)
		}
		pos = i
	}
}

func TestInstructionsFromGitRoot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "repo")
	cwd := filepath.Join(root, "pkg", "sub")
	writeFiles(t, base, map[string]string{
		"AGENTS.md":              "ABOVE-ROOT",
		"repo/.git/HEAD":         "ref",
		"repo/AGENTS.md":         "ROOT-RULES",
		"repo/pkg/AGENTS.md":     "MIDDLE-RULES",
		"repo/pkg/sub/AGENTS.md": "CWD-RULES",
	})
	got := promptFor(t, cwd)
	assertOrder(t, got, "ROOT-RULES", "MIDDLE-RULES", "CWD-RULES")
	if strings.Contains(got, "ABOVE-ROOT") {
		t.Fatal("read AGENTS.md above the git root")
	}
	if !strings.Contains(got, "Project instructions from "+filepath.Join(root, agentsFile)) {
		t.Fatalf("root file not labelled with its path:\n%s", got)
	}
}

func TestInstructionsGitFileCounts(t *testing.T) {
	base := t.TempDir()
	cwd := filepath.Join(base, "wt", "sub")
	writeFiles(t, base, map[string]string{
		"wt/.git":          "gitdir: /elsewhere",
		"wt/AGENTS.md":     "WORKTREE-ROOT",
		"wt/sub/AGENTS.md": "SUB",
	})
	assertOrder(t, promptFor(t, cwd), "WORKTREE-ROOT", "SUB")
}

func TestInstructionsWithoutGitRoot(t *testing.T) {
	base := t.TempDir()
	cwd := filepath.Join(base, "a", "b")
	writeFiles(t, base, map[string]string{"AGENTS.md": "TOP", "a/AGENTS.md": "MID", "a/b/AGENTS.md": "CWD-ONLY"})
	got := promptFor(t, cwd)
	if !strings.Contains(got, "CWD-ONLY") || strings.Contains(got, "MID") || strings.Contains(got, "TOP") {
		t.Fatalf("expected cwd only:\n%s", got)
	}
}

func TestInstructionsPickUpNewFile(t *testing.T) {
	base := t.TempDir()
	cwd := filepath.Join(base, "sub")
	writeFiles(t, base, map[string]string{".git/HEAD": "ref", "sub/x": ""})
	if strings.Contains(promptFor(t, cwd), "LATE") {
		t.Fatal("unexpected content")
	}
	if err := os.WriteFile(filepath.Join(base, agentsFile), []byte("LATE"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(promptFor(t, cwd), "LATE") {
		t.Fatal("file created after start not picked up")
	}
}
