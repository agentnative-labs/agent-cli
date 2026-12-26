package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

// realDir resolves symlinks in a temp directory, since macOS puts it under /var -> /private/var.
func realDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestProjectRoot(t *testing.T) {
	base := realDir(t)
	writeFiles(t, base, map[string]string{"repo/.git/HEAD": "ref", "repo/pkg/sub/x": "", "plain/sub/x": "", "wt/.git": "gitdir: /elsewhere"})
	repo := filepath.Join(base, "repo")
	cases := map[string]string{
		filepath.Join(repo, "pkg", "sub"):     repo,
		repo:                                  repo,
		filepath.Join(base, "plain", "sub"):   filepath.Join(base, "plain", "sub"),
		filepath.Join(base, "wt"):             filepath.Join(base, "wt"),
		filepath.Join(repo, "pkg", "..", "."): repo,
		"":                                    "",
	}
	for cwd, want := range cases {
		if got := ProjectRoot(cwd); got != want {
			t.Errorf("ProjectRoot(%q) = %q, want %q", cwd, got, want)
		}
	}
	link := filepath.Join(realDir(t), "link")
	if err := os.Symlink(filepath.Join(repo, "pkg"), link); err != nil {
		t.Fatal(err)
	}
	if got := ProjectRoot(filepath.Join(link, "sub")); got != repo {
		t.Fatalf("through a symlink: %q, want %q", got, repo)
	}
}

func TestProjectProfileSwitchBetweenRuns(t *testing.T) {
	h := newHarness(t, 10)
	l, state := profileHarness(t, h, "", "fake/primary-a")
	h.srv.Enqueue(llmtest.TextReply("one"), llmtest.TextReply("two"), llmtest.TextReply("three"))
	root := ProjectRoot(h.dir)
	steps := []func(){
		func() {},
		func() {
			if err := config.SwitchProjectProfile(l.ConfigPath, state, root, "b"); err != nil {
				t.Fatal(err)
			}
		},
		// A machine-wide switch does not move a project with its own choice.
		func() { switchTo(t, l, "a") },
	}
	for _, step := range steps {
		step()
		if _, err := h.run(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	var models []string
	for _, r := range h.srv.Requests() {
		models = append(models, r.Model)
	}
	if fmt.Sprint(models) != "[primary-a primary-b primary-b]" {
		t.Fatalf("models %v", models)
	}
	if l.last.Config.ActiveSource != config.SourceProject {
		t.Fatalf("source %q", l.last.Config.ActiveSource)
	}
}
