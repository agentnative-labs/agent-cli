package tool

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	testSecretEnv  = "AGENT_CLI_TEST_WEBFETCH_SECRET"
	testVisibleEnv = "AGENT_CLI_TEST_WEBFETCH_VISIBLE"
	// shellPage is HTML whose text JavaScript renders: little text, much markup.
	shellPage = `<html><head><title>App</title></head><body><div id="root"></div><script>`
)

// browserDir holds fake browsers; each records its arguments, environment and working directory
// next to itself, then runs body.
type browserDir struct {
	t   *testing.T
	dir string
}

func newBrowserDir(t *testing.T) browserDir {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake browsers are shell scripts")
	}
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv(testSecretEnv, "hidden-value")
	t.Setenv(testVisibleEnv, "visible-value")
	return browserDir{t: t, dir: t.TempDir()}
}

func (b browserDir) add(name, body string) {
	b.t.Helper()
	rec := filepath.Join(b.dir, name)
	script := fmt.Sprintf("#!/bin/sh\nrec='%s'\n: > \"$rec.args\"\nfor a in \"$@\"; do printf '%%s\\n' \"$a\" >> \"$rec.args\"; done\nenv > \"$rec.env\"\npwd > \"$rec.pwd\"\n%s\n", rec, body)
	if err := os.WriteFile(rec, []byte(script), 0o755); err != nil {
		b.t.Fatal(err)
	}
}

// printing adds a fake that prints output.
func (b browserDir) printing(name, output string) {
	b.t.Helper()
	if err := os.WriteFile(filepath.Join(b.dir, name+".out"), []byte(output), 0o600); err != nil {
		b.t.Fatal(err)
	}
	b.add(name, `cat "$rec.out"`)
}

func (b browserDir) record(name, kind string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(b.dir, name+"."+kind))
	return string(data), err == nil
}

func (b browserDir) args(name string) []string {
	b.t.Helper()
	data, ok := b.record(name, "args")
	if !ok {
		b.t.Fatalf("%s did not run", name)
	}
	return strings.Split(strings.TrimSuffix(data, "\n"), "\n")
}

// tool finds browsers only in the fake directory, by base name, so real browsers are never used.
func (b browserDir) tool() WebFetch {
	tl := fetchTool(b.t)
	tl.HiddenEnv = []string{testSecretEnv}
	tl.lookPath = func(name string) (string, error) {
		p := filepath.Join(b.dir, filepath.Base(name))
		if _, err := os.Stat(p); err != nil {
			return "", exec.ErrNotFound
		}
		return p, nil
	}
	return tl
}

func fetchWith(t *testing.T, tl WebFetch, u string, render bool) Result {
	t.Helper()
	return tl.Run(context.Background(), Call{Args: fetchArgs(t, u, render)})
}

func TestWebFetchFallbackOn403UsesLightpanda(t *testing.T) {
	b := newBrowserDir(t)
	b.printing(lightpandaName, "# Rendered\n\nbody\x07 text\n")
	b.printing(chromiumName, "<p>chromium</p>")
	s := serve(t, reply("text/html", http.StatusForbidden, "<p>blocked</p>"))
	res := fetchWith(t, b.tool(), s.URL, false)
	if res.IsError || res.Text != s.URL+" (via lightpanda)\n\n# Rendered\n\nbody text\n" {
		t.Fatalf("result %+v", res)
	}
	if got := strings.Join(b.args(lightpandaName), " "); got != "fetch --dump markdown "+s.URL {
		t.Fatalf("args %q", got)
	}
	if _, ran := b.record(chromiumName, "args"); ran {
		t.Fatal("chromium ran although lightpanda was found")
	}
	if env, _ := b.record(lightpandaName, "env"); !slices.Contains(strings.Split(env, "\n"), lightpandaTelemetryEnv+"=true") {
		t.Fatalf("lightpanda environment %q", env)
	}
}

func TestWebFetchBrowserEmptyOutput(t *testing.T) {
	b := newBrowserDir(t)
	b.printing(lightpandaName, " \n\t\n")
	s := serve(t, reply("text/html", http.StatusForbidden, "<p>blocked</p>"))
	res := fetchWith(t, b.tool(), s.URL, false)
	want := s.URL + " (HTTP 403, text/html, via http)\n\nblocked" + fmt.Sprintf(browserEmpty, lightpandaName)
	if res.IsError || res.Text != want {
		t.Fatalf("result %+v", res)
	}
	if res := fetchWith(t, b.tool(), s.URL, true); !res.IsError || res.Text != lightpandaName+": "+errBrowserEmpty.Error() {
		t.Fatalf("render result %+v", res)
	}
}

func TestWebFetchBrowserGetsNoCredentials(t *testing.T) {
	b := newBrowserDir(t)
	b.printing(chromiumName, `<p><a href="/next">next</a></p>`)
	res := fetchWith(t, b.tool(), withCredentials("http://site.test/page"), true)
	if res.IsError || res.Text != "http://user:xxxxx@site.test/page (via chromium)\n\nnext (http://site.test/next)" {
		t.Fatalf("result %+v", res)
	}
	args := b.args(chromiumName)
	if strings.Contains(strings.Join(args, " "), testPassword) || args[len(args)-1] != "http://site.test/page" {
		t.Fatalf("args %q", args)
	}
}

func TestWebFetchFallbackOnScriptShellUsesChromium(t *testing.T) {
	b := newBrowserDir(t)
	b.printing(googleChromeName, "<html><body><h1>App</h1><p>rendered text</p></body></html>")
	s := serve(t, reply("text/html", http.StatusOK, shellPage+strings.Repeat("var x = 1;\n", 300)+"</script></body></html>"))
	res := fetchWith(t, b.tool(), s.URL+"/app", false)
	if res.IsError || res.Text != s.URL+"/app (via google-chrome)\n\n# App\n\nrendered text" {
		t.Fatalf("result %+v", res)
	}
	args := b.args(googleChromeName)
	profile := strings.TrimPrefix(args[4], flagUserDataDir)
	want := []string{flagHeadless, flagDisableGPU, flagNoFirstRun, flagNoBrowserCheck, flagUserDataDir + profile, flagVirtualTime + strconv.Itoa(browserVirtualTimeMS), flagDumpDOM, s.URL + "/app"}
	if strings.Join(args, " ") != strings.Join(want, " ") {
		t.Fatalf("args %q", args)
	}
	if !strings.HasPrefix(profile, os.Getenv("TMPDIR")) {
		t.Fatalf("profile %q is not under the temp dir", profile)
	}
	if _, err := os.Stat(profile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("profile directory left behind: %v", err)
	}
	pwd, _ := b.record(googleChromeName, "pwd")
	realProfile, _ := filepath.EvalSymlinks(filepath.Dir(profile))
	if !strings.HasPrefix(strings.TrimSpace(pwd), realProfile) {
		t.Fatalf("working directory %q, profile %q", pwd, profile)
	}
	env, _ := b.record(googleChromeName, "env")
	if strings.Contains(env, testSecretEnv) || !strings.Contains(env, testVisibleEnv+"=visible-value") {
		t.Fatalf("browser environment %q", env)
	}
}

func TestWebFetchRenderSkipsRequest(t *testing.T) {
	b := newBrowserDir(t)
	b.printing(chromiumName, "<p>only rendered</p>")
	var hits atomic.Int32
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		reply("text/plain", http.StatusOK, "plain")(w, r)
	})
	res := fetchWith(t, b.tool(), s.URL, true)
	if res.IsError || !strings.HasSuffix(res.Text, "(via chromium)\n\nonly rendered") || hits.Load() != 0 {
		t.Fatalf("result %+v, %d requests", res, hits.Load())
	}
}

func TestWebFetchNoFallbackForNormalPage(t *testing.T) {
	b := newBrowserDir(t)
	b.printing(lightpandaName, "rendered")
	s := serve(t, reply("text/html", http.StatusOK, "<p>"+strings.Repeat("plenty of text ", 50)+"</p>"))
	res := fetchWith(t, b.tool(), s.URL, false)
	if res.IsError || !strings.Contains(res.Text, "via http") {
		t.Fatalf("result %+v", res)
	}
	if _, ran := b.record(lightpandaName, "args"); ran {
		t.Fatal("browser ran for a normal page")
	}
}

func TestWebFetchNoFallbackOnConnectionError(t *testing.T) {
	b := newBrowserDir(t)
	b.printing(lightpandaName, "rendered")
	s := serve(t, reply("text/plain", http.StatusOK, "x"))
	s.Close()
	res := fetchWith(t, b.tool(), s.URL, false)
	if !res.IsError {
		t.Fatalf("result %+v", res)
	}
	if _, ran := b.record(lightpandaName, "args"); ran {
		t.Fatal("browser ran after a connection error")
	}
}

func TestWebFetchWithoutBrowser(t *testing.T) {
	b := newBrowserDir(t)
	s := serve(t, reply("text/html", http.StatusTooManyRequests, "<p>slow down</p>"))
	res := fetchWith(t, b.tool(), s.URL, false)
	want := s.URL + " (HTTP 429, text/html, via http)\n\nslow down" + noBrowserNote
	if res.IsError || res.Text != want {
		t.Fatalf("result %+v", res)
	}
	if res := fetchWith(t, b.tool(), s.URL, true); !res.IsError || !strings.Contains(res.Text, "no headless browser found") {
		t.Fatalf("render result %+v", res)
	}
}

func TestWebFetchBrowserFailureKeepsFirstResult(t *testing.T) {
	b := newBrowserDir(t)
	b.add(lightpandaName, "echo 'navigation failed' >&2\nexit 3")
	s := serve(t, reply("text/html", http.StatusServiceUnavailable, "<p>down</p>"))
	res := fetchWith(t, b.tool(), s.URL, false)
	if res.IsError || !strings.Contains(res.Text, "HTTP 503") || !strings.Contains(res.Text, "lightpanda failed: exit status 3: navigation failed") {
		t.Fatalf("result %+v", res)
	}
	if res := fetchWith(t, b.tool(), s.URL, true); !res.IsError || !strings.Contains(res.Text, "navigation failed") {
		t.Fatalf("render result %+v", res)
	}
}
