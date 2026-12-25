package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	responsespkg "opencsg.com/csghub-server/aigateway/handler/responses"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/component"
	"opencsg.com/csghub-server/aigateway/handler/streamdecoder"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/rpc"
)

type responsesNativeResponseWriter interface {
	http.ResponseWriter
	http.Flusher
	Finalize() error
	StatusCode() int
	FirstWriteAt() time.Time
}

func newResponsesNativeResponseWriter(w gin.ResponseWriter, stream bool, transformer *responsesNativePayloadTransformer, moderation component.Moderation, sessionID string) responsesNativeResponseWriter {
	if stream {
		return newResponsesNativeStreamWriter(w, transformer, moderation, sessionID)
	}
	return newResponsesNativeNonStreamWriter(w, transformer, moderation, sessionID)
}

type responsesNativeStreamWriter struct {
	ginWriter    gin.ResponseWriter
	transformer  *responsesNativePayloadTransformer
	decoder      *streamdecoder.SSEDecoder
	moderation   component.Moderation
	sessionID    string
	failed       bool
	passthrough  bool
	wroteContent bool
	checkClosed  bool
	statusCode   int
	firstWriteAt time.Time
}

func newResponsesNativeStreamWriter(w gin.ResponseWriter, transformer *responsesNativePayloadTransformer, moderation component.Moderation, sessionID string) *responsesNativeStreamWriter {
	return &responsesNativeStreamWriter{
		ginWriter:   w,
		transformer: transformer,
		decoder:     streamdecoder.NewSSE(),
		moderation:  moderation,
		sessionID:   sessionID,
	}
}

func (w *responsesNativeStreamWriter) Header() http.Header {
	return w.ginWriter.Header()
}

func (w *responsesNativeStreamWriter) WriteHeader(code int) {
	w.statusCode = code
	if isUpstreamHTTPError(code) {
		w.passthrough = true
		w.ginWriter.Header().Del("Content-Length")
		w.ginWriter.WriteHeader(code)
		return
	}
	w.ginWriter.Header().Set("Content-Type", "text/event-stream")
	w.ginWriter.Header().Del("Content-Length")
	w.ginWriter.WriteHeader(code)
}

func (w *responsesNativeStreamWriter) Flush() {
	w.ginWriter.Flush()
}

func (w *responsesNativeStreamWriter) StatusCode() int {
	if w.statusCode != 0 {
		return w.statusCode
	}
	return http.StatusOK
}

func (w *responsesNativeStreamWriter) FirstWriteAt() time.Time {
	return w.firstWriteAt
}

func (w *responsesNativeStreamWriter) Finalize() error {
	if w.failed || w.passthrough {
		w.cleanupStreamModeration()
		return nil
	}
	if w.moderation != nil && w.wroteContent && !w.checkClosed {
		ctx, cancel := responsespkg.ModerationContext()
		result, err := w.closeStreamModeration(ctx)
		cancel()
		if err == nil && result != nil && result.IsSensitive {
			w.failed = true
			responsespkg.WriteSensitiveStreamEvent(w.ginWriter)
			return nil
		}
	}
	return nil
}

func (w *responsesNativeStreamWriter) closeStreamModeration(ctx context.Context) (*rpc.CheckResult, error) {
	if w.moderation == nil || w.checkClosed {
		return nil, nil
	}
	w.checkClosed = true
	return w.moderation.CloseStreamCheck(ctx, w.sessionID)
}

func (w *responsesNativeStreamWriter) cleanupStreamModeration() {
	if w.moderation == nil || !w.wroteContent || w.checkClosed {
		return
	}
	ctx, cancel := responsespkg.ModerationContext()
	defer cancel()
	_, _ = w.closeStreamModeration(ctx)
}

func (w *responsesNativeStreamWriter) Write(data []byte) (int, error) {
	if w.failed {
		return len(data), nil
	}
	if w.passthrough {
		n, err := w.ginWriter.Write(data)
		w.ginWriter.Flush()
		return n, err
	}
	var err error
	w.decoder.Visit(data, func(event streamdecoder.Event) bool {
		err = w.writeEvent(event)
		return err == nil && !w.failed
	})
	if err != nil {
		return 0, err
	}
	return len(data), nil
}

func (w *responsesNativeStreamWriter) writeEvent(event streamdecoder.Event) error {
	out := event.Raw
	switch {
	case event.Type == "error":
		w.failed = true
	case bytes.Equal(event.Data, []byte("[DONE]")):
		if w.checkStreamCompletion() {
			return nil
		}
	case len(event.Data) != 0:
		w.wroteContent = true
		var err error
		out, err = w.processStreamPayload(event)
		if err != nil || w.failed {
			return err
		}
	}
	if _, err := w.ginWriter.Write(out); err != nil {
		return err
	}
	if !w.failed && len(out) > 0 && w.firstWriteAt.IsZero() {
		w.firstWriteAt = time.Now()
	}
	w.ginWriter.Flush()
	return nil
}

func (w *responsesNativeStreamWriter) checkStreamCompletion() bool {
	if w.moderation == nil || !w.wroteContent {
		return false
	}
	ctx, cancel := responsespkg.ModerationContext()
	defer cancel()
	result, err := w.closeStreamModeration(ctx)
	if err == nil && result != nil && result.IsSensitive {
		w.blockStream()
		return true
	}
	return false
}

func (w *responsesNativeStreamWriter) processStreamPayload(event streamdecoder.Event) ([]byte, error) {
	if delta, ok := types.PlainResponsesTextDelta(event.Data); ok {
		if text := strings.TrimSpace(delta); text != "" && w.checkNativeStreamSensitive(text) {
			w.blockStream()
		} else {
			w.transformer.captureTextDelta(delta)
		}
		return event.Raw, nil
	}
	if w.moderation != nil {
		if content, ok := responsesStreamEventText(event.Data); ok && w.checkNativeStreamSensitive(content) {
			w.blockStream()
			return nil, nil
		}
	}
	rewritten, changed, err := w.transformer.transformJSON(event.Data)
	if err != nil {
		return nil, err
	}
	if changed {
		return replaceResponsesSSEData(event.Raw, rewritten), nil
	}
	return event.Raw, nil
}

// replaceResponsesSSEData preserves event metadata and replaces every data
// line with one line containing the rewritten JSON. A multiline JSON object
// is not present verbatim in the original SSE frame.
func replaceResponsesSSEData(frame, payload []byte) []byte {
	out := make([]byte, 0, len(frame)+len(payload))
	wroteData := false
	for len(frame) != 0 {
		line, remaining, _ := bytes.Cut(frame, []byte("\n"))
		frame = remaining
		if bytes.HasPrefix(line, []byte("data:")) {
			if wroteData {
				continue
			}
			wroteData = true
			out = append(out, "data: "...)
			out = append(out, payload...)
		} else {
			out = append(out, line...)
		}
		out = append(out, '\n')
	}
	return out
}

func (w *responsesNativeStreamWriter) blockStream() {
	w.failed = true
	responsespkg.WriteSensitiveStreamEvent(w.ginWriter)
}

type responsesNativeNonStreamWriter struct {
	ginWriter    gin.ResponseWriter
	transformer  *responsesNativePayloadTransformer
	buffer       bytes.Buffer
	moderation   component.Moderation
	sessionID    string
	statusCode   int
	firstWriteAt time.Time
}

func newResponsesNativeNonStreamWriter(w gin.ResponseWriter, transformer *responsesNativePayloadTransformer, moderation component.Moderation, sessionID string) *responsesNativeNonStreamWriter {
	return &responsesNativeNonStreamWriter{ginWriter: w, transformer: transformer, moderation: moderation, sessionID: sessionID}
}

func (w *responsesNativeNonStreamWriter) Header() http.Header {
	return w.ginWriter.Header()
}

func (w *responsesNativeNonStreamWriter) WriteHeader(code int) {
	w.statusCode = code
	w.ginWriter.Header().Del("Content-Length")
}

func (w *responsesNativeNonStreamWriter) Flush() {
}

func (w *responsesNativeNonStreamWriter) ClearBuffer() {
	w.buffer.Reset()
}

func (w *responsesNativeNonStreamWriter) StatusCode() int {
	if w.statusCode != 0 {
		return w.statusCode
	}
	return http.StatusOK
}

func (w *responsesNativeNonStreamWriter) FirstWriteAt() time.Time {
	return w.firstWriteAt
}

func (w *responsesNativeNonStreamWriter) Write(data []byte) (int, error) {
	return w.buffer.Write(data)
}

func (w *responsesNativeNonStreamWriter) Finalize() error {
	data := w.buffer.Bytes()
	if w.statusCode >= http.StatusBadRequest {
		w.ginWriter.WriteHeader(w.StatusCode())
		_, err := w.ginWriter.Write(data)
		return err
	}
	if len(data) == 0 {
		return nil
	}
	if w.checkNativeNonStreamSensitive(data) {
		return nil
	}
	if rewritten, ok, err := w.transformer.transformJSON(data); err != nil {
		return err
	} else if ok {
		data = rewritten
	}
	w.ginWriter.WriteHeader(w.StatusCode())
	_, err := w.ginWriter.Write(data)
	if len(data) > 0 && w.firstWriteAt.IsZero() {
		w.firstWriteAt = time.Now()
	}
	return err
}

// checkNativeStreamSensitive runs the per-check sensitive check on extracted
// upstream event text. Nil-safe — returns false when no moderation component
// is wired.
func (w *responsesNativeStreamWriter) checkNativeStreamSensitive(content string) bool {
	if w.moderation == nil || strings.TrimSpace(content) == "" {
		return false
	}
	ctx, cancel := responsespkg.ModerationContext()
	result, err := w.moderation.CheckText(ctx, types.TextModerationRequest{
		Content: content,
		Key:     w.sessionID,
		Phase:   types.TextModerationPhaseResponse,
		Mode:    types.TextModerationModeStream,
	})
	cancel()
	if err != nil || result == nil {
		return false
	}
	return result.IsSensitive
}

// checkNativeNonStreamSensitive inspects the assembled upstream Responses
// response and, when sensitive content is detected, writes the canned
// blocked JSON in place of the normal payload.
func (w *responsesNativeNonStreamWriter) checkNativeNonStreamSensitive(data []byte) bool {
	if w.moderation == nil {
		return false
	}
	var resp types.ResponsesResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		return false
	}
	content := responsesResponseModerationText(resp)
	if strings.TrimSpace(content) == "" {
		return false
	}
	ctx, cancel := responsespkg.ModerationContext()
	result, err := w.moderation.CheckText(ctx, types.TextModerationRequest{
		Content: content,
		Key:     w.sessionID,
		Phase:   types.TextModerationPhaseResponse,
		Mode:    types.TextModerationModeNonStream,
	})
	cancel()
	if err != nil || result == nil {
		return false
	}
	if !result.IsSensitive {
		return false
	}
	canned := types.ResponsesResponse{
		Object: "response",
		Status: "completed",
		Output: []types.ResponsesOutputItem{{
			Type:   "message",
			Status: "completed",
			Role:   "assistant",
			Content: []types.ResponsesContentPart{{
				Type: "output_text",
				Text: responsespkg.BlockedMessage,
			}},
		}},
	}
	body, err := json.Marshal(canned)
	if err != nil {
		return false
	}
	w.ginWriter.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.ginWriter.WriteHeader(http.StatusOK)
	_, _ = w.ginWriter.Write(body)
	return true
}

// responsesStreamEventText extracts text from a Responses SSE event payload
// for sensitive-content moderation. Returns ok=true when the payload contains
// a delta, an assembled response (output_text plus non-message items), an
// output item, or a content part.
func responsesStreamEventText(data []byte) (string, bool) {
	var ev types.ResponsesStreamEvent
	if err := json.Unmarshal(data, &ev); err != nil {
		return "", false
	}
	if text := strings.TrimSpace(ev.Delta); text != "" {
		return text, true
	}
	if ev.Response != nil {
		if text := strings.TrimSpace(responsesResponseModerationText(*ev.Response)); text != "" {
			return text, true
		}
	}
	if ev.Item != nil {
		if text := strings.TrimSpace(responsesOutputModerationText([]types.ResponsesOutputItem{*ev.Item})); text != "" {
			return text, true
		}
	}
	if len(ev.Part) > 0 {
		var part types.ResponsesContentPart
		if err := json.Unmarshal(ev.Part, &part); err == nil {
			if text := responsesContentPartModerationText(part); strings.TrimSpace(text) != "" {
				return text, true
			}
		}
	}
	return "", false
}

// responsesResponseModerationText is the audited text of one assembled
// Responses payload. output_text covers assistant message items. Reasoning
// content, tool names and arguments, and reasoning summaries are not part of
// output_text, so every other output item is checked with it. When output_text
// is blank, the output items are the whole payload.
func responsesResponseModerationText(resp types.ResponsesResponse) string {
	var b strings.Builder
	if strings.TrimSpace(resp.OutputText) == "" {
		writeModerationText(&b, responsesOutputModerationText(resp.Output))
		return b.String()
	}
	writeModerationText(&b, resp.OutputText)
	extra := make([]types.ResponsesOutputItem, 0, len(resp.Output))
	for _, item := range resp.Output {
		if item.Type == "message" {
			continue
		}
		extra = append(extra, item)
	}
	writeModerationText(&b, responsesOutputModerationText(extra))
	return b.String()
}

func responsesOutputModerationText(items []types.ResponsesOutputItem) string {
	var b strings.Builder
	for _, item := range items {
		writeModerationText(&b, item.Name)
		writeModerationText(&b, item.Arguments)
		for _, part := range item.Content {
			writeModerationText(&b, responsesContentPartModerationText(part))
		}
		writeOutputItemSummary(&b, item)
	}
	return b.String()
}

func writeOutputItemSummary(b *strings.Builder, item types.ResponsesOutputItem) {
	for _, part := range item.Summary {
		writeModerationText(b, part.Text)
	}
}

func responsesContentPartModerationText(part types.ResponsesContentPart) string {
	switch part.Type {
	case "output_text", "text":
		return part.Text
	case "refusal":
		return part.Refusal
	default:
		if strings.TrimSpace(part.Text) != "" {
			return part.Text
		}
		return part.Refusal
	}
}
