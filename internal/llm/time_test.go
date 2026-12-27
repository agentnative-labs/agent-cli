package llm_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/llm"
)

// Message times are for the session file; no provider may receive them, with or without images.
func TestMessageTimeNeverSent(t *testing.T) {
	msgs := responsesConversation()
	plain := []llm.Message{{Role: llm.RoleUser, Content: "hi"}, {Role: llm.RoleAssistant, Content: "hello"}}
	for name, conv := range map[string][]llm.Message{"images": msgs, "plain": plain} {
		for i := range conv {
			conv[i].Time = time.Date(2031, 2, 3, 4, 5, 6, 0, time.UTC)
		}
		req := llm.Request{Model: "m", Messages: conv}
		for protocol, encode := range map[string]func(llm.Request) ([]byte, error){"chat": llm.EncodeChat, "responses": llm.EncodeResponses} {
			body, err := encode(req)
			if err != nil {
				t.Fatal(err)
			}
			if !json.Valid(body) || strings.Contains(strings.ToLower(string(body)), `"time"`) || strings.Contains(string(body), "2031") {
				t.Errorf("%s %s: time in the request body: %s", protocol, name, body)
			}
		}
	}
}
