package snapshot

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// emptyTree is git's id of the tree without entries, known to every repository.
const emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// newStore isolates HOME and the state directory and returns a store and an empty project.
func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &Store{StateDir: filepath.Join(os.Getenv("XDG_STATE_HOME"), "agent-cli")}, root
}

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func take(t *testing.T, s *Store, root string) string {
	t.Helper()
	tree, err := s.Take(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

// changed renders a diff as "status path" lines, renames as "renamed old>new".
func changed(t *testing.T, s *Store, root, from, to string) []string {
	t.Helper()
	changes, err := s.Diff(context.Background(), root, from, to)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, c := range changes {
		path := c.Path
		if c.OldPath != "" {
			path = c.OldPath + ">" + c.Path
		}
		out = append(out, string(c.Status)+" "+path)
	}
	return out
}

// userGit runs git in the user's repository for test setup, with no global configuration.
func userGit(t *testing.T, root string, args ...string) {
	t.Helper()
	// A commit can start detached maintenance, which would write under .git while a test compares it.
	fixed := []string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false",
		"-c", "maintenance.auto=false", "-c", "gc.auto=0"}
	cmd := exec.Command("git", append(fixed, args...)...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func TestTakeDetectsChanges(t *testing.T) {
	s, root := newStore(t)
	writeFile(t, root, "keep.txt", "same\n")
	writeFile(t, root, "edit.txt", "one\n")
	writeFile(t, root, "gone.txt", "bye\n")
	writeFile(t, root, "old/name.txt", "a file long enough to be recognised as renamed\n")
	before := take(t, s, root)

	writeFile(t, root, "edit.txt", "two\n")
	writeFile(t, root, "new.txt", "hello\n")
	if err := os.Remove(filepath.Join(root, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, "old"), filepath.Join(root, "renamed")); err != nil {
		t.Fatal(err)
	}
	after := take(t, s, root)

	got := changed(t, s, root, before, after)
	want := []string{"modified edit.txt", "deleted gone.txt", "added new.txt", "renamed old/name.txt>renamed/name.txt"}
	if !slices.Equal(got, want) {
		t.Fatalf("changes %q, want %q", got, want)
	}
	if again := take(t, s, root); again != after {
		t.Fatalf("unchanged tree got a new id: %s vs %s", again, after)
	}
	patch, complete, err := s.Patch(context.Background(), root, before, after, 0, "edit.txt")
	if err != nil || !complete || !strings.Contains(patch, "-one\n+two\n") || strings.Contains(patch, "new.txt") {
		t.Fatalf("patch %v %v:\n%s", complete, err, patch)
	}
}

func TestExcludes(t *testing.T) {
	s, root := newStore(t)
	userGit(t, root, "init", "--quiet")
	writeFile(t, root, ".gitignore", "*.log\n")
	writeFile(t, root, "sub/.gitignore", "local.txt\n")
	writeFile(t, root, ".git/info/exclude", "secret.env\n")
	for _, rel := range []string{"main.go", "x.log", "sub/local.txt", "sub/kept.txt", "secret.env",
		"node_modules/m.js", "build/out.o", "dist/a.js", "target/t", ".venv/v", "venv/v", "__pycache__/c.pyc", "a/.DS_Store"} {
		writeFile(t, root, rel, rel+"\n")
	}
	tree := take(t, s, root)
	got := changed(t, s, root, emptyTree, tree)
	want := []string{"added .gitignore", "added main.go", "added sub/.gitignore", "added sub/kept.txt"}
	if !slices.Equal(got, want) {
		t.Fatalf("snapshot holds %q, want %q", got, want)
	}

	// A file that becomes ignored leaves the snapshot.
	writeFile(t, root, ".gitignore", "*.log\nmain.go\n")
	got = changed(t, s, root, tree, take(t, s, root))
	if !slices.Equal(got, []string{"modified .gitignore", "deleted main.go"}) {
		t.Fatalf("after ignoring main.go: %q", got)
	}
}

func TestSizeAndCountCaps(t *testing.T) {
	s, root := newStore(t)
	s.MaxFileSize = 10
	writeFile(t, root, "small.txt", "small\n")
	writeFile(t, root, "big.txt", strings.Repeat("x", 11))
	tree := take(t, s, root)
	if got := changed(t, s, root, emptyTree, tree); !slices.Equal(got, []string{"added small.txt"}) {
		t.Fatalf("snapshot holds %q", got)
	}
	writeFile(t, root, "small.txt", strings.Repeat("y", 20))
	if got := changed(t, s, root, tree, take(t, s, root)); !slices.Equal(got, []string{"deleted small.txt"}) {
		t.Fatalf("a file grown past the cap: %q", got)
	}

	s.MaxFiles = 2
	writeFile(t, root, "a", "a")
	writeFile(t, root, "b", "b")
	writeFile(t, root, "c", "c")
	if _, err := s.Take(context.Background(), root); !errors.Is(err, ErrTooManyFiles) || !strings.Contains(err.Error(), "more than 2 files") {
		t.Fatalf("err %v", err)
	}
}

func TestGitMissingAndTimeout(t *testing.T) {
	s, root := newStore(t)
	s.Git = filepath.Join(t.TempDir(), "no-git")
	if _, err := s.Take(context.Background(), root); !errors.Is(err, ErrGitMissing) {
		t.Fatalf("err %v", err)
	}
	s2 := &Store{StateDir: s.StateDir, Timeout: time.Nanosecond}
	if _, err := s2.Take(context.Background(), root); !errors.Is(err, ErrTimeout) {
		t.Fatalf("err %v", err)
	}
	s3 := &Store{StateDir: "relative"}
	if _, err := s3.Take(context.Background(), root); !errors.Is(err, ErrNoStateDir) {
		t.Fatalf("err %v", err)
	}
}

func TestConcurrentTake(t *testing.T) {
	s, root := newStore(t)
	for i := range 20 {
		writeFile(t, root, filepath.Join("d", string(rune('a'+i))), strings.Repeat("z", i))
	}
	const takers = 8
	trees := make([]string, takers)
	errs := make([]error, takers)
	var wg sync.WaitGroup
	for i := range takers {
		wg.Go(func() { trees[i], errs[i] = s.Take(context.Background(), root) })
	}
	wg.Wait()
	for i := range takers {
		if errs[i] != nil || trees[i] != trees[0] {
			t.Fatalf("taker %d: %s %v, first %s", i, trees[i], errs[i], trees[0])
		}
	}
}

// A git killed by the timeout leaves its lock files; the next operation must not fail on them.
func TestStaleGitLocksAreRemoved(t *testing.T) {
	s, root := newStore(t)
	ctx := context.Background()
	writeFile(t, root, "a", "a")
	writeFile(t, root, "refs/user.lock", "the user's own file")
	first := take(t, s, root)
	if err := s.SetBaseline(ctx, root, first); err != nil {
		t.Fatal(err)
	}
	dir := s.Dir(root)
	for _, rel := range []string{indexFileName + ".lock", "packed-refs.lock", "HEAD.lock", baselineRef + ".lock", pinRefPrefix + "R.lock"} {
		writeFile(t, dir, rel, "")
	}
	writeFile(t, root, "a", "b")
	second := take(t, s, root)
	if err := s.SetBaseline(ctx, root, first); err != nil {
		t.Fatalf("set baseline: %v", err)
	}
	writeFile(t, dir, baselineRef+".lock", "")
	if moved, err := s.AdvanceBaseline(ctx, root, first, second); !moved || err != nil {
		t.Fatalf("advance baseline: %v %v", moved, err)
	}
	writeFile(t, dir, mixIndexFileName+".lock", "")
	if _, err := s.Mix(ctx, root, first, second, []Change{{Path: "a"}}); err != nil {
		t.Fatalf("mix: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "refs/user.lock")); err != nil {
		t.Fatalf("a lock file in the project was touched: %v", err)
	}
}

func TestStoreIsPrivate(t *testing.T) {
	s, root := newStore(t)
	writeFile(t, root, "a", "a")
	take(t, s, root)
	for _, dir := range []string{s.Dir(root), filepath.Dir(s.Dir(root))} {
		fi, err := os.Stat(dir)
		if err != nil || fi.Mode().Perm() != dirMode {
			t.Fatalf("%s: %v %v", dir, fi.Mode(), err)
		}
	}
	if _, err := os.Stat(filepath.Join(s.Dir(root), "hooks")); !os.IsNotExist(err) {
		t.Fatalf("template hooks were copied: %v", err)
	}
}
