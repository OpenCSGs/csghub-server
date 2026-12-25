// Package dashscope adapts the OpenAI Create Speech API (/v1/audio/speech)
// to Alibaba Cloud Bailian's native Qwen3-TTS Flash multimodal-generation
// protocol.
package dashscope

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	llmtrace "opencsg.com/csghub-server/aigateway/component/trace"
	"opencsg.com/csghub-server/aigateway/httparchive"
	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
)

const (
	dashScopeSSEHeader        = "X-DashScope-SSE"
	dashScopeSSEEnable        = "enable"
	dashScopeMaxErrorBody     = 64 << 10
	dashScopeMaxAudioBytes    = 64 << 20
	dashScopeNonStreamBudget  = 5 * time.Minute
	dashScopeMaxSSELineBytes  = 2 << 20
	statusClientClosedRequest = 499

	streamFormatAudio = "audio"
	streamFormatSSE   = "sse"
)

// httpClient is wired through httparchive like the reverse proxy path so
// DashScope-native speech exchanges are archived too. Audio downloads from the
// signed URL are excluded with httparchive.WithoutCapture.
var httpClient = &http.Client{Transport: httparchive.WrapTransport(nil)}

// Target carries the resolved upstream fields used to identify the native
// DashScope TTS protocol.
type Target struct {
	// Provider is the model provider, falling back to the upstream provider.
	Provider string
	// Endpoint is the model's configured endpoint URL.
	Endpoint string
	// URL is the resolved dial target for the current attempt.
	URL string
}

// Matches reports whether a resolved upstream is served by Alibaba Cloud
// Bailian (DashScope) with the native TTS protocol. Provider aliases
// (ali/ali-cs/modelscope/aliyun/aliyuncs/bailian/alibaba/dashscope) and
// Bailian hosts/native TTS paths are both recognised, mirroring the provider
// list operations use in the admin console.
func Matches(t Target) bool {
	if types.IsBailianProvider(t.Provider) {
		return true
	}
	if types.IsDashScopeTTSURL(t.URL) {
		return true
	}
	return types.IsDashScopeTTSURL(t.Endpoint)
}

// dashScopeTTSResponse models the parts of the DashScope multimodal-generation
// response and SSE chunk the adapter consumes.
type dashScopeTTSResponse struct {
	StatusCode *int   `json:"status_code"`
	Code       string `json:"code"`
	Message    string `json:"message"`
	RequestID  string `json:"request_id"`
	Output     *struct {
		FinishReason *string `json:"finish_reason"`
		Audio        *struct {
			Data string `json:"data"`
			URL  string `json:"url"`
			ID   string `json:"id"`
		} `json:"audio"`
	} `json:"output"`
	Usage *dashScopeTTSUsage `json:"usage"`
}

type dashScopeTTSUsage struct {
	Characters   int64 `json:"characters"`
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	TotalTokens  int64 `json:"total_tokens"`
}

type dashScopeTTSRequest struct {
	Model string                   `json:"model"`
	Input dashScopeTTSRequestInput `json:"input"`
}

type dashScopeTTSRequestInput struct {
	Text         string `json:"text"`
	Voice        string `json:"voice"`
	LanguageType string `json:"language_type,omitempty"`
}

// buildDashScopeTTSRequest validates the OpenAI speech request against the
// DashScope Qwen3-TTS Flash native contract and builds the upstream payload.
func buildDashScopeTTSRequest(req *types.SpeechRequest, upstreamModel string) (*dashScopeTTSRequest, error) {
	if req == nil {
		return nil, errors.New("speech request is empty")
	}
	text := strings.TrimSpace(req.Input)
	if text == "" {
		return nil, errors.New("input cannot be empty")
	}
	voice, err := dashScopeVoiceName(req.Voice)
	if err != nil {
		return nil, err
	}
	if req.ResponseFormat != nil && *req.ResponseFormat != "wav" {
		return nil, fmt.Errorf("unsupported response_format %q for this model: only wav is supported", *req.ResponseFormat)
	}
	if req.Speed != nil && *req.Speed != 1.0 {
		return nil, fmt.Errorf("unsupported speed %v for this model: speed is not supported", *req.Speed)
	}

	out := &dashScopeTTSRequest{
		Model: upstreamModel,
		Input: dashScopeTTSRequestInput{Text: req.Input, Voice: voice},
	}
	if len(req.RawJSON) > 0 {
		var extra map[string]json.RawMessage
		if err := json.Unmarshal(req.RawJSON, &extra); err != nil {
			return nil, errors.New("invalid request extension fields")
		}
		for field, raw := range extra {
			switch field {
			case "language_type":
				var value string
				if err := json.Unmarshal(raw, &value); err != nil {
					return nil, errors.New("language_type must be a string")
				}
				out.Input.LanguageType = strings.TrimSpace(value)
			case "instructions":
				var value string
				if err := json.Unmarshal(raw, &value); err == nil && strings.TrimSpace(value) == "" {
					continue
				}
				return nil, errors.New(`unsupported parameter "instructions" for this model`)
			default:
				return nil, fmt.Errorf("unsupported parameter %q for this model", field)
			}
		}
	}
	return out, nil
}

// dashScopeVoiceName accepts a preset voice name string or a custom voice
// reference object {"id":"..."}; the model requires a voice.
func dashScopeVoiceName(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", errors.New("voice is required for this model")
	}
	var name string
	if err := json.Unmarshal(trimmed, &name); err == nil {
		if strings.TrimSpace(name) == "" {
			return "", errors.New("voice must not be empty")
		}
		return strings.TrimSpace(name), nil
	}
	var ref struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(trimmed, &ref); err != nil || strings.TrimSpace(ref.ID) == "" {
		return "", errors.New(`voice must be a preset voice name or a custom voice object {"id":"..."}`)
	}
	return strings.TrimSpace(ref.ID), nil
}

func speechStreamMode(req *types.SpeechRequest) (streaming bool, format string) {
	if req == nil {
		return false, ""
	}
	if req.StreamFormat != nil && *req.StreamFormat != "" {
		return true, *req.StreamFormat
	}
	if req.Stream {
		return true, streamFormatSSE
	}
	return false, ""
}

// Execute serves POST /v1/audio/speech for DashScope Qwen3-TTS Flash upstreams
// by translating the OpenAI request and streaming the native response back in
// the requested shape. It returns the HTTP status written to c and the usage
// counter for the caller's billing/metering step. A nil counter means the
// request failed before reaching the upstream and the trace was already
// finalized; the caller must not record usage.
func Execute(
	c *gin.Context,
	ctx context.Context,
	mt *types.ModelTarget,
	req *types.SpeechRequest,
	generationRecorder llmtrace.GenerationRecorder,
) (int, *token.AudioUsageCounter) {
	payload, err := buildDashScopeTTSRequest(req, mt.ModelName)
	if err != nil {
		finishTraceWithError(generationRecorder, err, types.TraceErrGateway)
		writeSpeechError(c, http.StatusBadRequest, types.ErrCodeInvalidRequest, err.Error(), types.ErrTypeInvalidRequest)
		return http.StatusBadRequest, nil
	}

	endpoint := types.DashScopeTTSEndpoint(mt.Target)
	if endpoint == "" && mt.Model != nil {
		endpoint = types.DashScopeTTSEndpoint(mt.Model.Endpoint)
	}
	if endpoint == "" {
		err := errors.New("dashscope speech upstream endpoint is empty")
		finishTraceWithError(generationRecorder, err, types.TraceErrUpstreamUnavailable)
		writeSpeechError(c, http.StatusInternalServerError, types.ErrCodeInternal, types.MsgInternalError, types.ErrTypeServer)
		return http.StatusInternalServerError, nil
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		finishTraceWithError(generationRecorder, err, types.TraceErrGateway)
		writeSpeechError(c, http.StatusInternalServerError, types.ErrCodeInternal, err.Error(), types.ErrTypeServer)
		return http.StatusInternalServerError, nil
	}

	inputText := req.Input
	counter := token.NewAudioUsageCounter(nil)
	counter.Text(inputText)

	streaming, streamFormat := speechStreamMode(req)
	var statusCode int
	if streaming {
		statusCode = dashScopeStream(c, ctx, mt, endpoint, bodyBytes, streamFormat, inputText, counter)
	} else {
		statusCode = dashScopeNonStream(c, ctx, mt, endpoint, bodyBytes, inputText, counter)
	}
	return statusCode, counter
}

// finishTraceWithError mirrors the handler package helper: a no-op when the
// recorder is nil or the error is nil.
func finishTraceWithError(recorder llmtrace.GenerationRecorder, err error, code string) {
	if recorder == nil || err == nil {
		return
	}
	recorder.SetError(err, code)
	recorder.End()
}

func writeSpeechError(c *gin.Context, status int, code, message, errType string) {
	c.JSON(status, gin.H{"error": types.Error{Code: code, Message: message, Type: errType}})
}

// applyModelAuth applies the resolved model's configured upstream auth headers.
func applyModelAuth(req *http.Request, model *types.Model) error {
	if model == nil {
		return types.ApplyRequestAuthHeadersToRequest(req, "")
	}
	return types.ApplyRequestAuthHeadersToRequest(req, model.AuthHead)
}

func newDashScopeRequest(ctx context.Context, mt *types.ModelTarget, method, endpoint string, body []byte) (*http.Request, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return nil, err
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	if err := applyModelAuth(req, mt.Model); err != nil {
		return nil, err
	}
	if mt.Host != "" {
		req.Host = mt.Host
	}
	if mt.Model != nil {
		req = httparchive.WithModelAttempt(req, mt.Model.ID)
	}
	return req, nil
}

type dashScopeAudioResult struct {
	audio    []byte
	duration float64
	usage    *dashScopeTTSUsage
}

func dashScopeNonStream(
	c *gin.Context,
	ctx context.Context,
	mt *types.ModelTarget,
	endpoint string,
	body []byte,
	inputText string,
	counter *token.AudioUsageCounter,
) int {
	reqCtx, cancel := context.WithTimeout(ctx, dashScopeNonStreamBudget)
	defer cancel()
	upReq, err := newDashScopeRequest(reqCtx, mt, http.MethodPost, endpoint, body)
	if err != nil {
		slog.ErrorContext(ctx, "failed to build dashscope speech request", slog.Any("error", err))
		writeSpeechError(c, http.StatusInternalServerError, types.ErrCodeInternal, types.MsgInternalError, types.ErrTypeServer)
		return http.StatusInternalServerError
	}
	resp, err := httpClient.Do(upReq)
	if err != nil {
		if ctx.Err() != nil {
			return statusClientClosedRequest
		}
		slog.ErrorContext(ctx, "dashscope speech request failed", slog.Any("error", err))
		writeSpeechError(c, http.StatusBadGateway, types.ErrCodeUpstreamResponse, "failed to reach speech upstream", types.ErrTypeAPI)
		return http.StatusBadGateway
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		status, apiErr := dashScopeUpstreamError(resp)
		writeSpeechError(c, status, apiErr.Code, apiErr.Message, apiErr.Type)
		return status
	}

	res, errStatus, apiErr := readDashScopeJSONAudio(reqCtx, resp)
	if apiErr != nil {
		writeSpeechError(c, errStatus, apiErr.Code, apiErr.Message, apiErr.Type)
		return errStatus
	}

	return deliverAudio(c, ctx, res, false, inputText, counter)
}

func writeFailureStatus(ctx context.Context) int {
	if ctx.Err() != nil {
		return statusClientClosedRequest
	}
	return http.StatusBadGateway
}

func deliverAudio(c *gin.Context, ctx context.Context, res *dashScopeAudioResult, sse bool, inputText string, counter *token.AudioUsageCounter) int {
	if sse {
		c.Header("Content-Type", "text/event-stream")
		c.Header("Cache-Control", "no-cache")
		c.Status(http.StatusOK)
		if writeSpeechSSEDelta(c, base64.StdEncoding.EncodeToString(res.audio)) != nil || writeSpeechSSEDone(c, res.duration, dashScopeUsageCharacters(res.usage)) != nil {
			return writeFailureStatus(ctx)
		}
		flushResponse(c)
	} else {
		c.Header("Content-Type", "audio/wav")
		c.Header("Content-Length", fmt.Sprintf("%d", len(res.audio)))
		c.Status(http.StatusOK)
		if _, err := c.Writer.Write(res.audio); err != nil {
			return writeFailureStatus(ctx)
		}
	}
	applyDashScopeUsage(counter, res.usage, inputText, res.duration)
	return http.StatusOK
}

// readDashScopeJSONAudio decodes a non-streaming DashScope JSON response,
// resolves audio bytes from inline base64 or the signed URL (bounded and
// time-budgeted), normalizes the WAV header, and computes audio duration.
func readDashScopeJSONAudio(ctx context.Context, resp *http.Response) (*dashScopeAudioResult, int, *types.Error) {
	var parsed dashScopeTTSResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&parsed); err != nil {
		return nil, http.StatusBadGateway, &types.Error{
			Code: types.ErrCodeUpstreamResponse, Message: "invalid speech upstream response", Type: types.ErrTypeAPI,
		}
	}
	if parsed.Code != "" || (parsed.StatusCode != nil && (*parsed.StatusCode < 200 || *parsed.StatusCode >= 300)) {
		status, apiErr := dashScopePayloadError(parsed, resp.StatusCode)
		return nil, status, &apiErr
	}
	if parsed.Output == nil || parsed.Output.Audio == nil {
		return nil, http.StatusBadGateway, &types.Error{
			Code: types.ErrCodeUpstreamResponse, Message: "speech upstream returned no audio", Type: types.ErrTypeAPI,
		}
	}

	var audioBytes []byte
	if parsed.Output.Audio.Data != "" {
		decoded, err := base64.StdEncoding.DecodeString(parsed.Output.Audio.Data)
		if err != nil {
			return nil, http.StatusBadGateway, &types.Error{
				Code: types.ErrCodeUpstreamResponse, Message: "invalid speech upstream audio", Type: types.ErrTypeAPI,
			}
		}
		audioBytes = decoded
	} else if parsed.Output.Audio.URL != "" {
		fetched, err := fetchDashScopeAudio(ctx, parsed.Output.Audio.URL, dashScopeMaxAudioBytes)
		if err != nil {
			slog.ErrorContext(ctx, "failed to fetch dashscope speech audio", slog.Any("error", err))
			return nil, http.StatusBadGateway, &types.Error{
				Code: types.ErrCodeUpstreamResponse, Message: "failed to fetch generated audio", Type: types.ErrTypeAPI,
			}
		}
		audioBytes = fetched
	}
	if len(audioBytes) == 0 {
		return nil, http.StatusBadGateway, &types.Error{
			Code: types.ErrCodeUpstreamResponse, Message: "speech upstream returned empty audio", Type: types.ErrTypeAPI,
		}
	}

	return newAudioResult(audioBytes, parsed.Usage), 0, nil
}

func newAudioResult(audioBytes []byte, usage *dashScopeTTSUsage) *dashScopeAudioResult {
	var duration float64
	if sampleRate, channels, bits, ok := wavFormat(audioBytes); ok {
		duration = pcmDuration(float64(len(audioBytes)-44), sampleRate, channels, bits)
	}
	normalizeWAVHeader(audioBytes)
	return &dashScopeAudioResult{
		audio:    audioBytes,
		duration: duration,
		usage:    usage,
	}
}

func fetchDashScopeAudio(ctx context.Context, rawURL string, maxBytes int64) ([]byte, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, errors.New("invalid audio url")
	}
	fetchCtx, cancel := context.WithTimeout(ctx, dashScopeNonStreamBudget)
	defer cancel()
	req, err := http.NewRequestWithContext(httparchive.WithoutCapture(fetchCtx), http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, errors.New("audio download request failed")
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, errors.New("audio download request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("audio download returned status %d", resp.StatusCode)
	}
	audioBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(audioBytes)) > maxBytes {
		return nil, fmt.Errorf("generated audio exceeds limit of %d bytes", maxBytes)
	}
	return audioBytes, nil
}

// dashScopeStream relays a streaming DashScope response. It returns the HTTP
// status written to the client (or a non-2xx error status when a mid-stream
// failure occurred, so the caller does not bill failed streams).
func dashScopeStream(
	c *gin.Context,
	ctx context.Context,
	mt *types.ModelTarget,
	endpoint string,
	body []byte,
	streamFormat string,
	inputText string,
	counter *token.AudioUsageCounter,
) int {
	upReq, err := newDashScopeRequest(ctx, mt, http.MethodPost, endpoint, body)
	if err != nil {
		slog.ErrorContext(ctx, "failed to build dashscope streaming speech request", slog.Any("error", err))
		writeSpeechError(c, http.StatusInternalServerError, types.ErrCodeInternal, types.MsgInternalError, types.ErrTypeServer)
		return http.StatusInternalServerError
	}
	upReq.Header.Set(dashScopeSSEHeader, dashScopeSSEEnable)

	resp, err := httpClient.Do(upReq)
	if err != nil {
		if ctx.Err() != nil {
			return statusClientClosedRequest
		}
		slog.ErrorContext(ctx, "dashscope streaming speech request failed", slog.Any("error", err))
		writeSpeechError(c, http.StatusBadGateway, types.ErrCodeUpstreamResponse, "failed to reach speech upstream", types.ErrTypeAPI)
		return http.StatusBadGateway
	}
	defer resp.Body.Close()

	ct := resp.Header.Get("Content-Type")
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		status, apiErr := dashScopeUpstreamError(resp)
		writeSpeechError(c, status, apiErr.Code, apiErr.Message, apiErr.Type)
		return status
	}
	if !strings.Contains(strings.ToLower(ct), "text/event-stream") {
		// The upstream ignored the SSE header and answered with one JSON body.
		return dashScopeStreamFallbackJSON(c, ctx, resp, streamFormat, inputText, counter)
	}

	relay := &dashScopeStreamRelay{
		c:         c,
		ctx:       ctx,
		raw:       streamFormat == streamFormatAudio,
		inputText: inputText,
		counter:   counter,
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64<<10), dashScopeMaxSSELineBytes)
	var dataBuf []string
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if line == "" {
			if len(dataBuf) > 0 {
				payload := strings.Join(dataBuf, "\n")
				dataBuf = dataBuf[:0]
				if !relay.handleEvent(payload) {
					return relay.resultStatus()
				}
			}
			continue
		}
		if strings.HasPrefix(line, "data:") {
			dataBuf = append(dataBuf, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	if err := scanner.Err(); err != nil {
		return relay.finishAfterScan(err)
	}
	if len(dataBuf) > 0 {
		if !relay.handleEvent(strings.Join(dataBuf, "\n")) {
			return relay.resultStatus()
		}
	}
	return relay.finishAfterScan(nil)
}

type dashScopeStreamRelay struct {
	c               *gin.Context
	ctx             context.Context
	raw             bool
	inputText       string
	counter         *token.AudioUsageCounter
	headersWritten  bool
	seenData        bool
	usageCharacters int64
	finishReason    string
	audioURL        string
	pcmBytes        int64
	sampleRate      int
	channels        int
	bits            int
	wavHeaderSeen   bool
	errStatus       int
}

func (r *dashScopeStreamRelay) writeHeaders(contentType string) {
	if r.headersWritten {
		return
	}
	r.headersWritten = true
	r.c.Header("Content-Type", contentType)
	r.c.Header("Cache-Control", "no-cache")
	r.c.Status(http.StatusOK)
}

func (r *dashScopeStreamRelay) fail(status int, apiErr types.Error) {
	r.errStatus = status
	if !r.headersWritten {
		writeSpeechError(r.c, status, apiErr.Code, apiErr.Message, apiErr.Type)
		return
	}
	if !r.raw {
		writeSpeechSSEError(r.c, apiErr.Message)
		flushResponse(r.c)
	}
}

func (r *dashScopeStreamRelay) resultStatus() int {
	if r.errStatus != 0 {
		return r.errStatus
	}
	return http.StatusOK
}

// handleEvent processes one SSE event payload and returns false when the
// stream has terminated or failed.
func (r *dashScopeStreamRelay) handleEvent(payload string) bool {
	var ev dashScopeTTSResponse
	if err := json.Unmarshal([]byte(payload), &ev); err != nil {
		r.fail(http.StatusBadGateway, types.Error{Code: types.ErrCodeUpstreamResponse, Message: "invalid speech upstream event", Type: types.ErrTypeAPI})
		return false
	}
	if ev.Code != "" || (ev.StatusCode != nil && (*ev.StatusCode < 200 || *ev.StatusCode >= 300)) {
		status, apiErr := dashScopePayloadError(ev, http.StatusOK)
		r.fail(status, apiErr)
		return false
	}
	if ev.Usage != nil && ev.Usage.Characters > r.usageCharacters {
		r.usageCharacters = ev.Usage.Characters
	}
	if ev.Output != nil {
		if ev.Output.FinishReason != nil && *ev.Output.FinishReason != "" && *ev.Output.FinishReason != "null" {
			r.finishReason = *ev.Output.FinishReason
		}
		if ev.Output.Audio != nil {
			if ev.Output.Audio.URL != "" {
				r.audioURL = ev.Output.Audio.URL
			}
			if ev.Output.Audio.Data != "" {
				if !r.handleAudioChunk(ev.Output.Audio.Data) {
					return false
				}
			}
		}
	}
	if r.finishReason == "stop" {
		r.finishTerminal()
		return false
	}
	return true
}

func (r *dashScopeStreamRelay) handleAudioChunk(audioB64 string) bool {
	decoded, err := base64.StdEncoding.DecodeString(audioB64)
	if err != nil {
		r.fail(http.StatusBadGateway, types.Error{
			Code: types.ErrCodeUpstreamResponse, Message: "invalid speech upstream audio", Type: types.ErrTypeAPI,
		})
		return false
	}
	r.seenData = true
	if !r.wavHeaderSeen {
		if sr, ch, b, ok := wavFormat(decoded); ok {
			r.sampleRate, r.channels, r.bits = sr, ch, b
			r.wavHeaderSeen = true
			r.pcmBytes += int64(len(decoded)) - 44
		} else {
			r.pcmBytes += int64(len(decoded))
			// Header may be split across chunks; assume the model's default
			// 24 kHz mono s16 until known.
			r.sampleRate, r.channels, r.bits = 24000, 1, 16
		}
	} else {
		r.pcmBytes += int64(len(decoded))
	}
	if r.raw {
		r.writeHeaders("audio/wav")
		if _, err := r.c.Writer.Write(decoded); err != nil {
			r.errStatus = writeFailureStatus(r.ctx)
			return false
		}
	} else {
		r.writeHeaders("text/event-stream")
		if writeSpeechSSEDelta(r.c, audioB64) != nil {
			r.errStatus = writeFailureStatus(r.ctx)
			return false
		}
	}
	flushResponse(r.c)
	return true
}

func (r *dashScopeStreamRelay) finishTerminal() {
	usage := &dashScopeTTSUsage{Characters: r.usageCharacters}
	if !r.seenData {
		audioBytes, err := fetchDashScopeAudio(r.ctx, r.audioURL, dashScopeMaxAudioBytes)
		if err != nil || len(audioBytes) == 0 {
			r.fail(http.StatusBadGateway, types.Error{Code: types.ErrCodeUpstreamResponse, Message: "failed to fetch generated audio", Type: types.ErrTypeAPI})
			return
		}
		res := newAudioResult(audioBytes, usage)
		if status := deliverAudio(r.c, r.ctx, res, !r.raw, r.inputText, r.counter); status != http.StatusOK {
			r.errStatus = status
		}
		return
	}
	duration := pcmDuration(float64(r.pcmBytes), r.sampleRate, r.channels, r.bits)
	if !r.raw {
		if writeSpeechSSEDone(r.c, duration, r.usageCharacters) != nil {
			r.errStatus = writeFailureStatus(r.ctx)
			return
		}
		flushResponse(r.c)
	}
	applyDashScopeUsage(r.counter, usage, r.inputText, duration)
}

func (r *dashScopeStreamRelay) finishAfterScan(scanErr error) int {
	if r.ctx.Err() != nil {
		return statusClientClosedRequest
	}
	if scanErr != nil {
		slog.WarnContext(r.ctx, "dashscope streaming speech interrupted", slog.Any("error", scanErr))
	}
	// Only a stop event confirms that all audio was delivered, even on clean EOF.
	r.fail(http.StatusBadGateway, types.Error{Code: types.ErrCodeUpstreamResponse, Message: "speech upstream stream interrupted", Type: types.ErrTypeAPI})
	return http.StatusBadGateway
}

// dashScopeStreamFallbackJSON handles a streaming request that the upstream
// answered with a single JSON payload.
func dashScopeStreamFallbackJSON(
	c *gin.Context,
	ctx context.Context,
	resp *http.Response,
	streamFormat string,
	inputText string,
	counter *token.AudioUsageCounter,
) int {
	res, errStatus, apiErr := readDashScopeJSONAudio(ctx, resp)
	if apiErr != nil {
		writeSpeechError(c, errStatus, apiErr.Code, apiErr.Message, apiErr.Type)
		return errStatus
	}
	return deliverAudio(c, ctx, res, streamFormat != streamFormatAudio, inputText, counter)
}

func dashScopeUsageCharacters(usage *dashScopeTTSUsage) int64 {
	if usage == nil {
		return 0
	}
	if usage.Characters > 0 {
		return usage.Characters
	}
	if usage.TotalTokens > 0 {
		return usage.TotalTokens
	}
	return usage.InputTokens + usage.OutputTokens
}

func applyDashScopeUsage(counter *token.AudioUsageCounter, usage *dashScopeTTSUsage, inputText string, duration float64) {
	if counter == nil {
		return
	}
	if duration > 0 {
		counter.Duration(duration)
	}
	characters := dashScopeUsageCharacters(usage)
	if characters <= 0 {
		return
	}
	counter.SetUsage(token.Usage{
		TotalTokens:      characters,
		CompletionTokens: characters,
		DataType:         string(commontypes.DataTypeAudio),
		Duration:         duration,
		CompletionRC:     1,
		CompletionDesc:   inputText,
	})
}

func writeSpeechSSEDelta(c *gin.Context, audioB64 string) error {
	payload, _ := json.Marshal(map[string]any{
		"type":            "speech.audio.delta",
		"audio":           audioB64,
		"response_format": "wav",
	})
	_, err := fmt.Fprintf(c.Writer, "event: speech.audio.delta\ndata: %s\n\n", payload)
	return err
}

func writeSpeechSSEDone(c *gin.Context, duration float64, characters int64) error {
	body := map[string]any{"type": "speech.audio.done"}
	if duration > 0 {
		body["duration"] = duration
	}
	if characters > 0 {
		body["characters"] = characters
	}
	payload, _ := json.Marshal(body)
	_, err := fmt.Fprintf(c.Writer, "event: speech.audio.done\ndata: %s\n\n", payload)
	return err
}

func writeSpeechSSEError(c *gin.Context, message string) {
	payload, _ := json.Marshal(map[string]any{
		"type":  "speech.audio.error",
		"error": map[string]any{"message": message, "type": "server_error", "code": http.StatusBadGateway},
	})
	_, _ = fmt.Fprintf(c.Writer, "event: speech.audio.error\ndata: %s\n\n", payload)
}

func flushResponse(c *gin.Context) {
	if flusher, ok := c.Writer.(http.Flusher); ok {
		flusher.Flush()
	}
}

func dashScopeUpstreamError(resp *http.Response) (int, types.Error) {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, dashScopeMaxErrorBody))
	var parsed dashScopeTTSResponse
	_ = json.Unmarshal(body, &parsed)
	if parsed.Code != "" || parsed.Message != "" {
		return dashScopePayloadError(parsed, resp.StatusCode)
	}
	message := strings.TrimSpace(string(body))
	if message == "" {
		message = fmt.Sprintf("speech upstream returned status %d", resp.StatusCode)
	}
	status := resp.StatusCode
	if status < 400 || status >= 500 {
		status = http.StatusBadGateway
	}
	return status, types.Error{Code: types.ErrCodeUpstreamResponse, Message: message, Type: types.ErrTypeAPI}
}

func dashScopePayloadError(parsed dashScopeTTSResponse, upstreamStatus int) (int, types.Error) {
	message := strings.TrimSpace(parsed.Message)
	if message == "" {
		message = strings.TrimSpace(parsed.Code)
	}
	if message == "" {
		message = "speech upstream error"
	}
	status := upstreamStatus
	if parsed.StatusCode != nil && *parsed.StatusCode >= 400 {
		status = *parsed.StatusCode
	}
	if status < 400 {
		status = http.StatusBadGateway
	}
	code := types.ErrCodeUpstreamResponse
	errType := types.ErrTypeAPI
	switch status {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		code = types.ErrCodeInvalidRequest
		errType = types.ErrTypeInvalidRequest
	case http.StatusTooManyRequests:
		code = types.ErrCodeInternal
		errType = types.ErrTypeRateLimit
	}
	return status, types.Error{Code: code, Message: message, Type: errType}
}

// normalizeWAVHeader fixes the RIFF/data sizes of the streaming WAV container
// DashScope returns: its header leaves placeholder sizes, which strict WAV
// readers interpret as a multi-gigabyte stream even when the body is complete.
func normalizeWAVHeader(data []byte) {
	if len(data) < 44 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return
	}
	if string(data[36:40]) != "data" {
		return
	}
	binary.LittleEndian.PutUint32(data[4:8], uint32(len(data)-8))
	binary.LittleEndian.PutUint32(data[40:44], uint32(len(data)-44))
}

// wavFormat reads the PCM format fields of a RIFF/WAVE container header.
func wavFormat(data []byte) (sampleRate, channels, bits int, ok bool) {
	if len(data) < 44 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return 0, 0, 0, false
	}
	channels = int(binary.LittleEndian.Uint16(data[22:24]))
	sampleRate = int(binary.LittleEndian.Uint32(data[24:28]))
	bits = int(binary.LittleEndian.Uint16(data[34:36]))
	if sampleRate <= 0 || channels <= 0 || bits <= 0 {
		return 0, 0, 0, false
	}
	return sampleRate, channels, bits, true
}

func pcmDuration(pcmBytes float64, sampleRate, channels, bits int) float64 {
	if pcmBytes <= 0 || sampleRate <= 0 || channels <= 0 || bits <= 0 {
		return 0
	}
	bytesPerSecond := float64(sampleRate * channels * (bits / 8))
	if bytesPerSecond <= 0 {
		return 0
	}
	return pcmBytes / bytesPerSecond
}
