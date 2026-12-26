package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/agentnative-labs/agent-cli/internal/agent"
	"github.com/agentnative-labs/agent-cli/internal/config"
)

const (
	commandModel = "/model"
	helpModelArg = " [REF]"
	helpModel    = "show the model, or use REF (alias or provider/model-id) for this chat; default undoes it"

	// modelReset removes the override unless the config has an alias of that name.
	modelReset     = "default"
	modelResetDesc = "use the agent's own model again"
	modelRefSep    = "/"

	modelCurrent     = "model: %s; from %s"
	modelFromChat    = "the chat override (--model or /model)"
	modelFromAgent   = "the agent file"
	modelFromConfig  = "default_model in the config"
	modelRefused     = "model not changed: %v"
	modelChanged     = "model: %s from the next turn"
	modelOverrideOff = "model override removed; the primary agent uses %s"
)

// modelHooks are the Options functions behind the warning and the completion list.
type modelHooks struct {
	warning    func(ref string) string
	candidates func() []ModelCandidate
}

// modelArg accepts "/model" and "/model REF" with exactly one word, like agentArg.
func modelArg(text string) (string, bool) { return signinArg(text, commandModel) }

// typedModelRef is whether the input is "/model" with a reference typed, which enter runs as
// typed: references are an open set, so the first candidate is not what the user meant.
func (s *menuState) typedModelRef() bool {
	arg, ok := strings.CutPrefix(s.text, commandModel+argSep)
	return ok && strings.TrimSpace(arg) != ""
}

func isModelCommand(text string) bool {
	_, ok := modelArg(text)
	return ok
}

// modelContext is the current config and the primary's definition, read fresh like agentCatalog;
// without a loader it is the params as they are.
func (m *Model) modelContext() (*config.Config, agent.Definition, error) {
	def := m.params.Definition
	if m.params.Loader == nil {
		return m.params.Config, def, nil
	}
	cfg, cat, err := m.agentCatalog()
	if err != nil {
		return nil, def, err
	}
	if fresh, err := cat.Lookup(def.Name); err == nil {
		def = fresh
	}
	return cfg, def, nil
}

// modelLines shows the primary's model, or sets or removes the chat override. The override is
// RunParams.Model, which every run applies on top of the definition, so the conversation, the
// Claude Code session handling and the stored session need nothing.
func (m *Model) modelLines(arg string) []string {
	cfg, def, err := m.modelContext()
	if err != nil {
		return []string{styleWarning.Render(warningPrefix + sanitize(err.Error()))}
	}
	if arg == "" {
		ref := cmp.Or(m.params.Model, def.ModelRef(cfg))
		return notice(fmt.Sprintf(modelCurrent, describeRef(cfg, ref), m.modelSource(def)))
	}
	if arg == modelReset && !slices.Contains(cfg.Aliases(), modelReset) {
		m.params.Model = ""
		m.meterModel(cfg, def)
		return notice(fmt.Sprintf(modelOverrideOff, describeRef(cfg, def.ModelRef(cfg))))
	}
	if _, err := cfg.ResolveModel(arg); err != nil {
		return []string{styleWarning.Render(warningPrefix + sanitize(fmt.Sprintf(modelRefused, err)))}
	}
	m.params.Model = arg
	m.meterModel(cfg, def)
	lines := notice(fmt.Sprintf(modelChanged, describeRef(cfg, arg)))
	if m.models.warning != nil {
		if w := m.models.warning(arg); w != "" {
			lines = append(lines, styleWarning.Render(warningPrefix+sanitize(w)))
		}
	}
	return lines
}

func (m *Model) modelSource(def agent.Definition) string {
	switch {
	case m.params.Model != "":
		return modelFromChat
	case def.Model != "":
		return modelFromAgent
	}
	return modelFromConfig
}

// describeRef is ref as written, with what it resolves to when that differs (an alias).
func describeRef(cfg *config.Config, ref string) string {
	r, err := cfg.ResolveModel(ref)
	if err != nil {
		return ref
	}
	if full := r.ProviderName + modelRefSep + r.ID; full != ref {
		return fmt.Sprintf("%s (%s)", ref, full)
	}
	return ref
}

// modelCompletions is the reset word and the injected references; an alias named like the
// reset word is already among them and wins.
func (m *Model) modelCompletions() []completion {
	var cands []ModelCandidate
	if m.models.candidates != nil {
		cands = m.models.candidates()
	}
	names, descs := make([]string, 0, len(cands)+1), make([]string, 0, len(cands)+1)
	if !slices.ContainsFunc(cands, func(c ModelCandidate) bool { return c.Value == modelReset }) {
		names, descs = append(names, modelReset), append(descs, modelResetDesc)
	}
	for _, c := range cands {
		names, descs = append(names, c.Value), append(descs, c.Desc)
	}
	return nameCompletions(commandModel, names, descs)
}
