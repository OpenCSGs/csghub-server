package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"opencsg.com/csghub-server/builder/rpc"

	"github.com/gin-gonic/gin"
	"github.com/openai/openai-go/v3"
	"opencsg.com/csghub-server/aigateway/component"
	"opencsg.com/csghub-server/aigateway/component/securityevents"
	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/compress"
)

type nonStreamResponseWriter struct {
	internalWritter     gin.ResponseWriter
	moderationComponent component.Moderation
	tokenCounter        token.ChatTokenCounter
	recorder            component.LLMLogRecorder
	// requestCtx is the request context the writer was built from; the
	// non-stream body check derives its moderation context from it so the
	// per-request moderation session id travels along.
	requestCtx context.Context
	// securityEvent records the response-side verdict; the bool guards
	// against recording twice when the body is written in several chunks.
	securityEvent         securityEventMeta
	responseEventRecorded bool
	buffer                bytes.Buffer
}

func newNonStreamResponseWriter(p ChatWriterParams) *nonStreamResponseWriter {
	requestCtx := p.RequestCtx
	if requestCtx == nil {
		requestCtx = context.Background()
	}
	return &nonStreamResponseWriter{
		internalWritter:     p.InternalWriter,
		moderationComponent: p.ModerationComponent,
		tokenCounter:        p.TokenCounter,
		recorder:            p.Recorder,
		requestCtx:          requestCtx,
		securityEvent:       p.SecurityEvent,
	}
}

func (nsw *nonStreamResponseWriter) Header() http.Header {
	return nsw.internalWritter.Header()
}

func (nsw *nonStreamResponseWriter) WriteHeader(statusCode int) {
	nsw.internalWritter.Header().Del("Content-Length")
	nsw.internalWritter.WriteHeader(statusCode)
}

func (nsw *nonStreamResponseWriter) Write(data []byte) (int, error) {
	return nsw.nonStreamWrite(data)
}

func (nsw *nonStreamResponseWriter) Flush() {
	nsw.internalWritter.Flush()
}

// nonStreamWrite processes non-streaming response data with content moderation and token counting
func (nsw *nonStreamResponseWriter) nonStreamWrite(originData []byte) (int, error) {
	// Step 1: Store original length and accumulate data in buffer
	originLen := len(originData)
	nsw.buffer.Write(originData)
	slog.Debug("write into buffer", slog.Any("buffer length", nsw.buffer.Len()))

	// Step 2: Try to decode data based on content encoding header
	originEncodingHeader := nsw.internalWritter.Header().Get("Content-Encoding")
	data, err := compress.Decode(originEncodingHeader, nsw.buffer.Bytes())
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		slog.Debug("NonStreamResponseWriter buffer decode attempt failed, waiting for more data",
			slog.String("encoding header", originEncodingHeader),
			slog.String("decoded data", string(data)),
			slog.Any("error", err))
		return originLen, nil
	}

	slog.Debug("buffer decoded", slog.String("decode data", string(data)))

	// Step 3: Parse JSON data into completion struct
	var completion types.ChatCompletion
	err = json.Unmarshal(data, &completion)
	if err != nil {
		slog.Debug("NonStreamResponseWriter nonStreamWrite unmarshal attempt failed, waiting for more data",
			slog.String("decoded data", string(data)),
			slog.Any("error", err))
		return originLen, nil
	}

	slog.Debug("JSON unmarshal", slog.Any("data", completion))

	// Step 4: Count tokens if token counter is available
	if nsw.tokenCounter != nil {
		nsw.tokenCounter.Completion(completion)
	}
	if nsw.recorder != nil {
		nsw.recorder.Completion(completion)
	}

	// Step 5: Handle case with empty choices array
	if len(completion.Choices) == 0 {
		return originLen, nsw.writeToInternal(nsw.buffer.Bytes())
	}

	// Step 6: Perform content moderation if service is available
	ctx, cancel := context.WithTimeout(nsw.requestCtx, 5*time.Second)
	defer cancel()

	result, err := nsw.CheckChatNonStreamResponse(ctx, completion)
	if err != nil {
		slog.Error("NonStreamResponseWriter nonStreamWrite failed to call moderation service", slog.Any("err", err))
		// Continue with original content if moderation service fails
	} else if result != nil && result.IsSensitive {
		nsw.recordResponseEvent(securityevents.VerdictBlock, result)
		// Replace sensitive content with block message
		slog.Debug("NonStreamResponseWriter nonStreamWrite checkresult is sensitive",
			slog.Any("content", completion),
			slog.Any("reason", result.Reason))
		blockMessage := "The message includes inappropriate content and has been blocked. We appreciate your understanding and cooperation."
		// The client receives every choice, so a gated response must not
		// carry any rejected choice or executable tool call: all of them
		// are replaced.
		for i := range completion.Choices {
			// Every audited named field must go: Refusal is a named SDK
			// field and would otherwise survive re-encoding with the
			// rejected text still in it.
			message := &completion.Choices[i].Message
			message.Content = blockMessage
			message.Refusal = ""
			message.Annotations = nil
			message.Audio = openai.ChatCompletionAudio{}
			message.ToolCalls = nil
			//nolint:staticcheck // legacy field still emitted by some upstreams and must stay cleared
			message.FunctionCall = openai.ChatCompletionMessageFunctionCall{}
		}

		// Re-encode modified completion
		modifiedData, _ := json.Marshal(completion)
		compressedData, _ := compress.Encode(originEncodingHeader, modifiedData)
		return originLen, nsw.writeToInternal(compressedData)
	}

	if err == nil && result != nil {
		nsw.recordResponseEvent(securityevents.VerdictAllow, nil)
	}

	// Step 7: Write original data to internal writer
	return originLen, nsw.writeToInternal(nsw.buffer.Bytes())
}

func (nsw *nonStreamResponseWriter) CheckChatNonStreamResponse(ctx context.Context, completion types.ChatCompletion) (*rpc.CheckResult, error) {
	if nsw.moderationComponent == nil {
		return nil, nil
	}
	return nsw.moderationComponent.CheckChatNonStreamResponse(ctx, completion)
}

// recordResponseEvent writes at most one response-phase event per request.
func (nsw *nonStreamResponseWriter) recordResponseEvent(verdict string, result *rpc.CheckResult) {
	if nsw.responseEventRecorded {
		return
	}
	nsw.responseEventRecorded = true
	nsw.securityEvent.record(nsw.requestCtx, securityevents.PhaseResponse, verdict, result)
}

// writeToInternal encapsulates writing to the internal writer with error logging and buffer cleanup
func (nsw *nonStreamResponseWriter) writeToInternal(data []byte) error {
	_, err := nsw.internalWritter.Write(data)
	// Clear buffer to free memory after successful write
	nsw.buffer.Reset()
	if err != nil {
		slog.Error("NonStreamResponseWriter failed to write to internal writer", slog.Any("err", err))
	}
	return err
}

func (nsw *nonStreamResponseWriter) ClearBuffer() {
	data := nsw.buffer.Bytes()
	if len(data) > 0 {
		_ = nsw.writeToInternal(data)
	}
}
