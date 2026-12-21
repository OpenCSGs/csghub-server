package anthropic

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An OpenAI-compatible upstream may report a mid-stream failure as a bare
// `data: {"error":...}` chunk without an `event: error` line. The adapter must
// surface it as an Anthropic error event instead of a successful end_turn.
func TestStreamDataOnlyErrorChunkBecomesErrorEvent(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		fmt.Fprintf(w, "%s\n\n", chatChunk(`{"content":"partial"}`, "null"))
		fmt.Fprint(w, "data: {\"error\":{\"message\":\"upstream overloaded\",\"type\":\"server_error\"}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()

	planner := &fakePlanner{target: makeMessagesTarget(upstream.URL+"/v1/chat/completions", "")}
	handler := makeTestHandlerWithPlanner(planner)
	w := dispatchWithTarget(t, handler, fmt.Sprintf(toolCallsRequestBody, true), planner)
	require.Equal(t, 200, w.Code)

	var names []string
	var errMsg string
	for _, ev := range parseSSEEvents(t, w.Body.String()) {
		names = append(names, ev.Event)
		if ev.Event == "error" {
			e, _ := ev.Data["error"].(map[string]any)
			errMsg, _ = e["message"].(string)
		}
	}
	assert.Contains(t, names, "error")
	assert.NotContains(t, names, "message_stop")
	assert.NotContains(t, names, "message_delta")
	assert.Equal(t, "upstream overloaded", errMsg)
}
