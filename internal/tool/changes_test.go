package tool

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/semiherdogan/agent-cli/internal/snapshot"
)

// newChanges returns the tool over an empty project with a baseline of its current state.
func newChanges(t *testing.T, files map[string]string) (*Changes, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	root := t.TempDir()
	c := &Changes{Store: &snapshot.Store{StateDir: os.Getenv("XDG_STATE_HOME")}, Root: root}
	writeProject(t, root, files)
	return c, root
}

func writeProject(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		if err := os.WriteFile(filepath.Join(root, rel), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func setBaseline(t *testing.T, c *Changes) string {
	t.Helper()
	tree, err := c.Store.Take(context.Background(), c.Root)
	if err == nil {
		err = c.Store.SetBaseline(context.Background(), c.Root, tree)
	}
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func callChanges(t *testing.T, c *Changes, runID, path string) Result {
	t.Helper()
	args := map[string]string{}
	if path != "" {
		args[ArgPath] = path
	}
	b, _ := json.Marshal(args)
	return NewRegistry(c).Run(context.Background(), ChangesName, Call{RunID: runID, Args: b})
}

func TestChangesListsAndDiffs(t *testing.T) {
	c, root := newChanges(t, map[string]string{"a.txt": "one\n", "gone.txt": "x\n"})
	base := setBaseline(t, c)
	writeProject(t, root, map[string]string{"a.txt": "two\n", "new.txt": "hello\n"})
	if err := os.Remove(filepath.Join(root, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	res := callChanges(t, c, "RUN1", "")
	for _, want := range []string{"(3 files)", "modified a.txt\n", "deleted gone.txt\n", "added new.txt\n", "-one\n+two\n", "+hello\n"} {
		if res.IsError || !strings.Contains(res.Text, want) {
			t.Fatalf("missing %q:\n%s", want, res.Text)
		}
	}
	rev, ok := c.Reviewed("RUN1")
	if !ok || !rev.Complete || rev.From != base || rev.Tree == base {
		t.Fatalf("review %+v %v", rev, ok)
	}
	c.Forget(context.Background(), "RUN1")
	if _, ok := c.Reviewed("RUN1"); ok {
		t.Fatal("forgotten run still reported")
	}
}

func TestChangesTooLargeAndPerPath(t *testing.T) {
	c, root := newChanges(t, map[string]string{"small.txt": "s\n"})
	setBaseline(t, c)
	big := strings.Repeat("a line of the big file\n", changesMaxOutput/10)
	writeProject(t, root, map[string]string{"big.txt": big, "small.txt": "t\n"})

	res := callChanges(t, c, "R", "")
	if res.IsError || !strings.Contains(res.Text, "added big.txt\nmodified small.txt\n") || !strings.Contains(res.Text, "call changes with path") || strings.Contains(res.Text, "@@") {
		t.Fatalf("listing:\n%.500s", res.Text)
	}
	if rev, _ := c.Reviewed("R"); rev.Complete || !slices.Equal(rev.Missing, []string{"big.txt", "small.txt"}) {
		t.Fatalf("review %+v", rev)
	}

	// Later edits are not seen: the run keeps the tree of its first call.
	writeProject(t, root, map[string]string{"small.txt": "u\n", "later.txt": "l\n"})
	res = callChanges(t, c, "R", filepath.Join(root, "small.txt"))
	if res.IsError || !strings.Contains(res.Text, "-s\n+t\n") {
		t.Fatalf("small.txt diff:\n%s", res.Text)
	}
	if res = callChanges(t, c, "R", "later.txt"); !strings.Contains(res.Text, "has not changed") {
		t.Fatalf("later.txt: %s", res.Text)
	}
	if rev, _ := c.Reviewed("R"); rev.Complete || !slices.Equal(rev.Missing, []string{"big.txt"}) {
		t.Fatalf("review %+v", rev)
	}
	res = callChanges(t, c, "R", "./big.txt")
	if res.IsError || !strings.Contains(res.Text, "was cut") || !strings.Contains(res.Text, "/reviewed") || len(res.Text) > changesMaxOutput+300 {
		t.Fatalf("big.txt: %d bytes", len(res.Text))
	}
	// A cut diff was not seen in full, so the file stays missing.
	if rev, _ := c.Reviewed("R"); rev.Complete || !slices.Equal(rev.Missing, []string{"big.txt"}) {
		t.Fatalf("review %+v", rev)
	}
}

func TestChangesListingCap(t *testing.T) {
	c, root := newChanges(t, map[string]string{})
	c.maxListed = 2
	setBaseline(t, c)
	writeProject(t, root, map[string]string{"a.txt": "a\n", "b.txt": "b\n", "c.txt": "c\n"})

	res := callChanges(t, c, "R", "")
	if res.IsError || !strings.Contains(res.Text, "(3 files)") || !strings.Contains(res.Text, "added b.txt\nand 1 more files;") ||
		strings.Contains(res.Text, "c.txt") || strings.Contains(res.Text, "@@") {
		t.Fatalf("listing:\n%s", res.Text)
	}
	for _, path := range []string{"a.txt", "b.txt", "c.txt"} {
		if res := callChanges(t, c, "R", path); res.IsError || !strings.Contains(res.Text, "@@") {
			t.Fatalf("%s: %s", path, res.Text)
		}
	}
	if rev, _ := c.Reviewed("R"); rev.Complete || !slices.Equal(rev.Missing, []string{"c.txt"}) {
		t.Fatalf("review %+v", rev)
	}
}

func TestChangesWithoutBaselineOrGit(t *testing.T) {
	c, root := newChanges(t, map[string]string{"a.txt": "a\n"})
	if res := callChanges(t, c, "R", ""); res.IsError || res.Text != changesNewBase {
		t.Fatalf("first call: %+v", res)
	}
	if base, ok, err := c.Store.Baseline(context.Background(), root); !ok || err != nil {
		t.Fatalf("no baseline after the first call: %s %v", base, err)
	}
	if rev, ok := c.Reviewed("R"); !ok || !rev.Complete {
		t.Fatalf("review %+v", rev)
	}
	// A call outside a run is answered but not remembered.
	writeProject(t, root, map[string]string{"a.txt": "b\n"})
	if res := callChanges(t, c, "", ""); !strings.Contains(res.Text, "modified a.txt") {
		t.Fatalf("outside a run: %s", res.Text)
	}
	if _, ok := c.Reviewed(""); ok {
		t.Fatal("a call without a run id was remembered")
	}

	off := &Changes{Store: &snapshot.Store{StateDir: c.Store.StateDir, Git: filepath.Join(t.TempDir(), "no-git")}, Root: root}
	if res := callChanges(t, off, "R", ""); !res.IsError || !strings.Contains(res.Text, "git") {
		t.Fatalf("without git: %+v", res)
	}
	off.Store.Disable(errors.New("because"))
	if res := callChanges(t, off, "R", ""); !res.IsError || !strings.Contains(res.Text, "review tracking is off: because") {
		t.Fatalf("disabled: %+v", res)
	}
}
