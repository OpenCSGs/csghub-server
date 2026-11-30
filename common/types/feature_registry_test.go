package types

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

var featureKeySegment = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// legacyFeatureKeys predate the "<namespace>.<category>.<name>" rule. They are
// already carried by signed licenses and read by deployed servers, so they
// keep their keys. Do not add to this list.
var legacyFeatureKeys = map[string]bool{"feature.audit_log": true}

func TestFeatureCatalogIsValid(t *testing.T) {
	require.NoError(t, ValidateFeatureCatalog(FeatureDefinitions()))
	require.Equal(t, []FeatureDefinition{
		FeatureSystemAuditLog,
		FeatureAssetMirror,
		FeatureComputeManagement,
		FeatureLiteProviderPools,
		FeatureLiteObservability,
		FeatureLiteRemoteAPIKeys,
		FeatureLiteAIApps,
		FeatureLiteRealtimeVoice,
		FeatureLiteImageGeneration,
		QuotaLiteMaxProviderPools,
		QuotaLiteMaxDevices,
	}, FeatureDefinitions())
}

// TestFeatureCatalogRules enforces the catalog conventions documented in
// feature_catalog.go, so a new entry that breaks them fails here.
func TestFeatureCatalogRules(t *testing.T) {
	prefixes := map[string]string{}
	for _, p := range registry.products {
		if p.KeyPrefix != "" {
			prefixes[p.KeyPrefix] = p.Name
		}
	}
	keys := map[string]bool{}
	for _, p := range registry.products {
		categories := map[string]bool{}
		if p.KeyPrefix != "" {
			require.Empty(t, p.Categories, "%s owns a key segment and carries no categories", p.Name)
		}
		for _, c := range p.Categories {
			require.Regexp(t, featureKeySegment, c.ID)
			require.False(t, categories[c.ID], "duplicate category %s", c.ID)
			_, shadows := prefixes[c.ID]
			require.False(t, shadows, "category %s shadows a product key segment", c.ID)
			requireTexts(t, c.Text, false, p.Name+" category "+c.ID)
			categories[c.ID] = true
		}
		require.NotEmpty(t, p.Features, p.Name)
		for _, entry := range p.Features {
			def := entry.Definition
			namespace := "feature"
			if def.Type == FeatureTypeInt {
				namespace = "quota"
			}
			require.False(t, keys[def.Key], "key %s is used twice", def.Key)
			keys[def.Key] = true
			require.Contains(t, []FeatureStatus{FeatureStatusActive, FeatureStatusDeprecated}, entry.Status, def.Key)
			requireTexts(t, entry.Text, true, def.Key)
			if p.KeyPrefix == "" {
				require.True(t, categories[entry.Category], "%s: category %q is not declared", def.Key, entry.Category)
			} else {
				require.Empty(t, entry.Category, def.Key)
			}
			segments := strings.Split(def.Key, ".")
			require.Equal(t, namespace, segments[0], def.Key)
			if legacyFeatureKeys[def.Key] {
				require.Len(t, segments, 2, def.Key)
				require.Regexp(t, featureKeySegment, segments[1], def.Key)
				continue
			}
			require.Len(t, segments, 3, "%s must be <namespace>.<segment>.<name>", def.Key)
			require.Regexp(t, featureKeySegment, segments[1], def.Key)
			require.Regexp(t, featureKeySegment, segments[2], def.Key)
			if p.KeyPrefix != "" {
				require.Equal(t, p.KeyPrefix, segments[1], "%s must use the %s segment", def.Key, p.KeyPrefix)
			} else {
				require.Equal(t, entry.Category, segments[1], "%s must use its category segment", def.Key)
			}
		}
	}
}

func requireTexts(t *testing.T, text map[string]featureText, description bool, owner string) {
	t.Helper()
	require.Len(t, text, 3, owner)
	for _, lang := range []string{"en-US", "zh-CN", "zh-HK"} {
		require.NotEmpty(t, text[lang].Name, "%s: %s name", owner, lang)
		if description {
			require.NotEmpty(t, text[lang].Description, "%s: %s description", owner, lang)
		}
	}
}

// TestFeatureCatalogTextPerProduct pins one complete entry per product, so
// text written under the wrong language shows up in review of this test.
func TestFeatureCatalogTextPerProduct(t *testing.T) {
	require.Equal(t, map[string]featureText{
		"en-US": {Name: "Mirror management", Description: "Allow administration of repository mirrors, mirror sources and synchronization tasks."},
		"zh-CN": {Name: "镜像管理", Description: "允许管理仓库镜像、镜像源及同步任务。"},
		"zh-HK": {Name: "鏡像管理", Description: "允許管理倉庫鏡像、鏡像源及同步任務。"},
	}, registry.byKey[FeatureAssetMirror.Key].entry.Text)
	require.Equal(t, map[string]featureText{
		"en-US": {Name: "Maximum devices", Description: "Maximum number of devices a CSGLite license may activate."},
		"zh-CN": {Name: "设备数量上限", Description: "单个 CSGLite License 可激活的设备数量上限。"},
		"zh-HK": {Name: "裝置數量上限", Description: "單個 CSGLite License 可啟用的裝置數量上限。"},
	}, registry.byKey[QuotaLiteMaxDevices.Key].entry.Text)
}

func TestCSGLiteCatalogMatchesEnforcedConstants(t *testing.T) {
	require.Equal(t, "lite", registry.product(string(LicenseProductCSGLite)).KeyPrefix)
	require.Equal(t, strings.TrimSuffix(csgliteFeaturePrefix, "."), "feature."+registry.product(string(LicenseProductCSGLite)).KeyPrefix)
	require.Equal(t, CSGLiteMaxDevices, QuotaLiteMaxDevices.DefaultValue)
}

func TestFeatureDefinitionsForProduct(t *testing.T) {
	require.Equal(t, []FeatureDefinition{FeatureSystemAuditLog, FeatureAssetMirror, FeatureComputeManagement},
		FeatureDefinitionsForProduct(string(LicenseProductCSGHub)))
	require.Len(t, FeatureDefinitionsForProduct(string(LicenseProductCSGLite)), 8)
	require.Nil(t, FeatureDefinitionsForProduct("Unknown"))
}

func TestLocalizedFeatureCatalog(t *testing.T) {
	all := LocalizedFeatureCatalog("", "zh-CN")
	require.Len(t, all, len(FeatureDefinitions()))
	require.Equal(t, LicenseFeatureDefinitionResp{
		Key:          "feature.audit_log",
		Type:         FeatureTypeBoolean,
		DefaultValue: true,
		Product:      "CSGHub",
		Category:     "system",
		CategoryName: "系统",
		Status:       FeatureStatusActive,
		Name:         "审计日志",
		Description:  "允许访问审计日志功能。",
	}, all[0])

	lite := LocalizedFeatureCatalog("CSGLite", "zh-HK")
	require.Len(t, lite, 8)
	require.Equal(t, "CSGLite", lite[0].Product)
	require.Empty(t, lite[0].Category)

	// Accept-Language values are matched on their first tag.
	require.Equal(t, "鏡像管理", LocalizedFeatureCatalog("CSGHub", "zh-HK,zh;q=0.9")[1].Name)
	// Unsupported languages fall back to en-US.
	require.Equal(t, "Compute management", LocalizedFeatureCatalog("CSGHub", "fr-FR")[2].Name)
	require.Equal(t, "Compute", LocalizedFeatureCatalog("CSGHub", "")[2].CategoryName)

	require.Equal(t, []LicenseFeatureDefinitionResp{}, LocalizedFeatureCatalog("Unknown", "en-US"))
}

func TestValidateFeatureCatalog(t *testing.T) {
	valid := FeatureSystemAuditLog
	tests := []struct {
		name string
		defs []FeatureDefinition
	}{
		{name: "empty key", defs: []FeatureDefinition{{Type: FeatureTypeBoolean, DefaultValue: true}}},
		{name: "duplicate key", defs: []FeatureDefinition{valid, valid}},
		{name: "boolean namespace", defs: []FeatureDefinition{{Key: "quota.audit", Type: FeatureTypeBoolean, DefaultValue: true}}},
		{name: "integer namespace", defs: []FeatureDefinition{{Key: "feature.users", Type: FeatureTypeInt, DefaultValue: 1}}},
		{name: "boolean default", defs: []FeatureDefinition{{Key: "feature.audit", Type: FeatureTypeBoolean, DefaultValue: 1}}},
		{name: "integer default", defs: []FeatureDefinition{{Key: "quota.users", Type: FeatureTypeInt, DefaultValue: true}}},
		{name: "unsupported type", defs: []FeatureDefinition{{Key: "feature.audit", Type: "string", DefaultValue: true}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Error(t, ValidateFeatureCatalog(tt.defs))
		})
	}
}

func TestValidateRegisteredDefinition(t *testing.T) {
	require.NoError(t, ValidateRegisteredDefinition(FeatureSystemAuditLog))
	require.Error(t, ValidateRegisteredDefinition(FeatureDefinition{Key: "feature.audit_lgo", Type: FeatureTypeBoolean, DefaultValue: true}))

	modified := FeatureSystemAuditLog
	modified.DefaultValue = false
	require.Error(t, ValidateRegisteredDefinition(modified))

	// Reassigning the exported definition does not change the registry.
	original := FeatureSystemAuditLog
	FeatureSystemAuditLog.DefaultValue = false
	t.Cleanup(func() { FeatureSystemAuditLog = original })
	require.NoError(t, ValidateRegisteredDefinition(original))
	require.Error(t, ValidateRegisteredDefinition(FeatureSystemAuditLog))
}
