package config

import (
	"strings"
	"testing"
)

const aliased = `default_model: worker
profile: work
providers:
  claude:
    type: claude-code
  gw:
    base_url: https://gw.example/v1
models:
  gw-opus: gw/claude-opus
  sonnet: claude/sonnet
profiles:
  work:
    worker: sonnet
    strong: gw-opus
`

func TestProfileValueNamesModelsAlias(t *testing.T) {
	cfg, err := Load(machine(t, aliased, ""))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Profiles["work"]["strong"]; got != "gw/claude-opus" {
		t.Fatalf("not expanded: %q", got)
	}
	if err := cfg.SelectProfile("", "", ""); err != nil {
		t.Fatal(err)
	}
	if m, err := cfg.ResolveModel("strong"); err != nil || m.Ref() != "gw/claude-opus" {
		t.Fatalf("strong: %q %v", m.Ref(), err)
	}
}

func TestProfileValueNamesOverlayAlias(t *testing.T) {
	cfg, err := Load(machine(t, aliased+"    cheap: local-only\n", "models:\n  local-only: gw/small\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Profiles["work"]["cheap"]; got != "gw/small" {
		t.Fatalf("not expanded: %q", got)
	}
}

// A name that is both a models key and a profile role resolves through models.
func TestProfileValuePrefersModelsOverRole(t *testing.T) {
	cfg := parse(t, strings.Replace(aliased, "  gw-opus: gw/claude-opus\n", "  gw-opus: gw/claude-opus\n  strong: gw/by-models\n", 1)+"    cheap: strong\n")
	if got := cfg.Profiles["work"]["cheap"]; got != "gw/by-models" {
		t.Fatalf("got %q", got)
	}
}

func TestProfileValueExpandsOneStep(t *testing.T) {
	src := strings.Replace(aliased, "gw-opus: gw/claude-opus", "gw-opus: sonnet", 1)
	if _, err := Parse([]byte(src)); err == nil || !strings.Contains(err.Error(), `models.gw-opus: "sonnet" is not in provider/model-id form (used by profiles.work.strong)`) {
		t.Fatalf("chain: %v", err)
	}
}

func TestContextWindowAliasTieBreak(t *testing.T) {
	// Repeated because an unsorted walk over the map would pass a single lookup by chance.
	const lookups = 50
	src := strings.Replace(aliased, "models:\n", "models:\n  zulu: gw/shared\n  alpha: gw/shared\n", 1)
	cfg := parse(t, src+`context:
  zulu: 2000
  alpha: 1000
`)
	for range lookups {
		if got := cfg.ContextWindow("gw/shared"); got != 1000 {
			t.Fatalf("got %d, want the window of the first alias by name", got)
		}
	}
}

func TestContextWindowByModelsAlias(t *testing.T) {
	cfg := parse(t, aliased+`context:
  sonnet: 1000000
`)
	if err := cfg.SelectProfile("", "", ""); err != nil {
		t.Fatal(err)
	}
	for ref, want := range map[string]int{
		"worker":        1000000,
		"claude/sonnet": 1000000,
		"sonnet":        1000000,
		"strong":        0,
		"nowhere":       0,
	} {
		if got := cfg.ContextWindow(ref); got != want {
			t.Errorf("%s: %d, want %d", ref, got, want)
		}
	}
	cfg.Context["claude/sonnet"] = 200000
	for _, ref := range []string{"worker", "claude/sonnet"} {
		if got := cfg.ContextWindow(ref); got != 200000 {
			t.Errorf("explicit reference for %s: %d", ref, got)
		}
	}
}
