package anthropic

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/types"
)

func TestArchivedQueryKeepsClientOrderAcrossAdaptation(t *testing.T) {
	var request types.AnthropicMessagesRequest
	require.NoError(t, json.Unmarshal([]byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"first "},{"type":"tool_result","tool_use_id":"c","content":" main.go\n"},{"type":"text","text":" last"}]}]}`), &request))
	messages, err := messagesToChatMessages(&request, false)
	require.NoError(t, err)
	require.Len(t, messages, 2)
	require.Equal(t, "tool", messages[0]["role"])
	require.Equal(t, "user", messages[1]["role"])
	require.JSONEq(t, `{"content":"first  main.go\n last","tool_result_ids":["c"]}`, string(mixedArchiveQuery(&request)))
}

func TestAdaptedResponsesInlineQuery(t *testing.T) {
	doc := `{"type":"document","source":{"type":"text","data":" 文件\n"}}`
	search := `{"type":"search_result","title":"metadata","source":"https://ignored","content":[{"type":"text","text":" search "}]}`
	nested := `{"type":"document","source":{"type":"content","content":[` + search + `]}}`
	tool := `{"type":"tool_result","tool_use_id":"c","content":[` + doc + `]}`
	for _, tc := range []struct{ name, blocks, input, archive string }{
		{"document and search", doc + "," + nested,
			`[{"type":"message","role":"user","content":[{"type":"input_text","text":" 文件\n"},{"type":"input_text","text":" search "}]}]`, ""},
		{"mixed result", search + "," + tool,
			`[{"type":"function_call_output","call_id":"c","output":" 文件\n"},{"type":"message","role":"user","content":[{"type":"input_text","text":" search "}]}]`,
			`{"content":" search  文件\n","tool_result_ids":["c"]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := &types.AnthropicMessagesRequest{Messages: []types.AnthropicMessage{{Role: "user", Content: json.RawMessage("[" + tc.blocks + "]")}}}
			response, err := messagesToResponsesRequest(req, "upstream")
			require.NoError(t, err)
			require.JSONEq(t, tc.input, string(response.Input))
			if tc.archive == "" {
				require.Empty(t, mixedArchiveQuery(req))
			} else {
				require.JSONEq(t, tc.archive, string(mixedArchiveQuery(req)))
			}
		})
	}
}

func TestAdaptedResponsesDocumentSourcesAndUnknownSiblings(t *testing.T) {
	for _, tc := range []struct{ source, part string }{
		{`{"type":"url","url":"https://example.org/report"}`, `,{"type":"input_file","file_url":"https://example.org/report"}`},
		{`{"type":"base64","media_type":"application/pdf","data":"ZmlsZQ=="}`, `,{"type":"input_file","filename":"document.pdf","file_data":"data:application/pdf;base64,ZmlsZQ=="}`},
		{`{"type":"provider_specific","data":"opaque"}`, ""},
	} {
		req := &types.AnthropicMessagesRequest{Messages: []types.AnthropicMessage{{Role: "user", Content: json.RawMessage(`[{"type":"text","text":"keep"},{"type":"document","source":` + tc.source + `}]`)}}}
		resp, err := messagesToResponsesRequest(req, "upstream")
		require.NoError(t, err)
		require.JSONEq(t, `[{"type":"message","role":"user","content":[{"type":"input_text","text":"keep"}`+tc.part+`]}]`, string(resp.Input))
	}
}

func TestToolResultTextAndImageAdaptation(t *testing.T) {
	req := &types.AnthropicMessagesRequest{Messages: []types.AnthropicMessage{{Role: "user", Content: json.RawMessage(`[
		{"type":"tool_result","tool_use_id":"c","content":[
			{"type":"text","text":"before"},
			{"type":"image","source":{"type":"url","url":"https://example.org/image"}},
			{"type":"search_result","source":"metadata","content":[{"type":"text","text":"after"}]}
		]}]`)}}}
	resp, err := messagesToResponsesRequest(req, "model")
	require.NoError(t, err)
	require.JSONEq(t, `[{"type":"function_call_output","call_id":"c","output":[{"type":"input_text","text":"before"},{"type":"input_image","image_url":"https://example.org/image"},{"type":"input_text","text":"after"}]}]`, string(resp.Input))
	chat, err := messagesToChatMessages(req, false)
	require.NoError(t, err)
	require.Equal(t, "before\nafter", chat[0]["content"])
}
