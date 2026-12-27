// Package claudecode runs one agent run through the installed Claude Code CLI. Its
// built-in tools are off; agent-cli's tools reach it through an in-process MCP server.
package claudecode

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/agentnative-labs/agent-cli/internal/mcp"
)

const (
	// ServerName is the MCP server's name in Claude Code; tools appear as mcp__agentcli__<tool>.
	ServerName = "agentcli"

	flagPrint            = "-p"
	flagInputFormat      = "--input-format"
	flagOutputFormat     = "--output-format"
	formatStreamJSON     = "stream-json"
	flagVerbose          = "--verbose"
	flagPartialMessages  = "--include-partial-messages"
	flagTools            = "--tools"
	flagSettingSources   = "--setting-sources"
	flagStrictMCPConfig  = "--strict-mcp-config"
	flagMCPConfig        = "--mcp-config"
	flagAllowedTools     = "--allowedTools"
	flagPermissionMode   = "--permission-mode"
	permissionDontAsk    = "dontAsk"
	flagNoSlashCommands  = "--disable-slash-commands"
	flagNoSessionPersist = "--no-session-persistence"
	flagSessionID        = "--session-id"
	flagResume           = "--resume"
	// With the snapshot on (the default), a resumed session keeps the system prompt of its
	// first request even when a later launch passes another one (measured on 2.1.341);
	// off renders the prompt passed on each launch, so agent and AGENTS.md edits apply.
	flagPromptSnapshot = "--system-prompt-snapshot"
	snapshotOff        = "off"
	flagMaxTurns       = "--max-turns"
	flagModel          = "--model"
	flagEffort         = "--effort"
	flagAppendSystem   = "--append-system-prompt"
	flagSystemPrompt   = "--system-prompt"
	// flagReplayUser makes Claude Code echo each user line when it hands it to the model
	// and report its command_lifecycle; interactive runs only.
	flagReplayUser = "--replay-user-messages"
	// allowedToolsPattern must name the server: a bare mcp__* matches nothing.
	allowedToolsPattern = "mcp__" + ServerName + "__*"

	mcpTransportHTTP = "http"
	configPattern    = "agent-cli-mcp-*.json"
	configServersKey = "mcpServers"
	execBits         = 0o111

	envPath    = "PATH"
	envSep     = "="
	envEnable  = "1"
	envNoProxy = "NO_PROXY"
	// loopbackHosts keeps the request to the MCP server off any forwarded proxy.
	loopbackHosts = "127.0.0.1,localhost"
	listSep       = ","
	// basePath replaces the parent PATH: an entry with whitespace breaks Claude Code's keychain lookup.
	basePath     = "/usr/bin:/bin:/usr/sbin:/sbin:/opt/homebrew/bin:/usr/local/bin"
	pathListSep  = ":"
	envToolLimit = "MCP_TOOL_TIMEOUT"
	envToolIdle  = "CLAUDE_CODE_MCP_TOOL_IDLE_TIMEOUT"
	// toolTimeout keeps Claude Code waiting on a silent tool; its default gives up after
	// a few minutes while agent-cli keeps running the tool.
	toolTimeout = 2 * time.Hour

	stderrTail = 4 << 10
	// stopGrace is how long the process group has to exit after SIGTERM before SIGKILL.
	stopGrace = time.Second
)

// ErrNotExecutable marks a command that exists but cannot be started.
var ErrNotExecutable = errors.New("not an executable file")

var (
	// Efforts are the values Claude Code accepts for --effort.
	Efforts = []string{"low", "medium", "high", "xhigh", "max"}

	// inheritedEnv is forwarded when set; nothing named ANTHROPIC_* ever is.
	inheritedEnv = []string{
		"HOME", "USER", "LOGNAME", "LANG", "LC_ALL", "TMPDIR",
		"CLAUDE_CONFIG_DIR", "HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY", "https_proxy", "http_proxy", "all_proxy",
		"NODE_EXTRA_CA_CERTS", "SSL_CERT_FILE",
	}
	disabledFeatureEnv = []string{
		"CLAUDE_CODE_DISABLE_AUTO_MEMORY", "CLAUDE_CODE_DISABLE_CLAUDE_MDS", "DISABLE_AUTO_MEMORY", "DISABLE_CLAUDE_MDS",
		"DISABLE_GIT_INSTRUCTIONS", "CLAUDE_CODE_DISABLE_GIT_INSTRUCTIONS", "DISABLE_NONESSENTIAL_TRAFFIC",
	}
	fallbackDirs = []string{"/opt/homebrew/bin", "/usr/local/bin"}
	userBinDir   = filepath.Join(".local", "bin")
)

// ErrPromptTooLarge is returned when the system prompt does not fit on the command line.
var ErrPromptTooLarge = errors.New("the system prompt is too large for the claude-code provider (argument list too long)")

type Params struct {
	// Command is the provider's command key: a path, or a name looked up on PATH and in common install directories.
	Command string
	// AppendSystemPrompt keeps Claude Code's own system prompt and appends SystemPrompt to it.
	AppendSystemPrompt bool
	SystemPrompt       string
	Prompt             string
	// Images are sent with the prompt, after its text block.
	Images   []mcp.Image
	Model    string
	Effort   string
	MaxTurns int
	Cwd      string
	Tools    []mcp.Tool
	Call     mcp.Handler
	// SessionID starts a stored Claude Code session and Resume continues one; with
	// neither, nothing is stored.
	SessionID, Resume string
	// Queue, when set, makes the run interactive: stdin stays open for the queue's messages
	// and the run ends only when nothing is left waiting (see interactive.go).
	Queue Queue
}

// Run serves the tools, runs Claude Code once and returns its final text. It returns
// only after the process group is gone and every tool call has returned. kept reports
// whether Claude Code holds the session afterwards: it sent a result that is not a
// login or resume failure, the run was cancelled after its init line, or an interactive
// process failed after Claude Code took one of its messages or finished one of its turns.
func Run(ctx context.Context, p Params, sink Sink) (text string, kept bool, err error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	bin, err := findBinary(p.Command)
	if err != nil {
		return "", false, err
	}
	srv, err := mcp.Start(ctx, p.Tools, p.Call)
	if err != nil {
		return "", false, err
	}
	defer srv.Shutdown()
	cfgPath, err := writeMCPConfig(srv)
	if err != nil {
		return "", false, err
	}
	// The file holds the token; Claude Code has read it once it reports the server
	// connected, and the agent's own tools must not find it after that.
	removeConfig := func() { _ = os.Remove(cfgPath) }
	defer removeConfig()
	return execute(ctx, bin, arguments(p, cfgPath), p, sink, removeConfig, srv.CancelCalls)
}

func execute(parent context.Context, bin string, args []string, p Params, sink Sink, onConnected, cancelCalls func()) (string, bool, error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	cmd := exec.Command(bin, args...)
	cmd.Dir = p.Cwd
	cmd.Env = environment(bin)
	stderr := &tailBuffer{max: stderrTail}
	cmd.Stderr = stderr
	// Setsid gives the process its own group and detaches it from a terminal the TUI owns.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return "", false, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return "", false, err
	}
	if err := cmd.Start(); err != nil {
		if errors.Is(err, syscall.E2BIG) {
			return "", false, ErrPromptTooLarge
		}
		return "", false, fmt.Errorf("start %s: %w", bin, err)
	}
	in := newStdinWriter(stdin)
	// Closed on every path, so neither the child nor the writer waits on stdin forever.
	defer in.close()
	exited := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		stopOnCancel(ctx, cmd.Process.Pid, exited)
	}()
	pr := newParser(ctx, sink, onConnected)
	var d *driver
	var fatal error
	if p.Queue == nil {
		in.send(userMessage("", p.Prompt, p.Images))
		in.close()
		if fatal = pr.read(bufio.NewReader(stdout)); fatal != nil {
			cancel()
			_, _ = io.Copy(io.Discard, stdout)
		}
	} else {
		d = newDriver(pr, in, p, sink, cancelCalls)
		lines := readLines(bufio.NewReader(stdout))
		if fatal = d.run(lines); fatal != nil {
			cancel()
			for range lines {
			}
		}
	}
	in.close()
	waitErr := cmd.Wait()
	close(exited)
	<-stopped
	in.wait()
	result, taken := pr.result, false
	if d != nil {
		result, taken = d.end(), d.taken
	}
	switch {
	case parent.Err() != nil:
		return "", pr.connected, parent.Err()
	case fatal != nil:
		return "", taken, fatal
	case result != nil:
		text, err := result.outcome()
		return text, !errors.As(err, new(NotLoggedInError)) && !errors.Is(err, ErrSessionNotFound), err
	}
	return "", taken, fmt.Errorf("claude code exited without a result (%v); stderr: %s", waitErr, strings.TrimSpace(string(stderr.buf)))
}

// stopOnCancel sends SIGTERM to the process group on cancellation and SIGKILL after a grace period.
func stopOnCancel(ctx context.Context, pid int, exited <-chan struct{}) {
	select {
	case <-exited:
		return
	case <-ctx.Done():
	}
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	select {
	case <-exited:
	case <-time.After(stopGrace):
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}

func arguments(p Params, cfgPath string) []string {
	args := []string{
		flagPrint, flagInputFormat, formatStreamJSON, flagOutputFormat, formatStreamJSON, flagVerbose, flagPartialMessages,
		flagTools, "", flagSettingSources, "", flagStrictMCPConfig, flagMCPConfig, cfgPath,
		flagAllowedTools, allowedToolsPattern, flagPermissionMode, permissionDontAsk,
		flagNoSlashCommands, flagMaxTurns, strconv.Itoa(p.MaxTurns), flagModel, p.Model,
	}
	switch {
	case p.Resume != "":
		args = append(args, flagResume, p.Resume, flagPromptSnapshot, snapshotOff)
	case p.SessionID != "":
		args = append(args, flagSessionID, p.SessionID, flagPromptSnapshot, snapshotOff)
	default:
		args = append(args, flagNoSessionPersist)
	}
	if p.Queue != nil {
		args = append(args, flagReplayUser)
	}
	if p.Effort != "" {
		args = append(args, flagEffort, p.Effort)
	}
	// Nothing to add: Claude Code's own system prompt stays, also with AppendSystemPrompt off.
	if p.SystemPrompt == "" {
		return args
	}
	promptFlag := flagSystemPrompt
	if p.AppendSystemPrompt {
		promptFlag = flagAppendSystem
	}
	return append(args, promptFlag, p.SystemPrompt)
}

func environment(bin string) []string {
	path := basePath
	// Leaving out a directory with whitespace is safe: the binary starts by its absolute path.
	if dir := filepath.Dir(bin); !strings.ContainsFunc(dir, unicode.IsSpace) {
		path = dir + pathListSep + path
	}
	env := []string{envPath + envSep + path}
	for _, name := range inheritedEnv {
		if v := os.Getenv(name); v != "" {
			env = append(env, name+envSep+v)
		}
	}
	for _, name := range []string{envNoProxy, strings.ToLower(envNoProxy)} {
		hosts := loopbackHosts
		if v := os.Getenv(name); v != "" {
			hosts = v + listSep + hosts
		}
		env = append(env, name+envSep+hosts)
	}
	for _, name := range disabledFeatureEnv {
		env = append(env, name+envSep+envEnable)
	}
	ms := strconv.FormatInt(toolTimeout.Milliseconds(), 10)
	return append(env, envToolLimit+envSep+ms, envToolIdle+envSep+ms)
}

// FindBinary resolves a provider's command the way Run does, without starting it.
func FindBinary(command string) (string, error) { return findBinary(command) }

func findBinary(command string) (string, error) {
	if strings.ContainsRune(command, filepath.Separator) {
		return filepath.Abs(command)
	}
	if path, err := exec.LookPath(command); err == nil {
		return filepath.Abs(path)
	}
	dirs := fallbackDirs
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append([]string{filepath.Join(home, userBinDir)}, dirs...)
	}
	for _, dir := range dirs {
		path := filepath.Join(dir, command)
		if CheckExecutable(path) == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("claude code binary %q not found on PATH or in %s; set the provider's command key to its path", command, strings.Join(dirs, ", "))
}

// CheckExecutable wants a regular file with an execute bit. FindBinary does not check a command
// given as a path, so callers that do not start it need this.
func CheckExecutable(path string) error {
	fi, err := os.Stat(path)
	switch {
	case err != nil:
		return err
	case !fi.Mode().IsRegular():
		return fmt.Errorf("%w: not a regular file", ErrNotExecutable)
	case fi.Mode().Perm()&execBits == 0:
		return fmt.Errorf("%w: no execute permission", ErrNotExecutable)
	}
	return nil
}

type mcpServerEntry struct {
	Type    string            `json:"type"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
}

// writeMCPConfig puts the server's token in a 0600 file so it never shows on the command line.
func writeMCPConfig(srv *mcp.Server) (string, error) {
	data, err := json.Marshal(map[string]map[string]mcpServerEntry{configServersKey: {ServerName: {
		Type: mcpTransportHTTP, URL: srv.URL, Headers: srv.AuthHeader(),
	}}})
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp("", configPattern)
	if err != nil {
		return "", fmt.Errorf("mcp config: %w", err)
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", fmt.Errorf("mcp config: %w", err)
	}
	return f.Name(), nil
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	buf []byte
	max int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.max; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
	}
	return len(p), nil
}
