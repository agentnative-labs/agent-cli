package tool

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/color/palette"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math/rand/v2"
	"strings"
	"testing"
)

// tinyWebP is a 1x1 lossless WebP; the standard library and x/image cannot encode WebP.
const tinyWebP = "UklGRhoAAABXRUJQVlA4TA0AAAAvAAAAEAcQERGIiP4HAA=="

var red = color.RGBA{R: 255, A: 255}

func solid(w, h int, c color.Color) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), &image.Uniform{C: c}, image.Point{}, draw.Src)
	return img
}

// noise is an opaque image that no encoder compresses well.
func noise(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	rng := rand.New(rand.NewPCG(1, 2))
	for i := range img.Pix {
		img.Pix[i] = byte(rng.Uint32())
		if i%4 == 3 {
			img.Pix[i] = 0xff
		}
	}
	return img
}

func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func encodeJPEG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func webpBytes(t *testing.T) []byte {
	t.Helper()
	data, err := base64.StdEncoding.DecodeString(tinyWebP)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// headerOnlyPNG is a PNG signature and IHDR chunk with no pixel data: only DecodeConfig succeeds on it.
func headerOnlyPNG(w, h int) []byte {
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], uint32(w))
	binary.BigEndian.PutUint32(ihdr[4:], uint32(h))
	ihdr[8], ihdr[9] = 8, 2 // 8-bit truecolour
	chunk := binary.BigEndian.AppendUint32(nil, uint32(len(ihdr)))
	body := append([]byte("IHDR"), ihdr...)
	chunk = append(chunk, body...)
	chunk = binary.BigEndian.AppendUint32(chunk, crc32.ChecksumIEEE(body))
	return append([]byte("\x89PNG\r\n\x1a\n"), chunk...)
}

// padded appends bytes after the image's end, which the decoders ignore, to exceed the byte limit.
func padded(data []byte) []byte {
	return append(bytes.Clone(data), make([]byte, imageMaxBytes)...)
}

func process(t *testing.T, data []byte) (Image, error) {
	t.Helper()
	return ProcessImage(context.Background(), "/x/img", data)
}

func mustProcess(t *testing.T, data []byte) Image {
	t.Helper()
	img, err := process(t, data)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func decoded(t *testing.T, img Image) image.Image {
	t.Helper()
	out, format, err := image.Decode(bytes.NewReader(img.Data))
	if err != nil || "image/"+format != img.MIME || out.Bounds().Dx() != img.Width || out.Bounds().Dy() != img.Height {
		t.Fatalf("output %s %v %v, image %s %dx%d", format, out.Bounds(), err, img.MIME, img.Width, img.Height)
	}
	return out
}

func TestImagePassThrough(t *testing.T) {
	for _, tc := range []struct {
		name, mime string
		data       []byte
	}{
		{"png", MIMEPNG, encodePNG(t, solid(imageMaxEdge, 10, red))},
		{"jpeg", MIMEJPEG, encodeJPEG(t, solid(10, imageMaxEdge, red))},
		{"webp", MIMEWebP, webpBytes(t)},
	} {
		img := mustProcess(t, tc.data)
		if img.MIME != tc.mime || !bytes.Equal(img.Data, tc.data) || img.Scaled() || img.Path != "/x/img" {
			t.Fatalf("%s: %s %dx%d, same bytes %v", tc.name, img.MIME, img.Width, img.Height, bytes.Equal(img.Data, tc.data))
		}
	}
}

func TestImageScaling(t *testing.T) {
	for _, tc := range []struct {
		w, h, wantW, wantH int
		mime               string
		encode             func(*testing.T, image.Image) []byte
	}{
		{imageMaxEdge + 1, 10, imageMaxEdge, 10, MIMEPNG, encodePNG},
		{1600, 400, imageMaxEdge, 392, MIMEPNG, encodePNG},
		{400, 1600, 392, imageMaxEdge, MIMEJPEG, encodeJPEG},
		{100, 50, 100, 50, MIMEPNG, encodePNG},
	} {
		img := mustProcess(t, tc.encode(t, solid(tc.w, tc.h, red)))
		if img.Width != tc.wantW || img.Height != tc.wantH || img.MIME != tc.mime || img.OriginalWidth != tc.w || img.OriginalHeight != tc.h {
			t.Fatalf("%dx%d: got %s %dx%d", tc.w, tc.h, img.MIME, img.Width, img.Height)
		}
		decoded(t, img)
	}
}

func TestImageReencodedForSize(t *testing.T) {
	for _, tc := range []struct {
		img  Image
		mime string
	}{
		{mustProcess(t, padded(encodePNG(t, solid(20, 20, red)))), MIMEPNG},
		{mustProcess(t, padded(encodeJPEG(t, solid(20, 20, red)))), MIMEJPEG},
		{mustProcess(t, padded(webpBytes(t))), MIMEPNG},
	} {
		if tc.img.MIME != tc.mime || len(tc.img.Data) > imageMaxBytes || tc.img.Scaled() {
			t.Fatalf("got %s, %d bytes, want %s", tc.img.MIME, len(tc.img.Data), tc.mime)
		}
		decoded(t, tc.img)
	}
	// Noise stays above the limit as PNG, so the result falls back to JPEG.
	big := mustProcess(t, encodePNG(t, noise(1200, 1200)))
	if big.MIME != MIMEJPEG || len(big.Data) > imageMaxBytes || big.Width != 1200 {
		t.Fatalf("noise: %s %d bytes %dx%d", big.MIME, len(big.Data), big.Width, big.Height)
	}
}

func TestImageGIFFirstFrame(t *testing.T) {
	blue := color.RGBA{B: 255, A: 255}
	frame := func(c color.Color) *image.Paletted {
		p := image.NewPaletted(image.Rect(0, 0, 4, 3), palette.WebSafe)
		draw.Draw(p, p.Bounds(), &image.Uniform{C: c}, image.Point{}, draw.Src)
		return p
	}
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, &gif.GIF{Image: []*image.Paletted{frame(red), frame(blue)}, Delay: []int{0, 0}}); err != nil {
		t.Fatal(err)
	}
	img := mustProcess(t, b.Bytes())
	if img.MIME != MIMEPNG || img.OriginalMIME != MIMEGIF || img.Width != 4 || img.Height != 3 {
		t.Fatalf("gif: %s %dx%d", img.MIME, img.Width, img.Height)
	}
	if r, g, bl, _ := decoded(t, img).At(1, 1).RGBA(); r>>8 != 255 || g != 0 || bl != 0 {
		t.Fatalf("not the first frame: %d %d %d", r, g, bl)
	}
}

func TestImageGIFFirstFrameSmallerThanScreen(t *testing.T) {
	frame := image.NewPaletted(image.Rect(2, 3, 6, 5), palette.WebSafe)
	draw.Draw(frame, frame.Bounds(), &image.Uniform{C: red}, image.Point{}, draw.Src)
	var b bytes.Buffer
	screen := image.Config{Width: 10, Height: 8}
	if err := gif.EncodeAll(&b, &gif.GIF{Image: []*image.Paletted{frame}, Delay: []int{0}, Config: screen}); err != nil {
		t.Fatal(err)
	}
	img := mustProcess(t, b.Bytes())
	if img.OriginalWidth != 10 || img.OriginalHeight != 8 || img.Width != 10 || img.Height != 8 {
		t.Fatalf("gif: %dx%d, original %dx%d", img.Width, img.Height, img.OriginalWidth, img.OriginalHeight)
	}
	out := decoded(t, img)
	if r, _, _, a := out.At(3, 4).RGBA(); r>>8 != 255 || a>>8 != 255 {
		t.Fatalf("frame pixel: %d %d", r, a)
	}
	if _, _, _, a := out.At(0, 0).RGBA(); a != 0 {
		t.Fatalf("background alpha %d, want transparent", a)
	}
}

func TestImageRefused(t *testing.T) {
	calls := 0
	decodeStarted = func() { calls++ }
	t.Cleanup(func() { decodeStarted = func() {} })
	big := encodePNG(t, noise(200, 200))
	for _, tc := range []struct {
		name string
		data []byte
		want string
	}{
		{"wide", headerOnlyPNG(imageMaxSide+1, 10), "limit is 8000 pixels on a side and 40 megapixels"},
		{"megapixels", headerOnlyPNG(7000, 7000), "7000x7000 pixels"},
		{"file size", append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, imageMaxFileSize)...), "the limit is 20 MiB"},
		{"not an image", []byte("hello"), ErrNotImage.Error()},
	} {
		if _, err := process(t, tc.data); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: %v", tc.name, err)
		}
	}
	if calls != 0 {
		t.Fatalf("%d full decodes for refused images", calls)
	}
	for _, cut := range []int{len(big) / 2, 100} {
		if _, err := process(t, big[:cut]); err == nil || !strings.Contains(err.Error(), "invalid image/png image") {
			t.Fatalf("truncated at %d: %v", cut, err)
		}
	}
	small := encodePNG(t, noise(40, 40))
	if _, err := process(t, small[:len(small)-30]); err == nil {
		t.Fatal("a truncated image within the pass-through limits was accepted")
	}
}

func TestImageDecoderPanicRecovered(t *testing.T) {
	decodeStarted = func() { panic("boom") }
	t.Cleanup(func() { decodeStarted = func() {} })
	if _, err := process(t, encodePNG(t, solid(2, 2, red))); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err %v", err)
	}
	if len(decodeSlots) != 0 {
		t.Fatal("a panicking decode kept its slot")
	}
}
