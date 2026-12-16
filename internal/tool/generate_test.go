package tool

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image/color"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testImageKey    = "sk-fake-image-key-7f3a9c41"
	testImageModel  = "google/gemini-image"
	testHeaderName  = "X-Title"
	testHeaderValue = "agent-cli-test"
)

type imageRequestRecord struct {
	method, path string
	header       http.Header
	body         map[string]any
}

// imageServer is a fake images endpoint that records every request before handing it to h.
type imageServer struct {
	*httptest.Server
	mu   sync.Mutex
	reqs []imageRequestRecord
}

func newImageServer(t *testing.T, h http.HandlerFunc) *imageServer {
	t.Helper()
	s := &imageServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		s.mu.Lock()
		s.reqs = append(s.reqs, imageRequestRecord{r.Method, r.URL.Path, r.Header.Clone(), body})
		s.mu.Unlock()
		h(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *imageServer) requests() []imageRequestRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]imageRequestRecord(nil), s.reqs...)
}

func (s *imageServer) tool(dir string) Generate {
	return Generate{
		Cwd:     dir,
		BaseURL: s.URL,
		Model:   testImageModel,
		Headers: func() map[string]string { return map[string]string{testHeaderName: testHeaderValue} },
		APIKey:  func() (string, error) { return testImageKey, nil },
		Timeout: 5 * time.Second,
	}
}

// imageReply answers with one image entry; cost 0 leaves usage out.
func imageReply(b64 string, cost float64) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		resp := map[string]any{"data": []map[string]any{{"b64_json": b64, "media_type": MIMEPNG}}}
		if cost > 0 {
			resp["usage"] = map[string]any{"cost": cost}
		}
		_ = json.NewEncoder(w).Encode(resp)
	}
}

func testPNG(t *testing.T) []byte {
	t.Helper()
	return encodePNG(t, solid(2, 2, color.RGBA{R: 200, A: 255}))
}

func b64(data []byte) string { return base64.StdEncoding.EncodeToString(data) }

func TestGenerateWritesImage(t *testing.T) {
	dir, img := t.TempDir(), testPNG(t)
	s := newImageServer(t, imageReply(b64(img), 0))
	res := run(t, s.tool(dir), args{ArgPrompt: "a red square", ArgPath: "out/square.png"})
	if res.IsError {
		t.Fatal(res.Text)
	}
	if got := readFile(t, filepath.Join(dir, "out", "square.png")); got != string(img) {
		t.Fatal("written bytes differ from the image")
	}
	want := "wrote out/square.png (image/png, " + strconv.Itoa(len(img)) + " bytes)"
	if res.Text != want || res.Image != nil {
		t.Fatalf("result = %q (image %v), want %q and no image", res.Text, res.Image, want)
	}
	reqs := s.requests()
	if len(reqs) != 1 {
		t.Fatalf("%d requests, want 1", len(reqs))
	}
	r := reqs[0]
	if r.method != http.MethodPost || r.path != imagesPath {
		t.Fatalf("request %s %s", r.method, r.path)
	}
	if r.body["model"] != testImageModel || r.body["prompt"] != "a red square" || r.body["n"] != float64(1) {
		t.Fatalf("body = %v", r.body)
	}
	if _, ok := r.body[ArgAspectRatio]; ok {
		t.Fatal("aspect_ratio sent although not given")
	}
	if _, ok := r.body["input_references"]; ok {
		t.Fatal("input_references sent although no reference was given")
	}
	if r.header.Get(headerAuthorization) != bearerPrefix+testImageKey || r.header.Get(testHeaderName) != testHeaderValue ||
		r.header.Get(headerContentType) != contentTypeJSON {
		t.Fatalf("headers = %v", r.header)
	}
}

func TestGenerateAcceptsDataURLAndAspectRatio(t *testing.T) {
	dir, img := t.TempDir(), testPNG(t)
	s := newImageServer(t, imageReply("data:image/png;base64,"+b64(img), 0))
	res := run(t, s.tool(dir), args{ArgPrompt: "p", ArgPath: "a.png", ArgAspectRatio: "16:9"})
	if res.IsError {
		t.Fatal(res.Text)
	}
	if readFile(t, filepath.Join(dir, "a.png")) != string(img) {
		t.Fatal("written bytes differ from the image")
	}
	if got := s.requests()[0].body[ArgAspectRatio]; got != "16:9" {
		t.Fatalf("aspect_ratio = %v", got)
	}
}

func TestGenerateSendsReference(t *testing.T) {
	dir, img := t.TempDir(), testPNG(t)
	jpg := encodeJPEG(t, solid(2, 2, color.White))
	if err := os.WriteFile(filepath.Join(dir, "ref.jpg"), jpg, 0o644); err != nil {
		t.Fatal(err)
	}
	s := newImageServer(t, imageReply(b64(img), 0))
	if res := run(t, s.tool(dir), args{ArgPrompt: "p", ArgPath: "a.png", ArgReference: "ref.jpg"}); res.IsError {
		t.Fatal(res.Text)
	}
	refs, _ := s.requests()[0].body["input_references"].([]any)
	if len(refs) != 1 {
		t.Fatalf("input_references = %v", s.requests()[0].body["input_references"])
	}
	ref, _ := refs[0].(map[string]any)
	url, _ := ref["image_url"].(map[string]any)
	if ref["type"] != inputReferenceType || url["url"] != "data:image/jpeg;base64,"+b64(jpg) {
		t.Fatalf("reference = %v", ref)
	}
}

func TestGenerateCostAndExtension(t *testing.T) {
	img := testPNG(t)
	for _, tc := range []struct {
		name, path string
		cost       float64
		want       string
	}{
		{"cost", "a.png", 0.039, ", cost $0.039"},
		{"cost rounded", "a.png", 0.12345, ", cost $0.1235"},
		{"tiny cost", "a.png", 0.00004, ", cost $0.00004"},
		{"extension mismatch", "a.jpg", 0, ". The file name does not end in .png although the data is image/png."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			s := newImageServer(t, imageReply(b64(img), tc.cost))
			res := run(t, s.tool(dir), args{ArgPrompt: "p", ArgPath: tc.path})
			if res.IsError || !strings.HasSuffix(res.Text, tc.want) {
				t.Fatalf("result = %q, want suffix %q", res.Text, tc.want)
			}
			if readFile(t, filepath.Join(dir, tc.path)) != string(img) {
				t.Fatal("file not written as named")
			}
		})
	}
	s := newImageServer(t, imageReply(b64(img), 0))
	if res := run(t, s.tool(t.TempDir()), args{ArgPrompt: "p", ArgPath: "a.png"}); res.IsError || strings.Contains(res.Text, "cost") || strings.Contains(res.Text, "does not end in") {
		t.Fatalf("result = %q, want neither cost nor extension note", res.Text)
	}
}

func TestFormatCostTooSmall(t *testing.T) {
	if got := formatCost(0.0000001); got != "" {
		t.Fatalf("formatCost = %q, want it omitted", got)
	}
}

func TestGenerateLenientBase64(t *testing.T) {
	dir, img := t.TempDir(), testPNG(t)
	enc := base64.RawURLEncoding.EncodeToString(img)
	if !strings.ContainsAny(enc, urlSafeBase64) {
		t.Fatal("fixture does not exercise the URL-safe alphabet")
	}
	var wrapped strings.Builder
	for i := 0; i < len(enc); i += 16 {
		wrapped.WriteString(enc[i:min(i+16, len(enc))] + "\r\n")
	}
	s := newImageServer(t, imageReply(wrapped.String(), 0))
	if res := run(t, s.tool(dir), args{ArgPrompt: "p", ArgPath: "a.png"}); res.IsError {
		t.Fatal(res.Text)
	}
	if readFile(t, filepath.Join(dir, "a.png")) != string(img) {
		t.Fatal("written bytes differ from the image")
	}
}

func TestGenerateDataURLWithoutBase64(t *testing.T) {
	dir := t.TempDir()
	s := newImageServer(t, imageReply("data:image/png,not base64 at all", 0))
	res := run(t, s.tool(dir), args{ArgPrompt: "p", ArgPath: "a.png"})
	if !res.IsError || !strings.Contains(res.Text, "data URL is not base64 encoded") {
		t.Fatalf("result = %q", res.Text)
	}
	assertNoFile(t, filepath.Join(dir, "a.png"))
}

func TestGenerateJPEGExtensions(t *testing.T) {
	jpg := encodeJPEG(t, solid(2, 2, color.White))
	for _, name := range []string{"a.jpg", "a.JPEG", "a.webp"} {
		s := newImageServer(t, imageReply(b64(jpg), 0))
		res := run(t, s.tool(t.TempDir()), args{ArgPrompt: "p", ArgPath: name})
		mismatch := strings.Contains(res.Text, "does not end in")
		if res.IsError || mismatch != (name == "a.webp") {
			t.Fatalf("%s: result = %q", name, res.Text)
		}
	}
}

func TestGenerateOverwrites(t *testing.T) {
	dir, img := t.TempDir(), testPNG(t)
	path := filepath.Join(dir, "a.png")
	writeFile(t, path, "old")
	s := newImageServer(t, imageReply(b64(img), 0))
	if res := run(t, s.tool(dir), args{ArgPrompt: "p", ArgPath: "a.png"}); res.IsError {
		t.Fatal(res.Text)
	}
	if !bytes.Equal([]byte(readFile(t, path)), img) {
		t.Fatal("existing file not replaced")
	}
}
