package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const tableReply = "|a|bb|\n|-|-|\n|1|2|\n"

var rawTableRows = []string{"|a|bb|", "|-|-|", "|1|2|"}

func setTables(t *testing.T, l *agent.Loader, baseURL string, tables bool) {
	t.Helper()
	src := fmt.Sprintf("default_model: fake/model-x\nproviders:\n  fake:\n    base_url: %s\ntui:\n  tables: %v\n", baseURL, tables)
	if err := os.WriteFile(l.ConfigPath, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
}

// tableHarness starts a chat whose config, read through a loader, has the given tables value.
func tableHarness(t *testing.T, tables bool, conv *agent.Conversation, script ...llmtest.Handler) (*harness, *agent.Loader) {
	t.Helper()
	t.Setenv(config.EnvProfile, "")
	dir := t.TempDir()
	l := &agent.Loader{ConfigPath: filepath.Join(t.TempDir(), "config.yaml"), StateDir: t.TempDir(), Home: t.TempDir(), Cwd: dir, NewTools: func(*config.Config) *tool.Registry {
		// The tools the built-in default agent lists.
		return tool.NewRegistry(tool.Read{Cwd: dir}, tool.Write{Cwd: dir}, tool.Edit{Cwd: dir}, tool.Bash{Cwd: dir}, &tool.Outline{Cwd: dir})
	}}
	h := newHarnessTweaked(t, Options{Header: []string{"header"}}, conv, func(p *agent.RunParams) {
		setTables(t, l, p.Config.Providers["fake"].BaseURL, tables)
		p.Loader, p.Definition = l, agent.Definition{Name: agent.DefaultName}
	}, script...)
	return h, l
}

// containsRows reports whether rows are printed, unaligned and in order, behind any marker or indent.
func containsRows(lines, rows []string) bool {
	trimmed := plainAll(lines)
	for i, line := range trimmed {
		trimmed[i] = strings.TrimSpace(strings.TrimPrefix(line, markerPrimary))
	}
	i := slices.Index(trimmed, rows[0])
	return i >= 0 && i+len(rows) <= len(trimmed) && slices.Equal(trimmed[i:i+len(rows)], rows)
}

func TestTablesOffKeepsRawLines(t *testing.T) {
	r := NewReducer(newFakeClock().Now)
	r.tables = false
	r.StartTurn()
	out := r.Apply(event("p", "", testAgent, agent.EventTextDelta, text(tableReply)), nil)
	if !containsRows(out, rawTableRows) {
		t.Fatalf("committed %q", out)
	}
	if tail := r.TailView(defaultWidth); tail != "" {
		t.Fatalf("tail %q", tail)
	}
	r.Apply(event(subA, "p", "explorer", agent.EventTextDelta, text(tableReply)), nil)
	lines, _ := r.find(subA).log.tail(activityLogMax)
	if !containsRows(lines, rawTableRows) {
		t.Fatalf("log %q", lines)
	}
}

func TestTablesOffReplaysRawLines(t *testing.T) {
	conv := &agent.Conversation{Messages: []llm.Message{
		{Role: llm.RoleUser, Content: "hi"},
		{Role: llm.RoleAssistant, Content: tableReply},
	}}
	h, _ := tableHarness(t, false, conv)
	h.send(replayWaitMsg{})
	if !containsRows(h.printed, rawTableRows) {
		t.Fatalf("printed %q", h.printed)
	}
}

func TestTablesSettingAppliesFromTheNextTurn(t *testing.T) {
	h, l := tableHarness(t, false, nil, llmtest.TextReply(tableReply), llmtest.TextReply(tableReply), llmtest.TextReply(tableReply))
	turn := func() []string {
		from := len(h.printed)
		h.submit("go")
		h.until("the turn", h.idle)
		return h.printed[from:]
	}
	if got := turn(); !containsRows(got, rawTableRows) {
		t.Fatalf("off: %q", got)
	}
	setTables(t, l, h.srv.URL, true)
	if got := turn(); containsRows(got, rawTableRows) {
		t.Fatalf("on: %q", got)
	}
	if err := os.WriteFile(l.ConfigPath, []byte("tui: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	// The run keeps the last good config too, and the setting stays on.
	if got := turn(); containsRows(got, rawTableRows) {
		t.Fatalf("broken config: %q", got)
	}
}
