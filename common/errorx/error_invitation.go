package errorx

const errInvitationPrefix = "INVITATION-ERR"

const (
	userPhoneNotSet = iota
	invitationNotFound
	userAlreadyHasInvitationCode
	userRealNameNotVerified
)

var (
	// phone number isn't set, cannot create invitation code
	//
	// Description: The phone number is not set, cannot create invitation code.
	//
	// Description_ZH: 未绑定手机号，不能创建邀请码。
	//
	// en-US: phone number is not set, cannot create invitation code
	//
	// zh-CN: 未绑定手机号，不能创建邀请码
	//
	// zh-HK: 未綁定手機號，不能創建邀請碼
	ErrUserPhoneNotSet error = CustomError{prefix: errInvitationPrefix, code: userPhoneNotSet}
	// invitation not found
	//
	// Description: The invitation not found.
	//
	// Description_ZH: 邀请码不存在。
	//
	// en-US: Invitation not found
	//
	// zh-CN: 邀请码不存在
	//
	// zh-HK: 邀請碼不存在
	ErrInvitationNotFound error = CustomError{prefix: errInvitationPrefix, code: invitationNotFound}
	// invitation code already exists
	//
	// Description: The invitation code already exists.
	//
	// Description_ZH: 邀请码已存在。
	//
	// en-US: Invitation code already exists
	//
	// zh-CN: 邀请码已存在
	//
	// zh-HK: 邀請碼已存在
	ErrUserAlreadyHasInvitationCode error = CustomError{prefix: errInvitationPrefix, code: userAlreadyHasInvitationCode}
	// real-name verification is not approved
	//
	// Description: The user has not passed real-name verification, cannot use the invitation feature.
	//
	// Description_ZH: 未通过实名认证，无法使用邀请功能。
	//
	// en-US: Real-name verification is not approved, invitation feature is unavailable
	//
	// zh-CN: 未通过实名认证，无法使用邀请功能
	//
	// zh-HK: 未通過實名認證，無法使用邀請功能
	ErrUserRealNameNotVerified error = CustomError{prefix: errInvitationPrefix, code: userRealNameNotVerified}
)
