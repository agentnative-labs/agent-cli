package llm

import (
	"encoding/base64"
	"slices"
)

const (
	PartText     = "text"
	PartImageURL = "image_url"

	dataURLPrefix = "data:"
	dataURLBase64 = ";base64,"
)

// Image is image data held in memory for one request; Label, when set, is sent as a
// text part right before it.
type Image struct {
	MIME  string
	Data  []byte
	Label string
}

// DataURL is the image as a data URL, the form Chat Completions accepts inline.
func (i Image) DataURL() string {
	return dataURLPrefix + i.MIME + dataURLBase64 + base64.StdEncoding.EncodeToString(i.Data)
}

// WithoutImages returns msgs without synthetic messages and without image data. It
// returns msgs itself when there is nothing to drop, and never modifies msgs.
func WithoutImages(msgs []Message) []Message {
	if !slices.ContainsFunc(msgs, func(m Message) bool { return m.Synthetic || m.Images != nil }) {
		return msgs
	}
	out := make([]Message, 0, len(msgs))
	for _, m := range msgs {
		if !m.Synthetic {
			m.Images = nil
			out = append(out, m)
		}
	}
	return out
}

// ContentPart is one element of a message's content array.
type ContentPart struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	ImageURL *ImageURL `json:"image_url,omitempty"`
}

type ImageURL struct {
	URL string `json:"url"`
}

// partsMessage is a message whose content is a parts array; only messages with images use it.
type partsMessage struct {
	Role    string        `json:"role"`
	Content []ContentPart `json:"content"`
}

// wireMessages leaves msgs as they are when none has images, so such requests encode
// exactly as plain string contents.
func wireMessages(msgs []Message) any {
	if !slices.ContainsFunc(msgs, func(m Message) bool { return len(m.Images) > 0 }) {
		return msgs
	}
	out := make([]any, len(msgs))
	for i, m := range msgs {
		out[i] = m
		if len(m.Images) == 0 {
			continue
		}
		var parts []ContentPart
		if m.Content != "" {
			parts = append(parts, ContentPart{Type: PartText, Text: m.Content})
		}
		for _, img := range m.Images {
			if img.Label != "" {
				parts = append(parts, ContentPart{Type: PartText, Text: img.Label})
			}
			parts = append(parts, ContentPart{Type: PartImageURL, ImageURL: &ImageURL{URL: img.DataURL()}})
		}
		out[i] = partsMessage{Role: m.Role, Content: parts}
	}
	return out
}
