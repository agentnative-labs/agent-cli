package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/claudecodetest"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/session"
	"github.com/agentnative-labs/agent-cli/internal/tui"
)

func chatEnv(t *testing.T, script ...llmtest.Handler) (*llmtest.Server, string) {
	t.Helper()
	srv, cwd, configHome := setupWith(t, script...)
	t.Setenv("XDG_CONFIG_HOME", configHome)
	return srv, cwd
}

// turn runs one primary turn and saves it the way the chat does after every turn.
func turn(t *testing.T, params agent.RunParams, opts tui.Options, prompt string) {
	t.Helper()
	params.Prompt = prompt
	if _, err := agent.Run(context.Background(), params); err != nil {
		t.Fatal(err)
	}
	if err := opts.Recorder.Save(params.Conversation.Messages, params.Conversation.ClaudeCode, "fake/model-h", nil); err != nil {
		t.Fatal(err)
	}
}

func store(t *testing.T) session.Store {
	t.Helper()
	dir, err := session.DefaultDir()
	if err != nil {
		t.Fatal(err)
	}
	return session.Store{Dir: dir}
}

func headerID(opts tui.Options) string {
	_, id, _ := strings.Cut(opts.Header[2], headerJoiner+headerSession)
	return id
}

func TestChatSessionResume(t *testing.T) {
	srv, cwd := chatEnv(t, llmtest.TextReply("first answer"), llmtest.TextReply("second answer"))
	writeAgents(t, cwd, map[string]string{"helper.md": helperAgent})
	params, opts, err := newChat(chatFlags{cwd: cwd, agent: "helper"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	id := opts.Recorder.(*session.Recorder).Session.ID
	if headerID(opts) != session.ShortID(id) {
		t.Fatalf("header %q, session %s", opts.Header, id)
	}
	if _, err := os.Stat(store(t).Dir); !os.IsNotExist(err) {
		t.Fatalf("session written before the first turn: %v", err)
	}
	turn(t, params, opts, "first question")
	// An unrelated, newer session in another directory must not be picked.
	other := session.New("/elsewhere", "default", time.Now().Add(time.Hour))
	other.Messages = []llm.Message{{Role: llm.RoleUser, Content: "x"}}
	other.Updated = other.Created
	if err := store(t).Save(other); err != nil {
		t.Fatal(err)
	}

	writeAgents(t, cwd, map[string]string{"helper.md": strings.Replace(helperAgent, "helper prompt", "changed prompt", 1)})
	params, opts, err = newChat(chatFlags{cwd: cwd, cont: true}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if headerID(opts) != session.ShortID(id) || !strings.HasPrefix(opts.Header[1], "@helper"+headerJoiner) || !opts.Banner {
		t.Fatalf("resumed header %q, banner %v", opts.Header, opts.Banner)
	}
	if msgs := params.Conversation.Messages; len(msgs) != 2 || msgs[0].Role != llm.RoleUser {
		t.Fatalf("resumed conversation %+v", msgs)
	}
	turn(t, params, opts, "second question")
	msgs := srv.Requests()[1].Messages
	if !strings.HasPrefix(msgs[0].Content, "changed prompt") || msgs[1].Content != "first question" || msgs[2].Content != "first answer" || msgs[3].Content != "second question" {
		t.Fatalf("request after resume %+v", msgs)
	}
	data, err := os.ReadFile(filepath.Join(store(t).Dir, id+".json"))
	if err != nil || strings.Contains(string(data), "prompt") {
		t.Fatalf("system prompt persisted or file missing: %v", err)
	}

	var stdout, stderr bytes.Buffer
	if code := run([]string{cmdSessions, "--cwd", cwd}, nil, &stdout, &stderr); code != exitOK {
		t.Fatalf("sessions: %d %s", code, stderr.String())
	}
	if lines := strings.Split(strings.TrimSpace(stdout.String()), "\n"); len(lines) != 1 || strings.Join(strings.Fields(lines[0])[3:], " ") != "helper 4 first question" || !strings.HasPrefix(lines[0], id+"  ") {
		t.Fatalf("sessions output %q", stdout.String())
	}
	stdout.Reset()
	if code := run([]string{cmdSessions, "--all", "--cwd", cwd}, nil, &stdout, &stderr); code != exitOK {
		t.Fatalf("sessions --all: %d %s", code, stderr.String())
	}
	out := stdout.String()
	if strings.Count(out, "\n") != 2 || !strings.Contains(out, session.CanonicalDir(cwd)) || !strings.Contains(out, "/elsewhere") || strings.Index(out, other.ID) > strings.Index(out, id) {
		t.Fatalf("sessions --all output %q", out)
	}

	params, opts, err = newChat(chatFlags{cwd: t.TempDir(), resume: other.ID[:12]}, io.Discard)
	if err != nil || headerID(opts) != session.ShortID(other.ID) || len(params.Conversation.Messages) != 1 {
		t.Fatalf("resume by prefix: %v %q", err, opts.Header)
	}
	if notice := opts.Header[len(opts.Header)-1]; !strings.Contains(notice, "session was started in /elsewhere") {
		t.Fatalf("no directory notice in %q", opts.Header)
	}
}

func TestMain(m *testing.M) {
	claudecodetest.Main()
	os.Exit(m.Run())
}

// TestChatContinuesClaudeCodeSession resumes the stored Claude Code session from the session file alone.
func TestChatContinuesClaudeCodeSession(t *testing.T) {
	_, cwd, configHome := setupWith(t)
	t.Setenv("XDG_CONFIG_HOME", configHome)
	t.Setenv("TMPDIR", t.TempDir())
	cfg := "default_model: claude/cc\nproviders:\n  claude:\n    type: claude-code\n    command: " + claudecodetest.Install(t) + "\n"
	if err := os.WriteFile(filepath.Join(configHome, "agent-cli", "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	chat := func(f chatFlags, prompt string) *session.Recorder {
		params, opts, err := newChat(f, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		params.Interactive = true
		turn(t, params, opts, claudecodetest.Prompt(claudecodetest.Script{Turns: []claudecodetest.Turn{{Text: prompt}}}))
		return opts.Recorder.(*session.Recorder)
	}
	cc := chat(chatFlags{cwd: cwd}, "first").Session.ClaudeCode
	if cc == nil || cc.Provider != "claude" {
		t.Fatalf("stored %+v", cc)
	}
	chat(chatFlags{cwd: cwd, cont: true}, "second")
	var resumed int
	for _, r := range claudecodetest.Records(t, cwd) {
		if r.Flag("--resume") == cc.ID {
			resumed++
		}
	}
	if resumed != 1 {
		t.Fatalf("%d runs resumed %s", resumed, cc.ID)
	}
}

func TestChatResumeErrors(t *testing.T) {
	_, cwd := chatEnv(t)
	if _, _, err := newChat(chatFlags{cwd: cwd, cont: true}, io.Discard); err == nil || !strings.Contains(err.Error(), "no session to continue") {
		t.Fatalf("continue without sessions: %v", err)
	}
	if _, _, err := newChat(chatFlags{cwd: cwd, resume: "nope"}, io.Discard); err == nil || !strings.Contains(err.Error(), `no session matches "nope"`) {
		t.Fatalf("unknown id: %v", err)
	}
	bad := filepath.Join(store(t).Dir, "bad.json")
	if err := os.MkdirAll(filepath.Dir(bad), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := newChat(chatFlags{cwd: cwd, resume: "bad"}, io.Discard); err == nil || !strings.Contains(err.Error(), bad) {
		t.Fatalf("resume of the corrupt file: %v", err)
	}
	var stderr bytes.Buffer
	if _, _, err := newChat(chatFlags{cwd: cwd, cont: true}, &stderr); err == nil || !strings.Contains(stderr.String(), "warning: session "+bad) {
		t.Fatalf("continue with only a broken file: %v %q", err, stderr.String())
	}
}

func TestBrokenSessionFileSkipped(t *testing.T) {
	_, cwd := chatEnv(t, llmtest.TextReply("answer"))
	params, opts, err := newChat(chatFlags{cwd: cwd}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	turn(t, params, opts, "question")
	id := opts.Recorder.(*session.Recorder).Session.ID
	bad := filepath.Join(store(t).Dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, opts, err = newChat(chatFlags{cwd: cwd, cont: true}, io.Discard)
	if err != nil || headerID(opts) != session.ShortID(id) || !strings.Contains(opts.Header[len(opts.Header)-1], bad) {
		t.Fatalf("continue beside a broken file: %v %q", err, opts.Header)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{cmdSessions, "--cwd", cwd}, nil, &stdout, &stderr); code != exitOK {
		t.Fatalf("sessions: %d %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), id) || strings.Count(stderr.String(), "\n") != 1 || !strings.Contains(stderr.String(), bad) {
		t.Fatalf("stdout %q stderr %q", stdout.String(), stderr.String())
	}
}
