package upstream

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockupstream "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/aigateway/component/upstream"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/aigateway/component/router"
	aigatewaytypes "opencsg.com/csghub-server/aigateway/types"
	"opencsg.com/csghub-server/builder/store/database"
	commontypes "opencsg.com/csghub-server/common/types"
)

func newSyncComponent(t *testing.T) (
	*aiGatewayUpstreamSyncComponentImpl,
	*mockdb.MockDeployTaskStore,
	*mockdb.MockUpstreamStore,
	*mockdb.MockLLMConfigStore,
	*mockupstream.MockModelIDBuilder,
) {
	t.Helper()
	mockDeploy := mockdb.NewMockDeployTaskStore(t)
	mockUpstream := mockdb.NewMockUpstreamStore(t)
	mockLLMConfig := mockdb.NewMockLLMConfigStore(t)
	mockModelID := mockupstream.NewMockModelIDBuilder(t)

	comp := NewAIGatewayUpstreamSyncComponent(AIGatewayUpstreamSyncComponentConfig{
		DeployStore:    mockDeploy,
		UpstreamStore:  mockUpstream,
		LLMConfigStore: mockLLMConfig,
		// ClusterStore is nil — sync falls back to using deploy.Endpoint directly.
		ModelIDBuilder: mockModelID,
	}).(*aiGatewayUpstreamSyncComponentImpl)

	return comp, mockDeploy, mockUpstream, mockLLMConfig, mockModelID
}

// testInfo builds a DeployUpstreamInfo for use in tests.
func testInfo(deployID int64, repoPath, svcName string) *commontypes.DeployUpstreamInfo {
	return &commontypes.DeployUpstreamInfo{
		DeployID:         deployID,
		RepoPath:         repoPath,
		RepoName:         repoPath,
		DeployType:       commontypes.InferenceType,
		Provider:         commontypes.ProviderTypeInference,
		Endpoint:         "http://internal:8080/v1",
		ClusterID:        "cluster-1",
		SvcName:          svcName,
		ImageID:          "img-" + svcName,
		RuntimeFramework: "vllm",
		UserUUID:         "user-uuid-1",
		OwnerUsername:    "user1",
		OwnerNamespace:   "user1",
		OwnerType:        string(database.UserNamespace),
		CreatedAt:        1700000000,
		// LegacyModelID matches the public ID format: {repoPath}:{base36(deployID)}
		LegacyModelID: repoPath + ":" + strconv.FormatInt(deployID, 36),
	}
}

// =====================================================================
// Comment 3: existing upstream + valid llm_config → reuse, update in place
// =====================================================================

func TestSyncRunningDeploy_ExistingUpstreamWithValidLLMConfig_ReusesLLMConfigID(t *testing.T) {
	comp, _, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
	ctx := context.TODO()
	info := testInfo(100, "ns/model-a", "svc-100")

	// Step 1: upstream already exists.
	existing := &database.Upstream{
		ID:          999,
		LLMConfigID: 42,
		Source:      commontypes.UpstreamSourceCSGHubDeploy,
		SourceID:    100,
		Enabled:     true,
	}
	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(100)).Return(existing, nil)

	// llm_config still exists → reuse, no GetByModelName or Create expected.
	mockLLMConfig.EXPECT().GetByID(ctx, int64(42)).Return(&database.LLMConfig{ID: 42, ModelName: info.LegacyModelID}, nil)

	// Update the upstream in place, keeping LLMConfigID=42.
	mockUpstream.EXPECT().Update(ctx, mock.MatchedBy(func(u *database.Upstream) bool {
		return u.ID == 999 &&
			u.LLMConfigID == 42 &&
			u.Enabled &&
			u.URL == "http://internal:8080/v1" &&
			u.ModelName == "ns/model-a" &&
			u.Provider == commontypes.ProviderTypeInference &&
			u.Metadata != nil &&
			u.Metadata.InternalModelInfo != nil &&
			u.Metadata.InternalModelInfo.CSGHubModelID == "ns/model-a" &&
			u.Metadata.InternalModelInfo.SourceDeployID == 100
	})).Return(nil)

	err := comp.SyncRunningDeploy(ctx, info)
	require.NoError(t, err)
}

// =====================================================================
// Re-sync must preserve admin-configured metadata (ResponsesChatAdapter,
// Protocol) on an existing csghub upstream — only sync-owned fields
// (InternalModelInfo) are rebuilt.
// =====================================================================
func TestSyncRunningDeploy_ExistingUpstream_PreservesAdminConfiguredMetadata(t *testing.T) {
	comp, _, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
	ctx := context.TODO()
	info := testInfo(100, "ns/model-a", "svc-100")

	adapter := &commontypes.ResponsesChatAdapter{
		ReasoningRequest: &commontypes.ReasoningRequestConfig{
			Enabled:     true,
			EffortField: "reasoning_effort",
		},
	}
	existing := &database.Upstream{
		ID:          999,
		LLMConfigID: 42,
		Source:      commontypes.UpstreamSourceCSGHubDeploy,
		SourceID:    100,
		Enabled:     true,
		Metadata: &commontypes.UpstreamMetadata{
			ResponsesChatAdapter:       adapter,
			Protocol:                   "responses",
			InputMediaBilledSeparately: true,
		},
	}
	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(100)).Return(existing, nil)
	mockLLMConfig.EXPECT().GetByID(ctx, int64(42)).Return(&database.LLMConfig{ID: 42, ModelName: info.LegacyModelID}, nil)

	mockUpstream.EXPECT().Update(ctx, mock.MatchedBy(func(u *database.Upstream) bool {
		if u.Metadata == nil || u.Metadata.InternalModelInfo == nil {
			return false
		}
		// Sync-owned field rebuilt from current deploy info.
		if u.Metadata.InternalModelInfo.CSGHubModelID != "ns/model-a" ||
			u.Metadata.InternalModelInfo.SourceDeployID != 100 {
			return false
		}
		// Admin-configured fields preserved across re-sync.
		return u.Metadata.ResponsesChatAdapter == adapter &&
			u.Metadata.Protocol == "responses" &&
			u.Metadata.InputMediaBilledSeparately
	})).Return(nil)

	err := comp.SyncRunningDeploy(ctx, info)
	require.NoError(t, err)
}

// =====================================================================
// Comment 3: existing upstream + deleted llm_config → delete upstream, recreate
// =====================================================================

func TestSyncRunningDeploy_ExistingUpstreamWithDeletedLLMConfig_DeletesAndRecreates(t *testing.T) {
	comp, _, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
	ctx := context.TODO()
	info := testInfo(200, "ns/model-b", "svc-200")

	// Step 1: upstream exists but its llm_config was deleted.
	existing := &database.Upstream{
		ID:          888,
		LLMConfigID: 77,
		Source:      commontypes.UpstreamSourceCSGHubDeploy,
		SourceID:    200,
	}
	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(200)).Return(existing, nil)
	mockLLMConfig.EXPECT().GetByID(ctx, int64(77)).Return(nil, nil)

	// Delete the orphaned upstream.
	mockUpstream.EXPECT().Delete(ctx, int64(888)).Return(nil)

	// Step 2: find or create llm_config.
	mockLLMConfig.EXPECT().GetByModelName(ctx, info.LegacyModelID).Return(nil, nil)
	mockLLMConfig.EXPECT().Create(ctx, mock.MatchedBy(func(c database.LLMConfig) bool {
		return c.ModelName == info.LegacyModelID &&
			c.Type == database.LLMTypeAigatewayExternal &&
			!c.NeedSensitiveCheck
	})).Return(&database.LLMConfig{ID: 99}, nil)

	// Upsert new upstream.
	mockUpstream.EXPECT().UpsertInternalDeployTarget(ctx, mock.MatchedBy(func(u *database.Upstream) bool {
		return u.SourceID == 200 && u.LLMConfigID == 99
	})).Return(nil)

	err := comp.SyncRunningDeploy(ctx, info)
	require.NoError(t, err)
}

// =====================================================================
// No existing upstream → find/create llm_config, upsert
// =====================================================================

func TestSyncRunningDeploy_NoExistingUpstream_CreateNewLLMConfigAndUpstream(t *testing.T) {
	comp, _, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
	ctx := context.TODO()
	info := testInfo(100, "ns/model-a", "svc-100")

	// Step 1: no upstream exists.
	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(100)).Return(nil, nil)

	// Step 2: llm_config does not exist → create.
	mockLLMConfig.EXPECT().GetByModelName(ctx, info.LegacyModelID).Return(nil, nil)
	mockLLMConfig.EXPECT().Create(ctx, mock.MatchedBy(func(c database.LLMConfig) bool {
		return c.ModelName == info.LegacyModelID &&
			c.Type == database.LLMTypeAigatewayExternal &&
			c.RoutingPolicy == router.DefaultRoutingPolicy(commontypes.RoutingPolicy{}) &&
			!c.NeedSensitiveCheck
	})).Return(&database.LLMConfig{ID: 42}, nil)

	// Upsert upstream.
	mockUpstream.EXPECT().UpsertInternalDeployTarget(ctx, mock.MatchedBy(func(u *database.Upstream) bool {
		return u.Source == commontypes.UpstreamSourceCSGHubDeploy &&
			u.SourceID == 100 &&
			u.LLMConfigID == 42 &&
			u.URL == "http://internal:8080/v1" &&
			u.ModelName == "ns/model-a" &&
			u.Provider == commontypes.ProviderTypeInference &&
			u.Metadata != nil &&
			u.Metadata.InternalModelInfo != nil &&
			u.Metadata.InternalModelInfo.CSGHubModelID == "ns/model-a" &&
			u.Metadata.InternalModelInfo.LegacyModelID == info.LegacyModelID &&
			u.Metadata.InternalModelInfo.OwnerUUID == "user-uuid-1" &&
			u.Metadata.InternalModelInfo.OwnerUsername == "user1" &&
			u.Metadata.InternalModelInfo.SourceDeployID == 100
	})).Run(func(ctx context.Context, u *database.Upstream) {
		u.ID = 999
	}).Return(nil)

	err := comp.SyncRunningDeploy(ctx, info)
	require.NoError(t, err)
}

func TestSyncRunningDeploy_NoExistingUpstream_ReuseExistingLLMConfig(t *testing.T) {
	comp, _, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
	ctx := context.TODO()
	info := testInfo(200, "ns/model-b", "svc-200")

	// No upstream exists.
	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(200)).Return(nil, nil)

	// llm_config already exists — reuse it, no Create call expected.
	mockLLMConfig.EXPECT().GetByModelName(ctx, info.LegacyModelID).Return(&database.LLMConfig{ID: 77}, nil)

	mockUpstream.EXPECT().UpsertInternalDeployTarget(ctx, mock.MatchedBy(func(u *database.Upstream) bool {
		return u.LLMConfigID == 77 && u.SourceID == 200
	})).Return(nil)

	err := comp.SyncRunningDeploy(ctx, info)
	require.NoError(t, err)
}

// Verify that a newly created llm_config is always enabled, regardless of
// deploy type. The deploy is a user-owned resource — a disabled llm_config
// would make the user's own inference endpoint unreachable until an admin
// intervenes. Admins can still disable it later via the admin API.
func TestSyncRunningDeploy_NewLLMConfigEnabledByDefault(t *testing.T) {
	deployTypes := []int{
		commontypes.InferenceType,
		commontypes.ServerlessType,
	}

	for _, deployType := range deployTypes {
		t.Run(strconv.Itoa(deployType), func(t *testing.T) {
			comp, _, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
			ctx := context.TODO()
			info := testInfo(300, "ns/model-d", "svc-300")
			info.DeployType = deployType

			// No upstream exists.
			mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(300)).Return(nil, nil)

			// llm_config does not exist → create with Enabled=true.
			mockLLMConfig.EXPECT().GetByModelName(ctx, info.LegacyModelID).Return(nil, nil)
			mockLLMConfig.EXPECT().Create(ctx, mock.MatchedBy(func(c database.LLMConfig) bool {
				return c.ModelName == info.LegacyModelID &&
					c.Type == database.LLMTypeAigatewayExternal &&
					c.Enabled && // must be enabled — user-owned inference must be accessible
					!c.NeedSensitiveCheck
			})).Return(&database.LLMConfig{ID: 55}, nil)

			// Upstream should be enabled as well.
			mockUpstream.EXPECT().UpsertInternalDeployTarget(ctx, mock.MatchedBy(func(u *database.Upstream) bool {
				return u.LLMConfigID == 55 && u.SourceID == 300 && u.Enabled
			})).Return(nil)

			err := comp.SyncRunningDeploy(ctx, info)
			require.NoError(t, err)
		})
	}
}

// Verify that reusing an existing llm_config does not change its Enabled state.
// The sync should only create upstreams, not toggle llm_config.enabled.
func TestSyncRunningDeploy_DoesNotModifyExistingLLMConfigEnabled(t *testing.T) {
	comp, _, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
	ctx := context.TODO()
	info := testInfo(400, "ns/model-e", "svc-400")

	// No upstream exists.
	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(400)).Return(nil, nil)

	// An existing llm_config that an admin has already enabled — no Create
	// call should be made, and its Enabled state must not be touched.
	mockLLMConfig.EXPECT().GetByModelName(ctx, info.LegacyModelID).Return(&database.LLMConfig{
		ID:      88,
		Enabled: true,
	}, nil)

	mockUpstream.EXPECT().UpsertInternalDeployTarget(ctx, mock.MatchedBy(func(u *database.Upstream) bool {
		return u.LLMConfigID == 88 && u.SourceID == 400
	})).Return(nil)

	err := comp.SyncRunningDeploy(ctx, info)
	require.NoError(t, err)
}

func TestSyncRunningDeploy_NilInfo(t *testing.T) {
	comp, _, _, _, _ := newSyncComponent(t)
	ctx := context.TODO()

	err := comp.SyncRunningDeploy(ctx, nil)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "nil info")
}

func TestSyncRunningDeploy_GetBySourceIDError(t *testing.T) {
	comp, _, mockUpstream, _, _ := newSyncComponent(t)
	ctx := context.TODO()
	info := testInfo(500, "ns/model-x", "svc-500")

	dbErr := errors.New("connection refused")
	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(500)).Return(nil, dbErr)

	err := comp.SyncRunningDeploy(ctx, info)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "connection refused")
}

func TestSyncRunningDeploy_GetByModelNameError(t *testing.T) {
	comp, _, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
	ctx := context.TODO()
	info := testInfo(500, "ns/model-x", "svc-500")

	// No upstream exists.
	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(500)).Return(nil, nil)

	dbErr := errors.New("connection refused")
	mockLLMConfig.EXPECT().GetByModelName(ctx, info.LegacyModelID).Return(nil, dbErr)

	err := comp.SyncRunningDeploy(ctx, info)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "connection refused")
}

// Verify that the deploy's SecureLevel is persisted on the upstream's
// InternalModelInfo, both when the upstream is created and when an existing
// upstream is updated in place (e.g. after a DeployUpdate changes
// secure_level from private to public).
func TestSyncRunningDeploy_PersistsSecureLevel(t *testing.T) {
	ctx := context.TODO()

	t.Run("create path stores secure level in upstream metadata", func(t *testing.T) {
		comp, _, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
		info := testInfo(600, "ns/model-f", "svc-600")
		info.SecureLevel = commontypes.EndpointPrivate

		mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(600)).Return(nil, nil)
		mockLLMConfig.EXPECT().GetByModelName(ctx, info.LegacyModelID).Return(nil, nil)
		mockLLMConfig.EXPECT().Create(ctx, mock.Anything).Return(&database.LLMConfig{ID: 61}, nil)

		mockUpstream.EXPECT().UpsertInternalDeployTarget(ctx, mock.MatchedBy(func(u *database.Upstream) bool {
			return u.SourceID == 600 &&
				u.Metadata != nil &&
				u.Metadata.InternalModelInfo != nil &&
				u.Metadata.InternalModelInfo.SecureLevel == commontypes.EndpointPrivate
		})).Return(nil)

		err := comp.SyncRunningDeploy(ctx, info)
		require.NoError(t, err)
	})

	t.Run("update-in-place path refreshes secure level in upstream metadata", func(t *testing.T) {
		comp, _, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
		info := testInfo(100, "ns/model-a", "svc-100")
		info.SecureLevel = commontypes.EndpointPublic

		existing := &database.Upstream{
			ID:          999,
			LLMConfigID: 42,
			Source:      commontypes.UpstreamSourceCSGHubDeploy,
			SourceID:    100,
			Enabled:     true,
		}
		mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(100)).Return(existing, nil)
		mockLLMConfig.EXPECT().GetByID(ctx, int64(42)).Return(&database.LLMConfig{ID: 42, ModelName: info.LegacyModelID}, nil)

		mockUpstream.EXPECT().Update(ctx, mock.MatchedBy(func(u *database.Upstream) bool {
			return u.ID == 999 &&
				u.Metadata != nil &&
				u.Metadata.InternalModelInfo != nil &&
				u.Metadata.InternalModelInfo.SourceDeployID == 100 &&
				u.Metadata.InternalModelInfo.SecureLevel == commontypes.EndpointPublic
		})).Return(nil)

		err := comp.SyncRunningDeploy(ctx, info)
		require.NoError(t, err)
	})
}

// =====================================================================
// DisableDeployTarget / DeleteDeployTarget
// =====================================================================

func TestDisableDeployTarget_Success(t *testing.T) {
	comp, _, mockUpstream, _, _ := newSyncComponent(t)
	ctx := context.TODO()

	existing := &database.Upstream{ID: 501, Source: commontypes.UpstreamSourceCSGHubDeploy, SourceID: 500, Enabled: true}
	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(500)).Return(existing, nil)
	mockUpstream.EXPECT().Update(ctx, mock.MatchedBy(func(u *database.Upstream) bool {
		return u.ID == 501 && !u.Enabled
	})).Return(nil)

	err := comp.DisableDeployTarget(ctx, 500)
	require.NoError(t, err)
}

func TestDisableDeployTarget_NotFound(t *testing.T) {
	comp, _, mockUpstream, _, _ := newSyncComponent(t)
	ctx := context.TODO()

	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(404)).Return(nil, nil)

	err := comp.DisableDeployTarget(ctx, 404)
	require.NoError(t, err, "should skip silently when upstream not found")
}

func TestDeleteDeployTarget_Success(t *testing.T) {
	comp, _, mockUpstream, _, _ := newSyncComponent(t)
	ctx := context.TODO()

	existing := &database.Upstream{ID: 601, Source: commontypes.UpstreamSourceCSGHubDeploy, SourceID: 600}
	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(600)).Return(existing, nil)
	mockUpstream.EXPECT().Delete(ctx, int64(601)).Return(nil)

	err := comp.DeleteDeployTarget(ctx, 600)
	require.NoError(t, err)
}

// After deleting the deploy's upstream, an llm_config left with zero
// upstreams is deleted as well so no unroutable orphan configs accumulate.
func TestDeleteDeployTarget_DeletesEmptyLLMConfig(t *testing.T) {
	comp, _, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
	ctx := context.TODO()

	existing := &database.Upstream{
		ID:          601,
		LLMConfigID: 42,
		Source:      commontypes.UpstreamSourceCSGHubDeploy,
		SourceID:    600,
	}
	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(600)).Return(existing, nil)
	mockUpstream.EXPECT().Delete(ctx, int64(601)).Return(nil)
	// No upstreams remain under the llm_config → delete it.
	mockUpstream.EXPECT().ListByLLMConfigID(ctx, int64(42)).Return([]*database.Upstream{}, nil)
	mockLLMConfig.EXPECT().Delete(ctx, int64(42)).Return(nil)

	err := comp.DeleteDeployTarget(ctx, 600)
	require.NoError(t, err)
}

// An llm_config that still has other upstreams (e.g. admin-attached external
// endpoints) must be kept.
func TestDeleteDeployTarget_KeepsLLMConfigWithRemainingUpstreams(t *testing.T) {
	comp, _, mockUpstream, _, _ := newSyncComponent(t)
	ctx := context.TODO()

	existing := &database.Upstream{
		ID:          601,
		LLMConfigID: 42,
		Source:      commontypes.UpstreamSourceCSGHubDeploy,
		SourceID:    600,
	}
	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(600)).Return(existing, nil)
	mockUpstream.EXPECT().Delete(ctx, int64(601)).Return(nil)
	mockUpstream.EXPECT().ListByLLMConfigID(ctx, int64(42)).Return([]*database.Upstream{
		{ID: 602, LLMConfigID: 42, Source: commontypes.UpstreamSourceExternal},
	}, nil)
	// No llmConfigStore.Delete expectation — the strict mock fails the test
	// if the llm_config is wrongly deleted.

	err := comp.DeleteDeployTarget(ctx, 600)
	require.NoError(t, err)
}

func TestDeleteDeployTarget_NotFound(t *testing.T) {
	comp, _, mockUpstream, _, _ := newSyncComponent(t)
	ctx := context.TODO()

	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(404)).Return(nil, nil)

	err := comp.DeleteDeployTarget(ctx, 404)
	require.NoError(t, err, "should skip silently when upstream not found")
}

func TestDeleteDeployTarget_ListRemainingError(t *testing.T) {
	comp, _, mockUpstream, _, _ := newSyncComponent(t)
	ctx := context.TODO()

	existing := &database.Upstream{
		ID:          601,
		LLMConfigID: 42,
		Source:      commontypes.UpstreamSourceCSGHubDeploy,
		SourceID:    600,
	}
	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(600)).Return(existing, nil)
	mockUpstream.EXPECT().Delete(ctx, int64(601)).Return(nil)
	mockUpstream.EXPECT().ListByLLMConfigID(ctx, int64(42)).Return(nil, errors.New("connection refused"))

	err := comp.DeleteDeployTarget(ctx, 600)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "connection refused")
}

func TestDeleteDeployTarget_LLMConfigDeleteError(t *testing.T) {
	comp, _, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
	ctx := context.TODO()

	existing := &database.Upstream{
		ID:          601,
		LLMConfigID: 42,
		Source:      commontypes.UpstreamSourceCSGHubDeploy,
		SourceID:    600,
	}
	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(600)).Return(existing, nil)
	mockUpstream.EXPECT().Delete(ctx, int64(601)).Return(nil)
	mockUpstream.EXPECT().ListByLLMConfigID(ctx, int64(42)).Return([]*database.Upstream{}, nil)
	mockLLMConfig.EXPECT().Delete(ctx, int64(42)).Return(errors.New("fk constraint"))

	err := comp.DeleteDeployTarget(ctx, 600)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "fk constraint")
}

// =====================================================================
// ReconcileUpstreams
// =====================================================================

func TestReconcileUpstreams_SyncsRunningAndDisablesGhosts(t *testing.T) {
	comp, mockDeploy, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
	ctx := context.TODO()

	// Two running deploys.
	runningDeploys := []database.Deploy{
		{ID: 1, SvcName: "svc-1", Endpoint: "http://svc-1:8080/v1"},
		{ID: 2, SvcName: "svc-2", Endpoint: "http://svc-2:8080/v1"},
	}
	mockDeploy.EXPECT().ListRunningDeploysByTypes(ctx, []int{commontypes.ServerlessType, commontypes.InferenceType}).Return(runningDeploys, nil)

	// SyncRunningDeploy for deploy 1: load relations → no upstream → create.
	deploy1Full := &database.Deploy{
		ID: 1, SvcName: "svc-1", Endpoint: "http://svc-1:8080/v1", Type: commontypes.InferenceType,
		Repository: &database.Repository{Path: "ns/model-1", Name: "model-1"},
		User:       &database.User{UUID: "uuid-1"},
	}
	mockDeploy.EXPECT().GetDeployByIDWithRelations(ctx, int64(1)).Return(deploy1Full, nil)
	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(1)).Return(nil, nil)
	mockLLMConfig.EXPECT().GetByModelName(ctx, "model-1:1").Return(nil, nil)
	mockLLMConfig.EXPECT().Create(ctx, mock.Anything).Return(&database.LLMConfig{ID: 11}, nil)
	mockUpstream.EXPECT().UpsertInternalDeployTarget(ctx, mock.Anything).Return(nil)

	// SyncRunningDeploy for deploy 2: load relations → no upstream → create.
	deploy2Full := &database.Deploy{
		ID: 2, SvcName: "svc-2", Endpoint: "http://svc-2:8080/v1", Type: commontypes.InferenceType,
		Repository: &database.Repository{Path: "ns/model-2", Name: "model-2"},
		User:       &database.User{UUID: "uuid-2"},
	}
	mockDeploy.EXPECT().GetDeployByIDWithRelations(ctx, int64(2)).Return(deploy2Full, nil)
	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(2)).Return(nil, nil)
	mockLLMConfig.EXPECT().GetByModelName(ctx, "model-2:2").Return(nil, nil)
	mockLLMConfig.EXPECT().Create(ctx, mock.Anything).Return(&database.LLMConfig{ID: 22}, nil)
	mockUpstream.EXPECT().UpsertInternalDeployTarget(ctx, mock.Anything).Return(nil)

	// ListEnabledBySource: upstream for deploy 1 (running), upstream for deploy 3 (ghost).
	csghubUpstreams := []*database.Upstream{
		{ID: 101, Source: commontypes.UpstreamSourceCSGHubDeploy, SourceID: 1, Enabled: true},
		{ID: 102, Source: commontypes.UpstreamSourceCSGHubDeploy, SourceID: 3, Enabled: true},
	}
	mockUpstream.EXPECT().ListEnabledBySource(ctx, commontypes.UpstreamSourceCSGHubDeploy).Return(csghubUpstreams, nil)

	// Deploy 3 is not in running set → disable.
	mockUpstream.EXPECT().Update(ctx, mock.MatchedBy(func(u *database.Upstream) bool {
		return u.ID == 102 && !u.Enabled
	})).Return(nil)

	err := comp.ReconcileUpstreams(ctx)
	require.NoError(t, err)
}

func TestReconcileUpstreams_NoGhosts(t *testing.T) {
	comp, mockDeploy, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
	ctx := context.TODO()

	runningDeploys := []database.Deploy{
		{ID: 10, SvcName: "svc-10", Endpoint: "http://svc-10:8080/v1"},
	}
	mockDeploy.EXPECT().ListRunningDeploysByTypes(ctx, []int{commontypes.ServerlessType, commontypes.InferenceType}).Return(runningDeploys, nil)

	deployFull := &database.Deploy{
		ID: 10, SvcName: "svc-10", Endpoint: "http://svc-10:8080/v1", Type: commontypes.InferenceType,
		Repository: &database.Repository{Path: "ns/m10", Name: "m10"},
		User:       &database.User{UUID: "uuid-10"},
	}
	mockDeploy.EXPECT().GetDeployByIDWithRelations(ctx, int64(10)).Return(deployFull, nil)
	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(10)).Return(nil, nil)
	mockLLMConfig.EXPECT().GetByModelName(ctx, "m10:a").Return(&database.LLMConfig{ID: 5}, nil)
	mockUpstream.EXPECT().UpsertInternalDeployTarget(ctx, mock.Anything).Return(nil)

	mockUpstream.EXPECT().ListEnabledBySource(ctx, commontypes.UpstreamSourceCSGHubDeploy).Return([]*database.Upstream{
		{ID: 201, Source: commontypes.UpstreamSourceCSGHubDeploy, SourceID: 10, Enabled: true},
	}, nil)

	err := comp.ReconcileUpstreams(ctx)
	require.NoError(t, err)
}

func TestComputeURLAndHost(t *testing.T) {
	// useClusterStore controls whether a mock cluster store is set on the
	// component. When false, the field is left as a true nil interface (not
	// a nil typed pointer) so the fallback path is exercised.
	tests := []struct {
		name            string
		endpoint        string
		appEndpoint     string
		useClusterStore bool
		wantURL         string
		wantHost        string
	}{
		{
			name:            "bare AppEndpoint, deploy endpoint with /v1 path",
			endpoint:        "http://svc.default.svc.cluster.local:8080/v1",
			appEndpoint:     "http://127.0.0.1:9099",
			useClusterStore: true,
			wantURL:         "http://127.0.0.1:9099/v1",
			wantHost:        "svc.default.svc.cluster.local",
		},
		{
			name:            "bare AppEndpoint, deploy endpoint with no path (e.g. Stable Diffusion)",
			endpoint:        "http://svc.default.svc.cluster.local:8080",
			appEndpoint:     "http://127.0.0.1:9099",
			useClusterStore: true,
			wantURL:         "http://127.0.0.1:9099",
			wantHost:        "svc.default.svc.cluster.local",
		},
		{
			name:            "bare AppEndpoint, deploy endpoint with custom path /api/v2",
			endpoint:        "http://svc.default.svc.cluster.local:8080/api/v2",
			appEndpoint:     "http://127.0.0.1:9099",
			useClusterStore: true,
			wantURL:         "http://127.0.0.1:9099/api/v2",
			wantHost:        "svc.default.svc.cluster.local",
		},
		{
			name:            "AppEndpoint with path /proxy, deploy endpoint with /v1 path — paths joined",
			endpoint:        "http://svc.default.svc.cluster.local:8080/v1",
			appEndpoint:     "http://127.0.0.1:9099/proxy",
			useClusterStore: true,
			wantURL:         "http://127.0.0.1:9099/proxy/v1",
			wantHost:        "svc.default.svc.cluster.local",
		},
		{
			name:            "AppEndpoint with path /proxy, deploy endpoint with no path — AppEndpoint path preserved",
			endpoint:        "http://svc.default.svc.cluster.local:8080",
			appEndpoint:     "http://127.0.0.1:9099/proxy",
			useClusterStore: true,
			wantURL:         "http://127.0.0.1:9099/proxy",
			wantHost:        "svc.default.svc.cluster.local",
		},
		{
			name:            "AppEndpoint with trailing slash, deploy endpoint with /v1 path",
			endpoint:        "http://svc.default.svc.cluster.local:8080/v1",
			appEndpoint:     "http://127.0.0.1:9099/",
			useClusterStore: true,
			wantURL:         "http://127.0.0.1:9099/v1",
			wantHost:        "svc.default.svc.cluster.local",
		},
		{
			name:            "fallback (nil clusterStore) uses deploy endpoint as-is with path",
			endpoint:        "http://svc.default.svc.cluster.local:8080/v1",
			appEndpoint:     "",
			useClusterStore: false,
			wantURL:         "http://svc.default.svc.cluster.local:8080/v1",
			wantHost:        "",
		},
		{
			name:            "fallback (nil clusterStore) uses deploy endpoint as-is without path",
			endpoint:        "http://svc.default.svc.cluster.local:8080",
			appEndpoint:     "",
			useClusterStore: false,
			wantURL:         "http://svc.default.svc.cluster.local:8080",
			wantHost:        "",
		},
		{
			name:            "empty endpoint with nil clusterStore returns empty",
			endpoint:        "",
			appEndpoint:     "",
			useClusterStore: false,
			wantURL:         "",
			wantHost:        "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			comp := &aiGatewayUpstreamSyncComponentImpl{}
			info := &commontypes.DeployUpstreamInfo{
				DeployID:  1,
				Endpoint:  tt.endpoint,
				ClusterID: "cluster-1",
				SvcName:   "svc",
			}
			if tt.useClusterStore {
				mockCluster := mockdb.NewMockClusterInfoStore(t)
				mockCluster.EXPECT().ByClusterID(mock.Anything, "cluster-1").
					Return(database.ClusterInfo{
						ClusterID:   "cluster-1",
						AppEndpoint: tt.appEndpoint,
					}, nil)
				comp.clusterStore = mockCluster
			}
			gotURL, gotHost := comp.computeURLAndHost(context.TODO(), info)
			assert.Equal(t, tt.wantURL, gotURL)
			assert.Equal(t, tt.wantHost, gotHost)
		})
	}
}

func TestComputeURLAndHost_ClusterLookupError_FallsBackToEndpoint(t *testing.T) {
	mockCluster := mockdb.NewMockClusterInfoStore(t)
	comp := &aiGatewayUpstreamSyncComponentImpl{
		clusterStore: mockCluster,
	}

	info := &commontypes.DeployUpstreamInfo{
		DeployID:  1,
		Endpoint:  "http://svc.default.svc.cluster.local:8080/v1",
		ClusterID: "cluster-bad",
		SvcName:   "svc",
	}

	mockCluster.EXPECT().ByClusterID(mock.Anything, "cluster-bad").
		Return(database.ClusterInfo{}, errors.New("cluster not found"))

	url, host := comp.computeURLAndHost(context.TODO(), info)
	// Falls back to deploy endpoint as-is, preserving its path
	assert.Equal(t, "http://svc.default.svc.cluster.local:8080/v1", url)
	assert.Equal(t, "", host)
}

// =====================================================================
// Protocol override for fixed-protocol engines (laya → systemone)
// =====================================================================

func TestSyncRunningDeploy_LayaDeploy_SetsSystemOneProtocol(t *testing.T) {
	comp, _, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
	ctx := context.TODO()
	info := testInfo(700, "ns/laya", "svc-700")
	info.RuntimeFramework = "laya"

	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(700)).Return(nil, nil)
	mockLLMConfig.EXPECT().GetByModelName(ctx, info.LegacyModelID).Return(nil, nil)
	mockLLMConfig.EXPECT().Create(ctx, mock.MatchedBy(func(c database.LLMConfig) bool {
		return c.ModelName == info.LegacyModelID
	})).Return(&database.LLMConfig{ID: 70}, nil)

	mockUpstream.EXPECT().UpsertInternalDeployTarget(ctx, mock.MatchedBy(func(u *database.Upstream) bool {
		return u.SourceID == 700 &&
			u.Metadata != nil &&
			u.Metadata.Protocol == "systemone"
	})).Return(nil)

	err := comp.SyncRunningDeploy(ctx, info)
	require.NoError(t, err)
}

// A vllm decision deploy on a capable image must reach the upstream table with
// the SystemOne protocol, otherwise the decision task is advertised but the
// gateway routes the request to the chat endpoint.
func TestSyncRunningDeploy_VLLMDecisionModel_SetsSystemOneProtocol(t *testing.T) {
	comp, _, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
	ctx := context.TODO()
	info := testInfo(901, "ns/jev", "svc-901")
	info.RuntimeFramework = string(commontypes.VLLM)
	info.Task = string(commontypes.TypedDecisions)
	info.ImageID = "opencsghq/vllm:v0.32.0"

	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(901)).Return(nil, nil)
	mockLLMConfig.EXPECT().GetByModelName(ctx, info.LegacyModelID).Return(nil, nil)
	mockLLMConfig.EXPECT().Create(ctx, mock.MatchedBy(func(c database.LLMConfig) bool {
		return c.ModelName == info.LegacyModelID
	})).Return(&database.LLMConfig{ID: 91}, nil)

	mockUpstream.EXPECT().UpsertInternalDeployTarget(ctx, mock.MatchedBy(func(u *database.Upstream) bool {
		return u.SourceID == 901 &&
			u.Metadata != nil &&
			u.Metadata.Protocol == "systemone"
	})).Return(nil)

	err := comp.SyncRunningDeploy(ctx, info)
	require.NoError(t, err)
}

func TestSyncRunningDeploy_NonLayaDeploy_LeavesProtocolEmpty(t *testing.T) {
	comp, _, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
	ctx := context.TODO()
	info := testInfo(800, "ns/model-vllm", "svc-800")
	// testInfo sets RuntimeFramework: "vllm" by default

	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(800)).Return(nil, nil)
	mockLLMConfig.EXPECT().GetByModelName(ctx, info.LegacyModelID).Return(nil, nil)
	mockLLMConfig.EXPECT().Create(ctx, mock.MatchedBy(func(c database.LLMConfig) bool {
		return c.ModelName == info.LegacyModelID
	})).Return(&database.LLMConfig{ID: 80}, nil)

	mockUpstream.EXPECT().UpsertInternalDeployTarget(ctx, mock.MatchedBy(func(u *database.Upstream) bool {
		return u.SourceID == 800 &&
			u.Metadata != nil &&
			u.Metadata.Protocol == ""
	})).Return(nil)

	err := comp.SyncRunningDeploy(ctx, info)
	require.NoError(t, err)
}

func TestSyncRunningDeploy_LayaReSync_OverridesAdminProtocol(t *testing.T) {
	comp, _, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
	ctx := context.TODO()
	info := testInfo(700, "ns/laya", "svc-700")
	info.RuntimeFramework = "laya"

	// Existing upstream has Protocol: "chat" (admin changed it via admin API).
	existing := &database.Upstream{
		ID:          777,
		LLMConfigID: 70,
		Source:      commontypes.UpstreamSourceCSGHubDeploy,
		SourceID:    700,
		Enabled:     true,
		Metadata: &commontypes.UpstreamMetadata{
			Protocol: "chat",
		},
	}
	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(700)).Return(existing, nil)
	mockLLMConfig.EXPECT().GetByID(ctx, int64(70)).Return(&database.LLMConfig{ID: 70, ModelName: info.LegacyModelID}, nil)

	// Re-sync must override "chat" back to "systemone".
	mockUpstream.EXPECT().Update(ctx, mock.MatchedBy(func(u *database.Upstream) bool {
		return u.ID == 777 &&
			u.Metadata != nil &&
			u.Metadata.Protocol == "systemone"
	})).Return(nil)

	err := comp.SyncRunningDeploy(ctx, info)
	require.NoError(t, err)
}

func TestEngineForcedProtocol(t *testing.T) {
	const systemone = string(aigatewaytypes.ProtocolSystemOne)
	tests := []struct {
		name      string
		framework string
		task      string
		imageID   string
		want      string
	}{
		{"laya engine pins systemone", string(commontypes.Laya), "", "", systemone},
		{"laya engine pins systemone regardless of task", string(commontypes.Laya), string(commontypes.TypedDecisions), "", systemone},
		{"llama.cpp decision model pins systemone", string(commontypes.LlamaCpp), string(commontypes.TypedDecisions), "opencsghq/llama.cpp:b11785", systemone},
		{"amd llama.cpp decision model pins systemone", string(commontypes.AMDLlamaCpp), string(commontypes.TypedDecisions), "opencsghq/amd-llama.cpp:rocm6.3.1", systemone},
		{"llama.cpp chat model keeps default protocol", string(commontypes.LlamaCpp), string(commontypes.TextGeneration), "", ""},
		{"vllm decision model pins systemone", string(commontypes.VLLM), string(commontypes.TypedDecisions), "opencsghq/vllm:v0.32.0", systemone},
		{"vllm decision model on an old image keeps default protocol", string(commontypes.VLLM), string(commontypes.TypedDecisions), "opencsghq/vllm:v0.24.0", ""},
		{"vllm decision model without an image tag stays locked", string(commontypes.VLLM), string(commontypes.TypedDecisions), "", systemone},
		{"vllm decision model on a moving tag stays locked", string(commontypes.VLLM), string(commontypes.TypedDecisions), "opencsghq/vllm:latest", systemone},
		{"vllm chat model keeps default protocol", string(commontypes.VLLM), string(commontypes.TextGeneration), "opencsghq/vllm:v0.32.0", ""},
		{"unknown engine keeps default protocol", "sglang", string(commontypes.TypedDecisions), "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := engineForcedProtocol(&commontypes.DeployUpstreamInfo{
				RuntimeFramework: tt.framework,
				Task:             tt.task,
				ImageID:          tt.imageID,
			})
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestImageTag(t *testing.T) {
	tests := []struct {
		imageID string
		want    string
	}{
		{"opencsghq/vllm:v0.32.0", "v0.32.0"},
		{"opencsghq/vllm:v0.32.0@sha256:abcdef", "v0.32.0"},
		{"registry.example.com:5000/opencsghq/vllm:v0.32.0", "v0.32.0"},
		{"opencsghq/vllm", ""},
		{"opencsghq/vllm@sha256:abcdef", ""},
		{"", ""},
	}
	for _, tt := range tests {
		t.Run(tt.imageID, func(t *testing.T) {
			assert.Equal(t, tt.want, imageTag(tt.imageID))
		})
	}
}

func TestSyncRunningDeploy_LlamaCppDecisionModel_SetsSystemOneProtocol(t *testing.T) {
	comp, _, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
	ctx := context.TODO()
	info := testInfo(900, "ns/laya-gguf", "svc-900")
	info.RuntimeFramework = string(commontypes.LlamaCpp)
	info.Task = string(commontypes.TypedDecisions)

	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(900)).Return(nil, nil)
	mockLLMConfig.EXPECT().GetByModelName(ctx, info.LegacyModelID).Return(nil, nil)
	mockLLMConfig.EXPECT().Create(ctx, mock.MatchedBy(func(c database.LLMConfig) bool {
		return c.ModelName == info.LegacyModelID
	})).Return(&database.LLMConfig{ID: 90}, nil)

	mockUpstream.EXPECT().UpsertInternalDeployTarget(ctx, mock.MatchedBy(func(u *database.Upstream) bool {
		return u.SourceID == 900 &&
			u.Metadata != nil &&
			u.Metadata.Protocol == "systemone"
	})).Return(nil)

	err := comp.SyncRunningDeploy(ctx, info)
	require.NoError(t, err)
}

// A deploy that stops being a typed-decisions model must drop the systemone
// lock the previous sync wrote. The adapter matrix has no systemone<->chat
// adapter, so keeping it would reject every chat request for this model.
func TestSyncRunningDeploy_LeavesTypedDecisions_DropsStaleProtocol(t *testing.T) {
	comp, _, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
	ctx := context.TODO()
	info := testInfo(902, "ns/jev", "svc-902")
	info.RuntimeFramework = "sglang"
	info.Task = string(commontypes.TextGeneration)
	info.ImageID = "opencsghq/sglang:v0.5.22"

	existing := &database.Upstream{
		ID:          9020,
		LLMConfigID: 92,
		Source:      commontypes.UpstreamSourceCSGHubDeploy,
		SourceID:    902,
		Enabled:     true,
		Metadata: &commontypes.UpstreamMetadata{
			Protocol: "systemone",
			InternalModelInfo: &commontypes.InternalModelInfo{
				Task: string(commontypes.TypedDecisions),
			},
		},
	}
	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(902)).Return(existing, nil)
	mockLLMConfig.EXPECT().GetByID(ctx, int64(92)).Return(&database.LLMConfig{ID: 92, ModelName: info.LegacyModelID}, nil)

	mockUpstream.EXPECT().Update(ctx, mock.MatchedBy(func(u *database.Upstream) bool {
		return u.Metadata != nil &&
			u.Metadata.Protocol == "" &&
			u.Metadata.InternalModelInfo != nil &&
			u.Metadata.InternalModelInfo.Task == string(commontypes.TextGeneration)
	})).Return(nil)

	err := comp.SyncRunningDeploy(ctx, info)
	require.NoError(t, err)
}

// A decision deploy whose image is downgraded to a vllm release without
// /v1/systemone keeps its typed-decisions label when the update was served by a
// server that predates the image check. The sync must drop the lock anyway: a
// fresh sync of the same info writes none, and keeping it rejects every request
// for a protocol the pod cannot serve.
func TestSyncRunningDeploy_OldVLLMImage_DropsStaleProtocol(t *testing.T) {
	comp, _, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
	ctx := context.TODO()
	info := testInfo(905, "ns/jev", "svc-905")
	info.RuntimeFramework = "vllm"
	info.Task = string(commontypes.TypedDecisions)
	info.ImageID = "opencsghq/vllm:v0.24.0"

	existing := &database.Upstream{
		ID:          9050,
		LLMConfigID: 95,
		Source:      commontypes.UpstreamSourceCSGHubDeploy,
		SourceID:    905,
		Enabled:     true,
		Metadata: &commontypes.UpstreamMetadata{
			Protocol: "systemone",
			InternalModelInfo: &commontypes.InternalModelInfo{
				Task: string(commontypes.TypedDecisions),
			},
		},
	}
	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(905)).Return(existing, nil)
	mockLLMConfig.EXPECT().GetByID(ctx, int64(95)).Return(&database.LLMConfig{ID: 95, ModelName: info.LegacyModelID}, nil)

	mockUpstream.EXPECT().Update(ctx, mock.MatchedBy(func(u *database.Upstream) bool {
		return u.Metadata != nil &&
			u.Metadata.Protocol == "" &&
			u.Metadata.InternalModelInfo != nil &&
			u.Metadata.InternalModelInfo.Task == string(commontypes.TypedDecisions)
	})).Return(nil)

	err := comp.SyncRunningDeploy(ctx, info)
	require.NoError(t, err)
}

// An image whose tag cannot be dated is not known to be old, so the lock stays:
// the sync must not guess a version for a moving tag.
func TestSyncRunningDeploy_UndatableVLLMImage_KeepsProtocol(t *testing.T) {
	comp, _, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
	ctx := context.TODO()
	info := testInfo(906, "ns/jev", "svc-906")
	info.RuntimeFramework = "vllm"
	info.Task = string(commontypes.TypedDecisions)
	info.ImageID = "opencsghq/vllm:latest"

	existing := &database.Upstream{
		ID:          9060,
		LLMConfigID: 96,
		Source:      commontypes.UpstreamSourceCSGHubDeploy,
		SourceID:    906,
		Enabled:     true,
		Metadata: &commontypes.UpstreamMetadata{
			Protocol: "systemone",
			InternalModelInfo: &commontypes.InternalModelInfo{
				Task: string(commontypes.TypedDecisions),
			},
		},
	}
	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(906)).Return(existing, nil)
	mockLLMConfig.EXPECT().GetByID(ctx, int64(96)).Return(&database.LLMConfig{ID: 96, ModelName: info.LegacyModelID}, nil)

	mockUpstream.EXPECT().Update(ctx, mock.MatchedBy(func(u *database.Upstream) bool {
		return u.Metadata != nil && u.Metadata.Protocol == "systemone"
	})).Return(nil)

	err := comp.SyncRunningDeploy(ctx, info)
	require.NoError(t, err)
}

// The clearing above must not touch an admin-configured protocol on a model
// that was never a typed-decisions deploy.
func TestSyncRunningDeploy_NonDecisionModel_KeepsAdminProtocol(t *testing.T) {
	comp, _, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
	ctx := context.TODO()
	info := testInfo(903, "ns/chat-model", "svc-903")
	info.RuntimeFramework = "sglang"
	info.Task = string(commontypes.TextGeneration)
	info.ImageID = "opencsghq/sglang:v0.5.22"

	existing := &database.Upstream{
		ID:          9030,
		LLMConfigID: 93,
		Source:      commontypes.UpstreamSourceCSGHubDeploy,
		SourceID:    903,
		Enabled:     true,
		Metadata: &commontypes.UpstreamMetadata{
			Protocol: "responses",
			InternalModelInfo: &commontypes.InternalModelInfo{
				Task: string(commontypes.TextGeneration),
			},
		},
	}
	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(903)).Return(existing, nil)
	mockLLMConfig.EXPECT().GetByID(ctx, int64(93)).Return(&database.LLMConfig{ID: 93, ModelName: info.LegacyModelID}, nil)

	mockUpstream.EXPECT().Update(ctx, mock.MatchedBy(func(u *database.Upstream) bool {
		return u.Metadata != nil && u.Metadata.Protocol == "responses"
	})).Return(nil)

	err := comp.SyncRunningDeploy(ctx, info)
	require.NoError(t, err)
}

// The cleanup targets the lock the sync itself wrote; an admin override set
// after the last sync must survive.
func TestSyncRunningDeploy_LeavesTypedDecisions_KeepsAdminProtocol(t *testing.T) {
	comp, _, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
	ctx := context.TODO()
	info := testInfo(904, "ns/jev", "svc-904")
	info.RuntimeFramework = "sglang"
	info.Task = string(commontypes.TextGeneration)
	info.ImageID = "opencsghq/sglang:v0.5.22"

	existing := &database.Upstream{
		ID:          9040,
		LLMConfigID: 94,
		Source:      commontypes.UpstreamSourceCSGHubDeploy,
		SourceID:    904,
		Enabled:     true,
		Metadata: &commontypes.UpstreamMetadata{
			Protocol: "responses",
			InternalModelInfo: &commontypes.InternalModelInfo{
				Task: string(commontypes.TypedDecisions),
			},
		},
	}
	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(904)).Return(existing, nil)
	mockLLMConfig.EXPECT().GetByID(ctx, int64(94)).Return(&database.LLMConfig{ID: 94, ModelName: info.LegacyModelID}, nil)

	mockUpstream.EXPECT().Update(ctx, mock.MatchedBy(func(u *database.Upstream) bool {
		return u.Metadata != nil && u.Metadata.Protocol == "responses"
	})).Return(nil)

	err := comp.SyncRunningDeploy(ctx, info)
	require.NoError(t, err)
}

// =====================================================================
// Multimodal deploys with task image-text-to-text are synced with the
// text-generation label appended to InternalModelInfo.Tasks
// (InternalModelSyncTasks) so /models filtering by task=text-generation
// also surfaces them. Task keeps the raw single deploy task.
// =====================================================================

func TestSyncRunningDeploy_ImageTextToText_TaskExpanded(t *testing.T) {
	comp, _, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
	ctx := context.TODO()
	info := testInfo(100, "ns/vlm-model", "svc-100")
	info.Task = string(commontypes.ImageText2Text)

	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(100)).Return(nil, nil)
	mockLLMConfig.EXPECT().GetByModelName(ctx, info.LegacyModelID).Return(nil, nil)
	mockLLMConfig.EXPECT().Create(ctx, mock.MatchedBy(func(c database.LLMConfig) bool {
		return c.ModelName == info.LegacyModelID
	})).Return(&database.LLMConfig{ID: 42}, nil)
	mockUpstream.EXPECT().UpsertInternalDeployTarget(ctx, mock.MatchedBy(func(u *database.Upstream) bool {
		return u.Metadata != nil && u.Metadata.InternalModelInfo != nil &&
			u.Metadata.InternalModelInfo.Task == "image-text-to-text" &&
			assert.ObjectsAreEqual([]string{"image-text-to-text", "text-generation"}, u.Metadata.InternalModelInfo.Tasks)
	})).Return(nil)

	err := comp.SyncRunningDeploy(ctx, info)
	require.NoError(t, err)
}

func TestSyncRunningDeploy_ExistingUpstream_TaskExpandedOnResync(t *testing.T) {
	comp, _, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
	ctx := context.TODO()
	info := testInfo(100, "ns/vlm-model", "svc-100")
	info.Task = string(commontypes.ImageText2Text)

	// Step 1: upstream already exists with the legacy single-task metadata.
	existing := &database.Upstream{
		ID:          999,
		LLMConfigID: 42,
		Source:      commontypes.UpstreamSourceCSGHubDeploy,
		SourceID:    100,
		Enabled:     true,
		Metadata: &commontypes.UpstreamMetadata{
			InternalModelInfo: &commontypes.InternalModelInfo{
				Task:           "image-text-to-text",
				SourceDeployID: 100,
			},
		},
	}
	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(100)).Return(existing, nil)
	mockLLMConfig.EXPECT().GetByID(ctx, int64(42)).Return(&database.LLMConfig{ID: 42}, nil)

	// In-place update rewrites the sync-owned task labels; Task stays raw.
	mockUpstream.EXPECT().Update(ctx, mock.MatchedBy(func(u *database.Upstream) bool {
		return u.ID == 999 &&
			u.Metadata != nil && u.Metadata.InternalModelInfo != nil &&
			u.Metadata.InternalModelInfo.Task == "image-text-to-text" &&
			assert.ObjectsAreEqual([]string{"image-text-to-text", "text-generation"}, u.Metadata.InternalModelInfo.Tasks)
	})).Return(nil)

	err := comp.SyncRunningDeploy(ctx, info)
	require.NoError(t, err)
}

// typed-decisions is carried as-is: decision models answer typed questions
// through SystemOne, not chat completions, so they must not gain the
// text-generation capability label even on a chat engine.
func TestSyncRunningDeploy_TypedDecisions_NotExpanded(t *testing.T) {
	comp, _, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
	ctx := context.TODO()
	info := testInfo(101, "ns/jev-model", "svc-101")
	info.Task = string(commontypes.TypedDecisions)
	info.RuntimeFramework = "vllm"

	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(101)).Return(nil, nil)
	mockLLMConfig.EXPECT().GetByModelName(ctx, info.LegacyModelID).Return(nil, nil)
	mockLLMConfig.EXPECT().Create(ctx, mock.MatchedBy(func(c database.LLMConfig) bool {
		return c.ModelName == info.LegacyModelID
	})).Return(&database.LLMConfig{ID: 43}, nil)
	mockUpstream.EXPECT().UpsertInternalDeployTarget(ctx, mock.MatchedBy(func(u *database.Upstream) bool {
		return u.Metadata != nil && u.Metadata.InternalModelInfo != nil &&
			u.Metadata.InternalModelInfo.Task == "typed-decisions" &&
			assert.ObjectsAreEqual([]string{"typed-decisions"}, u.Metadata.InternalModelInfo.Tasks)
	})).Return(nil)

	err := comp.SyncRunningDeploy(ctx, info)
	require.NoError(t, err)
}

func TestSyncRunningDeploy_OtherTasksKeptVerbatim(t *testing.T) {
	comp, _, mockUpstream, mockLLMConfig, _ := newSyncComponent(t)
	ctx := context.TODO()
	info := testInfo(300, "ns/t2i-model", "svc-300")
	info.Task = "text-to-image"

	mockUpstream.EXPECT().GetBySourceID(ctx, commontypes.UpstreamSourceCSGHubDeploy, int64(300)).Return(nil, nil)
	mockLLMConfig.EXPECT().GetByModelName(ctx, info.LegacyModelID).Return(&database.LLMConfig{ID: 88}, nil)
	mockUpstream.EXPECT().UpsertInternalDeployTarget(ctx, mock.MatchedBy(func(u *database.Upstream) bool {
		return u.Metadata != nil && u.Metadata.InternalModelInfo != nil &&
			u.Metadata.InternalModelInfo.Task == "text-to-image" &&
			assert.ObjectsAreEqual([]string{"text-to-image"}, u.Metadata.InternalModelInfo.Tasks)
	})).Return(nil)

	err := comp.SyncRunningDeploy(ctx, info)
	require.NoError(t, err)
}
