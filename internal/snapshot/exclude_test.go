package snapshot

import (
	"context"
	"os"
	"slices"
	"testing"
)

func TestImagesAreNotTracked(t *testing.T) {
	s, root := newStore(t)
	writeFile(t, root, ".gitignore", "!*.png\n")
	writeFile(t, root, "edit.png", "one")
	writeFile(t, root, "gone.PNG", "bye")
	writeFile(t, root, "logo.svg", "<svg/>\n")
	writeFile(t, root, "dir.png/code.go", "package a\n")
	before := take(t, s, root)

	writeFile(t, root, "edit.png", "two")
	writeFile(t, root, "new.JpEg", "new")
	remove(t, root, "gone.PNG")
	if after := take(t, s, root); after != before {
		t.Fatalf("image changes moved the tree: %q", changed(t, s, root, before, after))
	}
	writeFile(t, root, "logo.svg", "<svg><script/></svg>\n")
	writeFile(t, root, "dir.png/code.go", "package b\n")
	got := changed(t, s, root, before, take(t, s, root))
	if want := []string{"modified dir.png/code.go", "modified logo.svg"}; !slices.Equal(got, want) {
		t.Fatalf("changes %q, want %q", got, want)
	}
}

func TestLockFilesAreNotTracked(t *testing.T) {
	s, root := newStore(t)
	writeFile(t, root, "go.sum", "one\n")
	writeFile(t, root, "web/yarn.lock", "bye\n")
	writeFile(t, root, "go.mod", "module a\n")
	writeFile(t, root, "package.json", "{}\n")
	writeFile(t, root, "dir/yarn.lock/code.go", "package a\n")
	before := take(t, s, root)

	writeFile(t, root, "go.sum", "two\n")
	writeFile(t, root, "web/pnpm-lock.yaml", "new\n")
	remove(t, root, "web/yarn.lock")
	if after := take(t, s, root); after != before {
		t.Fatalf("lock file changes moved the tree: %q", changed(t, s, root, before, after))
	}
	writeFile(t, root, "go.mod", "module b\n")
	writeFile(t, root, "package.json", "[]\n")
	writeFile(t, root, "dir/yarn.lock/code.go", "package b\n")
	got := changed(t, s, root, before, take(t, s, root))
	if want := []string{"modified dir/yarn.lock/code.go", "modified go.mod", "modified package.json"}; !slices.Equal(got, want) {
		t.Fatalf("changes %q, want %q", got, want)
	}
}

func TestRenameToExcludedIsDeletion(t *testing.T) {
	for _, target := range []string{"main.png", "yarn.lock"} {
		t.Run(target, func(t *testing.T) {
			s, root := newStore(t)
			writeFile(t, root, "main.go", "package main\n")
			before := take(t, s, root)
			if err := os.Rename(root+"/main.go", root+"/"+target); err != nil {
				t.Fatal(err)
			}
			got := changed(t, s, root, before, take(t, s, root))
			if want := []string{"deleted main.go"}; !slices.Equal(got, want) {
				t.Fatalf("changes %q, want %q", got, want)
			}
		})
	}
}

func TestParseRenameAcrossExclude(t *testing.T) {
	const rename = string(letterRenamed) + "100"
	got, err := parseNameStatus([]string{
		rename, "main.go", "main.png",
		rename, "logo.png", "logo.txt",
		rename, "a.png", "b.png",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []Change{{Path: "main.go", Status: StatusDeleted}, {Path: "logo.txt", Status: StatusAdded}}
	if !slices.Equal(got, want) {
		t.Fatalf("changes %+v, want %+v", got, want)
	}
}

// oldBaseline makes a baseline that holds paths, as stores written before the exclude do.
func oldBaseline(t *testing.T, s *Store, root string, paths ...string) string {
	t.Helper()
	ctx := context.Background()
	take(t, s, root)
	p := repo{git: s.gitPath, dir: s.Dir(root), root: root}
	for _, path := range paths {
		if err := p.run(ctx, nil, nil, "update-index", "--add", "--", path); err != nil {
			t.Fatal(err)
		}
	}
	out, err := p.output(ctx, "write-tree")
	if err != nil {
		t.Fatal(err)
	}
	tree := string(out[:len(out)-1])
	if err := s.SetBaseline(ctx, root, tree); err != nil {
		t.Fatal(err)
	}
	return tree
}

func TestBaselineWithImagesIsSilent(t *testing.T) {
	s, root := newStore(t)
	writeFile(t, root, "a.go", "package a\n")
	writeFile(t, root, "old.png", "a file long enough to be recognised as renamed\n")
	writeFile(t, root, "moved.png", "another file long enough to be recognised as renamed\n")
	base := oldBaseline(t, s, root, "old.png", "moved.png")
	if err := os.WriteFile(repo{dir: s.Dir(root)}.pendingFile(), nil, fileMode); err != nil {
		t.Fatal(err)
	}

	r := begin(t, s, root)
	wantBaseline(t, s, root, base)
	if r.Tree == base {
		t.Fatal("the baseline holds no image")
	}
	if got := changed(t, s, root, base, r.Tree); len(got) != 0 {
		t.Fatalf("changes %q", got)
	}
	end(t, s, r, false)

	// An image renamed to a tracked name is new content to review.
	if err := os.Rename(root+"/moved.png", root+"/moved.txt"); err != nil {
		t.Fatal(err)
	}
	tree := take(t, s, root)
	if got := changed(t, s, root, base, tree); !slices.Equal(got, []string{"added moved.txt"}) {
		t.Fatalf("changes %q", got)
	}
	changes, err := s.Diff(context.Background(), root, base, tree)
	if err != nil {
		t.Fatal(err)
	}
	if got := changed(t, s, root, mix(t, s, root, base, tree, changes), tree); !slices.Equal(got, []string{"added moved.txt"}) {
		t.Fatalf("after mix %q", got)
	}
	accept(t, s, root, 1, false)
}
