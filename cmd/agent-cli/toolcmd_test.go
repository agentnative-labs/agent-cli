package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/tool"
	"github.com/agentnative-labs/agent-cli/internal/toollog"
)

const (
	fakeToolName = "fake"
	fakeRun      = "run"
)

// fakeTool records the call it receives and returns a fixed result.
type fakeTool struct {
	res  tool.Result
	call tool.Call
	ran  bool
}

func (*fakeTool) Name() string        { return fakeToolName }
func (*fakeTool) Description() string { return "Fake tool for tests.\nSecond line." }
func (*fakeTool) Schema() tool.Schema {
	return tool.Schema{
		Properties: map[string]tool.Property{
			"path":  {Type: tool.TypeString, Description: "the file"},
			"limit": {Type: tool.TypeInteger, Description: "line count"},
			"mode":  {Type: tool.TypeString, Enum: []string{"fast", "slow"}},
			"all":   {Type: tool.TypeBoolean, Description: "everything"},
			"extra": {Type: tool.TypeString},
		},
		Required: []string{"path", "extra"},
	}
}

func (f *fakeTool) Run(_ context.Context, call tool.Call) tool.Result {
	f.ran, f.call = true, call
	return f.res
}

func newFakeEnv(t *testing.T, res tool.Result) (toolEnv, *fakeTool) {
	t.Helper()
	ft := &fakeTool{res: res}
	return toolEnv{reg: tool.NewRegistry(ft), stateDir: t.TempDir(), agent: "explorer"}, ft
}

func runToolT(t *testing.T, te toolEnv, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = runTool(context.Background(), te, args[0], args[1:], &out, &errOut)
	return code, out.String(), errOut.String()
}

func sentArgs(t *testing.T, ft *fakeTool) map[string]any {
	t.Helper()
	var got map[string]any
	if err := json.Unmarshal(ft.call.Args, &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestToolPositionalAndFlagMapping(t *testing.T) {
	te, ft := newFakeEnv(t, tool.Result{Text: "out"})
	code, stdout, stderr := runToolT(t, te, fakeToolName, "--limit", "20", "--all", "--mode=fast", "a.txt", "b")
	if code != exitOK || stdout != "out\n" || stderr != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	got := sentArgs(t, ft)
	if got["path"] != "a.txt" || got["extra"] != "b" || got["limit"] != float64(20) || got["all"] != true || got["mode"] != "fast" || len(got) != 5 {
		t.Fatalf("args %v", got)
	}
	if ft.call.Agent != "explorer" {
		t.Fatalf("agent %q", ft.call.Agent)
	}
}

func TestToolFlagSkipsItsPositional(t *testing.T) {
	te, ft := newFakeEnv(t, tool.Result{Text: "out"})
	if code, _, stderr := runToolT(t, te, fakeToolName, "--path", "p", "x"); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if got := sentArgs(t, ft); got["path"] != "p" || got["extra"] != "x" {
		t.Fatalf("args %v", got)
	}
}

func TestToolDoubleDashStartsPositionals(t *testing.T) {
	te, ft := newFakeEnv(t, tool.Result{Text: "out"})
	if code, _, stderr := runToolT(t, te, fakeToolName, "--limit", "3", "--", "-x", "--y"); code != exitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if got := sentArgs(t, ft); got["path"] != "-x" || got["extra"] != "--y" || got["limit"] != float64(3) {
		t.Fatalf("args %v", got)
	}
}

func TestToolUsageErrors(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"integer", []string{"--limit", "many", "a", "b"}, "limit must be an integer"},
		{"enum", []string{"--mode", "medium", "a", "b"}, "mode must be one of fast, slow"},
		{"missing", []string{"a"}, "missing required argument EXTRA (--extra)"},
		{"extra positional", []string{"a", "b", "c"}, `unexpected argument "c"`},
		{"unknown flag", []string{"--nope", "a", "b"}, "nope"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			te, ft := newFakeEnv(t, tool.Result{})
			code, stdout, stderr := runToolT(t, te, append([]string{fakeToolName}, c.args...)...)
			if code != exitUsage || stdout != "" || !strings.Contains(stderr, c.want) || ft.ran {
				t.Fatalf("exit %d, stdout %q, stderr %q, ran %v", code, stdout, stderr, ft.ran)
			}
		})
	}
}

func TestToolErrorResultGoesToStderr(t *testing.T) {
	te, _ := newFakeEnv(t, tool.Result{Text: "boom", IsError: true})
	code, stdout, stderr := runToolT(t, te, fakeToolName, "a", "b")
	if code != exitError || stdout != "" || stderr != "boom\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

func TestToolTextEndsWithOneNewline(t *testing.T) {
	for text, want := range map[string]string{"out": "out\n", "out\n": "out\n", "": ""} {
		te, _ := newFakeEnv(t, tool.Result{Text: text})
		if code, stdout, _ := runToolT(t, te, fakeToolName, "a", "b"); code != exitOK || stdout != want {
			t.Errorf("text %q: exit %d, stdout %q, want %q", text, code, stdout, want)
		}
	}
}

func TestToolImageResultIsSummarised(t *testing.T) {
	te, _ := newFakeEnv(t, tool.Result{Text: "an image", Image: &tool.Image{MIME: tool.MIMEPNG, Data: []byte("12345")}})
	code, stdout, _ := runToolT(t, te, fakeToolName, "a", "b")
	if code != exitOK || stdout != "an image\n[image: image/png, 5 bytes]\n" {
		t.Fatalf("exit %d, stdout %q", code, stdout)
	}
}

func TestToolHelp(t *testing.T) {
	te, ft := newFakeEnv(t, tool.Result{})
	for _, flagName := range []string{"--help", "-h"} {
		code, stdout, stderr := runToolT(t, te, fakeToolName, flagName)
		if code != exitOK || stderr != "" || ft.ran {
			t.Fatalf("%s: exit %d, stderr %q", flagName, code, stderr)
		}
		for _, want := range []string{
			"Fake tool for tests.\nSecond line.", "agent-cli tool fake [flags] PATH EXTRA",
			"--path   string   required  the file", "--extra  string   required",
			"--all    boolean  optional  everything", "--mode    string   optional  (one of: fast, slow)",
		} {
			if !strings.Contains(stdout, want) && !strings.Contains(squeeze(stdout), squeeze(want)) {
				t.Errorf("%s: help lacks %q:\n%s", flagName, want, stdout)
			}
		}
	}
}

// squeeze collapses runs of spaces so the checks do not depend on column widths.
func squeeze(s string) string { return strings.Join(strings.Fields(s), " ") }

func TestToolUnknownNameListsTheTools(t *testing.T) {
	te, _ := newFakeEnv(t, tool.Result{})
	code, stdout, stderr := runToolT(t, te, "nope")
	if code != exitUsage || stdout != "" || !strings.Contains(stderr, `unknown tool "nope" (available: fake)`) {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

func TestToolRejectsInvalidAgentName(t *testing.T) {
	te, ft := newFakeEnv(t, tool.Result{})
	te.agent = "bad name;"
	if code, _, stderr := runToolT(t, te, fakeToolName, "a", "b"); code != exitUsage || ft.ran || !strings.Contains(stderr, "invalid agent name") {
		t.Fatalf("exit %d, stderr %q, ran %v", code, stderr, ft.ran)
	}
}

func TestToolRunIsNotLogged(t *testing.T) {
	te, _ := newFakeEnv(t, tool.Result{Text: fakeRun})
	runToolT(t, te, fakeToolName, "a", "b")
	if _, err := os.Stat(filepath.Join(te.stateDir, toollog.FileName)); !os.IsNotExist(err) {
		t.Fatalf("usage log written: %v", err)
	}
}

func TestToolCommandRunsARealToolWithoutLogging(t *testing.T) {
	cwd := completeEnv(t, completeConfigYAML)
	if err := os.WriteFile(filepath.Join(cwd, "a.txt"), []byte("one\ntwo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	code := run([]string{cmdTool, "--cwd", cwd, tool.ReadName, "--limit", "1", "a.txt"}, strings.NewReader(""), &out, &errOut)
	if code != exitOK || !strings.Contains(out.String(), "one") || strings.Contains(out.String(), "two") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
	state := os.Getenv("XDG_STATE_HOME")
	if _, err := os.Stat(filepath.Join(state, "agent-cli", toollog.FileName)); !os.IsNotExist(err) {
		t.Fatalf("usage log written: %v", err)
	}
}

func TestCompleteToolNames(t *testing.T) {
	completeEnv(t, completeConfigYAML)
	got := complete(t, string(kindTool))
	for _, name := range []string{tool.ReadName, tool.BashName, tool.OutlineName} {
		found := false
		for _, line := range got {
			found = found || strings.HasPrefix(line, name+candidateSep)
		}
		if !found {
			t.Errorf("%s missing from %q", name, got)
		}
	}
}
