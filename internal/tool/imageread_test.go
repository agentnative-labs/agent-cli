package tool

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestReadImage(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "pic.txt"), encodePNG(t, solid(1600, 400, red)), 0o644); err != nil {
		t.Fatal(err)
	}
	res := run(t, Read{Cwd: dir}, args{ArgPath: "pic.txt", ArgOffset: 5, ArgLimit: 1})
	want := "pic.txt: image/png, 1600x400, scaled to 1568x392. " + imageTurnNote
	if res.IsError || res.Text != want || res.Image == nil || res.Image.Path != filepath.Join(dir, "pic.txt") || res.Image.Width != imageMaxEdge {
		t.Fatalf("%+v", res)
	}
	if err := os.WriteFile(filepath.Join(dir, "small.webp"), webpBytes(t), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := run(t, Read{Cwd: dir}, args{ArgPath: "small.webp"}); res.Text != "small.webp: image/webp, 1x1. "+imageTurnNote || res.Image.MIME != MIMEWebP {
		t.Fatalf("%+v", res)
	}
}

func TestReadImageOpensTheFileOnce(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "pic.png"), encodePNG(t, solid(4, 4, red)), 0o644); err != nil {
		t.Fatal(err)
	}
	opens := 0
	openFile = func(name string) (*os.File, error) {
		opens++
		return os.Open(name)
	}
	t.Cleanup(func() { openFile = os.Open })
	if res := run(t, Read{Cwd: dir}, args{ArgPath: "pic.png"}); res.IsError || res.Image == nil || opens != 1 {
		t.Fatalf("%d opens: %+v", opens, res)
	}
}

func TestReadNonImages(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "fake.png"), "hello\n")
	writeFile(t, filepath.Join(dir, "blob.bin"), "PK\x03\x04\x00\x00data")
	writeFile(t, filepath.Join(dir, "huge.png"), "\x89PNG\r\n\x1a\n"+strings.Repeat("x", imageMaxFileSize))
	rd := Read{Cwd: dir}
	if res := run(t, rd, args{ArgPath: "fake.png"}); res.IsError || res.Image != nil || res.Text != "     1\thello\n" {
		t.Fatalf("text in a .png: %+v", res)
	}
	if res := run(t, rd, args{ArgPath: "blob.bin"}); !res.IsError || res.Text != "blob.bin looks like a binary file; not reading it" {
		t.Fatalf("binary: %+v", res)
	}
	if res := run(t, rd, args{ArgPath: "huge.png"}); !res.IsError || res.Image != nil || !strings.Contains(res.Text, "huge.png: image is 20.0 MiB; the limit is 20 MiB") {
		t.Fatalf("huge: %+v", res)
	}
}

// TestImageDecodeBound holds two decodes inside their slot and proves a third waits.
func TestImageDecodeBound(t *testing.T) {
	var mu sync.Mutex
	active, peak := 0, 0
	entered, waiting, release := make(chan struct{}, 3), make(chan struct{}, 3), make(chan struct{})
	decodeStarted = func() {
		mu.Lock()
		active++
		peak = max(peak, active)
		mu.Unlock()
		entered <- struct{}{}
		<-release
		mu.Lock()
		active--
		mu.Unlock()
	}
	decodeWaiting = func() { waiting <- struct{}{} }
	t.Cleanup(func() { decodeStarted, decodeWaiting = func() {}, func() {} })
	data := encodePNG(t, solid(2, 2, red))
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			if _, err := ProcessImage(context.Background(), "", data); err != nil {
				t.Error(err)
			}
		})
	}
	<-entered
	<-entered
	<-waiting
	mu.Lock()
	if active != maxImageDecodes {
		t.Errorf("%d decodes running while one waits", active)
	}
	mu.Unlock()
	close(release)
	wg.Wait()
	if len(entered) != 1 || peak != maxImageDecodes || len(decodeSlots) != 0 {
		t.Fatalf("third decode entered %d, peak %d, slots held %d", len(entered), peak, len(decodeSlots))
	}
}

func TestImageDecodeWaitCancelled(t *testing.T) {
	for range maxImageDecodes {
		decodeSlots <- struct{}{}
	}
	t.Cleanup(func() {
		for range maxImageDecodes {
			<-decodeSlots
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ProcessImage(ctx, "", encodePNG(t, solid(2, 2, red))); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
}
