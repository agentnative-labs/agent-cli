package tui

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/semiherdogan/agent-cli/internal/agent"
	"github.com/semiherdogan/agent-cli/internal/llm"
	"github.com/semiherdogan/agent-cli/internal/llmtest"
	"github.com/semiherdogan/agent-cli/internal/session"
)

func TestContextMeter(t *testing.T) {
	const window = 200_000
	usage := func(used int) *llm.Usage { return &llm.Usage{PromptTokens: used - 1000, CompletionTokens: 1000} }
	cases := []struct {
		meter Meter
		text  string
		level meterLevel
	}{
		{Meter{}, "", meterNormal},
		{Meter{Usage: usage(138_000), Window: window}, "ctx 69% 138.0k/200.0k", meterNormal},
		{Meter{Usage: usage(140_000), Window: window}, "ctx 70% 140.0k/200.0k", meterWarn},
		{Meter{Usage: usage(178_000), Window: window}, "ctx 89% 178.0k/200.0k", meterWarn},
		{Meter{Usage: usage(180_000), Window: window}, "ctx 90% 180.0k/200.0k", meterCritical},
		{Meter{Usage: usage(250_000), Window: window}, "ctx 100% 250.0k/200.0k", meterCritical},
		{Meter{Usage: usage(68_000)}, "ctx 68.0k", meterNormal},
		{Meter{Usage: usage(1_550), Window: 1_048_576}, "ctx 0% 1.5k/1.0M", meterNormal},
		{Meter{Usage: &llm.Usage{PromptTokens: 999}, Window: 1_500_000}, "ctx 0% 999/1.5M", meterNormal},
	}
	for _, tc := range cases {
		if text, level := contextMeter(tc.meter); text != tc.text || level != tc.level {
			t.Errorf("%+v: %q %d, want %q %d", tc.meter, text, level, tc.text, tc.level)
		}
	}
}

func TestMeterInViewAndClear(t *testing.T) {
	rec := &fakeRecorder{}
	h := newHarnessWith(t, Options{Recorder: rec}, nil, llmtest.SSE(llmtest.Text("hi"), llmtest.Usage(600, 100), llmtest.Finish(llm.FinishStop)))
	if strings.Contains(h.m.View().Content, meterPrefix) {
		t.Fatal("meter shown before any usage")
	}
	h.submit("hello")
	h.until("turn end", h.idle)
	if want := meterStyles[meterWarn].Render("ctx 70% 700/1.0k"); !strings.Contains(h.m.View().Content, want) {
		t.Fatalf("view missing %q:\n%s", want, h.m.View().Content)
	}
	if rec.saves != 1 || rec.model != "fake/model-x" || rec.usage.PromptTokens != 600 {
		t.Fatalf("recorder %+v", rec)
	}
	h.submit(commandClear)
	h.wantPrinted(clearedNotice + newSessionLabel + "01234567")
	if strings.Contains(h.m.View().Content, meterPrefix) || rec.resets != 1 {
		t.Fatalf("clear kept the meter or the session:\n%s", h.m.View().Content)
	}
}

func TestResumeRecapAndRequest(t *testing.T) {
	conv := &agent.Conversation{Messages: []llm.Message{
		{Role: llm.RoleUser, Content: "earlier question"},
		{Role: llm.RoleAssistant, Content: "one\ntwo\nthree\nfour\nfive"},
	}}
	opts := Options{Header: []string{"tester  fake/model-x  /p  session 0123abcd"}, Meter: Meter{Usage: &llm.Usage{PromptTokens: 50, CompletionTokens: 10}, Window: 1000}}
	h := newHarnessWith(t, opts, conv, llmtest.TextReply("later answer"))
	h.until("header", func() bool { return len(h.printed) > 0 })
	want := []string{opts.Header[0] + dim.Render(helpHint), dim.Render("> earlier question"), dim.Render("one"), dim.Render("two"), dim.Render("three"), dim.Render(recapMore)}
	if !slices.Equal(h.printed, want) {
		t.Fatalf("printed %q\nwant %q", h.printed, want)
	}
	if !strings.Contains(h.m.View().Content, "ctx 6% 60/1.0k") {
		t.Fatalf("restored meter missing:\n%s", h.m.View().Content)
	}
	h.submit("next")
	h.until("turn end", h.idle)
	msgs := h.srv.Requests()[0].Messages
	if len(msgs) != 4 || msgs[0].Role != llm.RoleSystem || msgs[1].Content != "earlier question" || msgs[3].Content != "next" {
		t.Fatalf("first request after resume %+v", msgs)
	}
}

// TestCancelledTurnSavedAndResumed stores a turn cancelled during a tool call and
// resumes it into a new chat whose first request must be well formed.
func TestCancelledTurnSavedAndResumed(t *testing.T) {
	now := func() time.Time { return newFakeClock().Now() }
	rec := &session.Recorder{Store: session.Store{Dir: filepath.Join(t.TempDir(), "sessions")}, Session: session.New("/p", testAgent, now()), Now: now}
	h := newHarnessWith(t, Options{Recorder: rec}, nil, slowCall("c1"))
	h.submit("first")
	h.waitSlowTool()
	h.send(keyEscMsg)
	h.until("cancelled turn", h.idle)

	stored, err := rec.Store.Load(rec.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := roles(stored.Messages); got != "[user assistant tool]" {
		t.Fatalf("stored roles %s", got)
	}
	resumed := newHarnessWith(t, Options{}, &agent.Conversation{Messages: agent.RepairHistory(stored.Messages)}, llmtest.TextReply("after"))
	resumed.submit("second")
	resumed.until("resumed turn", resumed.idle)
	msgs := resumed.srv.Requests()[0].Messages
	if got := roles(msgs); got != "[system user assistant tool user]" || msgs[2].ToolCalls[0].ID != msgs[3].ToolCallID {
		t.Fatalf("request after resume %s %+v", got, msgs)
	}
}

// TestShutdownSavesRunningTurn is the path after SIGTERM or SIGHUP quit the program in
// the middle of a turn, so finishTurn never ran.
func TestShutdownSavesRunningTurn(t *testing.T) {
	now := func() time.Time { return newFakeClock().Now() }
	rec := &session.Recorder{Store: session.Store{Dir: filepath.Join(t.TempDir(), "sessions")}, Session: session.New("/p", testAgent, now()), Now: now}
	h := newHarnessWith(t, Options{Recorder: rec}, nil, slowCall("c1"))
	h.submit("first")
	h.waitSlowTool()
	if err := h.m.shutdown(); err != nil {
		t.Fatal(err)
	}
	stored, err := rec.Store.Load(rec.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := roles(stored.Messages); got != "[user assistant tool]" || stored.Messages[1].ToolCalls[0].ID != stored.Messages[2].ToolCallID {
		t.Fatalf("stored %s %+v", got, stored.Messages)
	}
}

func TestSanitizedOutput(t *testing.T) {
	if got := sanitize("a\tb\nc\r"); got != "a\tb\nc" {
		t.Fatalf("sanitize %q", got)
	}
	const evil = "a\x1b]52;c;aGk=\x07b\x1b[31mc\x7fd"
	const clean = "a]52;c;aGk=b[31mcd"
	conv := &agent.Conversation{Messages: []llm.Message{{Role: llm.RoleUser, Content: evil}, {Role: llm.RoleAssistant, Content: evil}}}
	h := newHarnessWith(t, Options{Header: []string{evil}}, conv)
	h.until("header", func() bool { return len(h.printed) > 0 })
	if want := []string{clean + dim.Render(helpHint), dim.Render(recapPrefix + clean), dim.Render(clean)}; !slices.Equal(h.printed, want) || h.m.title != clean {
		t.Fatalf("printed %q title %q", h.printed, h.m.title)
	}
	s := newScript(t)
	s.emit(runP, agent.EventTextDelta, text(evil+"\n"))
	s.emit(runP, agent.EventToolFinished, call("c1", "bash", evil), took(0, false))
	s.emit(runP, agent.EventWarning, text(evil))
	end, _ := s.r.EndTurn(errors.New(evil))
	// Only the styles' own sequences may remain; an escape from the text would break the count.
	if got := plain(strings.Join(append(s.lines, end...), "\n")); strings.ContainsAny(got, "\x1b\x07\x7f") || strings.Count(got, clean) != 4 {
		t.Fatalf("lines %q", got)
	}
}

func TestSaveFailureIsAWarning(t *testing.T) {
	h := newHarnessWith(t, Options{Recorder: &fakeRecorder{err: errors.New("disk full")}}, nil, llmtest.TextReply("ok"), llmtest.TextReply("ok again"))
	h.submit("a")
	h.until("turn end", h.idle)
	h.wantPrinted(warningPrefix + saveFailed + "disk full")
	h.submit("b")
	h.until("second turn", h.idle)
	h.wantPrinted("● ok again")
}

func TestWarningEventLine(t *testing.T) {
	s := newScript(t)
	s.emit(runP, agent.EventWarning, text("config broke"))
	if fmt.Sprint(plainAll(s.lines)) != "[warning: config broke]" || len(rowTexts(s.r, s.clock.Now(), 0)) != 0 {
		t.Fatalf("lines %q", s.lines)
	}
}

type fakeRecorder struct {
	saves, resets int
	model         string
	usage         *llm.Usage
	err           error
}

func (f *fakeRecorder) Save(_ []llm.Message, _ *session.ClaudeCode, model string, usage *llm.Usage) error {
	f.saves, f.model, f.usage = f.saves+1, model, usage
	return f.err
}

func (f *fakeRecorder) Reset() (string, error) {
	f.resets++
	return "0123456789", nil
}

func TestRecapSkipsSyntheticMessage(t *testing.T) {
	msgs := []llm.Message{
		{Role: llm.RoleUser, Content: "look at a.png"},
		{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: "c1"}}},
		{Role: llm.RoleTool, ToolCallID: "c1", Content: "a.png: image/png"},
		{Role: llm.RoleUser, Synthetic: true, Content: "Image from read a.png:"},
	}
	if got := recap(msgs); len(got) != 1 || got[0] != dim.Render(recapPrefix+"look at a.png") {
		t.Fatalf("recap %q", got)
	}
}

func roles(msgs []llm.Message) string {
	out := make([]string, len(msgs))
	for i, m := range msgs {
		out[i] = m.Role
	}
	return fmt.Sprint(out)
}
