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

	"github.com/agentnative-labs/agent-cli/internal/snapshot"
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

// wantUnopened checks which of the changed files the run did not open.
func wantUnopened(t *testing.T, c *Changes, runID string, changed int, want ...string) {
	t.Helper()
	rev, ok := c.Reviewed(runID)
	var got []string
	for _, ch := range rev.Unopened {
		got = append(got, ch.Path)
	}
	if !ok || rev.Changed != changed || !slices.Equal(got, want) {
		t.Fatalf("unopened %q of %d (%v), want %q of %d", got, rev.Changed, ok, want, changed)
	}
}

func recordRead(c *Changes, runID, cwd, path string) {
	b, _ := json.Marshal(readArgs{Path: path})
	c.RecordRead(runID, cwd, b)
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
	if !ok || rev.From != base || rev.Tree == base {
		t.Fatalf("review %+v %v", rev, ok)
	}
	wantUnopened(t, c, "RUN1", 3)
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
	wantUnopened(t, c, "R", 2, "big.txt", "small.txt")

	// Later edits are not seen: the run keeps the tree of its first call.
	writeProject(t, root, map[string]string{"small.txt": "u\n", "later.txt": "l\n"})
	res = callChanges(t, c, "R", filepath.Join(root, "small.txt"))
	if res.IsError || !strings.Contains(res.Text, "-s\n+t\n") {
		t.Fatalf("small.txt diff:\n%s", res.Text)
	}
	if res = callChanges(t, c, "R", "later.txt"); !strings.Contains(res.Text, "has not changed") {
		t.Fatalf("later.txt: %s", res.Text)
	}
	wantUnopened(t, c, "R", 2, "big.txt")
	res = callChanges(t, c, "R", "./big.txt")
	if res.IsError || !strings.Contains(res.Text, "was cut; read the file") || len(res.Text) > changesMaxOutput+300 {
		t.Fatalf("big.txt: %d bytes", len(res.Text))
	}
	// A cut diff counts: its note sends the reviewer to the file.
	wantUnopened(t, c, "R", 2)
}

func TestChangesCountsReads(t *testing.T) {
	c, root := newChanges(t, map[string]string{"gone.txt": "x\n", "old.txt": "a file long enough to be recognised as renamed\n"})
	c.maxListed = 6
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	setBaseline(t, c)
	for _, rel := range []string{"gone.txt", "old.txt"} {
		if err := os.Remove(filepath.Join(root, rel)); err != nil {
			t.Fatal(err)
		}
	}
	// One file more than the listing holds, so the full diff is never returned.
	writeProject(t, root, map[string]string{"abs.txt": "1\n", "early.txt": "2\n", "new.txt": "a file long enough to be recognised as renamed\n",
		"sub/rel.txt": "3\n", "sub/link.txt": "4\n", "sub/other.txt": "5\n"})
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}

	recordRead(c, "R", root, "early.txt")
	if _, ok := c.Reviewed("R"); ok {
		t.Fatal("a read alone passed for a review")
	}
	callChanges(t, c, "R", "")
	wantUnopened(t, c, "R", 7, "abs.txt", "new.txt", "sub/link.txt", "sub/other.txt", "sub/rel.txt")
	recordRead(c, "R", root, filepath.Join(root, "abs.txt"))
	recordRead(c, "R", root, "./sub/../new.txt")
	recordRead(c, "R", filepath.Join(root, "sub"), "rel.txt")
	recordRead(c, "R", filepath.Join(link, "sub"), "link.txt")
	recordRead(c, "OTHER", root, "sub/other.txt")
	wantUnopened(t, c, "R", 7, "sub/other.txt")
}

func TestChangesListingCap(t *testing.T) {
	c, root := newChanges(t, map[string]string{"z.txt": "z\n"})
	c.maxListed = 2
	setBaseline(t, c)
	writeProject(t, root, map[string]string{"a.txt": "a\n", "b.txt": "b\n", "c.txt": "c\n"})
	if err := os.Remove(filepath.Join(root, "z.txt")); err != nil {
		t.Fatal(err)
	}

	res := callChanges(t, c, "R", "")
	if res.IsError || !strings.Contains(res.Text, "(4 files)") || !strings.Contains(res.Text, "added b.txt\n\nOnly the first 2 files are listed, 2 more are not.") ||
		!strings.Contains(res.Text, "Open each listed file: call changes with path") || !strings.Contains(res.Text, "next review round") || !strings.Contains(res.Text, "/reviewed") ||
		strings.Contains(res.Text, "c.txt") || strings.Contains(res.Text, "@@") {
		t.Fatalf("listing:\n%s", res.Text)
	}
	for _, path := range []string{"a.txt", "b.txt"} {
		if res := callChanges(t, c, "R", path); res.IsError || !strings.Contains(res.Text, "@@") {
			t.Fatalf("%s: %s", path, res.Text)
		}
	}
	// The listing did not show the deleted z.txt, so it does not count either.
	wantUnopened(t, c, "R", 4, "c.txt", "z.txt")
}

func TestChangesDeletedFileNeedsListing(t *testing.T) {
	c, root := newChanges(t, map[string]string{"a.txt": "a\n", "gone.txt": "x\n"})
	setBaseline(t, c)
	writeProject(t, root, map[string]string{"a.txt": "b\n"})
	if err := os.Remove(filepath.Join(root, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	callChanges(t, c, "R", "a.txt")
	wantUnopened(t, c, "R", 2, "gone.txt")

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if res := c.Run(cancelled, Call{RunID: "R", Args: json.RawMessage(`{}`)}); !res.IsError {
		t.Fatalf("listing with a cancelled context: %s", res.Text)
	}
	wantUnopened(t, c, "R", 2, "gone.txt")

	if res := callChanges(t, c, "R", "gone.txt"); res.IsError || !strings.Contains(res.Text, "-x\n") {
		t.Fatalf("gone.txt: %s", res.Text)
	}
	wantUnopened(t, c, "R", 2)
}

func TestChangesWithoutBaselineOrGit(t *testing.T) {
	c, root := newChanges(t, map[string]string{"a.txt": "a\n"})
	if res := callChanges(t, c, "R", ""); res.IsError || res.Text != changesNewBase {
		t.Fatalf("first call: %+v", res)
	}
	if base, ok, err := c.Store.Baseline(context.Background(), root); !ok || err != nil {
		t.Fatalf("no baseline after the first call: %s %v", base, err)
	}
	wantUnopened(t, c, "R", 0)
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
