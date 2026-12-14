package tool

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	readMaxLines   = 2000
	readMaxBytes   = 50 * 1024
	readMaxLineLen = 500
	// With limit 1 the model asks for one line, so it may need all of a long one.
	readSingleLineLen = 8 * 1024
	binarySniffLen    = 8 * 1024
	lineEnd           = "\r\n"

	readLineSuffix   = " [%d bytes dropped; call read with limit=1 to see up to 8192 bytes of this line]"
	readSingleSuffix = " [%d bytes dropped; 8192 bytes is the most read returns for one line]"
	// imageTurnNote tells the model that images are dropped from the conversation when the turn ends.
	imageTurnNote = "The image is shown to you during this turn only; read the file again to see it in a later turn."
)

type Read struct {
	Cwd string
}

type readArgs struct {
	Path   string `json:"path"`
	Offset int    `json:"offset"`
	Limit  int    `json:"limit"`
}

func (Read) Name() string { return ReadName }

func (Read) Description() string {
	return "Read a text file with line numbers, or an image file (PNG, JPEG, GIF, WebP), which is shown to you. Use offset (1-based line) and limit to page through large text files."
}

func (Read) Schema() Schema {
	return Schema{
		Properties: map[string]Property{
			ArgPath:   {Type: TypeString},
			ArgOffset: {Type: TypeInteger, Description: "first line, 1-based"},
			ArgLimit:  {Type: TypeInteger, Description: "max lines"},
		},
		Required: []string{ArgPath},
	}
}

func (t Read) Run(ctx context.Context, call Call) Result {
	var a readArgs
	if err := json.Unmarshal(call.Args, &a); err != nil {
		return errorf("invalid arguments: %v", err)
	}
	path := resolvePath(t.Cwd, a.Path)
	if err := checkRegular(path, a.Path, false); err != nil {
		return errorf("%v", err)
	}
	f, err := openFile(path)
	if err != nil {
		return errorf("%v", err)
	}
	defer func() { _ = f.Close() }()

	r := bufio.NewReader(f)
	head, err := r.Peek(binarySniffLen)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, bufio.ErrBufferFull) {
		return errorf("%v", err)
	}
	if SniffImage(head) != "" {
		return readImage(ctx, f, r, a.Path)
	}
	if bytes.IndexByte(head, 0) >= 0 {
		return errorf("%s looks like a binary file; not reading it", a.Path)
	}

	offset := max(a.Offset, 1)
	limit := readMaxLines
	if a.Limit > 0 {
		limit = min(a.Limit, readMaxLines)
	}
	lineCap, suffix := readMaxLineLen, readLineSuffix
	if a.Limit == 1 {
		lineCap, suffix = readSingleLineLen, readSingleSuffix
	}
	var out strings.Builder
	lineNo, last := 0, 0
	more := false
	// Reading stops once the page is full; the line after it only tells that more follow.
	for !more {
		prefix, size, err := readLine(r, lineCap+1)
		if errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return errorf("%v", err)
		}
		lineNo++
		if lineNo < offset {
			continue
		}
		line, dropped := cutLine(string(prefix), size, lineCap)
		if dropped > 0 {
			line += fmt.Sprintf(suffix, dropped)
		}
		entry := fmt.Sprintf("%6d\t%s\n", lineNo, line)
		if more = lineNo-offset >= limit || out.Len()+len(entry) > readMaxBytes; !more {
			out.WriteString(entry)
			last = lineNo
		}
	}
	switch {
	case lineNo == 0:
		return Result{Text: "(empty file)"}
	case offset > lineNo:
		return errorf("offset %d is past the end of the file (%d lines)", offset, lineNo)
	case more:
		fmt.Fprintf(&out, "[more lines follow: showed lines %d-%d; call read with offset=%d to continue]\n", offset, last, last+1)
	}
	return Result{Text: out.String()}
}

// readImage ignores offset and limit: an image is returned whole. It reads the file that
// Run opened and checked, through r, so the file is never opened a second time.
func readImage(ctx context.Context, f *os.File, r io.Reader, name string) Result {
	data, err := readCapped(f, r)
	if err != nil {
		return errorf("%s: %v", name, err)
	}
	img, err := ProcessImage(ctx, f.Name(), data)
	if err != nil {
		return errorf("%s: %v", name, err)
	}
	return Result{Text: img.Describe(name) + ". " + imageTurnNote, Image: &img}
}

// readLine returns the first keep bytes and the full length of the next line, without its ending; io.EOF means none is left.
func readLine(r *bufio.Reader, keep int) (prefix []byte, size int, err error) {
	trailing := 0
	for {
		chunk, err := r.ReadSlice('\n')
		size += len(chunk)
		prefix = append(prefix, chunk[:min(len(chunk), keep-len(prefix))]...)
		// Line ending bytes may span chunks when a chunk holds nothing else.
		if t := len(chunk) - len(bytes.TrimRight(chunk, lineEnd)); t == len(chunk) {
			trailing += t
		} else {
			trailing = t
		}
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case err != nil && (size == 0 || !errors.Is(err, io.EOF)):
			return nil, 0, err
		}
		size -= trailing
		return prefix[:min(len(prefix), size)], size, nil
	}
}
