package types

import (
	"net/http"
	"slices"
	"strings"
)

const (
	ApiFormatEdgeEmbeddings       ApiFormat = "embeddings"
	ApiFormatEdgeImageGenerations ApiFormat = "images/generations"
	ApiFormatEdgeImageEdits       ApiFormat = "images/edits"
	ApiFormatEdgeTranscriptions   ApiFormat = "audio/transcriptions"
	ApiFormatEdgeSpeech           ApiFormat = "audio/speech"
	ApiFormatEdgeTranscriptionWS  ApiFormat = "realtime/transcription"
	ApiFormatEdgeCountTokens      ApiFormat = "messages/count_tokens"
)

// EdgeInferenceEndpoint ties a CSGLite capability to the published Gateway
// format, the relay route and the model catalogue task.
type EdgeInferenceEndpoint struct {
	Protocol string
	Format   ApiFormat
	Method   string
	Task     PipelineTask
}

func (e EdgeInferenceEndpoint) Path() string { return "/v1/" + e.Protocol }

// Preference order determines the primary endpoint for a multi-protocol model.
var edgeInferenceEndpoints = []EdgeInferenceEndpoint{
	{"chat/completions", ApiFormatChat, http.MethodPost, TextGeneration},
	{"responses", ApiFormatResponses, http.MethodPost, TextGeneration},
	{"messages", ApiFormatMessages, http.MethodPost, TextGeneration},
	{"embeddings", ApiFormatEdgeEmbeddings, http.MethodPost, FeatureExtraction},
	{"images/generations", ApiFormatEdgeImageGenerations, http.MethodPost, Text2Image},
	{"images/edits", ApiFormatEdgeImageEdits, http.MethodPost, Image2Image},
	{"audio/transcriptions", ApiFormatEdgeTranscriptions, http.MethodPost, AutomaticSpeechRecognition},
	{"audio/speech", ApiFormatEdgeSpeech, http.MethodPost, TextToSpeech},
	{"decisions", ApiFormatDecisions, http.MethodPost, TypedDecisions},
	{"realtime", ApiFormatRealtime, http.MethodGet, "realtime"},
	{"realtime/transcription", ApiFormatEdgeTranscriptionWS, http.MethodGet, AutomaticSpeechRecognition},
	{"messages/count_tokens", ApiFormatEdgeCountTokens, http.MethodPost, TextGeneration},
}

// EdgeInferenceEndpoints returns the supported endpoints selected by a Lite
// declaration. Empty declarations identify existing, chat-capable nodes.
func EdgeInferenceEndpoints(protocols []string) []EdgeInferenceEndpoint {
	if protocols == nil {
		return slices.Clone(edgeInferenceEndpoints[:3])
	}
	endpoints := make([]EdgeInferenceEndpoint, 0, len(protocols))
	for _, endpoint := range edgeInferenceEndpoints {
		if slices.Contains(protocols, endpoint.Protocol) {
			endpoints = append(endpoints, endpoint)
		}
	}
	return endpoints
}

// EdgeProtocolsCover reports whether the node can serve every approved endpoint.
func EdgeProtocolsCover(reported, approved []string) bool {
	available := EdgeInferenceEndpoints(reported)
	for _, endpoint := range EdgeInferenceEndpoints(approved) {
		if !slices.Contains(available, endpoint) {
			return false
		}
	}
	return true
}

// EdgeInferenceFormat selects the exact upstream operation. Chat-format
// fallbacks are unsuitable for Edge because approvals list concrete routes.
func EdgeInferenceFormat(r *http.Request) ApiFormat {
	path := strings.TrimPrefix(r.URL.Path, "/anthropic")
	if path == "/v1/realtime" && strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("intent")), "transcription") {
		path = "/v1/realtime/transcription"
	}
	if path == "/v1/audio/transcriptions/realtime" {
		path = "/v1/realtime/transcription"
	}
	for _, endpoint := range edgeInferenceEndpoints {
		if r.Method == endpoint.Method && path == endpoint.Path() {
			return endpoint.Format
		}
	}
	return ""
}

// EdgeRelayAllows only admits the exact method and path pairs the server can
// publish. The legacy relay paths are kept for existing internal callers.
func EdgeRelayAllows(method, path string) bool {
	for _, endpoint := range edgeInferenceEndpoints {
		if method == endpoint.Method && path == endpoint.Path() {
			return true
		}
	}
	switch path {
	case "/v1/completions", "/v1/rerank":
		return method == http.MethodPost
	case "/v1/models":
		return method == http.MethodGet
	default:
		return false
	}
}
