package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/session"
)

const testSessionID = "0a1b2c3d-4e5f-4a6b-8c7d-0123456789ab"

func idFlags(cwd, id string) chatFlags {
	return chatFlags{cwd: cwd, id: id, idGiven: true}
}

func readSession(t *testing.T, id string) (session.Session, []byte) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(store(t).Dir, id+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var s session.Session
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	return s, data
}

func TestSessionIDCreatesEmptySessionAtStart(t *testing.T) {
	_, cwd := chatEnv(t)
	f := idFlags(cwd, strings.ToUpper(testSessionID))
	if msg := f.validate(); msg != "" {
		t.Fatal(msg)
	}
	_, opts, err := newChat(f, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	s, data := readSession(t, testSessionID)
	if s.ID != testSessionID || len(s.Messages) != 0 || s.Title != "" || s.Agent != "default" || s.Cwd != session.CanonicalDir(cwd) || s.Created.IsZero() || !s.Created.Equal(s.Updated) {
		t.Fatalf("stored %+v", s)
	}
	if !strings.Contains(string(data), `"messages":[]`) || headerID(opts) != session.ShortID(testSessionID) {
		t.Fatalf("file %s, header %q", data, opts.Header)
	}
}

func TestGeneratedIDWritesNothingAtStart(t *testing.T) {
	_, cwd := chatEnv(t)
	if _, _, err := newChat(chatFlags{cwd: cwd}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(store(t).Dir); !os.IsNotExist(err) {
		t.Fatalf("session directory written at start: %v", err)
	}
}

func TestSessionIDMalformed(t *testing.T) {
	for _, id := range []string{"", "abc", testSessionID + "0", testSessionID + "\n", strings.ReplaceAll(testSessionID, "-", ""), "0a1b2c3d-4e5f-4a6b-8c7d-0123456789ag", " " + testSessionID} {
		f := idFlags("", id)
		if msg := f.validate(); !strings.Contains(msg, "--"+flagSessionID) {
			t.Errorf("%q accepted or message %q does not name the flag", id, msg)
		}
	}
}

func TestSessionIDExclusiveWithResume(t *testing.T) {
	_, cwd := chatEnv(t)
	for _, extra := range []string{"--" + flagContinue, "-" + flagContinueShort, "--" + flagResume + "=x"} {
		var stderr bytes.Buffer
		args := []string{"--" + flagSessionID, testSessionID, extra}
		if code := run(args, nil, io.Discard, &stderr); code != exitUsage || !strings.Contains(stderr.String(), errIDResume) {
			t.Errorf("%v: %d %q", args, code, stderr.String())
		}
	}
	if _, err := os.Stat(store(t).Dir); !os.IsNotExist(err) {
		t.Fatalf("session written: %v %s", err, cwd)
	}
}

func TestSessionIDInUseLeavesFileUntouched(t *testing.T) {
	_, cwd := chatEnv(t, llmtest.TextReply("answer"))
	params, opts, err := newChat(idFlags(cwd, testSessionID), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	turn(t, params, opts, "question")
	_, before := readSession(t, testSessionID)

	_, _, err = newChat(idFlags(cwd, testSessionID), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "in use") || !strings.Contains(err.Error(), "--"+flagResume+" "+testSessionID) {
		t.Fatalf("error %v", err)
	}
	if _, after := readSession(t, testSessionID); !bytes.Equal(before, after) {
		t.Fatalf("existing session changed:\n%s\n%s", before, after)
	}
	if entries, err := os.ReadDir(store(t).Dir); err != nil || len(entries) != 1 || entries[0].Name() != testSessionID+".json" {
		t.Fatalf("directory holds %v: %v", entries, err)
	}
}

func TestEmptySessionResumesAndIsListed(t *testing.T) {
	srv, cwd := chatEnv(t, llmtest.TextReply("answer"))
	if _, _, err := newChat(idFlags(cwd, testSessionID), io.Discard); err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	if code := run([]string{cmdSessions, "--cwd", cwd}, nil, &stdout, io.Discard); code != exitOK {
		t.Fatalf("sessions: %d", code)
	}
	fields := strings.Fields(stdout.String())
	if len(fields) != 5 || fields[0] != testSessionID || fields[3] != "default" || fields[4] != "0" {
		t.Fatalf("sessions output %q", stdout.String())
	}

	params, opts, err := newChat(chatFlags{cwd: cwd, resume: testSessionID[:8], prompt: "first"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if len(opts.Header) != 3 || len(params.Conversation.Messages) != 0 || opts.Prompt != "first" {
		t.Fatalf("header %q, messages %+v, prompt %q", opts.Header, params.Conversation.Messages, opts.Prompt)
	}
	turn(t, params, opts, opts.Prompt)
	if msgs := srv.Requests()[0].Messages; len(msgs) != 2 || msgs[1].Content != "first" {
		t.Fatalf("request %+v", msgs)
	}
	if s, _ := readSession(t, testSessionID); len(s.Messages) != 2 || s.Title != "first" {
		t.Fatalf("stored %+v", s)
	}
}

func TestSessionIDStartWriteFailureFailsCommand(t *testing.T) {
	_, cwd := chatEnv(t)
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	if err := os.WriteFile(filepath.Join(state, "agent-cli"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := newChat(idFlags(cwd, testSessionID), io.Discard); err == nil {
		t.Fatal("start-up write failure was ignored")
	}
}

func TestInitialPromptParsing(t *testing.T) {
	cases := []struct {
		args   []string
		prompt string
	}{
		{[]string{"--", "hello", "world"}, "hello world"},
		{[]string{"--agent", "x", "--", "prompt"}, "prompt"},
		{[]string{"--", "--not-a-flag"}, "--not-a-flag"},
		{[]string{"--"}, ""},
		{[]string{"--", "--"}, "--"},
		{[]string{"--", "/clear"}, "/clear"},
		{[]string{"--model", "m", "--", "-x", "--y"}, "-x --y"},
		{[]string{"--", "line one\nline two"}, "line one\nline two"},
		{[]string{"--", " \n\t "}, ""},
		{[]string{"--", cmdRun}, cmdRun},
		{nil, ""},
	}
	for _, tc := range cases {
		f, ok := parseChat(tc.args, io.Discard)
		if !ok || f.prompt != tc.prompt {
			t.Errorf("%q: prompt %q ok %v, want %q", tc.args, f.prompt, ok, tc.prompt)
		}
	}
}

// A prompt after "--", even one that names a subcommand, or no prompt at all, reaches the
// chat, which refuses a non-terminal.
func TestPromptAfterTerminatorReachesChat(t *testing.T) {
	srv, _ := chatEnv(t, llmtest.TextReply("unused"))
	for _, args := range [][]string{{"--", cmdRun}, {"--", cmdVersion}, {"--"}, {"--", "--"}, {"--agent", "x", "--", "prompt"}} {
		var stdout, stderr bytes.Buffer
		if code := run(args, nil, &stdout, &stderr); code != exitUsage || stdout.Len() != 0 || strings.Contains(stderr.String(), "unknown command") || !strings.Contains(stderr.String(), "interactive chat") {
			t.Errorf("%v: %d %q %q", args, code, stdout.String(), stderr.String())
		}
	}
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("%d requests", n)
	}
}

func TestMistypedSubcommandStartsNothing(t *testing.T) {
	srv, _ := chatEnv(t, llmtest.TextReply("unused"))
	var stdout, stderr bytes.Buffer
	if code := run([]string{"sesions"}, nil, &stdout, &stderr); code != exitUsage || stdout.Len() != 0 || !strings.Contains(stderr.String(), `unknown command "sesions"`) {
		t.Fatalf("%d %q %q", code, stdout.String(), stderr.String())
	}
	if _, err := os.Stat(store(t).Dir); !os.IsNotExist(err) || len(srv.Requests()) != 0 {
		t.Fatalf("something started: %v, %d requests", err, len(srv.Requests()))
	}
}

func TestPromptWithoutTerminatorIsUsageError(t *testing.T) {
	srv, _ := chatEnv(t, llmtest.TextReply("unused"))
	for _, args := range [][]string{{"--agent", "x", "stray"}, {"--continue", "hello", "world"}} {
		var stderr bytes.Buffer
		if code := run(args, nil, io.Discard, &stderr); code != exitUsage || !strings.Contains(stderr.String(), errPromptTerminator) {
			t.Errorf("%v: %d %q", args, code, stderr.String())
		}
	}
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("%d requests", n)
	}
}

func TestUsageDocumentsNewForms(t *testing.T) {
	for _, want := range []string{"--session-id UUID", `-- "prompt"`} {
		if !strings.Contains(usage, want) {
			t.Errorf("usage lacks %q", want)
		}
	}
}
