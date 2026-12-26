package subscription

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/llm"
)

// The llm client takes a Source as its Auth without importing this package.
var _ llm.Auth = (*Source)(nil)

// signedIn returns a store holding a record whose access token expires at expiry.
func signedIn(t *testing.T, expiry time.Time) *memStore {
	t.Helper()
	store := newMemStore()
	rec := Record{ClientID: issuedClient, HostID: "host-1", Email: testEmail, IDToken: "idt",
		AccessToken: fakeAccess + "-old", RefreshToken: fakeRefresh + "-old", Expiry: expiry}
	if err := saveRecord(store, "plan", rec); err != nil {
		t.Fatal(err)
	}
	store.saves = 0
	return store
}

func newSource(t *testing.T, f *fakeAuth, store *memStore) *Source {
	return &Source{Provider: f.provider(), Store: store, Name: "plan", HTTP: f.srv.Client(),
		Now: func() time.Time { return testNow }, LockDir: f.lockDir}
}

func TestSourceFreshTokenNoRefresh(t *testing.T) {
	f := newFakeAuth(t)
	s := newSource(t, f, signedIn(t, testNow.Add(time.Hour)))
	tok, err := s.Token(context.Background())
	if err != nil || tok != fakeAccess+"-old" || f.refreshCount() != 0 {
		t.Fatalf("token %q err %v refreshes %d", tok, err, f.refreshCount())
	}
}

func TestSourceOneRefreshForConcurrentCallers(t *testing.T) {
	f := newFakeAuth(t)
	store := signedIn(t, testNow.Add(time.Minute))
	s := newSource(t, f, store)
	f.refreshGate = make(chan struct{})
	const callers = 8
	var wg sync.WaitGroup
	tokens := make([]string, callers)
	errs := make([]error, callers)
	for i := range callers {
		wg.Go(func() { tokens[i], errs[i] = s.Token(context.Background()) })
	}
	close(f.refreshGate)
	wg.Wait()
	for i := range callers {
		if errs[i] != nil || tokens[i] != fakeAccess+"-1" {
			t.Fatalf("caller %d: %q %v", i, tokens[i], errs[i])
		}
	}
	if f.refreshCount() != 1 {
		t.Fatalf("%d refreshes", f.refreshCount())
	}
	form := f.form(0)
	if form.Get("refresh_token") != fakeRefresh+"-old" || form.Get("client_id") != issuedClient ||
		form.Get("resource") != chatGPTResource || form.Has("scope") {
		t.Fatalf("refresh form %v", form)
	}
}

func TestSourceSavesRotationBeforeReturn(t *testing.T) {
	f := newFakeAuth(t)
	store := signedIn(t, testNow.Add(-time.Hour))
	s := newSource(t, f, store)
	tok, err := s.Token(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	rec := store.record(t, "plan")
	if store.saves != 1 || rec.AccessToken != tok || rec.RefreshToken != fakeRefresh+"-1" || rec.HostID != "host-1" {
		t.Fatalf("saves %d record %+v", store.saves, rec)
	}
}

func TestSourceGrantGone(t *testing.T) {
	for _, code := range grantGone {
		t.Run(code, func(t *testing.T) {
			f := newFakeAuth(t)
			f.tokenStatus, f.tokenBody = http.StatusBadRequest, `{"error":"`+code+`"}`
			store := signedIn(t, testNow.Add(-time.Hour))
			_, err := newSource(t, f, store).Token(context.Background())
			if !errors.Is(err, ErrSignInAgain) || !strings.Contains(err.Error(), "/login plan in chat or agent-cli login plan") {
				t.Fatalf("err %v", err)
			}
			rec := store.record(t, "plan")
			if rec.AccessToken != "" || rec.RefreshToken != "" || rec.ClientID != issuedClient || rec.HostID != "host-1" {
				t.Fatalf("record %+v", rec)
			}
		})
	}
}

func TestSourceOtherRefreshErrorKeepsTokens(t *testing.T) {
	f := newFakeAuth(t)
	f.tokenStatus, f.tokenBody = http.StatusInternalServerError, `{"error":"server_error"}`
	store := signedIn(t, testNow.Add(-time.Hour))
	_, err := newSource(t, f, store).Token(context.Background())
	if err == nil || errors.Is(err, ErrSignInAgain) || strings.Contains(err.Error(), fakeRefresh) {
		t.Fatalf("err %v", err)
	}
	if store.record(t, "plan").RefreshToken == "" {
		t.Fatal("tokens cleared on a transient error")
	}
}

func TestSourceNotSignedIn(t *testing.T) {
	f := newFakeAuth(t)
	_, err := newSource(t, f, newMemStore()).Token(context.Background())
	if !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("err %v", err)
	}
}

func TestSourceForceRefresh(t *testing.T) {
	f := newFakeAuth(t)
	s := newSource(t, f, signedIn(t, testNow.Add(time.Hour)))
	old, _ := s.Token(context.Background())
	tok, err := s.ForceRefresh(context.Background(), old)
	if err != nil || tok != fakeAccess+"-1" {
		t.Fatalf("token %q err %v", tok, err)
	}
	// A second caller holding the same rejected token gets the new one without another refresh.
	tok, err = s.ForceRefresh(context.Background(), old)
	if err != nil || tok != fakeAccess+"-1" || f.refreshCount() != 1 {
		t.Fatalf("token %q err %v refreshes %d", tok, err, f.refreshCount())
	}
}

func TestLogout(t *testing.T) {
	f := newFakeAuth(t)
	store := signedIn(t, testNow.Add(time.Hour))
	res, err := Logout(context.Background(), f.provider(), store, "plan", f.env(&bytes.Buffer{}))
	if err != nil || !res.WasSignedIn || res.RevokeErr != nil {
		t.Fatalf("result %+v err %v", res, err)
	}
	form := f.form(0)
	if form.Get("token") != fakeRefresh+"-old" || form.Get("token_type_hint") != "refresh_token" || form.Get("client_id") != issuedClient {
		t.Fatalf("revoke form %v", form)
	}
	rec := store.record(t, "plan")
	if rec.AccessToken != "" || rec.RefreshToken != "" || rec.ClientID != issuedClient || rec.HostID != "host-1" || rec.IDToken != "idt" {
		t.Fatalf("record %+v", rec)
	}
	acct, _ := AccountOf(store, "plan")
	if acct.SignedIn || acct.Email != testEmail {
		t.Fatalf("account %+v", acct)
	}
	res, err = Logout(context.Background(), f.provider(), store, "plan", f.env(&bytes.Buffer{}))
	if err != nil || res.WasSignedIn {
		t.Fatalf("second logout %+v %v", res, err)
	}
}

func TestLogoutSurvivesRevokeFailure(t *testing.T) {
	f := newFakeAuth(t)
	f.revokeFails = true
	store := signedIn(t, testNow.Add(time.Hour))
	res, err := Logout(context.Background(), f.provider(), store, "plan", f.env(&bytes.Buffer{}))
	if err != nil || res.RevokeErr == nil || strings.Contains(res.RevokeErr.Error(), fakeRefresh) {
		t.Fatalf("result %+v err %v", res, err)
	}
	if store.record(t, "plan").RefreshToken != "" {
		t.Fatal("refresh token kept after a failed revoke")
	}
}
