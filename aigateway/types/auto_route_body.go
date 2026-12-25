package types

import (
	"encoding/json"

	"github.com/openai/openai-go/v3"
)

// chatQueryBodyParts keeps literal string content intact, even if it looks
// like JSON. For arrays, only typed text parts contribute to query statistics.
func chatQueryBodyParts(msg openai.ChatCompletionMessageParamUnion) []string {
	switch content := msg.GetContent().AsAny().(type) {
	case string, *string:
		return nil
	case *[]openai.ChatCompletionContentPartTextParam:
		parts := make([]string, 0, len(*content))
		for _, part := range *content {
			parts = append(parts, part.Text)
		}
		return parts
	case *[]openai.ChatCompletionContentPartUnionParam:
		parts := make([]string, 0, len(*content))
		for _, part := range *content {
			if part.OfText != nil {
				parts = append(parts, part.OfText.Text)
			}
		}
		return parts
	default:
		return []string{}
	}
}

// Responses message content and function outputs may be literal strings or
// typed blocks. Media references and item metadata are outside the body.
func responsesQueryBodyParts(item map[string]any) []string {
	value := item["content"]
	if item["type"] == "function_call_output" {
		value = item["output"]
	}
	if _, ok := value.(string); ok {
		return nil // The normalized message already holds the decoded string.
	}
	return appendResponsesBodyParts([]string{}, value)
}

func appendResponsesBodyParts(parts []string, value any) []string {
	switch v := value.(type) {
	case string:
		return append(parts, v)
	case []any:
		for _, block := range v {
			parts = appendResponsesBodyParts(parts, block)
		}
	case map[string]any:
		switch v["type"] {
		case "input_text", "output_text", "text", nil:
			if text, ok := v["text"].(string); ok && text != "" {
				return append(parts, text)
			}
			if v["type"] == nil {
				// Gateway-compatible object outputs follow these fields in the same order as responsesItemText.
				for _, field := range []string{"output", "arguments", "content"} {
					parts = appendResponsesBodyParts(parts, v[field])
				}
			}
		}
	}
	return parts
}

// Routing reads only the source variants that carry inline text. Anthropic
// search results use a string source, while images and documents use an object.
func anthropicRoutingParts(raw json.RawMessage, includeToolInput bool) ([]string, bool) {
	var literal string
	if json.Unmarshal(raw, &literal) == nil {
		if literal == "" {
			return nil, false
		}
		return []string{literal}, false
	}
	var blocks []struct {
		Type                   string
		Text                   string
		Input, Content, Source json.RawMessage
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return nil, false
	}
	var parts []string
	var extended bool
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if b.Text != "" {
				parts = append(parts, b.Text)
			}
		case "tool_use":
			if len(b.Input) != 0 && string(b.Input) != "null" {
				if includeToolInput {
					parts = append(parts, string(b.Input))
				} else {
					extended = true
				}
			}
		case "tool_result", "search_result":
			nested, changed := anthropicRoutingParts(b.Content, includeToolInput)
			parts = append(parts, nested...)
			extended = extended || changed || b.Type == "search_result"
		case "document":
			extended = true
			var source struct {
				Type, Data string
				Content    json.RawMessage
			}
			if json.Unmarshal(b.Source, &source) != nil {
				continue
			}
			switch source.Type {
			case "text":
				if source.Data != "" {
					parts = append(parts, source.Data)
				}
			case "content":
				nested, _ := anthropicRoutingParts(source.Content, false)
				parts = append(parts, nested...)
			}
		}
	}
	return parts, extended
}
