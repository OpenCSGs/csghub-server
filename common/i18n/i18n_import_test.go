package i18n

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestUserErrorTranslationKeys requires numeric user error codes in every supported language resource.
func TestUserErrorTranslationKeys(t *testing.T) {
	for _, lang := range []string{"en-US", "zh-CN", "zh-HK"} {
		t.Run(lang, func(t *testing.T) {
			data, err := i18nConfigFiles.ReadFile(lang + "/err_user.json")
			require.NoError(t, err)
			var messages map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(data, &messages))
			for key := range messages {
				require.Regexp(t, `^error\.USER-ERR-[0-9]+$`, key)
			}
			for _, code := range []string{"26", "27", "28", "29", "30", "32", "33"} {
				require.Contains(t, messages, "error.USER-ERR-"+code)
			}
		})
	}
}

func TestInitLocalizersFromEmbedFile_DiscountWindowOverlap(t *testing.T) {
	InitLocalizersFromEmbedFile()

	// The admin discount form reports a duplicate discount through this code,
	// so every supported language must carry the message.
	cases := map[string]string{
		"en-US": "The user or organization already has a discount in the selected time range",
		"zh-CN": "该用户或组织在所选时间段内已存在折扣",
		"zh-HK": "該使用者或組織在所選時間段內已存在折扣",
	}
	for lang, want := range cases {
		t.Run(lang, func(t *testing.T) {
			got, ok := TranslateText(lang, "error.ACT-ERR-8", "ACT-ERR-8")
			require.True(t, ok, "translation missing for ACT-ERR-8 in %s", lang)
			require.Equal(t, want, got)
		})
	}
}

func TestInitLocalizersFromEmbedFile_ImportErrors(t *testing.T) {
	InitLocalizersFromEmbedFile()

	cases := []struct {
		lang string
		code string
		want string
	}{
		{"en-US", "IMPORT-ERR-0", "The provided address is not a valid GitLab instance"},
		{"en-US", "IMPORT-ERR-1", "The GitLab instance is unreachable"},
		{"en-US", "IMPORT-ERR-2", "The access token is invalid or has expired. Please generate a new token and try again."},
		{"en-US", "IMPORT-ERR-3", "The access token does not have enough permission. Use a token with the read_api or api scope."},
		{"en-US", "IMPORT-ERR-4", "GitLab denied access. Check the account status, SSO enforcement, or IP allowlist."},
		{"zh-CN", "IMPORT-ERR-0", "提供的地址不是有效的 GitLab 实例"},
		{"zh-CN", "IMPORT-ERR-1", "无法访问 GitLab 实例"},
		{"zh-CN", "IMPORT-ERR-2", "访问令牌无效或已过期，请重新生成令牌后重试"},
		{"zh-CN", "IMPORT-ERR-3", "访问令牌权限不足，请使用具有 read_api 或 api scope 的 Personal Access Token"},
		{"zh-CN", "IMPORT-ERR-4", "GitLab 拒绝访问，请检查账号状态、SSO 限制或 IP 白名单"},
		{"zh-HK", "IMPORT-ERR-0", "提供的地址不是有效的 GitLab 實例"},
		{"zh-HK", "IMPORT-ERR-1", "無法訪問 GitLab 實例"},
		{"zh-HK", "IMPORT-ERR-2", "訪問令牌無效或已過期，請重新生成令牌後重試"},
		{"zh-HK", "IMPORT-ERR-3", "訪問令牌權限不足，請使用具有 read_api 或 api scope 的 Personal Access Token"},
		{"zh-HK", "IMPORT-ERR-4", "GitLab 拒絕訪問，請檢查帳號狀態、SSO 限制或 IP 白名單"},
	}
	for _, c := range cases {
		t.Run(c.lang+"/"+c.code, func(t *testing.T) {
			got, ok := TranslateText(c.lang, "error."+c.code, c.code)
			require.True(t, ok, "translation missing for %s", c.code)
			require.Equal(t, c.want, got)
		})
	}
}

// TestAPIKeyLimitTranslations verifies the fixed message in every supported locale.
func TestAPIKeyLimitTranslations(t *testing.T) {
	InitLocalizersFromEmbedFile()
	for lang, want := range map[string]string{
		"en-US": "API key limit reached. Delete an unused key and try again.",
		"zh-CN": "API Key 数量已达上限，请删除不再使用的 Key 后重试。",
		"zh-HK": "API Key 數量已達上限，請刪除不再使用的 Key 後重試。",
	} {
		t.Run(lang, func(t *testing.T) {
			got, ok := TranslateText(lang, "error.USER-ERR-31", "missing")
			require.True(t, ok)
			require.Equal(t, want, got)
		})
	}
}

// TestLicenseAlreadyImportedTranslations verifies the duplicate-import message
// in every supported locale.
func TestLicenseAlreadyImportedTranslations(t *testing.T) {
	InitLocalizersFromEmbedFile()
	for lang, want := range map[string]string{
		"en-US": "License already imported, delete the existing license before importing it again",
		"zh-CN": "许可证已导入，请先删除已有许可证再重新导入",
		"zh-HK": "許可證已匯入，請先刪除現有許可證再重新匯入",
	} {
		t.Run(lang, func(t *testing.T) {
			got, ok := TranslateText(lang, "error.LICENSE-ERR-8", "missing")
			require.True(t, ok)
			require.Equal(t, want, got)
		})
	}
}

// TestAdminRoleInUseTranslations checks the deletion conflict message in each supported locale.
func TestAdminRoleInUseTranslations(t *testing.T) {
	InitLocalizersFromEmbedFile()
	for lang, want := range map[string]string{
		"en-US": "This role is still assigned to administrators. Remove their assignments before deleting it.",
		"zh-CN": "仍有管理员拥有此角色，请先移除这些管理员的角色分配，再删除角色。",
		"zh-HK": "仍有管理員擁有此角色，請先移除這些管理員的角色指派，再刪除角色。",
	} {
		got, ok := TranslateText(lang, "error.SYS-ERR-10", "missing")
		require.True(t, ok, lang)
		require.Equal(t, want, got, lang)
	}
}
