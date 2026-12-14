package clipboard

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

var pngMagic = []byte("\x89PNG\r\n\x1a\n")

func noFiles(context.Context) ([]string, error) { return nil, nil }

func TestUnsupportedReader(t *testing.T) {
	img, found, err := unsupported{}.Image(context.Background())
	if found || img.Data != nil || img.Path != "" || !errors.Is(err, ErrUnsupported) {
		t.Fatalf("%+v %v %v", img, found, err)
	}
}

func TestSourceImageData(t *testing.T) {
	data := append(bytes.Clone(pngMagic), 1, 2, 3)
	s := source{files: noFiles, image: func(context.Context) ([]byte, error) { return data, nil }}
	img, found, err := s.Image(context.Background())
	if err != nil || !found || !bytes.Equal(img.Data, data) || img.Path != "" {
		t.Fatalf("%+v %v %v", img, found, err)
	}
	s.image = func(context.Context) ([]byte, error) { return nil, nil }
	if _, found, err := s.Image(context.Background()); found || err != nil {
		t.Fatalf("empty clipboard: %v %v", found, err)
	}
	boom := errors.New("boom")
	s.image = func(context.Context) ([]byte, error) { return nil, boom }
	if _, found, err := s.Image(context.Background()); found || !errors.Is(err, boom) {
		t.Fatalf("failure: %v %v", found, err)
	}
}

func TestSourceCopiedFiles(t *testing.T) {
	dir := t.TempDir()
	pic, doc := filepath.Join(dir, "pic.png"), filepath.Join(dir, "doc.txt")
	if err := os.WriteFile(pic, append(bytes.Clone(pngMagic), 0), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(doc, []byte("text"), 0o600); err != nil {
		t.Fatal(err)
	}
	icon := []byte("icon")
	image := func(context.Context) ([]byte, error) { return icon, nil }
	files := func(p ...string) func(context.Context) ([]string, error) {
		return func(context.Context) ([]string, error) { return p, nil }
	}
	img, found, err := source{files: files(pic), image: image}.Image(context.Background())
	if err != nil || !found || img.Path != pic || img.Data != nil {
		t.Fatalf("image file: %+v %v %v", img, found, err)
	}
	// The icon of a copied non-image file is not an image to attach.
	if _, found, err := (source{files: files(doc), image: image}).Image(context.Background()); found || err != nil {
		t.Fatalf("non-image file: %v %v", found, err)
	}
	failing := func(context.Context) ([]string, error) { return nil, errors.New("no files") }
	if img, found, _ := (source{files: failing, image: image}).Image(context.Background()); !found || !bytes.Equal(img.Data, icon) {
		t.Fatalf("files unreadable: %+v %v", img, found)
	}
}
