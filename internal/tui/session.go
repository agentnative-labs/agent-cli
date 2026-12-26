package tui

import (
	"context"
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/agentnative-labs/agent-cli/internal/clipboard"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/session"
)

const (
	meterPrefix          = "ctx "
	meterWarnPercent     = 70
	meterCriticalPercent = 90
	percentMax           = 100
	kilo                 = 1_000
	mega                 = 1_000_000
	decimalBase          = 10
	// C0 control characters are those below the space; DEL is the one above.
	asciiSpace = 0x20
	asciiDEL   = 0x7f
	// C1 controls, which some terminals act on when they arrive UTF-8 encoded.
	c1First = 0x80
	c1Last  = 0x9f
	// Bidirectional controls and line or paragraph separators reorder or break a row;
	// joiners stay because scripts and emoji sequences need them.
	bidiEmbedFirst   = 0x202a
	bidiEmbedLast    = 0x202e
	bidiIsolateFirst = 0x2066
	bidiIsolateLast  = 0x2069
	lineSeparator    = 0x2028
	paraSeparator    = 0x2029

	warningPrefix   = "warning: "
	saveFailed      = "session not saved: "
	newSessionLabel = "; new session "
)

type meterLevel int

const (
	meterNormal meterLevel = iota
	meterWarn
	meterCritical
)

var meterStyles = map[meterLevel]lipgloss.Style{
	meterNormal:   dim,
	meterWarn:     styleWarning,
	meterCritical: styleError,
}

// Recorder persists the conversation after every turn.
type Recorder interface {
	Save(msgs []llm.Message, cc *session.ClaudeCode, model string, usage *llm.Usage) error
	// Reset clears the conversation for /clear. It returns the id of the new session, or ""
	// when the session keeps its caller-chosen id and was emptied in place.
	Reset() (string, error)
	// SetAgent changes the agent the stored session resumes with; the next save writes it.
	SetAgent(name string)
}

// Meter is the primary agent's latest usage with the model reference and context
// window of the run that reported it, and the profile that was active for it.
type Meter struct {
	Usage   *llm.Usage
	Model   string
	Window  int
	Profile string
	// Provider is the config name of Model's provider; only its plan usage is shown.
	Provider string
}

// Options configure a chat. A conversation to resume is passed in the run params.
type Options struct {
	Header []string
	// Banner draws the figure next to the header, with one blank row above it and blank lines under it.
	Banner bool
	// Prompt is sent as the first message at start-up, never as a slash command; blank is ignored.
	Prompt string
	// Recorder is nil when sessions are not saved.
	Recorder Recorder
	// Meter restores the context meter of a resumed session.
	Meter Meter
	// Clipboard reads images for attaching; nil disables clipboard attachments.
	Clipboard clipboard.Reader
	// ImageDir is where clipboard images are saved so the model can read them again.
	ImageDir string
	// The sign-in hooks behind /login and /logout, so this package knows no credential
	// store; nil disables the commands. SigninProviders reads the current config on every
	// call; Login calls out once per line, from its own goroutine.
	SigninProviders func() []string
	Login           func(ctx context.Context, provider string, out func(line string)) error
	Logout          func(ctx context.Context, provider string) (string, error)
	// ModelWarning returns the text to show after /model REF changed the model, or "" for
	// nothing; nil skips the check. ModelCandidates lists the references /model completes,
	// read when the menu opens; nil offers only the reset word.
	ModelWarning    func(ref string) string
	ModelCandidates func() []ModelCandidate
}

// ModelCandidate is one reference the /model menu offers, with an optional description.
type ModelCandidate struct{ Value, Desc string }

// contextMeter renders the used tokens of the latest request, against the window
// when it is known; it is empty before any usage arrived.
func contextMeter(m Meter) (string, meterLevel) {
	if m.Usage == nil {
		return "", meterNormal
	}
	used := m.Usage.PromptTokens + m.Usage.CompletionTokens
	if m.Window <= 0 {
		return meterPrefix + compactCount(used), meterNormal
	}
	pct := used * percentMax / m.Window
	return fmt.Sprintf("%s%d%% %s/%s", meterPrefix, min(pct, percentMax), compactCount(used), compactCount(m.Window)), percentLevel(pct)
}

// compactCount keeps one decimal above 999, truncated so 999,999 never shows as 1000.0k.
func compactCount(n int) string {
	switch {
	case n >= mega:
		tenths := n / (mega / decimalBase)
		return fmt.Sprintf("%d.%dM", tenths/decimalBase, tenths%decimalBase)
	case n >= kilo:
		tenths := n / (kilo / decimalBase)
		return fmt.Sprintf("%d.%dk", tenths/decimalBase, tenths%decimalBase)
	}
	return fmt.Sprint(n)
}

// sanitize drops C0 controls but newline and tab, DEL, the C1 controls, bidirectional controls
// and line or paragraph separators, so foreign text cannot drive the terminal or reorder a row.
func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		if (r < asciiSpace && r != '\n' && r != '\t') || r == asciiDEL || (r >= c1First && r <= c1Last) || isBidiOrSeparator(r) {
			return -1
		}
		return r
	}, s)
}

func isBidiOrSeparator(r rune) bool {
	return (r >= bidiEmbedFirst && r <= bidiEmbedLast) || (r >= bidiIsolateFirst && r <= bidiIsolateLast) || r == lineSeparator || r == paraSeparator
}

// prefixLines puts prefix before the first line and indents the others to the same column;
// empty lines stay empty.
func prefixLines(prefix string, lines []string) []string {
	indent := strings.Repeat(" ", lipgloss.Width(prefix))
	out := make([]string, len(lines))
	for i, line := range lines {
		switch {
		case i == 0:
			out[i] = prefix + line
		case line != "":
			out[i] = indent + line
		}
	}
	return out
}
