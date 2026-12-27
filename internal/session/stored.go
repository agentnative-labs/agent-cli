package session

import (
	"encoding/json"
	"time"

	"github.com/agentnative-labs/agent-cli/internal/llm"
)

// storedMessage adds the time to the file only: llm.Message itself is sent to providers.
type storedMessage struct {
	llm.Message
	Time time.Time `json:"time,omitzero"`
}

type storedSession struct {
	Meta
	Messages []storedMessage `json:"messages"`
}

// MarshalJSON writes message times in UTC to the second and omits unknown ones.
func (s Session) MarshalJSON() ([]byte, error) {
	out := storedSession{Meta: s.Meta, Messages: make([]storedMessage, len(s.Messages))}
	for i, m := range s.Messages {
		out.Messages[i] = storedMessage{Message: m, Time: m.Time.UTC().Truncate(time.Second)}
	}
	return json.Marshal(out)
}

func (s *Session) UnmarshalJSON(data []byte) error {
	var in storedSession
	if err := json.Unmarshal(data, &in); err != nil {
		return err
	}
	s.Meta, s.Messages = in.Meta, make([]llm.Message, len(in.Messages))
	for i, m := range in.Messages {
		m.Message.Time = m.Time
		s.Messages[i] = m.Message
	}
	return nil
}
