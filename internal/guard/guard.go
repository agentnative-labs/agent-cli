// Package guard asks the agent-guard hook whether a shell command may run.
// Every failure blocks the command.
package guard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	exitBlock = 2

	// InstallURL is the install section of the agent-guard README.
	InstallURL = "https://github.com/agentnative-labs/agent-guard#install"

	// Grace period for a guard child that keeps stderr open after the guard exits.
	pipeWaitDelay = time.Second
)

var hookArgs = []string{"hook", "generic"}

// Same pattern agent-guard enforces for agent names.
var agentNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

type Guard struct {
	Command string
	Timeout time.Duration
}

type Decision struct {
	Allowed bool
	Reason  string
}

type payload struct {
	Command string `json:"command"`
	Cwd     string `json:"cwd"`
	Agent   string `json:"agent"`
}

func ValidAgentName(name string) bool {
	return agentNamePattern.MatchString(name)
}

func block(format string, args ...any) Decision {
	return Decision{Reason: fmt.Sprintf(format, args...)}
}

func (g Guard) Check(ctx context.Context, agent, cwd, command string) Decision {
	// JSON encoding would replace invalid bytes, so the guard would check different text than what runs.
	if !utf8.ValidString(command) {
		return block("agent-guard: command is not valid UTF-8, command blocked.")
	}
	if !ValidAgentName(agent) {
		return block("agent-guard: invalid agent name %q, command blocked.", agent)
	}
	input, err := json.Marshal(payload{Command: command, Cwd: cwd, Agent: agent})
	if err != nil {
		return block("agent-guard: could not build the payload, command blocked: %v", err)
	}

	runCtx, cancel := context.WithTimeout(ctx, g.Timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, g.Command, hookArgs...)
	cmd.Stdin = bytes.NewReader(input)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.WaitDelay = pipeWaitDelay
	err = cmd.Run()
	reason := strings.TrimSpace(stderr.String())

	var exitErr *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return block("agent-guard: cancelled, command blocked.")
	case errors.Is(runCtx.Err(), context.DeadlineExceeded):
		return block("agent-guard: timed out after %s, command blocked. Do not retry; tell the user.", g.Timeout)
	case err == nil:
		return Decision{Allowed: true}
	case errors.Is(err, exec.ErrNotFound), errors.Is(err, fs.ErrNotExist):
		return block("agent-guard: binary %q not found, every shell command is blocked. Do not retry; tell the user. Install: %s", g.Command, InstallURL)
	case errors.As(err, &exitErr) && exitErr.ExitCode() == exitBlock:
		if reason == "" {
			reason = "agent-guard: blocked (no reason given)."
		}
		return block("%s", reason)
	case errors.As(err, &exitErr) && exitErr.Exited():
		return block("agent-guard: guard exited with code %d, command blocked. %s", exitErr.ExitCode(), reason)
	default:
		return block("agent-guard: guard failed, command blocked: %v. %s", err, reason)
	}
}
