package types_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/types"
)

// TestDiscountEffectScopeValidate pins the semantic validation the transport
// binding tag cannot express: the tag only rejects a zero struct, so an unknown
// mode, an include rule without values, and values that are not decimal scenes
// all reach it as "non-zero" and must be rejected here.
func TestDiscountEffectScopeValidate(t *testing.T) {
	cases := []struct {
		name    string
		scenes  types.RuleItem
		wantErr bool
	}{
		{"any covers every entry", types.RuleItem{Mode: types.RuleItemTypeAny}, false},
		{"any with pinned values", types.RuleItem{Mode: types.RuleItemTypeAny, Values: []string{"10"}}, true},
		{"unknown mode", types.RuleItem{Mode: "garbage"}, true},
		{"empty mode", types.RuleItem{}, true},
		{"include without values", types.RuleItem{Mode: types.RuleItemTypeInclude}, true},
		{"include with valid scenes", types.RuleItem{Mode: types.RuleItemTypeInclude, Values: []string{"10", "15"}}, false},
		{"include with one valid scene", types.RuleItem{Mode: types.RuleItemTypeInclude, Values: []string{"11"}}, false},
		{"include with non-numeric scene", types.RuleItem{Mode: types.RuleItemTypeInclude, Values: []string{"abc"}}, true},
		{"include with negative scene", types.RuleItem{Mode: types.RuleItemTypeInclude, Values: []string{"-10"}}, true},
		{"include with blank scene", types.RuleItem{Mode: types.RuleItemTypeInclude, Values: []string{"  "}}, true},
		{"include with duplicated scene", types.RuleItem{Mode: types.RuleItemTypeInclude, Values: []string{"10", " 10 "}}, true},
		{"include with float scene", types.RuleItem{Mode: types.RuleItemTypeInclude, Values: []string{"10.5"}}, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := types.DiscountEffectScope{Scenes: tc.scenes}.Validate()
			if !tc.wantErr {
				require.Nil(t, err)
				return
			}
			require.NotNil(t, err)
			require.True(t, errors.Is(err, types.ErrDiscountEffectScopeInvalid),
				"expected ErrDiscountEffectScopeInvalid, got %v", err)
		})
	}
}

// TestDiscountEffectScopeValidateModels pins the Models dimension validation:
// an omitted (zero) rule is the backward-compatible "unrestricted" form, an
// include rule pins at least one non-empty model id, and any-mode or unknown
// modes follow the same shape rules as Scenes.
func TestDiscountEffectScopeValidateModels(t *testing.T) {
	scenes := types.RuleItem{Mode: types.RuleItemTypeAny}
	cases := []struct {
		name    string
		models  types.RuleItem
		wantErr bool
	}{
		{"omitted models is unrestricted", types.RuleItem{}, false},
		{"any covers every model", types.RuleItem{Mode: types.RuleItemTypeAny}, false},
		{"any with pinned values", types.RuleItem{Mode: types.RuleItemTypeAny, Values: []string{"deepseek-v3"}}, true},
		{"omitted mode with pinned values", types.RuleItem{Values: []string{"deepseek-v3"}}, true},
		{"unknown mode", types.RuleItem{Mode: "garbage"}, true},
		{"include without values", types.RuleItem{Mode: types.RuleItemTypeInclude}, true},
		{"include with model ids", types.RuleItem{Mode: types.RuleItemTypeInclude, Values: []string{"deepseek-v3", "qwen-max"}}, false},
		{"include with blank model", types.RuleItem{Mode: types.RuleItemTypeInclude, Values: []string{"  "}}, true},
		{"include with duplicated model", types.RuleItem{Mode: types.RuleItemTypeInclude, Values: []string{"deepseek-v3", " deepseek-v3 "}}, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := types.DiscountEffectScope{Scenes: scenes, Models: tc.models}.Validate()
			if !tc.wantErr {
				require.Nil(t, err)
				return
			}
			require.NotNil(t, err)
			require.True(t, errors.Is(err, types.ErrDiscountEffectScopeInvalid),
				"expected ErrDiscountEffectScopeInvalid, got %v", err)
		})
	}
}

// TestDiscountEffectScopeCovers pins the billing-path match rule: both
// dimensions must match, a non-include rule is unrestricted on its dimension,
// and a fee entry without a model id never matches an include-mode Models
// rule. The zero scope covers everything, which is what rows stored before
// Models existed read back as.
func TestDiscountEffectScopeCovers(t *testing.T) {
	unrestricted := types.RuleItem{Mode: types.RuleItemTypeAny}
	modelsDeepseek := types.RuleItem{Mode: types.RuleItemTypeInclude, Values: []string{"deepseek-v3", "qwen-max"}}
	scenesServerless := types.RuleItem{Mode: types.RuleItemTypeInclude, Values: []string{"15"}}

	cases := []struct {
		name   string
		scope  types.DiscountEffectScope
		scene  types.SceneType
		model  string
		covers bool
	}{
		{
			name:  "zero scope covers every fee entry",
			scope: types.DiscountEffectScope{},
			scene: types.SceneModelServerless, model: "deepseek-v3",
			covers: true,
		},
		{
			name:  "any on both dimensions covers every fee entry",
			scope: types.DiscountEffectScope{Scenes: unrestricted, Models: unrestricted},
			scene: types.SceneMultiModalServerless, model: "wan2.2",
			covers: true,
		},
		{
			name:  "include models matches a listed model",
			scope: types.DiscountEffectScope{Scenes: unrestricted, Models: modelsDeepseek},
			scene: types.SceneModelServerless, model: "deepseek-v3",
			covers: true,
		},
		{
			name:  "include models rejects an unlisted model",
			scope: types.DiscountEffectScope{Scenes: unrestricted, Models: modelsDeepseek},
			scene: types.SceneModelServerless, model: "gpt-4o",
			covers: false,
		},
		{
			name:  "include models rejects a blank model id",
			scope: types.DiscountEffectScope{Scenes: unrestricted, Models: modelsDeepseek},
			scene: types.SceneModelServerless, model: "  ",
			covers: false,
		},
		{
			name:  "include scenes matches a listed scene",
			scope: types.DiscountEffectScope{Scenes: scenesServerless, Models: unrestricted},
			scene: types.SceneModelServerless, model: "deepseek-v3",
			covers: true,
		},
		{
			name:  "include scenes rejects an unlisted scene",
			scope: types.DiscountEffectScope{Scenes: scenesServerless, Models: unrestricted},
			scene: types.SceneSpace, model: "deepseek-v3",
			covers: false,
		},
		{
			name:  "both dimensions must match",
			scope: types.DiscountEffectScope{Scenes: scenesServerless, Models: modelsDeepseek},
			scene: types.SceneSpace, model: "deepseek-v3",
			covers: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.covers, tc.scope.Covers(tc.scene, tc.model))
		})
	}
}

// TestDiscountEffectScopeValidateModelRates pins the per-model rate
// validation: rates live in (0,1) — 0 would make the model free and 1 is not
// a discount — model ids must be non-empty and unique, and with an include
// Models rule every pinned rate must target a covered model.
func TestDiscountEffectScopeValidateModelRates(t *testing.T) {
	modelsTwo := types.RuleItem{Mode: types.RuleItemTypeInclude, Values: []string{"deepseek-v3", "qwen-max"}}
	cases := []struct {
		name    string
		models  types.RuleItem
		rates   []types.ModelRate
		wantErr bool
	}{
		{
			name:   "no model rates is unrestricted",
			models: types.RuleItem{Mode: types.RuleItemTypeAny},
			rates:  nil,
		},
		{
			name:   "pinned rates on any-mode models",
			models: types.RuleItem{Mode: types.RuleItemTypeAny},
			rates:  []types.ModelRate{{Model: "deepseek-v3", Rate: 0.5}},
		},
		{
			name:   "pinned rates covered by include models",
			models: modelsTwo,
			rates:  []types.ModelRate{{Model: "deepseek-v3", Rate: 0.5}, {Model: "qwen-max", Rate: 0.9}},
		},
		{
			name:    "zero rate makes the model free",
			models:  types.RuleItem{Mode: types.RuleItemTypeAny},
			rates:   []types.ModelRate{{Model: "deepseek-v3", Rate: 0}},
			wantErr: true,
		},
		{
			name:    "rate of one is not a discount",
			models:  types.RuleItem{Mode: types.RuleItemTypeAny},
			rates:   []types.ModelRate{{Model: "deepseek-v3", Rate: 1}},
			wantErr: true,
		},
		{
			name:    "negative rate",
			models:  types.RuleItem{Mode: types.RuleItemTypeAny},
			rates:   []types.ModelRate{{Model: "deepseek-v3", Rate: -0.5}},
			wantErr: true,
		},
		{
			name:    "blank model in a rate entry",
			models:  types.RuleItem{Mode: types.RuleItemTypeAny},
			rates:   []types.ModelRate{{Model: "  ", Rate: 0.5}},
			wantErr: true,
		},
		{
			name:    "duplicated model rate",
			models:  types.RuleItem{Mode: types.RuleItemTypeAny},
			rates:   []types.ModelRate{{Model: "deepseek-v3", Rate: 0.5}, {Model: " deepseek-v3 ", Rate: 0.6}},
			wantErr: true,
		},
		{
			name:    "rate for a model outside the include rule",
			models:  modelsTwo,
			rates:   []types.ModelRate{{Model: "gpt-4o", Rate: 0.5}},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scope := types.DiscountEffectScope{Scenes: types.RuleItem{Mode: types.RuleItemTypeAny}, Models: tc.models, ModelRates: tc.rates}
			err := scope.Validate()
			if !tc.wantErr {
				require.Nil(t, err)
				return
			}
			require.NotNil(t, err)
			require.True(t, errors.Is(err, types.ErrDiscountEffectScopeInvalid),
				"expected ErrDiscountEffectScopeInvalid, got %v", err)
		})
	}
}

// TestDiscountEffectScopeRateForModel pins the rate resolution rule: a pinned
// entry wins for its model, everything else falls back to the discount-level
// rate, and a blank model id can never match a pinned entry.
func TestDiscountEffectScopeRateForModel(t *testing.T) {
	scope := types.DiscountEffectScope{
		ModelRates: []types.ModelRate{
			{Model: "deepseek-v3", Rate: 0.5},
			{Model: "gpt-4o", Rate: 0.9},
		},
	}

	require.Equal(t, 0.5, scope.RateForModel("deepseek-v3", 0.7), "pinned rate wins")
	require.Equal(t, 0.9, scope.RateForModel(" gpt-4o ", 0.7), "model id is trimmed before matching")
	require.Equal(t, 0.7, scope.RateForModel("qwen-max", 0.7), "unpinned model uses the discount-level rate")
	require.Equal(t, 0.7, scope.RateForModel("", 0.7), "a blank model id resolves to the fallback")

	empty := types.DiscountEffectScope{}
	require.Equal(t, 0.8, empty.RateForModel("deepseek-v3", 0.8), "no pinned entries means the fallback everywhere")
}

// TestDiscountEffectScopeValidatePartial pins the update-path validation: only
// the dimensions the scope provides are checked, so a scenes-only patch from a
// client that does not know the model dimensions passes, while a garbage mode
// in a provided dimension is still rejected. The cross-dimension subset rule
// needs the merged Models rule and is deliberately not checked here.
func TestDiscountEffectScopeValidatePartial(t *testing.T) {
	cases := []struct {
		name    string
		scope   types.DiscountEffectScope
		wantErr bool
	}{
		{
			name:  "scenes-only patch passes without model dimensions",
			scope: types.DiscountEffectScope{Scenes: types.RuleItem{Mode: types.RuleItemTypeAny}},
		},
		{
			name: "partial patch with models only passes without scenes",
			scope: types.DiscountEffectScope{
				Models: types.RuleItem{Mode: types.RuleItemTypeInclude, Values: []string{"deepseek-v3"}},
			},
		},
		{
			name:    "garbage scenes mode in a provided dimension is rejected",
			scope:   types.DiscountEffectScope{Scenes: types.RuleItem{Mode: "garbage"}},
			wantErr: true,
		},
		{
			name: "rates-only patch passes without models rule",
			scope: types.DiscountEffectScope{
				ModelRates: []types.ModelRate{{Model: "deepseek-v3", Rate: 0.5}},
			},
		},
		{
			name: "invalid rate entry in a provided slice is rejected",
			scope: types.DiscountEffectScope{
				ModelRates: []types.ModelRate{{Model: "deepseek-v3", Rate: 1}},
			},
			wantErr: true,
		},
		{
			name:    "scenes values without a mode are rejected instead of silently kept",
			scope:   types.DiscountEffectScope{Scenes: types.RuleItem{Values: []string{"15"}}},
			wantErr: true,
		},
		{
			name:    "models values without a mode are rejected instead of silently kept",
			scope:   types.DiscountEffectScope{Models: types.RuleItem{Values: []string{"deepseek-v3"}}},
			wantErr: true,
		},
		{
			name: "rate for a model outside a partial include rule is accepted here",
			scope: types.DiscountEffectScope{
				Models:     types.RuleItem{Mode: types.RuleItemTypeAny},
				ModelRates: []types.ModelRate{{Model: "anything", Rate: 0.5}},
			},
		},
		{
			name:  "a fully blank scope is the keep-everything patch and passes",
			scope: types.DiscountEffectScope{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.scope.ValidatePartial()
			if !tc.wantErr {
				require.Nil(t, err)
				return
			}
			require.NotNil(t, err)
			require.True(t, errors.Is(err, types.ErrDiscountEffectScopeInvalid),
				"expected ErrDiscountEffectScopeInvalid, got %v", err)
		})
	}
}

// TestUpdateDiscountReqPreservesModelRatePresence pins the gateway round trip:
// the API service decodes an update request and the accounting client
// re-encodes the same type, so the presence of model_rates must survive that
// hop — an empty slice is the explicit "clear the pinned rates" signal and
// must not collapse into "field absent" (which keeps the stored rates).
func TestUpdateDiscountReqPreservesModelRatePresence(t *testing.T) {
	roundTrip := func(t *testing.T, raw string) *types.UpdateDiscountReq {
		t.Helper()
		var first types.UpdateDiscountReq
		require.NoError(t, json.Unmarshal([]byte(raw), &first))
		encoded, err := json.Marshal(first)
		require.NoError(t, err)
		var second types.UpdateDiscountReq
		require.NoError(t, json.Unmarshal(encoded, &second))
		require.NotNil(t, second.EffectScope)
		return &second
	}

	t.Run("an absent model_rates stays nil (keep the stored rates)", func(t *testing.T) {
		req := roundTrip(t, `{"effect_scope":{"scenes":{"mode":"any"}}}`)
		require.Nil(t, req.EffectScope.ModelRates)
	})

	t.Run("an empty model_rates stays an empty slice (clear the rates)", func(t *testing.T) {
		req := roundTrip(t, `{"effect_scope":{"scenes":{"mode":"any"},"model_rates":[]}}`)
		require.NotNil(t, req.EffectScope.ModelRates)
		require.Len(t, req.EffectScope.ModelRates, 0)
	})

	t.Run("a non-empty model_rates survives unchanged", func(t *testing.T) {
		req := roundTrip(t, `{"effect_scope":{"scenes":{"mode":"any"},"model_rates":[{"model":"deepseek-v3","rate":0.5}]}}`)
		require.Len(t, req.EffectScope.ModelRates, 1)
		require.Equal(t, "deepseek-v3", req.EffectScope.ModelRates[0].Model)
		require.Equal(t, 0.5, req.EffectScope.ModelRates[0].Rate)
	})
}

// TestDiscountEffectScopeMerge pins the update merge rule: a dimension the
// patch omits keeps its stored value, a provided dimension replaces it, and
// clearing is explicit (Models mode any, empty ModelRates slice).
func TestDiscountEffectScopeMerge(t *testing.T) {
	stored := types.DiscountEffectScope{
		Scenes:     types.RuleItem{Mode: types.RuleItemTypeInclude, Values: []string{"15", "16"}},
		Models:     types.RuleItem{Mode: types.RuleItemTypeInclude, Values: []string{"deepseek-v3"}},
		ModelRates: []types.ModelRate{{Model: "deepseek-v3", Rate: 0.5}},
	}

	t.Run("a nil patch keeps the stored scope", func(t *testing.T) {
		require.Equal(t, stored, stored.Merge(nil))
	})

	t.Run("an omitted dimension keeps its stored value", func(t *testing.T) {
		merged := stored.Merge(&types.DiscountEffectScope{
			Scenes: types.RuleItem{Mode: types.RuleItemTypeInclude, Values: []string{"15", "16"}},
		})
		require.Equal(t, stored, merged)
	})

	t.Run("a provided dimension replaces the stored one", func(t *testing.T) {
		merged := stored.Merge(&types.DiscountEffectScope{
			Models: types.RuleItem{Mode: types.RuleItemTypeInclude, Values: []string{"qwen-max"}},
		})
		require.Equal(t, types.RuleItem{Mode: types.RuleItemTypeInclude, Values: []string{"qwen-max"}}, merged.Models)
		require.Equal(t, stored.Scenes, merged.Scenes, "scenes stay untouched")
		require.Equal(t, stored.ModelRates, merged.ModelRates, "rates stay untouched")
	})

	t.Run("an explicit any clears the model whitelist", func(t *testing.T) {
		merged := stored.Merge(&types.DiscountEffectScope{
			Models: types.RuleItem{Mode: types.RuleItemTypeAny},
		})
		require.Equal(t, types.RuleItem{Mode: types.RuleItemTypeAny}, merged.Models)
	})

	t.Run("an empty slice clears the pinned rates", func(t *testing.T) {
		merged := stored.Merge(&types.DiscountEffectScope{
			ModelRates: []types.ModelRate{},
		})
		require.NotNil(t, merged.ModelRates)
		require.Len(t, merged.ModelRates, 0)
	})
}
