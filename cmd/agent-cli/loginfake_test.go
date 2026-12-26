package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/oauth"
	"github.com/agentnative-labs/agent-cli/internal/subscription"
)

// Distinctive fake secrets: none of them may appear in output, errors, events or transcript lines.
const (
	fakeAccessToken  = "at-DISTINCT-access-4f9e2b"
	fakeRefreshToken = "rt-DISTINCT-refresh-8d1c7a"
	fakeAuthCode     = "code-DISTINCT-3a6b0e"
	fakeIssuedClient = "oaiapp_cmdtest"
)

var fakeNow = time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)

// fakeAuthServer stands in for the authorization server, the models endpoint and the Responses API.
type fakeAuthServer struct {
	srv *httptest.Server

	mu    sync.Mutex
	nonce string
	// tokenStatus and tokenBody replace the token answer when set.
	tokenStatus int
	tokenBody   string
	modelsFail  bool
	modelsBody  string
	// responses are the answers of the Responses endpoint in order; requests records the bodies.
	responses []string
	requests  [][]byte
	// respHeaders are set on every Responses answer.
	respHeaders map[string]string
}

func newFakeAuthServer(t *testing.T) *fakeAuthServer {
	f := &fakeAuthServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("/token", f.token)
	mux.HandleFunc("/revoke", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
	mux.HandleFunc("/models", f.models)
	mux.HandleFunc("/v1/responses", f.respond)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAuthServer) token(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	status, body, nonce := f.tokenStatus, f.tokenBody, f.nonce
	f.mu.Unlock()
	if status != 0 {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
		return
	}
	claims, _ := json.Marshal(map[string]any{"iss": "https://auth.openai.com", "aud": fakeIssuedClient,
		"exp": fakeNow.Add(time.Hour).Unix(), "nonce": nonce, "email": "me@example.com", "sub": "u1"})
	idt := "e30." + base64.RawURLEncoding.EncodeToString(claims) + ".sig"
	_ = json.NewEncoder(w).Encode(map[string]any{"access_token": fakeAccessToken, "refresh_token": fakeRefreshToken,
		"id_token": idt, "expires_in": 3600, "scope": "openid email offline_access chatgpt.tokens.use.direct"})
}

func (f *fakeAuthServer) models(w http.ResponseWriter, r *http.Request) {
	if f.modelsFail {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	if f.modelsBody != "" {
		_, _ = io.WriteString(w, f.modelsBody)
		return
	}
	_, _ = io.WriteString(w, `{"models":[{"slug":"gpt-5.5","display_name":"GPT-5.5","visibility":"list"}]}`)
}

func (f *fakeAuthServer) respond(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.requests = append(f.requests, body)
	answer := f.responses[0]
	f.responses = f.responses[1:]
	f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+fakeAccessToken {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	for k, v := range f.respHeaders {
		w.Header().Set(k, v)
	}
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = io.WriteString(w, answer)
}

// open is the fake browser; callback edits the callback query.
func (f *fakeAuthServer) open(callback func(url.Values)) oauth.Opener {
	return func(authURL string) error {
		u, _ := url.Parse(authURL)
		q := u.Query()
		f.mu.Lock()
		f.nonce = q.Get("nonce")
		f.mu.Unlock()
		cb := url.Values{"code": {fakeAuthCode}, "state": {q.Get("state")}, "client_id": {fakeIssuedClient}}
		if callback != nil {
			callback(cb)
		}
		go func() {
			if resp, err := http.Get(q.Get("redirect_uri") + "?" + cb.Encode()); err == nil {
				_ = resp.Body.Close()
			}
		}()
		return nil
	}
}

func (f *fakeAuthServer) signin(stateDir string, callback func(url.Values)) signin {
	return signin{
		store: func(string) oauth.Store { return oauth.FileStore{Dir: filepath.Join(stateDir, oauth.CredentialsDir)} },
		open:  f.open(callback),
		http:  f.srv.Client(),
		now:   func() time.Time { return fakeNow },
		// The callback either arrives at once or the test is about the timeout.
		timeout: 5 * time.Second,
		describe: func(typ string) (subscription.Provider, bool) {
			p, ok := subscription.Lookup(typ)
			p.TokenURL, p.RevokeURL, p.ModelsURL, p.APIBaseURL = f.srv.URL+"/token", f.srv.URL+"/revoke", f.srv.URL+"/models", f.srv.URL+"/v1"
			return p, ok
		},
	}
}

// signinEnv isolates HOME, the state directory and the config; it returns the state directory.
func signinEnv(t *testing.T, providers string) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	stateHome := t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateHome)
	t.Setenv(config.EnvProfile, "")
	configHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configHome)
	cfg := fmt.Sprintf("default_model: x/m\nproviders:\n%sguard:\n  command: /usr/bin/false\n", providers)
	if err := os.MkdirAll(filepath.Join(configHome, "agent-cli"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configHome, "agent-cli", "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(stateHome, "agent-cli")
}

// assertNoSecrets fails when any fake secret shows up in the given texts.
func assertNoSecrets(t *testing.T, texts ...string) {
	t.Helper()
	for _, s := range texts {
		for _, secret := range []string{fakeAccessToken, fakeRefreshToken, fakeAuthCode} {
			if bytes.Contains([]byte(s), []byte(secret)) {
				t.Fatalf("secret %s leaked in %q", secret, s)
			}
		}
	}
}
