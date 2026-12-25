package types

// SecurityScanAdminAsset identifies an asset's administrator route and permission.
type SecurityScanAdminAsset struct {
	RepoType   RepositoryType
	Path       string
	Permission AdminPermission
}

// SecurityScanAdminAssets returns the administrator surfaces for scannable assets.
func SecurityScanAdminAssets() []SecurityScanAdminAsset {
	return []SecurityScanAdminAsset{
		{ModelRepo, "/admin/asset/model/models", AdminAssetModel},
		{CodeRepo, "/admin/asset/code/codes", AdminAssetCode},
		{MCPServerRepo, "/admin/asset/mcp/mcps", AdminAssetMCP},
		{SkillRepo, "/admin/asset/skill/skills", AdminAssetSkill},
		{SpaceRepo, "/admin/asset/space/spaces", AdminAssetSpace},
	}
}

// MessageScenarioSecurityScanRisk sends an email for a completed risky report.
const MessageScenarioSecurityScanRisk MessageScenario = "security-scan-risk"
