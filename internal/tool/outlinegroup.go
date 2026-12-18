package tool

import (
	"strconv"
	"strings"
)

// outlineGroupNames is how many names a grouped run shows before the cut marker.
const outlineGroupNames = 6

// runKinds are constant and variable kinds, per language, that collapse into one line when they
// follow each other. Fields and properties are not here: they belong to their type.
var runKinds = map[string]bool{"const": true, "var": true, "variable": true, "constant": true, "define": true}

// outlineEntry is one printed line and how many symbols it stands for.
type outlineEntry struct {
	text      string
	symbols   int
	estimated bool
}

// outlineEntries turns the listed symbols into printed lines. Grouping runs after the ends are
// estimated, so a run's range is the first start to the last end of the ungrouped symbols.
func outlineEntries(listed []listedTag) []outlineEntry {
	var entries []outlineEntry
	for i := 0; i < len(listed); {
		j := i + 1
		for j < len(listed) && sameRun(listed[j-1], listed[j]) {
			j++
		}
		if j-i >= 2 {
			entries = append(entries, groupEntry(listed[i:j]))
		} else {
			entries = append(entries, outlineEntry{text: formatTag(listed[i]), symbols: 1, estimated: listed[i].estimated && listed[i].end > 0})
		}
		i = j
	}
	return entries
}

// sameRun reports whether b continues a run of constants or variables that a started. Qualified
// symbols stay single, because each needs its own scope prefix.
func sameRun(a, b listedTag) bool {
	return runKinds[a.tag.Kind] && a.tag.Kind == b.tag.Kind && a.tag.Language == b.tag.Language &&
		a.parent == b.parent && a.place.depth == b.place.depth && !a.place.qualified && !b.place.qualified
}

func groupEntry(run []listedTag) outlineEntry {
	first, last := run[0], run[len(run)-1]
	end, estimated := last.end, last.estimated
	if end <= last.tag.Line {
		// The last symbol has no printed end; its own start is known, so it is not an estimate.
		end, estimated = last.tag.Line, false
	}
	names := make([]string, 0, outlineGroupNames+1)
	for _, l := range run[:min(len(run), outlineGroupNames)] {
		names = append(names, cleanField(l.tag.Name, 0))
	}
	if len(run) > outlineGroupNames {
		names = append(names, cutMarker)
	}
	text := spanText(first.tag.Line, end, estimated) + "  " + strings.Repeat(outlineIndent, first.place.depth) +
		cleanField(first.tag.Kind, 0) + " (" + strconv.Itoa(len(run)) + "): " + strings.Join(names, ", ")
	return outlineEntry{text: text, symbols: len(run), estimated: estimated}
}
