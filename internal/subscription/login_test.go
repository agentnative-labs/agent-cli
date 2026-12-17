package subscription

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestLoginFirstThenLater(t *testing.T) {
	f := newFakeAuth(t)
	store := newMemStore()
	var out bytes.Buffer
	acct, err := Login(context.Background(), f.provider(), store, "plan", f.env(&out))
	if err != nil {
		t.Fatal(err)
	}
	if !acct.SignedIn || acct.Email != testEmail || !acct.Expiry.Equal(testNow.Add(time.Hour)) {
		t.Fatalf("account %+v", acct)
	}
	q := f.lastAuthorize()
	want := map[string]string{"response_type": "code", "client_id": "dynamic_agent_client", "agent_name_hint": "agent-cli",
		"scope":    "openid profile email offline_access resource.invoke chatgpt.tokens.use.direct",
		"resource": "https://api.openai.com/v1", "code_challenge_method": "S256"}
	for k, v := range want {
		if q.Get(k) != v {
			t.Errorf("authorize %s = %q, want %q", k, q.Get(k), v)
		}
	}
	if !strings.HasPrefix(q.Get("redirect_uri"), "http://127.0.0.1:") || !strings.HasSuffix(q.Get("redirect_uri"), "/auth/callback") ||
		q.Get("state") == "" || q.Get("nonce") == "" || q.Get("code_challenge") == "" {
		t.Fatalf("authorize query %v", q)
	}
	rec := store.record(t, "plan")
	if rec.ClientID != issuedClient || rec.Subject != "user-1" || rec.RefreshToken == "" || rec.IDToken == "" {
		t.Fatalf("record %+v", rec)
	}
	if q.Get("ext_agent_host_id") != "urn:uuid:"+rec.HostID || len(rec.HostID) != 36 {
		t.Fatalf("host id %q vs %q", q.Get("ext_agent_host_id"), rec.HostID)
	}
	form := f.form(0)
	if form.Get("client_id") != issuedClient || form.Get("code") != fakeCode || form.Get("resource") != "https://api.openai.com/v1" ||
		form.Get("redirect_uri") != q.Get("redirect_uri") || form.Get("code_verifier") == "" || form.Get("grant_type") != "authorization_code" {
		t.Fatalf("token form %v", form)
	}
	if !strings.HasPrefix(out.String(), "Continue with ChatGPT\nhttp") {
		t.Fatalf("output %q", out.String())
	}

	// The second sign-in uses the stored client id and the same host id.
	f.callback = func(q url.Values) url.Values { q.Del("client_id"); return q }
	if _, err := Login(context.Background(), f.provider(), store, "plan", f.env(&out)); err != nil {
		t.Fatal(err)
	}
	q2 := f.lastAuthorize()
	if q2.Get("client_id") != issuedClient || q2.Has("agent_name_hint") || q2.Get("ext_agent_host_id") != q.Get("ext_agent_host_id") {
		t.Fatalf("second authorize %v", q2)
	}
	if strings.Contains(q2.Encode(), rec.IDToken) || q2.Has("id_token_hint") {
		t.Fatal("ID token in the authorization URL")
	}
}

func TestLoginIDTokenChecks(t *testing.T) {
	cases := map[string]map[string]any{
		"unexpected issuer": {"iss": "https://evil.example"},
		"not for this":      {"aud": "oaiapp_other"},
		"expired":           {"exp": testNow.Add(-time.Hour).Unix()},
		"nonce":             {"nonce": "other"},
	}
	for want, claims := range cases {
		t.Run(want, func(t *testing.T) {
			f := newFakeAuth(t)
			f.claims = claims
			store := newMemStore()
			_, err := Login(context.Background(), f.provider(), store, "plan", f.env(&bytes.Buffer{}))
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("err %v", err)
			}
			if rec := store.record(t, "plan"); rec.AccessToken != "" || rec.RefreshToken != "" {
				t.Fatal("tokens stored after a failed check")
			}
		})
	}
}

func TestLoginMissingPlanScope(t *testing.T) {
	f := newFakeAuth(t)
	f.scope = "openid profile email offline_access"
	_, err := Login(context.Background(), f.provider(), newMemStore(), "plan", f.env(&bytes.Buffer{}))
	if err == nil || !strings.Contains(err.Error(), "plan usage was not granted") {
		t.Fatalf("err %v", err)
	}
}

func TestLoginIssuedClientID(t *testing.T) {
	for name, cb := range map[string]func(url.Values) url.Values{
		"carries no issued client id": func(q url.Values) url.Values { q.Del("client_id"); return q },
		"does not start with oaiapp_": func(q url.Values) url.Values { q.Set("client_id", "evil_123"); return q },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeAuth(t)
			f.callback = cb
			store := newMemStore()
			_, err := Login(context.Background(), f.provider(), store, "plan", f.env(&bytes.Buffer{}))
			if err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("err %v", err)
			}
			if _, found, _ := store.Load("plan"); found || f.formCount() != 0 {
				t.Fatal("stored or exchanged after a bad client id")
			}
		})
	}
}

func TestLoginCancelledStoresNothing(t *testing.T) {
	f := newFakeAuth(t)
	store := newMemStore()
	ctx, cancel := context.WithCancel(context.Background())
	env := f.env(&bytes.Buffer{})
	env.Open = func(string) error { cancel(); return nil }
	if _, err := Login(ctx, f.provider(), store, "plan", env); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	if store.saves != 0 {
		t.Fatal("stored after cancellation")
	}
}

// A first sign-in finished by another process during the browser wait keeps its client id
// and tokens when this one then fails at the exchange.
func TestLoginKeepsConcurrentFirstSignIn(t *testing.T) {
	f := newFakeAuth(t)
	f.tokenStatus, f.tokenBody = http.StatusBadRequest, `{"error":"invalid_grant"}`
	store := newMemStore()
	other := Record{ClientID: "oaiapp_other", HostID: "host-other", AccessToken: "other-access", RefreshToken: "other-refresh"}
	env := f.env(&bytes.Buffer{})
	env.Open = func(u string) error {
		if err := saveRecord(store, "plan", other); err != nil {
			t.Error(err)
		}
		return f.open(u)
	}
	if _, err := Login(context.Background(), f.provider(), store, "plan", env); err == nil {
		t.Fatal("login succeeded")
	}
	if got := store.record(t, "plan"); !reflect.DeepEqual(got, other) {
		t.Fatalf("record %+v", got)
	}
	if form := f.form(0); form.Get("client_id") != issuedClient {
		t.Fatalf("exchange used client id %q", form.Get("client_id"))
	}
}

func TestModels(t *testing.T) {
	f := newFakeAuth(t)
	models, err := Models(context.Background(), f.provider(), f.srv.Client(), fakeAccess)
	if err != nil || len(models) != 1 || models[0] != (Model{Slug: "gpt-5", DisplayName: "GPT-5"}) {
		t.Fatalf("models %v err %v", models, err)
	}
	if _, err := Models(context.Background(), f.provider(), f.srv.Client(), "wrong"); err == nil || strings.Contains(err.Error(), "wrong") {
		t.Fatalf("err %v", err)
	}
}

func TestLookup(t *testing.T) {
	if p, ok := Lookup("chatgpt"); !ok || p.Title != "ChatGPT" {
		t.Fatal("chatgpt not found")
	}
	if _, ok := Lookup("openai"); ok {
		t.Fatal("openai is not a subscription")
	}
}
