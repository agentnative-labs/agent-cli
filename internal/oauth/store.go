package oauth

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
)

const (
	goosDarwin = "darwin"

	// CredentialsDir is the file store's directory under the state directory.
	CredentialsDir = "credentials"

	credentialsDirMode = 0o700
	credentialTemp     = ".credential-*"
	maxNameLen         = 64

	openerDarwin = "open"
	openerOther  = "xdg-open"
)

// Store keeps one opaque record per name; the caller owns the record's format.
type Store interface {
	Load(name string) (record []byte, found bool, err error)
	Save(name string, record []byte) error
	Delete(name string) error
}

// NewStore picks the credential store for goos: the macOS keychain, else files under stateDir.
func NewStore(goos, stateDir string) Store {
	if goos == goosDarwin {
		return Keychain{Run: RunSecurity}
	}
	return FileStore{Dir: filepath.Join(stateDir, CredentialsDir)}
}

// checkName keeps names usable as a file name and as a bare word in a security command line.
func checkName(name string) error {
	ok := name != "" && len(name) <= maxNameLen && name[0] != '.'
	for _, r := range name {
		ok = ok && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-')
	}
	if !ok {
		return fmt.Errorf("credential name %q must be 1 to %d letters, digits, dots, underscores or hyphens", name, maxNameLen)
	}
	return nil
}

// FileStore keeps each record in its own 0600 file in Dir (0700).
type FileStore struct {
	Dir string
}

func (s FileStore) Load(name string) ([]byte, bool, error) {
	if err := checkName(name); err != nil {
		return nil, false, err
	}
	data, err := os.ReadFile(filepath.Join(s.Dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

// Save writes a temp file and renames it, so a reader never sees half a record.
func (s FileStore) Save(name string, record []byte) error {
	if err := checkName(name); err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir, credentialsDirMode); err != nil {
		return err
	}
	f, err := os.CreateTemp(s.Dir, credentialTemp)
	if err != nil {
		return err
	}
	_, err = f.Write(record)
	if serr := f.Sync(); err == nil {
		err = serr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(s.Dir, name))
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

func (s FileStore) Delete(name string) error {
	if err := checkName(name); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(s.Dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// Opener shows url to the user; failing to is not fatal because the URL is printed too.
type Opener func(url string) error

// SystemOpener opens a URL with the desktop's handler for goos.
func SystemOpener(goos string) Opener {
	name := openerOther
	if goos == goosDarwin {
		name = openerDarwin
	}
	return func(url string) error {
		cmd := exec.Command(name, url)
		if err := cmd.Start(); err != nil {
			return err
		}
		go func() { _ = cmd.Wait() }()
		return nil
	}
}
