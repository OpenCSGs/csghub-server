package wrapper

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/component/adapter/vision"
	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
)

// visionMaxUpstreamBytes bounds the upstream body a vision response buffers
// before Finalize runs. The SAM image already caps its own output at 32MB, so
// this only guards a misconfigured or non-conforming upstream; the reverse
// proxy writes to Vision.Write, and a body past the cap is drained without
// being buffered.
//
// It is a var only so tests can lower it; production code must not change it.
var visionMaxUpstreamBytes = 32 << 20 // 32MB

// visionBodyLimit is the write-boundary cap: raw_response needs the stricter
// limit because the whole body is echoed into raw_result.
func visionBodyLimit(opts *vision.ResponseOptions) int {
	if opts != nil && opts.RawResponse {
		return visionMaxRawResultBytes
	}
	return visionMaxUpstreamBytes
}

// Vision buffers the upstream vision runtime response, then normalizes it into
// the AIGateway vision response shape in Finalize. Upstream error responses
// (status >= 400) are passed through unchanged.
//
// Finalize order is fixed: overflow check -> upstream error passthrough ->
// raw_result limit check -> TransformResponse -> counter -> serialize. The
// overflow check comes first because a capped buffer must not be forwarded as a
// truncated body. The limit check runs before the transform so a body that is
// going to be rejected is not parsed first, and before the counter so a
// rejected response is not metered.
type Vision struct {
	internalWritter gin.ResponseWriter
	opts            *vision.ResponseOptions
	buffer          bytes.Buffer
	statusCode      int
	contentType     string
	headerWritten   bool
	// maxBytes caps the buffered upstream body; received counts every byte the
	// proxy wrote, including the part discarded after overflow.
	maxBytes int
	received int
	overflow bool
	// transform normalizes the upstream body and records usage on the counter.
	// It is set by the per-task constructors so Finalize stays task-agnostic.
	transform func(body []byte) (any, error)
}

// NewVisionDetection builds the response writer for /v1/detections.
func NewVisionDetection(
	w gin.ResponseWriter,
	adapter vision.DetectionAdapter,
	counter *token.VisionUsageCounter,
	opts *vision.ResponseOptions,
) *Vision {
	return &Vision{
		internalWritter: w,
		opts:            opts,
		statusCode:      http.StatusOK,
		maxBytes:        visionBodyLimit(opts),
		transform: func(body []byte) (any, error) {
			resp, err := adapter.TransformResponse(body, opts)
			if err != nil {
				return nil, err
			}
			if counter != nil {
				counter.DetectionResponse(resp)
			}
			return resp, nil
		},
	}
}

// NewVisionSegmentation builds the response writer for /v1/segmentations.
func NewVisionSegmentation(
	w gin.ResponseWriter,
	adapter vision.SegmentationAdapter,
	counter *token.VisionUsageCounter,
	opts *vision.ResponseOptions,
) *Vision {
	return &Vision{
		internalWritter: w,
		opts:            opts,
		statusCode:      http.StatusOK,
		maxBytes:        visionBodyLimit(opts),
		transform: func(body []byte) (any, error) {
			resp, err := adapter.TransformResponse(body, opts)
			if err != nil {
				return nil, err
			}
			if counter != nil {
				counter.SegmentationResponse(resp)
			}
			return resp, nil
		},
	}
}

func (w *Vision) Header() http.Header {
	return w.internalWritter.Header()
}

func (w *Vision) WriteHeader(statusCode int) {
	w.statusCode = statusCode
	w.contentType = w.internalWritter.Header().Get("Content-Type")
}

func (w *Vision) Write(data []byte) (int, error) {
	w.received += len(data)
	if w.maxBytes > 0 && w.received > w.maxBytes {
		// Drain instead of returning an error: aborting the copy would surface
		// as a proxy failure (502), while Finalize can render the precise
		// limit error the client needs.
		w.overflow = true
		return len(data), nil
	}
	return w.buffer.Write(data)
}

func (w *Vision) Finalize() error {
	if w.headerWritten {
		return nil
	}
	w.headerWritten = true

	// Check overflow before the passthrough branch: forwarding a capped buffer
	// would send a truncated upstream error body.
	if w.overflow {
		if w.opts != nil && w.opts.RawResponse {
			w.statusCode = http.StatusBadRequest
			return w.writeError(types.Error{
				Code:    types.ErrCodeRawResponseTooLarge,
				Message: fmt.Sprintf("raw response is %d bytes, which exceeds the %d byte limit; disable raw_response", w.received, w.maxBytes),
				Param:   "raw_response",
				Type:    types.ErrTypeInvalidRequest,
			})
		}
		w.statusCode = http.StatusBadGateway
		return w.writeError(types.Error{
			Code:    types.ErrCodeUpstreamResponse,
			Message: fmt.Sprintf("upstream response is %d bytes, which exceeds the %d byte limit", w.received, w.maxBytes),
			Type:    types.ErrTypeServer,
		})
	}

	body := w.buffer.Bytes()
	if w.statusCode >= http.StatusBadRequest {
		// Pass upstream errors through unchanged.
		h := w.internalWritter.Header()
		if w.contentType != "" {
			h.Set("Content-Type", w.contentType)
		}
		h.Set("Content-Length", strconv.Itoa(len(body)))
		w.internalWritter.WriteHeader(w.statusCode)
		_, err := w.internalWritter.Write(body)
		return err
	}

	if e := checkRawResult(body, w.opts != nil && w.opts.RawResponse, visionMaxRawResultBytes); e != nil {
		w.statusCode = http.StatusBadRequest
		return w.writeError(types.Error{
			Code:    types.ErrCodeRawResponseTooLarge,
			Message: fmt.Sprintf("raw response is %d bytes, which exceeds the %d byte limit; disable raw_response", e.Actual, e.Limit),
			Param:   "raw_response",
			Type:    types.ErrTypeInvalidRequest,
		})
	}

	resp, err := w.transform(body)
	if err != nil {
		w.statusCode = http.StatusInternalServerError
		return w.writeError(types.Error{
			Code:    types.ErrCodeUpstreamResponse,
			Message: err.Error(),
			Type:    types.ErrTypeServer,
		})
	}

	out, err := json.Marshal(resp)
	if err != nil {
		w.statusCode = http.StatusInternalServerError
		return w.writeError(types.Error{
			Code:    types.ErrCodeInternal,
			Message: err.Error(),
			Type:    types.ErrTypeServer,
		})
	}

	h := w.internalWritter.Header()
	h.Set("Content-Type", "application/json")
	h.Del("Content-Encoding")
	h.Set("Content-Length", strconv.Itoa(len(out)))
	w.internalWritter.WriteHeader(w.statusCode)
	_, err = w.internalWritter.Write(out)
	return err
}

// writeError renders a gateway-owned error body. Upstream headers copied by the
// reverse proxy may still carry Content-Length/Content-Encoding, which would
// truncate or corrupt this small JSON body, so both are removed first.
func (w *Vision) writeError(apiErr types.Error) error {
	h := w.internalWritter.Header()
	h.Del("Content-Length")
	h.Del("Content-Encoding")
	h.Set("Content-Type", "application/json")
	w.internalWritter.WriteHeader(w.statusCode)
	return json.NewEncoder(w.internalWritter).Encode(gin.H{"error": apiErr})
}

func (w *Vision) StatusCode() int {
	if w == nil || w.statusCode == 0 {
		return http.StatusOK
	}
	return w.statusCode
}
