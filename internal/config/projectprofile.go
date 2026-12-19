package config

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	// projectsDir holds one profile choice per project: the name on line 1, the root on
	// line 2 for whoever reads the file by hand.
	projectsDir = "projects"
	// projectKeyLen is the number of hex characters of the root's sha256 naming the file.
	projectKeyLen = 16

	projectSuffixFormat = " (project %s)"
	lineBreak           = "\n"
)

// projectFile is where the choice for root lives; root is already resolved by the caller.
func projectFile(stateDir, root string) string {
	sum := sha256.Sum256([]byte(root))
	return filepath.Join(stateDir, projectsDir, hex.EncodeToString(sum[:])[:projectKeyLen])
}

// selectProject makes the stored choice of root the active profile and reports whether it did.
func (c *Config) selectProject(stateDir, root string) bool {
	path := projectFile(stateDir, root)
	data, err := os.ReadFile(path)
	name, _, _ := strings.Cut(string(data), lineBreak)
	return c.selectStored(strings.TrimSpace(name), err, SourceProject, path, fmt.Sprintf(projectSuffixFormat, root))
}

// SwitchProjectProfile checks name against the config at configPath and stores it for the
// project at root with an atomic write; it wins over the global choice in that project.
func SwitchProjectProfile(configPath, stateDir, root, name string) error {
	if err := checkRequested(configPath, name); err != nil {
		return err
	}
	return writeStateFile(projectFile(stateDir, root), name+lineBreak+root+lineBreak)
}

// ClearProjectProfile removes the choice stored for root; a missing file is not an error.
func ClearProjectProfile(stateDir, root string) error {
	if err := os.Remove(projectFile(stateDir, root)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
