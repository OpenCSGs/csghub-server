package handler

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"

	"github.com/openai/openai-go/v3"
	"opencsg.com/csghub-server/aigateway/token"
)

type ResponseWriterWrapperEmbedding struct {
	internalWritter http.ResponseWriter
	tokenCounter    token.EmbeddingTokenCounter
	statusCode      int
	capture         bytes.Buffer
	captureLimit    int
	truncated       bool
	usable          bool
}

const maxEmbeddingResponseCaptureBytes = 4 << 20

// maxUsablePrefixBytes bounds the prefix scan that decides whether a
// truncated capture still proves a non-empty embedding payload.
const maxUsablePrefixBytes = 64 << 10

func NewResponseWriterWrapperEmbedding(internalWritter http.ResponseWriter, tokenCounter token.EmbeddingTokenCounter) *ResponseWriterWrapperEmbedding {
	return newResponseWriterWrapperEmbedding(internalWritter, tokenCounter, maxEmbeddingResponseCaptureBytes)
}

func newResponseWriterWrapperEmbedding(internalWritter http.ResponseWriter, tokenCounter token.EmbeddingTokenCounter, captureLimit int) *ResponseWriterWrapperEmbedding {
	return &ResponseWriterWrapperEmbedding{
		internalWritter: internalWritter,
		tokenCounter:    tokenCounter,
		captureLimit:    captureLimit,
	}
}

func (rw *ResponseWriterWrapperEmbedding) Header() http.Header {
	return rw.internalWritter.Header()
}

func (rw *ResponseWriterWrapperEmbedding) WriteHeader(statusCode int) {
	rw.statusCode = statusCode
	rw.internalWritter.WriteHeader(statusCode)
}

func (rw *ResponseWriterWrapperEmbedding) Write(data []byte) (int, error) {
	if rw.statusCode == 0 {
		rw.statusCode = http.StatusOK
	}
	rw.captureData(data)
	return rw.internalWritter.Write(data)
}

func (rw *ResponseWriterWrapperEmbedding) CaptureEmbeddingUsage() {
	if rw == nil || rw.tokenCounter == nil || rw.capture.Len() == 0 {
		return
	}

	if rw.truncated {
		// The body outgrew the capture, so it cannot be re-parsed here. A
		// payload this large cannot be the empty or data-less response that
		// must stay unbilled: require the captured prefix to open a
		// non-empty data array and leave the usage estimate to the
		// tokenizer fallback.
		rw.usable = prefixShowsNonEmptyData(rw.capturedPrefix())
		if !rw.usable {
			slog.Warn("truncated embedding capture has no data prefix, skip usage billing")
		}
		return
	}

	embeddingResp := openai.CreateEmbeddingResponse{}
	var jsonData []byte
	// try to unzip data
	data := rw.capture.Bytes()
	gzipReader, err := gzip.NewReader(bytes.NewReader(data))
	if err == nil {
		defer gzipReader.Close()
		jsonData, err = io.ReadAll(gzipReader)
		if err != nil {
			slog.Error("failed to read gzipped data", slog.Any("err", err))
			jsonData = data // use original data
		}
	} else {
		jsonData = data
	}

	// unmarshal json data
	if err := json.Unmarshal(jsonData, &embeddingResp); err != nil {
		slog.Error("failed to unmarshal embedding response", slog.Any("err", err))
		return
	}
	// A response counts as usable only when the caller actually received
	// at least one vector; an empty or otherwise incomplete success body
	// must not enable estimate-based billing.
	rw.usable = len(embeddingResp.Data) > 0
	if !rw.usable {
		return
	}
	if embeddingResp.Usage.TotalTokens == 0 && embeddingResp.Usage.PromptTokens == 0 {
		// no usage info in response, leave counter to tokenizer fallback
		return
	}
	rw.tokenCounter.Embedding(embeddingResp.Usage)
}

// EmbeddingUsable reports whether the caller received a usable embedding
// payload: a parsed response must carry at least one vector, and a truncated
// capture must open a non-empty data array within the bounded prefix. Empty
// bodies, unparseable prefixes, and responses without any data report false.
func (rw *ResponseWriterWrapperEmbedding) EmbeddingUsable() bool {
	if rw == nil {
		return false
	}
	return rw.usable
}

// capturedPrefix returns up to maxUsablePrefixBytes of the captured response,
// decompressing gzip bodies on the fly. Truncated captures cannot be parsed
// as JSON, so the usability decision falls back to this bounded scan.
func (rw *ResponseWriterWrapperEmbedding) capturedPrefix() []byte {
	data := rw.capture.Bytes()
	if gr, err := gzip.NewReader(bytes.NewReader(data)); err == nil {
		prefix := make([]byte, maxUsablePrefixBytes)
		n, _ := io.ReadFull(gr, prefix)
		_ = gr.Close()
		return prefix[:n]
	}
	if len(data) > maxUsablePrefixBytes {
		return data[:maxUsablePrefixBytes]
	}
	return data
}

// prefixShowsNonEmptyData reports whether the response prefix opens a
// non-empty "data" array, proving the caller received vectors even when the
// full body was not retained.
func prefixShowsNonEmptyData(prefix []byte) bool {
	i := bytes.Index(prefix, []byte(`"data"`))
	if i < 0 {
		return false
	}
	rest := trimJSONSpace(prefix[i+len(`"data"`):])
	if len(rest) == 0 || rest[0] != ':' {
		return false
	}
	rest = trimJSONSpace(rest[1:])
	if len(rest) == 0 || rest[0] != '[' {
		return false
	}
	rest = trimJSONSpace(rest[1:])
	return len(rest) > 0 && rest[0] != ']'
}

func trimJSONSpace(b []byte) []byte {
	for len(b) > 0 {
		switch b[0] {
		case ' ', '\t', '\r', '\n':
			b = b[1:]
		default:
			return b
		}
	}
	return b
}

func (rw *ResponseWriterWrapperEmbedding) captureData(data []byte) {
	if rw == nil || rw.truncated || rw.captureLimit <= 0 || len(data) == 0 {
		return
	}
	remaining := rw.captureLimit - rw.capture.Len()
	if remaining <= 0 {
		rw.truncated = true
		return
	}
	if len(data) > remaining {
		rw.capture.Write(data[:remaining])
		rw.truncated = true
		return
	}
	rw.capture.Write(data)
}

func (rw *ResponseWriterWrapperEmbedding) StatusCode() int {
	if rw == nil || rw.statusCode == 0 {
		return http.StatusOK
	}
	return rw.statusCode
}
