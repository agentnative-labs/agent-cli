package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/modelcache"
)

var fixedFetch = time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)

func cacheDir() string { return filepath.Join(os.Getenv("XDG_STATE_HOME"), "agent-cli", "models") }

func cacheFile(t *testing.T, name string) modelcache.Entry {
	t.Helper()
	cfg, err := config.Load(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "agent-cli", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	e, ok := modelcache.NewStore(filepath.Dir(cacheDir())).Load(cfg, name)
	if !ok {
		t.Fatalf("no valid cache entry for %s in %s", name, cacheDir())
	}
	return e
}

func TestModelsStoresTheFullListWhateverTheFilter(t *testing.T) {
	m := newModelsServer(t)
	code, out, errOut := runModels(t, m.config(""), m.plainSignin(t), "alpha", "mini")
	if code != exitOK || errOut != "" || !strings.Contains(out, "1 of 3 models shown") {
		t.Fatalf("exit %d: %s%s", code, out, errOut)
	}
	e := cacheFile(t, "alpha")
	if len(e.Models) != 3 || e.Models[2].ID != "vendor/sonnet" || e.Models[2].ContextWindow != 200000 || e.Models[2].Name != "Vendor: Sonnet 4" {
		t.Fatalf("models %+v", e.Models)
	}
	data, err := os.ReadFile(filepath.Join(cacheDir(), "alpha.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{fakeAPIKey, "org1", modelsKeyVar} {
		if strings.Contains(string(data), secret) {
			t.Fatalf("%q in the cache file: %s", secret, data)
		}
	}
	if _, err := os.Stat(filepath.Join(cacheDir(), "cc.json")); err == nil {
		t.Fatal("claude-code was cached")
	}
}

func TestModelsFailedFetchKeepsTheOldFile(t *testing.T) {
	m := newModelsServer(t)
	cfg := m.config("")
	doctorEnv(t, cfg)
	t.Setenv(modelsKeyVar, fakeAPIKey)
	t.Setenv(modelsOrgVar, "org1")
	gamma := config.Provider{BaseURL: m.srv.URL + "/e401"}
	store := modelcache.NewStore(filepath.Dir(cacheDir()))
	if err := store.Save("gamma", gamma, []modelcache.Model{{ID: "old"}}, fixedFetch); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(cacheDir(), "gamma.json"))
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := modelsWith([]string{"gamma"}, &out, &errOut, m.plainSignin(t), nil); code != exitError {
		t.Fatalf("exit %d", code)
	}
	after, err := os.ReadFile(filepath.Join(cacheDir(), "gamma.json"))
	if err != nil || !bytes.Equal(before, after) || errOut.Len() != 0 {
		t.Fatalf("file changed or stderr %q: %v", errOut.String(), err)
	}
}

func TestEmptyListingKeepsTheOldFile(t *testing.T) {
	doctorEnv(t, newModelsServer(t).config(""))
	state := filepath.Dir(cacheDir())
	p := config.Provider{BaseURL: "http://127.0.0.1:1/v1"}
	if err := modelcache.NewStore(state).Save("alpha", p, []modelcache.Model{{ID: "old"}}, fixedFetch); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Providers: map[string]config.Provider{"alpha": p}}
	var errOut bytes.Buffer
	storeListing(&errOut, cfg, state, nil, listing{name: "alpha"}, signin{now: func() time.Time { return fixedFetch.Add(time.Hour) }})
	storeSigninModels(target{name: "alpha", provider: p, stateDir: state}, nil, signin{now: func() time.Time { return fixedFetch.Add(time.Hour) }})
	data, err := os.ReadFile(filepath.Join(cacheDir(), "alpha.json"))
	if err != nil || !strings.Contains(string(data), `"id":"old"`) || errOut.Len() != 0 {
		t.Fatalf("file %s, stderr %q: %v", data, errOut.String(), err)
	}
}

func TestModelsCacheWriteFailureIsOneWarning(t *testing.T) {
	m := newModelsServer(t)
	doctorEnv(t, m.config(""))
	t.Setenv(modelsKeyVar, fakeAPIKey)
	t.Setenv(modelsOrgVar, "org1")
	if err := os.MkdirAll(filepath.Dir(cacheDir()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cacheDir(), []byte("in the way"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := modelsWith([]string{"alpha"}, &out, &errOut, m.plainSignin(t), nil); code != exitOK {
		t.Fatalf("exit %d", code)
	}
	if got := errOut.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, "warning: could not cache the alpha model list") {
		t.Fatalf("stderr %q", got)
	}
	if !strings.Contains(out.String(), "3 of 3 models shown") {
		t.Fatalf("listing changed: %s", out.String())
	}
}

func TestLoginStoresTheModelList(t *testing.T) {
	state := signinEnv(t, oneChatGPT)
	f := newFakeAuthServer(t)
	var out, errOut bytes.Buffer
	if code := loginWith([]string{"plan"}, &out, &errOut, f.signin(state, nil)); code != exitOK {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	data, err := os.ReadFile(filepath.Join(state, "models", "plan.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"id":"gpt-5.5"`, `"name":"GPT-5.5"`, `"type":"chatgpt"`, `"base_url":""`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("cache file lacks %s: %s", want, data)
		}
	}
	assertNoSecrets(t, string(data))
}
