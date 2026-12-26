// Package clipboard reads an image from the system clipboard. Only macOS is supported;
// elsewhere System returns a reader that reports ErrUnsupported.
package clipboard

import (
	"context"
	"errors"

	"github.com/agentnative-labs/agent-cli/internal/tool"
)

// ErrUnsupported means this platform has no clipboard image reader.
var ErrUnsupported = errors.New("clipboard images are not supported on this platform")

// Image is what an image paste yields: PNG Data, or the Path of a copied image file, in
// which case Data is nil.
type Image struct {
	Data []byte
	Path string
}

// Reader reads the clipboard; it is an interface so tests never touch the real one.
type Reader interface {
	// Image returns the clipboard's image; found is false when it holds none.
	Image(ctx context.Context) (img Image, found bool, err error)
}

type unsupported struct{}

func (unsupported) Image(context.Context) (Image, bool, error) {
	return Image{}, false, ErrUnsupported
}

// source is a clipboard backend: the copied file paths and the image data, each nil when absent.
type source struct {
	files func(context.Context) ([]string, error)
	image func(context.Context) ([]byte, error)
}

// Image checks copied files first: a file copied in a file manager also puts its icon on
// the clipboard as an image, so a copied file that is not an image must not fall through to it.
func (s source) Image(ctx context.Context) (Image, bool, error) {
	if paths, err := s.files(ctx); err == nil && len(paths) > 0 {
		if tool.IsImageFile(paths[0]) {
			return Image{Path: paths[0]}, true, nil
		}
		return Image{}, false, nil
	}
	data, err := s.image(ctx)
	if err != nil || len(data) == 0 {
		return Image{}, false, err
	}
	return Image{Data: data}, true, nil
}
