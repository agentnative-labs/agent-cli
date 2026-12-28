package tui

import (
	"slices"
	"strings"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	keyLeft   = "left"
	keyRight  = "right"
	keyHome   = "home"
	keyEnd    = "end"
	keyPgUp   = "pgup"
	keyPgDown = "pgdown"

	hintScroll = "scroll"
	hintAgent  = "agent"

	stateFinished = "finished"
	stateFailed   = "failed"

	// fullChrome is the header and footer rows around the viewport.
	fullChrome = 2
	// fullMinHeight fits the chrome and one viewport row; a shorter view would scroll the alternate screen.
	fullMinHeight = fullChrome + 1
	// defaultHeight is used until the terminal reports its size.
	defaultHeight = 24
	// noVersion never equals an activity log version, so the next push always happens.
	noVersion = -1
)

// footerHint is the faint key line of the full-screen view.
var footerHint = strings.Join([]string{
	keyGlyphs[keyUp] + "/" + keyGlyphs[keyDown] + " " + keyPgUp + "/" + keyPgDown + " " + keyHome + "/" + keyEnd + " " + hintScroll,
	keyGlyphs[keyLeft] + "/" + keyGlyphs[keyRight] + " " + hintAgent,
	keyEsc + " " + hintBack,
}, separator)

// fullView is the alternate-screen transcript of one subagent run; run is empty while the chat is inline.
type fullView struct {
	run    string
	vp     viewport.Model
	height int
	// seen is the log version last pushed into the viewport; lines and first are that content and the
	// log position of its first line.
	seen, first int
	lines       []string
}

func newFullView(width int) fullView {
	vp := viewport.New(viewport.WithWidth(width), viewport.WithHeight(defaultHeight-fullChrome))
	vp.SoftWrap = true
	return fullView{vp: vp, height: defaultHeight}
}

func (f *fullView) on() bool { return f.run != "" }

func (f *fullView) fits() bool { return f.height >= fullMinHeight }

// resize keeps the tail in view when it was, since the wrapping changes with the width.
func (f *fullView) resize(width, height int) {
	if height > 0 {
		f.height = height
	}
	follow := f.vp.AtBottom()
	f.vp.SetWidth(width)
	f.vp.SetHeight(max(f.height-fullChrome, 1))
	if follow {
		f.vp.GotoBottom()
	}
}

// resized applies a window size, and leaves the full-screen view when the terminal became too short for it.
func (m *Model) resized(msg tea.WindowSizeMsg) tea.Cmd {
	// A non-terminal output reports 0x0, which is no size.
	if msg.Width > 0 {
		m.width, m.reducer.width = msg.Width, msg.Width
		m.input.SetWidth(msg.Width)
		m.full.resize(msg.Width, msg.Height)
		m.full.seen = noVersion
		if m.full.on() {
			m.pushFull()
		}
	}
	m.sized = true
	var leave tea.Cmd
	if m.full.on() && !m.full.fits() {
		leave = m.leaveFull()
	}
	return tea.Sequence(leave, m.replayIfReady())
}

// showRun switches the view to a run, at the end of its transcript.
func (m *Model) showRun(id string) {
	m.full.run, m.full.seen, m.full.lines = id, noVersion, nil
	m.pushFull()
	m.full.vp.GotoBottom()
}

// pushFull hands the viewed run's task text and log to the viewport when the log changed, and follows the tail only
// when the viewport was already showing it. Otherwise, when the top row is in the log, the offset moves up
// by the rows of the lines that left the front of the log, so the text in view stays put at the log cap,
// but not above the first log row. A top row in the task block never moves.
func (m *Model) pushFull() {
	f := &m.full
	run := m.reducer.find(f.run)
	if run == nil || run.log.version == f.seen {
		return
	}
	follow := f.vp.AtBottom()
	lines, first := run.log.tail(activityLogMax)
	gone := f.rows(first - f.first)
	content := m.withTask(run, lines)
	f.vp.SetContentLines(splitLines(content, f.vp.Width()))
	logTop := wrappedRows(content[:len(content)-len(lines)], f.vp.Width())
	if follow {
		f.vp.GotoBottom()
	} else if top := f.vp.YOffset(); gone > 0 && top >= logTop {
		f.vp.SetYOffset(max(top-gone, logTop))
	}
	f.seen, f.first, f.lines = run.log.version, first, lines
}

// withTask puts the run's task text, as a user block and a blank line, before the log lines. The block
// is wrapped to the current width, which is why a resize pushes again.
func (m *Model) withTask(run *runState, lines []string) []string {
	if run.prompt == "" {
		return lines
	}
	return slices.Concat(m.reducer.userLines(run.prompt), []string{""}, lines)
}

// rows is the wrapped height of the first n lines last pushed, computed as the viewport's soft wrap does.
func (f *fullView) rows(n int) int {
	return wrappedRows(f.lines[:min(max(n, 0), len(f.lines))], f.vp.Width())
}

// wrappedRows is the height of lines at the given width.
func wrappedRows(lines []string, width int) int {
	width = max(width, 1)
	total := 0
	for _, line := range lines {
		for _, piece := range splitWide(line, width) {
			total += max(1, (ansi.StringWidth(piece)+width-1)/width)
		}
	}
	return total
}

// leaveFull returns to the inline view; the print it returns carries the lines held back meanwhile.
func (m *Model) leaveFull() tea.Cmd {
	m.full.run = ""
	return m.printLines(nil)
}

// fullKey handles a key in the full-screen view; every key not listed is ignored.
func (m *Model) fullKey(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case keyEsc, keyCtrlC:
		return m.leaveFull()
	case keyLeft:
		m.stepRun(-1)
	case keyRight:
		m.stepRun(1)
	case keyHome:
		m.full.vp.GotoTop()
	case keyEnd:
		m.full.vp.GotoBottom()
	case keyUp, keyDown, keyPgUp, keyPgDown:
		m.full.vp, _ = m.full.vp.Update(msg)
	}
	return nil
}

// mouse scrolls with the wheel; the other mouse events are ignored.
func (m *Model) mouse(msg tea.MouseMsg) {
	if wheel, ok := msg.(tea.MouseWheelMsg); ok && m.full.on() {
		m.full.vp, _ = m.full.vp.Update(wheel)
	}
}

// stepRun moves to the previous or next subagent row, wrapping around, and keeps the list selection on it.
func (m *Model) stepRun(delta int) {
	ids := m.reducer.Subagents()
	i := slices.Index(ids, m.full.run)
	if i < 0 {
		return
	}
	m.selected = ids[(i+delta+len(ids))%len(ids)]
	m.showRun(m.selected)
}

// leaveQuitMsg replaces a quit or an interrupt that arrives while the full-screen view is shown, so
// that Update can switch back to the inline view and print the held lines first: a quit from the
// alternate screen skips the inline final render, and an interrupt would drop the held lines. final
// issues the original termination once the view is left, which the filter then lets through.
type leaveQuitMsg struct{ final tea.Cmd }

func (m *Model) quitFilter(_ tea.Model, msg tea.Msg) tea.Msg {
	if !m.full.on() {
		return msg
	}
	switch msg.(type) {
	case tea.QuitMsg:
		return leaveQuitMsg{final: tea.Quit}
	case tea.InterruptMsg:
		return leaveQuitMsg{final: tea.Interrupt}
	}
	return msg
}

// fullScreen is the alternate-screen view: header, transcript, footer. It reports false when the
// view is not shown or its run is gone, and while a print is in flight, which would land in it.
func (m *Model) fullScreen() (tea.View, bool) {
	run := m.reducer.find(m.full.run)
	if run == nil || m.printing > 0 {
		return tea.View{}, false
	}
	footer := dim.Render(fitWidth(m.width, footerHint))
	v := tea.NewView(strings.Join([]string{m.fullHeader(run), m.full.vp.View(), footer}, "\n"))
	v.AltScreen, v.MouseMode = true, tea.MouseModeCellMotion
	return v, true
}

// fullHeader is the run's list row with its state spelled out and the token total on the right.
func (m *Model) fullHeader(run *runState) string {
	p := run.parts(m.clock())
	p.right = compactCount(run.tokens) + tokensLabel
	if run.done {
		p.activity, p.elapsed = stateFinished, formatTotal(run.total)
		if run.failed {
			p.activity = stateFailed
		}
	}
	return listRow{segs: p.fit(m.width).segments(m.width, run.done)}.styled()
}
