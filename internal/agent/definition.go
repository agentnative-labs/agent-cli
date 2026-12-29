// Package agent runs the model and tool loop for one agent definition.
package agent

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/tool"
)

const (
	DefaultName = "default"

	agentsFile = "AGENTS.md"
	gitEntry   = ".git"
	dateLayout = "2006-01-02"

	parallelCallsHint = "When tool calls do not depend on each other, issue them together in one reply."
	skillsCatalogHint = "Skills: before a task that matches a skill's description, read its SKILL.md with the read tool. Other files in a skill's directory are relative to it."

	skillsGroupFormat   = "\nIn %s (read <name>/SKILL.md):"
	skillsLineFormat    = "\n- %s: %s"
	skillsDirLineFormat = "\n- %s (directory %s): %s"
)

// baseTools are the registry tools an agent can list; the agent tool is handled separately.
var baseTools = []string{tool.ReadName, tool.WriteName, tool.EditName, tool.BashName, tool.OutlineName}

// optInTools may be listed in an agent file but are not given to an agent without a tools
// list: every image call costs provider credits, webfetch gives network access, and
// changes belongs to reviewers.
var optInTools = []string{tool.ImageName, tool.WebFetchName, tool.ChangesName}

type Definition struct {
	Name        string
	Description string
	Prompt      string
	// Model is a model ref; empty means the config's default_model.
	Model  string
	Effort string
	// Tools are registry tool names; the agent tool is offered when Callable is not empty.
	Tools []string
	// Callable lists the agents this one may call through the agent tool.
	Callable []string
	Source   string
	// Err is set when the definition loaded but cannot be used, such as a bad model reference.
	Err error
	// CatalogOff drops the skills catalog from the system prompt; preloaded skills are unaffected.
	CatalogOff bool
	// InstructionsOff drops every AGENTS.md from the system prompt.
	InstructionsOff bool
	// Review marks a reviewer, whose review moves the review base of the top-level run.
	// Only embedded and user-level definitions can set it.
	Review bool

	callAll bool
	calls   []string
	// callProject adds every callable project-level agent to Callable at load.
	callProject bool
	skills      []string
}

var builtinDefault = Definition{
	Name:        DefaultName,
	Description: "General coding agent with file and shell tools.",
	Prompt: `You are a coding agent working in the directory given below.
Use the tools to inspect files and run commands instead of guessing. Make focused changes and verify them when practical.
Be concise: report what you did and anything the user must decide.`,
	Tools:   baseTools,
	Source:  SourceEmbedded,
	callAll: true,
}

// ModelRef is the definition's model, falling back to the config's default_model.
func (d Definition) ModelRef(cfg *config.Config) string {
	if d.Model != "" {
		return d.Model
	}
	return cfg.DefaultModel
}

// SystemPrompt assembles the definition body (with preloaded skills), an environment
// block, the user and project AGENTS.md files, and the skills catalog.
func SystemPrompt(def Definition, cwd string, now time.Time, cat *Catalog) string {
	var b strings.Builder
	b.WriteString(def.Prompt)
	fmt.Fprintf(&b, "\n\n<env>\ncwd: %s\ndate: %s\nplatform: %s/%s\n</env>\n%s", cwd, now.Format(dateLayout), runtime.GOOS, runtime.GOARCH, parallelCallsHint)
	if !def.InstructionsOff {
		if cat != nil && cat.UserDir != "" {
			appendFile(&b, "User instructions from", filepath.Join(cat.UserDir, agentsFile))
		}
		for _, dir := range instructionDirs(cwd) {
			appendFile(&b, "Project instructions from", filepath.Join(dir, agentsFile))
		}
	}
	if cat == nil || !slices.Contains(def.Tools, tool.ReadName) {
		return b.String()
	}
	b.WriteString(skillsCatalog(def, cat))
	return b.String()
}

// skillsCatalog groups the visible skills by the directory they were discovered in, user
// level first. Skills the agent preloads are left out; no visible skill means no block.
func skillsCatalog(def Definition, cat *Catalog) string {
	if def.CatalogOff {
		return ""
	}
	var b strings.Builder
	for _, source := range []string{SourceUser, SourceProject} {
		header := false
		for _, s := range cat.Skills {
			if s.Source != source || s.Hidden || slices.Contains(def.skills, s.Name) {
				continue
			}
			skillDir := filepath.Dir(s.Path)
			if !header {
				if b.Len() == 0 {
					b.WriteString("\n\n" + skillsCatalogHint)
				}
				fmt.Fprintf(&b, skillsGroupFormat, filepath.Dir(skillDir))
				header = true
			}
			if dirName := filepath.Base(skillDir); dirName != s.Name {
				fmt.Fprintf(&b, skillsDirLineFormat, s.Name, dirName, s.Description)
			} else {
				fmt.Fprintf(&b, skillsLineFormat, s.Name, s.Description)
			}
		}
	}
	return b.String()
}

// instructionDirs lists the directories whose AGENTS.md applies, from the git root
// down to cwd; without a git root it is cwd alone, and nothing above the root is read.
func instructionDirs(cwd string) []string {
	root := gitRoot(cwd)
	if root == "" {
		return []string{cwd}
	}
	dirs := []string{cwd}
	for dir := cwd; dir != root; {
		dir = filepath.Dir(dir)
		dirs = append(dirs, dir)
	}
	slices.Reverse(dirs)
	return dirs
}

// gitRoot returns dir or its nearest ancestor holding a .git entry, empty without one.
func gitRoot(dir string) string {
	for {
		// A .git file (worktree or submodule) counts as well as a directory.
		if _, err := os.Lstat(filepath.Join(dir, gitEntry)); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// ProjectRoot is the directory a per-project profile choice belongs to: the git root of
// cwd with symlinks resolved, else the resolved cwd itself. An empty cwd has none.
func ProjectRoot(cwd string) string {
	if cwd == "" {
		return ""
	}
	dir, err := filepath.Abs(cwd)
	if err != nil {
		dir = filepath.Clean(cwd)
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	return cmp.Or(gitRoot(dir), dir)
}

func appendFile(b *strings.Builder, label, path string) {
	if data, err := os.ReadFile(path); err == nil {
		fmt.Fprintf(b, "\n\n%s %s:\n\n%s", label, path, data)
	}
}
