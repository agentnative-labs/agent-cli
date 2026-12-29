package agent

import (
	"time"

	"github.com/agentnative-labs/agent-cli/internal/config"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/session"
	"github.com/agentnative-labs/agent-cli/internal/tool"
	"github.com/agentnative-labs/agent-cli/internal/toollog"
)

// Conversation is the message history; it survives across runs so a caller can continue it.
type Conversation struct {
	Messages []llm.Message
	// ClaudeCode is the session that continues the conversation on a claude-code provider.
	ClaudeCode *session.ClaudeCode
}

type RunParams struct {
	Definition   Definition
	Conversation *Conversation
	Prompt       string
	// Images are the user's attachments to Prompt; they are shown to the model during
	// this run only and never stored in the conversation.
	Images []llm.Image
	// Label names a subagent run's task for display; the run_started event carries it.
	Label string
	// CallID is the parent's tool call that started a subagent run; run_started carries it.
	CallID      string
	Tools       *tool.Registry
	Config      *config.Config
	Client      *llm.Client
	Sink        Sink
	ParentRunID string
	Cwd         string
	// Model overrides the definition's and the config's model when set.
	Model string
	// Catalog provides subagents, skills and the user AGENTS.md; nil disables them.
	Catalog *Catalog
	// Loader, when set, loads a snapshot at run start that replaces Config, Catalog,
	// Tools and Definition, which is looked up by its name. Subagents inherit it.
	Loader *Loader
	// Interactive marks the TUI's multi-turn primary conversation, which the
	// claude-code provider keeps in a stored Claude Code session.
	Interactive bool
	// Bare sends Prompt alone, without a system prompt, and makes an empty answer an error.
	// The caller leaves Definition, Tools, Catalog, Loader and ToolLog unset.
	Bare bool
	// Inbox, when set, delivers messages to the running primary; subagents never get one.
	Inbox *Inbox
	// Subscriptions resolves providers that sign in; nil makes their models fail. Subagents inherit it.
	Subscriptions Subscriptions
	// ToolLog records every tool call; nil records nothing. Subagents inherit it.
	ToolLog *toollog.Log
	// Now stamps the conversation's messages; nil means time.Now. Parallel tool calls use it at once.
	Now func() time.Time

	// depth is the number of ancestor runs; the primary agent has none.
	depth int
	// id is the run id chosen by the caller, so a parent can look up a subagent run's review.
	id string
	// gate is the top-level run's review gate, shared with its subagents; nil when off.
	gate *reviewGate
	// scope is what the top-level run's reviewers diff against, shared with its subagents;
	// nil while reviews are not tracked.
	scope *tool.ReviewScope
	// basePin is the name scope's base is pinned under.
	basePin string
}

func (p RunParams) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}
