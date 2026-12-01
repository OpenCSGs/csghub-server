package errorx

import (
	"errors"
	"fmt"
)

const errUserPrefix = "USER-ERR"

const (
	needPhone = iota
	needDifferentPhone
	phoneAlreadyExistsInSSO
	forbidChangePhone
	failedToUpdatePhone
	forbidSendPhoneVerifyCodeFrequently
	failedSendPhoneVerifyCode
	phoneVerifyCodeExpiredOrNotFound
	phoneVerifyCodeInvalid
	verificationCodeRequired
	verificationCodeLengthInvalid
	invalidPhoneNumber
	usernameExists
	emailExists
	adminUserCannotBeDeleted
	userHasOrganizations
	userHasDeployments
	userHasBills
	userEmailEmpty
	uuidConflict
	namespaceAlreadyExists
	tagIDsNotExist
	// Identity codes are appended to preserve the existing user error codes.
	identityInput
	identityNotFound
	identityConflict
	identityThrottled
	identityUnavailable
	identityRejected
	identityInitializationTimeout
	identityResultPending
	identityExpired
	apiKeyLimitReached
	accessTokenLimitReached
	accessTokenNameExists
)

var (
	// phone number is required
	//
	// Description: The request must include a phone number in the header or body to identify the target account.
	//
	// Description_ZH: 请求必须在请求头或正文中包含电话号码以识别目标账户。
	//
	// en-US: Phone number is required
	//
	// zh-CN: 需要提供电话号码
	//
	// zh-HK: 需要電話號碼
	ErrNeedPhone error = CustomError{prefix: errUserPrefix, code: needPhone}
	// new phone number must be different from current phone number
	//
	// Description: The new phone number must be different from the current phone number.
	//
	// Description_ZH: 新电话号码必须与当前电话号码不同。
	//
	// en-US: New phone number must be different from current phone number
	//
	// zh-CN: 新电话号码必须与当前电话号码不同
	//
	// zh-HK: 新電話號碼必須與當前電話號碼不同
	ErrNeedDifferentPhone error = CustomError{prefix: errUserPrefix, code: needDifferentPhone}
	// new phone number already exists in sso service
	//
	// Description: The new phone number already exists in sso service.
	//
	// Description_ZH: 新电话号码已经存在于sso服务中。
	//
	// en-US: New phone number already exists in sso service
	//
	// zh-CN: 新电话号码已经存在于sso服务中
	//
	// zh-HK: 新電話號碼已經存在於sso服務中
	ErrPhoneAlreadyExistsInSSO error = CustomError{prefix: errUserPrefix, code: phoneAlreadyExistsInSSO}
	// forbid change phone number
	//
	// Description: The phone number cannot be changed.
	//
	// Description_ZH: 电话号码不能被更改。
	//
	// en-US: Forbid change phone number
	//
	// zh-CN: 禁止更改电话号码
	//
	// zh-HK: 禁止更改電話號碼
	ErrForbidChangePhone error = CustomError{prefix: errUserPrefix, code: forbidChangePhone}
	// failed to update phone number
	//
	// Description: Failed to update phone number.
	//
	// Description_ZH: 更新电话号码失败。
	//
	// en-US: Failed to update phone number
	//
	// zh-CN: 更新电话号码失败
	//
	// zh-HK: 更新電話號碼失敗
	ErrFailedToUpdatePhone error = CustomError{prefix: errUserPrefix, code: failedToUpdatePhone}
	// forbid send phone verify code frequently
	//
	// Description: Send phone verify code frequently.
	//
	// Description_ZH: 发送手机验证码过于频繁。
	//
	// en-US: Forbid send phone verify code frequently
	//
	// zh-CN: 禁止频繁发送手机验证码
	//
	// zh-HK: 禁止頻繁發送手機驗證碼
	ErrForbidSendPhoneVerifyCodeFrequently error = CustomError{prefix: errUserPrefix, code: forbidSendPhoneVerifyCodeFrequently}
	// failed to send phone verify code
	//
	// Description: Failed to send phone verify code.
	//
	// Description_ZH: 发送手机验证码失败。
	//
	// en-US: Failed to send phone verify code
	//
	// zh-CN: 发送手机验证码失败
	//
	// zh-HK: 發送手機驗證碼失敗
	ErrFailedSendPhoneVerifyCode error = CustomError{prefix: errUserPrefix, code: failedSendPhoneVerifyCode}
	// phone verify code expired or not found
	//
	// Description: Phone verify code expired or not found.
	//
	// Description_ZH: 手机验证码已过期或不存在。
	//
	// en-US: Phone verify code expired or not found
	//
	// zh-CN: 手机验证码已过期或不存在
	//
	// zh-HK: 手機驗證碼已過期或不存在
	ErrPhoneVerifyCodeExpiredOrNotFound error = CustomError{prefix: errUserPrefix, code: phoneVerifyCodeExpiredOrNotFound}
	// phone verify code is invalid
	//
	// Description: Phone verify code is invalid.
	//
	// Description_ZH: 手机验证码无效。
	//
	// en-US: Phone verify code is invalid
	//
	// zh-CN: 手机验证码无效
	//
	// zh-HK: 手機驗證碼無效
	ErrPhoneVerifyCodeInvalid error = CustomError{prefix: errUserPrefix, code: phoneVerifyCodeInvalid}

	// verification code can not be empty
	//
	// Description: Verification code can not be empty.
	//
	// Description_ZH: 验证码不能为空。
	//
	// en-US: Verification code can not be empty
	//
	// zh-CN: 验证码不能为空
	//
	// zh-HK: 驗證碼不能為空
	ErrVerificationCodeRequired error = CustomError{prefix: errUserPrefix, code: verificationCodeRequired}
	// verification code length must be 6
	//
	// Description: Verification code length must be 6.
	//
	// Description_ZH: 验证码长度必须为6。
	//
	// en-US: Verification code length must be 6
	//
	// zh-CN: 验证码长度必须为6
	//
	// zh-HK: 驗證碼長度必須為6
	ErrVerificationCodeLength error = CustomError{prefix: errUserPrefix, code: verificationCodeLengthInvalid}
	// invalid phone number
	//
	// Description: Invalid phone number.
	//
	// Description_ZH: 无效的电话号码。
	//
	// en-US: Invalid phone number
	//
	// zh-CN: 无效的电话号码
	//
	// zh-HK: 無效的電話號碼
	ErrInvalidPhoneNumber error = CustomError{prefix: errUserPrefix, code: invalidPhoneNumber}
	// username already exists
	//
	// Description: The username provided already exists in the system.
	//
	// Description_ZH: 提供的用户名已存在于系统中。
	//
	// en-US: Username already exists
	//
	// zh-CN: 用户名已存在
	//
	// zh-HK: 用戶名已存在
	ErrUsernameExists error = CustomError{prefix: errUserPrefix, code: usernameExists}

	// email already exists in the system
	//
	// Description: The email address provided already exists in the system.
	//
	// Description_ZH: 提供的电子邮件地址已存在于系统中。
	//
	// en-US: Email already exists
	//
	// zh-CN: 邮箱已存在
	//
	// zh-HK: 電郵已存在
	ErrEmailExists error = CustomError{prefix: errUserPrefix, code: emailExists}
	// admin user cannot be deleted
	//
	// Description: The admin user cannot be deleted.
	//
	// Description_ZH: 管理员用户不能被删除。
	//
	// en-US: Admin user cannot be deleted
	//
	// zh-CN: 管理员用户不能被删除
	//
	// zh-HK: 管理員用戶不能被刪除
	ErrAdminUserCannotBeDeleted error = CustomError{prefix: errUserPrefix, code: adminUserCannotBeDeleted}
	// user administers organizations and cannot be deleted
	//
	// Description: The user who administers organizations cannot be deleted.
	//
	// Description_ZH: 担任组织管理员的用户不能被删除。
	//
	// en-US: User who administers organizations cannot be deleted
	//
	// zh-CN: 担任组织管理员的用户不能被删除
	//
	// zh-HK: 擔任組織管理員的用戶不能被刪除
	ErrUserHasOrganizations error = CustomError{prefix: errUserPrefix, code: userHasOrganizations}
	// user has deployments can not be deleted
	//
	// Description: The user who owns deployments cannot be deleted.
	//
	// Description_ZH: 拥有部署资源的用户不能被删除。
	//
	// en-US: User who owns deployments cannot be deleted
	//
	// zh-CN: 拥有部署资源的用户不能被删除
	//
	// zh-HK: 擁有部署資源的用戶不能被刪除
	ErrUserHasDeployments error = CustomError{prefix: errUserPrefix, code: userHasDeployments}
	// user has bills can not be deleted
	//
	// Description: The user who owns bills cannot be deleted.
	//
	// Description_ZH: 拥有账单的用户不能被删除。
	//
	// en-US: User who owns bills cannot be deleted
	//
	// zh-CN: 拥有账单的用户不能被删除
	//
	// zh-HK: 擁有賬單的用戶不能被刪除
	ErrUserHasBills error = CustomError{prefix: errUserPrefix, code: userHasBills}

	// Description: User email is empty.
	//
	// Description_ZH: 用户邮箱未设置
	//
	// en-US: User email is empty
	//
	// zh-CN: 用户邮箱未设置
	//
	// zh-HK: 用戶郵箱未設置
	ErrUserEmailEmpty error = CustomError{prefix: errUserPrefix, code: userEmailEmpty}

	// uuid conflict with existing user
	//
	// Description: The UUID generated for the organization already exists in the system.
	//
	// Description_ZH: 组织生成的UUID已存在于系统中
	//
	// en-US: UUID conflict with existing user
	//
	// zh-CN: UUID与现有用户冲突
	//
	// zh-HK: UUID與現有用戶衝突
	ErrUUIDConflict error = CustomError{prefix: errUserPrefix, code: uuidConflict}

	// namespace already exists
	//
	// Description: The namespace already exists in the system.
	//
	// Description_ZH: 命名空间已存在于系统中。
	//
	// en-US: Namespace already exists
	//
	// zh-CN: 命名空间已存在
	//
	// zh-HK: 命名空間已存在
	ErrNamespaceAlreadyExists error = CustomError{prefix: errUserPrefix, code: namespaceAlreadyExists}
	// some of the provided tag IDs do not exist in the system
	//
	// Description: One or more of the provided tag IDs do not exist in the system. Please verify all tag IDs are valid.
	//
	// Description_ZH: 提供的一个或多个标签ID不存在，请确认所有标签ID均有效。
	//
	// en-US: Some tag IDs do not exist
	//
	// zh-CN: 部分标签ID不存在
	//
	// zh-HK: 部分標籤ID不存在
	ErrTagIDsNotExist error = CustomError{prefix: errUserPrefix, code: tagIDsNotExist}
	// ErrIdentityInput identifies invalid name or identity card input.
	ErrIdentityInput error = CustomError{prefix: errUserPrefix, code: identityInput}
	// ErrIdentityNotFound hides identity records not owned by the authenticated user.
	ErrIdentityNotFound error = CustomError{prefix: errUserPrefix, code: identityNotFound}
	// ErrIdentityConflict identifies an approved identity or a stale generation update.
	ErrIdentityConflict error = CustomError{prefix: errUserPrefix, code: identityConflict}
	// ErrIdentityThrottled asks the client to wait before another identity request.
	ErrIdentityThrottled error = CustomError{prefix: errUserPrefix, code: identityThrottled}
	// ErrIdentityUnavailable safely represents internal identity service failures.
	ErrIdentityUnavailable = CustomError{prefix: errUserPrefix, code: identityUnavailable}
	// ErrIdentityRejected identifies rejected initialization data or an invalid initialization flow.
	ErrIdentityRejected = CustomError{prefix: errUserPrefix, code: identityRejected}
	// ErrIdentityInitializationTimeout identifies an initialization retry window that has elapsed.
	ErrIdentityInitializationTimeout = CustomError{prefix: errUserPrefix, code: identityInitializationTimeout}
	// ErrIdentityResultPending supplies a localization code for an unconfirmed, nonterminal result.
	ErrIdentityResultPending = CustomError{prefix: errUserPrefix, code: identityResultPending}
	// ErrIdentityExpired identifies an authenticated provider expiry result.
	ErrIdentityExpired = CustomError{prefix: errUserPrefix, code: identityExpired}

	// ErrAPIKeyLimitReached reports that a namespace cannot create another custom API key.
	//
	// en-US: API key limit reached. Delete an unused key and try again.
	//
	// zh-CN: API Key 数量已达上限，请删除不再使用的 Key 后重试。
	//
	// zh-HK: API Key 數量已達上限，請刪除不再使用的 Key 後重試。
	ErrAPIKeyLimitReached error = CustomError{prefix: errUserPrefix, code: apiKeyLimitReached}

	// ErrAPIKeyNameConflict reports that another custom key already reserves the name.
	ErrAPIKeyNameConflict = errors.New("an organization API key already uses this name")
	// ErrAPIKeyEditConflict reports that an edit could not be applied to the current key state.
	ErrAPIKeyEditConflict = errors.New("API key was changed, disabled, or revoked before the edit could be applied")

	// ErrAccessTokenLimitReached reports that the personal access token limit has been reached.
	//
	// en-US: Access token limit reached. Delete an unused token and try again.
	// zh-CN: Access Token 数量已达上限，请删除不再使用的令牌后重试。
	// zh-HK: Access Token 數量已達上限，請刪除不再使用的權杖後重試。
	ErrAccessTokenLimitReached error = CustomError{prefix: errUserPrefix, code: accessTokenLimitReached}

	// ErrAccessTokenNameExists reports a name already in use by a personal access token.
	//
	// en-US: An access token with this name already exists.
	// zh-CN: 已存在同名 Access Token。
	// zh-HK: 已存在同名 Access Token。
	ErrAccessTokenNameExists error = CustomError{prefix: errUserPrefix, code: accessTokenNameExists}
)

// UsernameExists creates a specific error for username conflicts with the conflicting username
func UsernameExists(username string) error {
	return CustomError{
		prefix:  errUserPrefix,
		code:    usernameExists,
		context: map[string]interface{}{"username": username},
	}
}

// EmailExists creates a specific error for email conflicts with the conflicting email
func EmailExists(email string) error {
	return CustomError{
		prefix:  errUserPrefix,
		code:    emailExists,
		context: map[string]interface{}{"email": email},
	}
}

// UUIDConflict creates a specific error for UUID conflicts with the conflicting UUID
func UUIDConflict(uuid string) error {
	return CustomError{
		prefix:  errUserPrefix,
		code:    uuidConflict,
		context: map[string]interface{}{"uuid": uuid},
	}
}

// NamespaceAlreadyExists creates a specific error for namespace conflicts with the conflicting namespace
func NamespaceAlreadyExists(namespace string) error {
	return CustomError{
		prefix:  errUserPrefix,
		code:    namespaceAlreadyExists,
		context: map[string]interface{}{"namespace": namespace},
	}
}

// TagIDsNotFound creates a specific error for invalid tag IDs with the IDs that do not exist
func TagIDsNotFound(ids []int64) error {
	return CustomError{
		prefix:  errUserPrefix,
		code:    tagIDsNotExist,
		err:     fmt.Errorf("some tag IDs do not exist: %v", ids),
		context: map[string]interface{}{"tag_ids": ids},
	}
}
