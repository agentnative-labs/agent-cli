package llm

import (
	"bufio"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	sseDataField   = "data:"
	sseCommentMark = ":"
	sseDone        = "[DONE]"
)

type chunk struct {
	Choices []struct {
		Delta struct {
			Content          string          `json:"content"`
			ReasoningContent string          `json:"reasoning_content"`
			Reasoning        string          `json:"reasoning"`
			ToolCalls        []toolCallDelta `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *Usage `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

type toolCallDelta struct {
	Index    *int   `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type streamState struct {
	text     strings.Builder
	calls    toolCalls
	finish   string
	finished bool
	usage    *Usage
	onDelta  func(Delta)
}

// parseStream reads Chat Completions events until [DONE] or EOF.
func parseStream(r *bufio.Reader, onDelta func(Delta)) (Response, error) {
	st := &streamState{onDelta: onDelta}
	done, err := readEvents(r, st.handle)
	if err != nil {
		return Response{}, err
	}
	if !done && !st.finished {
		return Response{}, ErrTruncated
	}
	return st.response(), nil
}

// readEvents passes the data of each SSE event to handle until handle reports the end
// (done) or the body ends. ReadString is used instead of a Scanner so data lines of
// any length are accepted.
func readEvents(r *bufio.Reader, handle func(payload string) (bool, error)) (done bool, err error) {
	var data []string
	dispatch := func() (bool, error) {
		if len(data) == 0 {
			return false, nil
		}
		payload := strings.Join(data, "\n")
		data = data[:0]
		return handle(payload)
	}
	for {
		line, readErr := r.ReadString('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return false, readErr
		}
		line = strings.TrimRight(line, "\r\n")
		switch {
		case line == "":
			if done, err := dispatch(); err != nil || done {
				return done, err
			}
		case strings.HasPrefix(line, sseCommentMark):
		case strings.HasPrefix(line, sseDataField):
			data = append(data, strings.TrimPrefix(line[len(sseDataField):], " "))
		}
		if readErr != nil {
			return dispatch()
		}
	}
}

func (st *streamState) handle(payload string) (done bool, err error) {
	if payload == sseDone {
		return true, nil
	}
	var c chunk
	if err := json.Unmarshal([]byte(payload), &c); err != nil {
		return false, fmt.Errorf("malformed stream chunk: %w", err)
	}
	if c.Error != nil {
		return false, fmt.Errorf("provider error: %s", c.Error.Message)
	}
	if c.Usage != nil {
		st.usage = c.Usage
	}
	if len(c.Choices) == 0 {
		return false, nil
	}
	choice := c.Choices[0]
	if d := choice.Delta.Content; d != "" {
		st.text.WriteString(d)
		st.onDelta(Delta{Kind: DeltaText, Text: d})
	}
	reasoning := choice.Delta.ReasoningContent
	if reasoning == "" {
		reasoning = choice.Delta.Reasoning
	}
	if reasoning != "" {
		st.onDelta(Delta{Kind: DeltaReasoning, Text: reasoning})
	}
	for _, d := range choice.Delta.ToolCalls {
		st.calls.add(d)
	}
	if choice.FinishReason != nil && *choice.FinishReason != "" {
		st.finish = *choice.FinishReason
		st.finished = true
	}
	return false, nil
}

func (st *streamState) response() Response {
	return Response{
		Message: Message{
			Role:      RoleAssistant,
			Content:   st.text.String(),
			ToolCalls: st.calls.finish(),
		},
		FinishReason: st.finish,
		Usage:        st.usage,
	}
}

// toolCalls assembles streamed tool call fragments, tolerating backends that
// omit index, omit id, or reuse one index for every call.
type toolCalls struct {
	calls   []ToolCall
	byIndex map[int]int
	byID    map[string]int
}

func (t *toolCalls) add(d toolCallDelta) {
	if t.byIndex == nil {
		t.byIndex = map[int]int{}
		t.byID = map[string]int{}
	}
	pos := -1
	switch {
	case d.Index != nil:
		if p, ok := t.byIndex[*d.Index]; ok && (d.ID == "" || t.calls[p].ID == "" || t.calls[p].ID == d.ID) {
			pos = p
		}
	case d.ID != "":
		if p, ok := t.byID[d.ID]; ok {
			pos = p
		}
	case d.Function.Name == "" && len(t.calls) > 0:
		pos = len(t.calls) - 1
	}
	if pos < 0 {
		t.calls = append(t.calls, ToolCall{Type: ToolTypeFunction})
		pos = len(t.calls) - 1
	}
	if d.Index != nil {
		t.byIndex[*d.Index] = pos
	}
	c := &t.calls[pos]
	if c.ID == "" && d.ID != "" {
		c.ID = d.ID
		t.byID[d.ID] = pos
	}
	if d.Function.Name != "" {
		c.Function.Name = d.Function.Name
	}
	c.Function.Arguments += d.Function.Arguments
}

func (t *toolCalls) finish() []ToolCall {
	for i := range t.calls {
		if t.calls[i].ID == "" {
			t.calls[i].ID = "call_" + rand.Text()
		}
		if t.calls[i].Function.Arguments == "" {
			t.calls[i].Function.Arguments = "{}"
		}
	}
	return t.calls
}
