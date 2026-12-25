package realtime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"opencsg.com/csghub-server/aigateway/types"
)

const (
	// IntentTranscription selects a transcription-only realtime session, the
	// OpenAI Realtime API's ?intent=transcription mode.  The session streams
	// input audio and receives transcript events instead of assistant audio.
	IntentTranscription = "transcription"

	// TaskTranscription is the high-level task type recorded for realtime
	// transcription sessions.  Like Task, it is deliberately absent from the
	// capacity-admission task list: long-lived WebSocket sessions do not fit
	// the per-request TPM reservation model.
	TaskTranscription = "realtime-asr"

	// Client event types used for metering and dialect detection.
	clientEventSessionUpdate    = "session.update"
	clientEventInputAudioAppend = "input_audio_buffer.append"

	// Server event types normalized for the client.
	serverEventTranscriptionDelta  = "conversation.item.input_audio_transcription.delta"
	serverEventTranscriptionText   = "conversation.item.input_audio_transcription.text"
	serverEventTranscriptionDone   = "conversation.item.input_audio_transcription.completed"
	serverEventTranscriptionFailed = "conversation.item.input_audio_transcription.failed"
	serverEventSessionUpdated      = "session.updated"
	serverEventError               = "error"

	// Upstream segment lifecycle events.  DashScope's realtime ASR emits most
	// of them without an item_id (VAD speech_started/stopped carry one), so
	// the gateway binds or allocates a stable segment identity and injects it.
	upstreamEventInputAudioCommitted     = "input_audio_buffer.committed"
	upstreamEventConversationItemCreated = "conversation.item.created"
	upstreamEventSpeechStarted           = "input_audio_buffer.speech_started"
	upstreamEventSpeechStopped           = "input_audio_buffer.speech_stopped"
)

// transcriptionDialect captures the upstream-specific differences the gateway
// normalizes for transcription sessions.  The client always speaks the OpenAI
// Realtime transcription protocol; the dialect describes what the upstream
// expects and emits.
type transcriptionDialect struct {
	name string
	// normalizePartials rewrites the upstream's cumulative partial event
	// (DashScope's conversation.item.input_audio_transcription.text) into the
	// OpenAI incremental delta event.  Upstreams that already speak OpenAI
	// leave this false and their deltas pass through unchanged.
	normalizePartials bool
	// dropModelQuery removes ?model= from the upstream WebSocket URL.  OpenAI
	// treats ?model= as conversation-session selection and rejects
	// transcription sessions that carry it; the model is injected into
	// session.update instead.
	dropModelQuery bool
	// sendIntent appends ?intent=transcription to the upstream URL.
	sendIntent bool
	// defaultSampleRate is assumed when the client's session.update omits one.
	// It only affects duration metering; audio is forwarded untouched.
	defaultSampleRate int
	// cumulativeUsage marks dialects whose completed-event usage is a running
	// session total rather than a per-segment amount.  DashScope reports
	// cumulative input/output tokens and duration on every completed event, so
	// the gateway keeps the latest values instead of summing them.
	cumulativeUsage bool
}

var (
	openAITranscriptionDialect = transcriptionDialect{
		name:              "openai",
		dropModelQuery:    true,
		sendIntent:        true,
		defaultSampleRate: 24000,
	}
	dashScopeTranscriptionDialect = transcriptionDialect{
		name:              "dashscope",
		normalizePartials: true,
		cumulativeUsage:   true,
		defaultSampleRate: 16000,
	}
	genericTranscriptionDialect = transcriptionDialect{
		name:              "generic",
		sendIntent:        true,
		defaultSampleRate: 24000,
	}
)

// upstreamProviderHost returns the provider and host of the resolved upstream.
// The host comes from the target URL and may carry a port.
func upstreamProviderHost(mt *types.ModelTarget) (string, string) {
	provider, host := "", ""
	if mt != nil {
		if mt.Model != nil {
			provider = mt.Model.Provider
		}
		if provider == "" {
			provider = mt.Upstream.Provider
		}
		host = mt.Host
		if host == "" && mt.Target != "" {
			host = hostFromTarget(mt.Target)
		}
	}
	return provider, host
}

// hostMatchesDomain reports whether host is exactly domain or a subdomain of
// it. A bare substring match would also accept look-alike hosts such as
// aliyuncs.com.example.org and misclassify a per-response upstream.
func hostMatchesDomain(host, domain string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if parsed, _, err := net.SplitHostPort(host); err == nil {
		host = parsed
	}
	host = strings.TrimSuffix(host, ".")
	return host == domain || strings.HasSuffix(host, "."+domain)
}

// upstreamVendor classifies the resolved upstream by provider, falling back to
// the host when the config leaves provider empty.  Provider names win over the
// host so a proxy endpoint still picks the right dialect.  The "ali" provider
// alias is intentionally not part of the generic vendor because it also drives
// the transcription dialect; see dashScopeRealtimeUsage.
func upstreamVendor(mt *types.ModelTarget) string {
	provider, host := upstreamProviderHost(mt)
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "dashscope", "aliyun", "aliyuncs", "bailian", "alibaba":
		return "dashscope"
	case "openai", "azure", "azure-openai":
		return "openai"
	}
	switch {
	case hostMatchesDomain(host, "aliyuncs.com"):
		return "dashscope"
	case hostMatchesDomain(host, "api.openai.com"), hostMatchesDomain(host, "openai.azure.com"):
		return "openai"
	default:
		return ""
	}
}

// dashScopeRealtimeUsage reports whether a default realtime session must treat
// response.done usage as a running session total.  DashScope is identified by
// the shared vendor detection, plus the "ali" provider alias the admin console
// writes for Alibaba Cloud upstreams.  The alias stays scoped to this decision
// so a proxy transcription session keeps the generic dialect.
func dashScopeRealtimeUsage(mt *types.ModelTarget) bool {
	if upstreamVendor(mt) == "dashscope" {
		return true
	}
	provider, _ := upstreamProviderHost(mt)
	return strings.EqualFold(strings.TrimSpace(provider), "ali")
}

// resolveTranscriptionDialect picks the dialect from the resolved upstream.
// Unknown upstreams get the generic dialect, which keeps both ?model= and
// ?intent= on the upstream URL and passes server events through.
func resolveTranscriptionDialect(mt *types.ModelTarget) transcriptionDialect {
	switch upstreamVendor(mt) {
	case "dashscope":
		return dashScopeTranscriptionDialect
	case "openai":
		return openAITranscriptionDialect
	default:
		return genericTranscriptionDialect
	}
}

// hostFromTarget extracts the host from a URL without failing on schemeless
// targets (the reverse proxy accepts them).
func hostFromTarget(target string) string {
	if !strings.Contains(target, "://") {
		target = "//" + target
	}
	rest := target[strings.Index(target, "//")+2:]
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	return rest
}

// audioFormat is the metering format of the audio the upstream is actually
// decoding.  byteWidth 0 means a compressed format (wall-clock duration).
type audioFormat struct {
	sampleRate int
	byteWidth  int
	wallClock  bool
}

// transcriptionRelay meters one transcription session and normalizes the
// upstream event stream for the client.  It is shared by the client→upstream
// and upstream→client pumps; mutable state is guarded by mu.
type transcriptionRelay struct {
	mu       sync.Mutex
	dialect  transcriptionDialect
	upstream string // upstream model name injected into session.update

	// format is the confirmed (or default) metering format.  pendingFormat
	// holds a client-requested format until the upstream confirms it with
	// session.updated; an error response discards it, so a rejected update
	// never changes how later audio is billed.
	format        audioFormat
	pendingFormat *audioFormat

	// pendingBytes is audio appended since the last format change.
	pendingBytes    int64
	durationSeconds float64
	// wallClockFirst/wallClockLast bracket the appends of the current
	// compressed-format segment.  Idle time after the last append is not
	// billed, and a format switch flushes the segment before changing formats.
	wallClockFirst time.Time
	wallClockLast  time.Time
	// usageDuration is the audio duration reported by the upstream (seconds);
	// it is the authoritative source for compressed formats when present.
	usageDuration float64

	// partials remembers the text already emitted to the client per item, so
	// DashScope's confirmed prefix can be converted into OpenAI incremental
	// deltas without re-emitting text after an upstream revision.
	partials map[string]string
	// segmentItem / segmentOpen implement the stable segment identity required
	// by the client contract.  DashScope's realtime ASR events omit item_id in
	// manual mode, so the gateway allocates one per segment and injects it.
	segmentItem string
	segmentOpen bool
	nextItem    int
	// nextClientEvent numbers the gateway-generated session.update event_id.
	nextClientEvent int
	// transcripts collects completed segment transcripts for billing.
	transcripts []string
	// Token usage reported by upstream completed events (OpenAI), if any.
	inputTokens  int64
	outputTokens int64
	cachedTokens int64
	// reported* tracks usage already handed to the session's incremental TPM
	// window, so takeUsageDelta returns only new tokens.
	reportedInput  int64
	reportedOutput int64
	reportedCached int64
}

func newTranscriptionRelay(dialect transcriptionDialect, upstreamModel string) *transcriptionRelay {
	return &transcriptionRelay{
		dialect:  dialect,
		upstream: upstreamModel,
		format: audioFormat{
			sampleRate: dialect.defaultSampleRate,
			byteWidth:  2, // PCM16 mono is the protocol default
		},
		partials: make(map[string]string),
	}
}

// observeClient inspects a client→upstream text event and returns the event to
// forward, possibly rewritten for the upstream dialect.  Parsing happens before
// the shared lock so a large audio chunk cannot delay upstream transcript
// forwarding.
func (r *transcriptionRelay) observeClient(data []byte) []byte {
	var envelope struct {
		Type    string          `json:"type"`
		Session json.RawMessage `json:"session"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return data
	}
	switch envelope.Type {
	case clientEventInputAudioAppend:
		// Only the payload length is needed; scan the original message instead
		// of unmarshalling (and copying) the audio string.
		n := audioPayloadLength(data)
		r.mu.Lock()
		r.addAudioBytes(int64(n))
		r.mu.Unlock()
		return data
	case clientEventSessionUpdate:
		var out []byte
		if r.dialect.normalizePartials {
			out = r.translateDashScopeSessionUpdate(data)
		} else {
			out = r.rewriteSessionModel(data, envelope.Session)
		}
		var forwarded struct {
			Session json.RawMessage `json:"session"`
		}
		if json.Unmarshal(out, &forwarded) == nil {
			if format, ok := parseSessionFormat(forwarded.Session); ok {
				r.mu.Lock()
				r.pendingFormat = &format
				r.mu.Unlock()
			}
		}
		return out
	}
	return data
}

// audioPayloadLength returns the decoded length of the top-level "audio" base64
// field using JSON semantics (escaped member names, escaped string values and
// nested same-name fields are handled correctly) without base64-decoding the
// payload.  It runs before the shared lock; the only allocation is the decoded
// string value.
func audioPayloadLength(data []byte) int {
	decoder := json.NewDecoder(bytes.NewReader(data))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return 0
	}
	for decoder.More() {
		keyToken, err := decoder.Token()
		if err != nil {
			return 0
		}
		key, ok := keyToken.(string)
		if !ok {
			return 0
		}
		if key != "audio" {
			var skip json.RawMessage
			if err := decoder.Decode(&skip); err != nil {
				return 0
			}
			continue
		}
		valueToken, err := decoder.Token()
		if err != nil {
			return 0
		}
		value, ok := valueToken.(string)
		if !ok {
			return 0
		}
		return decodedBase64Len(value)
	}
	return 0
}

// observeUpstream normalizes one upstream→client text event.  The second
// return value is false when the event must not be forwarded to the client.
func (r *transcriptionRelay) observeUpstream(data []byte) ([]byte, bool) {
	var envelope struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return data, true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case envelope.Type == serverEventTranscriptionDone:
		r.captureCompleted(data)
		if r.dialect.normalizePartials {
			return r.tagCompleted(data)
		}
		return data, true
	case envelope.Type == serverEventTranscriptionFailed:
		r.logFailedItem(data)
		if r.dialect.normalizePartials {
			return r.tagFailed(data)
		}
		return data, true
	case envelope.Type == serverEventSessionUpdated:
		r.confirmSessionFormat(data)
		return data, true
	case envelope.Type == serverEventError:
		// The upstream rejected the pending session.update (for example an
		// unsupported sample rate); keep metering with the last confirmed
		// format.
		r.pendingFormat = nil
		return data, true
	case r.dialect.normalizePartials && envelope.Type == serverEventTranscriptionText:
		return r.normalizePartial(data)
	case r.dialect.normalizePartials && envelope.Type == upstreamEventInputAudioCommitted:
		return r.tagSegmentEvent(data)
	case r.dialect.normalizePartials && envelope.Type == upstreamEventSpeechStarted:
		return r.tagSegmentEvent(data)
	case r.dialect.normalizePartials && envelope.Type == upstreamEventSpeechStopped:
		return r.tagSegmentEvent(data)
	case r.dialect.normalizePartials && envelope.Type == upstreamEventConversationItemCreated:
		return r.tagCreatedItem(data)
	default:
		return data, true
	}
}

// confirmSessionFormat switches metering to the format the upstream confirmed.
// DashScope's session.updated echoes the effective session; upstreams that do
// not echo it are assumed to have accepted the client's pending update.
func (r *transcriptionRelay) confirmSessionFormat(data []byte) {
	var event struct {
		Session json.RawMessage `json:"session"`
	}
	if json.Unmarshal(data, &event) == nil && len(event.Session) > 0 {
		if format, ok := parseSessionFormat(event.Session); ok {
			r.applyFormat(format)
			r.pendingFormat = nil
			return
		}
	}
	if r.pendingFormat != nil {
		r.applyFormat(*r.pendingFormat)
		r.pendingFormat = nil
	}
}

// ensureSegmentID returns the stable segment identity for the current item.
// A client-visible item_id supplied by the upstream wins; otherwise the gateway
// allocates item_1, item_2, ... when a new segment opens.  DashScope's realtime
// ASR events carry no item_id, and clients need one to correlate the incremental
// deltas with the final transcript and to avoid duplicate finals.
func (r *transcriptionRelay) ensureSegmentID(fields map[string]json.RawMessage) string {
	if raw, ok := fields["item_id"]; ok {
		var id string
		if json.Unmarshal(raw, &id) == nil && id != "" {
			r.bindSegmentID(id)
			return id
		}
	}
	if !r.segmentOpen {
		r.nextItem++
		r.segmentItem = fmt.Sprintf("item_%d", r.nextItem)
		r.segmentOpen = true
	}
	return r.segmentItem
}

// bindSegmentID makes an upstream-provided identity the current segment so
// later id-less events of the same segment reuse it.
func (r *transcriptionRelay) bindSegmentID(id string) {
	if id == "" {
		return
	}
	r.segmentItem = id
	r.segmentOpen = true
}

// closeSegment ends the current item so the next event allocates a fresh ID.
func (r *transcriptionRelay) closeSegment() {
	r.segmentOpen = false
}

// tagCommitted injects the segment ID into an upstream commit notification.
// tagSegmentEvent injects the segment ID into an upstream segment lifecycle
// event (speech started/stopped, commit notification).  When the event already
// carries an item_id — DashScope's VAD speech events do — the gateway binds it
// as the current segment identity so later id-less events reuse it.
func (r *transcriptionRelay) tagSegmentEvent(data []byte) ([]byte, bool) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return data, true
	}
	id := r.ensureSegmentID(fields)
	fields["item_id"] = mustMarshal(id)
	return mustMarshal(fields), true
}

// tagCreatedItem binds a vendor item.id when present, otherwise injects the
// segment ID so a client that tracks conversation items can use it before any
// delta.
func (r *transcriptionRelay) tagCreatedItem(data []byte) ([]byte, bool) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return data, true
	}
	itemRaw, ok := fields["item"]
	if !ok {
		return data, true
	}
	var item map[string]json.RawMessage
	if err := json.Unmarshal(itemRaw, &item); err != nil || item == nil {
		return data, true
	}
	if rawID, ok := item["id"]; ok {
		var id string
		if json.Unmarshal(rawID, &id) == nil && id != "" {
			// The vendor's nested identity wins; bind it for the segment.
			r.bindSegmentID(id)
			return data, true
		}
	}
	item["id"] = mustMarshal(r.ensureSegmentID(fields))
	fields["item"] = mustMarshal(item)
	return mustMarshal(fields), true
}

// tagCompleted injects the segment ID into the final transcript and closes the
// segment.  The partial baseline for the segment is dropped in the same lock,
// so a long session does not retain one entry per segment.
func (r *transcriptionRelay) tagCompleted(data []byte) ([]byte, bool) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return data, true
	}
	id := r.ensureSegmentID(fields)
	fields["item_id"] = mustMarshal(id)
	delete(r.partials, id)
	r.closeSegment()
	return mustMarshal(fields), true
}

// tagFailed injects the segment ID into a failed transcription event and ends
// the segment.  Without this, a later id-less manual segment would inherit the
// failed item's identity and partial baseline.
func (r *transcriptionRelay) tagFailed(data []byte) ([]byte, bool) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return data, true
	}
	id := r.ensureSegmentID(fields)
	fields["item_id"] = mustMarshal(id)
	delete(r.partials, id)
	r.closeSegment()
	return mustMarshal(fields), true
}

// addAudioBytes accumulates one append event.  PCM/G.711 payloads are measured
// by byte count; compressed formats bracket the append times instead so idle
// time after the last chunk is not billed.
func (r *transcriptionRelay) addAudioBytes(n int64) {
	if n <= 0 {
		return
	}
	if r.format.wallClock {
		now := time.Now()
		if r.wallClockFirst.IsZero() {
			r.wallClockFirst = now
		}
		r.wallClockLast = now
		return
	}
	r.pendingBytes += n
}

// parseSessionFormat extracts the metering format from a session.update payload.
// It accepts both the OpenAI GA shape (audio.input.format.{type,rate}) and the
// flat legacy/DashScope shape (input_audio_format, sample_rate).
func parseSessionFormat(raw json.RawMessage) (audioFormat, bool) {
	if len(raw) == 0 {
		return audioFormat{}, false
	}
	var cfg struct {
		InputAudioFormat string `json:"input_audio_format"`
		SampleRate       int    `json:"sample_rate"`
		Audio            *struct {
			Input *struct {
				Format *struct {
					Type string `json:"type"`
					Rate int    `json:"rate"`
				} `json:"format"`
			} `json:"input"`
		} `json:"audio"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return audioFormat{}, false
	}
	name := cfg.InputAudioFormat
	rate := cfg.SampleRate
	if cfg.Audio != nil && cfg.Audio.Input != nil && cfg.Audio.Input.Format != nil {
		if cfg.Audio.Input.Format.Type != "" {
			name = cfg.Audio.Input.Format.Type
		}
		if cfg.Audio.Input.Format.Rate > 0 {
			rate = cfg.Audio.Input.Format.Rate
		}
	}
	width := audioBytesPerSample(name)
	if width == 1 && rate == 0 {
		// G.711 is a fixed 8 kHz codec and its GA format carries no rate.
		rate = 8000
	}
	if rate == 0 && width < 0 {
		return audioFormat{}, false
	}
	return audioFormat{sampleRate: rate, byteWidth: width, wallClock: width == 0}, true
}

// applyFormat switches metering to a confirmed audio format, converting the
// audio already appended under the previous format first.
func (r *transcriptionRelay) applyFormat(format audioFormat) {
	r.flushPending()
	if format.sampleRate > 0 {
		r.format.sampleRate = format.sampleRate
	}
	if format.byteWidth >= 0 {
		r.format.byteWidth = format.byteWidth
		r.format.wallClock = format.wallClock
	}
}

// flushPending converts the audio appended under the current format into
// seconds before the sample rate or format changes.  A compressed segment is
// measured from its first to its last append, so trailing idle time is not
// billed.
func (r *transcriptionRelay) flushPending() {
	if r.format.wallClock {
		r.durationSeconds += r.wallClockSeconds()
		r.wallClockFirst = time.Time{}
		r.wallClockLast = time.Time{}
		r.pendingBytes = 0
		return
	}
	if r.pendingBytes > 0 && r.format.byteWidth > 0 && r.format.sampleRate > 0 {
		r.durationSeconds += float64(r.pendingBytes) / float64(r.format.sampleRate*r.format.byteWidth)
	}
	r.pendingBytes = 0
}

// wallClockSeconds returns the span between the first and last append of the
// current compressed-format segment.
func (r *transcriptionRelay) wallClockSeconds() float64 {
	if r.wallClockFirst.IsZero() || r.wallClockLast.Before(r.wallClockFirst) {
		return 0
	}
	return r.wallClockLast.Sub(r.wallClockFirst).Seconds()
}

// rewriteSessionModel maps the client's transcription model to the authorized
// upstream model.  A model the client already named is always replaced, so an
// upstream can never load a model the gateway did not authorize.  When the
// dialect drops ?model= (OpenAI/Azure), the model is injected even if the
// client omitted it, because the session config is then the only selector.  A
// JSON null session is normalized to an empty object, matching the public
// contract that an empty session config is valid.
func (r *transcriptionRelay) rewriteSessionModel(data []byte, sessionRaw json.RawMessage) []byte {
	if len(sessionRaw) == 0 {
		return data
	}
	session := jsonObject(sessionRaw)
	// GA shape: session.audio.input.transcription.model
	if audioRaw, ok := session["audio"]; ok {
		audio := jsonObject(audioRaw)
		if inputRaw, ok := audio["input"]; ok {
			input := jsonObject(inputRaw)
			_, declared := input["transcription"]
			if declared || r.dialect.dropModelQuery {
				if r.upstream != "" {
					input["transcription"] = setModelField(input["transcription"], r.upstream)
				}
				audio["input"] = mustMarshal(input)
				session["audio"] = mustMarshal(audio)
				return marshalSessionUpdate(data, session)
			}
		}
	}
	// Legacy shape: session.input_audio_transcription.model
	if _, declared := session["input_audio_transcription"]; declared || r.dialect.dropModelQuery {
		if r.upstream != "" {
			session["input_audio_transcription"] = setModelField(session["input_audio_transcription"], r.upstream)
		}
		return marshalSessionUpdate(data, session)
	}
	if isJSONNull(sessionRaw) {
		// Normalize a null session even when no model is injected.
		return marshalSessionUpdate(data, session)
	}
	return data
}

// isJSONNull reports whether a raw JSON value is the null literal.
func isJSONNull(raw json.RawMessage) bool {
	return strings.TrimSpace(string(raw)) == "null"
}

// jsonObject decodes a JSON object, treating null or an empty value as an empty
// object.  The public transcription contract defines a null session / config
// block as an empty object.
func jsonObject(raw json.RawMessage) map[string]json.RawMessage {
	fields := map[string]json.RawMessage{}
	if len(raw) == 0 {
		return fields
	}
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return map[string]json.RawMessage{}
	}
	return fields
}

// setModelField adds/overwrites the model field of a transcription config
// object, preserving every other field.  A JSON null config is treated as an
// empty object: clients commonly disable a transcription block with null, and
// the transcription session still needs the upstream model.
func setModelField(raw json.RawMessage, model string) json.RawMessage {
	fields := map[string]json.RawMessage{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
			fields = map[string]json.RawMessage{}
		}
	}
	fields["model"] = mustMarshal(model)
	return mustMarshal(fields)
}

// marshalSessionUpdate rebuilds a session.update envelope around the rewritten
// session object, preserving the client's other envelope fields (event_id).
func marshalSessionUpdate(original []byte, session map[string]json.RawMessage) []byte {
	envelope := map[string]json.RawMessage{}
	if err := json.Unmarshal(original, &envelope); err != nil || envelope == nil {
		return original
	}
	envelope["session"] = mustMarshal(session)
	return mustMarshal(envelope)
}

// translateDashScopeSessionUpdate converts the public OpenAI GA transcription
// session shape into the flat fields DashScope accepts.  The client contract is
// the OpenAI Realtime one, so a client may send
// session.audio.input.format / .transcription / .turn_detection; DashScope uses
// input_audio_format / sample_rate / input_audio_transcription / turn_detection.
// Explicit flat fields always win, and an event_id is added because DashScope
// documents it for client events.
func (r *transcriptionRelay) translateDashScopeSessionUpdate(data []byte) []byte {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(data, &envelope); err != nil || envelope == nil {
		return data
	}
	if _, ok := envelope["event_id"]; !ok {
		r.nextClientEvent++
		envelope["event_id"] = mustMarshal(fmt.Sprintf("event_gw_%d", r.nextClientEvent))
	}
	sessionRaw, ok := envelope["session"]
	if !ok || len(sessionRaw) == 0 {
		return mustMarshal(envelope)
	}
	// A null session is a valid empty config in the public contract; DashScope
	// requires the session field to be an object.
	session := jsonObject(sessionRaw)
	if audioRaw, ok := session["audio"]; ok {
		audio := jsonObject(audioRaw)
		if inputRaw, ok := audio["input"]; ok {
			input := jsonObject(inputRaw)
			r.flattenDashScopeInput(session, input)
		}
		// The flat shape replaces the nested GA object.
		delete(session, "audio")
	}
	// DashScope's flat transcription object only documents language; the
	// WebSocket query selects the model.  Strip any client-supplied model.
	if transcriptionRaw, ok := session["input_audio_transcription"]; ok {
		session["input_audio_transcription"] = stripTranscriptionModel(transcriptionRaw)
	}
	// "transcription" is an OpenAI session type, not a DashScope field.
	delete(session, "type")
	envelope["session"] = mustMarshal(session)
	return mustMarshal(envelope)
}

// flattenDashScopeInput copies the GA input settings into the flat DashScope
// session fields without overwriting fields the client already set.
func (r *transcriptionRelay) flattenDashScopeInput(session, input map[string]json.RawMessage) {
	if formatRaw, ok := input["format"]; ok {
		var format struct {
			Type string `json:"type"`
			Rate int    `json:"rate"`
		}
		if json.Unmarshal(formatRaw, &format) == nil {
			if _, exists := session["input_audio_format"]; !exists && format.Type != "" {
				session["input_audio_format"] = mustMarshal(dashScopeAudioFormat(format.Type))
			}
			if _, exists := session["sample_rate"]; !exists && format.Rate > 0 {
				session["sample_rate"] = mustMarshal(format.Rate)
			}
		}
	}
	if transcriptionRaw, ok := input["transcription"]; ok {
		if _, exists := session["input_audio_transcription"]; !exists {
			session["input_audio_transcription"] = stripTranscriptionModel(transcriptionRaw)
		}
	}
	if turnDetectionRaw, ok := input["turn_detection"]; ok {
		if _, exists := session["turn_detection"]; !exists {
			session["turn_detection"] = turnDetectionRaw
		}
	}
}

// dashScopeAudioFormat maps an OpenAI GA format type to DashScope's enum.
// Unknown types are passed through so the upstream rejects them explicitly
// instead of silently falling back to its default.
func dashScopeAudioFormat(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "audio/pcm", "audio/pcm16", "pcm", "pcm16", "pcm_s16le":
		return "pcm"
	case "audio/opus", "opus":
		return "opus"
	default:
		return format
	}
}

// stripTranscriptionModel removes the model field from a transcription config:
// DashScope selects the model with the WebSocket query parameter and its flat
// input_audio_transcription object only documents language.
// stripTranscriptionModel removes the model field from a transcription config:
// DashScope selects the model with the WebSocket query parameter and its flat
// input_audio_transcription object only documents language.  A null config is
// normalized to an empty object.
func stripTranscriptionModel(raw json.RawMessage) json.RawMessage {
	fields := jsonObject(raw)
	delete(fields, "model")
	return mustMarshal(fields)
}

// normalizePartial converts a cumulative partial transcript into an OpenAI
// incremental delta event.  DashScope reports the full text plus a mutable
// tail (stash); only the stable prefix is emitted, and only the newly grown
// suffix is sent so clients can append deltas without duplicating captions.
func (r *transcriptionRelay) normalizePartial(data []byte) ([]byte, bool) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return data, true
	}
	var text string
	_ = json.Unmarshal(fields["text"], &text)
	itemID := r.ensureSegmentID(fields)

	// DashScope's `text` is already the confirmed prefix; `stash` is a
	// separate tentative suffix, so it must not be trimmed from `text`.
	// Only text that was actually emitted becomes the append baseline: a
	// suppressed revision must not make later growth re-emit text the client
	// has already seen.
	previous := r.partials[itemID]
	if text == previous {
		return nil, false
	}
	if !strings.HasPrefix(text, previous) {
		// A revision that is not a prefix extension cannot be expressed as an
		// incremental delta without duplicating text.  Keep the last emitted
		// baseline and let the completed event deliver the authoritative
		// transcript; later text that extends the emitted prefix is still safe
		// to append.
		slog.DebugContext(context.Background(), "realtime transcription partial revised non-monotonically",
			slog.String("item_id", itemID))
		return nil, false
	}
	r.partials[itemID] = text

	out := map[string]json.RawMessage{
		"type":    mustMarshal(serverEventTranscriptionDelta),
		"delta":   mustMarshal(text[len(previous):]),
		"item_id": mustMarshal(itemID),
	}
	for _, key := range []string{"event_id", "content_index", "language", "emotion"} {
		if value, ok := fields[key]; ok {
			out[key] = value
		}
	}
	return mustMarshal(out), true
}

// captureCompleted accumulates the final transcript and any token usage the
// upstream reports on the completed event.  Segment state (partial baseline and
// open/closed identity) is handled by tagCompleted in the same lock.
func (r *transcriptionRelay) captureCompleted(data []byte) {
	var event struct {
		Transcript string `json:"transcript"`
		Usage      *struct {
			Duration          float64 `json:"duration"`
			InputTokens       int64   `json:"input_tokens"`
			OutputTokens      int64   `json:"output_tokens"`
			PromptTokens      int64   `json:"prompt_tokens"`
			CompletionTokens  int64   `json:"completion_tokens"`
			InputTokenDetails *struct {
				CachedTokens int64 `json:"cached_tokens"`
			} `json:"input_token_details"`
			PromptTokenDetails *struct {
				CachedTokens int64 `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &event); err != nil {
		return
	}
	if transcript := strings.TrimSpace(event.Transcript); transcript != "" {
		r.transcripts = append(r.transcripts, transcript)
	}
	if event.Usage == nil {
		return
	}
	input, output := event.Usage.InputTokens, event.Usage.OutputTokens
	if input == 0 && event.Usage.PromptTokens > 0 {
		input = event.Usage.PromptTokens
	}
	if output == 0 && event.Usage.CompletionTokens > 0 {
		output = event.Usage.CompletionTokens
	}
	cached := int64(0)
	if event.Usage.InputTokenDetails != nil {
		cached = event.Usage.InputTokenDetails.CachedTokens
	} else if event.Usage.PromptTokenDetails != nil {
		cached = event.Usage.PromptTokenDetails.CachedTokens
	}
	duration := event.Usage.Duration
	if r.dialect.cumulativeUsage {
		// DashScope reports a running session total; keep the latest value.
		r.inputTokens = max(r.inputTokens, input)
		r.outputTokens = max(r.outputTokens, output)
		r.cachedTokens = max(r.cachedTokens, cached)
		r.usageDuration = max(r.usageDuration, duration)
		return
	}
	r.inputTokens += input
	r.outputTokens += output
	r.cachedTokens += cached
	r.usageDuration += duration
}

// transcriptionSnapshot is the metering state captured after the session ends.
type transcriptionSnapshot struct {
	DurationSeconds float64
	Transcript      string
	InputTokens     int64
	OutputTokens    int64
	CachedTokens    int64
}

// takeUsageDelta returns the token usage reported by upstream events since the
// previous call, so the session can feed the per-user TPM window while the
// transcript arrives.  Upstream usage is monotonic for both policies (latest
// for cumulative dialect totals, running sum for per-event usage).
func (r *transcriptionRelay) takeUsageDelta() (realtimeUsage, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	input := r.inputTokens - r.reportedInput
	output := r.outputTokens - r.reportedOutput
	cached := r.cachedTokens - r.reportedCached
	if input <= 0 && output <= 0 && cached <= 0 {
		return realtimeUsage{}, false
	}
	r.reportedInput += input
	r.reportedOutput += output
	r.reportedCached += cached
	return realtimeUsage{InputTokens: input, OutputTokens: output, CachedTokens: cached}, true
}

// snapshot freezes the accumulated metering state.  It must be called after
// both pumps have stopped, so no further events can arrive.
func (r *transcriptionRelay) snapshot() transcriptionSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	duration := r.durationSeconds
	switch {
	case r.format.wallClock:
		if r.usageDuration > 0 {
			// The upstream-reported audio duration is authoritative for
			// compressed formats and already includes the whole session.
			duration = r.usageDuration
		} else {
			duration += r.wallClockSeconds()
		}
	default:
		if r.pendingBytes > 0 && r.format.byteWidth > 0 && r.format.sampleRate > 0 {
			duration += float64(r.pendingBytes) / float64(r.format.sampleRate*r.format.byteWidth)
		}
	}
	return transcriptionSnapshot{
		DurationSeconds: duration,
		Transcript:      strings.Join(r.transcripts, "\n"),
		InputTokens:     r.inputTokens,
		OutputTokens:    r.outputTokens,
		CachedTokens:    r.cachedTokens,
	}
}

// audioBytesPerSample maps an input audio format to its bytes per sample.
// -1 means "unknown, keep the current width".
func audioBytesPerSample(format string) int {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "":
		return -1
	case "pcm16", "pcm", "pcm_s16le", "audio/pcm", "audio/pcm16":
		return 2
	case "g711_ulaw", "g711_alaw", "pcmu", "pcma", "audio/pcmu", "audio/pcma",
		"audio/g711_ulaw", "audio/g711_alaw":
		return 1
	case "opus", "audio/opus":
		// Compressed audio has no fixed bytes-per-second relation.
		return 0
	default:
		return -1
	}
}

// decodedBase64Len returns the decoded byte length of a base64 string without
// allocating the decoded buffer.  It accepts standard and URL-safe alphabets;
// malformed input still yields a best-effort length, which only affects
// duration metering.
func decodedBase64Len(value string) int {
	n := len(value)
	if n == 0 {
		return 0
	}
	padding := 0
	if value[n-1] == '=' {
		padding++
		if n > 1 && value[n-2] == '=' {
			padding++
		}
	}
	decoded := n / 4 * 3
	if remainder := n % 4; remainder != 0 {
		// Unpadded base64: derive the remainder length.
		decoded += []int{0, 0, 1, 2}[remainder]
	}
	decoded -= padding
	if decoded < 0 {
		return 0
	}
	return decoded
}

func mustMarshal(value any) json.RawMessage {
	data, err := json.Marshal(value)
	if err != nil {
		return json.RawMessage("null")
	}
	return data
}

// logFailedItem records an upstream transcription failure without echoing the
// event body: failed events can carry audio or transcript content and must not
// be copied into service logs.  Only the item identity and error code are
// logged; the human-readable message is intentionally omitted.
func (r *transcriptionRelay) logFailedItem(data []byte) {
	var event struct {
		ItemID string `json:"item_id"`
		Error  *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &event); err != nil {
		slog.WarnContext(context.Background(), "realtime transcription item failed")
		return
	}
	code := ""
	if event.Error != nil {
		code = event.Error.Code
	}
	slog.WarnContext(context.Background(), "realtime transcription item failed",
		slog.String("item_id", event.ItemID),
		slog.String("code", code))
}
