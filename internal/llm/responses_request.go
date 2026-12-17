package llm

import (
	"encoding/json"
	"fmt"
	"strings"
)

const (
	itemMessage            = "message"
	itemFunctionCall       = "function_call"
	itemFunctionCallOutput = "function_call_output"
	itemReasoning          = "reasoning"

	partInputText  = "input_text"
	partInputImage = "input_image"
	partOutputText = "output_text"

	includeEncryptedReasoning = "reasoning.encrypted_content"
	reasoningSummaryAuto      = "auto"
	instructionsSeparator     = "\n\n"
)

type responsesRequest struct {
	Model        string              `json:"model"`
	Stream       bool                `json:"stream"`
	Store        bool                `json:"store"`
	Include      []string            `json:"include"`
	Instructions string              `json:"instructions"`
	Input        []any               `json:"input"`
	Tools        []responsesTool     `json:"tools,omitempty"`
	Reasoning    *responsesReasoning `json:"reasoning,omitempty"`
}

type responsesReasoning struct {
	Effort  string `json:"effort"`
	Summary string `json:"summary"`
}

type responsesTool struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
	Strict      bool            `json:"strict"`
}

// inputMessage is a user message (no type) or an assistant message item.
type inputMessage struct {
	Type    string `json:"type,omitempty"`
	Role    string `json:"role"`
	Content []any  `json:"content"`
}

type textPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type imagePart struct {
	Type     string `json:"type"`
	ImageURL string `json:"image_url"`
}

type functionCallItem struct {
	Type      string `json:"type"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type functionOutputItem struct {
	Type   string `json:"type"`
	CallID string `json:"call_id"`
	Output string `json:"output"`
}

// encodeResponses builds a stateless request (store false): the whole conversation
// is sent every time and no item id is sent, since ids refer to stored items.
func encodeResponses(req Request) ([]byte, error) {
	input, instructions, err := responsesInput(req.Messages)
	if err != nil {
		return nil, err
	}
	body := responsesRequest{
		Model:        req.Model,
		Stream:       true,
		Include:      []string{includeEncryptedReasoning},
		Instructions: instructions,
		Input:        input,
	}
	for _, t := range req.Tools {
		body.Tools = append(body.Tools, responsesTool{Type: ToolTypeFunction, Name: t.Function.Name, Description: t.Function.Description, Parameters: t.Function.Parameters})
	}
	if req.Effort != "" {
		body.Reasoning = &responsesReasoning{Effort: req.Effort, Summary: reasoningSummaryAuto}
	}
	return json.Marshal(body)
}

func responsesInput(msgs []Message) ([]any, string, error) {
	var system []string
	input := []any{}
	turn := currentTurnStart(msgs)
	for i, m := range msgs {
		switch m.Role {
		case RoleSystem:
			system = append(system, m.Content)
		case RoleUser:
			input = append(input, inputMessage{Role: RoleUser, Content: userParts(m)})
		case RoleAssistant:
			// Encrypted reasoning carries the model's thinking between the tool calls of
			// one turn, and a turn always uses one model; replaying it to another model
			// after a model change is unverified, so earlier turns drop it.
			if i > turn {
				for _, r := range m.Reasoning {
					input = append(input, r)
				}
			}
			if m.Content != "" {
				input = append(input, inputMessage{Type: itemMessage, Role: RoleAssistant, Content: []any{textPart{Type: partOutputText, Text: m.Content}}})
			}
			for _, c := range m.ToolCalls {
				input = append(input, functionCallItem{Type: itemFunctionCall, CallID: c.ID, Name: c.Function.Name, Arguments: c.Function.Arguments})
			}
		case RoleTool:
			input = append(input, functionOutputItem{Type: itemFunctionCallOutput, CallID: m.ToolCallID, Output: m.Content})
		default:
			return nil, "", fmt.Errorf("message %d: role %q has no Responses API form", i, m.Role)
		}
	}
	return input, strings.Join(system, instructionsSeparator), nil
}

// currentTurnStart is the index of the last user message the user wrote, or -1.
func currentTurnStart(msgs []Message) int {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == RoleUser && !msgs[i].Synthetic {
			return i
		}
	}
	return -1
}

// userParts mirrors wireMessages: the text, then per image its label and the image.
func userParts(m Message) []any {
	var parts []any
	if m.Content != "" || len(m.Images) == 0 {
		parts = append(parts, textPart{Type: partInputText, Text: m.Content})
	}
	for _, img := range m.Images {
		if img.Label != "" {
			parts = append(parts, textPart{Type: partInputText, Text: img.Label})
		}
		parts = append(parts, imagePart{Type: partInputImage, ImageURL: img.DataURL()})
	}
	return parts
}
