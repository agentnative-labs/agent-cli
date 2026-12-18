package toollog

import (
	"bufio"
	"errors"
	"io/fs"
	"os"
	"strings"
	"time"
)

// ToolStats counts the calls of one tool.
type ToolStats struct {
	Calls  int
	Errors int
	// Agents maps an agent name to its calls of this tool.
	Agents map[string]int
}

// Summary aggregates a log file.
type Summary struct {
	// Tools is keyed by tool name.
	Tools map[string]*ToolStats
	// Earliest is the oldest timestamp read; zero for an empty log.
	Earliest time.Time
}

// Read aggregates the file at path. Malformed lines are skipped and a missing file
// is an empty summary.
func Read(path string) (Summary, error) {
	s := Summary{Tools: map[string]*ToolStats{}}
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		s.add(sc.Text())
	}
	return s, sc.Err()
}

func (s *Summary) add(line string) {
	fields := strings.Split(line, separator)
	if len(fields) != fieldCnt {
		return
	}
	ts, err := time.Parse(time.RFC3339, fields[0])
	agent, name, status := fields[1], fields[2], fields[3]
	if err != nil || name == "" || (status != StatusOK && status != StatusError) {
		return
	}
	if s.Earliest.IsZero() || ts.Before(s.Earliest) {
		s.Earliest = ts
	}
	st := s.Tools[name]
	if st == nil {
		st = &ToolStats{Agents: map[string]int{}}
		s.Tools[name] = st
	}
	st.Calls++
	st.Agents[agent]++
	if status == StatusError {
		st.Errors++
	}
}
