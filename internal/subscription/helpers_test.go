package subscription

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	fakeAccess   = "at-SECRET-access-5a1e"
	fakeRefresh  = "rt-SECRET-refresh-77c9"
	fakeCode     = "code-SECRET-b0b0"
	issuedClient = "oaiapp_test123"
	testEmail    = "user@example.com"
)

var testNow = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

// memStore is an in-memory oauth.Store.
type memStore struct {
	mu    sync.Mutex
	data  map[string][]byte
	saves int
}

func newMemStore() *memStore { return &memStore{data: map[string][]byte{}} }

func (m *memStore) Load(name string) ([]byte, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.data[name]
	return d, ok, nil
}

func (m *memStore) Save(name string, record []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[name] = append([]byte(nil), record...)
	m.saves++
	return nil
}

func (m *memStore) Delete(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, name)
	return nil
}

func (m *memStore) record(t *testing.T, name string) Record {
	t.Helper()
	rec, _, err := loadRecord(m, name)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func makeJWT(claims map[string]any) string {
	payload, _ := json.Marshal(claims)
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"RS256"}`)) + "." + enc(payload) + ".c2ln"
}

// fakeAuth is an authorization server with token, revoke and models endpoints.
type fakeAuth struct {
	t   *testing.T
	srv *httptest.Server

	mu sync.Mutex
	// authorize holds the query of each authorization URL the fake browser opened.
	authorize []url.Values
	forms     []url.Values
	refreshes int
	// callback overrides the callback query the browser sends; nil means a valid one.
	callback func(q url.Values) url.Values
	// claims change the ID token's claims; nonce is filled from the authorization request.
	claims map[string]any
	scope  string
	// tokenStatus and tokenBody replace the token endpoint's answer when set.
	tokenStatus int
	tokenBody   string
	revokeFails bool
	// refreshGate, when set, is waited on inside each token request.
	refreshGate chan struct{}
	// lockDir is shared by the sign-ins and sources of one test, as the state directory is.
	lockDir string
}

// loginSuffix marks the tokens of an authorization code exchange; refreshes count up instead.
const loginSuffix = "login"

func newFakeAuth(t *testing.T) *fakeAuth {
	f := &fakeAuth{t: t, scope: strings.Join(chatGPTScopes, " "), lockDir: t.TempDir()}
	mux := http.NewServeMux()
	mux.HandleFunc("/token", f.token)
	mux.HandleFunc("/revoke", f.revoke)
	mux.HandleFunc("/models", f.models)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAuth) provider() Provider {
	p := ChatGPT
	p.AuthorizeURL, p.TokenURL, p.RevokeURL, p.ModelsURL = f.srv.URL+"/authorize", f.srv.URL+"/token", f.srv.URL+"/revoke", f.srv.URL+"/models"
	return p
}

func (f *fakeAuth) lastAuthorize() url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.authorize[len(f.authorize)-1]
}

func (f *fakeAuth) refreshCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.refreshes
}

func (f *fakeAuth) form(i int) url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.forms[i]
}

func (f *fakeAuth) formCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.forms)
}

func (f *fakeAuth) idToken(nonce string) string {
	c := map[string]any{"iss": chatGPTIssuer, "aud": []string{issuedClient}, "exp": testNow.Add(time.Hour).Unix(),
		"nonce": nonce, "email": testEmail, "sub": "user-1"}
	for k, v := range f.claims {
		c[k] = v
	}
	return makeJWT(c)
}

func (f *fakeAuth) token(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	f.mu.Lock()
	f.forms = append(f.forms, r.PostForm)
	status, body, gate := f.tokenStatus, f.tokenBody, f.refreshGate
	nonce := ""
	if len(f.authorize) > 0 {
		nonce = f.authorize[len(f.authorize)-1].Get("nonce")
	}
	n := loginSuffix
	if r.PostForm.Get("grant_type") == "refresh_token" {
		f.refreshes++
		nonce, n = "", fmt.Sprint(f.refreshes)
	}
	f.mu.Unlock()
	if gate != nil {
		<-gate
	}
	if status != 0 {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
		return
	}
	resp := map[string]any{"access_token": fakeAccess + "-" + n, "refresh_token": fakeRefresh + "-" + n,
		"expires_in": 3600, "scope": f.scope, "id_token": f.idToken(nonce)}
	_ = json.NewEncoder(w).Encode(resp)
}

func (f *fakeAuth) revoke(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	f.mu.Lock()
	f.forms = append(f.forms, r.PostForm)
	f.mu.Unlock()
	if f.revokeFails {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
}

func (f *fakeAuth) models(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer "+fakeAccess) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	_, _ = io.WriteString(w, `{"models":[{"slug":"gpt-5","display_name":"GPT-5","visibility":"list"},{"slug":"hidden","display_name":"H","visibility":"hide"}]}`)
}

// open is the fake browser: it records the authorization URL and calls the redirect URI.
func (f *fakeAuth) open(authURL string) error {
	u, err := url.Parse(authURL)
	if err != nil {
		return err
	}
	q := u.Query()
	f.mu.Lock()
	f.authorize = append(f.authorize, q)
	f.mu.Unlock()
	cb := url.Values{"code": {fakeCode}, "state": {q.Get("state")}, "client_id": {issuedClient}}
	if f.callback != nil {
		cb = f.callback(cb)
	}
	go func() {
		resp, err := http.Get(q.Get("redirect_uri") + "?" + cb.Encode())
		if err == nil {
			_ = resp.Body.Close()
		}
	}()
	return nil
}

func (f *fakeAuth) env(out io.Writer) Env {
	return Env{Out: out, Open: f.open, HTTP: f.srv.Client(), Now: func() time.Time { return testNow }, Timeout: 5 * time.Second, LockDir: f.lockDir}
}
