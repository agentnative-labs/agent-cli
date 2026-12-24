package snapshot

import (
	"context"
	"fmt"
	"strings"
)

// Status is how a file changed between two trees.
type Status string

const (
	StatusAdded    Status = "added"
	StatusModified Status = "modified"
	StatusDeleted  Status = "deleted"
	StatusRenamed  Status = "renamed"
)

// diff-tree --name-status letters; a type change (file to symlink) counts as modified.
const (
	letterAdded      = 'A'
	letterModified   = 'M'
	letterDeleted    = 'D'
	letterRenamed    = 'R'
	letterTypeChange = 'T'
)

var statusOf = map[byte]Status{
	letterAdded:      StatusAdded,
	letterModified:   StatusModified,
	letterDeleted:    StatusDeleted,
	letterRenamed:    StatusRenamed,
	letterTypeChange: StatusModified,
}

// Change is one changed file; OldPath is set for a rename.
type Change struct {
	Path    string
	OldPath string
	Status  Status
}

// Paths are the paths a diff of this change must name, so a rename shows as one.
func (c Change) Paths() []string {
	if c.OldPath != "" {
		return []string{c.OldPath, c.Path}
	}
	return []string{c.Path}
}

// Diff lists every file that differs between the trees from and to, with renames detected.
func (s *Store) Diff(ctx context.Context, root, from, to string) (changes []Change, err error) {
	if from == to {
		return nil, nil
	}
	err = s.with(ctx, root, false, func(ctx context.Context, p repo, _ bool) error {
		changes, err = p.diff(ctx, from, to)
		return err
	})
	return changes, err
}

// diff is Diff under a lock the caller holds.
func (p repo) diff(ctx context.Context, from, to string) ([]Change, error) {
	out, err := p.output(ctx, "diff-tree", "-r", "-z", "-M", "--name-status", from, to)
	if err != nil {
		return nil, err
	}
	return parseNameStatus(splitZ(out))
}

func parseNameStatus(fields []string) ([]Change, error) {
	var changes []Change
	for i := 0; i < len(fields); {
		letter := fields[i][0]
		status, ok := statusOf[letter]
		paths := 1
		if letter == letterRenamed {
			paths = 2
		}
		if !ok || i+paths >= len(fields) {
			return nil, fmt.Errorf("unexpected git diff-tree output %q", fields[i])
		}
		c := Change{Path: fields[i+paths], Status: status}
		if letter == letterRenamed {
			c.OldPath = fields[i+1]
		}
		i += paths + 1
		// A baseline taken before a file type was excluded still holds such files.
		oldTracked := c.OldPath != "" && !excludedFile(c.OldPath)
		switch {
		case excludedFile(c.Path):
			if !oldTracked {
				continue
			}
			c = Change{Path: c.OldPath, Status: StatusDeleted}
		case c.OldPath != "" && !oldTracked:
			c.OldPath, c.Status = "", StatusAdded
		}
		changes = append(changes, c)
	}
	return changes, nil
}

// Patch is the unified diff between the trees from and to, limited to paths when given.
// At most limit bytes are kept (no cap when limit is 0); complete is false when the patch was longer.
func (s *Store) Patch(ctx context.Context, root, from, to string, limit int, paths ...string) (patch string, complete bool, err error) {
	if from == to {
		return "", true, nil
	}
	var buf capWriter
	err = s.with(ctx, root, false, func(ctx context.Context, p repo, _ bool) error {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		buf = capWriter{limit: limit, full: cancel}
		args := append([]string{"diff-tree", "-r", "-M", "-p", "--no-color", "--no-ext-diff", "--no-textconv", from, to, "--"}, paths...)
		err := p.run(ctx, nil, &buf, args...)
		if buf.over {
			return nil
		}
		return err
	})
	return buf.b.String(), !buf.over, err
}

// capWriter keeps the first limit bytes and stops git once more arrive.
type capWriter struct {
	b     strings.Builder
	limit int
	over  bool
	full  func()
}

func (w *capWriter) Write(p []byte) (int, error) {
	if w.limit > 0 && w.b.Len()+len(p) > w.limit {
		w.b.Write(p[:w.limit-w.b.Len()])
		w.over = true
		w.full()
		return 0, fmt.Errorf("patch longer than %d bytes", w.limit)
	}
	w.b.Write(p)
	return len(p), nil
}
