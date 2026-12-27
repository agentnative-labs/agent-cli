// Package session stores chat conversations so they can be resumed.
package session

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/llm"
)

const (
	FormatVersion = 1

	appDir      = "agent-cli"
	sessionsDir = "sessions"
	fileExt     = ".json"
	tempPattern = ".*.tmp"
	dirMode     = 0o700
	fileMode    = 0o600
	titleMaxLen = 80
	shortIDLen  = 8

	// UUID version 4: the high nibble of byte 6 is the version, the top bits of byte 8 the RFC 4122 variant.
	uuidVersionByte = 6
	uuidVersionMask = 0x0f
	uuidVersion4    = 0x40
	uuidVariantByte = 8
	uuidVariantMask = 0x3f
	uuidVariantRFC  = 0x80
)

// ErrExists is returned by Store.Create when the session id is already taken.
var ErrExists = errors.New("session already exists")

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Meta is everything but the messages, enough to list and pick a session.
type Meta struct {
	Version int        `json:"version"`
	ID      string     `json:"id"`
	Cwd     string     `json:"cwd"`
	Agent   string     `json:"agent"`
	Model   string     `json:"model"`
	Created time.Time  `json:"created"`
	Updated time.Time  `json:"updated"`
	Title   string     `json:"title"`
	Usage   *llm.Usage `json:"usage,omitempty"`
	// CallerID marks an id chosen by the caller with --session-id; /clear then keeps it.
	CallerID bool `json:"caller_id,omitempty"`
	// ClaudeCode is absent until a turn ran on a claude-code provider.
	ClaudeCode *ClaudeCode `json:"claude_code,omitempty"`
}

// ClaudeCode is the Claude Code session that holds the conversation's transcript for
// the claude-code provider named Provider.
type ClaudeCode struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	// Seen is how many stored messages that session already contains.
	Seen int `json:"seen"`
}

// Session is a stored conversation without its system message, which is rebuilt
// from the current agent definition on resume. Its JSON form is in stored.go.
type Session struct {
	Meta
	Messages []llm.Message
}

// Summary is a listed session.
type Summary struct {
	Meta
	MessageCount int
}

// Store is a directory of session files named <id>.json.
type Store struct {
	Dir string
}

// DefaultDir is $XDG_STATE_HOME/agent-cli/sessions, falling back to ~/.local/state.
func DefaultDir() (string, error) {
	if dir := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, appDir, sessionsDir), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate session directory: %w", err)
	}
	return filepath.Join(home, ".local", "state", appDir, sessionsDir), nil
}

// NewID returns a random UUID version 4.
func NewID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails
	b[uuidVersionByte] = b[uuidVersionByte]&uuidVersionMask | uuidVersion4
	b[uuidVariantByte] = b[uuidVariantByte]&uuidVariantMask | uuidVariantRFC
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// ShortID is the id prefix shown in the chat header.
func ShortID(id string) string {
	return id[:min(len(id), shortIDLen)]
}

// CanonicalDir resolves symlinks so one directory reached by two paths matches itself.
func CanonicalDir(dir string) string {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	return filepath.Clean(dir)
}

// Title is the user's first message on one line, truncated.
func Title(msgs []llm.Message) string {
	for _, m := range msgs {
		if m.Role == llm.RoleUser && !m.Synthetic {
			title := []rune(strings.Join(strings.Fields(m.Content), " "))
			return string(title[:min(len(title), titleMaxLen)])
		}
	}
	return ""
}

// New starts a session; nothing is written until the first save.
func New(cwd, agent string, now time.Time) *Session {
	return &Session{Meta: Meta{Version: FormatVersion, ID: NewID(), Cwd: cwd, Agent: agent, Created: now, Updated: now}}
}

// Recorder keeps one chat's session file up to date.
type Recorder struct {
	Store   Store
	Session *Session
	Now     func() time.Time
}

// WithoutSystem returns msgs without the system message the agent loop keeps in front.
func WithoutSystem(msgs []llm.Message) []llm.Message {
	if len(msgs) > 0 && msgs[0].Role == llm.RoleSystem {
		return msgs[1:]
	}
	return msgs
}

// Save stores msgs without their system message and without images, which the agent
// loop drops at turn end anyway; an empty conversation is not written.
func (r *Recorder) Save(msgs []llm.Message, cc *ClaudeCode, model string, usage *llm.Usage) error {
	msgs = llm.WithoutImages(WithoutSystem(msgs))
	if len(msgs) == 0 {
		return nil
	}
	s := r.Session
	s.Messages, s.ClaudeCode, s.Model, s.Usage, s.Updated = msgs, cc, model, usage, r.Now()
	if s.Title == "" {
		s.Title = Title(msgs)
	}
	return r.Store.Save(s)
}

// SetAgent records the primary agent a resume should pick; Save and Reset write it, and a
// Reset to a new session carries it over.
func (r *Recorder) SetAgent(name string) {
	r.Session.Agent = name
}

// Reset clears the conversation. A generated id moves to a new session, whose id is returned;
// a caller-chosen id stays and its file is emptied in place, which returns "".
func (r *Recorder) Reset() (string, error) {
	s := r.Session
	if !s.CallerID {
		r.Session = New(s.Cwd, s.Agent, r.Now())
		return r.Session.ID, nil
	}
	s.Messages, s.Title, s.Usage, s.ClaudeCode, s.Updated = []llm.Message{}, "", nil, nil, r.Now()
	return "", r.Store.Save(s)
}

// Save writes the session through a temporary file and a rename, so a crash never
// leaves a half-written file.
func (s Store) Save(sess *Session) error {
	return s.write(sess, os.Rename)
}

// Create stores a new, possibly empty session under a caller-chosen id, which it validates
// and lower-cases. It fails with ErrExists, leaving the existing file untouched, when the id
// is taken. A hard link refuses to replace.
func (s Store) Create(sess *Session) error {
	id, err := ParseID(sess.ID)
	if err != nil {
		return err
	}
	sess.ID, sess.CallerID = id, true
	if sess.Messages == nil {
		sess.Messages = []llm.Message{}
	}
	err = s.write(sess, func(tmp, path string) error {
		defer func() { _ = os.Remove(tmp) }()
		return os.Link(tmp, path)
	})
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%w: %s", ErrExists, sess.ID)
	}
	return err
}

// ParseID checks a caller-chosen id: a canonical UUID of any version, returned lower-cased.
func ParseID(id string) (string, error) {
	if !uuidPattern.MatchString(id) {
		return "", fmt.Errorf("%q is not a UUID (8-4-4-4-12 hexadecimal)", id)
	}
	return strings.ToLower(id), nil
}

// write publishes the temporary file under the session's name with publish.
func (s Store) write(sess *Session, publish func(tmp, path string) error) error {
	data, err := json.Marshal(sess)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir, dirMode); err != nil {
		return err
	}
	f, err := os.CreateTemp(s.Dir, sess.ID+tempPattern)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	err = errors.Join(err, f.Chmod(fileMode), f.Close())
	if err == nil {
		err = publish(f.Name(), s.path(sess.ID))
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return fmt.Errorf("save session: %w", err)
	}
	return nil
}

// Load reads one session by full id.
func (s Store) Load(id string) (*Session, error) {
	var sess Session
	if err := readFile(s.path(id), &sess, &sess.Version); err != nil {
		return nil, err
	}
	return &sess, nil
}

// List returns the sessions in cwd, or all when cwd is empty, newest first, plus one
// warning per file that could not be read.
func (s Store) List(cwd string) ([]Summary, []string, error) {
	paths, err := filepath.Glob(filepath.Join(s.Dir, "*"+fileExt))
	if err != nil {
		return nil, nil, err
	}
	var out []Summary
	var warnings []string
	for _, path := range paths {
		var v struct {
			Meta
			// Empty structs count the messages without keeping them.
			Messages []struct{} `json:"messages"`
		}
		if err := readFile(path, &v, &v.Version); err != nil {
			warnings = append(warnings, err.Error()+"; skipped")
			continue
		}
		if cwd == "" || v.Cwd == cwd {
			out = append(out, Summary{Meta: v.Meta, MessageCount: len(v.Messages)})
		}
	}
	slices.SortFunc(out, func(a, b Summary) int { return b.Updated.Compare(a.Updated) })
	return out, warnings, nil
}

// Latest loads the most recently updated session in cwd that has messages, so a session a
// host created and never used does not hide the last real conversation. It returns the skip warnings.
func (s Store) Latest(cwd string) (*Session, []string, error) {
	list, warnings, err := s.List(cwd)
	if err != nil {
		return nil, nil, err
	}
	i := slices.IndexFunc(list, func(sum Summary) bool { return sum.MessageCount > 0 })
	if i < 0 {
		return nil, warnings, fmt.Errorf("no session to continue in %s", cwd)
	}
	sess, err := s.Load(list[i].ID)
	return sess, warnings, err
}

// Resolve loads the session whose id is prefix or the only one starting with it,
// matching file names, so only the matched file is read.
func (s Store) Resolve(prefix string) (*Session, error) {
	paths, err := filepath.Glob(filepath.Join(s.Dir, "*"+fileExt))
	if err != nil {
		return nil, err
	}
	var all, matches []string
	for _, path := range paths {
		id := strings.TrimSuffix(filepath.Base(path), fileExt)
		if id == prefix {
			return s.Load(id)
		}
		if all = append(all, id); strings.HasPrefix(id, prefix) {
			matches = append(matches, id)
		}
	}
	switch len(matches) {
	case 1:
		return s.Load(matches[0])
	case 0:
		return nil, fmt.Errorf("no session matches %q; sessions: %s", prefix, strings.Join(all, ", "))
	}
	return nil, fmt.Errorf("session id %q is ambiguous; candidates: %s", prefix, strings.Join(matches, ", "))
}

func (s Store) path(id string) string {
	return filepath.Join(s.Dir, id+fileExt)
}

// readFile decodes a session file into v, whose version field is version.
func readFile(path string, v any, version *int) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("session %s: %w", path, err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("session %s: invalid JSON: %w", path, err)
	}
	if *version != FormatVersion {
		return fmt.Errorf("session %s: unknown format version %d (want %d)", path, *version, FormatVersion)
	}
	return nil
}
