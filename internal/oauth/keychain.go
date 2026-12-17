package oauth

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

const (
	// SecurityPath is macOS's keychain command line tool.
	SecurityPath = "/usr/bin/security"
	// KeychainService is the service of every generic password item agent-cli writes.
	KeychainService = "agent-cli-signin"

	securityInteractive = "-i"
	cmdAdd              = "add-generic-password"
	cmdFind             = "find-generic-password"
	cmdDelete           = "delete-generic-password"
	optAccount          = "-a"
	optService          = "-s"
	optPassword         = "-w"
	optUpdate           = "-U"

	// securityMaxLine is security's interactive line buffer (MAX_LINE_LEN 4096 in
	// SecurityTool/macOS/security.c) less the terminator; a longer line is split into a
	// second command, so records are stored in chunks well below it.
	securityMaxLine = 4095
	chunkLen        = 3000
	maxChunks       = 32
	chunkSeparator  = "/"
	// exitNotFound is errSecItemNotFound as security reports it.
	exitNotFound = 44

	msgNotFound       = "could not be found"
	msgNoInteraction  = "User interaction is not allowed"
	msgLocked         = "locked"
	msgCommandFailure = ": returned "
)

var (
	// ErrNoSecurityTool means /usr/bin/security is missing, so the keychain cannot be used.
	ErrNoSecurityTool = errors.New(SecurityPath + " not found; the macOS keychain cannot be used")
	// ErrKeychainLocked means the keychain is locked or may not ask the user for access.
	ErrKeychainLocked = errors.New("the keychain is locked or cannot ask for access (User interaction is not allowed); unlock it, for example by signing in at the desktop, and try again")

	returnedLine = regexp.MustCompile(`(?m)^\S+: returned \d+$`)
)

// CommandResult is the outcome of one security run.
type CommandResult struct {
	Stdout, Stderr []byte
	ExitCode       int
}

// Runner runs security with args and stdin; err is only for a failure to start.
type Runner func(args []string, stdin []byte) (CommandResult, error)

// RunSecurity runs the real /usr/bin/security.
func RunSecurity(args []string, stdin []byte) (CommandResult, error) {
	cmd := exec.Command(SecurityPath, args...)
	var out, errOut bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(stdin), &out, &errOut
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		return CommandResult{out.Bytes(), errOut.Bytes(), exit.ExitCode()}, nil
	case errors.Is(err, fs.ErrNotExist) || errors.Is(err, exec.ErrNotFound):
		return CommandResult{}, ErrNoSecurityTool
	case err != nil:
		return CommandResult{}, err
	}
	return CommandResult{out.Bytes(), errOut.Bytes(), 0}, nil
}

// Keychain stores records as generic password items. A record is base64 encoded and
// split into items <name>/0, <name>/1, ...; the item <name> holds the chunk count.
// Secrets are written to security's standard input in interactive mode, never as
// arguments, so they do not show in the process list.
type Keychain struct {
	Run Runner
}

func (k Keychain) Load(name string) ([]byte, bool, error) {
	if err := checkName(name); err != nil {
		return nil, false, err
	}
	n, found, err := k.count(name)
	if err != nil || !found {
		return nil, found, err
	}
	var enc strings.Builder
	for i := range n {
		chunk, ok, err := k.find(chunkAccount(name, i))
		if err != nil {
			return nil, false, err
		}
		if !ok {
			return nil, false, fmt.Errorf("keychain item %s is incomplete; sign in again", name)
		}
		enc.WriteString(chunk)
	}
	data, err := base64.StdEncoding.DecodeString(enc.String())
	if err != nil {
		return nil, false, fmt.Errorf("keychain item %s is damaged; sign in again", name)
	}
	return data, true, nil
}

func (k Keychain) Save(name string, record []byte) error {
	if err := checkName(name); err != nil {
		return err
	}
	if len(record) == 0 {
		// An empty -w value would make security prompt for the password.
		return errors.New("refusing to store an empty credential record")
	}
	old, _, err := k.count(name)
	if err != nil {
		return err
	}
	chunks := split(base64.StdEncoding.EncodeToString(record))
	if len(chunks) > maxChunks {
		return fmt.Errorf("credential record for %s is too large for the keychain", name)
	}
	var script strings.Builder
	for i, c := range chunks {
		addLine(&script, chunkAccount(name, i), c)
	}
	// The count goes last, so an interrupted save never points at chunks not yet written.
	addLine(&script, name, strconv.Itoa(len(chunks)))
	for i := len(chunks); i < old; i++ {
		deleteLine(&script, chunkAccount(name, i))
	}
	if err := k.interactive(script.String(), chunks); err != nil {
		return err
	}
	// security's exit status reflects only its last command, so the write is read back.
	got, found, err := k.Load(name)
	if err != nil {
		return err
	}
	if !found || !bytes.Equal(got, record) {
		return fmt.Errorf("keychain item %s did not read back as written", name)
	}
	return nil
}

func (k Keychain) Delete(name string) error {
	if err := checkName(name); err != nil {
		return err
	}
	n, found, err := k.count(name)
	if err != nil || !found {
		return err
	}
	var script strings.Builder
	deleteLine(&script, name)
	for i := range n {
		deleteLine(&script, chunkAccount(name, i))
	}
	return k.interactive(script.String(), nil)
}

func (k Keychain) count(name string) (int, bool, error) {
	v, found, err := k.find(name)
	if err != nil || !found {
		return 0, found, err
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > maxChunks {
		return 0, false, fmt.Errorf("keychain item %s is damaged; sign in again", name)
	}
	return n, true, nil
}

// find reads one item; its value goes to stdout, so the arguments hold no secret.
func (k Keychain) find(account string) (string, bool, error) {
	res, err := k.Run([]string{cmdFind, optAccount, account, optService, KeychainService, optPassword}, nil)
	if err != nil {
		return "", false, err
	}
	if res.ExitCode == exitNotFound || (res.ExitCode != 0 && strings.Contains(string(res.Stderr), msgNotFound)) {
		return "", false, nil
	}
	if res.ExitCode != 0 {
		return "", false, keychainError(res, nil)
	}
	return strings.TrimRight(string(res.Stdout), "\n"), true, nil
}

func (k Keychain) interactive(script string, secrets []string) error {
	res, err := k.Run([]string{securityInteractive}, []byte(script))
	if err != nil {
		return err
	}
	if res.ExitCode != 0 || returnedLine.Match(res.Stderr) {
		return keychainError(res, secrets)
	}
	return nil
}

// keychainError maps security's report to an error without any line that holds a secret.
func keychainError(res CommandResult, secrets []string) error {
	stderr := string(res.Stderr)
	if strings.Contains(stderr, msgNoInteraction) || strings.Contains(strings.ToLower(stderr), msgLocked) {
		return ErrKeychainLocked
	}
	detail := ""
	for line := range strings.Lines(stderr) {
		line = strings.TrimSpace(line)
		if line == "" || strings.Contains(line, msgCommandFailure) || containsAny(line, secrets) {
			continue
		}
		detail = ": " + Clean(line)
		break
	}
	return fmt.Errorf("keychain access failed (security exit %d)%s", res.ExitCode, detail)
}

func containsAny(s string, subs []string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func addLine(b *strings.Builder, account, value string) {
	line := strings.Join([]string{cmdAdd, optUpdate, optAccount, account, optService, KeychainService, optPassword, value}, " ")
	if len(line) > securityMaxLine {
		panic("keychain command line exceeds security's buffer")
	}
	b.WriteString(line + "\n")
}

func deleteLine(b *strings.Builder, account string) {
	b.WriteString(strings.Join([]string{cmdDelete, optAccount, account, optService, KeychainService}, " ") + "\n")
}

func chunkAccount(name string, i int) string { return name + chunkSeparator + strconv.Itoa(i) }

func split(s string) []string {
	var out []string
	for len(s) > chunkLen {
		out = append(out, s[:chunkLen])
		s = s[chunkLen:]
	}
	return append(out, s)
}
