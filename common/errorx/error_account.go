package errorx

const errAccountPrefix = "ACT-ERR"

const (
	insufficientBalance = iota
	subscriptionExist
	invalidUnitType
	wrongTimeRange
	negativePrice
	sceneNotAllowed
	priceTimeRuleInUse
	invalidPriceTimeRule
	discountWindowOverlap
)

var (
	// account balance is not enough for the operation
	//
	// Description: The user's account balance is insufficient to complete the requested transaction or operation.
	//
	// Description_ZH: 用户账户余额不足，无法完成所请求的交易或操作。
	//
	// en-US: Insufficient balance
	//
	// zh-CN: 帐户余额不足
	//
	// zh-HK: 帳戶餘額不足
	ErrInsufficientBalance error = CustomError{prefix: errAccountPrefix, code: insufficientBalance}
	// user already has an active subscription
	//
	// Description: The user is attempting to subscribe to a service for which they already have an active subscription.
	//
	// Description_ZH: 用户试图订阅一个他们已经拥有有效订阅的服务。
	//
	// en-US: Exist active subscription
	//
	// zh-CN: 存在一个活动订阅, 不能重复创建
	//
	// zh-HK: 存在一個活動訂閱，不能重複創建
	ErrSubscriptionExist error = CustomError{prefix: errAccountPrefix, code: subscriptionExist}
	// the unit type provided is not valid
	//
	// Description: The unit type specified in the request (e.g., for billing) is not recognized or supported.
	//
	// Description_ZH: 请求中指定的单位类型（例如，用于计费的单位）不被系统识别或支持。
	//
	// en-US: Invalid unit type. Must be one of the following: day, week, month, year
	//
	// zh-CN: 非法时间单位. 必须是以下之一: day, week, month, year
	//
	// zh-HK: 非法時間單位。必須是以下之一: day, week, month, year
	ErrInvalidUnitType error = CustomError{prefix: errAccountPrefix, code: invalidUnitType}
	// the time range provided is invalid
	//
	// Description: The specified time range is invalid, for example, the start time is after the end time.
	//
	// Description_ZH: 指定的时间范围无效，例如开始时间晚于结束时间。
	//
	// en-US: Invalid subscription time range
	//
	// zh-CN: 不在订阅有效期内
	//
	// zh-HK: 不在訂閱有效期內
	ErrWrongTimeRange error = CustomError{prefix: errAccountPrefix, code: wrongTimeRange}
	// the price provided is negative
	//
	// Description: The price specified in the request is negative.
	//
	// Description_ZH: 请求中指定的价格为负数。
	//
	// en-US: Price must be non-negative
	//
	// zh-CN: 必须为非负数价格
	//
	// zh-HK: 必须為非負數價格
	ErrNegativePrice error = CustomError{prefix: errAccountPrefix, code: negativePrice}
	// the scene is not allowed for sync deduct
	//
	// Description: The specified scene type is not in the allowed list for sync deduction operations.
	//
	// Description_ZH: 指定的场景类型不在同步扣费允许的列表中。
	//
	// en-US: Scene is not allowed for sync deduct
	//
	// zh-CN: 该场景不允许同步扣费
	//
	// zh-HK: 該場景不允許同步扣費
	ErrSceneNotAllowed error = CustomError{prefix: errAccountPrefix, code: sceneNotAllowed}
	// the price time rule is still referenced by an enabled price
	//
	// Description: The price time rule cannot be deleted because at least one enabled price is bound to it.
	//
	// Description_ZH: 该价格时段规则仍被启用中的价格引用，无法删除。
	//
	// en-US: Price time rule is in use by enabled prices
	//
	// zh-CN: 价格时段规则仍被启用的价格使用
	//
	// zh-HK: 價格時段規則仍被啟用的價格使用
	ErrPriceTimeRuleInUse error = CustomError{prefix: errAccountPrefix, code: priceTimeRuleInUse}
	// the price time rule or a time-rule-bound price is invalid
	//
	// Description: A price time rule is malformed (e.g. unknown timezone or an empty window), or a price bound to a time rule does not match its base price.
	//
	// Description_ZH: 价格时段规则无效（例如时区未知或时段为空），或绑定时段规则的价格与其基础价格不匹配。
	//
	// en-US: Invalid price time rule
	//
	// zh-CN: 价格时段规则无效
	//
	// zh-HK: 價格時段規則無效
	ErrInvalidPriceTimeRule error = CustomError{prefix: errAccountPrefix, code: invalidPriceTimeRule}
	// the target already has a discount in the requested validity window
	//
	// Description: A user or organization may hold at most one effective discount at any instant. The requested validity window overlaps the window of another pending or active discount of the same target, so the new discount cannot be created.
	//
	// Description_ZH: 同一用户或组织在同一时刻只能有一个生效的折扣。本次请求的有效期与该用户或组织已有的待生效或生效中折扣的有效期重叠，无法创建新折扣。
	//
	// en-US: The user or organization already has a discount in the selected time range
	//
	// zh-CN: 该用户或组织在所选时间段内已存在折扣
	//
	// zh-HK: 該使用者或組織在所選時間段內已存在折扣
	ErrDiscountWindowOverlap error = CustomError{prefix: errAccountPrefix, code: discountWindowOverlap}
)

// InvalidPriceTimeRule wraps the reason a price time rule or a
// time-rule-bound price was rejected.
func InvalidPriceTimeRule(err error, ctx context) error {
	return CustomError{prefix: errAccountPrefix, code: invalidPriceTimeRule, err: err, context: ctx}
}

func InsufficientBalance(ctx context) error {
	return CustomError{prefix: errAccountPrefix, code: insufficientBalance, context: ctx}
}

// DiscountWindowOverlap reports a create or update whose validity window
// overlaps another pending or active discount of the same target. The caller
// passes only the transport context: the wrapped store error names the
// conflicting row and windows, which must not reach the administrator.
func DiscountWindowOverlap(ctx context) error {
	return CustomError{prefix: errAccountPrefix, code: discountWindowOverlap, context: ctx}
}
