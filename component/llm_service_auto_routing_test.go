package component

import (
	"context"
	"encoding/json"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockdatabase "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
	"testing"
)

func validAutoMetadata(t *testing.T) map[string]any {
	t.Helper()
	b, err := json.Marshal(types.DefaultAutoRoutingConfig())
	require.NoError(t, err)
	var v any
	require.NoError(t, json.Unmarshal(b, &v))
	return map[string]any{types.AutoRoutingMetadataKey: v}
}
func TestValidateAutoRoutingConfigTransition(t *testing.T) {
	m := validAutoMetadata(t)
	require.NoError(t, validateAutoRoutingConfigTransition("auto", m, "auto", m, 0))
	require.NoError(t, validateAutoRoutingConfigTransition("real", nil, "real", nil, 1))
	for _, tc := range []struct {
		name      string
		oldName   string
		old       map[string]any
		newName   string
		next      map[string]any
		upstreams int
	}{
		{"rename", "auto", m, "other", m, 0},
		{"remove marker", "auto", m, "auto", nil, 0},
		{"convert real", "auto", nil, "auto", m, 0},
		{"wrong name", "", nil, "other", m, 0},
		{"upstream", "", nil, "auto", m, 1},
		{"malformed", "", nil, "auto", map[string]any{types.AutoRoutingMetadataKey: nil}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Error(t, validateAutoRoutingConfigTransition(tc.oldName, tc.old, tc.newName, tc.next, tc.upstreams))
		})
	}
}

func TestCreateLLMConfigRejectsInvalidAutoBeforePersistence(t *testing.T) {
	c := &llmServiceComponentImpl{}
	_, err := c.CreateLLMConfig(context.Background(), &types.CreateLLMConfigReq{ModelName: "auto", Types: []int{16}, Metadata: map[string]any{types.AutoRoutingMetadataKey: nil}})
	require.ErrorIs(t, err, ErrInvalidLLMConfig)
}

func TestUpdateLLMConfigRejectsAutoRenameBeforePersistence(t *testing.T) {
	ctx := context.Background()
	store := mockdatabase.NewMockLLMConfigStore(t)
	metadata := validAutoMetadata(t)
	store.EXPECT().GetByID(ctx, int64(42)).Return(&database.LLMConfig{ID: 42, ModelName: "auto", Metadata: metadata}, nil)
	c := &llmServiceComponentImpl{llmConfigStore: store}
	name := "renamed"
	_, err := c.UpdateLLMConfig(ctx, &types.UpdateLLMConfigReq{ID: 42, ModelName: &name})
	require.ErrorIs(t, err, ErrInvalidLLMConfig)
}

func TestCreateAutoRoutingConfigPersistsWithoutUpstream(t *testing.T) {
	ctx := context.Background()
	store := mockdatabase.NewMockLLMConfigStore(t)
	m := validAutoMetadata(t)
	store.EXPECT().Create(ctx, mock.MatchedBy(func(c database.LLMConfig) bool {
		return c.ModelName == "auto" && types.IsAutoRoutingConfig(c.Metadata) && len(c.Upstreams) == 0
	})).Return(&database.LLMConfig{ID: 42, ModelName: "auto", Metadata: m, Type: 16}, nil)
	c := &llmServiceComponentImpl{llmConfigStore: store}
	got, err := c.CreateLLMConfig(ctx, &types.CreateLLMConfigReq{ModelName: "auto", Types: []int{16}, Metadata: m})
	require.NoError(t, err)
	require.Equal(t, int64(42), got.ID)
}

func TestUpdateAutoRoutingConfigPersistsProfiles(t *testing.T) {
	ctx := context.Background()
	store := mockdatabase.NewMockLLMConfigStore(t)
	ups := mockdatabase.NewMockUpstreamStore(t)
	before := validAutoMetadata(t)
	after := validAutoMetadata(t)
	after[types.AutoRoutingMetadataKey].(map[string]any)["profiles"].([]any)[0].(map[string]any)["weights"].(map[string]any)["money"] = 8.0
	store.EXPECT().GetByID(ctx, int64(42)).Return(&database.LLMConfig{ID: 42, ModelName: "auto", Metadata: before, Type: 16}, nil)
	store.EXPECT().Update(ctx, mock.MatchedBy(func(c database.LLMConfig) bool {
		cfg, err := types.ParseAutoRoutingConfig(c.Metadata)
		if err != nil {
			return false
		}
		p, ok := cfg.Profile("economy")
		return ok && p.Weights.Money == 8
	})).Return(&database.LLMConfig{ID: 42, ModelName: "auto", Metadata: after, Type: 16}, nil)
	ups.EXPECT().ListByLLMConfigID(ctx, int64(42)).Return([]*database.Upstream{}, nil)
	c := &llmServiceComponentImpl{llmConfigStore: store, upstreamStore: ups}
	got, err := c.UpdateLLMConfig(ctx, &types.UpdateLLMConfigReq{ID: 42, Metadata: &after})
	require.NoError(t, err)
	cfg, err := types.ParseAutoRoutingConfig(got.Metadata)
	require.NoError(t, err)
	p, ok := cfg.Profile("economy")
	require.True(t, ok)
	require.Equal(t, 8.0, p.Weights.Money)
}
