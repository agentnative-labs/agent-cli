// Package tool defines the tools a model can call and the registry that runs them.
package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

const (
	ReadName  = "read"
	WriteName = "write"
	EditName  = "edit"
	BashName  = "bash"
	ImageName = "image"
	// OutlineName is the tool that lists the symbols of one file with Universal Ctags.
	OutlineName = "outline"
	// WebFetchName is the opt-in tool that reads a web page.
	WebFetchName = "webfetch"
	// ChangesName is the opt-in tool that shows a reviewer what the current top-level run changed.
	ChangesName = "changes"
	// AgentName is the subagent tool; the agent package implements it because it runs the agent loop.
	AgentName = "agent"

	ArgPath       = "path"
	ArgCommand    = "command"
	ArgContent    = "content"
	ArgOffset     = "offset"
	ArgLimit      = "limit"
	ArgOldString  = "old_string"
	ArgNewString  = "new_string"
	ArgReplaceAll = "replace_all"
	ArgTimeout    = "timeout"
	ArgAgent      = "agent"
	ArgPrompt     = "prompt"
	ArgModel      = "model"
	// ArgDescription is the agent tool's optional task label.
	ArgDescription = "description"
	ArgAspectRatio = "aspect_ratio"
	ArgReference   = "reference"
	ArgURL         = "url"
	ArgRender      = "render"

	TypeString  = "string"
	TypeInteger = "integer"
	TypeBoolean = "boolean"
	TypeObject  = "object"

	jsonNull = "null"

	summaryMaxLen = 80
)

// Call is one invocation. Agent is the name of the calling agent, used by the guard.
type Call struct {
	Agent string
	// RunID is the calling agent run; changes keeps its state per run. Empty outside a run.
	RunID string
	Args  json.RawMessage
}

type Result struct {
	Text    string
	IsError bool
	// Image is an image for the model to see alongside Text; read sets it for image files.
	Image *Image
}

type Tool interface {
	Name() string
	Description() string
	Schema() Schema
	Run(ctx context.Context, call Call) Result
}

type Property struct {
	Type        string   `json:"type"`
	Description string   `json:"description,omitempty"`
	Enum        []string `json:"enum,omitempty"`
}

type Schema struct {
	Properties map[string]Property
	Required   []string
}

func (s Schema) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Type                 string              `json:"type"`
		Properties           map[string]Property `json:"properties"`
		Required             []string            `json:"required,omitempty"`
		AdditionalProperties bool                `json:"additionalProperties"`
	}{TypeObject, s.Properties, s.Required, false})
}

func errorf(format string, args ...any) Result {
	return Result{Text: fmt.Sprintf(format, args...), IsError: true}
}

type Registry struct {
	tools map[string]Tool
}

func NewRegistry(tools ...Tool) *Registry {
	r := &Registry{tools: make(map[string]Tool, len(tools))}
	for _, t := range tools {
		r.tools[t.Name()] = t
	}
	return r
}

func (r *Registry) Get(name string) (Tool, bool) {
	t, ok := r.tools[name]
	return t, ok
}

// Names lists the registered tools in alphabetical order.
func (r *Registry) Names() []string {
	return slices.Sorted(maps.Keys(r.tools))
}

// Run validates the arguments against the tool's schema before executing it and
// turns a panic into an error result.
func (r *Registry) Run(ctx context.Context, name string, call Call) (res Result) {
	t, ok := r.tools[name]
	if !ok {
		return errorf("unknown tool %q", name)
	}
	if err := Validate(t.Schema(), call.Args); err != nil {
		return errorf("invalid arguments for %s: %v", name, err)
	}
	defer func() {
		if p := recover(); p != nil {
			res = errorf("tool %s panicked: %v", name, p)
		}
	}()
	return t.Run(ctx, call)
}

// Validate checks required and unknown fields; enum values are left to the tool.
func Validate(s Schema, args json.RawMessage) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(args, &fields); err != nil {
		return err
	}
	for _, req := range s.Required {
		v, ok := fields[req]
		if !ok || bytes.Equal(v, []byte(jsonNull)) {
			return fmt.Errorf("missing required field %q", req)
		}
	}
	for k := range fields {
		if _, ok := s.Properties[k]; !ok {
			return fmt.Errorf("unknown field %q", k)
		}
	}
	return nil
}

// Summary is a short one-line description of a call to the named tool for display.
func Summary(name string, args json.RawMessage) string {
	var fields map[string]any
	_ = json.Unmarshal(args, &fields)
	s := string(args)
	if v, ok := agentSummary(name, fields); ok {
		s = v
	} else {
		for _, key := range []string{ArgCommand, ArgPath, ArgURL} {
			if v, ok := fields[key].(string); ok {
				s = v
				break
			}
		}
	}
	if name == WebFetchName {
		s = redactUserinfo(s)
	}
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i] + " ..."
	}
	if r := []rune(s); len(r) > summaryMaxLen {
		s = string(r[:summaryMaxLen]) + "..."
	}
	return s
}

// agentSummary is "name (model): label" for a subagent call with parseable arguments.
func agentSummary(name string, fields map[string]any) (string, bool) {
	agentName, ok := fields[ArgAgent].(string)
	if name != AgentName || !ok || agentName == "" {
		return "", false
	}
	if model, ok := fields[ArgModel].(string); ok && model != "" {
		agentName += " (" + model + ")"
	}
	description, _ := fields[ArgDescription].(string)
	prompt, _ := fields[ArgPrompt].(string)
	return agentName + ": " + Label(description, prompt), true
}
