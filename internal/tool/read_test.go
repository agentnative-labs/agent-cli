package tool

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestReadLineCap(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("a", 499) + strings.Repeat("é", 3) + "\n"
	writeFile(t, filepath.Join(dir, "f.txt"), "short\n"+long+strings.Repeat("b", 20000)+"\nlast\n")
	rd := Read{Cwd: dir}

	res := run(t, rd, args{ArgPath: "f.txt"})
	want2 := fmt.Sprintf("     2\t%s [%d bytes dropped; call read with limit=1 to see up to 8192 bytes of this line]\n", strings.Repeat("a", 499), 6)
	for _, want := range []string{"     1\tshort\n", want2, "     4\tlast\n"} {
		if !strings.Contains(res.Text, want) {
			t.Fatalf("missing %q in %q", want, res.Text)
		}
	}
	if !strings.Contains(res.Text, "     3\t"+strings.Repeat("b", 500)+" [19500 bytes dropped;") {
		t.Fatalf("line 3: %q", res.Text)
	}

	res = run(t, rd, args{ArgPath: "f.txt", ArgOffset: 3, ArgLimit: 1})
	if !strings.HasPrefix(res.Text, "     3\t"+strings.Repeat("b", 8192)+" [11808 bytes dropped; 8192 bytes is the most") {
		t.Fatalf("limit 1: %.100q", res.Text)
	}
	res = run(t, rd, args{ArgPath: "f.txt", ArgOffset: 2, ArgLimit: 1})
	if strings.Contains(res.Text, "dropped") || !strings.Contains(res.Text, strings.Repeat("é", 3)) {
		t.Fatalf("a line under the single-line cap must be whole: %.80q", res.Text)
	}
	res = run(t, rd, args{ArgPath: "f.txt", ArgOffset: 2, ArgLimit: 2})
	if !strings.Contains(res.Text, "     2\t"+strings.Repeat("a", 499)+" [6 bytes dropped") {
		t.Fatalf("limit 2 keeps the normal cap: %.80q", res.Text)
	}
}

func TestReadLineBounded(t *testing.T) {
	huge := strings.Repeat("x", 1<<20)
	r := bufio.NewReader(strings.NewReader(huge + "\r\n" + "ab\r\n\nlast"))
	for _, want := range []struct {
		prefix string
		size   int
	}{{strings.Repeat("x", 10), 1 << 20}, {"ab", 2}, {"", 0}, {"last", 4}} {
		prefix, size, err := readLine(r, 10)
		if err != nil || string(prefix) != want.prefix || size != want.size {
			t.Fatalf("got %q %d %v, want %q %d", prefix, size, err, want.prefix, want.size)
		}
	}
	if _, _, err := readLine(r, 10); !errors.Is(err, io.EOF) {
		t.Fatalf("after the last line: %v", err)
	}
}

func TestNonRegularFilesRefused(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		tool Tool
		args args
		want string
	}{
		{Read{Cwd: dir}, args{ArgPath: "fifo"}, "fifo is not a regular file"},
		{Edit{Cwd: dir}, args{ArgPath: "fifo", ArgOldString: "a", ArgNewString: "b"}, "fifo is not a regular file"},
		{Write{Cwd: dir}, args{ArgPath: "fifo", ArgContent: "x"}, "fifo is not a regular file"},
		{Read{Cwd: dir}, args{ArgPath: "sub"}, "sub is a directory"},
	}
	for _, tc := range cases {
		done := make(chan Result, 1)
		go func() { done <- run(t, tc.tool, tc.args) }()
		select {
		case res := <-done:
			if !res.IsError || res.Text != tc.want {
				t.Fatalf("%s %v: %+v", tc.tool.Name(), tc.args, res)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s %v blocked", tc.tool.Name(), tc.args)
		}
	}
}
