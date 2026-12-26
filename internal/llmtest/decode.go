package llmtest

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/agentnative-labs/agent-cli/internal/llm"
)

const (
	dataURLPrefix = "data:"
	dataURLBase64 = ";base64,"
	partSeparator = "\n"
)

// wireMessage takes content as sent: a string, null or a parts array.
type wireMessage struct {
	llm.Message
	Content json.RawMessage `json:"content"`
}

// decodeRequest records a request body, turning parts arrays into Content, Images and Parts.
func decodeRequest(body []byte) (Request, error) {
	type plain Request
	var v struct {
		plain
		Messages []wireMessage `json:"messages"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		return Request(v.plain), err
	}
	req := Request(v.plain)
	_ = json.Unmarshal(body, &req.Keys)
	req.Messages = make([]llm.Message, len(v.Messages))
	req.Parts = make([][]llm.ContentPart, len(v.Messages))
	for i, w := range v.Messages {
		m, parts, err := w.decode()
		if err != nil {
			return req, fmt.Errorf("message %d: %w", i, err)
		}
		req.Messages[i], req.Parts[i] = m, parts
	}
	return req, nil
}

func (w wireMessage) decode() (llm.Message, []llm.ContentPart, error) {
	m := w.Message
	if len(w.Content) == 0 || w.Content[0] != '[' {
		if len(w.Content) > 0 {
			if err := json.Unmarshal(w.Content, &m.Content); err != nil {
				return m, nil, err
			}
		}
		return m, nil, nil
	}
	var parts []llm.ContentPart
	if err := json.Unmarshal(w.Content, &parts); err != nil {
		return m, nil, err
	}
	var texts []string
	for _, p := range parts {
		switch {
		case p.Type == llm.PartText:
			texts = append(texts, p.Text)
		case p.Type == llm.PartImageURL && p.ImageURL != nil:
			img, err := decodeDataURL(p.ImageURL.URL)
			if err != nil {
				return m, nil, err
			}
			m.Images = append(m.Images, img)
		default:
			return m, nil, fmt.Errorf("unknown content part %q", p.Type)
		}
	}
	m.Content = strings.Join(texts, partSeparator)
	return m, parts, nil
}

func decodeDataURL(url string) (llm.Image, error) {
	rest, ok := strings.CutPrefix(url, dataURLPrefix)
	mime, data, found := strings.Cut(rest, dataURLBase64)
	if !ok || !found {
		return llm.Image{}, fmt.Errorf("not a base64 data URL: %.40q", url)
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	return llm.Image{MIME: mime, Data: raw}, err
}
