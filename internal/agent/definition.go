// Package agent runs the model and tool loop for one agent definition.
package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/semiherdogan/agent-cli/internal/config"
	"github.com/semiherdogan/agent-cli/internal/tool"
)

const (
	DefaultName = "default"

	agentsFile = "AGENTS.md"
	gitEntry   = ".git"
	dateLayout = "2006-01-02"

	parallelCallsHint = "When tool calls do not depend on each other, issue them together in one reply."
	skillsCatalogHint = "Skills: before a task that matches a skill's description, read its SKILL.md with the read tool. Other files in a skill's directory are relative to it."
)

// baseTools are the registry tools an agent can list; the agent tool is handled separately.
var baseTools = []string{tool.ReadName, tool.WriteName, tool.EditName, tool.BashName}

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

	callAll bool
	calls   []string
	skills  []string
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
	if cat != nil && cat.UserDir != "" {
		appendFile(&b, "User instructions from", filepath.Join(cat.UserDir, agentsFile))
	}
	for _, dir := range instructionDirs(cwd) {
		appendFile(&b, "Project instructions from", filepath.Join(dir, agentsFile))
	}
	if cat == nil || !slices.Contains(def.Tools, tool.ReadName) {
		return b.String()
	}
	header := false
	for _, s := range cat.Skills {
		if s.Hidden {
			continue
		}
		if !header {
			b.WriteString("\n\n" + skillsCatalogHint)
			header = true
		}
		fmt.Fprintf(&b, "\n- %s: %s (%s)", s.Name, s.Description, s.Path)
	}
	return b.String()
}

// instructionDirs lists the directories whose AGENTS.md applies, from the git root
// down to cwd; without a git root it is cwd alone, and nothing above the root is read.
func instructionDirs(cwd string) []string {
	dirs := []string{cwd}
	for dir := cwd; ; {
		// A .git file (worktree or submodule) counts as well as a directory.
		if _, err := os.Lstat(filepath.Join(dir, gitEntry)); err == nil {
			slices.Reverse(dirs)
			return dirs
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return []string{cwd}
		}
		dir = parent
		dirs = append(dirs, dir)
	}
}

func appendFile(b *strings.Builder, label, path string) {
	if data, err := os.ReadFile(path); err == nil {
		fmt.Fprintf(b, "\n\n%s %s:\n\n%s", label, path, data)
	}
}
