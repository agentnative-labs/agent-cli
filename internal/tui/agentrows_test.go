package tui

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/agentnative-labs/agent-cli/internal/agent"
)

func model(s string) func(*agent.Event) { return func(e *agent.Event) { e.Model = s } }

// rowScript has a primary and one running subagent that reads a file.
func rowScript(t *testing.T) *script {
	t.Helper()
	s := newScript(t)
	s.emit(runP, agent.EventRunStarted, model("sonnet"))
	s.emit(runA, agent.EventRunStarted, model("fast"), label("map the auth flow"))
	s.clock.advance(22800 * time.Millisecond)
	s.emit(runA, agent.EventToolStarted, call("a1", "read", "internal/auth/handler.go"))
	s.emit(runA, agent.EventUsage, tokens(51_900))
	s.clock.advance(3200 * time.Millisecond)
	return s
}

func TestRowsPrimaryAndRunningSubagent(t *testing.T) {
	s := rowScript(t)
	s.status(0,
		"● main · sonnet  waiting for model  26.0s  26s · 0",
		"○ explorer · fast  map the auth flow  Reading handler.go  3.2s  26s · 51.9k",
	)
}

func TestRowsFinishedAndFailedKeepLabelDropActivity(t *testing.T) {
	s := rowScript(t)
	s.emit(runB, agent.EventRunStarted, model("openrouter/x/y"), label("check errors"))
	s.emit(runA, agent.EventToolFinished, call("a1", "read", "internal/auth/handler.go"), took(time.Second, false))
	s.emit(runA, agent.EventRunFinished, took(26*time.Second, false))
	s.emit(runB, agent.EventRunFinished, took(time.Second, true))
	rows := s.r.Rows(s.clock.Now(), 0)
	if !rows[1].done || !rows[2].done || rows[0].done {
		t.Fatalf("done flags: %+v", rows)
	}
	s.status(0,
		"● main · sonnet  waiting for model  26.0s  26s · 0",
		"✓ explorer · fast  map the auth flow  26s · 51.9k",
		"✗ reviewer · openrouter/x/y  check errors  1s · 0",
	)
}

func TestRowsWithoutModelOrLabel(t *testing.T) {
	s := newScript(t)
	s.emit(runP, agent.EventRunStarted)
	s.emit(runA, agent.EventRunStarted)
	s.status(0, "● main  waiting for model  0.0s  0s · 0", "○ explorer  waiting for model  0.0s  0s · 0")
}

// padded joins a left part and the right-aligned totals with gap spaces between them.
func padded(left string, gap int, right string) string {
	return left + strings.Repeat(" ", gap) + right
}

func TestRowFittingOrder(t *testing.T) {
	const (
		head  = "○ explorer · fast"
		label = "  map the auth flow"
		right = "26s · 51.9k"
	)
	s := rowScript(t)
	for _, tc := range []struct {
		width int
		want  string
	}{
		{75, padded(head+label+"  Reading handler.go  3.2s", 2, right)},
		{70, padded(head+label+"  Reading handl  3.2s", 2, right)},
		// Trimming would leave the bare verb "Reading", narrower than minActivity, so it is dropped whole.
		{65, padded(head+label, 18, right)},
		{64, padded(head+label, 17, right)},
		{49, padded(head+label, 2, right)},
		// Then the label is truncated.
		{45, padded(head+"  map the auth", 3, right)},
		{41, padded(head+"  map the a", 2, right)},
		// Then it is dropped whole.
		{39, padded(head, 11, right)},
		{30, padded(head, 2, right)},
		// Then the right-aligned part goes; marker, name and model stay.
		{29, head},
		{17, head},
		// Only a terminal narrower than the head cuts into it.
		{10, "○ explorer"},
	} {
		got := rowTexts(s.r, s.clock.Now(), tc.width)[1]
		if got != tc.want {
			t.Errorf("width %d:\n got %q\nwant %q", tc.width, got, tc.want)
		}
		if w := lipgloss.Width(got); w > tc.width {
			t.Errorf("width %d: row is %d wide", tc.width, w)
		}
	}
}

func TestRowFittingKeepsPrimaryHeadAndDropsRightLast(t *testing.T) {
	s := rowScript(t)
	// "● main · sonnet" is 15 wide; with the totals "26s · 0" it needs 24.
	for width, want := range map[int]string{
		24: padded("● main · sonnet", 2, "26s · 0"),
		23: "● main · sonnet",
	} {
		if got := rowTexts(s.r, s.clock.Now(), width)[0]; got != want {
			t.Errorf("width %d: %q, want %q", width, got, want)
		}
	}
}

func TestRowsSeveralParallelToolsKeepPerToolLines(t *testing.T) {
	s := rowScript(t)
	s.emit(runA, agent.EventToolStarted, call("a2", "bash", "go test ./..."))
	s.emit(runA, agent.EventToolStarted, call("a3", "agent", "worker: fix the test"))
	got := rowTexts(s.r, s.clock.Now(), 0)
	want := []string{
		"○ explorer · fast  map the auth flow  3 tools  3.2s  26s · 51.9k",
		"  Reading handler.go  3.2s",
		"  Running go test ./...  0.0s",
		"  Delegating to worker: fix the test  0.0s",
	}
	if strings.Join(got[1:], "\n") != strings.Join(want, "\n") {
		t.Fatalf("rows:\n%s", strings.Join(got, "\n"))
	}
}

func TestRowStylingKeepsPlainText(t *testing.T) {
	s := rowScript(t)
	s.emit(runB, agent.EventRunStarted, label("check"))
	s.emit(runB, agent.EventRunFinished, took(time.Second, false))
	for _, width := range []int{0, 100, 40, 12} {
		for _, row := range s.r.Rows(s.clock.Now(), width) {
			if plain(row.styled()) != row.plain() {
				t.Errorf("width %d: %q vs %q", width, plain(row.styled()), row.plain())
			}
		}
	}
	rows := s.r.Rows(s.clock.Now(), 100)
	if !strings.Contains(rows[1].styled(), styleAccent.Render("explorer")) {
		t.Errorf("running name not accent: %q", rows[1].styled())
	}
	if !strings.Contains(rows[2].styled(), styleAccentFaint.Render("reviewer")) || !strings.HasPrefix(rows[2].styled(), dim.Render(markerDone+" ")) {
		t.Errorf("finished row not faint: %q", rows[2].styled())
	}
}

// reverseVideo matches an SGR sequence that turns reverse video on.
var reverseVideo = regexp.MustCompile("\x1b\\[(?:[0-9;]*;)?7(?:;[0-9;]*)?m")

func TestSelectionGutterOnlyWhenFocusedAndSelected(t *testing.T) {
	h := runningHarness(t)
	marked := func() []string {
		var out []string
		for _, line := range h.m.listLines() {
			if strings.HasPrefix(line, styleAccent.Render(promptGlyph)+" ") {
				out = append(out, plain(line))
			}
		}
		return out
	}
	if got := marked(); len(got) != 0 {
		t.Fatalf("gutter with focus in the input: %q", got)
	}
	h.send(keyDownMsg)
	if got := marked(); len(got) != 1 || !strings.HasPrefix(got[0], "❯ ○ explorer") {
		t.Fatalf("gutter after entering the list: %q", got)
	}
	h.send(keyDownMsg)
	if got := marked(); len(got) != 1 || !strings.HasPrefix(got[0], "❯ ○ reviewer") {
		t.Fatalf("gutter after moving down: %q", got)
	}
	for _, line := range h.m.listLines() {
		if !strings.HasPrefix(plain(line), promptPrefix) && !strings.HasPrefix(plain(line), promptIndent) && !strings.HasPrefix(plain(line), "↑") {
			t.Errorf("row without a two column gutter: %q", plain(line))
		}
	}
	h.send(keyUpMsg)
	h.send(keyUpMsg)
	if got := marked(); len(got) != 0 {
		t.Fatalf("gutter after leaving the list: %q", got)
	}
}

func TestListHasNoReverseVideo(t *testing.T) {
	h := openFull(t, 100, 30)
	h.say("one", "two")
	if raw := h.m.View().Content; reverseVideo.MatchString(raw) || strings.Contains(raw, "\x1b[7m") {
		t.Fatalf("reverse video in the view:\n%q", raw)
	}
}
