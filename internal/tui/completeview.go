package tui

// menuMaxRows bounds the completion menu; longer lists scroll with the selection.
const menuMaxRows = 8

// menuLines is the visible window of the completion menu: label, then the description faint.
func (m *Model) menuLines() []string {
	if !m.menuOpen() {
		return nil
	}
	s := &m.menu
	end := min(s.top+menuMaxRows, len(s.items))
	out := make([]string, 0, end-s.top)
	for i := s.top; i < end; i++ {
		c := s.items[i]
		line := selectionGutter(i == s.sel) + c.label
		if c.desc != "" {
			line += dim.Render(columnGap + c.desc)
		}
		out = append(out, fitWidth(m.width, line))
	}
	return out
}
