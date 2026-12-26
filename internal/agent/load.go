package agent

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/frontmatter"
	"github.com/agentnative-labs/agent-cli/internal/guard"
	"github.com/agentnative-labs/agent-cli/internal/skill"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const (
	SourceEmbedded = "embedded"
	SourceUser     = "user"
	SourceProject  = "project"

	agentsDirName = ".agents"
	agentsSubdir  = "agents"
	skillsSubdir  = "skills"
	agentFileExt  = ".md"

	keyCatalog      = "catalog"
	keyInstructions = "instructions"
	keyReview       = "review"

	// projectAgentsToken inside agent(...) stands for every callable project-level agent.
	projectAgentsToken = "project:*"
)

// Catalog is everything loaded from the user and project .agents directories.
type Catalog struct {
	Agents   map[string]Definition
	Skills   []skill.Skill
	Warnings []string
	// UserDir is ~/.agents; empty when no home directory is known.
	UserDir string
}

type fileHeader struct {
	Name         string `yaml:"name"`
	Description  string `yaml:"description"`
	Model        string `yaml:"model"`
	Effort       string `yaml:"effort"`
	Tools        any    `yaml:"tools"`
	Skills       any    `yaml:"skills"`
	Catalog      any    `yaml:"catalog"`
	Instructions any    `yaml:"instructions"`
	Review       any    `yaml:"review"`
}

type root struct {
	dir    string
	source string
}

// Load reads agents and skills from <home>/.agents and <cwd>/.agents. An empty home
// skips the user level. Problems become warnings; a file that cannot be used is skipped.
func Load(cfg *config.Config, home, cwd string) *Catalog {
	c := &Catalog{Agents: map[string]Definition{DefaultName: builtinDefault}}
	var roots []root
	if home != "" {
		c.UserDir = filepath.Join(home, agentsDirName)
		roots = append(roots, root{c.UserDir, SourceUser})
	}
	// Running in the home directory must not load the user level twice.
	if project := filepath.Join(cwd, agentsDirName); project != c.UserDir {
		roots = append(roots, root{project, SourceProject})
	}
	var skillRoots []skill.Root
	for _, r := range roots {
		skillRoots = append(skillRoots, skill.Root{Dir: filepath.Join(r.dir, skillsSubdir), Source: r.source})
	}
	c.Skills, c.Warnings = skill.Discover(skillRoots...)
	for _, r := range roots {
		c.loadDir(filepath.Join(r.dir, agentsSubdir), r.source)
	}
	c.resolve(cfg)
	return c
}

// Usable reports the names of agents that loaded without errors, sorted.
func (c *Catalog) Usable() []string {
	var names []string
	for _, name := range slices.Sorted(maps.Keys(c.Agents)) {
		if c.Agents[name].Err == nil {
			names = append(names, name)
		}
	}
	return names
}

func (c *Catalog) warn(format string, args ...any) {
	c.Warnings = append(c.Warnings, fmt.Sprintf(format, args...))
}

func (c *Catalog) loadDir(dir, source string) {
	paths, err := filepath.Glob(filepath.Join(dir, "*"+agentFileExt))
	if err != nil {
		c.warn("agents %s: %v", dir, err)
		return
	}
	for _, path := range paths {
		d, err := parseFile(path)
		if err != nil {
			c.warn("agent file %s: %v; skipped", path, err)
			continue
		}
		d.Source = source
		// The user level wins: a cloned repository must not replace the owner's agents,
		// since the file tools are not guarded. Only the user may replace the embedded default.
		if prev, ok := c.Agents[d.Name]; ok && (prev.Source != SourceEmbedded || source != SourceUser) {
			c.warn("agent %s: %s ignored, %s definition wins", d.Name, path, prev.Source)
			continue
		}
		// A cloned repository must not mark its own agent as the one whose review counts.
		if d.Review && source == SourceProject {
			c.warn("agent %s: %s: %s: true is honoured only in user-level agent files; ignored", d.Name, path, keyReview)
			d.Review = false
		}
		c.Agents[d.Name] = d
	}
}

func parseFile(path string) (Definition, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Definition{}, err
	}
	front, body, _ := frontmatter.Split(data)
	var h fileHeader
	// yaml rejects an empty document, which is valid here: no frontmatter means all defaults.
	if strings.TrimSpace(front) != "" {
		if err := yaml.Load([]byte(front), &h); err != nil {
			return Definition{}, fmt.Errorf("frontmatter is not valid YAML (%v); quote values that contain a colon", err)
		}
	}
	return h.definition(path, body)
}

func (h fileHeader) definition(path, body string) (Definition, error) {
	if h.Name == "" {
		h.Name = strings.TrimSuffix(filepath.Base(path), agentFileExt)
	}
	if !guard.ValidAgentName(h.Name) {
		return Definition{}, fmt.Errorf("invalid agent name %q", h.Name)
	}
	d := Definition{
		Name:        h.Name,
		Description: frontmatter.OneLine(h.Description),
		Prompt:      strings.TrimSpace(body),
		Model:       h.Model,
		Effort:      h.Effort,
	}
	if h.Tools == nil {
		d.Tools, d.callAll = slices.Clone(baseTools), true
	} else {
		items, err := stringList(h.Tools)
		if err != nil {
			return Definition{}, fmt.Errorf("tools: %w", err)
		}
		if err := d.parseTools(items); err != nil {
			return Definition{}, err
		}
		d.Tools = withOutlineAfterRead(d.Tools)
	}
	var err error
	if d.CatalogOff, err = switchedOff(keyCatalog, h.Catalog); err != nil {
		return Definition{}, err
	}
	if d.InstructionsOff, err = switchedOff(keyInstructions, h.Instructions); err != nil {
		return Definition{}, err
	}
	reviewOff, err := switchedOff(keyReview, h.Review)
	if err != nil {
		return Definition{}, err
	}
	d.Review = h.Review != nil && !reviewOff
	if d.skills, err = stringList(h.Skills); err != nil {
		return Definition{}, fmt.Errorf("skills: %w", err)
	}
	return d, nil
}

// switchedOff reads an optional boolean key that defaults to true.
func switchedOff(key string, v any) (bool, error) {
	switch v := v.(type) {
	case nil:
		return false, nil
	case bool:
		return !v, nil
	}
	return false, fmt.Errorf("%s: must be true or false", key)
}

// parseTools accepts tool names case-insensitively, plus "agent" for any agent
// and "agent(a, b)" for only those agents; projectAgentsToken in the list adds all project agents.
func (d *Definition) parseTools(items []string) error {
	prefix := tool.AgentName + "("
	for _, item := range items {
		lower := strings.ToLower(item)
		switch {
		case item == "":
		case lower == tool.AgentName:
			d.callAll = true
		case len(item) > len(prefix) && strings.EqualFold(item[:len(prefix)], prefix) && strings.HasSuffix(item, ")"):
			for _, name := range strings.Split(item[len(prefix):len(item)-1], ",") {
				switch name = strings.TrimSpace(name); name {
				case "":
				case projectAgentsToken:
					d.callProject = true
				default:
					d.calls = append(d.calls, name)
				}
			}
		case slices.Contains(baseTools, lower) || slices.Contains(optInTools, lower):
			if !slices.Contains(d.Tools, lower) {
				d.Tools = append(d.Tools, lower)
			}
		default:
			return fmt.Errorf("unknown tool %q", item)
		}
	}
	return nil
}

// withOutlineAfterRead adds the read-only outline tool right after read: it exposes nothing read
// does not, so an explicit tools list should not need editing for it. Without read it is not implied.
func withOutlineAfterRead(tools []string) []string {
	i := slices.Index(tools, tool.ReadName)
	if i < 0 || slices.Contains(tools, tool.OutlineName) {
		return tools
	}
	return slices.Insert(tools, i+1, tool.OutlineName)
}

// stringList accepts a YAML list of strings or one comma-separated string;
// commas inside parentheses do not split.
func stringList(v any) ([]string, error) {
	switch v := v.(type) {
	case nil:
		return nil, nil
	case string:
		var out []string
		depth, start := 0, 0
		for i, r := range v {
			switch {
			case r == '(':
				depth++
			case r == ')':
				depth--
			case r == ',' && depth == 0:
				out = append(out, strings.TrimSpace(v[start:i]))
				start = i + 1
			}
		}
		return append(out, strings.TrimSpace(v[start:])), nil
	case []any:
		out := make([]string, 0, len(v))
		for _, e := range v {
			s, ok := e.(string)
			if !ok {
				return nil, fmt.Errorf("entry %v is not a string", e)
			}
			out = append(out, strings.TrimSpace(s))
		}
		return out, nil
	default:
		return nil, errors.New("must be a list or a comma-separated string")
	}
}

// resolve checks model references, preloads skills and computes callable agents,
// which needs every definition's final state.
func (c *Catalog) resolve(cfg *config.Config) {
	skills := map[string]skill.Skill{}
	for _, s := range c.Skills {
		skills[s.Name] = s
	}
	names := slices.Sorted(maps.Keys(c.Agents))
	for _, name := range names {
		d := c.Agents[name]
		if _, err := cfg.ResolveModel(d.ModelRef(cfg)); err != nil {
			d.Err = err
			c.warn("agent %s: %v", name, err)
		}
		for _, sn := range d.skills {
			if s, ok := skills[sn]; ok {
				d.Prompt += "\n\n" + s.Body
			} else {
				c.warn("agent %s: unknown skill %q", name, sn)
			}
		}
		c.Agents[name] = d
	}
	callable := func(n string) bool {
		a, ok := c.Agents[n]
		return ok && a.Description != "" && a.Err == nil
	}
	for _, name := range names {
		d := c.Agents[name]
		d.Callable = c.callableFor(d, names, callable)
		c.Agents[name] = d
	}
}

// callableFor lists the agents d may call. A project agent comes from the repository being
// worked on, so it reaches only other project agents, never the owner's user-level ones.
func (c *Catalog) callableFor(d Definition, names []string, callable func(string) bool) []string {
	projectOnly := d.Source == SourceProject
	var out []string
	if d.callAll {
		// Self is excluded so an agent with no peers does not pay for the agent tool.
		for _, n := range names {
			if n != d.Name && callable(n) && (!projectOnly || c.Agents[n].Source == SourceProject) {
				out = append(out, n)
			}
		}
		return out
	}
	for _, n := range d.calls {
		switch {
		case !callable(n):
			c.warn("agent %s: cannot call %q: unknown, without description, or failed to load", d.Name, n)
		case projectOnly && c.Agents[n].Source != SourceProject:
			c.warn("agent %s: cannot call %q: project agents cannot call user-level agents", d.Name, n)
		case !slices.Contains(out, n):
			out = append(out, n)
		}
	}
	for _, n := range names {
		if d.callProject && n != d.Name && c.Agents[n].Source == SourceProject && callable(n) && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}
