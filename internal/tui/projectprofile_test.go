package tui

import (
	"fmt"
	"slices"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/config"
)

func TestProfileProjectCommandStores(t *testing.T) {
	h, l := profileHarness(t)
	root := agent.ProjectRoot(l.Cwd)
	h.submit(commandProfileProject + " b")
	h.wantPrinted(fmt.Sprintf(profileProjectSwitched, "b", root))
	cfg, err := l.Config()
	if err != nil || cfg.Active != "b" || cfg.ActiveSource != config.SourceProject || h.m.reducer.meter.Profile != "b" || storedProfile(l) != "" {
		t.Fatalf("cfg %+v err %v meter %q state %q", cfg, err, h.m.reducer.meter.Profile, storedProfile(l))
	}
	h.submit(commandProfileProject)
	h.wantPrinted(profileProjectUsage)

	h.submit(commandProfile + " a")
	h.wantPrinted(fmt.Sprintf(profileProjectWins, "b", "a"))
	if storedProfile(l) != "a\n" || h.m.reducer.meter.Profile != "b" {
		t.Fatalf("global switch: state %q meter %q", storedProfile(l), h.m.reducer.meter.Profile)
	}
}

func TestProfileProjectCommandPinned(t *testing.T) {
	h, l := profileHarness(t)
	t.Setenv(config.EnvProfile, "a")
	h.submit(commandProfileProject + " b")
	h.wantPrinted(fmt.Sprintf(profilePinned, "a", config.SourceEnv))
	t.Setenv(config.EnvProfile, "")
	if cfg, err := l.Config(); err != nil || cfg.ActiveSource != config.SourceConfig || h.m.reducer.meter.Profile != "" {
		t.Fatalf("a pinned process stored a project profile: %+v %v", cfg, err)
	}
}

func TestCompletionMenuProjectProfileNames(t *testing.T) {
	h, _ := profileHarness(t)
	h.typeText(commandProfileProject + " ")
	if got := menuLabels(h); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("profile labels %q", got)
	}
	h.typeText("a")
	if got := menuLabels(h); !slices.Equal(got, []string{"a"}) || h.m.menu.items[0].text != commandProfileProject+" a" {
		t.Fatalf("filtered %q", got)
	}
}
