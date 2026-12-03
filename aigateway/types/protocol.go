package types

// Protocol identifies an LLM inference protocol supported by the AIGateway.
type Protocol string

const (
	// ProtocolChat is the OpenAI Chat Completions API (/v1/chat/completions).
	ProtocolChat Protocol = "chat"
	// ProtocolResponses is the OpenAI Responses API (/v1/responses).
	ProtocolResponses Protocol = "responses"
	// ProtocolMessages is the Anthropic Messages API (/v1/messages).
	ProtocolMessages Protocol = "messages"
	// ProtocolSystemOne is the Jev (System One) state-and-questions API
	// (/v1/systemone), following the TypeSafe SDK guide.
	ProtocolSystemOne Protocol = "systemone"
	// ProtocolRealtime is the OpenAI Realtime API (/v1/realtime), a
	// bidirectional WebSocket session protocol for speech-to-speech models
	// (e.g. omni realtime). Events are passed through to the upstream
	// unmodified.
	ProtocolRealtime Protocol = "realtime"
	// ProtocolDecisions is the OpenAI typed decision API (/v1/decisions).
	ProtocolDecisions Protocol = "decisions"
)

// ProtocolCapability describes the feature set of a protocol implementation.
// It is used by the routing layer to decide whether a request can be served
// natively (protocol match) or via an adapter, and to reject requests that
// require unsupported capabilities rather than silently dropping parameters.
type ProtocolCapability struct {
	Protocol         Protocol
	Streaming        bool
	Tools            bool
	Vision           bool
	Thinking         bool // extended thinking / reasoning
	PromptCaching    bool // Anthropic cache_control or equivalent
	StructuredOutput bool // JSON schema / response_format
}

// DefaultProtocolCapabilities returns the built-in capability profile for
// each protocol. These are protocol-level defaults: the planner applies them
// by upstream protocol (see handler/plan/planner.go) and there is currently
// no per-upstream metadata override on top of them.
var DefaultProtocolCapabilities = map[Protocol]ProtocolCapability{
	ProtocolChat: {
		Protocol:  ProtocolChat,
		Streaming: true,
		Tools:     true,
		Vision:    true,
		Thinking:  true, // support via reasoning_effort translation
		// Chat upstreams cache prompts automatically (DeepSeek reports
		// prompt_cache_hit_tokens, OpenAI caches implicitly), so the
		// Anthropic cache_control hint counts as satisfied: the
		// messages→chat conversion drops the markers and the upstream
		// caches implicitly.
		PromptCaching:    true,
		StructuredOutput: true,
	},
	ProtocolResponses: {
		Protocol:  ProtocolResponses,
		Streaming: true,
		Tools:     true,
		Vision:    true,
		Thinking:  true,
		// The Responses upstream caches prompts automatically as well; the
		// messages→responses conversion drops cache_control markers.
		PromptCaching:    true,
		StructuredOutput: true,
	},
	ProtocolMessages: {
		Protocol:         ProtocolMessages,
		Streaming:        true,
		Tools:            true,
		Vision:           true,
		Thinking:         true,
		PromptCaching:    true,
		StructuredOutput: false,
	},
	ProtocolSystemOne: {
		// The System One protocol is a single synchronous request/response
		// evaluation call: no streaming, no tools, no vision, no sampling
		// controls.
		Protocol:         ProtocolSystemOne,
		Streaming:        false,
		Tools:            false,
		Vision:           false,
		Thinking:         false,
		PromptCaching:    false,
		StructuredOutput: false,
	},
	ProtocolRealtime: {
		// The Realtime protocol is a WebSocket session streaming audio and
		// text bidirectionally; sessions can call tools and take image
		// input depending on the model.
		Protocol:         ProtocolRealtime,
		Streaming:        true,
		Tools:            true,
		Vision:           true,
		Thinking:         false,
		PromptCaching:    false,
		StructuredOutput: false,
	},
	ProtocolDecisions: {
		Protocol:         ProtocolDecisions,
		Streaming:        false,
		Tools:            false,
		Vision:           true,
		Thinking:         false,
		PromptCaching:    false,
		StructuredOutput: false,
	},
}

// CapabilityFor returns the default capability for the given protocol.
// If the protocol is unknown, a zero-value capability is returned.
func CapabilityFor(p Protocol) ProtocolCapability {
	cap, ok := DefaultProtocolCapabilities[p]
	if !ok {
		return ProtocolCapability{Protocol: p}
	}
	return cap
}
