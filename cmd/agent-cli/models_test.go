package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/oauth"
	"github.com/agentnative-labs/agent-cli/internal/subscription"
)

const (
	fakeAPIKey   = "sk-DISTINCT-modelskey-77aa"
	modelsKeyVar = "MODELS_TEST_KEY"
	modelsOrgVar = "MODELS_TEST_ORG"

	openRouterBody = `{"data":[
		{"id":"vendor/sonnet","name":"Vendor: Sonnet 4","context_length":200000},
		{"id":"vendor/mini","name":"Mini","context_length":8000},
		{"id":"vendor/plain","name":"vendor/plain"},
		{"name":"no id"}]}`
	idOnlyBody = `{"object":"list","data":[{"id":"zeta"},{"id":"alpha-1","context_window":4096}]}`
	ctrlBody   = "{\"data\":[{\"id\":\"ok\",\"name\":\"Evil\\u001b[31mName\\u0007\"}]}"
)

// modelsServer answers by path prefix and records the headers of the last OpenRouter shaped request.
type modelsServer struct {
	srv *httptest.Server

	mu      sync.Mutex
	headers http.Header
}

func newModelsServer(t *testing.T) *modelsServer {
	t.Helper()
	m := &modelsServer{}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/or/models":
			m.mu.Lock()
			m.headers = r.Header.Clone()
			m.mu.Unlock()
			_, _ = io.WriteString(w, openRouterBody)
		case "/idonly/models":
			_, _ = io.WriteString(w, idOnlyBody)
		case "/ctrl/models":
			_, _ = io.WriteString(w, ctrlBody)
		case "/e401/models":
			w.WriteHeader(http.StatusUnauthorized)
		case "/e500/models":
			w.WriteHeader(http.StatusInternalServerError)
		case "/bad/models":
			_, _ = io.WriteString(w, "<html>")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *modelsServer) config(extra string) string {
	return fmt.Sprintf(`default_model: sonnet
providers:
  alpha:
    base_url: %[1]s/or
    api_key_env: %[2]s
    headers:
      X-Org: "${%[3]s}"
  beta:
    base_url: %[1]s/idonly/
  gamma:
    base_url: %[1]s/e401
  delta:
    base_url: %[1]s/e500
  eps:
    base_url: %[1]s/bad
  ctrl:
    base_url: %[1]s/ctrl
  cc:
    type: claude-code
models:
  sonnet: alpha/vendor/sonnet
  gone: alpha/vendor/retired
context:
  alpha/vendor/sonnet: 100000
  alpha/vendor/old: 5
  beta/alpha-1: 4096
image_model: alpha/vendor/img
%[4]s`, m.srv.URL, modelsKeyVar, modelsOrgVar, extra)
}

// plainSignin has no sign-in at all: only the HTTP client reaches the fake server.
func (m *modelsServer) plainSignin(t *testing.T) signin {
	return signin{
		http:     m.srv.Client(),
		now:      time.Now,
		store:    func(string) oauth.Store { return oauth.FileStore{Dir: t.TempDir()} },
		describe: subscription.Lookup,
	}
}

func runModels(t *testing.T, cfg string, s signin, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	doctorEnv(t, cfg)
	t.Setenv(modelsKeyVar, fakeAPIKey)
	t.Setenv(modelsOrgVar, "org1")
	var out, errOut bytes.Buffer
	code = modelsWith(args, &out, &errOut, s, nil)
	assertNoSecrets(t, out.String(), errOut.String())
	if strings.Contains(out.String()+errOut.String(), fakeAPIKey) {
		t.Fatalf("api key leaked:\n%s%s", out.String(), errOut.String())
	}
	return code, out.String(), errOut.String()
}

func TestModelsOpenRouterShape(t *testing.T) {
	m := newModelsServer(t)
	code, out, errOut := runModels(t, m.config(""), m.plainSignin(t), "alpha")
	if code != exitOK || errOut != "" {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if !strings.HasPrefix(out, "alpha (openai)\n") {
		t.Fatalf("heading: %s", out)
	}
	if got := strings.Fields(line(t, out, "alpha/vendor/sonnet  ")); strings.Join(got, " ") != "alpha/vendor/sonnet 200000 Vendor: Sonnet 4 sonnet" {
		t.Fatalf("sonnet row: %q", got)
	}
	if got := strings.Fields(line(t, out, "alpha/vendor/plain")); len(got) != 1 {
		t.Fatalf("name equal to the id must be omitted: %q", got)
	}
	if !strings.Contains(out, "3 of 3 models shown") || strings.Contains(out, "no id") {
		t.Fatalf("count or id-less entry: %s", out)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.headers.Get("Authorization") != "Bearer "+fakeAPIKey || m.headers.Get("X-Org") != "org1" {
		t.Fatalf("request headers %v", m.headers)
	}
}

func TestModelsIDOnlyAndSortedByID(t *testing.T) {
	m := newModelsServer(t)
	code, out, _ := runModels(t, m.config(""), m.plainSignin(t), "beta")
	if code != exitOK {
		t.Fatalf("exit %d", code)
	}
	if strings.Index(out, "beta/alpha-1") > strings.Index(out, "beta/zeta") || !strings.Contains(out, "beta/alpha-1  4096") {
		t.Fatalf("order or window: %s", out)
	}
	if got := strings.Fields(line(t, out, "beta/zeta")); len(got) != 1 {
		t.Fatalf("id-only row: %q", got)
	}
	if strings.Contains(out, "not offered") || strings.Contains(out, "configured") {
		t.Fatalf("beta/alpha-1 matches its window: %s", out)
	}
}

func TestModelsFilter(t *testing.T) {
	m := newModelsServer(t)
	_, out, _ := runModels(t, m.config(""), m.plainSignin(t), "alpha", "SONNET")
	if !strings.Contains(out, "1 of 3 models shown") || strings.Contains(out, "vendor/mini") {
		t.Fatalf("id filter: %s", out)
	}
	_, out, _ = runModels(t, m.config(""), m.plainSignin(t), "alpha", "mini")
	if !strings.Contains(out, "alpha/vendor/mini") || !strings.Contains(out, "1 of 3") {
		t.Fatalf("name filter: %s", out)
	}
	// The checks run on the full list, not on the filtered rows.
	for _, want := range []string{
		"not offered: models.gone = alpha/vendor/retired",
		"not offered: image_model = alpha/vendor/img",
		"context.alpha/vendor/sonnet: configured 100000, provider says 200000",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("filter hid %q:\n%s", want, out)
		}
	}
}

func TestModelsNotOfferedAndContextMismatch(t *testing.T) {
	m := newModelsServer(t)
	_, out, _ := runModels(t, m.config(""), m.plainSignin(t), "alpha")
	for _, want := range []string{
		"not offered: models.gone = alpha/vendor/retired",
		"not offered: image_model = alpha/vendor/img",
		"not offered: context.alpha/vendor/old",
		"context.alpha/vendor/sonnet: configured 100000, provider says 200000",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "not offered: models.sonnet") || strings.Contains(out, "not offered: default_model") {
		t.Fatalf("sonnet is offered: %s", out)
	}
}

func TestModelsUnknownProviderIsUsageError(t *testing.T) {
	m := newModelsServer(t)
	code, out, errOut := runModels(t, m.config(""), m.plainSignin(t), "nope")
	if code != exitUsage || out != "" || !strings.Contains(errOut, `unknown provider "nope"; providers: alpha, beta, cc, ctrl, delta, eps, gamma`) {
		t.Fatalf("exit %d out %q err %q", code, out, errOut)
	}
	if code, _, _ := runModels(t, m.config(""), m.plainSignin(t), "a", "b", "c"); code != exitUsage {
		t.Fatalf("three arguments: exit %d", code)
	}
}

func TestModelsMissingKeyNamesVariableOnly(t *testing.T) {
	m := newModelsServer(t)
	doctorEnv(t, m.config(""))
	t.Setenv(modelsKeyVar, "")
	var out, errOut bytes.Buffer
	code := modelsWith([]string{}, &out, &errOut, m.plainSignin(t), nil)
	if code != exitOK {
		t.Fatalf("others listed, so exit 0, got %d", code)
	}
	got := line(t, out.String(), "error:", modelsKeyVar)
	if !strings.Contains(got, "environment variable "+modelsKeyVar+" (api_key_env) is not set") {
		t.Fatalf("message: %s", got)
	}
	if !strings.Contains(out.String(), "beta/zeta") {
		t.Fatalf("beta must still print: %s", out.String())
	}
}

func TestModelsFailuresAreReportedPerProvider(t *testing.T) {
	m := newModelsServer(t)
	_, out, _ := runModels(t, m.config(""), m.plainSignin(t))
	for _, want := range []string{
		"gamma (openai)\n  error: models request answered HTTP 401\n",
		"delta (openai)\n  error: models request answered HTTP 500\n",
		"eps (openai)\n  error: models response is not the expected JSON\n",
		"alpha/vendor/sonnet",
		"beta/zeta",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	for _, name := range []string{"gamma", "delta", "eps"} {
		if strings.Contains(out, "not offered") && strings.Contains(out, name+"/") {
			t.Fatalf("checks must be skipped for %s", name)
		}
	}
}

func TestModelsExitCodes(t *testing.T) {
	m := newModelsServer(t)
	if code, _, _ := runModels(t, m.config(""), m.plainSignin(t), "gamma"); code != exitError {
		t.Fatalf("all failed: exit %d", code)
	}
	if code, out, _ := runModels(t, m.config(""), m.plainSignin(t), "cc"); code != exitOK || !strings.Contains(out, "cc (claude-code)\n  "+claudeModelsNote+"\n") {
		t.Fatalf("claude-code: exit %d out %q", code, out)
	}
	if code, _, _ := runModels(t, m.config(""), m.plainSignin(t), "beta"); code != exitOK {
		t.Fatalf("listed: exit %d", code)
	}
}

func TestModelsCleansControlCharacters(t *testing.T) {
	m := newModelsServer(t)
	_, out, _ := runModels(t, m.config(""), m.plainSignin(t), "ctrl")
	if strings.ContainsAny(out, "\x1b\x07") || !strings.Contains(out, "Evil [31mName") {
		t.Fatalf("control characters: %q", out)
	}
}

func TestModelsSigninProvider(t *testing.T) {
	f := newFakeAuthServer(t)
	cfg := "default_model: plan/gpt-5.5\nproviders:\n  plan:\n    type: chatgpt\ncontext:\n  plan/gpt-5.5: 111\n"
	stateDir := func() string { dir, _ := config.StateDir(); return dir }

	// Not signed in: the existing hint, exit 1.
	doctorEnv(t, cfg)
	var out, errOut bytes.Buffer
	if code := modelsWith(nil, &out, &errOut, f.signin(stateDir(), nil), nil); code != exitError || !strings.Contains(out.String(), "plan (chatgpt)\n  error: provider plan: not signed in; sign in with /login plan in chat or agent-cli login plan") {
		t.Fatalf("not signed in: exit %d out %q", code, out.String())
	}

	// Signed in, without a window.
	var sink bytes.Buffer
	if code := loginWith(nil, &sink, &sink, f.signin(stateDir(), nil)); code != exitOK {
		t.Fatalf("login: %s", sink.String())
	}
	out.Reset()
	if code := modelsWith(nil, &out, &errOut, f.signin(stateDir(), nil), nil); code != exitOK {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if got := strings.Fields(line(t, out.String(), "plan/gpt-5.5")); strings.Join(got, " ") != "plan/gpt-5.5 GPT-5.5" {
		t.Fatalf("no window column expected: %q", got)
	}

	// With a window that differs from the configured one.
	f.modelsBody = `{"models":[{"slug":"gpt-5.5","display_name":"GPT-5.5","visibility":"list","context_window":272000},{"slug":"hid","visibility":"hide"}]}`
	out.Reset()
	if code := modelsWith(nil, &out, &errOut, f.signin(stateDir(), nil), nil); code != exitOK {
		t.Fatalf("exit %d", code)
	}
	if got := strings.Fields(line(t, out.String(), "plan/gpt-5.5")); strings.Join(got, " ") != "plan/gpt-5.5 272000 GPT-5.5" {
		t.Fatalf("window column: %q", got)
	}
	if !strings.Contains(out.String(), "context.plan/gpt-5.5: configured 111, provider says 272000") || strings.Contains(out.String(), "hid") {
		t.Fatalf("mismatch or hidden model: %s", out.String())
	}
	assertNoSecrets(t, out.String(), errOut.String(), sink.String())
}
