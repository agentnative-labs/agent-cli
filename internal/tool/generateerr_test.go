package tool

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func noCall(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		t.Error("request reached the server")
		w.WriteHeader(http.StatusInternalServerError)
	}
}

func assertNoFile(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s exists or cannot be checked: %v", path, err)
	}
}

func TestGenerateFailsBeforeRequest(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "notes.txt"), "plain text")
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		args args
		want string
	}{
		{"reference not an image", args{ArgPrompt: "p", ArgPath: "a.png", ArgReference: "notes.txt"}, "not a PNG, JPEG or WebP image"},
		{"reference missing", args{ArgPrompt: "p", ArgPath: "a.png", ArgReference: "missing.png"}, "reference missing.png"},
		{"path is a directory", args{ArgPrompt: "p", ArgPath: "sub"}, "sub is a directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newImageServer(t, noCall(t))
			res := run(t, s.tool(dir), tc.args)
			if !res.IsError || !strings.Contains(res.Text, tc.want) {
				t.Fatalf("result = %+v, want error containing %q", res, tc.want)
			}
			if n := len(s.requests()); n != 0 {
				t.Fatalf("%d requests, want 0", n)
			}
		})
	}
}

func TestGenerateConfigProblem(t *testing.T) {
	s := newImageServer(t, noCall(t))
	g := s.tool(t.TempDir())
	g.Problem = "image_model is not set in the config"
	res := run(t, g, args{ArgPrompt: "p", ArgPath: "a.png"})
	if !res.IsError || res.Text != g.Problem || len(s.requests()) != 0 {
		t.Fatalf("result = %+v, %d requests", res, len(s.requests()))
	}
}

// TestGenerateProviderErrors also proves the key never reaches a result, even when the provider echoes it.
func TestGenerateProviderErrors(t *testing.T) {
	long := strings.Repeat("x", 2*imageErrorBodyLimit)
	for _, tc := range []struct {
		name string
		h    http.HandlerFunc
		want string
	}{
		{"not an image", imageReply(b64([]byte("this is not an image at all")), 0), "not a PNG, JPEG or WebP image"},
		{"empty data", jsonReply(map[string]any{"data": []any{}}), "no image data"},
		{"url only", jsonReply(map[string]any{"data": []any{map[string]any{"url": "https://example.com/a.png"}}}), "no image data"},
		{"invalid json", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{")) }, "invalid image response"},
		{"402 long body", statusReply(http.StatusPaymentRequired, "\x1b[31m"+long), "image provider returned HTTP 402: [31m" + long[:imageErrorBodyLimit-len("[31m")-1] + truncatedMark},
		{"500", statusReply(http.StatusInternalServerError, "boom\n"), "image provider returned HTTP 500: boom"},
		{"echoed key", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(r.Header.Get(headerAuthorization)))
		}, "HTTP 400: Bearer " + redacted},
		{"200 error object", jsonReply(map[string]any{"error": map[string]any{"message": "model overloaded"}}), "image provider returned an error: model overloaded"},
		{"200 error string", jsonReply(map[string]any{"data": []any{}, "error": "quota exceeded"}), "image provider returned an error: quota exceeded"},
		{"200 error echoes key", jsonReply(map[string]any{"error": map[string]any{"message": "bad key " + testImageKey}}), "returned an error: bad key " + redacted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			s := newImageServer(t, tc.h)
			res := run(t, s.tool(dir), args{ArgPrompt: "p", ArgPath: "a.png"})
			if !res.IsError || !strings.Contains(res.Text, tc.want) {
				t.Fatalf("result = %q, want error containing %q", res.Text, tc.want)
			}
			if strings.Contains(res.Text, testImageKey) {
				t.Fatalf("result contains the API key: %q", res.Text)
			}
			assertNoFile(t, filepath.Join(dir, "a.png"))
		})
	}
}

func jsonReply(v any) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(v) }
}

func statusReply(code int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}
}

func TestGenerateRefusesRedirect(t *testing.T) {
	for _, code := range []int{
		http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect,
	} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			var hits atomic.Int32
			other := newImageServer(t, func(http.ResponseWriter, *http.Request) { hits.Add(1) })
			s := newImageServer(t, func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, other.URL+imagesPath, code)
			})
			dir := t.TempDir()
			res := run(t, s.tool(dir), args{ArgPrompt: "p", ArgPath: "a.png"})
			if !res.IsError || !strings.Contains(res.Text, "HTTP "+strconv.Itoa(code)) || strings.Contains(res.Text, testImageKey) {
				t.Fatalf("result = %q", res.Text)
			}
			if hits.Load() != 0 {
				t.Fatal("redirect was followed")
			}
			assertNoFile(t, filepath.Join(dir, "a.png"))
		})
	}
}

func TestGenerateTransportErrorOmitsURLCredentials(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	g := newImageServer(t, noCall(t)).tool(t.TempDir())
	g.BaseURL = "http://DISTINCTUSER:DISTINCTUSER@" + addr + "/v1?key=DISTINCTQUERY"
	res := run(t, g, args{ArgPrompt: "p", ArgPath: "a.png"})
	if !res.IsError || strings.Contains(res.Text, "DISTINCTUSER") || strings.Contains(res.Text, "DISTINCTQUERY") {
		t.Fatalf("result = %q", res.Text)
	}
}

func TestGenerateMalformedBaseURLOmitsSecrets(t *testing.T) {
	g := newImageServer(t, noCall(t)).tool(t.TempDir())
	g.BaseURL = "https://user:SECRET@host:bad/v1?key=SECRET2"
	res := run(t, g, args{ArgPrompt: "p", ArgPath: "a.png"})
	if !res.IsError || !strings.Contains(res.Text, "base_url is not a valid URL") || strings.Contains(res.Text, "SECRET") {
		t.Fatalf("result = %q", res.Text)
	}
}

// TestGenerateRedactsStraddlingKey places the key across the cut, where cutting before redacting leaked its prefix.
func TestGenerateRedactsStraddlingKey(t *testing.T) {
	const start = imageErrorBodyLimit - 10
	body := strings.Repeat("x", start) + testImageKey + strings.Repeat("y", imageErrorBodyLimit)
	s := newImageServer(t, statusReply(http.StatusBadRequest, body))
	res := run(t, s.tool(t.TempDir()), args{ArgPrompt: "p", ArgPath: "a.png"})
	if !res.IsError {
		t.Fatalf("result = %q", res.Text)
	}
	const probe = 6
	for i := 0; i+probe <= len(testImageKey); i++ {
		if part := testImageKey[i : i+probe]; strings.Contains(res.Text, part) {
			t.Fatalf("result contains key part %q: %q", part, res.Text)
		}
	}
}

func TestGenerateRedactsHeaderValues(t *testing.T) {
	const secret, short = "hdr-secret-value-123", "1"
	s := newImageServer(t, statusReply(http.StatusBadRequest, "token="+secret+" flag="+short))
	g := s.tool(t.TempDir())
	g.Headers = func() map[string]string { return map[string]string{"X-Secret": secret, "X-Short": short} }
	res := run(t, g, args{ArgPrompt: "p", ArgPath: "a.png"})
	if want := "token=" + redacted + " flag=" + short; !res.IsError || !strings.Contains(res.Text, want) {
		t.Fatalf("result = %q, want it to contain %q", res.Text, want)
	}
}

func TestGenerateUnwritableDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	s := newImageServer(t, noCall(t))
	res := run(t, s.tool(dir), args{ArgPrompt: "p", ArgPath: "a.png"})
	if !res.IsError || len(s.requests()) != 0 {
		t.Fatalf("result = %+v, %d requests", res, len(s.requests()))
	}
	assertNoFile(t, filepath.Join(dir, "a.png"))
}

func TestGenerateResponseCap(t *testing.T) {
	dir := t.TempDir()
	s := newImageServer(t, imageReply(b64(testPNG(t)), 0))
	g := s.tool(dir)
	g.MaxResponse = 64
	res := run(t, g, args{ArgPrompt: "p", ArgPath: "a.png"})
	if !res.IsError || !strings.Contains(res.Text, "image response exceeds 64 bytes") {
		t.Fatalf("result = %q", res.Text)
	}
	assertNoFile(t, filepath.Join(dir, "a.png"))
}

// blockUntilDone holds a request until the client goes away; started is closed on the first request.
func blockUntilDone(started chan struct{}) http.HandlerFunc {
	return func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}
}

func TestGenerateTimeout(t *testing.T) {
	s := newImageServer(t, blockUntilDone(make(chan struct{})))
	dir := t.TempDir()
	g := s.tool(dir)
	g.Timeout = 50 * time.Millisecond
	begin := time.Now()
	res := run(t, g, args{ArgPrompt: "p", ArgPath: "a.png"})
	if !res.IsError || !strings.Contains(res.Text, context.DeadlineExceeded.Error()) {
		t.Fatalf("result = %q", res.Text)
	}
	if elapsed := time.Since(begin); elapsed > 5*time.Second {
		t.Fatalf("took %v", elapsed)
	}
	assertNoFile(t, filepath.Join(dir, "a.png"))
}

func TestGenerateCancel(t *testing.T) {
	started := make(chan struct{})
	s := newImageServer(t, blockUntilDone(started))
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		cancel()
	}()
	raw, _ := json.Marshal(args{ArgPrompt: "p", ArgPath: "a.png"})
	res := s.tool(dir).Run(ctx, Call{Agent: testAgent, Args: raw})
	if !res.IsError || !strings.Contains(res.Text, context.Canceled.Error()) {
		t.Fatalf("result = %q", res.Text)
	}
	assertNoFile(t, filepath.Join(dir, "a.png"))
}

func TestGenerateMissingKey(t *testing.T) {
	s := newImageServer(t, noCall(t))
	g := s.tool(t.TempDir())
	g.APIKey = func() (string, error) {
		return "", errors.New("environment variable FAKE_KEY (api_key_env) is not set")
	}
	res := run(t, g, args{ArgPrompt: "p", ArgPath: "a.png"})
	if !res.IsError || !strings.Contains(res.Text, "FAKE_KEY") || len(s.requests()) != 0 {
		t.Fatalf("result = %+v", res)
	}
}
