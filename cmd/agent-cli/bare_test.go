package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/claudecodetest"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const bareMarker = "MUST-NOT-BE-SENT"

// bareEnv has everything a bare run must ignore: instructions, a skill, a broken agent as
// the default and no agent-guard.
func bareEnv(t *testing.T, script ...llmtest.Handler) (*llmtest.Server, string) {
	t.Helper()
	srv, cwd := chatEnv(t, script...)
	writeConfig(t, fmt.Sprintf("default_model: fake/model\ndefault_agent: broken\nproviders:\n  fake:\n    base_url: %s\nmodels:\n  small: fake/model-small\nguard:\n  command: agent-cli-no-such-guard\n", srv.URL))
	writeAgents(t, cwd, map[string]string{"broken.md": "---\nmodel: nope\n---\n" + bareMarker})
	skill := filepath.Join(cwd, ".agents", "skills", "notes", "SKILL.md")
	for path, content := range map[string]string{
		filepath.Join(cwd, "AGENTS.md"):                          bareMarker,
		filepath.Join(os.Getenv("HOME"), ".agents", "AGENTS.md"): bareMarker,
		skill: "---\nname: notes\ndescription: " + bareMarker + "\n---\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return srv, cwd
}

func writeConfig(t *testing.T, cfg string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "agent-cli", "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
}

func runBare(stdin string, args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = run(append([]string{cmdRun, "--" + flagBare}, args...), strings.NewReader(stdin), &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestBareRunSendsOnlyThePrompt(t *testing.T) {
	srv, cwd := bareEnv(t, llmtest.TextReply("fix: typo"), llmtest.TextReply("from stdin"))
	code, out, errOut := runBare("", "--cwd", cwd, "write a message")
	if code != exitOK || out != "fix: typo\n" || errOut != "" {
		t.Fatalf("exit %d out %q err %q", code, out, errOut)
	}
	if code, out, errOut = runBare("piped\n", "--cwd", cwd, "--model", "small"); code != exitOK || out != "from stdin\n" {
		t.Fatalf("exit %d out %q err %q", code, out, errOut)
	}
	reqs := srv.Requests()
	for i, want := range []struct{ model, prompt string }{{"model", "write a message"}, {"model-small", "piped"}} {
		req := reqs[i]
		if len(req.Messages) != 1 || req.Messages[0].Role != llm.RoleUser || req.Messages[0].Content != want.prompt || req.Model != want.model {
			t.Errorf("request %+v", req)
		}
		if _, ok := req.Keys["tools"]; ok {
			t.Errorf("tools sent: %s", req.Keys["tools"])
		}
	}
	// No session, snapshot, review marker or usage log.
	if _, err := os.Stat(filepath.Join(os.Getenv("XDG_STATE_HOME"), "agent-cli")); !os.IsNotExist(err) {
		t.Fatalf("a bare run wrote state: %v", err)
	}
}

func TestBareRunEmptyAnswerFails(t *testing.T) {
	_, cwd := bareEnv(t, llmtest.TextReply(" \n"), llmtest.TextReply(""))
	code, _, errOut := runBare("", "--cwd", cwd, "hi")
	if code != exitError || !strings.Contains(errOut, "empty answer") {
		t.Fatalf("exit %d err %q", code, errOut)
	}
	code, out, errOut := runBare("", "--cwd", cwd, "--json", "hi")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var last struct {
		Kind, Error string
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &last); err != nil {
		t.Fatal(err)
	}
	if code != exitError || last.Kind != "run_finished" || !strings.Contains(last.Error, "empty answer") {
		t.Fatalf("exit %d last event %+v err %q", code, last, errOut)
	}
}

func TestBareRunRefusesToolCalls(t *testing.T) {
	srv, cwd := bareEnv(t, llmtest.ToolReply(llmtest.Call("c1", tool.BashName, `{"command":"ls"}`)), llmtest.TextReply("done"))
	if code, out, errOut := runBare("", "--cwd", cwd, "hi"); code != exitOK || out != "done\n" {
		t.Fatalf("exit %d out %q err %q", code, out, errOut)
	}
	msgs := srv.Requests()[1].Messages
	if last := msgs[len(msgs)-1]; last.Role != llm.RoleTool || !strings.Contains(last.Content, "not available") {
		t.Fatalf("tool result %+v", last)
	}
}

func TestBareRunWithAgentIsUsageError(t *testing.T) {
	srv, cwd := bareEnv(t)
	code, out, errOut := runBare("", "--cwd", cwd, "--agent", "x", "hi")
	if code != exitUsage || out != "" || !strings.Contains(errOut, errBareAgent) || len(srv.Requests()) != 0 {
		t.Fatalf("exit %d out %q err %q", code, out, errOut)
	}
}

func TestBareRunFailureExitCodes(t *testing.T) {
	_, cwd := bareEnv(t, llmtest.Status(400, nil, "bad request"))
	if code, out, errOut := runBare("", "--cwd", cwd, "hi"); code != exitError || out != "" || !strings.Contains(errOut, "400") {
		t.Fatalf("exit %d out %q err %q", code, out, errOut)
	}
	if code, _, errOut := runBare("", "--cwd", cwd, "--model", "nope", "hi"); code != exitError || !strings.Contains(errOut, `unknown model "nope"`) {
		t.Fatalf("exit %d err %q", code, errOut)
	}
}

func TestBareRunChatGPT(t *testing.T) {
	state := signinEnv(t, oneChatGPT)
	f := newFakeAuthServer(t)
	s := f.signin(state, nil)
	if code := loginWith(nil, io.Discard, io.Discard, s); code != exitOK {
		t.Fatalf("login exit %d", code)
	}
	f.responses = []string{llmtest.Events(llmtest.RespTextDelta("m1", "plan answer"), llmtest.RespItemDone(llmtest.RespMessageItem("m1", "plan answer")), llmtest.RespCompleted(1, 1))}
	code, out, errOut := runPlan(t, s, t.TempDir(), "--"+flagBare, "hi")
	if code != exitOK || out != "plan answer\n" {
		t.Fatalf("exit %d out %q err %q", code, out, errOut)
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(f.requests[0], &body); err != nil {
		t.Fatal(err)
	}
	if _, ok := body["tools"]; ok || string(body["instructions"]) != `""` || string(body["input"]) != `[{"role":"user","content":[{"type":"input_text","text":"hi"}]}]` {
		t.Fatalf("body %s", f.requests[0])
	}
	assertNoSecrets(t, out, errOut)
}

func TestBareRunClaudeCode(t *testing.T) {
	for name, extra := range map[string]string{"append": "", "replace": "    append_system_prompt: false\n"} {
		t.Run(name, func(t *testing.T) {
			_, cwd := bareEnv(t)
			t.Setenv("TMPDIR", t.TempDir())
			writeConfig(t, "default_model: claude/haiku\nproviders:\n  claude:\n    type: claude-code\n    command: "+claudecodetest.Install(t)+"\n"+extra)
			prompt := claudecodetest.Prompt(claudecodetest.Script{Turns: []claudecodetest.Turn{{Text: "claude answer"}}})
			code, out, errOut := runBare("", "--cwd", cwd, prompt)
			if code != exitOK || out != "claude answer\n" {
				t.Fatalf("exit %d out %q err %q", code, out, errOut)
			}
			recs := claudecodetest.Records(t, cwd)
			if len(recs) != 1 || recs[0].Prompt != prompt || len(recs[0].Tools) != 0 || recs[0].Flag("--model") != "haiku" {
				t.Fatalf("records %+v", recs)
			}
			for _, flag := range []string{"--system-prompt", "--append-system-prompt"} {
				if slices.Contains(recs[0].Args, flag) {
					t.Errorf("%s passed: %q", flag, recs[0].Args)
				}
			}
			if strings.Contains(strings.Join(recs[0].Args, " "), bareMarker) {
				t.Errorf("instructions passed: %q", recs[0].Args)
			}
		})
	}
}

func TestBareRunClaudeCodeEmptyAnswerFails(t *testing.T) {
	_, cwd := bareEnv(t)
	t.Setenv("TMPDIR", t.TempDir())
	writeConfig(t, "default_model: claude/haiku\nproviders:\n  claude:\n    type: claude-code\n    command: "+claudecodetest.Install(t)+"\n")
	prompt := claudecodetest.Prompt(claudecodetest.Script{Result: &claudecodetest.Result{Subtype: "success"}})
	if code, _, errOut := runBare("", "--cwd", cwd, prompt); code != exitError || !strings.Contains(errOut, "empty answer") {
		t.Fatalf("exit %d err %q", code, errOut)
	}
}
