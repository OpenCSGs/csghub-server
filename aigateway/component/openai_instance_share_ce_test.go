//go:build !ee && !saas

package component

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/store/database"
	commontypes "opencsg.com/csghub-server/common/types"
)

type ceCachedLLMConfigStore struct {
	database.LLMConfigStore
	*inferenceTestStore
}

func TestOpenAIComponent_GetModelByID_SharedPrivateEndpoint_CEDenied(t *testing.T) {
	mockLLMStore := mockdb.NewMockLLMConfigStore(t)
	comp := &openaiComponentImpl{
		extllmStore: mockLLMStore,
	}

	caller := &commontypes.GatewayWhitelistCaller{NsUUID: "grantee-uuid", NamespaceUUID: "grantee-uuid"}
	mockLLMStore.EXPECT().GetByModelNameForCaller(mock.Anything, "alice/private-model:2n9c", caller).Return(&database.LLMConfig{
		ID:        1,
		ModelName: "alice/private-model:2n9c",
		Enabled:   true,
		Upstreams: []database.Upstream{
			{
				ID:        1,
				Source:    commontypes.UpstreamSourceCSGHubDeploy,
				URL:       "http://internal-endpoint/v1",
				Enabled:   true,
				ModelName: "alice/private-model",
				Metadata: &commontypes.UpstreamMetadata{
					InternalModelInfo: &commontypes.InternalModelInfo{
						CSGHubModelID:  "alice/private-model",
						OwnerUUID:      "owner-uuid",
						OwnerType:      string(database.UserNamespace),
						SvcType:        commontypes.InferenceType,
						SourceDeployID: 77,
						SecureLevel:    commontypes.EndpointPrivate,
					},
				},
			},
		},
	}, nil).Once()

	model, err := comp.GetModelByID(context.Background(), &types.GetModelByIDReq{
		Caller:  caller,
		ModelID: "alice/private-model:2n9c",
	})
	require.NoError(t, err)
	assert.Nil(t, model)

	// With inference model cache attached, CE still denies non-owner callers while allowing the owner.
	cacheStore := &inferenceTestStore{}
	cacheStore.cfg.Store(&database.LLMConfig{
		ID:        1,
		ModelName: "alice/private-model:2n9c",
		Enabled:   true,
		Upstreams: []database.Upstream{
			{
				ID:        1,
				Source:    commontypes.UpstreamSourceCSGHubDeploy,
				URL:       "http://internal-endpoint/v1",
				Enabled:   true,
				ModelName: "alice/private-model",
				Metadata: &commontypes.UpstreamMetadata{
					InternalModelInfo: &commontypes.InternalModelInfo{
						CSGHubModelID:  "alice/private-model",
						OwnerUUID:      "owner-uuid",
						OwnerType:      string(database.UserNamespace),
						SvcType:        commontypes.InferenceType,
						SourceDeployID: 77,
						SecureLevel:    commontypes.EndpointPrivate,
					},
				},
			},
		},
	})
	cachedComp := &openaiComponentImpl{
		extllmStore: &ceCachedLLMConfigStore{
			LLMConfigStore:     mockLLMStore,
			inferenceTestStore: cacheStore,
		},
	}
	cachedComp.StartInferenceModelCache(time.Minute, &inferenceTestAvailability{})
	t.Cleanup(cachedComp.StopInferenceModelCache)

	model, err = cachedComp.GetModelByID(context.Background(), &types.GetModelByIDReq{
		Caller:  caller,
		ModelID: "alice/private-model:2n9c",
	})
	require.NoError(t, err)
	assert.Nil(t, model)

	ownerModel, err := cachedComp.GetModelByID(context.Background(), &types.GetModelByIDReq{
		Caller:  &commontypes.GatewayWhitelistCaller{NsUUID: "owner-uuid", NamespaceUUID: "owner-uuid"},
		ModelID: "alice/private-model:2n9c",
	})
	require.NoError(t, err)
	require.NotNil(t, ownerModel)
}
