package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/agentnative-labs/agent-cli/internal/claudecode"
	"github.com/agentnative-labs/agent-cli/internal/llm"
	"github.com/agentnative-labs/agent-cli/internal/session"
)

const (
	transcriptIntro  = "This is the earlier part of our conversation, which you have not seen; continue from it."
	transcriptOpen   = "<conversation>"
	transcriptClose  = "</conversation>"
	resumeFailedText = "Claude Code could not resume session %s; continuing in a new session with the conversation so far"
)

// converse runs one turn of the interactive conversation in a stored Claude Code
// session, which keeps the transcript itself. Messages queued in the inbox meanwhile reach
// the same process. The conversation records only user texts and each final assistant text,
// in the order they happened, also for a failed or cancelled turn, for display and resume.
// The session is recorded only once Claude Code holds it, so a turn that failed before
// does not leave one behind that the next turn would try to resume.
func (r *run) converse(ctx context.Context, provider string, p claudecode.Params) (string, error) {
	conv := r.Conversation
	cc, history := conv.ClaudeCode, session.WithoutSystem(conv.Messages)
	if r.Inbox == nil {
		r.Inbox = &Inbox{}
	}
	p.Queue = bridgeQueue{r: r, ctx: ctx}
	var text string
	var kept bool
	var err error
	resumed := cc != nil && cc.Provider == provider
	if resumed {
		p.Resume, p.Prompt = cc.ID, withTranscript(history[min(cc.Seen, len(history)):], r.Prompt)
		text, kept, err = r.claude(ctx, provider, p)
		if resumed = !errors.Is(err, claudecode.ErrSessionNotFound); !resumed {
			r.emit(Event{Kind: EventWarning, Text: fmt.Sprintf(resumeFailedText, cc.ID)})
		}
	}
	if !resumed {
		// Messages written to the failed process were handed back as unsent and go to this one.
		r.bridged = nil
		cc = &session.ClaudeCode{ID: session.NewID(), Provider: provider}
		p.Resume, p.SessionID, p.Prompt = "", cc.ID, withTranscript(history, r.Prompt)
		text, kept, err = r.claude(ctx, provider, p)
	}
	conv.Messages = append(append(conv.Messages, llm.Message{Role: llm.RoleUser, Content: r.Prompt, Time: r.submitted}), r.bridged...)
	switch {
	case ctx.Err() != nil:
		conv.Messages = append(conv.Messages, llm.Message{Role: llm.RoleAssistant, Content: cancelledResult, Time: r.now()})
	case err != nil:
		conv.Messages = append(conv.Messages, llm.Message{Role: llm.RoleAssistant, Content: errorPrefix + err.Error(), Time: r.now()})
	}
	if kept {
		cc.Seen = len(session.WithoutSystem(conv.Messages))
		conv.ClaudeCode = cc
	}
	return text, err
}

// withTranscript puts the user and assistant texts Claude Code has not seen before the
// prompt; tool calls and results are left out.
func withTranscript(unseen []llm.Message, prompt string) string {
	var b strings.Builder
	for _, m := range unseen {
		if (m.Role == llm.RoleUser || m.Role == llm.RoleAssistant) && m.Content != "" && !m.Synthetic {
			fmt.Fprintf(&b, "<%s>\n%s\n</%s>\n", m.Role, m.Content, m.Role)
		}
	}
	if b.Len() == 0 {
		return prompt
	}
	return transcriptIntro + "\n" + transcriptOpen + "\n" + b.String() + transcriptClose + "\n\n" + prompt
}
