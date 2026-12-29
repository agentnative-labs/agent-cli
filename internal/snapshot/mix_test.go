package snapshot

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func remove(t *testing.T, root, rel string) {
	t.Helper()
	if err := os.Remove(filepath.Join(root, rel)); err != nil {
		t.Fatal(err)
	}
}

func mix(t *testing.T, s *Store, root, from, to string, keep []Change) string {
	t.Helper()
	tree, err := s.Mix(context.Background(), root, from, to, keep)
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func TestMixHoldsBackKeptChanges(t *testing.T) {
	s, root := newStore(t)
	const moved = "a file long enough to be recognised as renamed: "
	for _, kind := range []string{"open", "kept"} {
		writeFile(t, root, kind+"/edit.txt", "one\n")
		writeFile(t, root, kind+"/gone.txt", kind+" bye\n")
		writeFile(t, root, kind+"/old name.txt", moved+kind+"\n")
	}
	from := take(t, s, root)
	for _, kind := range []string{"open", "kept"} {
		writeFile(t, root, kind+"/edit.txt", "two\n")
		writeFile(t, root, kind+"/new.txt", kind+" hello\n")
		remove(t, root, kind+"/gone.txt")
		remove(t, root, kind+"/old name.txt")
		writeFile(t, root, kind+"/new name.txt", moved+kind+"\n")
	}
	to := take(t, s, root)
	changes, err := s.Diff(context.Background(), root, from, to)
	if err != nil || len(changes) != 8 {
		t.Fatalf("changes %+v %v", changes, err)
	}
	var keep []Change
	for _, c := range changes {
		if filepath.Dir(c.Path) == "kept" {
			keep = append(keep, c)
		}
	}

	mixed := mix(t, s, root, from, to, keep)
	want := []string{"modified kept/edit.txt", "deleted kept/gone.txt", "renamed kept/old name.txt>kept/new name.txt", "added kept/new.txt"}
	if got := changed(t, s, root, mixed, to); !slices.Equal(got, want) {
		t.Fatalf("left %q, want %q", got, want)
	}
	want = []string{"modified open/edit.txt", "deleted open/gone.txt", "renamed open/old name.txt>open/new name.txt", "added open/new.txt"}
	if got := changed(t, s, root, from, mixed); !slices.Equal(got, want) {
		t.Fatalf("accepted %q, want %q", got, want)
	}
	if got := mix(t, s, root, from, to, nil); got != to {
		t.Fatalf("nothing kept gave %s, want %s", got, to)
	}
	if got := mix(t, s, root, from, to, changes); got != from {
		t.Fatalf("everything kept gave %s, want %s", got, from)
	}
	if again := take(t, s, root); again != to {
		t.Fatalf("the snapshot index changed: %s, want %s", again, to)
	}
	if _, err := os.Stat(filepath.Join(s.Dir(root), mixIndexFileName)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("temporary index left behind: %v", err)
	}
}

// Each case changes one or two files that stay unopened, next to an opened edit.
func TestMixUnusualEntries(t *testing.T) {
	type step func(t *testing.T, root string)
	symlink := func(target string) step {
		return func(t *testing.T, root string) {
			path := filepath.Join(root, "link")
			if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Fatal(err)
			}
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
		}
	}
	write := func(name, content string) step {
		return func(t *testing.T, root string) {
			if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
				t.Skipf("the filesystem refuses %q: %v", name, err)
			}
		}
	}
	chmod := func(t *testing.T, root string) {
		if err := os.Chmod(filepath.Join(root, "script.sh"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	type testCase struct {
		name          string
		before, after []step
		want          []string
	}
	cases := []testCase{
		{"executable bit", []step{write("script.sh", "run\n")}, []step{chmod}, []string{"modified script.sh"}},
		{"symlink target", []step{symlink("one")}, []step{symlink("two")}, []string{"modified link"}},
		{"file to symlink", []step{write("link", "text\n")}, []step{symlink("two")}, []string{"modified link"}},
		{"added symlink", nil, []step{symlink("two")}, []string{"added link"}},
	}
	for _, name := range []string{"çalışma-日本.txt", "a\ttab.txt", "a\nnewline.txt", `a "quote".txt`} {
		cases = append(cases, testCase{name, []step{write(name, "one\n")},
			[]step{write(name, "two\n"), write(name+".new", "added\n")}, []string{"modified " + name, "added " + name + ".new"}})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, root := newStore(t)
			writeFile(t, root, "open.txt", "1\n")
			for _, do := range tc.before {
				do(t, root)
			}
			from := take(t, s, root)
			writeFile(t, root, "open.txt", "2\n")
			for _, do := range tc.after {
				do(t, root)
			}
			to := take(t, s, root)
			changes, err := s.Diff(context.Background(), root, from, to)
			if err != nil {
				t.Fatal(err)
			}
			keep := slices.DeleteFunc(slices.Clone(changes), func(c Change) bool { return c.Path == "open.txt" })

			mixed := mix(t, s, root, from, to, keep)
			if got := changed(t, s, root, mixed, to); !slices.Equal(got, tc.want) {
				t.Fatalf("left %q, want %q", got, tc.want)
			}
			if got := changed(t, s, root, from, mixed); !slices.Equal(got, []string{"modified open.txt"}) {
				t.Fatalf("accepted %q", got)
			}
			if got := mix(t, s, root, from, to, changes); got != from {
				t.Fatalf("everything kept gave %s, want %s", got, from)
			}
		})
	}
}

// The keep list comes from a review that started at an older base, so some of its entries no
// longer differ from the base that is mixed now.
func TestMixKeptPathWithoutDifference(t *testing.T) {
	s, root := newStore(t)
	const moved = "a file long enough to be recognised as renamed\n"
	writeFile(t, root, "gone.txt", "bye\n")
	writeFile(t, root, "old.txt", moved)
	writeFile(t, root, "open.txt", "1\n")
	start := take(t, s, root)
	remove(t, root, "gone.txt")
	remove(t, root, "old.txt")
	writeFile(t, root, "added.txt", "hello\n")
	writeFile(t, root, "new.txt", moved)
	base := take(t, s, root)
	writeFile(t, root, "open.txt", "2\n")
	to := take(t, s, root)
	keep, err := s.Diff(context.Background(), root, start, base)
	if err != nil || len(keep) != 3 {
		t.Fatalf("keep %+v %v", keep, err)
	}
	if got := mix(t, s, root, base, to, keep); got != to {
		t.Fatalf("mixed %s, want %s: %q", got, to, changed(t, s, root, got, to))
	}
	if got := mix(t, s, root, to, to, keep); got != to {
		t.Fatalf("mixed from itself %s, want %s", got, to)
	}
}

// A path that is a file on one side and a directory on the other cannot hold both.
func TestMixFileReplacedByDirectory(t *testing.T) {
	s, root := newStore(t)
	writeFile(t, root, "a", "file\n")
	from := take(t, s, root)
	remove(t, root, "a")
	writeFile(t, root, "a/b", "a different text\n")
	to := take(t, s, root)
	if got := mix(t, s, root, from, to, []Change{{Path: "a", Status: StatusDeleted}}); got != from {
		t.Fatalf("mixed %s, want %s", got, from)
	}
}
