package tui

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/config"
)

const (
	commandAgent = "/agent"
	helpAgentArg = " [NAME]"
	helpAgent    = "list the agents, or make NAME the primary agent for the next turns"

	agentCurrentMark = "* "
	agentOtherMark   = "  "
	agentSwitched    = "agent: %s"
	agentSame        = "agent %s is already the primary agent; nothing changed"
	agentModelPinned = "; the model stays pinned by --model"
)

// agentArg accepts "/agent" and "/agent NAME" with exactly one name; further text makes the
// input an ordinary message, so a sentence that starts with "/agent" is never half executed.
func agentArg(text string) (string, bool) {
	if text == commandAgent {
		return "", true
	}
	rest, ok := strings.CutPrefix(text, commandAgent+" ")
	name := strings.TrimSpace(rest)
	return name, ok && !strings.ContainsAny(name, " \t\n")
}

// agentCatalog builds the agents fresh. It avoids Loader.Load, which would also build tools,
// fall back to the last good snapshot and mark the load's warnings as already shown.
func (m *Model) agentCatalog() (*config.Config, *agent.Catalog, error) {
	l := m.params.Loader
	cfg, err := l.Config()
	if err != nil {
		return nil, nil, err
	}
	return cfg, agent.Load(cfg, l.Home, l.Cwd), nil
}

// agentLines lists the usable agents, or makes name the primary agent for the next turns.
// Switching only changes the params template: every run rebuilds prompt, tools and model
// from the definition's name, so the conversation carries over untouched.
func (m *Model) agentLines(name string) []string {
	cfg, cat, err := m.agentCatalog()
	if err != nil {
		return []string{styleWarning.Render(warningPrefix + sanitize(err.Error()))}
	}
	if name == "" {
		return m.agentList(cat)
	}
	def, err := cat.Lookup(name)
	if err != nil {
		return []string{styleWarning.Render(warningPrefix + sanitize(err.Error()))}
	}
	if def.Name == m.params.Definition.Name {
		return []string{dim.Render(sanitize(fmt.Sprintf(agentSame, def.Name)))}
	}
	m.params.Definition = def
	m.meterModel(cfg, def)
	if m.recorder != nil {
		m.recorder.SetAgent(def.Name)
	}
	notice := fmt.Sprintf(agentSwitched, def.Name)
	if m.params.Model != "" {
		notice += agentModelPinned
	}
	return []string{dim.Render(sanitize(notice))}
}

// meterModel shows the model the next run of def resolves, so the info line does not keep the
// previous agent's model until then. The usage stays: it is the conversation's last request.
func (m *Model) meterModel(cfg *config.Config, def agent.Definition) {
	ref := cmp.Or(m.params.Model, def.ModelRef(cfg))
	m.reducer.meter.Model, m.reducer.meter.Window = "", 0
	provider := ""
	if resolved, err := cfg.ResolveModel(ref); err == nil {
		m.reducer.meter.Model, m.reducer.meter.Window = sanitize(ref), cfg.ContextWindow(ref)
		provider = sanitize(resolved.ProviderName)
	}
	m.reducer.showProvider(provider)
}

func (m *Model) agentList(c *agent.Catalog) []string {
	var lines []string
	for _, name := range c.Usable() {
		mark := agentOtherMark
		if name == m.params.Definition.Name {
			mark = agentCurrentMark
		}
		line := mark + name
		if desc := strings.Join(strings.Fields(c.Agents[name].Description), " "); desc != "" {
			line += columnGap + desc
		}
		lines = append(lines, fitWidth(m.width, dim.Render(sanitize(line))))
	}
	return lines
}
