package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/agentnative-labs/agent-cli/internal/agent"
)

// openFullWithTask is openFull for an explorer whose run_started carries the task text.
func openFullWithTask(t *testing.T, width, height int, task string) *harness {
	t.Helper()
	h := runningHarness(t)
	h.send(tea.WindowSizeMsg{Width: width, Height: height})
	h.m.params.Sink(event(subA, "p", "explorer", agent.EventRunStarted, func(e *agent.Event) { e.Model, e.Label, e.Prompt = "fast", "scan files", task }))
	h.send(tickMsg{turn: h.m.turn})
	h.send(keyDownMsg)
	h.send(keyEnterMsg)
	if !h.m.full.on() {
		t.Fatal("enter did not open the full-screen view")
	}
	h.acked()
	return h
}

// body is the viewport rows of the view, without the header and footer.
func body(h *harness) []string {
	lines := viewLines(h)
	return lines[1 : len(lines)-1]
}

func TestFullScreenShowsTaskBeforeLog(t *testing.T) {
	h := openFullWithTask(t, 80, 24, "find the bug\nin parser.go\n\nthen report")
	h.say("first", "second")
	want := []string{"❯ find the bug", "  in parser.go", "", "  then report", "", "first", "second"}
	if got := body(h)[:len(want)]; !slices.Equal(got, want) {
		t.Fatalf("content %q, want %q", got, want)
	}
}

func TestFullScreenTaskSurvivesLogCap(t *testing.T) {
	h := openFullWithTask(t, 80, 24, "the task")
	h.say(numbered(activityLogMax + 50)...)
	h.send(tea.KeyPressMsg{Code: tea.KeyHome})
	if got := body(h)[0]; got != "❯ the task" {
		t.Fatalf("first row %q", got)
	}
	if lines, _ := h.m.reducer.find(subA).log.tail(activityLogMax + 50); len(lines) != activityLogMax {
		t.Fatalf("log holds %d lines, want %d", len(lines), activityLogMax)
	}
}

func TestFullScreenTaskControlCharacters(t *testing.T) {
	h := openFullWithTask(t, 80, 24, "do\x1b[31m this\x07 now")
	if got := body(h)[0]; got != "❯ do[31m this now" {
		t.Fatalf("first row %q", got)
	}
	if strings.ContainsAny(h.m.View().Content, "\x07") {
		t.Fatal("bell reached the view")
	}
}

func TestFullScreenTaskRewrapsOnResize(t *testing.T) {
	task := strings.Repeat("word ", 12)
	h := openFullWithTask(t, 80, 24, task)
	if got := body(h)[1]; got != "" {
		t.Fatalf("at width 80 the block should be one row, row 2 is %q", got)
	}
	h.send(tea.WindowSizeMsg{Width: 30, Height: 24})
	rows := body(h)
	for i, row := range rows[:3] {
		if row == "" || len([]rune(row)) > 30 {
			t.Fatalf("row %d %q does not fit width 30", i, row)
		}
	}
	if !strings.HasPrefix(rows[0], "❯ word") || !strings.HasPrefix(rows[1], "  word") {
		t.Fatalf("rows %q", rows[:3])
	}
}

// cappedWithTask opens a view with a task block of taskRows rows and a full log, scrolled to the given offset.
func cappedWithTask(t *testing.T, taskRows, offset int) *harness {
	t.Helper()
	task := strings.Join(slices.Collect(func(yield func(string) bool) {
		for i := range taskRows {
			if !yield(fmt.Sprintf("t%d", i)) {
				return
			}
		}
	}), "\n")
	h := openFullWithTask(t, 80, 12, task)
	h.say(numbered(activityLogMax)...)
	h.send(tea.KeyPressMsg{Code: tea.KeyHome})
	for range offset {
		h.send(keyDownMsg)
	}
	if h.m.full.vp.YOffset() != offset {
		t.Fatalf("offset %d, want %d", h.m.full.vp.YOffset(), offset)
	}
	return h
}

func sayMore(h *harness, n int) {
	lines := make([]string, n)
	for i := range lines {
		lines[i] = fmt.Sprintf("more %d", i)
	}
	h.say(lines...)
}

// The task block does not move when the log drops lines, so a top row inside it must stay.
func TestFullScreenHoldsTaskPositionAtTheCap(t *testing.T) {
	h := cappedWithTask(t, 30, 10)
	if got := body(h)[0]; got != "  t10" {
		t.Fatalf("first row %q before the drop", got)
	}
	sayMore(h, 5)
	if got := body(h)[0]; got != "  t10" || h.m.full.vp.YOffset() != 10 {
		t.Fatalf("first row %q at offset %d after the drop", got, h.m.full.vp.YOffset())
	}
}

func TestFullScreenHoldsLogPositionBehindTask(t *testing.T) {
	// 30 task rows and the blank line put the log at row 31.
	h := cappedWithTask(t, 30, 31+20)
	if got := body(h)[0]; got != "line 20" {
		t.Fatalf("first row %q before the drop", got)
	}
	sayMore(h, 5)
	if got := body(h)[0]; got != "line 20" {
		t.Fatalf("first row %q after the drop", got)
	}
}

func TestFullScreenStopsAtFirstLogRowBehindTask(t *testing.T) {
	h := cappedWithTask(t, 30, 31+3)
	sayMore(h, 10)
	if got := body(h)[0]; got != "line 10" || h.m.full.vp.YOffset() != 31 {
		t.Fatalf("first row %q at offset %d, want line 10 at 31", got, h.m.full.vp.YOffset())
	}
}

func TestFullScreenWithoutTaskShowsLogOnly(t *testing.T) {
	h := openFull(t, 80, 24)
	h.say("only", "log")
	if got := body(h)[:2]; !slices.Equal(got, []string{"only", "log"}) {
		t.Fatalf("content %q", got)
	}
}
