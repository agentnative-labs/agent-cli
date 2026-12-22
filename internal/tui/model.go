// Package tui is the interactive chat: an inline Bubble Tea program around the agent loop.
package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/semiherdogan/agent-cli/internal/agent"
	"github.com/semiherdogan/agent-cli/internal/session"
)

const (
	keyEnter      = "enter"
	keyEsc        = "esc"
	keyCtrlC      = "ctrl+c"
	keyCtrlD      = "ctrl+d"
	keyCtrlJ      = "ctrl+j"
	keyShiftEnter = "shift+enter"

	commandClear = "/clear"
	commandQuit  = "/quit"

	tickInterval = 80 * time.Millisecond
	defaultWidth = 80
	inputMinRows = 1
	inputMaxRows = 8
	// inputMaxContentRows lifts the textarea's default of refusing input past its visible height.
	inputMaxContentRows = 10000

	clearedNotice = "conversation cleared"
)

type tickMsg struct{ turn int }

type turnDoneMsg struct {
	turn int
	err  error
}

// runGuard lets Run wait for a turn that is still executing when the program stops
// without finishing it, so no child process outlives it.
type runGuard struct {
	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup
}

func (g *runGuard) begin() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return false
	}
	g.wg.Add(1)
	return true
}

func (g *runGuard) end() {
	g.wg.Done()
}

func (g *runGuard) closeAndWait() {
	g.mu.Lock()
	g.closed = true
	g.mu.Unlock()
	g.wg.Wait()
}

type Model struct {
	params   agent.RunParams
	ctx      context.Context
	guard    *runGuard
	reducer  *Reducer
	events   *eventBuffer
	spare    []agent.Event
	input    textarea.Model
	clock    func() time.Time
	print    func(string) tea.Cmd
	header   []string
	recorder Recorder
	width    int
	profile  colorprofile.Profile // scrollback lines are written raw, so they are adapted to this
	turn     int
	frame    int // spinner frame, advanced per tick
	running  bool
	progress bool // the working sequence was queued and the idle one is not yet
	// replaying is set from a resumed conversation or an initial prompt until the header, the replay
	// and the prompt are printed; submit waits for it, so the prompt stays the first message.
	replaying bool
	// sized and profiled record that the first window size and colour profile were handled; both gate the replay.
	sized, profiled, backgrounded bool
	prompt                        string
	quitting                      bool
	cancel                        context.CancelFunc
	// title is the session title: the first user message, shown in the top rule.
	title string
	// focusList says the agent list has the keys; selected is a run id.
	focusList bool
	selected  string
	attach    attachState
	// full is the alternate-screen view of one run; pending holds the lines printed meanwhile.
	full     fullView
	pending  []string
	printing int // prints issued and not yet acknowledged
	queue    queueState
	menu     menuState
	signin   signinState
	models   modelHooks
	// planTicking says a planTickMsg is on its way.
	planTicking bool
}

// Run starts the chat on the given terminal. params is the template for every turn;
// Prompt and Sink are set by the model, and a non-nil Conversation is resumed.
func Run(params agent.RunParams, opts Options, in io.Reader, out io.Writer) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newModel(ctx, params, opts, time.Now)
	p := m.program(in, out)
	// Bubble Tea quits on SIGTERM; SIGHUP (closed terminal) does the same until the turn is saved.
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer func() { signal.Stop(hup); close(hup) }()
	go func() {
		if _, ok := <-hup; ok {
			p.Quit()
		}
	}()
	_, err := p.Run()
	m.endProgress(out)
	return errors.Join(err, m.shutdown())
}

func (m *Model) program(in io.Reader, out io.Writer) *tea.Program {
	return tea.NewProgram(m, tea.WithInput(in), tea.WithOutput(out), tea.WithFilter(m.quitFilter))
}

// shutdown cancels, awaits and saves a turn still running after a signal quit skipped finishTurn.
func (m *Model) shutdown() error {
	m.cancelTurn()
	m.cancelLogin()
	m.guard.closeAndWait()
	if !m.running || m.recorder == nil {
		return nil
	}
	m.drain(nil)
	if err := m.save(); err != nil {
		return fmt.Errorf("%s%w", saveFailed, err)
	}
	return nil
}

func (m *Model) save() error {
	meter := m.reducer.meter
	conv := m.params.Conversation
	return m.recorder.Save(conv.Messages, conv.ClaudeCode, meter.Model, meter.Usage)
}

func newModel(ctx context.Context, params agent.RunParams, opts Options, clock func() time.Time) *Model {
	m := &Model{
		params:   params,
		ctx:      ctx,
		guard:    &runGuard{},
		reducer:  NewReducer(clock),
		events:   &eventBuffer{},
		clock:    clock,
		print:    func(s string) tea.Cmd { return tea.Println(s) },
		recorder: opts.Recorder,
		prompt:   strings.TrimSpace(sanitize(opts.Prompt)),
		width:    defaultWidth,
		profile:  colorprofile.TrueColor,
		attach:   attachState{clip: opts.Clipboard, dir: opts.ImageDir, timeout: attachTimeout},
		full:     newFullView(defaultWidth),
		signin:   signinState{providers: opts.SigninProviders, login: opts.Login, logout: opts.Logout},
		models:   modelHooks{warning: opts.ModelWarning, candidates: opts.ModelCandidates},
	}
	if m.params.Conversation == nil {
		m.params.Conversation = &agent.Conversation{}
	}
	// The header holds load warnings and a stored session's directory.
	for i, line := range opts.Header {
		line = sanitize(line)
		if i == 0 {
			line += dim.Render(helpHint)
		}
		m.header = append(m.header, line)
	}
	m.replaying = len(m.params.Conversation.Messages) > 0 || m.prompt != ""
	m.reducer.SetDirs(params.Cwd, loaderHome(params))
	m.reducer.meter = opts.Meter
	m.reducer.meter.Profile, m.reducer.meter.Provider = sanitize(opts.Meter.Profile), sanitize(opts.Meter.Provider)
	m.params.Sink, m.params.Interactive = m.events.push, true

	ta := textarea.New()
	ta.ShowLineNumbers = false
	ta.DynamicHeight = true
	ta.MinHeight, ta.MaxHeight = inputMinRows, inputMaxRows
	ta.MaxContentHeight = inputMaxContentRows
	ta.KeyMap.InsertNewline = key.NewBinding(key.WithKeys(keyCtrlJ, keyShiftEnter))
	styles := ta.Styles()
	// A blinking cursor would redraw the view twice a second while idle.
	styles.Cursor.Blink = false
	styles.Focused.Prompt, styles.Blurred.Prompt = styleBold, styleBold
	styles.Focused.CursorLine, styles.Blurred.CursorLine = lipgloss.NewStyle(), lipgloss.NewStyle()
	ta.SetStyles(styles)
	ta.SetPromptFunc(promptWidth, promptFunc)
	ta.SetWidth(m.width)
	m.title = sanitize(session.Title(m.params.Conversation.Messages))
	ta.Focus()
	m.input = ta
	return m
}

// Init starts the turn for Options.Prompt here, not from a later message: the turn is marked
// running before any key is handled, so typed text can never overtake the prompt.
func (m *Model) Init() tea.Cmd {
	if m.replaying {
		// The header is printed with the replay or the prompt, in order: a separate print here could land after it.
		return tea.Batch(replayWait(), tea.RequestBackgroundColor)
	}
	return tea.Batch(m.printLines(m.header), tea.RequestBackgroundColor)
}

// Update recomputes the completion menu after every message, since many paths change the input.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := tea.Model(m), tea.Cmd(nil)
	if c, ok := m.signinUpdate(msg); ok {
		cmd = c
	} else {
		next, cmd = m.update(msg)
	}
	m.syncMenu()
	return next, tea.Batch(cmd, m.planTick(msg))
}

func (m *Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		return m, m.resized(msg)
	case printedMsg:
		m.printing = max(m.printing-1, 0)
		return m, nil
	case replayWaitMsg:
		return m, m.replay()
	case tea.ColorProfileMsg:
		m.profile = msg.Profile
		m.reducer.noColor = !hasColor(msg.Profile)
		m.profiled = true
		return m, m.replayIfReady()
	case tea.BackgroundColorMsg:
		m.reducer.lightBg = !msg.IsDark()
		m.backgrounded = true
		return m, m.replayIfReady()
	case tea.MouseMsg:
		m.mouse(msg)
		return m, nil
	case leaveQuitMsg:
		return m, tea.Sequence(m.leaveFull(), msg.final)
	case tea.PasteMsg:
		if m.full.on() {
			return m, nil
		}
		if cmd, ok := m.pasteAttach(msg.Content); ok {
			return m, cmd
		}
		// The blurred textarea would drop it.
		if m.focusList {
			m.setFocus(false)
		}
		return m, m.pasteText(msg.Content)
	case attachedMsg:
		return m, m.attached(msg)
	case tickMsg:
		return m, m.onTick(msg)
	case turnDoneMsg:
		return m, m.finishTurn(msg.err)
	case reviewedMsg:
		return m, m.printLines(reviewedLines(msg))
	case tea.KeyPressMsg:
		if m.full.on() {
			return m, m.fullKey(msg)
		}
		if cmd, ok := m.ctrlV(msg); ok {
			return m, cmd
		}
		if m.focusList && m.listKey(msg) {
			return m, nil
		}
		if cmd, ok := m.menuKey(msg); ok {
			return m, cmd
		}
		switch msg.String() {
		case keyEnter:
			return m, m.submit()
		case keyDown:
			if m.enterList() {
				return m, nil
			}
		case keyEsc:
			m.escape()
			return m, nil
		case keyCtrlC:
			if m.running {
				m.cancelTurn()
				return m, nil
			}
			return m, m.quit()
		case keyCtrlD:
			if m.input.Value() == "" {
				return m, m.quit()
			}
		}
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

// onTick is dropped when its turn is over; otherwise it applies the events and refreshes the full-screen view.
func (m *Model) onTick(msg tickMsg) tea.Cmd {
	if msg.turn != m.turn || !m.running {
		return nil
	}
	m.frame++
	printed := m.printLines(m.drain(nil))
	m.pushFull()
	return tea.Batch(printed, m.tick())
}

// finishTurn drains once more, since the last events may have arrived after the last tick.
func (m *Model) finishTurn(err error) tea.Cmd {
	lines := m.drain(nil)
	end, summary := m.reducer.EndTurn(err)
	m.reconcileList()
	m.pushFull()
	lines = append(append(lines, end...), dim.Render(summary))
	// The run has returned, so the conversation is no longer written to.
	if m.recorder != nil {
		if err := m.save(); err != nil {
			lines = append(lines, styleWarning.Render(warningPrefix+saveFailed+err.Error()))
		}
	}
	m.running = false
	m.cancel()
	lines, next := m.leftovers(err, lines)
	commit := m.printLines(lines)
	if m.quitting {
		// Run writes the idle sequence after the program exits, where it cannot be lost.
		return tea.Sequence(commit, tea.Quit)
	}
	m.progress = false
	return tea.Sequence(tea.Raw(progressIdle), commit, m.startNext(next))
}

func (m *Model) drain(lines []string) []string {
	events := m.events.drain(m.spare)
	for _, ev := range events {
		lines = m.reducer.Apply(ev, lines)
	}
	clear(events)
	m.spare = events
	return lines
}

func (m *Model) tick() tea.Cmd {
	turn := m.turn
	return tea.Tick(tickInterval, func(time.Time) tea.Msg { return tickMsg{turn: turn} })
}

func (m *Model) cancelTurn() {
	if m.running {
		m.cancel()
	}
}

// quit waits for a running turn to return before the program exits.
func (m *Model) quit() tea.Cmd {
	m.cancelLogin()
	if !m.running {
		return tea.Quit
	}
	m.quitting = true
	m.cancel()
	return nil
}
