package tui

import (
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
	"github.com/agentnative-labs/agent-cli/internal/session"
)

const replayWidth = 80

func userMsg(s string) llm.Message { return llm.Message{Role: llm.RoleUser, Content: s} }

func assistantMsg(s string, calls ...llm.ToolCall) llm.Message {
	return llm.Message{Role: llm.RoleAssistant, Content: s, ToolCalls: calls}
}

func toolMsg(id string) llm.Message {
	return llm.Message{Role: llm.RoleTool, ToolCallID: id, Content: "SECRET-RESULT"}
}

// openAIConversation is two turns, the first with a bash, a read and an agent call.
func openAIConversation() []llm.Message {
	return []llm.Message{
		userMsg("list files"),
		assistantMsg("Let me look.",
			llmtest.Call("c1", "bash", `{"command":"ls"}`),
			llmtest.Call("c2", "read", `{"path":"a.go"}`),
			llmtest.Call("c3", "agent", `{"agent":"reviewer","model":"fake/m","description":"check it","prompt":"p"}`)),
		toolMsg("c1"), toolMsg("c2"), toolMsg("c3"),
		{Role: llm.RoleUser, Synthetic: true, Content: "Image from read a.png:"},
		assistantMsg("Found **two** files:\n- `a.go`\n\n```\ncode\n```"),
		userMsg("thanks"),
		assistantMsg("you are welcome"),
	}
}

// resumedHarness resumes msgs and delivers the first window size, returning the replayed lines.
func resumedHarness(t *testing.T, opts Options, msgs []llm.Message, script ...llmtest.Handler) (*harness, []string) {
	t.Helper()
	h := newHarnessWith(t, opts, &agent.Conversation{Messages: msgs}, script...)
	h.firstSize(replayWidth)
	return h, replayed(h, opts)
}

// firstSize delivers the window size, the colour profile and the background colour, which release the replay.
func (h *harness) firstSize(width int) {
	h.send(tea.WindowSizeMsg{Width: width, Height: 24})
	h.send(tea.ColorProfileMsg{Profile: colorprofile.TrueColor})
	h.send(tea.BackgroundColorMsg{Color: color.Black})
}

// replayed is what was printed after the header, without styling.
func replayed(h *harness, opts Options) []string {
	return plainUserRows(h.printed[len(opts.Header):])
}

func resumedRule(width int) string {
	const label = " " + resumedLabel + " "
	return strings.Repeat(ruleGlyph, width-len(label)-ruleTail) + label + strings.Repeat(ruleGlyph, ruleTail)
}

func TestReplayOpenAIConversation(t *testing.T) {
	_, got := resumedHarness(t, Options{}, openAIConversation())
	want := []string{
		"",
		"❯ list files",
		"● Let me look.",
		"",
		"bash      ls",
		"read      a.go",
		"agent     reviewer (fake/m): check it",
		"",
		"● Found two files:",
		"  - a.go",
		"",
		"  code",
		"",
		"❯ thanks",
		"● you are welcome",
		resumedRule(replayWidth),
	}
	if !slices.Equal(got, want) {
		t.Fatalf("replay\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if strings.Contains(strings.Join(got, "\n"), "SECRET-RESULT") {
		t.Fatal("tool result replayed")
	}
}

func TestReplayStyling(t *testing.T) {
	h, _ := resumedHarness(t, Options{}, openAIConversation())
	lines := h.printed
	if lines[1] != h.m.reducer.userLines("list files")[0] || lines[2] != replyPrefix+"Let me look." || lines[4] != styleCode.Render("bash")+"    "+dim.Render("  ls") {
		t.Fatalf("styled lines %q", lines[:5])
	}
}

func TestReplayBridgedConversation(t *testing.T) {
	msgs := []llm.Message{userMsg("q1\nmore"), assistantMsg("a1"), userMsg("q2"), assistantMsg("a2")}
	_, got := resumedHarness(t, Options{}, msgs)
	want := []string{"", "❯ q1", "  more", "● a1", "", "❯ q2", "● a2", resumedRule(replayWidth)}
	if !slices.Equal(got, want) {
		t.Fatalf("replay %q, want %q", got, want)
	}
}

func TestReplayBound(t *testing.T) {
	var msgs []llm.Message
	for i := range 150 {
		msgs = append(msgs, userMsg(fmt.Sprintf("q%d", i)), assistantMsg(fmt.Sprintf("a%d", i)))
	}
	_, got := resumedHarness(t, Options{}, msgs)
	users := 0
	for _, l := range got {
		if strings.HasPrefix(l, promptPrefix) {
			users++
		}
	}
	// 300 messages: the last 200 are 100 turns, q50 first.
	if got[0] != "100 earlier messages not shown" || got[2] != "❯ q50" || users != 100 || got[len(got)-2] != "● a149" {
		t.Fatalf("first lines %q, users %d", got[:3], users)
	}
	if _, exact := resumedHarness(t, Options{}, msgs[:replayMaxMessages]); strings.Contains(exact[0], "not shown") {
		t.Fatal("omitted line printed for exactly the bound")
	}
}

func TestReplayEmptySessionPrintsNothing(t *testing.T) {
	h := newHarnessWith(t, Options{Header: []string{"header"}}, &agent.Conversation{})
	h.send(tea.WindowSizeMsg{Width: replayWidth})
	h.send(replayWaitMsg{})
	if len(h.printed) != 1 {
		t.Fatalf("printed %q", h.printed)
	}
}

func TestReplayWithoutPrintableMessagesKeepsSeparator(t *testing.T) {
	_, got := resumedHarness(t, Options{}, []llm.Message{toolMsg("c1")})
	if !slices.Equal(got, []string{resumedRule(replayWidth)}) {
		t.Fatalf("replay %q", got)
	}
}

func TestReplayControlCharactersRemoved(t *testing.T) {
	bidi := string(rune(bidiEmbedLast))
	evil := "a\x1b]52;c;aGk=\x07b" + bidi + "c"
	controls := "\x07" + bidi
	call := llmtest.Call("c1", "bash", `{"command":"`+`x\u001b[31my`+`"}`)
	h, got := resumedHarness(t, Options{}, []llm.Message{userMsg(evil), assistantMsg(evil, call)})
	shown := strings.Join(got, "\n")
	if strings.ContainsAny(shown, controls+"\x1b") || !strings.Contains(shown, "❯ a]52;c;aGk=bc") || !strings.Contains(shown, "bash      x[31my") {
		t.Fatalf("replay %q", got)
	}
	if strings.ContainsAny(strings.Join(h.printed, ""), controls) {
		t.Fatalf("raw printed %q", h.printed)
	}
}

func TestReplayWrapsToWidth(t *testing.T) {
	msgs := []llm.Message{userMsg("hi"), assistantMsg("alpha beta gamma delta epsilon")}
	h := newHarnessWith(t, Options{}, &agent.Conversation{Messages: msgs})
	h.firstSize(20)
	want := []string{"", "❯ hi", "● alpha beta gamma", "  delta epsilon", resumedRule(20)}
	if got := replayed(h, Options{}); !slices.Equal(got, want) {
		t.Fatalf("replay %q, want %q", got, want)
	}
}

func TestReplayWithoutSizeIsUnwrapped(t *testing.T) {
	long := strings.Repeat("word ", 40) + "end"
	h := newHarnessWith(t, Options{Header: []string{"header"}}, &agent.Conversation{Messages: []llm.Message{userMsg("hi"), assistantMsg(long)}})
	if len(h.printed) != 0 {
		t.Fatalf("printed before a size or the wait ended: %q", h.printed)
	}
	if msg := replayWait()(); msg != (replayWaitMsg{}) {
		t.Fatalf("wait command returned %T", msg)
	}
	h.send(replayWaitMsg{})
	got := replayed(h, Options{Header: []string{"header"}})
	if got[2] != "● "+long || got[3] != resumedRule(defaultWidth) {
		t.Fatalf("replay %q", got)
	}
	// A late size changes nothing and prints nothing more.
	n := len(h.printed)
	h.send(tea.WindowSizeMsg{Width: 20})
	if len(h.printed) != n {
		t.Fatalf("replay printed twice: %q", h.printed[n:])
	}
}

func TestReplayLeavesConversationRequestsAndSessionUntouched(t *testing.T) {
	now := newFakeClock().Now
	rec := &session.Recorder{Store: session.Store{Dir: filepath.Join(t.TempDir(), "sessions")}, Session: session.New("/p", testAgent, now()), Now: now}
	rec.Session.Messages = openAIConversation()
	if err := rec.Store.Save(rec.Session); err != nil {
		t.Fatal(err)
	}
	read := func() []byte {
		files, err := os.ReadDir(rec.Store.Dir)
		if err != nil || len(files) != 1 {
			t.Fatalf("session dir %v %v", files, err)
		}
		data, err := os.ReadFile(filepath.Join(rec.Store.Dir, files[0].Name()))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	before := read()
	stored := slices.Clone(rec.Session.Messages)
	opts := Options{Recorder: rec, Meter: Meter{Usage: &llm.Usage{PromptTokens: 50, CompletionTokens: 10}, Window: 1000}}
	h, _ := resumedHarness(t, opts, stored, llmtest.TextReply("later answer"))
	title := h.m.title
	if len(h.srv.Requests()) != 0 || !slices.EqualFunc(h.m.params.Conversation.Messages, stored, func(a, b llm.Message) bool { return a.Content == b.Content && a.Role == b.Role }) {
		t.Fatal("replay made a request or changed the conversation")
	}
	if title != "list files" || !strings.Contains(h.m.View().Content, "ctx 6% 60/1.0k") {
		t.Fatalf("title %q or meter changed:\n%s", title, h.m.View().Content)
	}
	if string(read()) != string(before) {
		t.Fatal("session file changed")
	}
	h.submit("next")
	h.until("turn end", h.idle)
	msgs := h.srv.Requests()[0].Messages
	if len(msgs) != len(stored)+2 || msgs[1].Content != "list files" || msgs[len(msgs)-1].Content != "next" {
		t.Fatalf("request after replay has %d messages: %+v", len(msgs), msgs)
	}
}

func TestInitialPromptFollowsReplay(t *testing.T) {
	conv := []llm.Message{userMsg("earlier question"), assistantMsg("earlier answer")}
	opts := Options{Header: []string{"header"}, Prompt: "next"}
	h := newHarnessWith(t, opts, &agent.Conversation{Messages: conv}, llmtest.TextReply("later"))
	h.submit("typed too early")
	if len(h.srv.Requests()) != 0 || h.m.running || h.m.input.Value() != "typed too early" {
		t.Fatal("a message was sent before the replay")
	}
	h.firstSize(replayWidth)
	h.until("turn end", func() bool { return len(h.srv.Requests()) == 1 && h.idle() })
	msgs := h.srv.Requests()[0].Messages
	if len(msgs) != 4 || msgs[3].Content != "next" {
		t.Fatalf("request %+v", msgs)
	}
	got := plainUserRows(h.printed)
	sep, prompt := slices.Index(got, resumedRule(replayWidth)), slices.Index(got, "❯ next")
	if sep < 0 || prompt < sep || slices.Index(got, "● earlier answer") > sep {
		t.Fatalf("printed %q", got)
	}
}
