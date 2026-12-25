package tui

import "slices"

const (
	bannerSpace = "  "
	// bannerLead keeps the figure from touching the shell prompt line above it.
	bannerLead = 1
	// bannerGap keeps the figure from sitting on the input rule.
	bannerGap = 2
)

// bannerFigure is an agent in a hat; the rows share one width so the text column lines up.
var bannerFigure = [...]string{
	"  ▄███▄  ",
	"▄▄█████▄▄",
	"  █▄█▄█  ",
}

func bannerRows() []string {
	rows := make([]string, len(bannerFigure))
	for i, row := range bannerFigure {
		rows[i] = styleAccent.Render(row)
	}
	return rows
}

// headerLines sanitises the start-up header and, with banner set, puts the figure on its left.
func headerLines(header []string, banner bool) []string {
	lines := make([]string, len(header))
	for i, line := range header {
		lines[i] = sanitize(line)
	}
	if len(lines) > 0 {
		lines[0] += dim.Render(helpHint)
	}
	if !banner {
		return lines
	}
	for i, row := range bannerRows() {
		if i < len(lines) {
			lines[i] = row + bannerSpace + lines[i]
		} else {
			lines = append(lines, row)
		}
	}
	// Part of the header slice so they go out in its single write.
	return slices.Concat(make([]string, bannerLead), lines, make([]string, bannerGap))
}
