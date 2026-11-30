package errorx

import "fmt"

const errImportPrefix = "IMPORT-ERR"

const (
	importGitlabInstanceInvalid = iota
	importGitlabInstanceUnreachable
	importGitlabInstanceUnauthorized
	importGitlabInstanceInsufficientScope
	importGitlabInstanceAccessDenied
)

var (
	// ErrImportGitlabInstanceInvalid indicates that the provided base URL is not a valid GitLab instance.
	//
	// Description: The provided base URL is not a valid GitLab instance. The GitLab version endpoint did not return a recognizable GitLab response.
	//
	// Description_ZH: 提供的地址不是有效的 GitLab 实例。GitLab 版本接口未返回可识别的 GitLab 响应。
	//
	// en-US: The provided address is not a valid GitLab instance
	//
	// zh-CN: 提供的地址不是有效的 GitLab 实例
	//
	// zh-HK: 提供的地址不是有效的 GitLab 實例
	ErrImportGitlabInstanceInvalid error = CustomError{prefix: errImportPrefix, code: importGitlabInstanceInvalid}

	// ErrImportGitlabInstanceUnreachable indicates that the GitLab instance could not be reached.
	//
	// Description: The GitLab instance could not be reached. The request to the GitLab version endpoint failed due to a network or URL error.
	//
	// Description_ZH: 无法访问 GitLab 实例。由于网络或地址错误，请求 GitLab 版本接口失败。
	//
	// en-US: The GitLab instance is unreachable
	//
	// zh-CN: 无法访问 GitLab 实例
	//
	// zh-HK: 無法訪問 GitLab 實例
	ErrImportGitlabInstanceUnreachable error = CustomError{prefix: errImportPrefix, code: importGitlabInstanceUnreachable}

	// ErrImportGitlabInstanceUnauthorized indicates that the access token was rejected by the GitLab instance.
	//
	// Description: The access token was rejected by the GitLab instance. The GitLab version endpoint returned HTTP 401, which means the token is invalid, expired, or revoked.
	//
	// Description_ZH: 访问令牌被 GitLab 实例拒绝。GitLab 版本接口返回 401，表示令牌无效、已过期或已被撤销。
	//
	// en-US: The access token is invalid or has expired. Please generate a new token and try again.
	//
	// zh-CN: 访问令牌无效或已过期，请重新生成令牌后重试
	//
	// zh-HK: 訪問令牌無效或已過期，請重新生成令牌後重試
	ErrImportGitlabInstanceUnauthorized error = CustomError{prefix: errImportPrefix, code: importGitlabInstanceUnauthorized}

	// ErrImportGitlabInstanceInsufficientScope indicates that the token is valid but lacks the required API scope.
	//
	// Description: The access token was accepted but does not carry the scope required to read the GitLab API. GitLab returned HTTP 403 with an insufficient_scope error.
	//
	// Description_ZH: 访问令牌有效但权限范围不足。GitLab 返回 403 和 insufficient_scope 错误。
	//
	// en-US: The access token does not have enough permission. Use a token with the read_api or api scope.
	//
	// zh-CN: 访问令牌权限不足，请使用具有 read_api 或 api scope 的 Personal Access Token
	//
	// zh-HK: 訪問令牌權限不足，請使用具有 read_api 或 api scope 的 Personal Access Token
	ErrImportGitlabInstanceInsufficientScope error = CustomError{prefix: errImportPrefix, code: importGitlabInstanceInsufficientScope}

	// ErrImportGitlabInstanceAccessDenied indicates that GitLab denied the request for a reason other than token validity or scope.
	//
	// Description: GitLab returned HTTP 403 without an insufficient_scope marker. The account may be blocked, the instance may enforce SSO, or an IP allowlist may reject the caller.
	//
	// Description_ZH: GitLab 返回 403 但没有 insufficient_scope 标记。可能是账号被禁用、实例强制 SSO，或 IP 白名单拒绝了调用方。
	//
	// en-US: GitLab denied access. Check the account status, SSO enforcement, or IP allowlist.
	//
	// zh-CN: GitLab 拒绝访问，请检查账号状态、SSO 限制或 IP 白名单
	//
	// zh-HK: GitLab 拒絕訪問，請檢查帳號狀態、SSO 限制或 IP 白名單
	ErrImportGitlabInstanceAccessDenied error = CustomError{prefix: errImportPrefix, code: importGitlabInstanceAccessDenied}
)

// ImportGitlabInstanceInvalid wraps a non-GitLab base URL with the provided address as context.
func ImportGitlabInstanceInvalid(baseURL string, cause error) error {
	return CustomError{
		prefix:  errImportPrefix,
		code:    importGitlabInstanceInvalid,
		err:     fmt.Errorf("the address %q is not a valid gitlab instance: %w", baseURL, cause),
		context: Ctx().Set("base_url", baseURL),
	}
}

// ImportGitlabInstanceUnreachable wraps a network or URL error encountered while reaching the GitLab instance.
func ImportGitlabInstanceUnreachable(baseURL string, cause error) error {
	return CustomError{
		prefix:  errImportPrefix,
		code:    importGitlabInstanceUnreachable,
		err:     fmt.Errorf("failed to reach gitlab instance at %q: %w", baseURL, cause),
		context: Ctx().Set("base_url", baseURL),
	}
}

// ImportGitlabInstanceUnauthorized wraps a 401 response: the token is invalid, expired, or revoked.
func ImportGitlabInstanceUnauthorized(baseURL string, statusCode int, detail string, cause error) error {
	return importGitlabInstanceAuthError(
		importGitlabInstanceUnauthorized,
		fmt.Errorf("gitlab instance at %q rejected the access token (status %d): %w", baseURL, statusCode, cause),
		baseURL, statusCode, detail,
	)
}

// ImportGitlabInstanceInsufficientScope wraps a 403 response carrying GitLab's insufficient_scope marker.
func ImportGitlabInstanceInsufficientScope(baseURL string, statusCode int, detail string, cause error) error {
	return importGitlabInstanceAuthError(
		importGitlabInstanceInsufficientScope,
		fmt.Errorf("gitlab instance at %q rejected the access token scope (status %d): %w", baseURL, statusCode, cause),
		baseURL, statusCode, detail,
	)
}

// ImportGitlabInstanceAccessDenied wraps a 403 response without the insufficient_scope marker.
func ImportGitlabInstanceAccessDenied(baseURL string, statusCode int, detail string, cause error) error {
	return importGitlabInstanceAuthError(
		importGitlabInstanceAccessDenied,
		fmt.Errorf("gitlab instance at %q denied access (status %d): %w", baseURL, statusCode, cause),
		baseURL, statusCode, detail,
	)
}

// importGitlabInstanceAuthError builds an authorization error with actionable context.
// The detail is the GitLab error text and never contains the access token.
func importGitlabInstanceAuthError(code int, cause error, baseURL string, statusCode int, detail string) error {
	ctx := Ctx().Set("base_url", baseURL)
	if statusCode != 0 {
		ctx = ctx.Set("status_code", statusCode)
	}
	if detail != "" {
		ctx = ctx.Set("detail", detail)
	}
	return CustomError{
		prefix:  errImportPrefix,
		code:    code,
		err:     cause,
		context: ctx,
	}
}
