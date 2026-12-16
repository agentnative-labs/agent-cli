package tool

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	// DefaultOutlineTimeout bounds one ctags run.
	DefaultOutlineTimeout = 10 * time.Second

	outlineMaxFile   = 2 * mebibyte
	outlineMaxOutput = 4 * mebibyte
	outlineErrorTail = 300
	outlineWaitDelay = 500 * time.Millisecond

	ctagsOptionsNone = "--options=NONE"
	ctagsFormatJSON  = "--output-format=json"
	ctagsNoSort      = "--sort=no"
	// The fields add the line, end line, kind as a word, signature, scope kind and language.
	ctagsFields = "--fields=+neKSZl"
	ctagsOutput = "-f"
	ctagsStdout = "-"
	// ctagsNoticePrefix starts the notice ctags prints on every run when no options file is read.
	ctagsNoticePrefix = "ctags: Notice:"

	outlineMissing  = "outline needs Universal Ctags with JSON support: %s. Install it (macOS: brew install universal-ctags; Linux: the universal-ctags package), or read the file directly instead."
	outlineTooBig   = "%s is %.1f MiB; outline reads files up to %d MiB, use read with offset and limit instead"
	outlineFailed   = "ctags failed: %v: %s"
	outlineTimedOut = "ctags timed out after %s"
)

// Outline is the outline tool: the symbols of one source file with their line ranges, from
// Universal Ctags. Nothing is cached or indexed; every call runs ctags on that file.
type Outline struct {
	Cwd string
	// Timeout of zero means DefaultOutlineTimeout.
	Timeout time.Duration
	// HiddenEnv names variables kept out of ctags' environment, such as provider keys.
	HiddenEnv []string

	// lookPath finds the ctags candidates; nil means exec.LookPath. Tests inject fakes.
	lookPath func(string) (string, error)
	// The program is looked for until a search finishes, then the answer is kept (see program).
	mu        sync.Mutex
	found     bool
	searching chan struct{}
	ctags     string
	problem   string
}

type outlineArgs struct {
	Path string `json:"path"`
}

func (*Outline) Name() string { return OutlineName }

func (*Outline) Description() string {
	return "List the functions, classes and other symbols of one source file with their line ranges. Use it before reading a large file, then read only the range you need with read's offset and limit. It is computed fresh on every call."
}

func (*Outline) Schema() Schema {
	return Schema{
		Properties: map[string]Property{ArgPath: {Type: TypeString}},
		Required:   []string{ArgPath},
	}
}

func (t *Outline) Run(ctx context.Context, call Call) Result {
	var a outlineArgs
	if err := json.Unmarshal(call.Args, &a); err != nil {
		return errorf("invalid arguments: %v", err)
	}
	path := resolvePath(t.Cwd, a.Path)
	data, err := readSource(path, a.Path)
	if err != nil {
		return errorf("%v", err)
	}
	ctags, problem, err := t.program(ctx)
	if err != nil {
		return errorf("%v", err)
	}
	if problem != "" {
		return errorf(outlineMissing, problem)
	}
	out, err := t.runCtags(ctx, ctags, path)
	if err != nil {
		return errorf("%v", err)
	}
	cut := 0
	if out.truncated {
		cut = outlineMaxOutput
	}
	return Result{Text: outlineText(a.Path, countLines(data), parseCtagsTags(out.buf), cut)}
}

// readSource reads the file once through one open handle: it must be a regular file within the
// size cap, and the read stops one byte past the cap so a file that grows meanwhile cannot fill memory.
func readSource(path, name string) ([]byte, error) {
	// The path check comes first so a FIFO or device is never opened; O_NONBLOCK covers a swap after it.
	if err := checkRegular(path, name, false); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", name)
	}
	data, err := io.ReadAll(io.LimitReader(f, outlineMaxFile+1))
	if err != nil {
		return nil, err
	}
	if len(data) > outlineMaxFile {
		return nil, fmt.Errorf(outlineTooBig, name, float64(max(fi.Size(), int64(len(data))))/mebibyte, outlineMaxFile/mebibyte)
	}
	return data, nil
}

// runCtags returns ctags' standard output for one file; the path comes last because ctags
// rejects `--`, and it is absolute so it cannot look like an option.
func (t *Outline) runCtags(ctx context.Context, ctags, path string) (*headBuffer, error) {
	timeout := cmp.Or(t.Timeout, DefaultOutlineTimeout)
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, ctags, ctagsOptionsNone, ctagsFormatJSON, ctagsNoSort, ctagsFields, ctagsOutput, ctagsStdout, path)
	cmd.Dir = t.Cwd
	cmd.Env = childEnv(t.HiddenEnv)
	// Setsid makes the child a group leader so a hung helper dies with it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = outlineWaitDelay
	out, errTail := &headBuffer{limit: outlineMaxOutput}, &tailBuffer{limit: outlineErrorTail}
	cmd.Stdout, cmd.Stderr = out, errTail
	err := cmd.Run()
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case errors.Is(runCtx.Err(), context.DeadlineExceeded):
		return nil, fmt.Errorf(outlineTimedOut, timeout)
	case err != nil:
		return nil, fmt.Errorf(outlineFailed, err, stderrTail(errTail.buf))
	}
	return out, nil
}

// stderrTail is the end of ctags' error output on one line, without the routine notice.
func stderrTail(b []byte) string {
	var kept []string
	for _, line := range strings.Split(cleanText(string(b)), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), ctagsNoticePrefix) {
			kept = append(kept, line)
		}
	}
	return strings.Join(strings.Fields(strings.Join(kept, " ")), " ")
}
