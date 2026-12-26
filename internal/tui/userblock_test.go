package tui

import (
	"image/color"
	"regexp"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/llmtest"
)

const (
	darkBgSeq  = "48;5;236"
	lightBgSeq = "48;5;254"
	blockWidth = 10
	// bgQuery is the terminal background colour request Init sends (OSC 11, BEL terminated).
	bgQuery = "\x1b]11;?\a"
)

func sizedReducer(t *testing.T, width int) *Reducer {
	r := newScript(t).r
	r.width = width
	return r
}

func TestUserLinesArePaddedToTheWidth(t *testing.T) {
	cases := map[string]struct {
		text string
		rows int
	}{
		"short":      {"hi", 1},
		"empty line": {"one\n\ntwo", 3},
		"wide":       {"日本語", 1},
		"long":       {"alpha beta gamma delta", 4},
	}
	for name, tc := range cases {
		lines := sizedReducer(t, blockWidth).userLines(tc.text)
		if len(lines) != tc.rows {
			t.Errorf("%s: %d rows %q, want %d", name, len(lines), plainAll(lines), tc.rows)
		}
		for _, l := range lines {
			if w := lipgloss.Width(plain(l)); w != blockWidth || !strings.Contains(l, darkBgSeq) {
				t.Errorf("%s: row %q is %d cells wide or lacks the background", name, plain(l), w)
			}
		}
	}
}

func TestUserLinesWithoutWidthAreNotPaddedOrWrapped(t *testing.T) {
	long := strings.Repeat("word ", 30)
	got := sizedReducer(t, 0).userLines(long + "\n\nx")
	want := []string{styleBold.Render(promptPrefix + long), "", styleBold.Render("  x")}
	if strings.Join(got, "|") != strings.Join(want, "|") || strings.Contains(strings.Join(got, ""), "48;") {
		t.Fatalf("lines %q", got)
	}
}

func TestBackgroundAnswerSelectsTheBlockColour(t *testing.T) {
	h := newHarness(t)
	h.send(tea.WindowSizeMsg{Width: blockWidth, Height: 24})
	if got := h.m.reducer.userLines("a")[0]; !strings.Contains(got, darkBgSeq) {
		t.Fatalf("no answer: %q", got)
	}
	h.send(tea.BackgroundColorMsg{Color: color.White})
	if got := h.m.reducer.userLines("a")[0]; !strings.Contains(got, lightBgSeq) {
		t.Fatalf("light: %q", got)
	}
	h.send(tea.BackgroundColorMsg{Color: color.Black})
	if got := h.m.reducer.userLines("a")[0]; !strings.Contains(got, darkBgSeq) {
		t.Fatalf("dark: %q", got)
	}
}

func TestNoColourUserLinesAreBarePlainText(t *testing.T) {
	h := newHarness(t)
	h.send(tea.ColorProfileMsg{Profile: colorprofile.NoTTY})
	h.m.reducer.width = blockWidth
	before := len(h.printed)
	h.m.printLines(h.m.reducer.userLines("one\n\ntwo"))
	got := h.printed[before:]
	for _, l := range got {
		if strings.Contains(l, esc) || l != strings.TrimRight(l, " ") {
			t.Fatalf("escape or trailing space in %q", got)
		}
	}
	if strings.Join(got, "\n") != "❯ one\n\n  two" {
		t.Fatalf("printed %q", got)
	}
}

// Without colour there is no block: no background, no padding, and no space around a reset sequence.
func TestUserLinesWithoutColourHaveNoBlock(t *testing.T) {
	spaceAroundReset := regexp.MustCompile(` \x1b\[m|\x1b\[m `)
	for _, profile := range []colorprofile.Profile{colorprofile.NoTTY, colorprofile.ASCII} {
		h := newHarness(t)
		h.send(tea.WindowSizeMsg{Width: blockWidth, Height: 24})
		h.send(tea.ColorProfileMsg{Profile: profile})
		before := len(h.printed)
		h.m.printLines(h.m.reducer.userLines("one\n\ntwo"))
		got := h.printed[before:]
		for _, l := range got {
			if strings.Contains(l, "48;") || spaceAroundReset.MatchString(l) || plain(l) != strings.TrimRight(plain(l), " ") {
				t.Errorf("%v: background or padding in %q", profile, got)
			}
		}
		if text := strings.Join(plainAll(got), "\n"); text != "❯ one\n\n  two" {
			t.Errorf("%v: printed %q", profile, text)
		}
	}
}

// A block row of the prompt plus one cell of text is the narrowest that fits; below it the terminal wraps.
func TestUserLinesOnVeryNarrowTerminals(t *testing.T) {
	const text = "hello world"
	for width := 1; width < minBlockWidth; width++ {
		got := sizedReducer(t, width).userLines(text)
		if len(got) != 1 || strings.Contains(got[0], "48;") || plain(got[0]) != promptPrefix+text {
			t.Errorf("width %d: %q", width, got)
		}
	}
	rows := sizedReducer(t, minBlockWidth).userLines(text)
	if len(rows) < 2 {
		t.Fatalf("width %d: %q", minBlockWidth, rows)
	}
	for _, row := range rows {
		if w := lipgloss.Width(plain(row)); w != minBlockWidth || !strings.Contains(row, darkBgSeq) {
			t.Errorf("row %q is %d cells wide or lacks the background", plain(row), w)
		}
	}
}

func TestUserLinesExpandTabsToStops(t *testing.T) {
	rows := sizedReducer(t, blockWidth).userLines("\t\tab\tc")
	if len(rows) != 2 {
		t.Fatalf("rows %q", plainAll(rows))
	}
	for _, row := range rows {
		if w := lipgloss.Width(plain(row)); w != blockWidth || strings.Contains(row, "\t") {
			t.Errorf("row %q is %d cells wide", plain(row), w)
		}
	}
	if got := plain(sizedReducer(t, 0).userLines("a\tb\n日\tx")[0]); got != promptPrefix+"a   b" {
		t.Errorf("tab stop %q", got)
	}
	if got := plain(sizedReducer(t, 0).userLines("日\tx")[0]); got != promptPrefix+"日  x" {
		t.Errorf("wide rune tab stop %q", got)
	}
}

func TestTabsStayInTheRequest(t *testing.T) {
	const prompt = "a\tb"
	h := newHarnessWith(t, Options{Prompt: prompt}, nil, llmtest.TextReply("ok"))
	h.firstSize(blockWidth)
	h.until("turn end", func() bool { return len(h.srv.Requests()) == 1 && h.idle() })
	msgs := h.srv.Requests()[0].Messages
	if got := msgs[len(msgs)-1].Content; got != prompt {
		t.Fatalf("sent %q", got)
	}
	if shown := plainUserRows(h.printed); !slices.Contains(shown, promptPrefix+"a   b") {
		t.Fatalf("printed %q", shown)
	}
}

func TestPromptGlyphIsOneCellAndWidthsFollowIt(t *testing.T) {
	if w := lipgloss.Width(promptGlyph); w != 1 {
		t.Fatalf("%q is %d cells wide, want 1", promptGlyph, w)
	}
	if want := lipgloss.Width(promptGlyph) + lipgloss.Width(" "); promptWidth != want || lipgloss.Width(promptIndent) != promptWidth {
		t.Fatalf("promptWidth %d, indent %q", promptWidth, promptIndent)
	}
	rows := sizedReducer(t, blockWidth).userLines("one\ntwo")
	for _, row := range rows {
		if got := lipgloss.Width(row); got != blockWidth {
			t.Errorf("row %q is %d cells, want %d", row, got, blockWidth)
		}
	}
}

func TestMarkerAndInputGlyphStyles(t *testing.T) {
	if want := styleMarker.Render(markerPrimary) + " "; replyPrefix != want || !strings.Contains(replyPrefix, "92m") {
		t.Fatalf("assistant marker %q", replyPrefix)
	}
	h := newHarness(t)
	styles := h.m.input.Styles()
	if styles.Focused.Prompt.GetForeground() != (lipgloss.NoColor{}) || styles.Blurred.Prompt.GetForeground() != (lipgloss.NoColor{}) {
		t.Fatal("the input glyph has a foreground colour")
	}
	if !styles.Focused.Prompt.GetBold() {
		t.Fatal("the input glyph is not bold")
	}
}

func TestReplayedUserMessagesUseTheBlock(t *testing.T) {
	msgs := []llm.Message{userMsg("hi"), assistantMsg("yo")}
	size := tea.WindowSizeMsg{Width: blockWidth, Height: 24}
	profile := tea.ColorProfileMsg{Profile: colorprofile.TrueColor}
	dark := tea.BackgroundColorMsg{Color: color.Black}
	light := tea.BackgroundColorMsg{Color: color.White}
	cases := map[string]struct {
		order []tea.Msg
		seq   string
	}{
		"background first": {[]tea.Msg{light, size, profile}, lightBgSeq},
		"background last":  {[]tea.Msg{size, profile, light}, lightBgSeq},
		"dark in between":  {[]tea.Msg{size, dark, profile}, darkBgSeq},
		"never answered":   {[]tea.Msg{size, profile, replayWaitMsg{}, light}, darkBgSeq},
	}
	for name, tc := range cases {
		h := newHarnessWith(t, Options{}, &agent.Conversation{Messages: msgs})
		for _, msg := range tc.order {
			h.send(msg)
		}
		if len(h.printed) != 4 || !strings.Contains(h.printed[1], tc.seq) || !strings.HasPrefix(plain(h.printed[2]), markerPrimary+" yo") {
			t.Errorf("%s: printed %q", name, h.printed)
		}
	}
}
