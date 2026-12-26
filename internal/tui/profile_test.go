package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

// profileHarness runs the embedded default through a loader over a config with profiles a and b.
func profileHarness(t *testing.T, script ...llmtest.Handler) (*harness, *agent.Loader) {
	t.Helper()
	t.Setenv(config.EnvProfile, "")
	h := newHarness(t, script...)
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	cfg := fmt.Sprintf("default_model: primary\nprofile: a\nproviders:\n  fake:\n    base_url: %s\nprofiles:\n  a:\n    primary: fake/model-a\n  b:\n    primary: fake/model-b\n", h.srv.URL)
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	l := &agent.Loader{ConfigPath: path, StateDir: t.TempDir(), Cwd: dir, NewTools: func(*config.Config) *tool.Registry {
		return tool.NewRegistry(tool.Read{Cwd: dir}, tool.Write{Cwd: dir}, tool.Edit{Cwd: dir}, tool.Bash{Cwd: dir}, &tool.Outline{Cwd: dir})
	}}
	h.m.params.Loader, h.m.params.Definition = l, agent.Definition{Name: agent.DefaultName}
	return h, l
}

func storedProfile(l *agent.Loader) string {
	data, _ := os.ReadFile(filepath.Join(l.StateDir, "profile"))
	return string(data)
}

func TestProfileCommandShowsAndSwitches(t *testing.T) {
	h, l := profileHarness(t, llmtest.TextReply("from b"))
	h.submit(commandProfile)
	h.wantPrinted("profile: a (config default)", "* a", "    primary: fake/model-a", "  b", "    primary: fake/model-b")
	if last := h.printed[len(h.printed)-1]; last != dim.Render("    primary: fake/model-b") {
		t.Fatalf("summary not faint: %q", last)
	}
	h.submit(commandProfile + " b")
	h.wantPrinted(fmt.Sprintf(profileSwitched, "b"))
	if storedProfile(l) != "b\n" || h.m.reducer.meter.Profile != "b" || h.m.running || len(h.srv.Requests()) != 0 {
		t.Fatalf("state %q meter %q running %v", storedProfile(l), h.m.reducer.meter.Profile, h.m.running)
	}
	h.submit("hello")
	h.until("the turn", h.idle)
	if reqs := h.srv.Requests(); len(reqs) != 1 || reqs[0].Model != "model-b" {
		t.Fatalf("requests %+v", reqs)
	}
	if got := viewLines(h)[3]; got != "  default · primary · b" {
		t.Fatalf("info line %q", got)
	}

	h.submit(commandProfile + " zzz")
	h.wantPrinted(warningPrefix + `profile "zzz" (requested) does not exist; available: a, b`)
	if storedProfile(l) != "b\n" {
		t.Fatalf("an unknown name changed the state: %q", storedProfile(l))
	}
}

func TestProfileCommandPinned(t *testing.T) {
	h, l := profileHarness(t)
	t.Setenv(config.EnvProfile, "a")
	h.submit(commandProfile + " b")
	h.wantPrinted(fmt.Sprintf(profilePinned, "a", config.SourceEnv))
	if storedProfile(l) != "" || h.m.reducer.meter.Profile != "" {
		t.Fatalf("a pinned process changed the profile: %q", storedProfile(l))
	}
	h.submit(commandProfile)
	h.wantPrinted("profile: a (environment)")
}

func TestProfileCommandIgnoredWhileRunning(t *testing.T) {
	h, l := profileHarness(t)
	h.m.running, h.m.cancel = true, func() {}
	printed := len(h.printed)
	h.submit(commandProfile + " b")
	if storedProfile(l) != "" || len(h.printed) != printed || h.m.reducer.meter.Profile != "" {
		t.Fatalf("a running turn accepted /profile: state %q printed %q meter %q", storedProfile(l), h.printed[printed:], h.m.reducer.meter.Profile)
	}
}

func TestProfileNameIsSanitised(t *testing.T) {
	h := newHarnessWith(t, Options{Meter: Meter{Profile: "cl\x1b[31maude"}}, nil)
	if got := h.m.reducer.meter.Profile; got != "cl[31maude" {
		t.Fatalf("restored meter profile %q", got)
	}
	h.m.reducer.Apply(agent.Event{Kind: agent.EventRunStarted, RunID: "p", Agent: testAgent, Profile: "a\x1bb\x07"}, nil)
	if got := h.m.reducer.meter.Profile; got != "ab" {
		t.Fatalf("event profile %q", got)
	}
}

func TestHelpListsProfile(t *testing.T) {
	h := newHarness(t)
	h.submit(commandHelp)
	if !strings.Contains(strings.Join(h.printed, "\n"), commandProfile+helpProfileArg) {
		t.Fatalf("help lacks %s: %q", commandProfile, h.printed)
	}
}

func TestInfoLineProfile(t *testing.T) {
	h := newHarnessWith(t, Options{Meter: Meter{Model: "primary", Profile: "claude"}}, nil)
	h.send(tea.WindowSizeMsg{Width: 70, Height: 20})
	if got := viewLines(h)[3]; got != "  tester · primary · claude" {
		t.Fatalf("info line %q", got)
	}
	h.send(tea.WindowSizeMsg{Width: 16, Height: 20})
	if w := lipgloss.Width(h.m.infoLine()); w > 16 {
		t.Fatalf("info line %d cells wide at width 16: %q", w, viewLines(h)[3])
	}
}
