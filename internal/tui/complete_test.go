package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

var (
	keyTabMsg  = tea.KeyPressMsg{Code: tea.KeyTab}
	keyBackMsg = tea.KeyPressMsg{Code: tea.KeyBackspace}
)

// menuLabels is the labels of the open menu's candidates, nil when it is closed.
func menuLabels(h *harness) []string {
	if !h.m.menuOpen() {
		return nil
	}
	var out []string
	for _, c := range h.m.menu.items {
		out = append(out, c.label)
	}
	return out
}

// addAgents writes agents named agent00 and up into the project level of an agent harness.
func addAgents(t *testing.T, cwd string, n int) {
	t.Helper()
	dir := filepath.Join(cwd, ".agents", "agents")
	for i := range n {
		body := fmt.Sprintf("---\ndescription: number %d\ntools: read\n---\nprompt", i)
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("agent%02d.md", i)), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCompletionMenuListsCommandsInHelpOrder(t *testing.T) {
	h := newHarness(t)
	h.typeText("/")
	var want []string
	for _, c := range commandTable {
		want = append(want, c.name+c.arg)
	}
	if got := menuLabels(h); !slices.Equal(got, want) || h.m.menu.sel != 0 {
		t.Fatalf("labels %q, selection %d", got, h.m.menu.sel)
	}
	for i, c := range commandTable {
		if item := h.m.menu.items[i]; item.desc != c.desc || item.text != c.name || item.arg != (c.arg != "") {
			t.Fatalf("candidate %d %+v for %+v", i, item, c)
		}
	}
	h.typeText("he")
	if got := menuLabels(h); !slices.Equal(got, []string{commandHelp}) {
		t.Fatalf("narrowed labels %q", got)
	}
}

func TestCompletionMenuStaysClosed(t *testing.T) {
	for name, keys := range map[string][]tea.KeyPressMsg{
		"path":       nil,
		"plain":      nil,
		"multi-line": {keyCtrlJMsg, keyXMsg},
		"cursor":     {keyLeftMsg},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			text := map[string]string{"path": "/Users/x", "plain": "help"}[name]
			if text == "" {
				text = "/he"
			}
			h.typeText(text)
			for _, k := range keys {
				h.send(k)
			}
			if got := menuLabels(h); got != nil {
				t.Fatalf("menu open for %q: %q", h.m.input.Value(), got)
			}
		})
	}
}

func TestCompletionMenuClosesOnMultiLinePaste(t *testing.T) {
	h := newHarness(t)
	h.typeText("/he")
	h.paste("\nmore")
	if got := menuLabels(h); got != nil {
		t.Fatalf("menu open after a multi-line paste: %q", got)
	}
}

func TestCompletionMenuAgentNames(t *testing.T) {
	h, _ := agentHarness(t)
	h.typeText(commandAgent + " ")
	if got := menuLabels(h); !slices.Equal(got, []string{"default", "reviewer", "writer"}) {
		t.Fatalf("agent labels %q", got)
	}
	if desc := h.m.menu.items[1].desc; desc != "reviews[31m code" {
		t.Fatalf("description not sanitised: %q", desc)
	}
	if v := h.m.View().Content; strings.Contains(v, "\x1b[31m code") {
		t.Fatalf("view carries the escape: %q", v)
	}
	h.typeText("r")
	if got := menuLabels(h); !slices.Equal(got, []string{"reviewer"}) || h.m.menu.items[0].text != commandAgent+" reviewer" {
		t.Fatalf("filtered %q %+v", got, h.m.menu.items)
	}
	h.typeText("x")
	if got := menuLabels(h); got != nil {
		t.Fatalf("no agent matches, menu %q", got)
	}
}

func TestCompletionMenuProfileNames(t *testing.T) {
	h, _ := profileHarness(t)
	h.typeText(commandProfile + " ")
	if got := menuLabels(h); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("profile labels %q", got)
	}
	h.typeText("b")
	if got := menuLabels(h); !slices.Equal(got, []string{"b"}) || h.m.menu.items[0].text != commandProfile+" b" {
		t.Fatalf("filtered %q", got)
	}
}

func TestCompletionNamesAreSanitised(t *testing.T) {
	got := nameCompletions(commandAgent, []string{"re\x1bv\nx"}, []string{"one\x07\ntwo"})
	if got[0].label != "rev x" || got[0].text != commandAgent+" rev x" || got[0].desc != "one two" {
		t.Fatalf("candidate %+v", got[0])
	}
}

// The names are read once when the argument position is entered and filtered in memory until it is left.
func TestCompletionNamesLoadedOncePerArgument(t *testing.T) {
	h, l := agentHarness(t)
	h.typeText("/ag")
	if h.m.menu.namesFor != "" {
		t.Fatalf("typing the command word loaded names for %q", h.m.menu.namesFor)
	}
	h.typeText("ent ")
	if err := os.Remove(filepath.Join(l.Cwd, ".agents", "agents", "writer.md")); err != nil {
		t.Fatal(err)
	}
	h.typeText("w")
	if got := menuLabels(h); !slices.Equal(got, []string{"writer"}) {
		t.Fatalf("names reloaded within the argument: %q", got)
	}
	h.send(keyBackMsg)
	h.send(keyBackMsg)
	h.typeText(" ")
	if got := menuLabels(h); slices.Contains(got, "writer") {
		t.Fatalf("names not reloaded after leaving the argument: %q", got)
	}
}

func TestCompletionMenuScrollsAndWraps(t *testing.T) {
	h, l := agentHarness(t)
	addAgents(t, l.Cwd, 10)
	h.typeText(commandAgent + " ")
	items := h.m.menu.items
	if len(items) != 13 {
		t.Fatalf("%d candidates", len(items))
	}
	rows := func() []string { return h.m.menuLines() }
	if len(rows()) != menuMaxRows {
		t.Fatalf("%d rows shown", len(rows()))
	}
	h.send(keyUpMsg)
	got := plainAll(rows())
	if h.m.menu.sel != len(items)-1 || len(got) != menuMaxRows || got[menuMaxRows-1] != promptPrefix+"writer  writes" {
		t.Fatalf("up from the first: selection %d rows %q", h.m.menu.sel, got)
	}
	h.send(keyDownMsg)
	got = plainAll(rows())
	if h.m.menu.sel != 0 || !strings.HasPrefix(got[0], promptPrefix+"agent00") {
		t.Fatalf("down from the last: selection %d rows %q", h.m.menu.sel, got)
	}
	for range menuMaxRows {
		h.send(keyDownMsg)
	}
	got = plainAll(rows())
	if h.m.menu.sel != menuMaxRows || !strings.HasPrefix(got[menuMaxRows-1], promptPrefix) || strings.HasPrefix(got[0], promptPrefix) {
		t.Fatalf("scrolled down: selection %d rows %q", h.m.menu.sel, got)
	}
}

func TestCompletionMenuViewPlacement(t *testing.T) {
	const width = 30
	h := newHarness(t)
	h.send(tea.WindowSizeMsg{Width: width, Height: 20})
	h.typeText("/")
	lines := viewLines(h)
	n := min(len(commandTable), menuMaxRows)
	if !allRule(lines[0], width) || !allRule(lines[2], width) || lines[1] != promptPrefix+"/" || len(lines) != 4+n {
		t.Fatalf("view %q", lines)
	}
	if !strings.HasPrefix(lines[3], promptPrefix+commandHelp) || !strings.HasPrefix(lines[3+n], "  "+testAgent) {
		t.Fatalf("menu not between the input rule and the info line: %q", lines)
	}
	for _, row := range h.m.menuLines() {
		if w := lipgloss.Width(row); w > width {
			t.Fatalf("row %q is %d cells wide", plain(row), w)
		}
	}
}

func TestCompletionHelpSharesTable(t *testing.T) {
	help := strings.Join(plainAll(helpLines()), "\n")
	h := newHarness(t)
	h.typeText("/")
	for i, c := range commandTable {
		if !strings.Contains(help, c.name+c.arg) || !strings.Contains(help, c.desc) || h.m.menu.items[i].desc != c.desc {
			t.Fatalf("help or menu lacks %+v", c)
		}
	}
}
