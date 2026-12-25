package tui

import (
	"hash/fnv"
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"
)

// The mask is mirrored, so only the left half, centre column included, is decided.
const (
	maskColumns     = 7
	maskHalfColumns = maskColumns/2 + 1
	maskPixelRows   = 6
	// maskTextRows is half the pixel rows: a half-block glyph holds two.
	maskTextRows  = maskPixelRows / 2
	maskGap       = "  "
	maskColorBits = 2
)

const (
	maskRowCrown = iota
	maskRowBrow
	maskRowEyes
	maskRowCheeks
	maskRowMouth
	maskRowFeet
)

const (
	maskOuterColumn = 0
	// maskEdgeFallback keeps a crown or feet row from coming out blank.
	maskEdgeFallback = 1
	maskEyeColumn    = 1 // the inner eye is the next column
	maskMouthColumn  = maskHalfColumns - 1
)

const (
	glyphNone  = " "
	glyphLower = "▄"
	glyphUpper = "▀"
	glyphBoth  = "█"
)

// maskColors has 1<<maskColorBits entries; warning and error colours would read as a status.
var maskColors = [1 << maskColorBits]color.Color{colorAccent, colorCode, colorChange, colorMarker}

type maskHalf [maskHalfColumns]bool

// maskBits is a hash consumed lowest bit first.
type maskBits uint32

func (b *maskBits) take(n int) uint32 {
	v := uint32(*b) & (1<<n - 1)
	*b >>= n
	return v
}

func (b *maskBits) flag() bool { return b.take(1) == 1 }

func (b *maskBits) edge() (row maskHalf) {
	for c := range row {
		row[c] = b.flag()
	}
	if row == (maskHalf{}) {
		row[maskEdgeFallback] = true
	}
	return row
}

func maskPixels(bits *maskBits) (px [maskPixelRows]maskHalf) {
	var full maskHalf
	for c := range full {
		full[c] = true
	}
	px[maskRowCrown] = bits.edge()
	px[maskRowBrow], px[maskRowEyes], px[maskRowCheeks], px[maskRowMouth] = full, full, full, full
	px[maskRowBrow][maskOuterColumn] = bits.flag()
	px[maskRowEyes][maskEyeColumn+bits.take(1)] = false
	px[maskRowMouth][maskOuterColumn] = bits.flag()
	px[maskRowMouth][maskMouthColumn] = !bits.flag()
	px[maskRowFeet] = bits.edge()
	return px
}

func maskGlyph(upper, lower bool) string {
	switch {
	case upper && lower:
		return glyphBoth
	case upper:
		return glyphUpper
	case lower:
		return glyphLower
	}
	return glyphNone
}

// maskRows draws the mask of name: the same name always gets the same face and colour.
func maskRows(name string) []string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	bits := maskBits(h.Sum32())
	px := maskPixels(&bits)
	style := lipgloss.NewStyle().Foreground(maskColors[bits.take(maskColorBits)])
	rows := make([]string, maskTextRows)
	for r := range rows {
		var sb strings.Builder
		for c := range maskColumns {
			half := min(c, maskColumns-1-c)
			sb.WriteString(maskGlyph(px[2*r][half], px[2*r+1][half]))
		}
		rows[r] = style.Render(sb.String())
	}
	return rows
}

// headerLines sanitises the start-up header and, with a mask name, puts the mask on its left.
func headerLines(header []string, mask string) []string {
	lines := make([]string, len(header))
	for i, line := range header {
		lines[i] = sanitize(line)
	}
	if len(lines) > 0 {
		lines[0] += dim.Render(helpHint)
	}
	if mask = sanitize(mask); mask == "" {
		return lines
	}
	for i, row := range maskRows(mask) {
		if i < len(lines) {
			lines[i] = row + maskGap + lines[i]
		} else {
			lines = append(lines, row)
		}
	}
	return lines
}
