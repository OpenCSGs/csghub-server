package protocol

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
)

// TestResolveRoutingRealtime covers the self-contained realtime protocol: it
// is served natively by realtime upstreams and rejected (disabled) for
// upstreams that speak any other protocol — there are no realtime adapters.
func TestResolveRoutingRealtime(t *testing.T) {
	tests := []struct {
		name           string
		clientProtocol types.Protocol
		target         RoutingTarget
		wantMode       ExecutionMode
		wantURL        string
		wantReason     string
	}{
		{
			name:           "realtime to wss realtime URL",
			clientProtocol: types.ProtocolRealtime,
			target:         RoutingTarget{Target: "wss://dashscope.aliyuncs.com/api-ws/v1/realtime"},
			wantMode:       ModeNative,
			wantURL:        "wss://dashscope.aliyuncs.com/api-ws/v1/realtime",
			wantReason:     "protocol_match",
		},
		{
			name:           "realtime to https realtime URL",
			clientProtocol: types.ProtocolRealtime,
			target:         RoutingTarget{Target: "https://api.openai.com/v1/realtime"},
			wantMode:       ModeNative,
			wantURL:        "https://api.openai.com/v1/realtime",
			wantReason:     "protocol_match",
		},
		{
			name:           "realtime to undeclared external upstream is rejected",
			clientProtocol: types.ProtocolRealtime,
			target:         RoutingTarget{Target: "https://relay.example.internal/ws"},
			wantMode:       ModeDisabled,
		},
		{
			name:           "chat to declared realtime upstream with non-inferable URL is rejected",
			clientProtocol: types.ProtocolChat,
			target: RoutingTarget{
				Target:             "https://api.example.internal/v1",
				SupportedEndpoints: map[commontypes.ApiFormat]string{commontypes.ApiFormatRealtime: ""},
			},
			wantMode: ModeDisabled,
		},
		{
			name:           "realtime to declared chat upstream is disabled",
			clientProtocol: types.ProtocolRealtime,
			target: RoutingTarget{
				Target:             "https://example.com/v1/chat/completions",
				SupportedEndpoints: map[commontypes.ApiFormat]string{commontypes.ApiFormatChat: ""},
			},
			wantMode: ModeDisabled,
		},
		{
			name:           "chat to declared realtime upstream is disabled",
			clientProtocol: types.ProtocolChat,
			target: RoutingTarget{
				Target:             "wss://example.com/v1/realtime",
				SupportedEndpoints: map[commontypes.ApiFormat]string{commontypes.ApiFormatRealtime: ""},
			},
			wantMode: ModeDisabled,
		},
		{
			name:           "realtime base URL with declared realtime endpoint appends path",
			clientProtocol: types.ProtocolRealtime,
			target: RoutingTarget{
				Target:             "wss://gateway.example.internal",
				SupportedEndpoints: map[commontypes.ApiFormat]string{commontypes.ApiFormatRealtime: ""},
			},
			wantMode:   ModeNative,
			wantURL:    "wss://gateway.example.internal/v1/realtime",
			wantReason: "declared_format_match",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			decision, err := ResolveRouting(tt.clientProtocol, tt.target)
			require.NoError(t, err)
			assert.Equal(t, tt.wantMode, decision.Mode)
			if tt.wantURL != "" {
				assert.Equal(t, tt.wantURL, decision.BackendURL)
			}
			if tt.wantReason != "" {
				assert.Equal(t, tt.wantReason, decision.Reason)
			}
			if tt.wantMode == ModeNative {
				assert.Equal(t, types.ProtocolRealtime, decision.UpstreamProtocol)
			}
		})
	}
}

// TestDetectUpstreamProtocolRealtime verifies URL inference for realtime
// endpoints and the explicit metadata override.
func TestDetectUpstreamProtocolRealtime(t *testing.T) {
	assert.Equal(t, types.ProtocolRealtime,
		DetectUpstreamProtocol(RoutingTarget{Target: "wss://host/api-ws/v1/realtime"}))
	assert.Equal(t, types.ProtocolRealtime,
		DetectUpstreamProtocol(RoutingTarget{Target: "https://host/v1/realtime"}))
	assert.Equal(t, types.ProtocolRealtime,
		DetectUpstreamProtocol(RoutingTarget{ProtocolOverride: "realtime"}))
}
