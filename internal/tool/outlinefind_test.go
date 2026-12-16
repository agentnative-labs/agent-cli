package tool

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOutlineRejectsBadInputBeforeRunningCtags(t *testing.T) {
	e := newFake(t, fakeCtags{})
	if err := os.Mkdir(filepath.Join(e.dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	big := filepath.Join(e.dir, "big.txt")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(outlineMaxFile + 1); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	for path, want := range map[string]string{"sub": "is a directory", "nope.go": "no such file", "big.txt": "outline reads files up to 2 MiB"} {
		res := e.run(t, path)
		if !res.IsError || !strings.Contains(res.Text, want) {
			t.Fatalf("%s: %+v, want %q", path, res, want)
		}
	}
	if *e.looked != 0 {
		t.Fatalf("the program was looked up %d times", *e.looked)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "args")); !os.IsNotExist(err) {
		t.Fatalf("ctags ran: %v", err)
	}
}

func TestOutlineWithoutCtagsIsAToolError(t *testing.T) {
	o := &Outline{Cwd: t.TempDir(), lookPath: func(string) (string, error) { return "", os.ErrNotExist }}
	writeTestFile(t, filepath.Join(o.Cwd, "a.go"), "package a\n")
	res := o.Run(context.Background(), Call{Args: []byte(`{"path":"a.go"}`)})
	for _, want := range []string{ctagsNotFound, "brew install universal-ctags", "universal-ctags package", "read the file directly"} {
		if !res.IsError || !strings.Contains(res.Text, want) {
			t.Fatalf("result %+v, want %q", res, want)
		}
	}
}

func TestOutlineRemembersDiscovery(t *testing.T) {
	e := newFake(t, fakeCtags{out: tagLine("Go", "func", "f", 1, "")})
	e.source(t, "a.go", 1)
	for range 3 {
		if res := e.run(t, "a.go"); res.IsError {
			t.Fatal(res.Text)
		}
	}
	if got := strings.Count(e.read(t, "versions"), "x"); got != 1 {
		t.Fatalf("version check ran %d times", got)
	}
}

func TestFindCtagsRejectsBSDCtags(t *testing.T) {
	e := newFake(t, fakeCtags{version: "ctags: illegal option -- -"})
	path, version, problem := findCtags(context.Background(), e.tool.lookPath, nil)
	if path != "" || version != "" || !strings.Contains(problem, "is not Universal Ctags") || !strings.Contains(problem, "BSD") {
		t.Fatalf("%q %q %q", path, version, problem)
	}
}

func TestFindCtagsRejectsMissingJSON(t *testing.T) {
	e := newFake(t, fakeCtags{features: "yaml  linked with library for parsing yaml input"})
	path, _, problem := findCtags(context.Background(), e.tool.lookPath, nil)
	if path != "" || !strings.Contains(problem, "built without JSON support") {
		t.Fatalf("%q %q", path, problem)
	}
}

func TestFindCtagsAcceptsUniversalCtagsWithJSON(t *testing.T) {
	e := newFake(t, fakeCtags{})
	path, version, problem := findCtags(context.Background(), e.tool.lookPath, nil)
	if path != filepath.Join(e.dir, "ctags") || version != fakeVersion || problem != "" {
		t.Fatalf("%q %q %q", path, version, problem)
	}
}

func TestFindCtagsNothingFound(t *testing.T) {
	path, _, problem := findCtags(context.Background(), func(string) (string, error) { return "", os.ErrNotExist }, nil)
	if path != "" || problem != ctagsNotFound {
		t.Fatalf("%q %q", path, problem)
	}
}

func TestFindCtagsTriesCandidatesInOrder(t *testing.T) {
	bsd := newFake(t, fakeCtags{version: "usage: ctags [-BFTaduwvx]"})
	good := newFake(t, fakeCtags{})
	paths := map[string]string{
		ctagsName:          filepath.Join(bsd.dir, "ctags"),
		universalCtagsName: filepath.Join(good.dir, "ctags"),
		ctagsHomebrew:      filepath.Join(bsd.dir, "ctags"),
	}
	var asked []string
	look := func(name string) (string, error) {
		asked = append(asked, name)
		if p, ok := paths[name]; ok {
			return p, nil
		}
		return "", os.ErrNotExist
	}
	path, _, problem := findCtags(context.Background(), look, nil)
	if path != paths[universalCtagsName] || problem != "" {
		t.Fatalf("%q %q", path, problem)
	}
	if got := strings.Join(asked, " "); got != ctagsName+" "+uctagsName+" "+universalCtagsName {
		t.Fatalf("looked up %q", got)
	}
	if got := strings.Count(bsd.read(t, "versions"), "x"); got != 1 {
		t.Fatalf("BSD candidate probed %d times", got)
	}
}
