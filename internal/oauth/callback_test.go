package oauth

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

const (
	testPath  = "/auth/callback"
	testState = "state-123"
	waitLong  = 5 * time.Second
)

type waitResult struct {
	values url.Values
	err    error
}

func startCallback(t *testing.T) (*Callback, chan waitResult) {
	t.Helper()
	c, err := Listen(testPath, testState)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	done := make(chan waitResult, 1)
	go func() {
		v, err := c.Wait(context.Background(), waitLong)
		done <- waitResult{v, err}
	}()
	return c, done
}

func get(t *testing.T, rawURL string) (int, string) {
	t.Helper()
	resp, err := http.Get(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func await(t *testing.T, done chan waitResult) waitResult {
	t.Helper()
	select {
	case r := <-done:
		return r
	case <-time.After(waitLong):
		t.Fatal("Wait did not return")
		return waitResult{}
	}
}

func TestCallbackBoundToLoopback(t *testing.T) {
	c, _ := startCallback(t)
	addr := c.Addr().(*net.TCPAddr)
	if !addr.IP.Equal(net.IPv4(127, 0, 0, 1)) || addr.Port == 0 {
		t.Fatalf("listening on %v", addr)
	}
	if !strings.HasPrefix(c.RedirectURI(), "http://127.0.0.1:") || !strings.HasSuffix(c.RedirectURI(), testPath) {
		t.Fatalf("redirect %s", c.RedirectURI())
	}
}

func TestCallbackWrongStateKeepsWaiting(t *testing.T) {
	c, done := startCallback(t)
	status, _ := get(t, c.RedirectURI()+"?state=other&code=abc")
	if status != http.StatusBadRequest {
		t.Fatalf("status %d", status)
	}
	select {
	case r := <-done:
		t.Fatalf("Wait returned early: %v", r.err)
	default:
	}
	marker := "<script>alert(1)</script>"
	status, body := get(t, c.RedirectURI()+"?state="+testState+"&code=thecode&client_id="+url.QueryEscape(marker))
	if status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	if strings.Contains(body, "thecode") || strings.Contains(body, marker) || strings.Contains(body, "alert") {
		t.Fatalf("page reflects the query: %s", body)
	}
	r := await(t, done)
	if r.err != nil || r.values.Get("code") != "thecode" || r.values.Get("client_id") != marker {
		t.Fatalf("result %v %v", r.values, r.err)
	}
}

func TestCallbackErrorEndsAtOnce(t *testing.T) {
	c, done := startCallback(t)
	_, body := get(t, c.RedirectURI()+"?error=access_denied&error_description="+url.QueryEscape("no\x1b[31m way"))
	if strings.Contains(body, "access_denied") || strings.Contains(body, "way") {
		t.Fatalf("page reflects the query: %s", body)
	}
	r := await(t, done)
	var ae *AuthError
	if !errors.As(r.err, &ae) || ae.Code != "access_denied" || strings.Contains(ae.Description, "\x1b") {
		t.Fatalf("err %#v", r.err)
	}
}

func TestCallbackRejectsOtherPathsAndMethods(t *testing.T) {
	c, done := startCallback(t)
	base := strings.TrimSuffix(c.RedirectURI(), testPath)
	if status, _ := get(t, base+"/other?state="+testState+"&code=x"); status != http.StatusNotFound {
		t.Fatalf("other path status %d", status)
	}
	resp, err := http.Post(c.RedirectURI()+"?state="+testState+"&code=x", "text/plain", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST status %d", resp.StatusCode)
	}
	select {
	case r := <-done:
		t.Fatalf("Wait returned: %v", r.err)
	default:
	}
}

func TestCallbackTimeout(t *testing.T) {
	c, err := Listen(testPath, testState)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Wait(context.Background(), 10*time.Millisecond); !errors.Is(err, ErrCallbackTimeout) {
		t.Fatalf("err %v", err)
	}
	if _, err := http.Get(c.RedirectURI()); err == nil {
		t.Fatal("server still accepts connections after Wait")
	}
}

func TestCallbackCancellation(t *testing.T) {
	c, err := Listen(testPath, testState)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Wait(ctx, waitLong); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
}
