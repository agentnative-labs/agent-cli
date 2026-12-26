package llm_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

// Distinctive fake tokens: none of them may appear in a returned error.
const (
	fakeToken     = "tok-FAKE-a1"
	fakeRefreshed = "tok-FAKE-b2"
)

type fakeAuth struct {
	mu        sync.Mutex
	tokens    []string
	tokenErr  error
	forceErr  error
	tokenN    int
	rejected  []string
	refreshed string
}

func (f *fakeAuth) Token(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokenN++
	if f.tokenErr != nil {
		return "", f.tokenErr
	}
	t := f.tokens[0]
	if len(f.tokens) > 1 {
		f.tokens = f.tokens[1:]
	}
	return t, nil
}

func (f *fakeAuth) ForceRefresh(_ context.Context, rejected string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rejected = append(f.rejected, rejected)
	if f.forceErr != nil {
		return "", f.forceErr
	}
	return f.refreshed, nil
}

func assertNoToken(t *testing.T, err error) {
	t.Helper()
	if err != nil && (strings.Contains(err.Error(), fakeToken) || strings.Contains(err.Error(), fakeRefreshed)) {
		t.Fatalf("token in error: %v", err)
	}
}

func bearers(srv *llmtest.Server) []string {
	var out []string
	for _, r := range srv.Requests() {
		out = append(out, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}
	return out
}

func TestResponsesAuthTokenPerAttempt(t *testing.T) {
	auth := &fakeAuth{tokens: []string{fakeToken, fakeRefreshed}}
	res := respStream(t, auth, llmtest.Status(http.StatusInternalServerError, nil, "boom"), llmtest.RespTextReply("ok"))
	if res.err != nil {
		t.Fatal(res.err)
	}
	if got := bearers(res.srv); len(got) != 2 || got[0] != fakeToken || got[1] != fakeRefreshed || auth.tokenN != 2 {
		t.Fatalf("bearers %v, Token calls %d", got, auth.tokenN)
	}
	if p := res.srv.Requests()[1].Path; p != "/responses" {
		t.Fatalf("path %q", p)
	}
}

func TestResponsesAuthTokenErrorNotRetried(t *testing.T) {
	want := errors.New("not signed in")
	auth := &fakeAuth{tokenErr: want}
	res := respStream(t, auth)
	if !errors.Is(res.err, want) || len(res.srv.Requests()) != 0 || auth.tokenN != 1 {
		t.Fatalf("err = %v, requests %d, Token calls %d", res.err, len(res.srv.Requests()), auth.tokenN)
	}
}

// The attempt after a refresh is outside the retry budget: three more attempts follow it.
func TestResponsesAuthRefreshOn401(t *testing.T) {
	auth := &fakeAuth{tokens: []string{fakeToken}, refreshed: fakeRefreshed}
	unauthorized := llmtest.Status(http.StatusUnauthorized, nil, `{"error":{"code":"invalid_token","message":"expired"}}`)
	fail := llmtest.Status(http.StatusBadGateway, nil, "bad gateway")
	res := respStream(t, auth, unauthorized, fail, fail, llmtest.RespTextReply("ok"))
	if res.err != nil {
		t.Fatal(res.err)
	}
	got := bearers(res.srv)
	if len(got) != 4 || got[0] != fakeToken || got[1] != fakeRefreshed || len(auth.rejected) != 1 || auth.rejected[0] != fakeToken {
		t.Fatalf("bearers %v, rejected %v", got, auth.rejected)
	}
}

func TestResponsesAuthSecond401(t *testing.T) {
	auth := &fakeAuth{tokens: []string{fakeToken}, refreshed: fakeRefreshed}
	unauthorized := llmtest.Status(http.StatusUnauthorized, nil, `{"error":{"message":"bad token `+fakeToken+`"}}`)
	res := respStream(t, auth, unauthorized, unauthorized, llmtest.RespTextReply("unused"))
	if !errors.Is(res.err, llm.ErrSignInRefused) || !strings.Contains(res.err.Error(), "refused (HTTP 401)") {
		t.Fatalf("err = %v", res.err)
	}
	if n := len(res.srv.Requests()); n != 2 || len(auth.rejected) != 1 {
		t.Fatalf("requests %d, refreshes %d", n, len(auth.rejected))
	}
	assertNoToken(t, res.err)
}

func TestResponsesAuthRefreshError(t *testing.T) {
	want := errors.New("sign in again")
	auth := &fakeAuth{tokens: []string{fakeToken}, forceErr: want}
	res := respStream(t, auth, llmtest.Status(http.StatusUnauthorized, nil, ""))
	if !errors.Is(res.err, want) || len(res.srv.Requests()) != 1 {
		t.Fatalf("err = %v, requests %d", res.err, len(res.srv.Requests()))
	}
	assertNoToken(t, res.err)
}

func TestResponses429(t *testing.T) {
	limit := `{"error":{"code":"usage_limit_reached","message":"The usage limit\u001b[0m has been reached"}}`
	t.Run("without Retry-After", func(t *testing.T) {
		res := respStream(t, &fakeAuth{tokens: []string{fakeToken}}, llmtest.Status(http.StatusTooManyRequests, nil, limit), llmtest.RespTextReply("unused"))
		want := "provider returned HTTP 429: usage_limit_reached: The usage limit [0m has been reached"
		if res.err == nil || res.err.Error() != want || len(res.srv.Requests()) != 1 {
			t.Fatalf("err = %v, requests %d", res.err, len(res.srv.Requests()))
		}
		assertNoToken(t, res.err)
	})
	t.Run("with Retry-After", func(t *testing.T) {
		res := respStream(t, nil, llmtest.Status(http.StatusTooManyRequests, map[string]string{"Retry-After": "1"}, limit), llmtest.RespTextReply("ok"))
		if res.err != nil || len(res.srv.Requests()) != 2 {
			t.Fatalf("err = %v, requests %d", res.err, len(res.srv.Requests()))
		}
	})
	t.Run("plain body", func(t *testing.T) {
		res := respStream(t, nil, llmtest.Status(http.StatusBadRequest, nil, "not json"))
		if res.err == nil || res.err.Error() != "provider returned HTTP 400: not json" {
			t.Fatalf("err = %v", res.err)
		}
	})
}
