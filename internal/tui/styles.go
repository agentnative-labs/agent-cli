package tui

import "charm.land/lipgloss/v2"

// The 16-colour ANSI palette follows the user's terminal theme; no other colours are used.
const (
	colorAccent  = lipgloss.BrightBlue // palette index 12
	colorCode    = lipgloss.Cyan       // palette index 6
	colorWarning = lipgloss.Yellow     // palette index 3
	colorError   = lipgloss.Red        // palette index 1
	colorChange  = lipgloss.Magenta    // palette index 5, tools that change files
	// colorMarker is the assistant marker; the accent renders as dark violet on some dark themes.
	colorMarker = lipgloss.BrightGreen // palette index 10

	// userBgDark and userBgLight are the 256-colour backgrounds of a user message block.
	userBgDark  = lipgloss.ANSIColor(236)
	userBgLight = lipgloss.ANSIColor(254)
)

// indent is one level of indentation: nested finish lines, tool rows and help entries.
const indent = "  "

// separator joins the parts of a status, summary, hint or row.
const separator = " · "

// literal keeps tabs in text that is styled; the renderer would turn them into spaces.
var literal = lipgloss.NewStyle().TabWidth(lipgloss.NoTabConversion)

var (
	dim          = lipgloss.NewStyle().Faint(true)
	styleAccent  = literal.Foreground(colorAccent)
	styleBold    = literal.Bold(true)
	styleCode    = literal.Foreground(colorCode)
	styleMarker  = literal.Foreground(colorMarker)
	styleWarning = lipgloss.NewStyle().Foreground(colorWarning)
	styleError   = lipgloss.NewStyle().Foreground(colorError)
	styleChange  = literal.Foreground(colorChange)
	// styleAccentFaint is the agent name on a finished row.
	styleAccentFaint = literal.Foreground(colorAccent).Faint(true)
)

// faintLine renders text faint and appends the error marker in red, never nested in the faint style.
func faintLine(text string, failed bool) string {
	if failed {
		return dim.Render(text) + styleError.Render(errorMarker)
	}
	return dim.Render(text)
}
