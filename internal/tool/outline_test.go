package tool

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const fakeVersion = "Universal Ctags 6.2.1, Copyright (C) 2015-2025 Universal Ctags Team"

// fakeCtags is a shell script standing in for ctags: it answers the probes and, for a real run,
// records its arguments and environment, prints the canned output and exits with code.
type fakeCtags struct {
	version  string
	features string
	out      string
	stderr   string
	exit     int
	hang     bool
}

type fakeEnv struct {
	dir  string
	tool *Outline
	// looked counts the lookPath calls.
	looked *int
}

func newFake(t *testing.T, f fakeCtags) fakeEnv {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake")
	}
	dir := t.TempDir()
	if f.version == "" {
		f.version = fakeVersion
	}
	if f.features == "" {
		f.features = "json  supports json format output"
	}
	writeTestFile(t, filepath.Join(dir, "out"), f.out)
	hang := ""
	if f.hang {
		hang = "sleep 30\n"
	}
	script := fmt.Sprintf(`#!/bin/sh
D=%q
case "$1" in
--version) echo x >> "$D/versions"; [ -e "$D/hangprobe" ] && sleep 30; echo %q; echo second line; exit 0;;
--list-features) echo %q; exit 0;;
esac
printf '%%s\n' "$@" > "$D/args"
env > "$D/env"
%scat "$D/out"
echo %q >&2
exit %d
`, dir, f.version, f.features, hang, f.stderr, f.exit)
	prog := filepath.Join(dir, "ctags")
	writeTestFile(t, prog, script)
	if err := os.Chmod(prog, 0o755); err != nil {
		t.Fatal(err)
	}
	looked := new(int)
	return fakeEnv{dir: dir, looked: looked, tool: &Outline{Cwd: dir, lookPath: func(name string) (string, error) {
		*looked++
		if name == ctagsName {
			return prog, nil
		}
		return "", os.ErrNotExist
	}}}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (e fakeEnv) source(t *testing.T, name string, lines int) string {
	t.Helper()
	writeTestFile(t, filepath.Join(e.dir, name), strings.Repeat("x\n", lines))
	return name
}

func (e fakeEnv) run(t *testing.T, path string) Result {
	t.Helper()
	return e.tool.Run(context.Background(), Call{Args: []byte(fmt.Sprintf(`{"path":%q}`, path))})
}

func (e fakeEnv) read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func tagLine(lang, kind, name string, line int, extra string) string {
	return fmt.Sprintf(`{"_type": "tag", "name": %q, "language": %q, "line": %d, "kind": %q%s}`+"\n", name, lang, line, kind, extra)
}

func scoped(scope, kind string) string {
	return fmt.Sprintf(`, "scope": %q, "scopeKind": %q`, scope, kind)
}

func TestOutlineTextOfNestedPythonSymbols(t *testing.T) {
	out := tagLine("Python", "variable", "X", 3, "") +
		tagLine("Python", "class", "A", 5, `, "end": 13`) +
		tagLine("Python", "variable", "y", 6, scoped("A", "class")) +
		tagLine("Python", "member", "m", 7, `, "signature": "(self, a)"`+scoped("A", "class")+`, "end": 9`) +
		tagLine("Python", "class", "Inner", 11, scoped("A", "class")+`, "end": 13`) +
		tagLine("Python", "member", "q", 12, `, "signature": "(self)"`+scoped("A.Inner", "class")+`, "end": 13`) +
		tagLine("Python", "function", "top", 15, `, "signature": "(a, b=1)", "end": 16`)
	e := newFake(t, fakeCtags{out: out})
	res := e.run(t, e.source(t, "a.py", 16))
	want := strings.Join([]string{
		"a.py (Python, 16 lines, 6 symbols)",
		"3-~4  variable X",
		"5-13  class A",
		"7-9    member m(self, a)",
		"11-13    class Inner",
		"12-13      member q(self)",
		"15-16  function top(a, b=1)",
		outlineEstimateNote,
		outlineStaleNote,
	}, "\n")
	if res.IsError || res.Text != want {
		t.Fatalf("result %+v\nwant\n%s", res, want)
	}
}

func TestOutlineTextOfGoSymbols(t *testing.T) {
	out := tagLine("Go", "package", "main", 1, "") +
		tagLine("Go", "const", "Max", 5, scoped("main", "package")) +
		tagLine("Go", "var", "count", 7, scoped("main", "package")) +
		tagLine("Go", "struct", "Server", 9, scoped("main", "package")+`, "end": 11`) +
		tagLine("Go", "member", "Name", 10, scoped("main.Server", "struct")) +
		tagLine("Go", "interface", "Doer", 13, scoped("main", "package")+`, "end": 15`) +
		tagLine("Go", "methodSpec", "Do", 14, `, "signature": "(x int)"`+scoped("main.Doer", "interface")) +
		tagLine("Go", "func", "Start", 17, `, "signature": "(a int, b string)"`+scoped("main.Server", "struct")+`, "end": 21`) +
		tagLine("Go", "func", "Z", 23, `, "signature": "()"`+scoped("main.Other", "unknown")+`, "end": 23`)
	e := newFake(t, fakeCtags{out: out})
	res := e.run(t, e.source(t, "a.go", 24))
	want := strings.Join([]string{
		"a.go (Go, 24 lines, 7 symbols)",
		"5-~6  const Max",
		"7-~8  var count",
		"9-11  struct Server",
		"13-15  interface Doer",
		// Do is capped one line before its parent's real end, which leaves only its start line.
		"14    methodSpec Do(x int)",
		// Start lies after Server's real end, so it is flat with its scope as a prefix.
		"17-21  func main.Server.Start(a int, b string)",
		"23-23  func main.Other.Z()",
		outlineEstimateNote,
		outlineStaleNote,
	}, "\n")
	if res.IsError || res.Text != want {
		t.Fatalf("result %+v\nwant\n%s", res, want)
	}
}

func TestOutlineKeepsOnlyUsefulSymbols(t *testing.T) {
	out := tagLine("TypeScript", "interface", "Foo", 2, "") +
		tagLine("TypeScript", "method", "bar", 3, scoped("Foo", "interface")) +
		tagLine("TypeScript", "class", "Greeter", 5, "") +
		tagLine("TypeScript", "property", "name", 6, scoped("Greeter", "class")) +
		tagLine("TypeScript", "method", "greet", 8, scoped("Greeter", "class")) +
		tagLine("TypeScript", "constant", "loc", 9, scoped("Greeter.greet", "method")) +
		tagLine("TypeScript", "enum", "Color", 13, "") +
		tagLine("TypeScript", "enumerator", "Red", 13, scoped("Color", "enum")) +
		tagLine("TypeScript", "alias", "Id", 14, "") +
		tagLine("TypeScript", "function", "__anon1a2b", 15, "") +
		tagLine("PHP", "variable", "p", 16, scoped(`App\C`, "class")) +
		tagLine("PHP", "variable", "g", 17, "")
	e := newFake(t, fakeCtags{out: out})
	res := e.run(t, e.source(t, "a.ts", 17))
	want := strings.Join([]string{
		"a.ts (TypeScript, 17 lines, 8 symbols)",
		"2-~4  interface Foo",
		"3-~4    method bar",
		"5-~12  class Greeter",
		"8-~12    method greet",
		"13  enum Color",
		"14-~15  alias Id",
		// p has a scope that matches no listed symbol, so it is flat with the scope as a prefix.
		`16  variable App\C.p`,
		"17  variable g",
		outlineEstimateNote,
		outlineStaleNote,
	}, "\n")
	if res.IsError || res.Text != want {
		t.Fatalf("result %+v\nwant\n%s", res, want)
	}
}

func TestOutlineSymbolLimit(t *testing.T) {
	var out strings.Builder
	for i := 1; i <= outlineMaxSymbols+25; i++ {
		out.WriteString(tagLine("Go", "func", fmt.Sprintf("f%d", i), i, ""))
	}
	e := newFake(t, fakeCtags{out: out.String()})
	res := e.run(t, e.source(t, "big.go", 500))
	lines := strings.Split(res.Text, "\n")
	// header, the maximum, the omitted note, the stale note; the estimated last symbol is not shown
	if len(lines) != outlineMaxSymbols+3 || !strings.Contains(lines[0], "425 symbols") {
		t.Fatalf("%d lines, header %q", len(lines), lines[0])
	}
	if got, want := lines[len(lines)-2], fmt.Sprintf(outlineMore, 25); got != want {
		t.Fatalf("note %q want %q", got, want)
	}
	if lines[outlineMaxSymbols] != fmt.Sprintf("%d  func f%d", outlineMaxSymbols, outlineMaxSymbols) {
		t.Fatalf("last symbol %q", lines[outlineMaxSymbols])
	}
}

func TestOutlineCleansFileText(t *testing.T) {
	long := strings.Repeat("a", outlineMaxSignature+50)
	out := `{"_type": "tag", "name": "f\u0001x\u001b[31m", "language": "Go", "line": 1, "kind": "func\n", "signature": "(a,\n b)\u0007"}` + "\n" +
		tagLine("Go", "func", "g", 2, fmt.Sprintf(`, "signature": %q`, long))
	e := newFake(t, fakeCtags{out: out})
	res := e.run(t, e.source(t, "a.go", 3))
	for _, r := range res.Text {
		if r < ' ' && r != '\n' {
			t.Fatalf("control character %q in %q", r, res.Text)
		}
	}
	lines := strings.Split(res.Text, "\n")
	if lines[1] != "1  func fx[31m(a, b)" {
		t.Fatalf("first symbol %q", lines[1])
	}
	if want := "2-~3  func g" + long[:outlineMaxSignature] + cutMarker; lines[2] != want {
		t.Fatalf("second symbol %q", lines[2])
	}
}

func TestOutlineWithoutSymbolsIsNotAnError(t *testing.T) {
	for _, c := range []struct{ out, lang string }{
		{"", outlineUnknownLang},
		{tagLine("Go", "package", "main", 1, ""), "Go"},
	} {
		e := newFake(t, fakeCtags{out: c.out})
		res := e.run(t, e.source(t, "a.txt", 2))
		want := "a.txt (" + c.lang + ", 2 lines, 0 symbols)\n" + outlineNone
		if res.IsError || res.Text != want {
			t.Fatalf("%+v want %q", res, want)
		}
	}
	e := newFake(t, fakeCtags{})
	writeTestFile(t, filepath.Join(e.dir, "empty.go"), "")
	if res := e.run(t, "empty.go"); res.IsError || !strings.HasPrefix(res.Text, "empty.go (unknown, 0 lines, 0 symbols)") {
		t.Fatalf("empty file: %+v", res)
	}
}

func TestOutlineRecordsArgumentsAndOptions(t *testing.T) {
	e := newFake(t, fakeCtags{out: tagLine("Go", "func", "f", 1, "")})
	e.source(t, "a.go", 1)
	if res := e.run(t, "a.go"); res.IsError {
		t.Fatal(res.Text)
	}
	want := strings.Join([]string{
		"--options=NONE", "--output-format=json", "--sort=no", "--fields=+neKSZl", "-f", "-", filepath.Join(e.dir, "a.go"),
	}, "\n") + "\n"
	if got := e.read(t, "args"); got != want {
		t.Fatalf("args\n%s\nwant\n%s", got, want)
	}
}

func TestOutlineChildDoesNotSeeHiddenEnv(t *testing.T) {
	t.Setenv("OUTLINE_TEST_SECRET", "s3cret")
	t.Setenv("OUTLINE_TEST_VISIBLE", "shown")
	e := newFake(t, fakeCtags{})
	e.tool.HiddenEnv = []string{"OUTLINE_TEST_SECRET"}
	e.source(t, "a.go", 1)
	if res := e.run(t, "a.go"); res.IsError {
		t.Fatal(res.Text)
	}
	env := e.read(t, "env")
	if strings.Contains(env, "OUTLINE_TEST_SECRET") || strings.Contains(env, "s3cret") || !strings.Contains(env, "OUTLINE_TEST_VISIBLE=shown") {
		t.Fatalf("child environment:\n%s", env)
	}
}

func TestOutlineNonZeroExitIsAnErrorWithStderr(t *testing.T) {
	e := newFake(t, fakeCtags{exit: 3, stderr: "ctags: Notice: ignored\nctags: Fatal: broken parser"})
	res := e.run(t, e.source(t, "a.go", 1))
	if !res.IsError || !strings.Contains(res.Text, "exit status 3") || !strings.Contains(res.Text, "broken parser") {
		t.Fatalf("result %+v", res)
	}
}

func TestOutlineHungChildIsKilledAtTimeout(t *testing.T) {
	e := newFake(t, fakeCtags{hang: true})
	e.tool.Timeout = 200 * time.Millisecond
	start := time.Now()
	res := e.run(t, e.source(t, "a.go", 1))
	if !res.IsError || !strings.Contains(res.Text, "timed out") || time.Since(start) > 10*time.Second {
		t.Fatalf("result %+v after %s", res, time.Since(start))
	}
}

func TestOutlineStopsOnCancellation(t *testing.T) {
	e := newFake(t, fakeCtags{hang: true})
	e.source(t, "a.go", 1)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	start := time.Now()
	res := e.tool.Run(ctx, Call{Args: []byte(`{"path":"a.go"}`)})
	if !res.IsError || !strings.Contains(res.Text, context.Canceled.Error()) || time.Since(start) > 10*time.Second {
		t.Fatalf("result %+v after %s", res, time.Since(start))
	}
}
