package tui

import (
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

const (
	tableMarker      = '|'
	tablePipe        = string(tableMarker)
	tableDash        = "-"
	tableColon       = ":"
	tableCellPad     = " "
	tableMinRows     = 2
	tableDelimiter   = 1
	tableCellPadding = 2 * len(tableCellPad)
	// emojiSelector (U+FE0F) is dropped from cells: terminals disagree on whether it widens the
	// symbol before it and cannot be asked, while a single symbol without it is one column in both
	// width models. Before emojiJoiner it stays: terminals disagree on joined sequences either way,
	// and dropping it widens that gap.
	emojiSelector = "\uFE0F"
	emojiJoiner   = "\u200D"
	// tableTailFormat is the live line shown while rows are held.
	tableTailFormat = "table: %d rows"
)

// heldRows are the pipe rows not committed yet: scrollback cannot be rewritten, so the column
// widths must be known before the first row is printed.
type heldRows []string

// hold keeps line when it can be a table row. fence is the markdown state the line is read in.
func (h *heldRows) hold(line string, fence int) bool {
	if fence != 0 || !strings.HasPrefix(strings.TrimSpace(line), tablePipe) {
		return false
	}
	*h = append(*h, line)
	return true
}

func (h *heldRows) take() []string {
	rows := *h
	*h = nil
	return rows
}

// refreshTables reads the table setting from the config as it is now. A config that cannot be
// loaded keeps the previous value, as live reload does.
func (m *Model) refreshTables() {
	if m.params.Loader == nil {
		return
	}
	if cfg, err := m.params.Loader.Config(); err == nil {
		m.reducer.tables = cfg.RendersTables()
	}
}

// renderTable aligns rows, keeping the pipes so a copy is still a markdown table. ok is false
// when they are not a table, which needs a delimiter as the second row. All lines are equally wide.
func renderTable(rows []string) (lines []string, ok bool) {
	if len(rows) < tableMinRows {
		return nil, false
	}
	cells := make([][]string, len(rows))
	columns := 0
	for i, row := range rows {
		cells[i] = splitRow(row)
		columns = max(columns, len(cells[i]))
	}
	if !isDelimiterRow(cells[tableDelimiter]) {
		return nil, false
	}
	widths := make([]int, columns)
	sizes := make([][]int, len(rows))
	for i, row := range cells {
		if i == tableDelimiter {
			continue
		}
		sizes[i] = make([]int, len(row))
		for j, cell := range row {
			row[j] = inline(dropSelectors(cell), emphasis{bold: i == 0})
			// Per code point, as terminals that do not join grapheme clusters advance. One that does
			// join shows such a row short, and there is no way to ask which kind it is.
			sizes[i][j] = ansi.StringWidthWc(row[j])
			widths[j] = max(widths[j], sizes[i][j])
		}
	}
	lines = make([]string, len(rows))
	for i, row := range cells {
		if i == tableDelimiter {
			lines[i] = delimiterLine(widths)
			continue
		}
		lines[i] = tableLine(row, sizes[i], widths)
	}
	return lines, true
}

func dropSelectors(cell string) string {
	if !strings.Contains(cell, emojiSelector) {
		return cell
	}
	var b strings.Builder
	for i, part := range strings.Split(cell, emojiSelector) {
		if i > 0 && strings.HasPrefix(part, emojiJoiner) {
			b.WriteString(emojiSelector)
		}
		b.WriteString(part)
	}
	return b.String()
}

func tableLine(row []string, sizes, widths []int) string {
	pipe := dim.Render(tablePipe)
	var b strings.Builder
	b.WriteString(pipe)
	for j, width := range widths {
		cell, size := "", 0
		if j < len(row) {
			cell, size = row[j], sizes[j]
		}
		b.WriteString(tableCellPad + cell + strings.Repeat(" ", width-size) + tableCellPad + pipe)
	}
	return b.String()
}

func delimiterLine(widths []int) string {
	var b strings.Builder
	b.WriteString(tablePipe)
	for _, width := range widths {
		b.WriteString(strings.Repeat(tableDash, width+tableCellPadding) + tablePipe)
	}
	return dim.Render(b.String())
}

// splitRow splits a row that starts with a pipe into trimmed cells. A pipe that is escaped or
// inside a code span does not split.
func splitRow(row string) []string {
	// A tab has no width of its own, which would break the alignment.
	s := strings.ReplaceAll(strings.TrimSpace(row), "\t", " ")
	var cells []string
	start := len(tablePipe)
	for i := start; i < len(s); {
		switch s[i] {
		case escapeMarker:
			i += escapeLen
			continue
		case codeMarker:
			if j := strings.IndexByte(s[i+codeMarkerLen:], codeMarker); j > 0 {
				i += j + codeDelimiters
				continue
			}
		case tableMarker:
			cells = append(cells, strings.TrimSpace(s[start:i]))
			start = i + len(tablePipe)
		}
		i++
	}
	// Nothing after the last pipe means it was the closing one, which is optional.
	if start < len(s) {
		cells = append(cells, strings.TrimSpace(s[start:]))
	}
	return cells
}

func isDelimiterRow(cells []string) bool {
	return len(cells) > 0 && !slices.ContainsFunc(cells, func(cell string) bool {
		dashes := strings.TrimSuffix(strings.TrimPrefix(cell, tableColon), tableColon)
		return dashes == "" || strings.Trim(dashes, tableDash) != ""
	})
}
