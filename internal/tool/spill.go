package tool

import (
	"fmt"
	"os"
	"syscall"
)

const (
	spillDirFormat   = "agent-cli-%d" // user id
	spillPattern     = "bash-*.txt"
	spillDirMode     = 0o700
	spillForeignPerm = 0o077 // group and other bits
	spillMaxBytes    = 50 << 20

	spillSaved   = "full output (%d lines) saved to %s; read it with the read tool using offset and limit"
	spillStopped = "; the file stops at %d bytes"
	spillFailed  = "the full output could not be saved (%v)"
	spillStopEnd = "[output stopped here: the %d byte limit of this file was reached]\n"
)

// spill collects the output after ANSI and carriage return cleanup. It stays in memory
// until content is dropped from the result (or the output outgrows the total cap), then
// moves to a file that grows on disk; a file that turns out to be unneeded is removed.
type spill struct {
	lim     outputLimits
	raw     []byte
	f       *os.File
	written int64
	stopped bool
	err     error
}

func (s *spill) add(b []byte) {
	switch {
	case s.err != nil || s.stopped:
	case s.f != nil:
		s.write(b)
	default:
		s.raw = append(s.raw, b...)
		if len(s.raw) > s.lim.total {
			s.open()
		}
	}
}

func (s *spill) open() {
	if s.f != nil || s.err != nil {
		return
	}
	err := os.MkdirAll(s.lim.spillDir, spillDirMode)
	if err == nil {
		err = checkPrivateDir(s.lim.spillDir)
	}
	var f *os.File
	if err == nil {
		f, err = os.CreateTemp(s.lim.spillDir, spillPattern)
	}
	if err != nil {
		s.err, s.raw = err, nil
		return
	}
	s.f = f
	raw := s.raw
	s.raw = nil
	s.write(raw)
}

// checkPrivateDir rejects a directory another user may have prepared in a shared temp dir.
func checkPrivateDir(dir string) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	switch {
	case !fi.IsDir():
		return fmt.Errorf("%s is not a directory", dir)
	case !ok || int(st.Uid) != os.Getuid():
		return fmt.Errorf("%s is not owned by the current user", dir)
	case fi.Mode().Perm()&spillForeignPerm != 0:
		return fmt.Errorf("%s is open to other users (mode %v)", dir, fi.Mode().Perm())
	}
	return nil
}

func (s *spill) write(b []byte) {
	room := s.lim.spillMax - s.written
	over := int64(len(b)) > room
	if over {
		b = b[:room]
	}
	n, err := s.f.Write(b)
	s.written += int64(n)
	if err == nil && over {
		s.stopped = true
		_, err = fmt.Fprintf(s.f, spillStopEnd, s.lim.spillMax)
	}
	s.err = err
}

// finish closes the file and removes it unless the result needs it.
func (s *spill) finish(keep bool) {
	if s.f == nil {
		return
	}
	_ = s.f.Close()
	if !keep || s.err != nil {
		_ = os.Remove(s.f.Name())
	}
}

func (s *spill) note(lines int) string {
	if s.err != nil {
		return fmt.Sprintf(spillFailed, s.err)
	}
	note := fmt.Sprintf(spillSaved, lines, s.f.Name())
	if s.stopped {
		note += fmt.Sprintf(spillStopped, s.lim.spillMax)
	}
	return note
}
