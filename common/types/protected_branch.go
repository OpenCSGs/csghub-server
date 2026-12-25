package types

import "time"

// ProtectedBranch is a repository rule that restricts direct writes to
// branches matching Pattern.
type ProtectedBranch struct {
	ID             int64     `json:"id"`
	Pattern        string    `json:"pattern"`
	AllowOwnerPush bool      `json:"allow_owner_push"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type ListProtectedBranchesReq struct {
	RepoType    RepositoryType `json:"-"`
	Namespace   string         `json:"-"`
	Name        string         `json:"-"`
	CurrentUser string         `json:"-"`
}

type CreateProtectedBranchReq struct {
	RepoType    RepositoryType `json:"-"`
	Namespace   string         `json:"-"`
	Name        string         `json:"-"`
	CurrentUser string         `json:"-"`
	// Pattern is a branch name or wildcard pattern without the refs/heads/ prefix.
	Pattern        string `json:"pattern" binding:"required"`
	AllowOwnerPush bool   `json:"allow_owner_push"`
}

type UpdateProtectedBranchReq struct {
	ID          int64          `json:"-"`
	RepoType    RepositoryType `json:"-"`
	Namespace   string         `json:"-"`
	Name        string         `json:"-"`
	CurrentUser string         `json:"-"`
	// Pattern is a branch name or wildcard pattern without the refs/heads/ prefix.
	Pattern        string `json:"pattern" binding:"required"`
	AllowOwnerPush bool   `json:"allow_owner_push"`
}

type DeleteProtectedBranchReq struct {
	ID          int64          `json:"-"`
	RepoType    RepositoryType `json:"-"`
	Namespace   string         `json:"-"`
	Name        string         `json:"-"`
	CurrentUser string         `json:"-"`
}

// CheckProtectedBranchPushReq describes one direct write attempt. Internal
// marks server-initiated operations, which bypass protection.
type CheckProtectedBranchPushReq struct {
	RequireUnprotected bool `json:"-"`
	DeletedBranches    []string
	RepoType           RepositoryType `json:"-"`
	Namespace          string         `json:"-"`
	Name               string         `json:"-"`
	Branches           []string       `json:"-"`
	Username           string         `json:"-"`
	UserID             int64          `json:"-"`
	Internal           bool           `json:"-"`
}

type GetBranchWritePermissionReq struct {
	RepoType    RepositoryType `json:"-"`
	Namespace   string         `json:"-"`
	Name        string         `json:"-"`
	CurrentUser string         `json:"-"`
	Branch      string         `json:"-"`
}

type BranchWritePermission struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason,omitempty"`
}
