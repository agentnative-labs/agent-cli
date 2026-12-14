package tool

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestSaveImage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "spill")
	data := encodePNG(t, solid(2, 2, red))
	path, err := SaveImage(dir, data)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 || filepath.Dir(path) != dir || filepath.Ext(path) != ".png" {
		t.Fatalf("%s: %v %v", path, fi, err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, data) || SniffImage(got) != MIMEPNG {
		t.Fatal("content differs")
	}
	if di, _ := os.Stat(dir); di.Mode().Perm() != spillDirMode {
		t.Fatalf("dir mode %v", di.Mode())
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveImage(dir, data); err == nil {
		t.Fatal("saved into a directory open to other users")
	}
}

func TestIsImageFile(t *testing.T) {
	dir := t.TempDir()
	png := filepath.Join(dir, "a.bin")
	if err := os.WriteFile(png, encodePNG(t, solid(1, 1, red)), 0o644); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "b.png"), "text")
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{png: true, filepath.Join(dir, "b.png"): false, dir: false, filepath.Join(dir, "missing"): false, fifo: false} {
		if got := IsImageFile(path); got != want {
			t.Errorf("IsImageFile(%s) = %v", path, got)
		}
	}
}

// swapForFIFO makes every open see a FIFO where the checked regular file was, as if it
// were replaced after the check; the open is non-blocking so a missing check fails the
// test instead of hanging it.
func swapForFIFO(t *testing.T) {
	t.Helper()
	openFile = func(name string) (*os.File, error) {
		if err := os.Remove(name); err != nil {
			return nil, err
		}
		if err := syscall.Mkfifo(name, 0o600); err != nil {
			return nil, err
		}
		return os.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	}
	t.Cleanup(func() { openFile = os.Open })
}

func TestImageFileSwappedForFIFOIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.png")
	if err := os.WriteFile(path, encodePNG(t, solid(1, 1, red)), 0o644); err != nil {
		t.Fatal(err)
	}
	swapForFIFO(t)
	if _, err := ReadImageFile(path); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("err %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, encodePNG(t, solid(1, 1, red)), 0o644); err != nil {
		t.Fatal(err)
	}
	if IsImageFile(path) {
		t.Fatal("a FIFO swapped in after the check was sniffed")
	}
}

func TestReadImageFile(t *testing.T) {
	dir := t.TempDir()
	data := encodePNG(t, solid(2, 2, red))
	writeFile(t, filepath.Join(dir, "a.png"), string(data))
	writeFile(t, filepath.Join(dir, "huge.png"), strings.Repeat("x", imageMaxFileSize+1))
	if got, err := ReadImageFile(filepath.Join(dir, "a.png")); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("%d bytes, %v", len(got), err)
	}
	if _, err := ReadImageFile(filepath.Join(dir, "huge.png")); err == nil || !strings.Contains(err.Error(), "the limit is 20 MiB") {
		t.Fatalf("huge: %v", err)
	}
	if _, err := ReadImageFile(dir); err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Fatalf("directory: %v", err)
	}
}
