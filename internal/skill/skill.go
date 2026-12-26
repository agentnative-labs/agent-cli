// Package skill discovers agentskills.io skills: one directory per skill with a SKILL.md file.
package skill

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v4"

	"github.com/agentnative-labs/agent-cli/internal/frontmatter"
)

const (
	FileName = "SKILL.md"

	keyName        = "name"
	keyDescription = "description"
)

type Skill struct {
	Name        string
	Description string
	// Path is the absolute path to SKILL.md.
	Path   string
	Body   string
	Source string
	// Hidden skills (disable-model-invocation) stay out of the catalog but can still be preloaded.
	Hidden bool
}

// Root is a directory holding skill directories, labelled with its source.
type Root struct {
	Dir    string
	Source string
}

type header struct {
	Name                   string `yaml:"name"`
	Description            string `yaml:"description"`
	DisableModelInvocation bool   `yaml:"disable-model-invocation"`
}

// Discover loads skills from the roots in order; on a name collision the earlier root wins.
// The result is sorted by name. Problems are returned as warnings, never as errors.
func Discover(roots ...Root) ([]Skill, []string) {
	var skills []Skill
	var warnings []string
	byName := map[string]int{}
	for _, root := range roots {
		entries, err := os.ReadDir(root.Dir)
		if err != nil {
			if !os.IsNotExist(err) {
				warnings = append(warnings, fmt.Sprintf("skills %s: %v", root.Dir, err))
			}
			continue
		}
		for _, e := range entries {
			path := filepath.Join(root.Dir, e.Name(), FileName)
			data, err := os.ReadFile(path)
			if err != nil {
				continue // not a skill directory
			}
			s, warn, ok := parse(data, path, e.Name())
			if warn != "" {
				warnings = append(warnings, warn)
			}
			if !ok {
				continue
			}
			s.Source = root.Source
			if i, dup := byName[s.Name]; dup {
				warnings = append(warnings, fmt.Sprintf("skill %s: %s ignored, %s definition %s wins", s.Name, path, skills[i].Source, skills[i].Path))
				continue
			}
			byName[s.Name] = len(skills)
			skills = append(skills, s)
		}
	}
	slices.SortFunc(skills, func(a, b Skill) int { return strings.Compare(a.Name, b.Name) })
	return skills, warnings
}

func hasControl(s string) bool {
	return strings.IndexFunc(s, unicode.IsControl) >= 0
}

func parse(data []byte, path, dirName string) (Skill, string, bool) {
	if hasControl(dirName) {
		return Skill{}, fmt.Sprintf("skill %q: directory name contains a control character, skipped", path), false
	}
	front, body, ok := frontmatter.Split(data)
	if !ok {
		return Skill{}, fmt.Sprintf("skill %s: no frontmatter, skipped", path), false
	}
	var h header
	if err := yaml.Load([]byte(front), &h); err != nil {
		// Descriptions often contain an unquoted colon, which strict YAML rejects.
		f := frontmatter.Lenient(front)
		h = header{Name: f[keyName], Description: f[keyDescription]}
	}
	if h.Description == "" {
		return Skill{}, fmt.Sprintf("skill %s: missing description or unparseable frontmatter, skipped", path), false
	}
	// The name is printed in the system prompt catalog, so it must stay on one line.
	h.Name = frontmatter.OneLine(h.Name)
	if hasControl(h.Name) {
		return Skill{}, fmt.Sprintf("skill %q: name contains a control character, skipped", path), false
	}
	warn := ""
	if h.Name == "" {
		h.Name = dirName
	} else if h.Name != dirName {
		warn = fmt.Sprintf("skill %s: name %q differs from its directory %q", path, h.Name, dirName)
	}
	return Skill{
		Name:        h.Name,
		Description: frontmatter.OneLine(h.Description),
		Path:        path,
		Body:        strings.TrimSpace(body),
		Hidden:      h.DisableModelInvocation,
	}, warn, true
}
