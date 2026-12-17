package oauth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const (
	fakeRefresh = "rt-SECRET-refresh-7f3a"
	fakeCode    = "code-SECRET-91bd"
	fakeAccess  = "at-SECRET-access-c0de"
)

var testNow = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// tokenServer records the form of each request and answers with status and body.
func tokenServer(t *testing.T, status int, body string) (*httptest.Server, *url.Values) {
	t.Helper()
	got := &url.Values{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != contentTypeForm {
			t.Errorf("method %s content type %s", r.Method, r.Header.Get("Content-Type"))
		}
		_ = r.ParseForm()
		*got = r.PostForm
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, got
}

func TestExchange(t *testing.T) {
	srv, form := tokenServer(t, http.StatusOK,
		`{"access_token":"`+fakeAccess+`","refresh_token":"`+fakeRefresh+`","id_token":"idt","expires_in":3600,"scope":"openid email"}`)
	tok, err := Exchange(context.Background(), srv.Client(), srv.URL, "cid", fakeCode, "verif", "http://127.0.0.1:1/cb",
		url.Values{"resource": {"https://res"}}, testNow)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"grant_type": "authorization_code", "client_id": "cid", "code": fakeCode,
		"code_verifier": "verif", "redirect_uri": "http://127.0.0.1:1/cb", "resource": "https://res"}
	for k, v := range want {
		if form.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, form.Get(k), v)
		}
	}
	if len(*form) != len(want) {
		t.Errorf("form has extra fields: %v", *form)
	}
	if tok.AccessToken != fakeAccess || tok.RefreshToken != fakeRefresh || tok.IDToken != "idt" ||
		!tok.Expiry.Equal(testNow.Add(time.Hour)) || strings.Join(tok.Scopes, " ") != "openid email" {
		t.Fatalf("token %+v", tok)
	}
}

func TestRefreshKeepsRefreshTokenWhenNotRotated(t *testing.T) {
	srv, form := tokenServer(t, http.StatusOK, `{"access_token":"new"}`)
	tok, err := Refresh(context.Background(), srv.Client(), srv.URL, "cid", fakeRefresh, url.Values{"resource": {"r"}}, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if form.Get("grant_type") != "refresh_token" || form.Get("refresh_token") != fakeRefresh || form.Get("client_id") != "cid" ||
		form.Get("resource") != "r" || form.Has("scope") {
		t.Fatalf("form %v", *form)
	}
	if tok.RefreshToken != fakeRefresh || !tok.Expiry.IsZero() || tok.Scopes != nil {
		t.Fatalf("token %+v", tok)
	}
}

func TestTokenErrorMapping(t *testing.T) {
	srv, _ := tokenServer(t, http.StatusBadRequest,
		`{"error":"invalid_grant","error_description":"code `+fakeCode+"\\u001b[2J expired\",\"echo\":\""+fakeRefresh+`"}`)
	_, err := Refresh(context.Background(), srv.Client(), srv.URL, "cid", fakeRefresh, nil, testNow)
	var te *TokenError
	if !errors.As(err, &te) || te.Code != "invalid_grant" || te.Status != http.StatusBadRequest {
		t.Fatalf("err %#v", err)
	}
	if strings.Contains(err.Error(), "\x1b") || strings.Contains(err.Error(), fakeRefresh) {
		t.Fatalf("error text %q", err)
	}
}

func TestTokenErrorWithoutJSON(t *testing.T) {
	srv, _ := tokenServer(t, http.StatusBadGateway, "<html>"+fakeRefresh+"</html>")
	_, err := Exchange(context.Background(), srv.Client(), srv.URL, "c", fakeCode, "v", "r", nil, testNow)
	if err == nil || err.Error() != "authorization server answered HTTP 502" {
		t.Fatalf("err %v", err)
	}
}

func TestTokenOversizedBody(t *testing.T) {
	srv, _ := tokenServer(t, http.StatusOK, `{"access_token":"`+strings.Repeat("a", MaxResponseBytes)+`"}`)
	_, err := Exchange(context.Background(), srv.Client(), srv.URL, "c", fakeCode, "v", "r", nil, testNow)
	if !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("err %v", err)
	}
}

func TestTokenMissingAccessToken(t *testing.T) {
	srv, _ := tokenServer(t, http.StatusOK, `{"refresh_token":"`+fakeRefresh+`"}`)
	_, err := Exchange(context.Background(), srv.Client(), srv.URL, "c", fakeCode, "v", "r", nil, testNow)
	if err == nil || strings.Contains(err.Error(), fakeRefresh) {
		t.Fatalf("err %v", err)
	}
}

func TestRevoke(t *testing.T) {
	srv, form := tokenServer(t, http.StatusOK, ``)
	if err := Revoke(context.Background(), srv.Client(), srv.URL, "cid", fakeRefresh); err != nil {
		t.Fatal(err)
	}
	if form.Get("token") != fakeRefresh || form.Get("token_type_hint") != "refresh_token" || form.Get("client_id") != "cid" {
		t.Fatalf("form %v", *form)
	}
}
