package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/session"
)

const otherAgent = "---\ndescription: does other things\nmodel: fake/model-o\ntools: read\n---\nother prompt\n"

// storeHelperSession stores a session of agent helper whose last model is not the agent's.
func storeHelperSession(t *testing.T, cwd string) []byte {
	t.Helper()
	writeAgents(t, cwd, map[string]string{"helper.md": helperAgent, "other.md": otherAgent})
	s := session.New(session.CanonicalDir(cwd), "helper", time.Now())
	s.ID, s.Model = testSessionID, "fake/model-stored"
	s.Messages = []llm.Message{
		{Role: llm.RoleUser, Content: "old question", Time: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)},
		{Role: llm.RoleAssistant, Content: "old answer"},
	}
	if err := store(t).Save(s); err != nil {
		t.Fatal(err)
	}
	_, data := readSession(t, testSessionID)
	return data
}

func TestResumeRestoresAgentAndNotModel(t *testing.T) {
	srv, cwd := chatEnv(t, llmtest.TextReply("answer"))
	storeHelperSession(t, cwd)
	params, opts, err := newChat(chatFlags{cwd: cwd, resume: testSessionID}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if params.Definition.Name != "helper" || params.Model != "" || opts.Header[1] != "@helper"+headerJoiner+"fake/model-h" || opts.Meter.Model != "fake/model-h" {
		t.Fatalf("agent %s, model override %q, header %q, meter %+v", params.Definition.Name, params.Model, opts.Header, opts.Meter)
	}
	turn(t, params, opts, "next")
	if req := srv.Requests()[0]; req.Model != "model-h" {
		t.Fatalf("request to model %s", req.Model)
	}
	if s, _ := readSession(t, testSessionID); s.Agent != "helper" {
		t.Fatalf("stored agent %s", s.Agent)
	}
}

func TestResumeWithAnotherAgent(t *testing.T) {
	srv, cwd := chatEnv(t, llmtest.TextReply("answer"))
	before := storeHelperSession(t, cwd)
	params, opts, err := newChat(chatFlags{cwd: cwd, resume: testSessionID, agent: "other"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if _, data := readSession(t, testSessionID); !bytes.Equal(data, before) {
		t.Fatalf("a resume without a turn changed the file:\n%s\n%s", before, data)
	}
	turn(t, params, opts, "next")
	if req := srv.Requests()[0]; req.Model != "model-o" || !strings.HasPrefix(req.Messages[0].Content, "other prompt") {
		t.Fatalf("request %+v", req)
	}
	if s, _ := readSession(t, testSessionID); s.Agent != "other" {
		t.Fatalf("stored agent %s", s.Agent)
	}
}

func TestResumeKeepsStoredTimes(t *testing.T) {
	_, cwd := chatEnv(t, llmtest.TextReply("answer"))
	storeHelperSession(t, cwd)
	params, opts, err := newChat(chatFlags{cwd: cwd, resume: testSessionID}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	turn(t, params, opts, "next")
	data, err := os.ReadFile(filepath.Join(store(t).Dir, testSessionID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(data, &file); err != nil || len(file.Messages) != 4 {
		t.Fatalf("%v: %s", err, data)
	}
	if got := file.Messages[0]["time"]; got != "2026-01-02T03:04:05Z" {
		t.Errorf("stored time became %v", got)
	}
	if got, ok := file.Messages[1]["time"]; ok {
		t.Errorf("a message without a time got %v", got)
	}
	for _, m := range file.Messages[2:] {
		s, _ := m["time"].(string)
		if at, err := time.Parse("2006-01-02T15:04:05Z", s); err != nil || time.Since(at) > time.Minute {
			t.Errorf("new message time %q: %v", s, err)
		}
	}
}
