package llm_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

const (
	secretUser   = "DISTINCTUSER"
	secretQuery  = "DISTINCTQUERYSECRET"
	secretHeader = "DISTINCT-HEADER-VALUE"
)

func closedAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func leakyEndpoint(addr string) llm.Endpoint {
	return llm.Endpoint{BaseURL: fmt.Sprintf("http://%s:%s@%s/v1?key=%s", secretUser, secretUser, addr, secretQuery)}
}

func quickClient() *llm.Client {
	c := llm.NewClient()
	llm.SetBaseBackoff(c, time.Millisecond)
	return c
}

func TestTransportErrorOmitsRequestURL(t *testing.T) {
	req := llm.Request{Endpoint: leakyEndpoint(closedAddr(t)), Model: "m", Messages: []llm.Message{{Role: llm.RoleUser, Content: "hi"}}}
	_, err := quickClient().Stream(context.Background(), req, func(llm.Delta) {})
	if err == nil || !strings.Contains(err.Error(), "provider request failed") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), secretUser) || strings.Contains(err.Error(), secretQuery) {
		t.Fatalf("request URL leaked: %v", err)
	}
}

func TestCancellationStillMapsWithURLStripped(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := llm.Request{Endpoint: leakyEndpoint(closedAddr(t)), Model: "m"}
	_, err := quickClient().Stream(ctx, req, func(llm.Delta) {})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want cancellation", err)
	}
}

type redirectCase struct {
	name     string
	protocol string
	path     string
	reply    llmtest.Handler
}

var redirectCases = []redirectCase{
	{"chat completions", llm.ProtocolChatCompletions, "/chat/completions", llmtest.TextReply("ok")},
	{"responses", llm.ProtocolResponses, "/responses", llmtest.RespTextReply("ok")},
}

func redirectRequest(base string, c redirectCase) llm.Request {
	return llm.Request{
		Endpoint:    llm.Endpoint{BaseURL: base, Protocol: c.protocol, Headers: map[string]string{"X-Api-Key": secretHeader}},
		Model:       "m",
		Messages:    []llm.Message{{Role: llm.RoleUser, Content: "hi"}},
		IdleTimeout: 5 * time.Second,
	}
}

func TestCrossHostRedirectRefused(t *testing.T) {
	for _, c := range redirectCases {
		t.Run(c.name, func(t *testing.T) {
			var target atomic.Int32
			b := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { target.Add(1) }))
			t.Cleanup(b.Close)
			var origin atomic.Int32
			a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				origin.Add(1)
				http.Redirect(w, r, b.URL+r.URL.Path+"?token=QUERYSECRET", http.StatusTemporaryRedirect)
			}))
			t.Cleanup(a.Close)

			_, err := quickClient().Stream(context.Background(), redirectRequest(a.URL, c), func(llm.Delta) {})
			if !errors.Is(err, llm.ErrCrossHostRedirect) {
				t.Fatalf("err = %v, want ErrCrossHostRedirect", err)
			}
			host := strings.TrimPrefix(b.URL, "http://")
			msg := err.Error()
			if !strings.Contains(msg, host) || strings.Contains(msg, secretHeader) || strings.Contains(msg, "QUERYSECRET") || strings.Contains(msg, c.path) {
				t.Fatalf("error text = %q", msg)
			}
			if target.Load() != 0 || origin.Load() != 1 {
				t.Fatalf("target got %d requests, origin %d (want 0 and 1)", target.Load(), origin.Load())
			}
		})
	}
}

func TestSameHostRedirectFollowed(t *testing.T) {
	for _, c := range redirectCases {
		t.Run(c.name, func(t *testing.T) {
			srv := llmtest.New(t, c.reply)
			redirecting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasPrefix(r.URL.Path, "/real") {
					http.Redirect(w, r, "/real"+r.URL.Path, http.StatusTemporaryRedirect)
					return
				}
				r.URL.Path = strings.TrimPrefix(r.URL.Path, "/real")
				srv.Config.Handler.ServeHTTP(w, r)
			}))
			t.Cleanup(redirecting.Close)

			resp, err := quickClient().Stream(context.Background(), redirectRequest(redirecting.URL, c), func(llm.Delta) {})
			if err != nil || resp.Message.Content != "ok" {
				t.Fatalf("resp = %+v, err = %v", resp.Message, err)
			}
		})
	}
}

func TestMalformedBaseURLOmitsSecretsAndIsNotRetried(t *testing.T) {
	for _, c := range redirectCases {
		t.Run(c.name, func(t *testing.T) {
			req := redirectRequest("https://user:SECRET@host:bad/v1?key=SECRET2", c)
			_, err := quickClient().Stream(context.Background(), req, func(llm.Delta) {})
			if !errors.Is(err, llm.ErrInvalidBaseURL) || strings.Contains(err.Error(), "SECRET") {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func redirectReq(t *testing.T, raw string) *http.Request {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Request{URL: u}
}

func TestRefuseCrossHostRedirectComparesWithFirstRequest(t *testing.T) {
	a, b := "https://a.example.com/x", "https://b.example.com/x"
	for name, tc := range map[string]struct {
		via    []string
		target string
	}{
		"previous hop is the first host": {[]string{a, a}, b},
		"target equals previous hop":     {[]string{a, b}, b},
	} {
		t.Run(name, func(t *testing.T) {
			var via []*http.Request
			for _, raw := range tc.via {
				via = append(via, redirectReq(t, raw))
			}
			err := llm.RefuseCrossHostRedirect(redirectReq(t, tc.target), via)
			if !errors.Is(err, llm.ErrCrossHostRedirect) {
				t.Fatalf("err = %v, want ErrCrossHostRedirect", err)
			}
		})
	}
}

func TestRefuseCrossHostRedirectLimit(t *testing.T) {
	const limit = 10
	for n, wantErr := range map[int]bool{limit - 1: false, limit: true} {
		via := make([]*http.Request, n)
		for i := range via {
			via[i] = redirectReq(t, "https://a.example.com/x")
		}
		err := llm.RefuseCrossHostRedirect(redirectReq(t, "https://a.example.com/y"), via)
		if (err != nil) != wantErr {
			t.Errorf("%d hops: err = %v, want error %v", n, err, wantErr)
		}
	}
}

func TestRefuseCrossHostRedirectComparison(t *testing.T) {
	mk := func(raw string) *http.Request {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return &http.Request{URL: u}
	}
	via := []*http.Request{mk("https://API.example.com:8443/a")}
	for raw, wantErr := range map[string]bool{
		"https://api.example.com:8443/b": false,
		"https://api.example.com/b":      true,
		"http://api.example.com:8443/b":  true,
		"https://other.example.com:8443": true,
	} {
		err := llm.RefuseCrossHostRedirect(mk(raw), via)
		if (err != nil) != wantErr {
			t.Errorf("%s: err = %v, want error %v", raw, err, wantErr)
		}
	}
}
