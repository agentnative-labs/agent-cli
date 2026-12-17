package llm

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	eventOutputTextDelta       = "response.output_text.delta"
	eventReasoningSummaryDelta = "response.reasoning_summary_text.delta"
	eventOutputItemDone        = "response.output_item.done"
	eventCompleted             = "response.completed"
	eventIncomplete            = "response.incomplete"
	eventFailed                = "response.failed"
	eventError                 = "error"

	fieldItemID = "id"
	// unnamedItem is the key of text deltas without an item id; it stands for the message
	// item that completes next.
	unnamedItem = ""
)

type responsesEvent struct {
	Type     string          `json:"type"`
	Delta    string          `json:"delta"`
	ItemID   string          `json:"item_id"`
	Item     json.RawMessage `json:"item"`
	Response *struct {
		Usage *responsesUsage `json:"usage"`
		Error *serverError    `json:"error"`
	} `json:"response"`
	// An error event carries code and message at the top level or in an error object.
	Code    string       `json:"code"`
	Message string       `json:"message"`
	Error   *serverError `json:"error"`
}

type serverError struct {
	Code    string `json:"code"`
	Type    string `json:"type"`
	Message string `json:"message"`
}

type responsesUsage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
	TotalTokens  int `json:"total_tokens"`
}

type outputItem struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	Content   []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

type responsesState struct {
	text      strings.Builder
	calls     []ToolCall
	reasoning []json.RawMessage
	// streamed holds the message item ids whose text arrived as deltas.
	streamed map[string]bool
	finish   string
	usage    *Usage
	onDelta  func(Delta)
}

// parseResponses reads Responses API events until a terminal event; the stream has no [DONE].
func parseResponses(r *bufio.Reader, onDelta func(Delta)) (Response, error) {
	st := &responsesState{onDelta: onDelta, streamed: map[string]bool{}}
	done, err := readEvents(r, st.handle)
	if err != nil {
		return Response{}, err
	}
	if !done {
		return Response{}, ErrTruncated
	}
	return Response{
		Message:      Message{Role: RoleAssistant, Content: st.text.String(), ToolCalls: st.calls, Reasoning: st.reasoning},
		FinishReason: st.finish,
		Usage:        st.usage,
	}, nil
}

func (st *responsesState) handle(payload string) (bool, error) {
	var ev responsesEvent
	if err := json.Unmarshal([]byte(payload), &ev); err != nil {
		return false, fmt.Errorf("malformed stream chunk: %w", err)
	}
	switch ev.Type {
	case eventOutputTextDelta:
		if ev.Delta != "" {
			st.streamed[ev.ItemID] = true
			st.emitText(ev.Delta)
		}
	case eventReasoningSummaryDelta:
		if ev.Delta != "" {
			st.onDelta(Delta{Kind: DeltaReasoning, Text: ev.Delta})
		}
	case eventOutputItemDone:
		return false, st.itemDone(ev.Item)
	case eventCompleted, eventIncomplete:
		st.finish = FinishLength
		if ev.Type == eventCompleted {
			st.finish = FinishStop
			if len(st.calls) > 0 {
				st.finish = FinishToolCalls
			}
		}
		if ev.Response != nil && ev.Response.Usage != nil {
			u := ev.Response.Usage
			st.usage = &Usage{PromptTokens: u.InputTokens, CompletionTokens: u.OutputTokens, TotalTokens: u.TotalTokens}
		}
		return true, nil
	case eventFailed:
		var e *serverError
		if ev.Response != nil {
			e = ev.Response.Error
		}
		return false, providerError(e)
	case eventError:
		if ev.Error != nil {
			return false, providerError(ev.Error)
		}
		return false, providerError(&serverError{Code: ev.Code, Message: ev.Message})
	}
	return false, nil
}

func (st *responsesState) emitText(s string) {
	st.text.WriteString(s)
	st.onDelta(Delta{Kind: DeltaText, Text: s})
}

func (st *responsesState) itemDone(raw json.RawMessage) error {
	var it outputItem
	if err := json.Unmarshal(raw, &it); err != nil {
		return fmt.Errorf("malformed output item: %w", err)
	}
	switch it.Type {
	case itemFunctionCall:
		args := it.Arguments
		if args == "" {
			args = "{}"
		}
		st.calls = append(st.calls, ToolCall{ID: it.CallID, Type: ToolTypeFunction, Function: FunctionCall{Name: it.Name, Arguments: args}})
	case itemReasoning:
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			return fmt.Errorf("malformed output item: %w", err)
		}
		delete(fields, fieldItemID)
		item, err := json.Marshal(fields)
		if err != nil {
			return err
		}
		st.reasoning = append(st.reasoning, item)
	case itemMessage:
		// A message can arrive without any text delta (seen live after a tool result);
		// its text is then shown in one piece so the caller still displays it.
		streamed := st.streamed[it.ID] || st.streamed[unnamedItem]
		delete(st.streamed, unnamedItem)
		if streamed {
			return nil
		}
		var b strings.Builder
		for _, p := range it.Content {
			if p.Type == partOutputText {
				b.WriteString(p.Text)
			}
		}
		if b.Len() > 0 {
			st.emitText(b.String())
		}
	}
	return nil
}

// providerError keeps only the server's code and message, cleaned and bounded.
func providerError(e *serverError) error {
	if e == nil {
		return errors.New("provider error: the response failed without details")
	}
	return errors.New("provider error: " + serverDetail(e))
}

func serverDetail(e *serverError) string {
	code := e.Code
	if code == "" {
		code = e.Type
	}
	msg := cleanServerText(e.Message)
	if code == "" {
		return msg
	}
	return cleanServerText(code) + ": " + msg
}

// responsesStatusError prefers the JSON error object of the body over the raw snippet.
func responsesStatusError(code int, body []byte) error {
	var v struct {
		Error *serverError `json:"error"`
	}
	if json.Unmarshal(body, &v) == nil && v.Error != nil && (v.Error.Message != "" || v.Error.Code != "" || v.Error.Type != "") {
		return fmt.Errorf("provider returned HTTP %d: %s", code, serverDetail(v.Error))
	}
	return chatStatusError(code, body)
}
