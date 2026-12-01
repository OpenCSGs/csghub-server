package trace

import (
	"testing"

	"github.com/grafana/sigil-sdk/go/sigil"
	"github.com/stretchr/testify/require"

	aigatewaytypes "opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
)

func TestCaptureForKeepsEdgeRequestsMetadataOnly(t *testing.T) {
	tracer := &sigilTracer{contentCapture: sigil.ContentCaptureModeFull}
	require.Equal(t, sigil.ContentCaptureModeMetadataOnly,
		tracer.captureFor(aigatewaytypes.GenerationStart{Provider: commontypes.EdgeServingProvider}))
	require.Equal(t, sigil.ContentCaptureModeFull,
		tracer.captureFor(aigatewaytypes.GenerationStart{Provider: "openai"}))
}
