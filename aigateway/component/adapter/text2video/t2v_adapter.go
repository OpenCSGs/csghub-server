package text2video

import (
	"context"
	"mime/multipart"
	"net/url"

	"opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
)

type Capabilities struct {
	SupportsCreate                  bool
	SupportsSeedanceOptions         bool
	SupportsImageReference          bool
	SupportsMultipartInputReference bool
	SupportsAudioReference          bool
	RequiresAudioReference          bool
	MaxAudioReferences              int
	SupportsJSONFileID              bool
	SupportsJSONImageURL            bool
	SupportsDirectContentStreaming  bool
}

type CreateRequestInput struct {
	Request          types.VideoGenerationRequest
	Multipart        *multipart.Form
	IsMultipart      bool
	UpstreamMetadata *commontypes.UpstreamMetadata
}

type T2VAdapter interface {
	Name() string
	CanHandle(model *types.Model) bool
	Capabilities(model *types.Model) Capabilities
	BuildCreateRequest(ctx context.Context, model *types.Model, input CreateRequestInput) (*ProviderRequest, error)
	ParseCreateResponse(ctx context.Context, body []byte) (*ProviderResponse, error)
	BuildRetrieveRequest(ctx context.Context, model *types.Model, providerResourceID string, providerMetadata map[string]any) (*ProviderRequest, error)
	ParseRetrieveResponse(ctx context.Context, body []byte) (*ProviderResponse, error)
	BuildContentRequest(ctx context.Context, model *types.Model, providerResourceID string, providerMetadata map[string]any) (*ProviderRequest, error)
	ParseContentResponse(ctx context.Context, body []byte) (*ContentResponse, error)
}

type ProviderRequest struct {
	Method      string
	Path        string
	Query       url.Values
	Body        []byte
	ContentType string
	// ContainsInlineMedia identifies requests whose exchange must bypass HTTP archiving.
	ContainsInlineMedia bool
	// BilledSize and BilledSeconds are the output spec the provider generates
	// when the caller left size or seconds to the adapter's defaults; metering
	// must record them instead of the empty request values.
	BilledSize    string
	BilledSeconds int64
	InputMedia    *types.InputMediaCounts
}

type ProviderResponse struct {
	Video            *types.VideoObject
	ProviderMetadata map[string]any
}

type ContentResponse struct {
	DownloadURL      string
	ProviderMetadata map[string]any
}

type Registry struct {
	adapters []T2VAdapter
}

func NewRegistry() *Registry {
	return &Registry{
		adapters: []T2VAdapter{
			NewMiniMaxAdapter(),
			NewSeedanceAdapter(),
			NewLongCatAdapter(),
			NewLightX2VAdapter(),
			NewSGLangDiffusionAdapter(),
			NewOpenAICompatibleAdapter(),
		},
	}
}

func (r *Registry) GetAdapter(model *types.Model) T2VAdapter {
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
