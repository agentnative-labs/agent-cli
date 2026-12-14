package tool

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testLimits(t *testing.T) outputLimits {
	t.Helper()
	return outputLimits{total: bashMaxOutput, line: bashMaxLineLen, spillMax: spillMaxBytes, spillDir: filepath.Join(t.TempDir(), "spill")}
}

func reduceAll(lim outputLimits, input string) (string, *reducer) {
	r := newReducer(lim)
	_, _ = r.Write([]byte(input))
	return r.finish(), r
}

func spillFiles(t *testing.T, lim outputLimits) []string {
	t.Helper()
	entries, err := os.ReadDir(lim.spillDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, filepath.Join(lim.spillDir, e.Name()))
	}
	return out
}

func lines(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	return b.String()
}

func TestReduceEscapesAndCarriageReturns(t *testing.T) {
	lim := testLimits(t)
	cases := []struct{ name, in, want string }{
		{"colour and cursor", "\x1b[31mred\x1b[0m \x1b[2K\x1b[1;1Hx\x1b(B\n", "red x\n"},
		{"osc bel and st", "\x1b]0;title\x07a\x1b]8;;http://x\x1b\\b\n", "ab\n"},
		{"progress", "10%\r50%\r100%\ndone\n", "100%\ndone\n"},
		{"crlf", "a\r\nb\r\n", "a\nb\n"},
		{"redraw after escape", "old\r\x1b[Knew\n", "new\n"},
		{"no trailing newline", "a\nb", "a\nb"},
	}
	for _, tc := range cases {
		if got, _ := reduceAll(lim, tc.in); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
	if files := spillFiles(t, lim); len(files) != 0 {
		t.Fatalf("cleanup alone created %v", files)
	}
}

func TestReduceRepeats(t *testing.T) {
	lim := testLimits(t)
	rep := func(s string, n int) string { return strings.Repeat(s+"\n", n) }
	cases := []struct{ name, in, want string }{
		{"two", rep("x", 2), "x\nx\n"},
		{"three", rep("x", 3), "x\n[previous line repeated 2 more times]\n"},
		{"many", rep("x", 37) + "y\n", "x\n[previous line repeated 36 more times]\ny\n"},
		{"apart", "a\nb\na\nb\na\n", "a\nb\na\nb\na\n"},
		{"two runs", rep("a", 3) + rep("b", 4), "a\n[previous line repeated 2 more times]\nb\n[previous line repeated 3 more times]\n"},
	}
	for _, tc := range cases {
		if got, _ := reduceAll(lim, tc.in); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
	if files := spillFiles(t, lim); len(files) != 0 {
		t.Fatalf("collapsing alone created %v", files)
	}
}

func TestReduceLineCapAtRuneBoundary(t *testing.T) {
	lim := testLimits(t)
	lim.line = 9
	in := strings.Repeat("é", 11) + "\n"
	got, _ := reduceAll(lim, in)
	if want := strings.Repeat("é", 4) + " [14 bytes dropped]"; !strings.HasPrefix(got, want+"\n") {
		t.Fatalf("got %q", got)
	}
	files := spillFiles(t, lim)
	if len(files) != 1 || readFile(t, files[0]) != in {
		t.Fatalf("a shortened line must spill the whole line: %v", files)
	}
}

func TestReduceTotalCapSpills(t *testing.T) {
	lim := testLimits(t)
	lim.total = 1000
	in := lines(1000)
	got, _ := reduceAll(lim, in)
	files := spillFiles(t, lim)
	if len(files) != 1 {
		t.Fatalf("files %v", files)
	}
	if readFile(t, files[0]) != in {
		t.Fatal("spill is not the full output")
	}
	for _, want := range []string{"bytes of output omitted", files[0], "1000 lines", "offset and limit"} {
		if !strings.Contains(got, want) {
			t.Errorf("notice lacks %q:\n%s", want, got)
		}
	}
	if len(got) > lim.total+400 {
		t.Fatalf("result %d bytes", len(got))
	}
	fi, err := os.Stat(files[0])
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode: %v %v", fi, err)
	}
	if di, err := os.Stat(lim.spillDir); err != nil || di.Mode().Perm() != spillDirMode {
		t.Fatalf("dir mode: %v %v", di, err)
	}
}

func TestReduceSpillKeepsCleanedOutput(t *testing.T) {
	lim := testLimits(t)
	lim.line = 10
	got, _ := reduceAll(lim, "\x1b[32m"+strings.Repeat("a", 30)+"\x1b[0m\nprogress 1\rprogress 2\n")
	files := spillFiles(t, lim)
	if len(files) != 1 || readFile(t, files[0]) != strings.Repeat("a", 30)+"\nprogress 2\n" {
		t.Fatalf("spill %v", files)
	}
	if !strings.Contains(got, "[20 bytes dropped]") || !strings.Contains(got, "long lines were shortened") || !strings.Contains(got, files[0]) || !strings.Contains(got, "2 lines") {
		t.Fatalf("result %q", got)
	}
}

func TestReduceSpillLimit(t *testing.T) {
	lim := testLimits(t)
	lim.total, lim.spillMax = 1000, 100
	got, _ := reduceAll(lim, lines(1000))
	files := spillFiles(t, lim)
	if len(files) != 1 {
		t.Fatalf("files %v", files)
	}
	content := readFile(t, files[0])
	last := content[strings.LastIndex(strings.TrimSuffix(content, "\n"), "\n")+1:]
	if !strings.HasPrefix(content, "line 1\n") || !strings.Contains(last, "limit of this file") || len(content) > 100+len(last) {
		t.Fatalf("spill content %q", content)
	}
	if !strings.Contains(got, "the file stops at 100 bytes") || !strings.Contains(got, "1000 lines") {
		t.Fatalf("notice %q", got)
	}
}

func TestReduceSpillUnavailable(t *testing.T) {
	lim := testLimits(t)
	lim.total = 1000
	blocker := filepath.Join(t.TempDir(), "file")
	writeFile(t, blocker, "x")
	lim.spillDir = filepath.Join(blocker, "sub")
	got, _ := reduceAll(lim, lines(1000))
	if !strings.Contains(got, "could not be saved") || !strings.Contains(got, "bytes of output omitted") || !strings.HasPrefix(got, "line 1\n") || !strings.HasSuffix(got, "line 1000\n") {
		t.Fatalf("result %q", got)
	}
}

// A spill directory another user could have prepared is not used.
func TestReduceSpillDirRefused(t *testing.T) {
	open := filepath.Join(t.TempDir(), "open")
	if err := os.Mkdir(open, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	for dir, want := range map[string]string{open: "open to other users", link: "is not a directory"} {
		lim := testLimits(t)
		lim.total, lim.spillDir = 1000, dir
		got, _ := reduceAll(lim, lines(1000))
		if !strings.Contains(got, "could not be saved") || !strings.Contains(got, want) {
			t.Fatalf("%s: %q", dir, got)
		}
		for _, d := range []string{open, target} {
			if entries, _ := os.ReadDir(d); len(entries) != 0 {
				t.Fatalf("spill written into %s: %v", d, entries)
			}
		}
	}
}

func TestReduceUnneededSpillRemoved(t *testing.T) {
	lim := testLimits(t)
	lim.total = 1000
	got, _ := reduceAll(lim, strings.Repeat("same\n", 5000))
	if want := "same\n[previous line repeated 4999 more times]\n"; got != want {
		t.Fatalf("got %q", got)
	}
	if files := spillFiles(t, lim); len(files) != 0 {
		t.Fatalf("spill left behind: %v", files)
	}
}

func TestReduceMemoryBound(t *testing.T) {
	lim := testLimits(t)
	lim.total, lim.spillMax = 1000, 1<<20
	r := newReducer(lim)
	chunk := []byte(lines(500))
	for range 200 {
		_, _ = r.Write(chunk)
		if n := len(r.out.head) + len(r.out.tail); n > lim.total {
			t.Fatalf("capBuffer holds %d bytes", n)
		}
		if len(r.pending) > flushSize+lim.line+len(repeatMarker) || len(r.sp.raw) != 0 {
			t.Fatalf("pending %d raw %d", len(r.pending), len(r.sp.raw))
		}
	}
	long := []byte(strings.Repeat("z", 1<<20))
	for range 8 {
		_, _ = r.Write(long)
		if len(r.line) > lineHoldMax || len(r.view.prefix) > lim.line+1 {
			t.Fatalf("line %d prefix %d", len(r.line), len(r.view.prefix))
		}
	}
	got := r.finish()
	if len(got) > lim.total+500 || !strings.Contains(got, "bytes of output omitted") {
		t.Fatalf("result %d bytes", len(got))
	}
	files := spillFiles(t, lim)
	if fi, err := os.Stat(files[0]); err != nil || fi.Size() > lim.spillMax+200 {
		t.Fatalf("spill size: %v %v", fi, err)
	}
}

func TestBashReducesOutput(t *testing.T) {
	b := bash(t.TempDir())
	b.limits = testLimits(t)
	res := run(t, b, args{ArgCommand: `printf '\033[1mbold\033[0m\n'; for i in $(seq 1 200); do echo same; done`})
	if res.IsError || res.Text != "bold\nsame\n[previous line repeated 199 more times]\n" {
		t.Fatalf("%+v", res)
	}
	b.limits.total = 100
	res = run(t, b, args{ArgCommand: "seq 1 1000"})
	if res.IsError || !strings.Contains(res.Text, "omitted") || len(spillFiles(t, b.limits)) != 1 {
		t.Fatalf("%+v", res)
	}
}
