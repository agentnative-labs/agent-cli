package tui

import (
	"io"

	"github.com/charmbracelet/x/ansi"
)

// The OSC 9;4 states are written as commands rather than through tea.View.ProgressBar:
// the renderer only draws a changed view once per frame, so a turn that fails within one
// frame would emit nothing. A command is executed in order with the renderer's output.
const (
	progressWorking = ansi.SetIndeterminateProgressBar
	progressIdle    = ansi.ResetProgressBar
)

// endProgress writes the idle sequence after the program exited with a turn still marked as
// running; a command queued right before the exit may never be flushed.
func (m *Model) endProgress(out io.Writer) {
	if m.progress {
		_, _ = io.WriteString(out, progressIdle)
		m.progress = false
	}
}
