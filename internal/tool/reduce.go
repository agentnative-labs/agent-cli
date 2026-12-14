package tool

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	bashMaxOutput  = 50 * 1024
	bashMaxLineLen = 500
	repeatMinRun   = 3
	repeatMarker   = "[previous line repeated %d more times]"
	lineSuffix     = " [%d bytes dropped]"
	omittedNotice  = "\n\n[... %d bytes of output omitted; %s ...]\n\n"
	shortenedNote  = "[long lines were shortened; %s]\n"

	// A line longer than this is handed to the spill in pieces, so a line without a
	// newline cannot exhaust memory.
	lineHoldMax = 64 * 1024
	// Reduced output reaches the capBuffer in chunks, because each write shifts its tail.
	flushSize = 8 * 1024

	fnvOffset = 14695981039346656037
	fnvPrime  = 1099511628211

	escByte = 0x1b
	belByte = 0x07
	escCSI  = '['
	escOSC  = ']'
	// ECMA-48: intermediate bytes 0x20-0x2f, parameter bytes 0x30-0x3f, final bytes 0x40-0x7e.
	intermediateLo = 0x20
	intermediateHi = 0x2f
	parameterHi    = 0x3f
	finalLo        = 0x40
	finalHi        = 0x7e
)

const (
	stText = iota
	stEsc
	stCSI
	stOSC
)

type outputLimits struct {
	total    int
	line     int
	spillMax int64
	spillDir string
}

func defaultLimits() outputLimits {
	return outputLimits{total: bashMaxOutput, line: bashMaxLineLen, spillMax: spillMaxBytes, spillDir: filepath.Join(os.TempDir(), fmt.Sprintf(spillDirFormat, os.Getuid()))}
}

// cutLine shortens a line of size bytes to at most limit bytes at a rune boundary. s
// holds at least the first limit+1 bytes, or the whole line when it is shorter.
func cutLine(s string, size, limit int) (kept string, dropped int) {
	if size <= limit {
		return s[:size], 0
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], size - cut
}

// lineView is what the reducer remembers of the current line: a bounded prefix, the
// full size and a hash, enough to cap it and to compare it with the previous line.
type lineView struct {
	prefix []byte
	size   int
	sum    uint64
}

func (v *lineView) add(b byte, keep int) {
	if len(v.prefix) < keep {
		v.prefix = append(v.prefix, b)
	}
	v.size++
	v.sum = (v.sum ^ uint64(b)) * fnvPrime
}

func (v *lineView) reset() {
	v.prefix, v.size, v.sum = v.prefix[:0], 0, fnvOffset
}

type repeatRun struct {
	text string
	size int
	sum  uint64
	n    int
}

// reducer is the streaming line pipeline behind bash output: it strips ANSI
// sequences, resolves carriage returns, collapses repeated lines and caps line and
// total length. Memory stays bounded whatever the command prints.
type reducer struct {
	lim     outputLimits
	out     capBuffer
	sp      spill
	pending []byte
	dropped bool
	lines   int

	state int
	cr    bool
	line  []byte
	view  lineView
	run   repeatRun
}

func newReducer(lim outputLimits) *reducer {
	r := &reducer{lim: lim, out: capBuffer{limit: lim.total}, sp: spill{lim: lim}}
	r.view.reset()
	return r
}

func (r *reducer) Write(p []byte) (int, error) {
	for _, b := range p {
		r.feed(b)
	}
	return len(p), nil
}

func (r *reducer) feed(b byte) {
	switch r.state {
	case stEsc:
		switch {
		case b == escCSI:
			r.state = stCSI
		case b == escOSC:
			r.state = stOSC
		case b < intermediateLo || b > intermediateHi:
			r.state = stText
		}
		return
	case stCSI:
		if b >= finalLo && b <= finalHi {
			r.state = stText
			return
		}
		if b >= intermediateLo && b <= parameterHi {
			return
		}
		r.state = stText
	case stOSC:
		switch b {
		case belByte:
			r.state = stText
			return
		case escByte:
			r.state = stEsc
			return
		case '\n':
			r.state = stText
		default:
			return
		}
	}
	switch b {
	case escByte:
		r.state = stEsc
	case '\r':
		r.cr = true
	case '\n':
		r.cr = false
		r.endLine(true)
	default:
		if r.cr {
			// Progress bars redraw one line; only what follows the last bare \r stays.
			r.cr = false
			r.line = r.line[:0]
			r.view.reset()
		}
		r.line = append(r.line, b)
		r.view.add(b, r.lim.line+1)
		if len(r.line) >= lineHoldMax {
			r.sp.add(r.line)
			r.line = r.line[:0]
		}
	}
}

func (r *reducer) endLine(terminated bool) {
	r.lines++
	r.sp.add(r.line)
	if terminated {
		r.sp.add([]byte{'\n'})
	}
	r.line = r.line[:0]
	kept, dropped := cutLine(string(r.view.prefix), r.view.size, r.lim.line)
	if dropped > 0 {
		kept += fmt.Sprintf(lineSuffix, dropped)
		r.markDropped()
	}
	v := r.view
	r.view.reset()
	if !terminated {
		r.flushRun()
		r.emit(kept)
		return
	}
	if r.run.n > 0 && r.run.size == v.size && r.run.sum == v.sum && r.run.text == kept {
		r.run.n++
		return
	}
	r.flushRun()
	r.run = repeatRun{kept, v.size, v.sum, 1}
}

func (r *reducer) flushRun() {
	if r.run.n >= repeatMinRun {
		r.emit(r.run.text + "\n" + fmt.Sprintf(repeatMarker, r.run.n-1) + "\n")
	} else {
		for range r.run.n {
			r.emit(r.run.text + "\n")
		}
	}
	r.run = repeatRun{}
}

func (r *reducer) emit(s string) {
	r.pending = append(r.pending, s...)
	if len(r.pending) >= flushSize {
		r.flushPending()
	}
}

func (r *reducer) flushPending() {
	_, _ = r.out.Write(r.pending)
	r.pending = r.pending[:0]
	if r.out.dropped > 0 {
		r.markDropped()
	}
}

// markDropped starts the spill: from here on content is missing from the result.
func (r *reducer) markDropped() {
	if !r.dropped {
		r.dropped = true
		r.sp.open()
	}
}

// finish returns the reduced output and settles the spill file.
func (r *reducer) finish() string {
	if r.view.size > 0 {
		r.endLine(false)
	}
	r.flushRun()
	r.flushPending()
	r.sp.finish(r.dropped)
	if !r.dropped {
		return r.out.String("")
	}
	note := r.sp.note(r.lines)
	text := r.out.String(note)
	if r.out.dropped > 0 {
		return text
	}
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return text + fmt.Sprintf(shortenedNote, note)
}

// capBuffer keeps the first and last limit/2 bytes and counts the rest, so a
// runaway command cannot exhaust memory.
type capBuffer struct {
	limit   int
	head    []byte
	tail    []byte
	dropped int
}

func (b *capBuffer) Write(p []byte) (int, error) {
	n := len(p)
	half := b.limit / 2
	if room := half - len(b.head); room > 0 {
		take := min(room, len(p))
		b.head = append(b.head, p[:take]...)
		p = p[take:]
	}
	b.tail = append(b.tail, p...)
	if over := len(b.tail) - half; over > 0 {
		b.dropped += over
		b.tail = append(b.tail[:0], b.tail[over:]...)
	}
	return n, nil
}

func (b *capBuffer) String(note string) string {
	if b.dropped == 0 {
		return string(b.head) + string(b.tail)
	}
	return string(b.head) + fmt.Sprintf(omittedNotice, b.dropped, note) + string(b.tail)
}
