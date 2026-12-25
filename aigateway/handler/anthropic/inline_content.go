package anthropic

import (
	"bytes"
	"encoding/json"
	"strings"

	"opencsg.com/csghub-server/aigateway/types"
)

// An Anthropic search result has a string source. Decode the block type before
// applying the image source schema used by the regular content-block decoder.
func adapterContentBlocks(msg types.AnthropicMessage) ([]types.AnthropicContentBlock, error) {
	if msg.Role != "user" {
		return types.ParseAnthropicContentBlocks(msg.Content)
	}
	return adapterUserContent(msg.Content)
}

func adapterUserContent(raw json.RawMessage) ([]types.AnthropicContentBlock, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '[' {
		return types.ParseAnthropicContentBlocks(raw)
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	var blocks []types.AnthropicContentBlock
	for _, item := range items {
		var header struct {
			Type            string
			Source, Content json.RawMessage
		}
		if err := json.Unmarshal(item, &header); err != nil {
			continue
		}
		var block types.AnthropicContentBlock
		switch header.Type {
		case "document", "search_result":
			content := header.Content
			if header.Type == "document" {
				var source struct {
					types.AnthropicImageSource
					Content json.RawMessage
				}
				if err := json.Unmarshal(header.Source, &source); err != nil {
					continue // Only project recognized document source schemas.
				}
				switch source.Type {
				case "text":
					blocks = append(blocks, types.AnthropicContentBlock{Type: "text", Text: source.Data})
					continue
				case "content":
					content = source.Content
				default:
					blocks = append(blocks, types.AnthropicContentBlock{Type: "document", Source: &source.AnthropicImageSource})
					continue
				}
			}
			nested, err := adapterUserContent(content)
			if err != nil {
				continue
			}
			for _, part := range nested {
				switch part.Type {
				case "text", "image", "document":
					blocks = append(blocks, part)
				}
			}
		default:
			if err := json.Unmarshal(item, &block); err != nil {
				continue
			}
			blocks = append(blocks, block)
		}
	}
	return blocks, nil
}

// Chat tool messages carry the original text projection. Responses tool
// outputs also accept typed image and text parts, preserving their order.
func adaptedToolResultText(raw json.RawMessage) string {
	blocks, _ := adapterUserContent(raw)
	var parts []string
	for _, block := range blocks {
		if block.Type == "text" && block.Text != "" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// Unknown content historically had no Responses projection. Keep forwarding
// the representable siblings when a provider introduces another source type.
func responsesInputPart(block types.AnthropicContentBlock) map[string]any {
	switch block.Type {
	case "text":
		return map[string]any{"type": "input_text", "text": block.Text}
	case "image":
		if imageURL, err := anthropicImageToChatURL(block.Source); err == nil {
			return map[string]any{"type": "input_image", "image_url": imageURL["url"]}
		}
	case "document":
		if block.Source == nil {
			return nil
		}
		switch block.Source.Type {
		case "url":
			if block.Source.URL != "" {
				return map[string]any{"type": "input_file", "file_url": block.Source.URL}
			}
		case "base64":
			if block.Source.MediaType == "application/pdf" && block.Source.Data != "" {
				return map[string]any{"type": "input_file", "filename": "document.pdf", "file_data": "data:application/pdf;base64," + block.Source.Data}
			}
		}
	}
	return nil
}

func responsesToolResult(raw json.RawMessage) any {
	blocks, _ := adapterUserContent(raw)
	parts := make([]map[string]any, 0, len(blocks))
	for _, block := range blocks {
		if part := responsesInputPart(block); part != nil {
			parts = append(parts, part)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	if len(parts) == 1 && parts[0]["type"] == "input_text" {
		return parts[0]["text"]
	}
	return parts
}
