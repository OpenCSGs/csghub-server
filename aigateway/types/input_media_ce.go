//go:build !ee && !saas

package types

import (
	"context"
	"encoding/json"

	commontypes "opencsg.com/csghub-server/common/types"
)

func WithChatInputMedia(ctx context.Context, _ commontypes.UpstreamConfig, _ json.RawMessage) context.Context {
	return ctx
}

func WithBillableInputMedia(ctx context.Context, _ commontypes.UpstreamConfig, _ InputMediaCounts) context.Context {
	return ctx
}

func WithResponsesInputMedia(ctx context.Context, _ commontypes.UpstreamConfig, _ json.RawMessage) context.Context {
	return ctx
}

func WithMessagesInputMedia(ctx context.Context, _ commontypes.UpstreamConfig, _ *AnthropicMessagesRequest) context.Context {
	return ctx
}

func BillableInputMediaFromContext(context.Context) InputMediaCounts {
	return InputMediaCounts{}
}

func WithGenerationInputMedia(ctx context.Context, _ InputMediaCounts) context.Context {
	return ctx
}

func ApplyUpstreamGenerationInputMedia(extra string, _ map[string]any) (string, error) {
	return extra, nil
}
