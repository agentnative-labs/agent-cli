package tui

import (
	"slices"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
)

func plainMask(name string) []string {
	rows := maskRows(name)
	for i := range rows {
		rows[i] = ansiPattern.ReplaceAllString(rows[i], "")
	}
	return rows
}

func TestMaskRows(t *testing.T) {
	shapes := map[string]bool{}
	for _, name := range []string{"architect", "implementer", "explorer", "reviewer", "goldfish"} {
		rows := maskRows(name)
		if len(rows) != maskTextRows || !slices.Equal(rows, maskRows(name)) {
			t.Fatalf("%s: rows %q are not %d stable rows", name, rows, maskTextRows)
		}
		for _, row := range plainMask(name) {
			runes := []rune(row)
			slices.Reverse(runes)
			if lipgloss.Width(row) != maskColumns || string(runes) != row {
				t.Errorf("%s: row %q is not %d symmetric cells", name, row, maskColumns)
			}
			if rest := strings.Trim(row, glyphNone+glyphLower+glyphUpper+glyphBoth); rest != "" {
				t.Errorf("%s: row %q holds %q", name, row, rest)
			}
		}
		shapes[strings.Join(plainMask(name), "\n")] = true
	}
	if len(shapes) < 2 {
		t.Fatalf("every name has the same shape: %v", shapes)
	}
}

// Pins bit order, glyph mapping and colour: FNV-1a("architect") is 0x0a474554, the shape takes
// bits 0-11, and bits 12-13 are 0, the first palette entry (colorAccent).
func TestMaskRowsPinned(t *testing.T) {
	var want []string
	for _, row := range []string{"▄▄█▄█▄▄", "█▄███▄█", "█▀█▀█▀█"} {
		want = append(want, styleAccent.Render(row))
	}
	if got := maskRows("architect"); !slices.Equal(got, want) {
		t.Fatalf("rows %q, want %q", got, want)
	}
}

func TestMaskEdgeFallback(t *testing.T) {
	bits := maskBits(0)
	row := bits.edge()
	for _, column := range []int{1, maskColumns - 2} {
		if !row[min(column, maskColumns-1-column)] {
			t.Errorf("blank edge %v: column %d is not set", row, column)
		}
	}
	if row != (maskHalf{1: true}) {
		t.Errorf("blank edge gave %v, want only column 1", row)
	}
}

func TestMaskedHeader(t *testing.T) {
	const name = "architect"
	rows := maskRows(name)
	hint := dim.Render(helpHint)

	h := newHarnessWith(t, Options{Header: []string{"one", "two", "three", "four"}, Mask: name}, nil)
	h.wantPrinted(rows[0]+maskGap+"one"+hint, rows[1]+maskGap+"two", rows[2]+maskGap+"three", "four")
	for i, row := range rows {
		if !strings.HasPrefix(h.m.header[i], row) {
			t.Errorf("header line %d is %q, want the prefix %q", i, h.m.header[i], row)
		}
	}

	h = newHarnessWith(t, Options{Header: []string{"one"}, Mask: name}, nil)
	h.wantPrinted(rows[0]+maskGap+"one"+hint, rows[1], rows[2])

	h = newHarnessWith(t, Options{Header: []string{"one", "two"}}, nil)
	h.wantPrinted("one"+hint, "two")
}
