package modelcache

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/config"
)

const baseURL = "https://gateway.example/v1"

var fetched = time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)

func newCfg(p config.Provider) *config.Config {
	return &config.Config{Providers: map[string]config.Provider{"prov": p}}
}

func saved(t *testing.T) (Store, string) {
	t.Helper()
	state := t.TempDir()
	s := NewStore(state)
	models := []Model{{ID: "b", Name: "Bee", ContextWindow: 8}, {ID: "a/x:free", Name: "a/x:free"}}
	if err := s.Save("prov", config.Provider{BaseURL: baseURL}, models, fetched); err != nil {
		t.Fatal(err)
	}
	return s, state
}

func TestRoundTrip(t *testing.T) {
	s, _ := saved(t)
	e, ok := s.Load(newCfg(config.Provider{BaseURL: baseURL}), "prov")
	if !ok || e.Provider != "prov" || e.Type != config.ProviderOpenAI || e.BaseURL != baseURL || !e.Fetched.Equal(fetched) {
		t.Fatalf("entry %+v ok %v", e, ok)
	}
	ids := []string{e.Models[0].ID, e.Models[1].ID}
	if !slices.Equal(ids, []string{"a/x:free", "b"}) || e.Models[1].Name != "Bee" || e.Models[1].ContextWindow != 8 {
		t.Fatalf("models %+v", e.Models)
	}
}

func TestSaveIsPrivateAndLeavesNoTemporaryFile(t *testing.T) {
	s, state := saved(t)
	dir := filepath.Join(state, "models")
	di, err := os.Stat(dir)
	if err != nil || di.Mode().Perm() != 0o700 {
		t.Fatalf("dir %v %v", di, err)
	}
	if err := s.Save("prov", config.Provider{BaseURL: baseURL}, []Model{{ID: "z"}}, fetched); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "prov.json" {
		t.Fatalf("files %v %v", entries, err)
	}
	fi, err := entries[0].Info()
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v %v", fi, err)
	}
}

func TestLoadIgnoresStaleOrBrokenEntries(t *testing.T) {
	s, _ := saved(t)
	ok := config.Provider{BaseURL: baseURL}
	cases := []struct {
		name string
		cfg  *config.Config
		prov string
	}{
		{"changed type", newCfg(config.Provider{Type: config.ProviderChatGPT, BaseURL: baseURL}), "prov"},
		{"changed base url", newCfg(config.Provider{BaseURL: "https://other.example/v1"}), "prov"},
		{"removed provider", &config.Config{Providers: map[string]config.Provider{}}, "prov"},
		{"other provider", newCfg(ok), "nope"},
	}
	for _, tc := range cases {
		if _, found := s.Load(tc.cfg, tc.prov); found {
			t.Errorf("%s: entry applied", tc.name)
		}
	}
	if err := os.WriteFile(s.path("prov"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, found := s.Load(newCfg(ok), "prov"); found {
		t.Error("corrupt file applied")
	}
}

func TestBaseURLIgnoresCredentialsAndQuery(t *testing.T) {
	state := t.TempDir()
	s := NewStore(state)
	p := config.Provider{BaseURL: "https://user:DISTINCT-PASSWORD@gateway.example/v1/?token=DISTINCT-TOKEN"}
	if err := s.Save("prov", p, []Model{{ID: "m"}}, fetched); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(s.path("prov"))
	if err != nil || strings.Contains(string(data), "DISTINCT") {
		t.Fatalf("credential in the file: %s %v", data, err)
	}
	if _, ok := s.Load(newCfg(p), "prov"); !ok {
		t.Fatal("entry not applied to its own provider")
	}
}

func TestInvalidNamesAreNotCached(t *testing.T) {
	state := t.TempDir()
	s := NewStore(state)
	for _, name := range []string{"", "a/b", "../x", "a b", "a\x00b", "é"} {
		if err := s.Save(name, config.Provider{}, []Model{{ID: "m"}}, fetched); err != nil {
			t.Errorf("%q: %v", name, err)
		}
		cfg := &config.Config{Providers: map[string]config.Provider{name: {}}}
		if _, ok := s.Load(cfg, name); ok {
			t.Errorf("%q applied", name)
		}
	}
	if _, err := os.Stat(s.Dir); !os.IsNotExist(err) {
		t.Fatalf("something was written: %v", err)
	}
	for _, name := range []string{"openrouter", "my.gw_2-b", "A1"} {
		if !ValidName(name) {
			t.Errorf("%q rejected", name)
		}
	}
}
