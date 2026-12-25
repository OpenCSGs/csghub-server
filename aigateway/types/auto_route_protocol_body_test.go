package types

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCustomToolOutputsStayInTheirUserTurn(t *testing.T) {
	var r ResponsesRequest
	require.NoError(t, json.Unmarshal([]byte(`{"input":[
	{"role":"user","content":"old"},{"type":"custom_tool_call_output","output":"old result"},
	{"role":"user","content":"now"},
	{"type":"custom_tool_call","name":"ignored","input":"ignored"},
	{"type":"custom_tool_call_output","call_id":"ignored","output":" {\"text\":\"literal\"}\n"},
	{"type":"custom_tool_call_output","output":[{"type":"input_text","text":" A\n"},{"type":"input_image","text":"ignored"},{"type":"input_text","text":" B "}]}
	]}`), &r))
	input := r.AutoRouteContext()
	require.Len(t, input.CurrentInput, 3)
	require.True(t, input.HasLegacyMessages())
	_, oldHistory, oldCurrent := input.LegacyMessages()
	require.Len(t, oldHistory, 1)
	require.Equal(t, "old", oldHistory[0].Content)
	require.Len(t, oldCurrent, 1)
	require.Equal(t, "now", oldCurrent[0].Content)
	for i, want := range []string{"now", " {\"text\":\"literal\"}\n", " A\n B "} {
		msg := input.CurrentInput[i]
		if i > 0 {
			require.Equal(t, "tool", msg.Role)
		}
		body := msg.Content
		if msg.BodyParts != nil {
			body = strings.Join(msg.BodyParts, "")
		}
		require.Equal(t, want, body)
	}
}

func TestAnthropicTextSourcesDecodeAtRoutingEntry(t *testing.T) {
	var r AnthropicMessagesRequest
	require.NoError(t, json.Unmarshal([]byte(`{"messages":[
	{"role":"user","content":"old"},
	{"role":"user","content":[
	  {"type":"text","text":"start "},
	  {"type":"search_result","source":"https://ignored","title":"ignored","content":[{"type":"text","text":"direct\n"}]},
	  {"type":"tool_result","tool_use_id":"ignored","content":[
	    {"type":"document","title":"ignored","source":{"type":"text","media_type":"text/plain","data":" {\"text\":\"literal\"}\n"}},
	    {"type":"document","source":{"type":"content","content":[{"type":"text","text":"one "},{"type":"image","source":{"type":"base64","data":"ignored"}}]}},
	    {"type":"document","source":{"type":"base64","data":"ignored"}},
	    {"type":"document","source":{"type":"url","url":"ignored"}},
	    {"type":"search_result","source":"https://ignored","content":[{"type":"text","text":"tail "}]}
	  ]}
	]}]}`), &r))
	in := r.AutoRouteContext()
	require.Len(t, in.CurrentInput, 1)
	require.True(t, in.HasLegacyMessages())
	_, oldHistory, oldCurrent := in.LegacyMessages()
	require.Empty(t, oldHistory)
	require.Len(t, oldCurrent, 1)
	require.Equal(t, "old", oldCurrent[0].Content)
	require.Equal(t, "start direct\n {\"text\":\"literal\"}\none tail ", strings.Join(in.CurrentInput[0].BodyParts, ""))
}
