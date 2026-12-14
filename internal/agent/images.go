package agent

import (
	"fmt"
	"path/filepath"

	"github.com/semiherdogan/agent-cli/internal/llm"
	"github.com/semiherdogan/agent-cli/internal/mcp"
	"github.com/semiherdogan/agent-cli/internal/tool"
)

// imageLabel precedes each image in the message that carries a turn's tool images.
const imageLabel = "Image from %s %s:"

// promptImages are the user's attachments in the form the bridge sends.
func (r *run) promptImages() []mcp.Image {
	images := make([]mcp.Image, len(r.Images))
	for i, img := range r.Images {
		images[i] = mcp.Image{MIME: img.MIME, Data: img.Data}
	}
	return images
}

// imageMessage is the one user message that carries the images of an assistant turn's
// tool results, in call order. Tool messages stay text only because some
// OpenAI-compatible backends silently drop images there.
func imageMessage(calls []llm.ToolCall, results []tool.Result) (llm.Message, bool) {
	var images []llm.Image
	for i, res := range results {
		if res.Image == nil {
			continue
		}
		images = append(images, llm.Image{
			MIME:  res.Image.MIME,
			Data:  res.Image.Data,
			Label: fmt.Sprintf(imageLabel, calls[i].Function.Name, filepath.Base(res.Image.Path)),
		})
	}
	if len(images) == 0 {
		return llm.Message{}, false
	}
	return llm.Message{Role: llm.RoleUser, Images: images, Synthetic: true}, true
}
