package snapshot

import (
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

// An image renamed to a tracked name is new content to review.
func TestRenameFromExcludedIsAddition(t *testing.T) {
	s, root := newStore(t)
	writeFile(t, root, "logo.png", "text after all\n")
	before := take(t, s, root)
	if err := os.Rename(root+"/logo.png", root+"/logo.txt"); err != nil {
		t.Fatal(err)
	}
	if got := changed(t, s, root, before, take(t, s, root)); !slices.Equal(got, []string{"added logo.txt"}) {
		t.Fatalf("changes %q", got)
	}
}
