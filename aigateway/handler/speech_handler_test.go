package handler

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/rpc"
	commontypes "opencsg.com/csghub-server/common/types"
)

// TestSpeechPipelineHandler_ExecuteSensitiveGate verifies that the speech
// prompt check honors the model-level sensitive-check enrollment and that the
// request still reaches the upstream when the check is disabled.
func TestSpeechPipelineHandler_ExecuteSensitiveGate(t *testing.T) {
	newMeta := func() *types.RequestMetadata {
		return &types.RequestMetadata{
			Model:    "tts-model",
			Task:     "speech",
			TenantID: "testuuid",
			ParsedBody: &speechParsedBody{Req: &types.SpeechRequest{
				Model: "tts-model",
				Input: "hello",
			}},
		}
	}
	newModel := func(enrolled bool) *types.Model {
		return &types.Model{
			BaseModel:         types.BaseModel{ID: "tts-model", Task: string(commontypes.TextToSpeech)},
			ExternalModelInfo: types.ExternalModelInfo{NeedSensitiveCheck: enrolled},
		}
	}
	newRequest := func() *http.Request {
		return &http.Request{
			Method: http.MethodPost,
			URL:    &url.URL{Path: "/v1/audio/speech"},
			Header: http.Header{},
			Body:   http.NoBody,
		}
	}

	t.Run("model with sensitive check disabled skips moderation", func(t *testing.T) {
		tester, c, w := setupTest(t)
		pipeline := &speechPipelineHandler{handler: tester.handler}
		// A disabled model must not even query the whitelist store.
		tester.mocks.whitelistRule.ExpectedCalls = nil

		var upstreamHits int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&upstreamHits, 1)
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"boom"}`))
		}))
		defer upstream.Close()

		c.Request = newRequest()
		p := &types.RequestPlan{ModelTarget: &types.ModelTarget{
			Model:     newModel(false),
			Upstream:  commontypes.UpstreamConfig{Provider: "test-provider"},
			Target:    upstream.URL,
			ModelName: "tts-model",
		}}

		err := pipeline.Execute(c, newMeta(), p)
		assert.NoError(t, err)
		assert.Equal(t, int32(1), atomic.LoadInt32(&upstreamHits))
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		tester.mocks.moderationComp.AssertNotCalled(t, "CheckImagePrompts", mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("enrolled model blocks a sensitive prompt before the upstream call", func(t *testing.T) {
		tester, c, w := setupTest(t)
		pipeline := &speechPipelineHandler{handler: tester.handler}
		tester.mocks.whitelistRule.ExpectedCalls = nil
		tester.mocks.whitelistRule.EXPECT().
			ListBySensitiveCheckTargets(mock.Anything, []string{"tts-model", "test-provider"}, "tts-model").
			Return(nil, nil).Once()
		tester.mocks.moderationComp.EXPECT().
			CheckImagePrompts(mock.Anything, "hello", "testuuid").
			Return(&rpc.CheckResult{IsSensitive: true, Reason: "blocked"}, nil).Once()

		var upstreamHits int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&upstreamHits, 1)
			w.WriteHeader(http.StatusOK)
		}))
		defer upstream.Close()

		c.Request = newRequest()
		p := &types.RequestPlan{ModelTarget: &types.ModelTarget{
			Model:     newModel(true),
			Upstream:  commontypes.UpstreamConfig{Provider: "test-provider"},
			Target:    upstream.URL,
			ModelName: "tts-model",
		}}

		err := pipeline.Execute(c, newMeta(), p)
		assert.NoError(t, err)
		assert.Equal(t, int32(0), atomic.LoadInt32(&upstreamHits))
		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), types.ErrCodeContentPolicyViolation)
	})
}
