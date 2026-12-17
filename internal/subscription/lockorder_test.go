package subscription

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

// blockedFor proves that done stays silent while another holder keeps the record lock.
const blockedFor = 200 * time.Millisecond

// refreshHoldingLock starts a refresh of the old grant and returns once it holds the
// record lock and waits inside the token request until f.refreshGate, set by the caller, closes.
func refreshHoldingLock(t *testing.T, f *fakeAuth, store *memStore) <-chan error {
	t.Helper()
	src := newSource(t, f, store)
	refreshed := make(chan error, 1)
	go func() {
		_, err := src.Token(context.Background())
		refreshed <- err
	}()
	for f.refreshCount() == 0 {
		time.Sleep(time.Millisecond)
	}
	return refreshed
}

func assertBlocked(t *testing.T, done <-chan error, what string) {
	t.Helper()
	select {
	case err := <-done:
		t.Fatalf("%s finished while a refresh held the lock: %v", what, err)
	case <-time.After(blockedFor):
	}
}

// A refresh of the old grant that is still running when the browser returns must not
// overwrite the new sign-in.
func TestLoginAfterRefreshDuringBrowserWait(t *testing.T) {
	f := newFakeAuth(t)
	store := signedIn(t, testNow.Add(-time.Hour))
	f.refreshGate = make(chan struct{})
	env := f.env(&bytes.Buffer{})
	started := make(chan (<-chan error), 1)
	env.Open = func(authURL string) error {
		started <- refreshHoldingLock(t, f, store)
		return f.open(authURL)
	}
	done := make(chan error, 1)
	go func() {
		_, err := Login(context.Background(), f.provider(), store, "plan", env)
		done <- err
	}()
	refreshed := <-started
	assertBlocked(t, done, "login")
	close(f.refreshGate)
	if err := <-refreshed; err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	rec := store.record(t, "plan")
	if rec.AccessToken != fakeAccess+"-"+loginSuffix || rec.RefreshToken != fakeRefresh+"-"+loginSuffix ||
		rec.ClientID != issuedClient || rec.HostID != "host-1" {
		t.Fatalf("record %+v", rec)
	}
}

// A logout waits for a running refresh, revokes the rotated token and stays signed out.
func TestLogoutDuringRefresh(t *testing.T) {
	f := newFakeAuth(t)
	store := signedIn(t, testNow.Add(-time.Hour))
	f.refreshGate = make(chan struct{})
	refreshed := refreshHoldingLock(t, f, store)
	done := make(chan error, 1)
	go func() {
		_, err := Logout(context.Background(), f.provider(), store, "plan", f.env(&bytes.Buffer{}))
		done <- err
	}()
	assertBlocked(t, done, "logout")
	close(f.refreshGate)
	if err := <-refreshed; err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := f.form(1).Get("token"); got != fakeRefresh+"-1" {
		t.Fatalf("revoked %q, want the rotated refresh token", got)
	}
	if rec := store.record(t, "plan"); rec.AccessToken != "" || rec.RefreshToken != "" {
		t.Fatalf("record %+v", rec)
	}
	// A source that refreshes after the logout finds no grant and saves nothing.
	src := newSource(t, f, store)
	if _, err := src.ForceRefresh(context.Background(), fakeAccess+"-1"); !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("err %v", err)
	}
	if rec := store.record(t, "plan"); rec.RefreshToken != "" {
		t.Fatal("the signed-out record came back")
	}
}
