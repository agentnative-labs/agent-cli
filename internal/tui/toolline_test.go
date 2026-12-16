package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

const (
	testCwd  = "/w/proj"
	testHome = "/home/u"
)

func testDirs() displayDirs { return displayDirs{cwd: testCwd, home: testHome} }

func plainTool(name, summary string, dur time.Duration, failed bool) string {
	return plain(testDirs().newToolEntry(name, summary, dur, failed).render())
}

func TestToolLineColumns(t *testing.T) {
	long := strings.Repeat("n", toolNameColumn+3)
	tests := []struct{ name, summary, want string }{
		{"read", "a.go", "read      a.go"},
		{"webfetch", "https://x.y", "webfetch  https://x.y"},
		{long, "s", long + "  s"},
		{"a\r\nb\tc", "s", "a b c     s"},
		{strings.Repeat("n", toolNameMaxWidth+10), "s", strings.Repeat("n", toolNameMaxWidth) + "  s"},
	}
	for _, tc := range tests {
		if got := plainTool(tc.name, tc.summary, 0, false); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestToolLineNameColours(t *testing.T) {
	pad := func(name string) string { return strings.Repeat(" ", toolNameColumn-len(name)) }
	tests := []struct {
		name  string
		style interface{ Render(...string) string }
	}{
		{"write", styleChange}, {"edit", styleChange}, {"image", styleChange},
		{"bash", styleCode}, {"agent", styleAccent},
		{"read", dim}, {"outline", dim}, {"webfetch", dim}, {"mystery", dim},
	}
	for _, tc := range tests {
		want := tc.style.Render(tc.name) + pad(tc.name) + dim.Render("  x")
		if got := testDirs().newToolEntry(tc.name, "x", 0, false).render(); got != want {
			t.Errorf("%s: got %q, want %q", tc.name, got, want)
		}
	}
	if styleChange.Render("x") == dim.Render("x") || styleChange.Render("x") == styleCode.Render("x") {
		t.Error("change colour is not distinct")
	}
}

func TestToolLineDurationAndError(t *testing.T) {
	tests := []struct {
		dur    time.Duration
		failed bool
		want   string
	}{
		{toolDurationMin - time.Millisecond, false, "bash      ls"},
		{toolDurationMin, false, "bash      ls  1.0s"},
		{75 * time.Second, false, "bash      ls  1m15s"},
		{0, true, "bash      ls (error)"},
		{2 * time.Second, true, "bash      ls  2.0s (error)"},
	}
	for _, tc := range tests {
		if got := plainTool("bash", "ls", tc.dur, tc.failed); got != tc.want {
			t.Errorf("%v failed=%v: got %q, want %q", tc.dur, tc.failed, got, tc.want)
		}
	}
	want := styleCode.Render("bash") + "    " + dim.Render("  ls") + styleError.Render(errorMarker)
	if got := testDirs().newToolEntry("bash", "ls", 0, true).render(); got != want {
		t.Errorf("error marker styling: got %q, want %q", got, want)
	}
}

func TestToolLineShortensPaths(t *testing.T) {
	tests := []struct{ name, summary, want string }{
		{"read", "/w/proj/internal/a.go", "internal/a.go"},
		{"edit", "/w/proj", "."},
		{"read", "/home/u/notes/a.md", "~/notes/a.md"},
		{"write", "/home/u", "~"},
		{"read", "/etc/hosts", "/etc/hosts"},
		{"read", "/w/project2/a.go", "/w/project2/a.go"},
		{"outline", "/w/proj/x.go", "x.go"},
		{"read", "rel/a.go", "rel/a.go"},
		{"webfetch", "/w/proj/x", "/w/proj/x"},
		{"agent", "/w/proj/x", "/w/proj/x"},
	}
	for _, tc := range tests {
		if got, want := plainTool(tc.name, tc.summary, 0, false), fmt.Sprintf("%-*s  %s", toolNameColumn, tc.name, tc.want); got != want {
			t.Errorf("%s %q: got %q, want %q", tc.name, tc.summary, got, want)
		}
	}
}

func TestToolLineBashCdPrefix(t *testing.T) {
	tests := []struct{ summary, want string }{
		{"cd /w/proj && make test", "make test"},
		{"cd /w/proj; make test", "make test"},
		{`cd "/w/proj" && make`, "make"},
		{"cd '/w/proj' ;  make", "make"},
		{"cd /w/proj&&make", "make"},
		{"cd /elsewhere && make", "cd /elsewhere && make"},
		{"cd /w/project2 && make", "cd /w/project2 && make"},
		{"cd /w/proj", "cd /w/proj"},
		{"make && cd /w/proj && x", "make && cd /w/proj && x"},
	}
	for _, tc := range tests {
		if got, want := plainTool("bash", tc.summary, 0, false), "bash      "+tc.want; got != want {
			t.Errorf("%q: got %q, want %q", tc.summary, got, want)
		}
	}
}

func TestToolLineWithoutCwdShortensNothing(t *testing.T) {
	var d displayDirs
	for _, tc := range []struct{ name, summary string }{
		{"read", "/w/proj/a.go"}, {"bash", "cd /w/proj && ls"}, {"read", "/home/u/a"},
	} {
		if got := plain(d.newToolEntry(tc.name, tc.summary, 0, false).render()); !strings.HasSuffix(got, "  "+tc.summary) {
			t.Errorf("%q shortened to %q", tc.summary, got)
		}
	}
	r := NewReducer(newFakeClock().Now)
	r.SetDirs("", testHome)
	if r.dirs != (displayDirs{}) {
		t.Errorf("home without cwd kept: %+v", r.dirs)
	}
}

func TestToolLineControlCharacters(t *testing.T) {
	bidi := string(rune(bidiEmbedLast))
	got := testDirs().newToolEntry("ba\x1b[31msh\x07", "ls\x1b]52;c;aGk=\x07 "+bidi+"/w/proj", 0, true).render()
	// plain would strip a surviving escape sequence, so the literal remains of both texts prove the sanitising.
	if strings.ContainsAny(plain(got), "\x1b\x07"+bidi) || !strings.HasPrefix(plain(got), "ba[31msh ") || !strings.Contains(plain(got), "ls]52;c;aGk=") {
		t.Fatalf("control characters reached the line: %q", got)
	}
}
