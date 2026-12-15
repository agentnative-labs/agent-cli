package claudecodetest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
)

// notification is the id rpc takes for a message without one.
const notification = 0

func (f *fake) newID() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	return f.nextID
}

// rpc posts one JSON-RPC message; a notification has no id and expects no body.
func (f *fake) rpc(method string, params any, id int) (json.RawMessage, error) {
	msg := map[string]any{"jsonrpc": "2.0", "method": method, "params": params}
	notify := id == notification
	if !notify {
		msg["id"] = id
	}
	body, _ := json.Marshal(msg)
	req, _ := http.NewRequest(http.MethodPost, f.url, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+f.rec.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if notify {
		if resp.StatusCode != http.StatusAccepted {
			return nil, fmt.Errorf("%s: status %d", method, resp.StatusCode)
		}
		return nil, nil
	}
	var out struct {
		Result json.RawMessage `json:"result"`
		Error  *struct{ Message string }
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	if out.Error != nil {
		return nil, fmt.Errorf("%s: %s", method, out.Error.Message)
	}
	return out.Result, nil
}

func (f *fake) connect() error {
	data, err := os.ReadFile(f.rec.Flag(flagMCPConfig))
	if err != nil {
		return err
	}
	f.rec.Config = string(data)
	var cfg struct {
		MCPServers map[string]struct {
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return err
	}
	srv := cfg.MCPServers[serverName]
	f.url, f.rec.Token = srv.URL, strings.TrimPrefix(srv.Headers["Authorization"], "Bearer ")
	if _, err := f.rpc("initialize", map[string]any{"protocolVersion": "2025-11-25"}, f.newID()); err != nil {
		return err
	}
	if _, err := f.rpc("notifications/initialized", nil, notification); err != nil {
		return err
	}
	res, err := f.rpc("tools/list", nil, f.newID())
	if err != nil {
		return err
	}
	var list struct{ Tools []json.RawMessage }
	err = json.Unmarshal(res, &list)
	f.rec.Tools = list.Tools
	return err
}

func (f *fake) callTool(id int, c Call) string {
	res, err := f.rpc("tools/call", map[string]any{"name": c.Name, "arguments": c.Args}, id)
	text := ""
	if err != nil {
		text = "rpc error: " + err.Error()
	} else {
		var r struct {
			Content []struct{ Text string }
			IsError bool `json:"isError"`
		}
		_ = json.Unmarshal(res, &r)
		if len(r.Content) > 0 {
			text = r.Content[0].Text
		}
		if r.IsError {
			text = "error: " + text
		}
	}
	f.mu.Lock()
	f.rec.Results = append(f.rec.Results, text)
	f.rec.RawResults = append(f.rec.RawResults, res)
	f.mu.Unlock()
	f.save()
	return text
}
