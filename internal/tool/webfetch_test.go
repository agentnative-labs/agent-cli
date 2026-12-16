package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func noBrowser(string) (string, error) { return "", exec.ErrNotFound }

// fetchTool never finds a browser and spills into a temp directory.
func fetchTool(t *testing.T) WebFetch {
	t.Helper()
	return WebFetch{lookPath: noBrowser, limits: outputLimits{total: bashMaxOutput, line: bashMaxOutput, spillMax: spillMaxBytes, spillDir: t.TempDir()}}
}

func fetchArgs(t *testing.T, u string, render bool) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(webFetchArgs{URL: u, Render: render})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func fetch(t *testing.T, tl WebFetch, u string) Result {
	t.Helper()
	return tl.Run(context.Background(), Call{Args: fetchArgs(t, u, false)})
}

func serve(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s
}

func reply(contentType string, status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(headerContentType, contentType)
		w.WriteHeader(status)
		_, _ = fmt.Fprint(w, body)
	}
}

func TestWebFetchHTMLPage(t *testing.T) {
	var ua, accept string
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		ua, accept = r.Header.Get(headerUserAgent), r.Header.Get(headerAccept)
		reply("text/html; charset=utf-8", http.StatusOK, `<title>Doc</title><h1>Hi</h1><p>See <a href="/next">more</a>.</p>`)(w, r)
	})
	res := fetch(t, fetchTool(t), s.URL+"/page")
	want := s.URL + "/page (HTTP 200, text/html, via http)\n\nDoc\n\n# Hi\n\nSee more (" + s.URL + "/next)."
	if res.IsError || res.Text != want {
		t.Fatalf("result %+v\nwant %q", res, want)
	}
	if ua != fetchUserAgent || !strings.HasPrefix(accept, mimeHTML) {
		t.Fatalf("user agent %q, accept %q", ua, accept)
	}
}

func TestWebFetchTextualTypes(t *testing.T) {
	for _, tc := range []struct{ name, contentType, body, want string }{
		{"plain text", "text/plain", "line one\r\nline two\n", "line one\nline two\n"},
		{"json", "application/json", `{"a": [1, 2]}`, `{"a": [1, 2]}`},
		{"xml suffix", "application/rss+xml", "<rss>x</rss>", "<rss>x</rss>"},
		{"control characters", "text/plain", "a\x1b[31mb\x00c\td\re", "a[31mbc\td\ne"},
		{"invalid utf-8", "text/plain", "ok \xff\xfe end", "ok \uFFFD end"},
		{"sniffed without header", "", "just text", "just text"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header()[headerContentType] = []string{tc.contentType}
				_, _ = fmt.Fprint(w, tc.body)
			})
			res := fetch(t, fetchTool(t), s.URL)
			_, text, _ := strings.Cut(res.Text, "\n\n")
			if res.IsError || text != tc.want {
				t.Fatalf("result %+v, text %q, want %q", res, text, tc.want)
			}
		})
	}
}

func TestWebFetchBinaryRefused(t *testing.T) {
	s := serve(t, reply("image/png", http.StatusOK, "\x89PNG\r\n\x1a\n"))
	res := fetch(t, fetchTool(t), s.URL)
	if !res.IsError || !strings.Contains(res.Text, "image/png") || !strings.Contains(res.Text, "download it with another tool") {
		t.Fatalf("result %+v", res)
	}
}

func TestWebFetchNon2xxReturned(t *testing.T) {
	s := serve(t, reply("text/html", http.StatusNotFound, "<p>No such page</p>"))
	res := fetch(t, fetchTool(t), s.URL)
	if res.IsError || !strings.Contains(res.Text, "(HTTP 404, text/html, via http)") || !strings.HasSuffix(res.Text, "\n\nNo such page") {
		t.Fatalf("result %+v", res)
	}
}

func TestWebFetchEmptyBodyNoted(t *testing.T) {
	s := serve(t, reply("text/plain", http.StatusNotFound, ""))
	res := fetch(t, fetchTool(t), s.URL)
	want := s.URL + " (HTTP 404, text/plain, via http)\n\n" + emptyBodyNote
	if res.IsError || res.Text != want {
		t.Fatalf("result %+v, want text %q", res, want)
	}
}

func TestWebFetchScriptOnlyPageNoted(t *testing.T) {
	s := serve(t, reply("text/html", http.StatusOK, "<script>var a = 1;</script>"))
	res := fetch(t, fetchTool(t), s.URL)
	if res.IsError || !strings.HasSuffix(res.Text, noTextRender) || strings.Contains(res.Text, emptyBodyNote) {
		t.Fatalf("result %+v", res)
	}
}

func TestWebFetchZeroByteBodyOnlyEmptyNote(t *testing.T) {
	s := serve(t, reply("text/html", http.StatusOK, ""))
	res := fetch(t, fetchTool(t), s.URL)
	if res.IsError || !strings.HasSuffix(res.Text, emptyBodyNote) || strings.Contains(res.Text, "no readable text") {
		t.Fatalf("result %+v", res)
	}
}

func TestWebFetchScriptShellWithoutBrowserNoted(t *testing.T) {
	s := serve(t, reply("text/html", http.StatusOK, "<script>"+strings.Repeat("x", jsShellMinHTML)+"</script>"))
	res := fetch(t, fetchTool(t), s.URL)
	if res.IsError || !strings.HasSuffix(res.Text, noTextNote+noBrowserNote) || strings.Contains(res.Text, emptyBodyNote) || strings.Contains(res.Text, "render: true") {
		t.Fatalf("result %+v", res)
	}
}

func TestWebFetchRedirects(t *testing.T) {
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		var n int
		if _, err := fmt.Sscanf(r.URL.Path, "/r/%d", &n); err == nil && n > 0 {
			http.Redirect(w, r, fmt.Sprintf("/r/%d", n-1), http.StatusFound)
			return
		}
		if r.URL.Path == "/loop" {
			http.Redirect(w, r, "/loop", http.StatusFound)
			return
		}
		reply("text/plain", http.StatusOK, "landed")(w, r)
	})
	res := fetch(t, fetchTool(t), fmt.Sprintf("%s/r/%d", s.URL, fetchMaxRedirects))
	if res.IsError || !strings.HasPrefix(res.Text, s.URL+"/r/0 (HTTP 200") || !strings.Contains(res.Text, "landed") {
		t.Fatalf("result %+v", res)
	}
	res = fetch(t, fetchTool(t), s.URL+"/loop")
	if !res.IsError || !strings.Contains(res.Text, errTooManyRedirects.Error()) {
		t.Fatalf("result %+v", res)
	}
}

func hang(w http.ResponseWriter, r *http.Request) {
	w.Header().Set(headerContentType, "text/plain")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, "partial")
	w.(http.Flusher).Flush()
	<-r.Context().Done()
}

func TestWebFetchTimeout(t *testing.T) {
	s := serve(t, hang)
	tl := fetchTool(t)
	tl.Timeout = 100 * time.Millisecond
	res := fetch(t, tl, s.URL)
	if !res.IsError || !strings.Contains(res.Text, "timed out after 100ms") {
		t.Fatalf("result %+v", res)
	}
}

func TestWebFetchCancelled(t *testing.T) {
	started := make(chan struct{})
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		close(started)
		hang(w, r)
	})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		cancel()
	}()
	res := fetchTool(t).Run(ctx, Call{Args: fetchArgs(t, s.URL, false)})
	if !res.IsError || !strings.Contains(res.Text, context.Canceled.Error()) {
		t.Fatalf("result %+v", res)
	}
}

func TestWebFetchBodyCap(t *testing.T) {
	const limit = 1000
	s := serve(t, reply("text/plain", http.StatusOK, strings.Repeat("a", 4*limit)))
	tl := fetchTool(t)
	tl.maxBody = limit
	res := fetch(t, tl, s.URL)
	_, text, _ := strings.Cut(res.Text, "\n\n")
	if res.IsError || !strings.HasPrefix(text, strings.Repeat("a", limit)+"\n") || !strings.HasSuffix(text, fmt.Sprintf(bodyCutNote, limit)) {
		t.Fatalf("result %+v", res)
	}
}

func TestWebFetchLongTextSpilled(t *testing.T) {
	var body strings.Builder
	for i := range 100 {
		fmt.Fprintf(&body, "line %d of the page\n", i)
	}
	s := serve(t, reply("text/plain", http.StatusOK, body.String()))
	tl := fetchTool(t)
	tl.limits.total = 200
	res := fetch(t, tl, s.URL)
	if res.IsError || !strings.Contains(res.Text, "bytes of output omitted") || !strings.Contains(res.Text, tl.limits.spillDir) {
		t.Fatalf("result %+v", res)
	}
}

func TestWebFetchHTMLTextCut(t *testing.T) {
	const limit = 1000
	body := strings.Repeat(`<a href=/a/long/path>y</a>`, 30)
	s := serve(t, reply("text/html", http.StatusOK, body))
	tl := fetchTool(t)
	tl.maxBody = limit
	res := fetch(t, tl, s.URL)
	_, text, _ := strings.Cut(res.Text, "\n\n")
	note := fmt.Sprintf(textCutNote, limit)
	if res.IsError || !strings.HasSuffix(text, note) || len(text) > limit+len(note) || strings.Contains(text, "response cut") {
		t.Fatalf("result %+v", res)
	}
}

func TestWebFetchCharsetNote(t *testing.T) {
	for _, tc := range []struct{ contentType, charset string }{
		{"text/html; charset=ISO-8859-1", "ISO-8859-1"},
		{"text/plain; charset=\"windows-1252\"", "windows-1252"},
		{"text/html; charset=UTF-8", ""},
		{"text/plain; charset=us-ascii", ""},
		{"text/plain", ""},
	} {
		t.Run(tc.contentType, func(t *testing.T) {
			s := serve(t, reply(tc.contentType, http.StatusOK, "caf\xe9"))
			res := fetch(t, fetchTool(t), s.URL)
			hasNote := strings.Contains(res.Text, "may be garbled")
			if res.IsError || hasNote != (tc.charset != "") || hasNote && !strings.HasSuffix(res.Text, fmt.Sprintf(charsetNote, tc.charset)) {
				t.Fatalf("result %+v", res)
			}
		})
	}
}

const testPassword = "s3cret-pw"

func withCredentials(u string) string {
	return strings.Replace(u, "://", "://user:"+testPassword+"@", 1)
}

func TestWebFetchCredentialsRedacted(t *testing.T) {
	var auth atomic.Int32
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if user, pass, ok := r.BasicAuth(); ok && user == "user" && pass == testPassword {
			auth.Add(1)
		}
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/page", http.StatusFound)
			return
		}
		reply("text/html", http.StatusOK, `<p>See <a href="/next">next</a></p>`)(w, r)
	})
	res := fetch(t, fetchTool(t), withCredentials(s.URL)+"/start")
	redacted := strings.Replace(s.URL, "://", "://user:xxxxx@", 1)
	if res.IsError || strings.Contains(res.Text, testPassword) || !strings.HasPrefix(res.Text, redacted+"/page (HTTP 200") || !strings.Contains(res.Text, "("+s.URL+"/next)") {
		t.Fatalf("result %+v", res)
	}
	if auth.Load() != 2 {
		t.Fatalf("%d of 2 requests authenticated", auth.Load())
	}
	closed := serve(t, reply("text/plain", http.StatusOK, "x"))
	closed.Close()
	for _, u := range []string{withCredentials(closed.URL), withCredentials("ftp://host/x"), withCredentials("http://ho st/x")} {
		if res := fetch(t, fetchTool(t), u); !res.IsError || strings.Contains(res.Text, testPassword) {
			t.Fatalf("%q: result %+v", u, res)
		}
	}
}

func TestWebFetchRejectsSchemes(t *testing.T) {
	var hits atomic.Int32
	s := serve(t, func(http.ResponseWriter, *http.Request) { hits.Add(1) })
	host := strings.TrimPrefix(s.URL, "http://")
	for _, u := range []string{"file:///etc/passwd", "ftp://" + host + "/x", host + "/x", "//" + host, "http:///nohost", "-http://x", ""} {
		if res := fetch(t, fetchTool(t), u); !res.IsError {
			t.Fatalf("%q accepted: %+v", u, res)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("%d requests sent", hits.Load())
	}
}
