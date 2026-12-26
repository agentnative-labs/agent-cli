package tui

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const (
	// toolNameColumn fits the longest built-in tool name, webfetch.
	toolNameColumn = 8
	toolColumnGap  = "  "
	toolCountMark  = "×"
	// toolDurationMin hides the time of calls too quick to matter, so only slow ones stand out.
	toolDurationMin = time.Second

	cwdSymbol  = "."
	homeSymbol = "~"
	cdCommand  = "cd "
	cdAnd      = "&&"
	cdSemi     = ";"
)

// toolNameStyles colours a tool name by what the tool does (files changed, shell, delegation);
// every other name stays dim. Colour rather than an icon, because glyph widths differ between terminals.
var toolNameStyles = map[string]lipgloss.Style{
	tool.WriteName: styleChange,
	tool.EditName:  styleChange,
	tool.ImageName: styleChange,
	tool.BashName:  styleCode,
	tool.AgentName: styleAccent,
}

// pathTools are the tools whose summary is a path argument.
var pathTools = map[string]bool{
	tool.ReadName: true, tool.WriteName: true, tool.EditName: true, tool.OutlineName: true, tool.ImageName: true,
}

// displayDirs are the directories a summary is shortened against; with no cwd nothing is shortened.
type displayDirs struct{ cwd, home string }

// toolEntry is one finished tool call as it is shown.
type toolEntry struct {
	name, summary string
	dur           time.Duration
	// count is the number of identical calls an entry stands for, 1 for a single call.
	count  int
	failed bool
}

// loaderHome is the home directory the loader carries; without a loader it is empty, which turns
// the ~ shortening off rather than reading the real home.
func loaderHome(params agent.RunParams) string {
	if params.Loader == nil {
		return ""
	}
	return params.Loader.Home
}

// SetDirs gives the reducer the working and home directory that tool summaries are shortened against.
func (r *Reducer) SetDirs(cwd, home string) {
	if cwd == "" {
		r.dirs = displayDirs{}
		return
	}
	r.dirs = displayDirs{cwd: filepath.Clean(cwd), home: home}
	if home != "" {
		r.dirs.home = filepath.Clean(home)
	}
}

// newToolEntry keeps a model-chosen name to one short line so it cannot forge a column or marker,
// and sanitises both texts.
func (d displayDirs) newToolEntry(name, summary string, dur time.Duration, failed bool) toolEntry {
	name = ansi.Truncate(strings.Join(strings.Fields(sanitize(name)), " "), toolNameMaxWidth, "")
	return toolEntry{name: name, summary: d.shorten(name, sanitize(summary)), dur: dur, count: 1, failed: failed}
}

func (d displayDirs) shorten(name, summary string) string {
	switch {
	case d.cwd == "":
		return summary
	case name == tool.BashName:
		return d.dropCd(summary)
	case pathTools[name]:
		return d.shortPath(summary)
	}
	return summary
}

// shortPath prefers the working directory over the home directory when one contains the other.
func (d displayDirs) shortPath(p string) string {
	if rest, ok := under(p, d.cwd); ok {
		if rest == "" {
			return cwdSymbol
		}
		return rest
	}
	if d.home != "" {
		if rest, ok := under(p, d.home); ok {
			if rest == "" {
				return homeSymbol
			}
			return homeSymbol + string(filepath.Separator) + rest
		}
	}
	return p
}

// under is p relative to dir, empty for dir itself; the root directory already ends in a separator.
func under(p, dir string) (string, bool) {
	if p == dir {
		return "", true
	}
	sep := string(filepath.Separator)
	if !strings.HasSuffix(dir, sep) {
		dir += sep
	}
	return strings.CutPrefix(p, dir)
}

// dropCd removes a leading "cd <cwd> &&" (or ";", directory optionally quoted): it repeats on every line.
func (d displayDirs) dropCd(cmd string) string {
	for _, q := range []string{"", `"`, "'"} {
		rest, ok := strings.CutPrefix(cmd, cdCommand+q+d.cwd+q)
		if !ok {
			continue
		}
		rest = strings.TrimLeft(rest, " ")
		for _, join := range []string{cdAnd, cdSemi} {
			if after, ok := strings.CutPrefix(rest, join); ok {
				// Nothing after the join: keep the text rather than show an empty summary.
				if after = strings.TrimLeft(after, " "); after != "" {
					return after
				}
				return cmd
			}
		}
	}
	return cmd
}

// same says whether two entries may be shown as one counted line.
func (e toolEntry) same(o toolEntry) bool {
	return !e.failed && !o.failed && e.name == o.name && e.summary == o.summary
}

// render is the shared tool line: name column, summary, then time (when slow), count and error marker.
func (e toolEntry) render() string {
	style, ok := toolNameStyles[e.name]
	if !ok {
		style = dim
	}
	pad := strings.Repeat(" ", max(toolNameColumn-lipgloss.Width(e.name), 0))
	rest := toolColumnGap + e.summary
	if e.dur >= toolDurationMin {
		rest += toolColumnGap + formatDuration(e.dur)
	}
	if e.count > 1 {
		rest += fmt.Sprintf("%s%s%d", toolColumnGap, toolCountMark, e.count)
	}
	line := style.Render(e.name) + pad + dim.Render(rest)
	if e.failed {
		line += styleError.Render(errorMarker)
	}
	return line
}
