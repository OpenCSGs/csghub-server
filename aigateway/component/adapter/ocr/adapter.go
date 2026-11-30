package ocr

import (
	"errors"

	"opencsg.com/csghub-server/aigateway/types"
)

var (
	ErrUnsupportedOption = errors.New("unsupported OCR option")
	// ErrEmptyFile marks an empty upload as invalid client input. Adapters that
	// return it make the handler answer 400 instead of 500. PaddleX and
	// PaddleX-VL keep returning a plain error so their historical 500 stays.
	ErrEmptyFile = errors.New("OCR input file is empty")
)

// PaddleX fileType values for the upstream serving contract.
const (
	FileTypePDF   = 0
	FileTypeImage = 1
)

// UpstreamInput carries everything an adapter needs to build the upstream
// OCR runtime request body.
type UpstreamInput struct {
	FileBytes                 []byte
	FileType                  int
	UseDocOrientationClassify *bool
	UseDocUnwarping           *bool
	UseTextlineOrientation    *bool
	Visualize                 bool
	ReturnMarkdownImages      bool
	// Lang is the comma-separated OCR language list. The value domain belongs
	// to each adapter: EasyOCR uses it, PaddleX / PaddleX-VL ignore it.
	Lang string
}

// ResponseOptions controls how the upstream response is normalized.
type ResponseOptions struct {
	ModelID     string
	RawResponse bool
	ReturnImage bool
}

// Adapter transforms AIGateway OCR requests to an upstream OCR runtime
// protocol and normalizes its responses.
type Adapter interface {
	Name() string
	CanHandle(model *types.Model) bool
	SupportsFileType(fileType int) bool
	// EndpointPath is the upstream OCR route path, default "/ocr".
	EndpointPath(model *types.Model) string
	BuildUpstreamRequest(in *UpstreamInput) ([]byte, string, error)
	TransformResponse(respBody []byte, opts *ResponseOptions) (*types.OCRResponse, error)
}

type Registry struct {
	adapters []Adapter
}

func NewRegistry() *Registry {
	return &Registry{
		adapters: []Adapter{
			// EasyOCR must stay ahead of PaddleX: PaddleXAdapter.CanHandle
			// returns true for any Provider == "opencsg" model.
			NewEasyOCRAdapter(),
			NewPaddleXVLAdapter(),
			NewPaddleXAdapter(),
		},
	}
}

func (r *Registry) GetAdapter(model *types.Model) Adapter {
	if model == nil {
		return nil
	}
	for _, adapter := range r.adapters {
		if adapter.CanHandle(model) {
			return adapter
		}
	}
	return nil
}
