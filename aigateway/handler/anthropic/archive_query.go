package anthropic

import (
	"encoding/json"
	"strings"

	"opencsg.com/csghub-server/aigateway/types"
)

// Adaptation splits one user message into upstream tool results followed by
// a user message. Keep the original lexical body in its original block order.
func mixedArchiveQuery(req *types.AnthropicMessagesRequest) []byte {
	if len(req.Messages) == 0 {
		return nil
	}
	last := req.Messages[len(req.Messages)-1]
	if last.Role != "user" {
		return nil
	}
	var blocks []struct {
		Type      string
		ToolUseID string `json:"tool_use_id"`
	}
	if json.Unmarshal(last.Content, &blocks) != nil {
		return nil
	}
	var ids []string
	hasUser := false
	for _, b := range blocks {
		switch b.Type {
		case "tool_result":
			ids = append(ids, b.ToolUseID)
		case "text", "image", "document", "search_result":
			hasUser = true
		}
	}
	if len(ids) == 0 || !hasUser {
		return nil
	}
	singleton := types.AnthropicMessagesRequest{Messages: []types.AnthropicMessage{last}}
	window := singleton.AutoRouteContext().CurrentInput
	if len(window) != 1 {
		return nil
	}
	body := window[0].Content
	if window[0].BodyParts != nil {
		body = strings.Join(window[0].BodyParts, "")
	}
	raw, _ := json.Marshal(struct {
		Content string   `json:"content"`
		IDs     []string `json:"tool_result_ids"`
	}{body, ids})
	return raw
}
