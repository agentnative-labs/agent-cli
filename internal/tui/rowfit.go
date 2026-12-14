package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
)

const modelSep = " · "

// segment is a piece of a row; a nil style leaves the text as it is.
type segment struct {
	text  string
	style *lipgloss.Style
}

func (g segment) render() string {
	if g.style == nil {
		return g.text
	}
	return g.style.Render(g.text)
}

func (row listRow) plain() string {
	var b strings.Builder
	for _, g := range row.segs {
		b.WriteString(g.text)
	}
	return b.String()
}

func (row listRow) styled() string {
	var b strings.Builder
	for _, g := range row.segs {
		b.WriteString(g.render())
	}
	return b.String()
}

// rowParts is what a run's row says. The marker, name and model are never dropped;
// the rest goes in the order of fit.
type rowParts struct {
	marker, name, model string
	label               string
	activity, elapsed   string
	right               string
}

func (p rowParts) head() string {
	head := p.marker + " " + p.name
	if p.model != "" {
		head += modelSep + p.model
	}
	return head
}

func (p rowParts) width() int {
	w := lipgloss.Width(p.head())
	if p.label != "" {
		w += lipgloss.Width(columnGap + p.label)
	}
	if p.activity != "" {
		w += lipgloss.Width(columnGap + p.activity + columnGap + p.elapsed)
	}
	if p.right != "" {
		w += minGap + lipgloss.Width(p.right)
	}
	return w
}

// fit makes the row no wider than width: the activity is truncated first, then the
// label, then the right-aligned totals go. A part that would get narrower than its
// minimum is dropped whole. A width of 0 or less leaves the row as it is.
func (p rowParts) fit(width int) rowParts {
	if width <= 0 {
		return p
	}
	if over := p.width() - width; over > 0 && p.activity != "" {
		if keep := lipgloss.Width(p.activity) - over; keep >= minActivity {
			p.activity = strings.TrimSpace(truncate(p.activity, keep))
		} else {
			p.activity, p.elapsed = "", ""
		}
	}
	if over := p.width() - width; over > 0 && p.label != "" {
		if keep := lipgloss.Width(p.label) - over; keep >= minLabel {
			p.label = strings.TrimSpace(truncate(p.label, keep))
		} else {
			p.label = ""
		}
	}
	if p.width() > width {
		p.right = ""
	}
	return p
}

// segments lays the row out; the totals are right-aligned to width when it is known.
// A finished row is faint all through, its agent name in a faint accent.
func (p rowParts) segments(width int, done bool) []segment {
	nameStyle, textStyle, elapsedStyle := &styleAccent, (*lipgloss.Style)(nil), &dim
	if done {
		nameStyle, textStyle = &styleAccentFaint, &dim
	}
	segs := []segment{{p.marker + " ", textStyle}, {p.name, nameStyle}}
	if p.model != "" {
		segs = append(segs, segment{modelSep + p.model, &dim})
	}
	if p.label != "" {
		segs = append(segs, segment{columnGap + p.label, textStyle})
	}
	if p.activity != "" {
		segs = append(segs, segment{columnGap + p.activity, textStyle}, segment{columnGap + p.elapsed, elapsedStyle})
	}
	if p.right != "" {
		pad := minGap
		if width > 0 {
			pad = max(width-segsWidth(segs)-lipgloss.Width(p.right), minGap)
		}
		segs = append(segs, segment{strings.Repeat(" ", pad), nil}, segment{p.right, &dim})
	}
	return clip(segs, width)
}

func segsWidth(segs []segment) int {
	w := 0
	for _, g := range segs {
		w += lipgloss.Width(g.text)
	}
	return w
}

// clip cuts the segments to width, as a last resort for a terminal narrower than the head.
func clip(segs []segment, width int) []segment {
	if width <= 0 {
		return segs
	}
	out := make([]segment, 0, len(segs))
	for _, g := range segs {
		w := lipgloss.Width(g.text)
		if w > width {
			g.text = truncate(g.text, width)
		}
		out = append(out, g)
		if width -= w; width <= 0 {
			break
		}
	}
	return out
}
