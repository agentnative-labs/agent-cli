package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/subscription"
)

const (
	leakUser  = "DISTINCTUSER"
	leakQuery = "DISTINCTQUERYSECRET"
	// bodyOverLimit exceeds modelsMaxBytes.
	bodyOverLimit = modelsMaxBytes + 1024
)

func TestModelsTransportErrorOmitsURLCredentials(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	cfg := fmt.Sprintf("default_model: dead/x\nproviders:\n  dead:\n    base_url: http://%s:%s@%s/v1?key=%s\n", leakUser, leakUser, addr, leakQuery)
	var out, errOut bytes.Buffer
	doctorEnv(t, cfg)
	code := modelsWith(nil, &out, &errOut, signin{http: http.DefaultClient, now: time.Now, describe: subscription.Lookup}, nil)
	got := out.String() + errOut.String()
	if code != exitError || !strings.Contains(got, "error: models request failed") {
		t.Fatalf("exit %d: %s", code, got)
	}
	if strings.Contains(got, leakUser) || strings.Contains(got, leakQuery) {
		t.Fatalf("URL credentials leaked: %s", got)
	}
}

func TestModelsRefusesCrossHostRedirect(t *testing.T) {
	var reached atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))
	t.Cleanup(target.Close)
	moved := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/models?token=REDIRQUERY", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(moved.Close)
	fine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"id":"listed-model"}]}`)
	}))
	t.Cleanup(fine.Close)
	cfg := fmt.Sprintf("default_model: fine/x\nproviders:\n  moved:\n    base_url: %s\n    headers:\n      X-Api-Key: DISTINCT-HEADER-VALUE\n  fine:\n    base_url: %s\n", moved.URL, fine.URL)
	var out, errOut bytes.Buffer
	doctorEnv(t, cfg)
	code := modelsWith(nil, &out, &errOut, signin{http: http.DefaultClient, now: time.Now, describe: subscription.Lookup}, nil)
	got := out.String() + errOut.String()
	host := strings.TrimPrefix(target.URL, "http://")
	if code != exitOK || !strings.Contains(got, "moved (openai)\n  error: models request failed: redirect to another host refused: "+host) {
		t.Fatalf("exit %d: %s", code, got)
	}
	if !strings.Contains(got, "listed-model") {
		t.Fatalf("the other provider is not listed: %s", got)
	}
	if reached.Load() != 0 || strings.Contains(got, "REDIRQUERY") || strings.Contains(got, "DISTINCT-HEADER-VALUE") {
		t.Fatalf("redirect followed or leaked (%d requests): %s", reached.Load(), got)
	}
}

func TestModelsStatusIsCheckedBeforeBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, strings.Repeat("x", bodyOverLimit))
	}))
	t.Cleanup(srv.Close)
	cfg := fmt.Sprintf("default_model: big/x\nproviders:\n  big:\n    base_url: %s\n", srv.URL)
	var out, errOut bytes.Buffer
	doctorEnv(t, cfg)
	modelsWith(nil, &out, &errOut, signin{http: srv.Client(), now: time.Now, describe: subscription.Lookup}, nil)
	if !strings.Contains(out.String(), "error: models request answered HTTP 502\n") {
		t.Fatalf("got %q", out.String())
	}
}

func TestModelsAliasChecksIgnoreProfiles(t *testing.T) {
	m := newModelsServer(t)
	profiles := "profiles:\n  p:\n    sonnet: beta/zeta\n"
	s := m.plainSignin(t)
	_, plain, _ := runModels(t, m.config(""), s, "alpha")
	_, profiled, _ := runModels(t, m.config(profiles), s, "alpha")
	if plain != profiled {
		t.Fatalf("a profile changed the output:\n%s\nvs\n%s", plain, profiled)
	}

	doctorEnv(t, m.config(profiles))
	path, err := config.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	live := []liveModel{{id: "vendor/sonnet"}}
	want, _ := staleEntries(cfg, "alpha", live)
	cfg.Active = "p"
	got, _ := staleEntries(cfg, "alpha", live)
	if !slices.Equal(want, got) {
		t.Fatalf("active profile changed the checks: %v vs %v", want, got)
	}
}

func TestModelsStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var visited []string
	eachProvider(ctx, []string{"a", "b", "c"}, func(_ int, name string) {
		visited = append(visited, name)
		cancel()
	})
	if !slices.Equal(visited, []string{"a"}) {
		t.Fatalf("visited %v", visited)
	}
	visited = nil
	eachProvider(ctx, []string{"a"}, func(_ int, name string) { visited = append(visited, name) })
	if len(visited) != 0 {
		t.Fatalf("already cancelled, visited %v", visited)
	}
}
