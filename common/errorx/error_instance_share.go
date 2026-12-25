package errorx

const errInstanceSharePrefix = "SHARE-ERR"

const (
	codeInstanceShareExpiredOrRevoked = iota + 1
	codeInstanceShareGranteeInvalid
	codeInstanceShareSelfNotAllowed
	codeInstanceShareAlreadyExists
	codeInstanceShareRequiresPrivate
	codeInstanceShareNotFound
	codeInstanceShareOrgNotSupported
)

var (
	// Description: The user's share authorization for this private instance has expired or been revoked.
	//
	// Description_ZH: 访问授权已失效，如需继续使用，请联系实例所有者
	//
	// en-US: Access authorization has expired or been revoked. Please contact the instance owner if you need continued access.
	//
	// zh-CN: 访问授权已失效，如需继续使用，请联系实例所有者
	//
	// zh-HK: 存取授權已失效，如需繼續使用，請聯絡實例擁有者
	ErrInstanceShareExpiredOrRevoked error = CustomError{prefix: errInstanceSharePrefix, code: codeInstanceShareExpiredOrRevoked}

	// Description: The target share recipient does not exist or is not active.
	//
	// Description_ZH: 目标用户不存在或账户状态异常
	//
	// en-US: Target user not found or unavailable
	//
	// zh-CN: 目标用户不存在或账户状态异常
	//
	// zh-HK: 目標用戶不存在或帳戶狀態異常
	ErrInstanceShareGranteeInvalid error = CustomError{prefix: errInstanceSharePrefix, code: codeInstanceShareGranteeInvalid}

	// Description: An instance owner cannot share the instance with themselves.
	//
	// Description_ZH: 不允许向实例所有者本人分享
	//
	// en-US: Cannot share an instance with yourself
	//
	// zh-CN: 不允许向实例所有者本人分享
	//
	// zh-HK: 不允許向實例擁有者本人分享
	ErrInstanceShareSelfNotAllowed error = CustomError{prefix: errInstanceSharePrefix, code: codeInstanceShareSelfNotAllowed}

	// Description: An active share already exists for this recipient on this instance.
	//
	// Description_ZH: 该用户已有有效授权，请直接修改有效期
	//
	// en-US: This user already has active access; update the expiration instead
	//
	// zh-CN: 该用户已有有效授权，请直接修改有效期
	//
	// zh-HK: 該用戶已有有效授權，請直接修改有效期
	ErrInstanceShareAlreadyExists error = CustomError{prefix: errInstanceSharePrefix, code: codeInstanceShareAlreadyExists}

	// Description: Adding a new share requires the personal instance to be private.
	//
	// Description_ZH: 仅个人私有实例支持新增分享
	//
	// en-US: Only private personal instances can add new shares
	//
	// zh-CN: 仅个人私有实例支持新增分享
	//
	// zh-HK: 僅個人私有實例支援新增分享
	ErrInstanceShareRequiresPrivate error = CustomError{prefix: errInstanceSharePrefix, code: codeInstanceShareRequiresPrivate}

	// Description: The requested instance share record does not exist or is no longer active.
	//
	// Description_ZH: 分享授权不存在或已失效
	//
	// en-US: Share authorization not found or no longer active
	//
	// zh-CN: 分享授权不存在或已失效
	//
	// zh-HK: 分享授權不存在或已失效
	ErrInstanceShareNotFound error = CustomError{prefix: errInstanceSharePrefix, code: codeInstanceShareNotFound}

	// Description: Organization instances do not support direct sharing.
	//
	// Description_ZH: 组织实例暂不支持私有实例分享
	//
	// en-US: Organization instances do not support private instance sharing
	//
	// zh-CN: 组织实例暂不支持私有实例分享
	//
	// zh-HK: 組織實例暫不支援私有實例分享
	ErrInstanceShareOrgNotSupported error = CustomError{prefix: errInstanceSharePrefix, code: codeInstanceShareOrgNotSupported}
)

// InstanceShareAlreadyExists builds a SHARE-ERR-4 error carrying existing share metadata.
func InstanceShareAlreadyExists(ctx context) error {
	return CustomError{prefix: errInstanceSharePrefix, code: codeInstanceShareAlreadyExists, context: ctx}
}

// InstanceShareExpiredOrRevoked builds a SHARE-ERR-1 error with optional context.
func InstanceShareExpiredOrRevoked(ctx context) error {
	return CustomError{prefix: errInstanceSharePrefix, code: codeInstanceShareExpiredOrRevoked, context: ctx}
}
