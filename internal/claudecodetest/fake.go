// Package claudecodetest turns a test binary into a fake claude executable. The fake
// performs the MCP handshake and tool calls against the real in-process server and
// prints scripted stream-json, following a Script sent as the user prompt.
package claudecodetest

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const (
	binaryName    = "claude"
	recordPrefix  = "fake-claude-"
	recordExt     = ".json"
	toolPrefix    = "mcp__agentcli__"
	serverName    = "agentcli"
	connected     = "connected"
	failed        = "failed"
	flagMCPConfig = "--mcp-config"
	// sessionDir under HOME holds one empty file per session the fake stored.
	sessionDir = "fake-claude-sessions"
	// configWait bounds how long the fake waits for the bridge to remove its MCP config.
	configWait = 5 * time.Second
	configPoll = 5 * time.Millisecond
)

// Usage numbers the fake reports for every message. AssistantOutput and
// AssistantInput are the misleading snapshot on assistant lines.
const (
	Input           = 10
	CacheCreation   = 100
	CacheRead       = 1000
	Output          = 50
	AssistantInput  = 99999
	AssistantOutput = 1
)

type Script struct {
	// MCPStatus overrides the status reported for the server in the init line.
	MCPStatus string `json:"mcp_status,omitempty"`
	Version   string `json:"version,omitempty"`
	RateLimit string `json:"rate_limit,omitempty"`
	LongLine  int    `json:"long_line,omitempty"`
	Turns     []Turn `json:"turns"`
	// Result replaces the success result; NoResult prints none.
	Result   *Result `json:"result,omitempty"`
	NoResult bool    `json:"no_result,omitempty"`
	Stderr   string  `json:"stderr,omitempty"`
	ExitCode int     `json:"exit_code,omitempty"`
}

// Turn is one API message: text, then tool calls run concurrently or one by one.
type Turn struct {
	Text     string `json:"text,omitempty"`
	Thinking string `json:"thinking,omitempty"`
	Calls    []Call `json:"calls,omitempty"`
	Parallel bool   `json:"parallel,omitempty"`
	// ResultsFirst prints the tool results before message_stop.
	ResultsFirst bool `json:"results_first,omitempty"`
}

type Call struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

type Result struct {
	Subtype string `json:"subtype"`
	IsError bool   `json:"is_error"`
	Text    string `json:"text"`
}

// Block is a content block of the user line the fake received.
type Block struct {
	Type   string `json:"type"`
	Text   string `json:"text"`
	Source struct {
		Type      string `json:"type"`
		MediaType string `json:"media_type"`
		Data      string `json:"data"`
	} `json:"source"`
}

// Record is what one fake process saw, written to <cwd>/fake-claude-<pid>.json.
type Record struct {
	PID    int      `json:"pid"`
	Args   []string `json:"args"`
	Prompt string   `json:"prompt"`
	// Blocks are all content blocks of the user line, the text block first.
	Blocks []Block  `json:"blocks"`
	Env    []string `json:"env"`
	Config string   `json:"config"`
	// ConfigGone means the MCP config was removed after the init line, during the run.
	ConfigGone bool              `json:"config_gone"`
	Token      string            `json:"token"`
	Tools      []json.RawMessage `json:"tools"`
	Results    []string          `json:"results"`
	// RawResults are the tools/call results as received, in the order of Results.
	RawResults []json.RawMessage `json:"raw_results"`
	Done       bool              `json:"done"`
}

// Flag returns the value after name in Args.
func (r Record) Flag(name string) string {
	if i := slices.Index(r.Args, name); i >= 0 && i+1 < len(r.Args) {
		return r.Args[i+1]
	}
	return ""
}

// Main runs the fake and exits when the binary was started under the fake's name;
// call it first in TestMain.
func Main() {
	if filepath.Base(os.Args[0]) == binaryName {
		// syscall.Exit skips the race runtime's one second sleep on a zero exit; the
		// bridge clears the environment, so GORACE cannot turn it off.
		syscall.Exit(runFake(os.Args[1:]))
	}
}

// Install links a claude executable to the running test binary and returns its path.
func Install(t testing.TB) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), binaryName)
	if err := os.Symlink(self, path); err != nil {
		t.Fatal(err)
	}
	return path
}

// Prompt encodes a script as the user prompt.
func Prompt(s Script) string {
	data, _ := json.Marshal(s)
	return string(data)
}

// Records returns the records the fakes wrote into dir.
func Records(t testing.TB, dir string) []Record {
	t.Helper()
	paths, _ := filepath.Glob(filepath.Join(dir, recordPrefix+"*"+recordExt))
	var out []Record
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		var r Record
		if err := json.Unmarshal(data, &r); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

type fake struct {
	out    *bufio.Writer
	mu     sync.Mutex
	rec    Record
	url    string
	nextID int
}

// SessionPath is where the fake stores the session id; delete it to make a resume fail.
func SessionPath(home, id string) string {
	return filepath.Join(home, sessionDir, id)
}

func runFake(args []string) int {
	f := &fake{out: bufio.NewWriter(os.Stdout), rec: Record{PID: os.Getpid(), Args: args, Env: os.Environ()}}
	defer func() { _ = f.out.Flush() }()
	var script Script
	script, f.rec.Prompt, f.rec.Blocks = readScript()
	if id := f.rec.Flag("--resume"); id != "" {
		if _, err := os.Stat(SessionPath(os.Getenv("HOME"), id)); err != nil {
			return f.resumeNotFound(id)
		}
	}
	if id := f.rec.Flag("--session-id"); id != "" {
		_ = os.MkdirAll(filepath.Join(os.Getenv("HOME"), sessionDir), 0o700)
		_ = os.WriteFile(SessionPath(os.Getenv("HOME"), id), nil, 0o600)
	}
	status := connected
	if err := f.connect(); err != nil {
		status = failed
		fmt.Fprintln(os.Stderr, err)
	}
	f.save()
	if script.MCPStatus != "" {
		status = script.MCPStatus
	}
	f.print(map[string]any{"type": "system", "subtype": "init", "claude_code_version": script.Version,
		"mcp_servers": []map[string]string{{"name": serverName, "status": status}}})
	if status == connected {
		f.waitConfigGone()
	}
	if script.RateLimit != "" {
		f.print(map[string]any{"type": "rate_limit_event", "rate_limit_info": map[string]any{"status": script.RateLimit, "resetsAt": 1797244800}})
	}
	if script.LongLine > 0 {
		f.delta("text_delta", "text", strings.Repeat("x", script.LongLine))
	}
	last := ""
	for i, turn := range script.Turns {
		f.turn(i, turn)
		last = turn.Text
	}
	if !script.NoResult {
		res := Result{Subtype: "success", Text: last}
		if script.Result != nil {
			res = *script.Result
		}
		f.print(map[string]any{"type": "result", "subtype": res.Subtype, "is_error": res.IsError, "result": res.Text})
	}
	f.rec.Done = true
	f.save()
	_ = f.out.Flush()
	fmt.Fprint(os.Stderr, script.Stderr)
	return script.ExitCode
}

// waitConfigGone records whether the bridge removes the MCP config once it has read the init line.
func (f *fake) waitConfigGone() {
	for deadline := time.Now().Add(configWait); time.Now().Before(deadline); time.Sleep(configPoll) {
		if _, err := os.Stat(f.rec.Flag(flagMCPConfig)); errors.Is(err, os.ErrNotExist) {
			f.rec.ConfigGone = true
			f.save()
			return
		}
	}
}

// resumeNotFound prints what Claude Code 2.1.341 prints for an unknown --resume id,
// before any init line, and exits like it.
func (f *fake) resumeNotFound(id string) int {
	f.save()
	msg := "No conversation found with session ID: " + id
	f.print(map[string]any{"type": "result", "subtype": "error_during_execution", "is_error": true, "num_turns": 0,
		"session_id": id, "errors": []string{msg}, "startup_failure_reason": "resume_target_not_found"})
	fmt.Fprintln(os.Stderr, msg)
	return 1
}

// readScript returns the script, taken from the prompt's last line so a transcript
// block may precede it, the whole prompt and the content blocks.
func readScript() (Script, string, []Block) {
	var msg struct {
		Message struct {
			Content []Block `json:"content"`
		} `json:"message"`
	}
	line, _ := bufio.NewReader(os.Stdin).ReadBytes('\n')
	_ = json.Unmarshal(line, &msg)
	if len(msg.Message.Content) == 0 {
		return Script{}, "", nil
	}
	prompt := msg.Message.Content[0].Text
	last := prompt[strings.LastIndex(prompt, "\n")+1:]
	var s Script
	if json.Unmarshal([]byte(last), &s) != nil {
		s = Script{Turns: []Turn{{Text: last}}}
	}
	return s, prompt, msg.Message.Content
}

func (f *fake) turn(i int, t Turn) {
	usage := map[string]int{"input_tokens": Input, "cache_creation_input_tokens": CacheCreation, "cache_read_input_tokens": CacheRead, "output_tokens": AssistantOutput}
	f.event(map[string]any{"type": "message_start", "message": map[string]any{"id": fmt.Sprint("msg_", i), "usage": usage}})
	misleading := map[string]int{"input_tokens": AssistantInput, "output_tokens": AssistantOutput}
	if t.Thinking != "" {
		f.delta("thinking_delta", "thinking", t.Thinking)
	}
	if t.Text != "" {
		f.delta("text_delta", "text", t.Text)
		f.print(map[string]any{"type": "assistant", "message": map[string]any{"content": []map[string]string{{"type": "text", "text": t.Text}}, "usage": misleading}})
	}
	ids := make([]string, len(t.Calls))
	for j, c := range t.Calls {
		ids[j] = fmt.Sprintf("toolu_%d_%d", i, j)
		f.event(map[string]any{"type": "content_block_start", "content_block": map[string]any{"type": "tool_use", "id": ids[j], "name": toolPrefix + c.Name}})
		f.print(map[string]any{"type": "assistant", "message": map[string]any{"content": []map[string]any{{"type": "tool_use", "id": ids[j]}}, "usage": misleading}})
	}
	if !t.ResultsFirst {
		f.stop()
	}
	var wg sync.WaitGroup
	for j, c := range t.Calls {
		run := func() {
			text := f.callTool(c)
			f.print(map[string]any{"type": "user", "message": map[string]any{"content": []map[string]any{{"type": "tool_result", "tool_use_id": ids[j], "content": text}}}})
		}
		if t.Parallel {
			wg.Go(run)
		} else {
			run()
		}
	}
	wg.Wait()
	if t.ResultsFirst {
		f.stop()
	}
}

func (f *fake) stop() {
	f.event(map[string]any{"type": "message_delta", "usage": map[string]int{"output_tokens": Output}})
	f.event(map[string]any{"type": "message_stop"})
}

func (f *fake) delta(kind, field, text string) {
	f.event(map[string]any{"type": "content_block_delta", "delta": map[string]string{"type": kind, field: text}})
}

func (f *fake) event(ev map[string]any) {
	f.print(map[string]any{"type": "stream_event", "event": ev})
}

func (f *fake) print(v any) {
	data, _ := json.Marshal(v)
	f.mu.Lock()
	defer f.mu.Unlock()
	_, _ = f.out.Write(append(data, '\n'))
	_ = f.out.Flush()
}

func (f *fake) save() {
	f.mu.Lock()
	data, _ := json.Marshal(f.rec)
	f.mu.Unlock()
	_ = os.WriteFile(fmt.Sprint(recordPrefix, f.rec.PID, recordExt), data, 0o600)
}
