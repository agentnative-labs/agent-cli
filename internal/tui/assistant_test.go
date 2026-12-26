package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/agent"
)

// say streams text from the primary.
func (s *script) say(chunks ...string) {
	for _, c := range chunks {
		s.emit(runP, agent.EventTextDelta, text(c))
	}
}

// tool runs one finished tool call of the primary.
func (s *script) tool(summary string, failed bool) {
	s.emit(runP, agent.EventToolStarted, call("t", "bash", summary))
	s.emit(runP, agent.EventToolFinished, call("t", "bash", summary), took(time.Second, failed))
}

// out ends the message and the turn and returns the plain scrollback lines so far.
func (s *script) out() []string {
	end, _ := s.r.EndTurn(nil)
	return plainAll(append(s.lines, end...))
}

func wantLines(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("lines %q\nwant  %q", got, want)
	}
	for i := 1; i < len(got); i++ {
		if got[i] == "" && got[i-1] == "" {
			t.Fatalf("two blank lines in a row: %q", got)
		}
	}
}

func TestMessageMarkerAndAlignment(t *testing.T) {
	s := newScript(t)
	s.say("first\nsecond\n\nfourth")
	wantLines(t, s.out(), "● first", "  second", "", "  fourth")
}

func TestMessageChunkedEqualsWhole(t *testing.T) {
	const doc = "# Title\nsome **bold** and `code`\n```go\n  x := 1 // **no**\n\n```\n\n- item\ndone"
	whole := newScript(t)
	whole.say(doc)
	whole.out()

	chunked := newScript(t)
	for _, r := range doc {
		chunked.say(string(r))
	}
	chunked.out()
	if !slices.Equal(whole.lines, chunked.lines) {
		t.Fatalf("chunked %q\nwhole   %q", chunked.lines, whole.lines)
	}
}

func TestSpacingBetweenBlocks(t *testing.T) {
	s := newScript(t)
	s.tool("one", false)
	s.tool("two", false)
	s.say("answer\n")
	s.tool("three", false)
	s.say("again")
	s.tool("four", true)
	wantLines(t, s.out(),
		"bash      one  1.0s", "bash      two  1.0s",
		"", "● answer",
		"", "bash      three  1.0s",
		"", "● again",
		"", "bash      four  1.0s (error)")
}

func TestSpacingBlankLinesOfTheModel(t *testing.T) {
	s := newScript(t)
	s.tool("one", false)
	s.say("\n\nhello\n\n\nworld\n\n\n")
	s.tool("two", false)
	s.say("\n  \nlast\n\n")
	// A run of blank lines inside the text commits as one; those at its edges are not doubled by the spacing rule.
	wantLines(t, s.out(), "bash      one  1.0s", "", "● hello", "", "  world", "", "bash      two  1.0s", "", "● last")
}

func TestSpacingSubagentFinishLines(t *testing.T) {
	s := newScript(t)
	s.say("plan\n")
	s.emit(runP, agent.EventToolStarted, call("c1", "agent", "explorer: scan"))
	s.emit(runA, agent.EventRunStarted)
	s.emit(runA, agent.EventRunFinished, took(time.Second, false))
	s.emit(runP, agent.EventToolFinished, call("c1", "agent", "explorer: scan"), took(2*time.Second, false))
	s.say("done")
	wantLines(t, s.out(),
		"● plan", "",
		"✓ explorer · 1.0s · 0 tokens · 0 tools",
		"", "● done")
}

func TestFenceStateEndsWithTheMessage(t *testing.T) {
	s := newScript(t)
	s.say("intro\n```go\n  **x**\n\n  # y\n```\nout **b**\n")
	s.say("```\nunclosed")
	s.tool("t", false)
	s.say("**after**\n")
	wantLines(t, s.out(), "● intro", "    **x**", "", "    # y", "  out b", "  unclosed", "", "bash      t  1.0s", "", "● after")
	last := s.lines[len(s.lines)-1]
	if last != replyPrefix+styleBold.Render("after") {
		t.Fatalf("markdown lost after an unclosed fence: %q", last)
	}
}

func TestTailMatchesCommittedLayout(t *testing.T) {
	s := newScript(t)
	s.say("par")
	if got := plain(s.r.TailView(80)); got != "● par" {
		t.Fatalf("first tail %q", got)
	}
	s.say("t **b**\nsec")
	if got := plain(s.r.TailView(80)); got != "  sec" {
		t.Fatalf("later tail %q", got)
	}
	s.say("ond **bo")
	if got := plain(s.r.TailView(80)); got != "  second **bo" {
		t.Fatalf("unbalanced tail %q", got)
	}
	s.say("ld**")
	if got := s.r.TailView(80); got != replyIndent+"second "+styleBold.Render("bold") {
		t.Fatalf("tail %q", got)
	}
	s.say("\n```\n")
	if got := s.r.TailView(80); got != "" {
		t.Fatalf("fence line shown in the tail: %q", got)
	}
	s.say("code line")
	if got := s.r.TailView(80); got != replyIndent+styleCode.Render("code line") {
		t.Fatalf("code tail %q", got)
	}
}

func TestTailWrapKeepsIndent(t *testing.T) {
	s := newScript(t)
	s.say("aaaaaaaa bbbb")
	lines := strings.Split(plain(s.r.TailView(10)), "\n")
	if !slices.Equal(lines, []string{"● aaaaaaaa", "  bbbb"}) {
		t.Fatalf("wrapped tail %q", lines)
	}
}

func TestQuoteLoneMarkerIsBlankRow(t *testing.T) {
	s := newScript(t)
	s.say("> one\n>\n> two\n> \n>\n> three")
	wantLines(t, s.out(), "● one", "", "  two", "", "  three")
}

func TestQuoteWhitespaceOnlyLinesAreBlankRows(t *testing.T) {
	s := newScript(t)
	s.say("> a\n>  \n>\t\n> b\n>  ")
	wantLines(t, s.out(), "● a", "", "  b")
}

func TestQuoteWrapsFaintWithoutMarker(t *testing.T) {
	s := newScript(t)
	s.r.width = 12
	s.say("> aaaa bbbb cccc dddd eeee\n")
	rows := s.lines
	if len(rows) < 3 {
		t.Fatalf("quote did not wrap: %q", rows)
	}
	for _, row := range rows {
		body := strings.TrimLeft(plain(row), "● ")
		if strings.HasPrefix(body, ">") || !strings.Contains(row, styleFaint.Render(body)) {
			t.Errorf("row %q is not faint or keeps the marker", row)
		}
	}
}

func TestQuoteTailAgreesWithCommit(t *testing.T) {
	s := newScript(t)
	s.say("> par")
	if got := plain(s.r.TailView(80)); got != "● par" {
		t.Fatalf("tail %q", got)
	}
	s.say("\n>")
	if got := s.r.TailView(80); got != "" {
		t.Fatalf("lone marker shown in the tail: %q", got)
	}
}

func TestToolAndFinishLineStyles(t *testing.T) {
	s := newScript(t)
	s.tool("ok", false)
	s.tool("bad", true)
	s.emit(runA, agent.EventRunStarted)
	s.emit(runA, agent.EventRunFinished, took(time.Second, true))
	s.emit(runB, agent.EventRunStarted)
	s.emit(runB, agent.EventRunFinished, took(time.Second, false))
	want := []string{
		styleCode.Render("bash") + "    " + dim.Render("  ok  1.0s"),
		styleCode.Render("bash") + "    " + dim.Render("  bad  1.0s") + styleError.Render(errorMarker),
		dim.Render("✗ ") + styleAccent.Render("explorer") + dim.Render(" · 1.0s · 0 tokens · 0 tools") + styleError.Render(errorMarker),
		dim.Render("✓ ") + styleAccent.Render("reviewer") + dim.Render(" · 1.0s · 0 tokens · 0 tools"),
	}
	if !slices.Equal(s.lines, want) {
		t.Fatalf("lines %q\nwant  %q", s.lines, want)
	}
}

func TestUserWarningAndErrorStyles(t *testing.T) {
	want := []string{styleBold.Render(promptPrefix + "hi"), styleBold.Render("  there"), ""}
	if got := newScript(t).r.userLines("hi\nthere\n"); !slices.Equal(got, want) {
		t.Fatalf("user lines %q", got)
	}
	s := newScript(t)
	s.emit(runP, agent.EventWarning, text("careful"))
	if s.lines[0] != styleWarning.Render("warning: careful") {
		t.Fatalf("warning %q", s.lines)
	}
	end, _ := s.r.EndTurn(errors.New("boom"))
	if end[0] != styleError.Render("error: boom") {
		t.Fatalf("error line %q", end)
	}
}

func TestSubagentTextUsesMarkdown(t *testing.T) {
	s := newScript(t)
	s.emit(runA, agent.EventRunStarted)
	s.emit(runA, agent.EventTextDelta, text("**b** and `c`\n```\n**raw**\n```\npart **x**"))
	got := s.detail(runA, 10)
	want := []string{
		styleBold.Render("b") + " and " + styleCode.Render("c"),
		styleCode.Render("**raw**"),
		"part " + styleBold.Render("x"),
	}
	if !slices.Equal(got, want) {
		t.Fatalf("detail %q\nwant   %q", got, want)
	}
}

func TestAgentRowStyled(t *testing.T) {
	s := newScript(t)
	s.emit(runP, agent.EventRunStarted)
	s.emit(runA, agent.EventRunStarted)
	for _, width := range []int{0, 100, 30} {
		for _, row := range s.r.Rows(s.clock.Now(), width) {
			if plain(row.styled()) != row.plain() {
				t.Errorf("width %d: styling changed the text: %q vs %q", width, plain(row.styled()), row.plain())
			}
		}
	}
	row := s.r.Rows(s.clock.Now(), 100)[1]
	if !strings.Contains(row.styled(), styleAccent.Render("explorer")) || !strings.HasSuffix(row.styled(), dim.Render("0s · 0")) {
		t.Fatalf("row %q", row.styled())
	}
}

// A rendered turn as it appears in the scrollback, styling removed.
func TestRenderedTurnExample(t *testing.T) {
	s := newScript(t)
	s.lines = append(s.lines, plainUserRows(s.r.userLines("how does it work?"))...)
	s.emit(runP, agent.EventToolStarted, call("c1", "agent", "explorer: scan the module"))
	s.emit(runA, agent.EventRunStarted, label("scan the module"))
	s.emit(runA, agent.EventRunFinished, took(9500*time.Millisecond, false))
	s.emit(runP, agent.EventToolFinished, call("c1", "agent", "explorer: scan the module"), took(10*time.Second, false))
	s.tool("go test ./...", false)
	s.say("# Result\nIt is **fast** and uses `Run`.\n```go\nRun(ctx) // **raw**\n```\nDone.\n")
	wantLines(t, s.out(),
		"❯ how does it work?",
		"✓ explorer · scan the module · 9.5s · 0 tokens · 0 tools",
		"bash      go test ./...  1.0s",
		"",
		"● Result",
		"  It is fast and uses Run.",
		"  Run(ctx) // **raw**",
		"  Done.")
}
