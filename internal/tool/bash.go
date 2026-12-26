package tool

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/guard"
)

const (
	bashPath     = "/bin/bash"
	bashExtraEnv = "GIT_TERMINAL_PROMPT=0"
	envPWD       = "PWD"
	envSep       = "="
	// A backgrounded grandchild can hold the output pipe open; stop waiting for it after this.
	bashWaitDelay = 500 * time.Millisecond
)

type Bash struct {
	Cwd        string
	Guard      guard.Guard
	Timeout    time.Duration
	MaxTimeout time.Duration
	// HiddenEnv names variables kept out of the command's environment, such as provider keys.
	HiddenEnv []string

	// limits is zero in production, which means defaultLimits; tests inject small ones.
	limits outputLimits
}

type bashArgs struct {
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

func (Bash) Name() string { return BashName }

func (Bash) Description() string {
	return "Run a shell command with bash in the working directory. Stdin is empty; stdout and stderr are combined. Long output is shortened; the notice names a file with the full text."
}

func (Bash) Schema() Schema {
	return Schema{
		Properties: map[string]Property{
			ArgCommand: {Type: TypeString},
			ArgTimeout: {Type: TypeInteger, Description: "seconds"},
		},
		Required: []string{ArgCommand},
	}
}

// childEnv is this process's environment without the hidden variables, such as provider keys.
func childEnv(hidden []string) []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, envSep)
		return slices.Contains(hidden, name)
	})
}

func (t Bash) Run(ctx context.Context, call Call) Result {
	var a bashArgs
	if err := json.Unmarshal(call.Args, &a); err != nil {
		return errorf("invalid arguments: %v", err)
	}
	if d := t.Guard.Check(ctx, call.Agent, t.Cwd, a.Command); !d.Allowed {
		return errorf("%s", d.Reason)
	}

	timeout := t.Timeout
	if a.Timeout > 0 {
		timeout = min(time.Duration(a.Timeout)*time.Second, t.MaxTimeout)
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, bashPath, "-c", a.Command)
	cmd.Dir = t.Cwd
	cmd.Stdin = nil // os/exec connects a nil Stdin to /dev/null
	// PWD is inherited from this process; reset it so the shell reports the session cwd.
	cmd.Env = append(childEnv(t.HiddenEnv), bashExtraEnv, envPWD+envSep+t.Cwd)
	// Setsid detaches the child from the terminal a TUI may own and makes it a process group leader.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = bashWaitDelay
	lim := t.limits
	if lim == (outputLimits{}) {
		lim = defaultLimits()
	}
	out := newReducer(lim)
	cmd.Stdout = out
	cmd.Stderr = out

	err := cmd.Run()
	text := out.finish()
	if text == "" {
		text = "(no output)"
	}
	var exitErr *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return errorf("%s\n[cancelled]", text)
	case errors.Is(runCtx.Err(), context.DeadlineExceeded):
		return errorf("%s\n[timed out after %s; process group killed]", text, timeout)
	case err == nil, errors.Is(err, exec.ErrWaitDelay):
		return Result{Text: text}
	case errors.As(err, &exitErr):
		return errorf("%s\n[exit code %d]", text, exitErr.ExitCode())
	default:
		return errorf("%s\n[failed to run: %v]", text, err)
	}
}
