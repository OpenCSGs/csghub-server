package types

// This file is the license feature catalog: every feature flag and limit a
// license can carry. It is compiled into the binary on purpose, so a
// self-hosted customer cannot add a feature or change a default through the
// database, configuration or the file system.
//
// Adding an entry: declare the definition, add it to its product table with
// a category (CSGHub), status and en-US/zh-CN/zh-HK text, and implement its
// enforcement point. Only enforced features belong here. Keys are permanent
// once a license carries them: signed licenses and deployed servers both
// depend on the exact key, so a key is never renamed.
//
// Key rules (checked by TestFeatureCatalogRules):
//   - CSGHub: "<namespace>.<category>.<name>", category declared in the table.
//     feature.audit_log predates this rule and keeps its key; its category
//     comes from the table.
//   - CSGLite: "<namespace>.lite.<name>"; CSGLite owns the "lite" segment.
//   - namespace is "feature" for boolean flags and "quota" for integer limits.

// CSGHub feature flags.
var (
	// FeatureSystemAuditLog gates audit log access.
	FeatureSystemAuditLog = FeatureDefinition{Key: "feature.audit_log", Type: FeatureTypeBoolean, DefaultValue: true}
	// FeatureAssetMirror gates mirror administration (asset/mirror).
	FeatureAssetMirror = FeatureDefinition{Key: "feature.asset.mirror", Type: FeatureTypeBoolean, DefaultValue: true}
	// FeatureComputeManagement gates cluster, node and instance administration (compute/cluster, compute/node, compute/instance).
	FeatureComputeManagement = FeatureDefinition{Key: "feature.compute.management", Type: FeatureTypeBoolean, DefaultValue: true}
)

// CSGLite feature flags and limits.
// CSGLite (github.com/opencsgs/csglite) verifies licenses signed by this
// issuer with Product "CSGLite". Its keys carry a "lite." product segment so
// they cannot collide with CSGHub's own flags in this flat namespace, and they
// must match internal/license/features.go in the csglite repository verbatim.
var (
	FeatureLiteProviderPools   = FeatureDefinition{Key: "feature.lite.provider_pools", Type: FeatureTypeBoolean, DefaultValue: true}
	FeatureLiteObservability   = FeatureDefinition{Key: "feature.lite.observability", Type: FeatureTypeBoolean, DefaultValue: true}
	FeatureLiteRemoteAPIKeys   = FeatureDefinition{Key: "feature.lite.remote_api_keys", Type: FeatureTypeBoolean, DefaultValue: true}
	FeatureLiteAIApps          = FeatureDefinition{Key: "feature.lite.ai_apps", Type: FeatureTypeBoolean, DefaultValue: true}
	FeatureLiteRealtimeVoice   = FeatureDefinition{Key: "feature.lite.realtime_voice", Type: FeatureTypeBoolean, DefaultValue: true}
	FeatureLiteImageGeneration = FeatureDefinition{Key: "feature.lite.image_generation", Type: FeatureTypeBoolean, DefaultValue: true}
	// QuotaLiteMaxProviderPools caps configured provider pools; 0 means unlimited.
	QuotaLiteMaxProviderPools = FeatureDefinition{Key: "quota.lite.max_provider_pools", Type: FeatureTypeInt, DefaultValue: 0}
	// QuotaLiteMaxDevices caps the number of devices a CSGLite license may
	// activate. The value is published so the license issuer UI can display it;
	// the server always enforces types.CSGLiteMaxDevices and ignores any Extra
	// override carried by a license.
	QuotaLiteMaxDevices = FeatureDefinition{Key: "quota.lite.max_devices", Type: FeatureTypeInt, DefaultValue: CSGLiteMaxDevices}
)

// featureProducts returns the catalog in listing order. It is evaluated once
// when the registry is built; the registry keeps copies of the definitions,
// so reassigning an exported definition cannot alter the catalog.
func featureProducts() []featureProduct {
	return []featureProduct{
		{
			Name: string(LicenseProductCSGHub),
			Categories: []featureCategory{
				{ID: "system", Text: map[string]featureText{
					"en-US": {Name: "System"},
					"zh-CN": {Name: "系统"},
					"zh-HK": {Name: "系統"},
				}},
				{ID: "asset", Text: map[string]featureText{
					"en-US": {Name: "Assets"},
					"zh-CN": {Name: "资产"},
					"zh-HK": {Name: "資產"},
				}},
				{ID: "compute", Text: map[string]featureText{
					"en-US": {Name: "Compute"},
					"zh-CN": {Name: "算力"},
					"zh-HK": {Name: "算力"},
				}},
			},
			Features: []featureEntry{
				{
					Definition: FeatureSystemAuditLog,
					Category:   "system",
					Status:     FeatureStatusActive,
					Text: map[string]featureText{
						"en-US": {Name: "Audit log", Description: "Allow access to audit log functionality."},
						"zh-CN": {Name: "审计日志", Description: "允许访问审计日志功能。"},
						"zh-HK": {Name: "審計日誌", Description: "允許存取審計日誌功能。"},
					},
				},
				{
					Definition: FeatureAssetMirror,
					Category:   "asset",
					Status:     FeatureStatusActive,
					Text: map[string]featureText{
						"en-US": {Name: "Mirror management", Description: "Allow administration of repository mirrors, mirror sources and synchronization tasks."},
						"zh-CN": {Name: "镜像管理", Description: "允许管理仓库镜像、镜像源及同步任务。"},
						"zh-HK": {Name: "鏡像管理", Description: "允許管理倉庫鏡像、鏡像源及同步任務。"},
					},
				},
				{
					Definition: FeatureComputeManagement,
					Category:   "compute",
					Status:     FeatureStatusActive,
					Text: map[string]featureText{
						"en-US": {Name: "Compute management", Description: "Allow administration of compute clusters, nodes and running instances."},
						"zh-CN": {Name: "算力管理", Description: "允许管理算力集群、节点及运行实例。"},
						"zh-HK": {Name: "算力管理", Description: "允許管理算力叢集、節點及運行實例。"},
					},
				},
			},
		},
		{
			Name:      string(LicenseProductCSGLite),
			KeyPrefix: "lite",
			Features: []featureEntry{
				{
					Definition: FeatureLiteProviderPools,
					Status:     FeatureStatusActive,
					Text: map[string]featureText{
						"en-US": {Name: "Provider pools and semantic routing", Description: "Allow CSGLite to group third-party model providers into pools with semantic routing."},
						"zh-CN": {Name: "Provider 池与语义路由", Description: "允许 CSGLite 将第三方模型 Provider 组成池并启用语义路由。"},
						"zh-HK": {Name: "Provider 池與語義路由", Description: "允許 CSGLite 將第三方模型 Provider 組成池並啟用語義路由。"},
					},
				},
				{
					Definition: FeatureLiteObservability,
					Status:     FeatureStatusActive,
					Text: map[string]featureText{
						"en-US": {Name: "Observability", Description: "Allow CSGLite request tracing, trace inspection and dataset export from observed requests."},
						"zh-CN": {Name: "可观测性", Description: "允许 CSGLite 记录请求追踪、查看 Trace 并从请求记录导出数据集。"},
						"zh-HK": {Name: "可觀測性", Description: "允許 CSGLite 記錄請求追蹤、查看 Trace 並從請求記錄匯出資料集。"},
					},
				},
				{
					Definition: FeatureLiteRemoteAPIKeys,
					Status:     FeatureStatusActive,
					Text: map[string]featureText{
						"en-US": {Name: "Remote API key authentication", Description: "Allow CSGLite to enforce API keys for remote callers and report per-key usage."},
						"zh-CN": {Name: "远程 API Key 鉴权", Description: "允许 CSGLite 对远程调用强制 API Key 鉴权并统计每个 Key 的用量。"},
						"zh-HK": {Name: "遠端 API Key 鑑權", Description: "允許 CSGLite 對遠端呼叫強制 API Key 鑑權並統計每個 Key 的用量。"},
					},
				},
				{
					Definition: FeatureLiteAIApps,
					Status:     FeatureStatusActive,
					Text: map[string]featureText{
						"en-US": {Name: "AI Apps", Description: "Allow CSGLite to install and manage enterprise agent applications."},
						"zh-CN": {Name: "AI 应用", Description: "允许 CSGLite 安装和管理企业 Agent 应用。"},
						"zh-HK": {Name: "AI 應用", Description: "允許 CSGLite 安裝和管理企業 Agent 應用。"},
					},
				},
				{
					Definition: FeatureLiteRealtimeVoice,
					Status:     FeatureStatusActive,
					Text: map[string]featureText{
						"en-US": {Name: "Realtime voice", Description: "Allow the CSGLite realtime speech (ASR + TTS) API."},
						"zh-CN": {Name: "实时语音", Description: "允许 CSGLite 的实时语音（ASR + TTS）接口。"},
						"zh-HK": {Name: "即時語音", Description: "允許 CSGLite 的即時語音（ASR + TTS）介面。"},
					},
				},
				{
					Definition: FeatureLiteImageGeneration,
					Status:     FeatureStatusActive,
					Text: map[string]featureText{
						"en-US": {Name: "Image generation", Description: "Allow CSGLite image generation and editing."},
						"zh-CN": {Name: "图像生成", Description: "允许 CSGLite 的图像生成与编辑功能。"},
						"zh-HK": {Name: "圖像生成", Description: "允許 CSGLite 的圖像生成與編輯功能。"},
					},
				},
				{
					Definition: QuotaLiteMaxProviderPools,
					Status:     FeatureStatusActive,
					Text: map[string]featureText{
						"en-US": {Name: "Maximum provider pools", Description: "Maximum number of provider pools a CSGLite instance may configure; 0 means unlimited."},
						"zh-CN": {Name: "Provider 池数量上限", Description: "单个 CSGLite 实例可配置的 Provider 池数量上限，0 表示不限。"},
						"zh-HK": {Name: "Provider 池數量上限", Description: "單個 CSGLite 實例可設定的 Provider 池數量上限，0 表示不限。"},
					},
				},
				{
					Definition: QuotaLiteMaxDevices,
					Status:     FeatureStatusActive,
					Text: map[string]featureText{
						"en-US": {Name: "Maximum devices", Description: "Maximum number of devices a CSGLite license may activate."},
						"zh-CN": {Name: "设备数量上限", Description: "单个 CSGLite License 可激活的设备数量上限。"},
						"zh-HK": {Name: "裝置數量上限", Description: "單個 CSGLite License 可啟用的裝置數量上限。"},
					},
				},
			},
		},
	}
}
