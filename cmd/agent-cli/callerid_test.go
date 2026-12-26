package main

import (
	"io"
	"strings"
	"testing"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/session"
	"github.com/agentnative-labs/agent-cli/internal/tui"
)

// Resolve compares lower-case file names, so an upper-case id from a host must still find its session.
func TestUpperCaseSessionIDResumes(t *testing.T) {
	_, cwd := chatEnv(t)
	upper := strings.ToUpper(testSessionID)
	// newChat is called without validate on purpose: Store.Create normalises the id itself.
	_, opts, err := newChat(idFlags(cwd, upper), io.Discard)
	if err != nil || headerID(opts) != testSessionID[:8] {
		t.Fatalf("create: %v %q", err, opts.Header)
	}
	readSession(t, testSessionID)
	for _, ref := range []string{upper, upper[:8], "0A1b2C3d-4E"} {
		_, opts, err := newChat(chatFlags{cwd: cwd, resume: ref}, io.Discard)
		if err != nil || headerID(opts) != testSessionID[:8] {
			t.Errorf("resume %q: %v %q", ref, err, opts.Header)
		}
	}
}

// clearChat does what /clear does in the chat: reset the recorder and start a new conversation.
func clearChat(t *testing.T, params *agent.RunParams, opts tui.Options) string {
	t.Helper()
	id, err := opts.Recorder.Reset()
	if err != nil {
		t.Fatal(err)
	}
	params.Conversation = &agent.Conversation{}
	return id
}

func TestClearKeepsCallerChosenID(t *testing.T) {
	srv, cwd := chatEnv(t, llmtest.TextReply("a1"), llmtest.TextReply("a2"), llmtest.TextReply("a3"))
	params, opts, err := newChat(idFlags(cwd, testSessionID), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	turn(t, params, opts, "first question")
	created, _ := readSession(t, testSessionID)

	if id := clearChat(t, &params, opts); id != "" {
		t.Fatalf("/clear moved to %q", id)
	}
	if s, _ := readSession(t, testSessionID); len(s.Messages) != 0 || s.Title != "" || !s.CallerID || !s.Created.Equal(created.Created) || s.Cwd != created.Cwd || s.Agent != created.Agent {
		t.Fatalf("after clear %+v", s)
	}
	turn(t, params, opts, "second question")
	if s, _ := readSession(t, testSessionID); len(s.Messages) != 2 || s.Messages[0].Content != "second question" || s.Title != "second question" {
		t.Fatalf("after second turn %+v", s)
	}

	// A later process that resumed the session clears it in place too.
	params, opts, err = newChat(chatFlags{cwd: cwd, resume: strings.ToUpper(testSessionID)}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if id := clearChat(t, &params, opts); id != "" {
		t.Fatalf("resumed /clear moved to %q", id)
	}
	turn(t, params, opts, "third question")
	if s, _ := readSession(t, testSessionID); len(s.Messages) != 2 || s.Messages[0].Content != "third question" || !s.CallerID {
		t.Fatalf("after resumed clear %+v", s)
	}
	if msgs := srv.Requests()[2].Messages; len(msgs) != 2 || msgs[1].Content != "third question" {
		t.Fatalf("request after clear %+v", msgs)
	}
}

func TestClearGeneratedIDStartsNewSession(t *testing.T) {
	_, cwd := chatEnv(t, llmtest.TextReply("a1"), llmtest.TextReply("a2"))
	params, opts, err := newChat(chatFlags{cwd: cwd}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	turn(t, params, opts, "first question")
	list, _, err := store(t).List(session.CanonicalDir(cwd))
	if err != nil || len(list) != 1 {
		t.Fatalf("list %+v: %v", list, err)
	}
	old := list[0].ID
	id := clearChat(t, &params, opts)
	if id == "" || id == old {
		t.Fatalf("/clear returned %q, old %q", id, old)
	}
	turn(t, params, opts, "second question")
	if s, _ := readSession(t, old); len(s.Messages) != 2 || s.Messages[0].Content != "first question" {
		t.Fatalf("old session changed %+v", s)
	}
	if s, _ := readSession(t, id); len(s.Messages) != 2 || s.Messages[0].Content != "second question" || s.CallerID {
		t.Fatalf("new session %+v", s)
	}
}

func TestContinueSkipsEmptySessions(t *testing.T) {
	_, cwd := chatEnv(t, llmtest.TextReply("answer"))
	params, opts, err := newChat(chatFlags{cwd: cwd}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	turn(t, params, opts, "real question")
	realID := headerID(opts)
	// The host's empty session is created later, so it is the most recently updated.
	if _, _, err := newChat(idFlags(cwd, testSessionID), io.Discard); err != nil {
		t.Fatal(err)
	}
	_, opts, err = newChat(chatFlags{cwd: cwd, cont: true}, io.Discard)
	if err != nil || headerID(opts) != realID {
		t.Fatalf("continue picked %q, want %q: %v", headerID(opts), realID, err)
	}
	if list, _, err := store(t).List(session.CanonicalDir(cwd)); err != nil || len(list) != 2 {
		t.Fatalf("sessions lists %+v: %v", list, err)
	}
}
