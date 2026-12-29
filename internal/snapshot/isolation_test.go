package snapshot

import (
	"context"
	"crypto/sha256"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// digestTree maps every file under dir to the sha256 of its content.
func digestTree(t *testing.T, dir string) map[string][32]byte {
	t.Helper()
	out := map[string][32]byte{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		out[path] = sha256.Sum256(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// digestChanges lists how two digests of dir differ, as sorted "status path" entries relative to dir.
func digestChanges(t *testing.T, dir string, before, after map[string][32]byte) []string {
	t.Helper()
	var out []string
	add := func(status, path string) {
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, status+" "+rel)
	}
	for path, sum := range before {
		if got, ok := after[path]; !ok {
			add("removed", path)
		} else if got != sum {
			add("modified", path)
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			add("added", path)
		}
	}
	slices.Sort(out)
	return out
}

func TestUserRepositoryUntouched(t *testing.T) {
	s, root := newStore(t)
	userGit(t, root, "init", "--quiet")
	writeFile(t, root, "tracked.txt", "v1\n")
	userGit(t, root, "add", "tracked.txt")
	userGit(t, root, "commit", "--quiet", "-m", "first")
	writeFile(t, root, "tracked.txt", "v2\n")
	writeFile(t, root, "untracked.txt", "new\n")
	gitDir := filepath.Join(root, ".git")
	before := digestTree(t, gitDir)

	// A GIT_DIR or GIT_INDEX_FILE in the parent environment must not redirect anything.
	t.Setenv("GIT_DIR", gitDir)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(gitDir, "index"))
	t.Setenv("GIT_WORK_TREE", t.TempDir())
	first := take(t, s, root)
	writeFile(t, root, "tracked.txt", "v3\n")
	second := take(t, s, root)
	if err := s.Pin(context.Background(), root, "run1", second); err != nil {
		t.Fatal(err)
	}
	if err := s.Unpin(context.Background(), root, "run1"); err != nil {
		t.Fatal(err)
	}
	if got := changed(t, s, root, first, second); !slices.Equal(got, []string{"modified tracked.txt"}) {
		t.Fatalf("changes %q", got)
	}
	project := digestTree(t, root)
	if got := mix(t, s, root, first, second, []Change{{Path: "tracked.txt", Status: StatusModified}}); got != first {
		t.Fatalf("mixed %s, want %s", got, first)
	}
	if diff := digestChanges(t, root, project, digestTree(t, root)); len(diff) > 0 {
		t.Fatalf("Mix changed the user's project: %q", diff)
	}
	if diff := digestChanges(t, gitDir, before, digestTree(t, gitDir)); len(diff) > 0 {
		t.Fatalf("the user's .git changed: %q", diff)
	}
	if got := changed(t, s, root, emptyTree, first); !slices.Equal(got, []string{"added tracked.txt", "added untracked.txt"}) {
		t.Fatalf("snapshot holds %q", got)
	}
}

func TestCommitDoesNotChangeDiff(t *testing.T) {
	s, root := newStore(t)
	userGit(t, root, "init", "--quiet")
	writeFile(t, root, "a.txt", "one\n")
	base := take(t, s, root)
	writeFile(t, root, "a.txt", "two\n")
	before := take(t, s, root)
	userGit(t, root, "add", "a.txt")
	userGit(t, root, "commit", "--quiet", "-m", "c")
	after := take(t, s, root)
	if before != after {
		t.Fatalf("a commit changed the snapshot: %s vs %s", before, after)
	}
	if got := changed(t, s, root, base, after); !slices.Equal(got, []string{"modified a.txt"}) {
		t.Fatalf("changes %q", got)
	}
}

func TestPatchBinaryAndLimit(t *testing.T) {
	s, root := newStore(t)
	writeFile(t, root, "bin", "a\x00b")
	writeFile(t, root, "text", strings.Repeat("line\n", 100))
	tree := take(t, s, root)
	patch, complete, err := s.Patch(context.Background(), root, emptyTree, tree, 0)
	if err != nil || !complete || !strings.Contains(patch, "Binary files /dev/null and b/bin differ") {
		t.Fatalf("patch %v %v:\n%s", complete, err, patch)
	}
	cut, complete, err := s.Patch(context.Background(), root, emptyTree, tree, 50)
	if err != nil || complete || len(cut) != 50 || !strings.HasPrefix(patch, cut) {
		t.Fatalf("limited patch %v %v %d", complete, err, len(cut))
	}
}
