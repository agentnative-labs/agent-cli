package snapshot

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// refTree is the tree a ref of the store points at, empty when the ref is missing.
func refTree(t *testing.T, s *Store, root, ref string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.Dir(root), ref))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(data))
}

// duePrune makes the next Take prune.
func duePrune(t *testing.T, s *Store, root string) {
	t.Helper()
	old := time.Now().Add(-2 * pruneInterval)
	if err := os.Chtimes(filepath.Join(s.Dir(root), pruneStampName), old, old); err != nil {
		t.Fatal(err)
	}
}

func TestPinMovesAndUnpins(t *testing.T) {
	s, root := newStore(t)
	ctx := context.Background()
	writeFile(t, root, "a", "1")
	first := take(t, s, root)
	writeFile(t, root, "a", "2")
	second := take(t, s, root)
	for _, tree := range []string{first, second} {
		if err := s.Pin(ctx, root, "base-R", tree); err != nil {
			t.Fatal(err)
		}
		if got := refTree(t, s, root, pinRefPrefix+"base-R"); got != tree {
			t.Fatalf("pinned %q, want %s", got, tree)
		}
	}
	// The second unpin finds nothing, which is no error.
	for range 2 {
		if err := s.Unpin(ctx, root, "base-R"); err != nil {
			t.Fatal(err)
		}
	}
	if got := refTree(t, s, root, pinRefPrefix+"base-R"); got != "" {
		t.Fatalf("still pinned: %s", got)
	}
	if err := s.Pin(ctx, root, "../x", first); err == nil {
		t.Fatal("pin accepted a bad name")
	}
}

// ageObjects makes every object older than the prune's grace period.
func ageObjects(t *testing.T, s *Store, root string) {
	t.Helper()
	old := time.Now().AddDate(0, 0, -30)
	paths, err := filepath.Glob(filepath.Join(s.Dir(root), "objects", "??", "*"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("objects %q %v", paths, err)
	}
	for _, path := range paths {
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPruneKeepsPinnedTreesOnly(t *testing.T) {
	for _, pinned := range []bool{true, false} {
		s, root := newStore(t)
		ctx := context.Background()
		writeFile(t, root, "a", "1")
		first := take(t, s, root)
		if pinned {
			if err := s.Pin(ctx, root, "base-R", first); err != nil {
				t.Fatal(err)
			}
		}
		ageObjects(t, s, root)
		writeFile(t, root, "a", "2")
		duePrune(t, s, root)
		second := take(t, s, root)
		if _, err := s.Diff(ctx, root, first, second); (err == nil) != pinned {
			t.Fatalf("pinned %v: diff from the old tree: %v", pinned, err)
		}
	}
}

func TestPruneRemovesStalePins(t *testing.T) {
	s, root := newStore(t)
	ctx := context.Background()
	writeFile(t, root, "a", "1")
	stale := take(t, s, root)
	writeFile(t, root, "a", "2")
	fresh := take(t, s, root)
	for name, tree := range map[string]string{"base-OLD": stale, "base-NEW": fresh} {
		if err := s.Pin(ctx, root, name, tree); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-stalePinAge - time.Hour)
	if err := os.Chtimes(filepath.Join(s.Dir(root), pinRefPrefix, "base-OLD"), old, old); err != nil {
		t.Fatal(err)
	}
	ageObjects(t, s, root)
	writeFile(t, root, "a", "3")
	duePrune(t, s, root)
	now := take(t, s, root)
	if got := refTree(t, s, root, pinRefPrefix+"base-OLD"); got != "" {
		t.Errorf("the stale pin still holds %s", got)
	}
	if got := refTree(t, s, root, pinRefPrefix+"base-NEW"); got != fresh {
		t.Errorf("the fresh pin holds %q, want %s", got, fresh)
	}
	// The same prune drops what only the stale pin reached.
	if _, err := s.Diff(ctx, root, stale, now); err == nil {
		t.Error("the stale tree is still stored")
	}
	if _, err := s.Diff(ctx, root, fresh, now); err != nil {
		t.Errorf("the freshly pinned tree is gone: %v", err)
	}
}

func TestPruneRemovesLegacyState(t *testing.T) {
	s, root := newStore(t)
	writeFile(t, root, "a", "1")
	tree := take(t, s, root)
	dir := s.Dir(root)
	writeFile(t, dir, legacyBaselineRef, tree+"\n")
	writeFile(t, dir, legacyPendingFile, "")
	writeFile(t, dir, legacyRunsFile, "")
	duePrune(t, s, root)
	if again := take(t, s, root); again != tree {
		t.Fatalf("tree %s, want %s", again, tree)
	}
	for _, name := range []string{legacyBaselineRef, legacyPendingFile, legacyRunsFile} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Errorf("%s is still there: %v", name, err)
		}
	}
}
