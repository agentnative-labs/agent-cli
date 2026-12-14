package tui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/semiherdogan/agent-cli/internal/llm"
	"github.com/semiherdogan/agent-cli/internal/session"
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

	recapMaxLines = 3
	recapMore     = "..."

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
	meterWarn:     lipgloss.NewStyle().Foreground(lipgloss.Yellow),
	meterCritical: lipgloss.NewStyle().Foreground(lipgloss.Red),
}

// Recorder persists the conversation after every turn.
type Recorder interface {
	Save(msgs []llm.Message, cc *session.ClaudeCode, model string, usage *llm.Usage) error
	// Reset starts a new session for /clear and returns its id.
	Reset() string
}

// Meter is the primary agent's latest usage with the model reference and context
// window of the run that reported it.
type Meter struct {
	Usage  *llm.Usage
	Model  string
	Window int
}

// Options configure a chat. A conversation to resume is passed in the run params.
type Options struct {
	Header []string
	// Recorder is nil when sessions are not saved.
	Recorder Recorder
	// Meter restores the context meter of a resumed session.
	Meter Meter
}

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
	level := meterNormal
	switch {
	case pct >= meterCriticalPercent:
		level = meterCritical
	case pct >= meterWarnPercent:
		level = meterWarn
	}
	return fmt.Sprintf("%s%d%% %s/%s", meterPrefix, min(pct, percentMax), compactCount(used), compactCount(m.Window)), level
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

// sanitize drops C0 controls but newline and tab, and DEL, so foreign text cannot drive the terminal.
func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		if (r < asciiSpace && r != '\n' && r != '\t') || r == asciiDEL {
			return -1
		}
		return r
	}, s)
}

// recap shows where a resumed conversation stopped: the last user message and the
// last assistant text, a few lines each.
func recap(msgs []llm.Message) []string {
	var user, assistant string
	for _, m := range msgs {
		switch {
		case m.Role == llm.RoleUser:
			user = m.Content
		case m.Role == llm.RoleAssistant && m.Content != "":
			assistant = m.Content
		}
	}
	var out []string
	for _, part := range []struct{ prefix, text string }{{recapPrefix, user}, {"", assistant}} {
		if part.text == "" {
			continue
		}
		lines := strings.Split(strings.TrimSpace(sanitize(part.text)), "\n")
		if len(lines) > recapMaxLines {
			lines = append(lines[:recapMaxLines], recapMore)
		}
		for _, line := range lines {
			out = append(out, dim.Render(part.prefix+line))
		}
	}
	return out
}
