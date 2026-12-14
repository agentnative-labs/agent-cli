package tui

import "testing"

func TestSanitizeDropsBidiControlsAndSeparators(t *testing.T) {
	ranges := [][2]rune{{0x202a, 0x202e}, {0x2066, 0x2069}, {0x2028, 0x2029}}
	for _, rg := range ranges {
		for r := rg[0]; r <= rg[1]; r++ {
			if got := sanitize("a" + string(r) + "b"); got != "ab" {
				t.Errorf("U+%04X survived: %q", r, got)
			}
		}
	}
	joiners := "a" + string(rune(0x200d)) + "b" + string(rune(0x200c)) + "c"
	if got := sanitize(joiners); got != joiners {
		t.Fatalf("joiners were dropped: %q", got)
	}
}
