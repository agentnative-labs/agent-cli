package toollog

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestRecordAppendsLines(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	l := New(dir)
	l.Record("main", "read", false)
	l.Record("sub", "bash", true)
	data, err := os.ReadFile(l.Path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("lines %q", lines)
	}
	for i, want := range [][3]string{{"main", "read", StatusOK}, {"sub", "bash", StatusError}} {
		f := strings.Split(lines[i], separator)
		if len(f) != fieldCnt || f[1] != want[0] || f[2] != want[1] || f[3] != want[2] {
			t.Fatalf("line %q", lines[i])
		}
	}
	if fi, _ := os.Stat(l.Path); fi.Mode().Perm() != fileMode {
		t.Fatalf("file mode %v", fi.Mode())
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != dirMode {
		t.Fatalf("dir mode %v", fi.Mode())
	}
}

func TestNilLogAndEmptyDir(t *testing.T) {
	var l *Log
	l.Record("a", "b", false)
	if New("") != nil {
		t.Fatal("empty state dir must give a nil log")
	}
}

func TestRecordIgnoresErrors(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, fileMode); err != nil {
		t.Fatal(err)
	}
	New(filepath.Join(file, "sub")).Record("a", "b", false)
}

func TestRecordKeepsLineFormat(t *testing.T) {
	l := New(t.TempDir())
	l.Record("a\tb\nc", "t", false)
	s, err := Read(l.Path)
	if err != nil || s.Tools["t"] == nil || s.Tools["t"].Calls != 1 {
		t.Fatalf("%+v %v", s, err)
	}
}

func TestConcurrentRecord(t *testing.T) {
	const n = 200
	l := New(t.TempDir())
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() { l.Record("agent", "outline", false) })
	}
	wg.Wait()
	data, _ := os.ReadFile(l.Path)
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != n {
		t.Fatalf("%d lines, want %d", len(lines), n)
	}
	for _, line := range lines {
		if len(strings.Split(line, separator)) != fieldCnt {
			t.Fatalf("malformed line %q", line)
		}
	}
}

func TestReadAggregates(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	content := "2026-01-02T00:00:00Z\tmain\tread\tok\n" +
		"2025-12-01T10:00:00Z\tsub\tread\terror\n" +
		"garbage\n" +
		"bad-time\tmain\tread\tok\n" +
		"2026-01-03T00:00:00Z\tmain\tread\tmaybe\n" +
		"2026-01-03T00:00:00Z\tmain\toutline\tok\textra\n" +
		"2026-01-03T00:00:00Z\tmain\toutline\tok\n"
	if err := os.WriteFile(path, []byte(content), fileMode); err != nil {
		t.Fatal(err)
	}
	s, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	r := s.Tools["read"]
	if len(s.Tools) != 2 || r.Calls != 2 || r.Errors != 1 || r.Agents["main"] != 1 || r.Agents["sub"] != 1 {
		t.Fatalf("%+v", s.Tools)
	}
	if o := s.Tools["outline"]; o.Calls != 1 || o.Agents["main"] != 1 {
		t.Fatalf("%+v", o)
	}
	if got := s.Earliest.Format("2006-01-02"); got != "2025-12-01" {
		t.Fatalf("earliest %s", got)
	}
}

func TestReadMissingFile(t *testing.T) {
	s, err := Read(filepath.Join(t.TempDir(), "none"))
	if err != nil || len(s.Tools) != 0 || !s.Earliest.IsZero() {
		t.Fatalf("%+v %v", s, err)
	}
}
