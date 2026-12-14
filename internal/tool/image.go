package tool

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif" // registers the GIF decoder for image.Decode
	"image/jpeg"
	"image/png"
	"net/http"
	"slices"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // registers the WebP decoder for image.Decode
)

const (
	MIMEPNG  = "image/png"
	MIMEJPEG = "image/jpeg"
	MIMEGIF  = "image/gif"
	MIMEWebP = "image/webp"

	// imageSniffLen is what http.DetectContentType looks at.
	imageSniffLen    = 512
	imageMaxFileSize = 20 * mebibyte
	imageMaxSide     = 8000
	imageMaxPixels   = 40_000_000
	// imageMaxEdge and imageMaxBytes keep an image within what vision models accept
	// without resizing it themselves.
	imageMaxEdge     = 1568
	imageMaxBytes    = 7 * mebibyte / 2
	imageJPEGQuality = 85
	// maxImageDecodes bounds concurrent full decodes process-wide: one decode can take
	// hundreds of megabytes and reads and subagents run in parallel.
	maxImageDecodes = 2
	mebibyte        = 1 << 20
)

// ErrNotImage means the data does not sniff as a supported image format.
var ErrNotImage = errors.New("not a PNG, JPEG, GIF or WebP image")

var imageMIMEs = []string{MIMEPNG, MIMEJPEG, MIMEGIF, MIMEWebP}

// passThroughMIMEs may be sent as they are; a GIF is always converted to one PNG frame.
var passThroughMIMEs = []string{MIMEPNG, MIMEJPEG, MIMEWebP}

var (
	decodeSlots = make(chan struct{}, maxImageDecodes)
	// Test hooks: decodeWaiting runs when a decode must wait for a slot, decodeStarted once it holds one.
	decodeWaiting = func() {}
	decodeStarted = func() {}
)

// Image is an image ready to send to a model. Width and Height are those of Data;
// the Original fields describe the source.
type Image struct {
	MIME   string
	Data   []byte
	Path   string
	Width  int
	Height int

	OriginalMIME   string
	OriginalWidth  int
	OriginalHeight int
}

// Scaled reports whether the image was made smaller than its source.
func (i Image) Scaled() bool {
	return i.Width != i.OriginalWidth || i.Height != i.OriginalHeight
}

// Describe is the one-line text that goes with the image: "name: mime, WxH[, scaled to wxh]".
func (i Image) Describe(name string) string {
	s := fmt.Sprintf("%s: %s, %dx%d", name, i.OriginalMIME, i.OriginalWidth, i.OriginalHeight)
	if i.Scaled() {
		s += fmt.Sprintf(", scaled to %dx%d", i.Width, i.Height)
	}
	return s
}

// SniffImage returns the image MIME type of data's first bytes, or "" when it is not a supported image.
func SniffImage(data []byte) string {
	mime := http.DetectContentType(data[:min(len(data), imageSniffLen)])
	if slices.Contains(imageMIMEs, mime) {
		return mime
	}
	return ""
}

// ProcessImage turns image data into an Image a model accepts: the original bytes when
// they are small enough, else scaled and re-encoded. path only labels the result; the
// bytes come from the caller (ReadImageFile for a file). A decoder panic becomes an
// error, so any caller is safe. EXIF orientation is not applied.
func ProcessImage(ctx context.Context, path string, data []byte) (img Image, err error) {
	defer func() {
		if p := recover(); p != nil {
			img, err = Image{}, fmt.Errorf("image decoder failed: %v", p)
		}
	}()
	if len(data) > imageMaxFileSize {
		return Image{}, errImageTooLarge(int64(len(data)))
	}
	mime := SniffImage(data)
	if mime == "" {
		return Image{}, ErrNotImage
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return Image{}, fmt.Errorf("invalid %s image: %w", mime, err)
	}
	if cfg.Width > imageMaxSide || cfg.Height > imageMaxSide || cfg.Width*cfg.Height > imageMaxPixels {
		return Image{}, fmt.Errorf("image is %dx%d pixels; the limit is %d pixels on a side and %d megapixels",
			cfg.Width, cfg.Height, imageMaxSide, imageMaxPixels/1_000_000)
	}
	if err := acquireDecode(ctx); err != nil {
		return Image{}, err
	}
	defer func() { <-decodeSlots }()
	decodeStarted()
	// Decoded even when passed through, so a corrupt file fails here, not at the provider.
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return Image{}, fmt.Errorf("invalid %s image: %w", mime, err)
	}
	img = Image{MIME: mime, Data: data, Path: path, Width: cfg.Width, Height: cfg.Height, OriginalMIME: mime, OriginalWidth: cfg.Width, OriginalHeight: cfg.Height}
	if slices.Contains(passThroughMIMEs, mime) && max(cfg.Width, cfg.Height) <= imageMaxEdge && len(data) <= imageMaxBytes {
		return img, nil
	}
	if mime == MIMEGIF {
		src = onScreen(src, cfg.Width, cfg.Height)
	}
	src = scaleDown(src)
	if img.Data, img.MIME, err = encodeImage(src, mime); err != nil {
		return Image{}, err
	}
	img.Width, img.Height = src.Bounds().Dx(), src.Bounds().Dy()
	return img, nil
}

func errImageTooLarge(size int64) error {
	return fmt.Errorf("image is %.1f MiB; the limit is %d MiB", float64(size)/mebibyte, imageMaxFileSize/mebibyte)
}

// onScreen draws a GIF's first frame, which may cover only part of the logical screen,
// onto a transparent canvas of the screen's size, the size that is reported.
func onScreen(frame image.Image, w, h int) image.Image {
	screen := image.Rect(0, 0, w, h)
	if frame.Bounds() == screen {
		return frame
	}
	canvas := image.NewRGBA(screen)
	draw.Draw(canvas, frame.Bounds(), frame, frame.Bounds().Min, draw.Src)
	return canvas
}

func acquireDecode(ctx context.Context) error {
	select {
	case decodeSlots <- struct{}{}:
		return nil
	default:
	}
	decodeWaiting()
	select {
	case decodeSlots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// scaleDown fits src into imageMaxEdge on its long edge, keeping the aspect ratio; it never enlarges.
func scaleDown(src image.Image) image.Image {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if max(w, h) <= imageMaxEdge {
		return src
	}
	if w >= h {
		w, h = imageMaxEdge, max(1, (h*imageMaxEdge+w/2)/w)
	} else {
		w, h = max(1, (w*imageMaxEdge+h/2)/h), imageMaxEdge
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
	return dst
}

// encodeImage keeps JPEG as JPEG and makes everything else PNG, falling back to JPEG
// when the PNG is too large.
func encodeImage(src image.Image, mime string) ([]byte, string, error) {
	var buf bytes.Buffer
	out := MIMEPNG
	if mime == MIMEJPEG {
		out = MIMEJPEG
	}
	if out == MIMEPNG {
		if err := png.Encode(&buf, src); err != nil {
			return nil, "", err
		}
	}
	if out == MIMEJPEG || buf.Len() > imageMaxBytes {
		buf.Reset()
		out = MIMEJPEG
		if err := jpeg.Encode(&buf, flatten(src), &jpeg.Options{Quality: imageJPEGQuality}); err != nil {
			return nil, "", err
		}
	}
	if buf.Len() > imageMaxBytes {
		return nil, "", fmt.Errorf("image is still %.1f MiB after scaling and JPEG compression; the limit is %.1f MiB",
			float64(buf.Len())/mebibyte, float64(imageMaxBytes)/mebibyte)
	}
	return buf.Bytes(), out, nil
}

// flatten puts a transparent image on white, since JPEG has no alpha and would show it black.
func flatten(src image.Image) image.Image {
	if o, ok := src.(interface{ Opaque() bool }); ok && o.Opaque() {
		return src
	}
	dst := image.NewRGBA(src.Bounds())
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(dst, dst.Bounds(), src, src.Bounds().Min, draw.Over)
	return dst
}
