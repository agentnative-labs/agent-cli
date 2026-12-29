package snapshot

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
)

// mixIndexFileName is a temporary index, so building a mixed tree leaves the snapshot index alone.
const mixIndexFileName = "agentcli-mix-index"

// The fields of a diff-tree --raw record ":oldmode newmode oldid newid status".
const (
	rawPrefix      = ":"
	rawOldMode     = 0
	rawOldID       = 2
	rawRecordParts = 5
)

// Mix returns the tree to with every change in keep undone, so those files are as in from
// and a later diff from the result to to lists them again. Without keep it is to itself. A kept
// path that does not differ between from and to has nothing to undo.
func (s *Store) Mix(ctx context.Context, root, from, to string, keep []Change) (tree string, err error) {
	if len(keep) == 0 {
		return to, nil
	}
	err = s.with(ctx, root, false, func(ctx context.Context, p repo, _ bool) error {
		p.index = mixIndexFileName
		defer func() { _ = os.Remove(p.indexFile()) }()
		// Without renames every path has its own record, so a kept rename is two entries.
		raw, err := p.output(ctx, "diff-tree", "-r", "-z", "--raw", "--no-renames", from, to)
		if err != nil {
			return err
		}
		entries, err := oldEntries(splitZ(raw), keep)
		if err != nil {
			return err
		}
		if err := p.run(ctx, nil, nil, "read-tree", to); err != nil {
			return err
		}
		if err := p.run(ctx, entries, nil, "update-index", "-z", "--index-info"); err != nil {
			return err
		}
		out, err := p.output(ctx, "write-tree")
		tree = string(bytes.TrimSpace(out))
		return err
	})
	return tree, err
}

// oldEntries renders the old side of the kept paths as update-index --index-info input. An
// added path has old mode 0 there, which --index-info takes as a removal.
func oldEntries(fields []string, keep []Change) ([]byte, error) {
	kept := map[string]bool{}
	for _, c := range keep {
		for _, path := range c.Paths() {
			kept[path] = true
		}
	}
	var out bytes.Buffer
	for i := 0; i < len(fields); i += 2 {
		record := strings.Fields(strings.TrimPrefix(fields[i], rawPrefix))
		if len(record) != rawRecordParts || i+1 >= len(fields) {
			return nil, fmt.Errorf("unexpected git diff-tree output %q", fields[i])
		}
		if path := fields[i+1]; kept[path] {
			fmt.Fprintf(&out, "%s %s\t%s\x00", record[rawOldMode], record[rawOldID], path)
		}
	}
	return out.Bytes(), nil
}
