package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/tool"
	"github.com/agentnative-labs/agent-cli/internal/toollog"
)

func TestShortDescription(t *testing.T) {
	long := strings.Repeat("é", listDescRunes+5)
	cases := []struct{ in, want string }{
		{"Reads a file. More text here.\nSecond line.", "Reads a file."},
		{"No period at all\nnext", "No period at all"},
		{long, strings.Repeat("é", listDescRunes-len(ellipsis)) + ellipsis},
		{strings.Repeat("a", listDescRunes), strings.Repeat("a", listDescRunes)},
	}
	for _, c := range cases {
		if got := shortDescription(c.in); got != c.want {
			t.Errorf("%q: got %q, want %q", c.in, got, c.want)
		}
	}
}

func listT(t *testing.T, te toolEnv) string {
	t.Helper()
	var out, errOut bytes.Buffer
	if code := listTools(te, &out, &errOut); code != exitOK || errOut.Len() != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut.String())
	}
	return out.String()
}

func TestToolListWithoutLog(t *testing.T) {
	te, _ := newFakeEnv(t, tool.Result{})
	got := listT(t, te)
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if len(lines) != 2 || lines[0] != "no usage recorded yet" {
		t.Fatalf("output %q", got)
	}
	if want := "fake 0 calls 0 errors Fake tool for tests."; squeeze(lines[1]) != want {
		t.Fatalf("line %q, want %q", squeeze(lines[1]), want)
	}
}

func TestToolListWithLog(t *testing.T) {
	te, _ := newFakeEnv(t, tool.Result{})
	log := toollog.New(te.stateDir)
	for range 12 {
		log.Record("explorer", fakeToolName, false)
	}
	for range 5 {
		log.Record("implementer", fakeToolName, false)
	}
	log.Record("implementer", fakeToolName, true)
	log.Record("zed", fakeToolName, false)
	log.Record("ann", fakeToolName, false)
	log.Record("main", tool.AgentName, false)
	got := listT(t, te)
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if !strings.HasPrefix(lines[0], "usage since ") || !strings.HasSuffix(lines[0], "(21 calls)") {
		t.Fatalf("header %q", lines[0])
	}
	// The top three by count; the tie between ann and zed is not shown.
	if want := "fake 20 calls 1 errors explorer 12, implementer 6, ann 1 Fake tool for tests."; squeeze(lines[1]) != want {
		t.Fatalf("line %q, want %q", squeeze(lines[1]), want)
	}
	if want := "agent 1 calls 0 errors main 1"; len(lines) != 3 || squeeze(lines[2]) != want {
		t.Fatalf("lines %q", lines)
	}
}
