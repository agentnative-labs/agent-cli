package main

// Development aid, to be removed with the next task (the Responses API client): the
// hidden `login --probe` sends one fixed request to the Responses API with the stored
// sign-in and writes the raw answer to a file, to capture real traffic.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/semiherdogan/agent-cli/internal/oauth"
	"github.com/semiherdogan/agent-cli/internal/subscription"
)

const (
	flagProbe         = "probe"
	flagProbeModel    = "probe-model"
	flagProbeFollowup = "probe-followup"

	probePath      = "/responses"
	probeFileMode  = 0o600
	probeTimeout   = 5 * time.Minute
	probeMaxBody   = 32 << 20
	probeSeparator = "\n\n===== follow-up request =====\n\n"
	probeToolValue = "12:00"

	sseDataPrefix      = "data:"
	eventItemDone      = "response.output_item.done"
	eventCompleted     = "response.completed"
	itemFunctionCall   = "function_call"
	itemFunctionOutput = "function_call_output"
	fieldID            = "id"
)

// probeDroppedHeaders are substrings of header names never written to the probe file.
var probeDroppedHeaders = []string{"cookie", "auth", "token"}

var probeUserMessage = map[string]any{"role": "user", "content": []any{
	map[string]any{"type": "input_text", "text": "Call get_time with zone UTC, then stop."},
}}

type probeOptions struct {
	file, model string
	followup    bool
}

func probeFlags(fs *flag.FlagSet) *probeOptions {
	o := &probeOptions{}
	fs.StringVar(&o.file, flagProbe, "", "")
	fs.StringVar(&o.model, flagProbeModel, "", "")
	fs.BoolVar(&o.followup, flagProbeFollowup, false, "")
	return o
}

func probeBody(model string, input []any) ([]byte, error) {
	return json.Marshal(map[string]any{
		"model":        model,
		"stream":       true,
		"store":        false,
		"instructions": "You are a test. Call the tool.",
		"input":        input,
		"tools": []any{map[string]any{
			"type": "function", "name": "get_time", "description": "Returns the time.", "strict": false,
			"parameters": map[string]any{
				"type":       "object",
				"properties": map[string]any{"zone": map[string]any{"type": "string"}, "format": map[string]any{"type": "string"}},
				"required":   []string{"zone"},
			},
		}},
		"reasoning": map[string]any{"effort": "low", "summary": "auto"},
		"include":   []string{"reasoning.encrypted_content"},
	})
}

func runProbe(ctx context.Context, s signin, t target, o *probeOptions, stdout io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	src := &subscription.Source{Provider: t.desc, Store: t.store, Name: t.name, HTTP: s.http, Now: s.now, LockDir: t.stateDir}
	token, err := src.Token(ctx)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(o.file, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, probeFileMode)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if err := f.Chmod(probeFileMode); err != nil {
		return err
	}
	input := []any{probeUserMessage}
	status, body, err := probeOnce(ctx, s.http, t.desc.APIBaseURL+probePath, token, o.model, input, f)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "%s\nHTTP %d\n", o.file, status)
	if !o.followup {
		return nil
	}
	next, err := followupInput(body)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(f, probeSeparator); err != nil {
		return err
	}
	status, _, err = probeOnce(ctx, s.http, t.desc.APIBaseURL+probePath, token, o.model, append(input, next...), f)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "follow-up HTTP %d\n", status)
	return nil
}

// probeOnce sends one request and writes status line, filtered headers and the raw body to w.
func probeOnce(ctx context.Context, hc *http.Client, endpoint, token, model string, input []any, w io.Writer) (int, []byte, error) {
	payload, err := probeBody(model, input)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := hc.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := oauth.ReadLimited(resp.Body, probeMaxBody)
	if err != nil {
		return 0, nil, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s\n", resp.Proto, resp.Status)
	for _, name := range slices.Sorted(maps.Keys(resp.Header)) {
		if keepHeader(name) {
			for _, v := range resp.Header[name] {
				fmt.Fprintf(&b, "%s: %s\n", name, v)
			}
		}
	}
	b.WriteString("\n")
	if _, err := io.WriteString(w, b.String()); err != nil {
		return 0, nil, err
	}
	if _, err := w.Write(body); err != nil {
		return 0, nil, err
	}
	return resp.StatusCode, body, nil
}

func keepHeader(name string) bool {
	lower := strings.ToLower(name)
	for _, s := range probeDroppedHeaders {
		if strings.Contains(lower, s) {
			return false
		}
	}
	return true
}

// followupInput is the first response's output items without their ids, then the tool result.
func followupInput(sse []byte) ([]any, error) {
	var done, final []json.RawMessage
	sc := bufio.NewScanner(bytes.NewReader(sse))
	sc.Buffer(nil, probeMaxBody)
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), sseDataPrefix)
		if !ok {
			continue
		}
		var ev struct {
			Type     string          `json:"type"`
			Item     json.RawMessage `json:"item"`
			Response struct {
				Output []json.RawMessage `json:"output"`
			} `json:"response"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(data)), &ev) != nil {
			continue
		}
		switch ev.Type {
		case eventItemDone:
			done = append(done, ev.Item)
		case eventCompleted:
			final = ev.Response.Output
		}
	}
	items := done
	if len(final) > 0 {
		items = final
	}
	var out []any
	callID := ""
	for _, raw := range items {
		var item map[string]json.RawMessage
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, errors.New("first response has an output item that is not an object")
		}
		delete(item, fieldID)
		var typ, id string
		_ = json.Unmarshal(item["type"], &typ)
		if typ == itemFunctionCall && callID == "" {
			_ = json.Unmarshal(item["call_id"], &id)
			callID = id
		}
		out = append(out, item)
	}
	if callID == "" {
		return nil, errors.New("first response has no function call; nothing to follow up")
	}
	return append(out, map[string]any{"type": itemFunctionOutput, "call_id": callID, "output": probeToolValue}), nil
}
