package types

import "time"

// InstanceShareType identifies the logical private instance type eligible for sharing.
type InstanceShareType string

const (
	InstanceShareTypeSpace    InstanceShareType = "space"
	InstanceShareTypeEndpoint InstanceShareType = "endpoint"
	InstanceShareTypeFinetune InstanceShareType = "finetune"
	InstanceShareTypeNotebook InstanceShareType = "notebook"
)

// IsValid reports whether the instance share type is supported.
func (t InstanceShareType) IsValid() bool {
	switch t {
	case InstanceShareTypeSpace, InstanceShareTypeEndpoint, InstanceShareTypeFinetune, InstanceShareTypeNotebook:
		return true
	default:
		return false
	}
}

// InstanceSharePermission represents the fixed capability granted per instance type.
type InstanceSharePermission string

const (
	InstanceSharePermUseApp       InstanceSharePermission = "use_app"
	InstanceSharePermUseInference InstanceSharePermission = "use_inference"
	InstanceSharePermViewFinetune InstanceSharePermission = "view_finetune"
	InstanceSharePermUseWorkspace InstanceSharePermission = "use_workspace"
)

// FixedPermission returns the fixed permission bound to the instance type.
func (t InstanceShareType) FixedPermission() (InstanceSharePermission, bool) {
	switch t {
	case InstanceShareTypeSpace:
		return InstanceSharePermUseApp, true
	case InstanceShareTypeEndpoint:
		return InstanceSharePermUseInference, true
	case InstanceShareTypeFinetune:
		return InstanceSharePermViewFinetune, true
	case InstanceShareTypeNotebook:
		return InstanceSharePermUseWorkspace, true
	default:
		return "", false
	}
}

// InstanceShareTypeFromDeployType maps a deploy type integer to its logical share type.
func InstanceShareTypeFromDeployType(deployType int) (InstanceShareType, bool) {
	switch deployType {
	case InferenceType:
		return InstanceShareTypeEndpoint, true
	case FinetuneType:
		return InstanceShareTypeFinetune, true
	case NotebookType:
		return InstanceShareTypeNotebook, true
	default:
		return "", false
	}
}

// InstanceShareDuration identifies supported validity periods for a share grant.
type InstanceShareDuration string

const (
	InstanceShareDuration1Day  InstanceShareDuration = "1d"
	InstanceShareDuration7Days InstanceShareDuration = "7d"
	InstanceShareDurationNever InstanceShareDuration = "never"
)

// ResolveExpiry computes the expiration timestamp relative to now.
// Returns (nil, true) when never expires, or (nil, false) for invalid durations.
func (d InstanceShareDuration) ResolveExpiry(now time.Time) (*time.Time, bool) {
	switch d {
	case InstanceShareDuration1Day:
		t := now.Add(24 * time.Hour)
		return &t, true
	case InstanceShareDuration7Days:
		t := now.Add(7 * 24 * time.Hour)
		return &t, true
	case InstanceShareDurationNever:
		return nil, true
	default:
		return nil, false
	}
}

// InstanceShareStatus tracks the lifecycle state of a single share grant.
type InstanceShareStatus string

const (
	InstanceShareStatusActive      InstanceShareStatus = "active"
	InstanceShareStatusRevoked     InstanceShareStatus = "revoked"
	InstanceShareStatusExpired     InstanceShareStatus = "expired"
	InstanceShareStatusAutoRevoked InstanceShareStatus = "auto_revoked"
)

// InstanceShareEventType identifies an immutable audit history event.
type InstanceShareEventType string

const (
	InstanceShareEventGrant        InstanceShareEventType = "grant"
	InstanceShareEventUpdateExpiry InstanceShareEventType = "update_expiry"
	InstanceShareEventExpire       InstanceShareEventType = "expire"
	InstanceShareEventRevoke       InstanceShareEventType = "revoke"
	InstanceShareEventAutoRevoke   InstanceShareEventType = "auto_revoke"
)

// InstanceShareOperatorType identifies who triggered a share history event.
type InstanceShareOperatorType string

const (
	InstanceShareOperatorUser   InstanceShareOperatorType = "user"
	InstanceShareOperatorSystem InstanceShareOperatorType = "system"
)

// Standard revocation/invalidation reason codes stored on shares and histories.
const (
	InstanceShareReasonOwnerRevoke     = "owner_revoke"
	InstanceShareReasonExpired         = "expired"
	InstanceShareReasonInstanceDeleted = "instance_deleted"
)

// InstanceShareGrantee exposes the minimal public identity required to verify a recipient.
type InstanceShareGrantee struct {
	UserID   int64  `json:"user_id"`
	Username string `json:"username"`
	Nickname string `json:"nickname"`
	Avatar   string `json:"avatar"`
}

// InstanceShareLookupResponse returns exact-match recipient lookup details.
type InstanceShareLookupResponse struct {
	UserID               int64      `json:"user_id"`
	Username             string     `json:"username"`
	Nickname             string     `json:"nickname"`
	Avatar               string     `json:"avatar"`
	AlreadyShared        bool       `json:"already_shared"`
	ExistingShareID      int64      `json:"existing_share_id"`
	ExistingExpiresAt    *time.Time `json:"existing_expires_at"`
	ExistingNeverExpires bool       `json:"existing_never_expires"`
}

// InstanceShareItem describes one currently active share grant.
type InstanceShareItem struct {
	ID           int64                   `json:"id"`
	Grantee      InstanceShareGrantee    `json:"grantee"`
	Permission   InstanceSharePermission `json:"permission"`
	SharedAt     time.Time               `json:"shared_at"`
	ExpiresAt    *time.Time              `json:"expires_at"`
	NeverExpires bool                    `json:"never_expires"`
}

// InstanceShareListResponse returns the active share list together with instance share metadata.
type InstanceShareListResponse struct {
	InstanceType InstanceShareType       `json:"instance_type"`
	InstanceID   int64                   `json:"instance_id"`
	InstanceName string                  `json:"instance_name"`
	Private      bool                    `json:"private"`
	CanAdd       bool                    `json:"can_add"`
	Permission   InstanceSharePermission `json:"permission"`
	Items        []InstanceShareItem     `json:"items"`
}

// InstanceShareCreateRequest defines the payload for creating a new share grant.
type InstanceShareCreateRequest struct {
	Username string                `json:"username" binding:"required"`
	Duration InstanceShareDuration `json:"duration" binding:"required"`
}

// InstanceShareUpdateExpiryRequest defines the payload for updating a share grant's expiration.
type InstanceShareUpdateExpiryRequest struct {
	Duration InstanceShareDuration `json:"duration" binding:"required"`
}

// InstanceShareHistoryItem describes one read-only share history entry.
type InstanceShareHistoryItem struct {
	ID               int64                     `json:"id"`
	ShareID          int64                     `json:"share_id"`
	EventType        InstanceShareEventType    `json:"event_type"`
	GranteeUsername  string                    `json:"grantee_username"`
	OperatorType     InstanceShareOperatorType `json:"operator_type"`
	OperatorName     string                    `json:"operator_name"`
	PrevExpiresAt    *time.Time                `json:"prev_expires_at"`
	PrevNeverExpires bool                      `json:"prev_never_expires"`
	NextExpiresAt    *time.Time                `json:"next_expires_at"`
	NextNeverExpires bool                      `json:"next_never_expires"`
	ResultNote       string                    `json:"result_note"`
	CreatedAt        time.Time                 `json:"created_at"`
}

// InstanceShareAccess carries the recipient's active share metadata on instance detail responses.
type InstanceShareAccess struct {
	IsShared      bool                    `json:"is_shared"`
	Permission    InstanceSharePermission `json:"permission"`
	SharedAt      time.Time               `json:"shared_at"`
	ExpiresAt     *time.Time              `json:"expires_at"`
	NeverExpires  bool                    `json:"never_expires"`
	OwnerUsername string                  `json:"owner_username"`
	OwnerNickname string                  `json:"owner_nickname"`
}

// InstanceShareResolveResult describes the outcome of checking a user's share access to an instance.
type InstanceShareResolveResult struct {
	Allowed          bool
	ExpiredOrRevoked bool
	Access           *InstanceShareAccess
}
