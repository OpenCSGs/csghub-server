package types

import "time"

type PullRequestStatus string

const (
	PullRequestStatusOpen   PullRequestStatus = "open"
	PullRequestStatusMerged PullRequestStatus = "merged"
)

type MergeStrategy string

const (
	MergeStrategyMergeCommit MergeStrategy = "merge_commit"
	MergeStrategyFastForward MergeStrategy = "fast_forward"
	MergeStrategySquash      MergeStrategy = "squash"
)

type PullRequestFileStatus string

const (
	PullRequestFileAdded      PullRequestFileStatus = "added"
	PullRequestFileModified   PullRequestFileStatus = "modified"
	PullRequestFileDeleted    PullRequestFileStatus = "deleted"
	PullRequestFileRenamed    PullRequestFileStatus = "renamed"
	PullRequestFileTypeChange PullRequestFileStatus = "type_changed"
	PullRequestFileCopied     PullRequestFileStatus = "copied"
)

// PullRequestUser is the author or merger summary embedded in a pull request.
type PullRequestUser struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Nickname string `json:"nickname"`
	Avatar   string `json:"avatar"`
}

// PullRequestVersion identifies both immutable endpoints of the displayed diff.
type PullRequestVersion struct {
	BaseSHA string `json:"base_sha"`
	HeadSHA string `json:"head_sha"`
}

func (v PullRequestVersion) Matches(other PullRequestVersion) bool {
	return v.HeadSHA != "" && v.BaseSHA != "" && v == other
}

type PullRequest struct {
	Version                   PullRequestVersion `json:"version"`
	ID                        int64              `json:"id"`
	Number                    int64              `json:"number"`
	Title                     string             `json:"title"`
	Description               string             `json:"description"`
	SourceBranch              string             `json:"source_branch"`
	SourceBranchDeleteBlocked bool               `json:"source_branch_delete_blocked,omitempty"`
	TargetBranch              string             `json:"target_branch"`
	Status                    PullRequestStatus  `json:"status"`
	Author                    *PullRequestUser   `json:"author,omitempty"`
	MergeCommitSHA            string             `json:"merge_commit_sha,omitempty"`
	MergedBy                  *PullRequestUser   `json:"merged_by,omitempty"`
	MergedAt                  *time.Time         `json:"merged_at,omitempty"`
	MergeStrategy             MergeStrategy      `json:"merge_strategy,omitempty"`
	CreatedAt                 time.Time          `json:"created_at"`
	UpdatedAt                 time.Time          `json:"updated_at"`
}

type PullRequestFile struct {
	Path      string                `json:"path"`
	OldPath   string                `json:"old_path,omitempty"`
	Status    PullRequestFileStatus `json:"status"`
	Additions int                   `json:"additions"`
	Deletions int                   `json:"deletions"`
	Patch     string                `json:"patch,omitempty"`
	Binary    bool                  `json:"binary,omitempty"`
	Truncated bool                  `json:"truncated,omitempty"`
}

type PullRequestFilesResp struct {
	Version   PullRequestVersion `json:"version"`
	Files     []PullRequestFile  `json:"files"`
	Total     int                `json:"total"`
	Additions int                `json:"additions"`
	Deletions int                `json:"deletions"`
	Per       int                `json:"per"`
	Page      int                `json:"page"`
}

type CreatePullRequestReq struct {
	RepoType     RepositoryType `json:"-"`
	Namespace    string         `json:"-"`
	Name         string         `json:"-"`
	CurrentUser  string         `json:"-"`
	Title        string         `json:"title" binding:"required"`
	Description  string         `json:"description"`
	SourceBranch string         `json:"source_branch" binding:"required"`
	TargetBranch string         `json:"target_branch" binding:"required"`
}

type ListPullRequestsReq struct {
	RepoType    RepositoryType    `json:"-"`
	Namespace   string            `json:"-"`
	Name        string            `json:"-"`
	CurrentUser string            `json:"-"`
	Status      PullRequestStatus `json:"-"`
	Per         int               `json:"-"`
	Page        int               `json:"-"`
}

type GetPullRequestReq struct {
	RepoType    RepositoryType `json:"-"`
	Namespace   string         `json:"-"`
	Name        string         `json:"-"`
	CurrentUser string         `json:"-"`
	Number      int64          `json:"-"`
}

type ListPullRequestFilesReq struct {
	RepoType     RepositoryType `json:"-"`
	Namespace    string         `json:"-"`
	Name         string         `json:"-"`
	CurrentUser  string         `json:"-"`
	Number       int64          `json:"-"`
	Per          int            `json:"-"`
	Page         int            `json:"-"`
	IncludePatch bool           `json:"-"`
}

type PullRequestActivityKind string

const (
	PullRequestComment        PullRequestActivityKind = "comment"
	PullRequestApprove        PullRequestActivityKind = "approve"
	PullRequestRequestChanges PullRequestActivityKind = "request_changes"
)

type PullRequestActivity struct {
	Version   PullRequestVersion      `json:"version"`
	ID        int64                   `json:"id"`
	Kind      PullRequestActivityKind `json:"kind"`
	Body      string                  `json:"body"`
	Author    *PullRequestUser        `json:"author,omitempty"`
	CreatedAt time.Time               `json:"created_at"`
}

type ListPullRequestActivitiesReq struct {
	GetPullRequestReq
	Per  int `json:"-"`
	Page int `json:"-"`
}

type CreatePullRequestActivityReq struct {
	Version PullRequestVersion `json:"version"`
	GetPullRequestReq
	Kind PullRequestActivityKind `json:"kind" binding:"required"`
	Body string                  `json:"body" binding:"max=10000"`
}

type MergePullRequestReq struct {
	ExpectedBaseSHA    string         `json:"expected_base_sha" binding:"required"`
	ExpectedHeadSHA    string         `json:"expected_head_sha" binding:"required"`
	RepoType           RepositoryType `json:"-"`
	Namespace          string         `json:"-"`
	Name               string         `json:"-"`
	CurrentUser        string         `json:"-"`
	Number             int64          `json:"-"`
	Strategy           MergeStrategy  `json:"strategy" binding:"required"`
	CommitMessage      string         `json:"commit_message"`
	DeleteSourceBranch bool           `json:"delete_source_branch"`
}

type MergePullRequestResp struct {
	PullRequest         *PullRequest `json:"pull_request"`
	SourceBranchDeleted bool         `json:"source_branch_deleted"`
}

type PullRequestReviewKind string

const (
	PullRequestReviewKindComment PullRequestReviewKind = "comment"
)

type PullRequestCommentSide string

const (
	PullRequestCommentSideOld PullRequestCommentSide = "old"
	PullRequestCommentSideNew PullRequestCommentSide = "new"
)

type PullRequestCommentLineType string

const (
	PullRequestCommentLineContext PullRequestCommentLineType = "context"
	PullRequestCommentLineAdd     PullRequestCommentLineType = "add"
	PullRequestCommentLineDel     PullRequestCommentLineType = "del"
)

// PullRequestReviewCommentLine is one line of the code context around a review
// comment. Anchor marks the line the comment is attached to.
type PullRequestReviewCommentLine struct {
	Line    int                        `json:"line"`
	Content string                     `json:"content"`
	Type    PullRequestCommentLineType `json:"type"`
	Anchor  bool                       `json:"anchor,omitempty"`
}

// PullRequestReviewComment is a comment anchored to one side of a changed file.
type PullRequestReviewComment struct {
	Version          PullRequestVersion             `json:"version"`
	ID               int64                          `json:"id"`
	FilePath         string                         `json:"file_path"`
	Side             PullRequestCommentSide         `json:"side"`
	Line             int                            `json:"line"`
	Body             string                         `json:"body"`
	CodeSnippet      string                         `json:"code_snippet,omitempty"`
	CodeSnippetLines []PullRequestReviewCommentLine `json:"code_snippet_lines,omitempty"`
	Author           *PullRequestUser               `json:"author,omitempty"`
	CreatedAt        time.Time                      `json:"created_at"`
	Outdated         bool                           `json:"outdated"`
}

// PullRequestReview is one batch of line comments submitted together.
type PullRequestReview struct {
	ID        int64                      `json:"id"`
	Kind      PullRequestReviewKind      `json:"kind"`
	Body      string                     `json:"body,omitempty"`
	Author    *PullRequestUser           `json:"author,omitempty"`
	CreatedAt time.Time                  `json:"created_at"`
	Comments  []PullRequestReviewComment `json:"comments"`
}

type ListPullRequestReviewCommentsReq struct {
	GetPullRequestReq
	Per  int `json:"-"`
	Page int `json:"-"`
}

type CreatePullRequestReviewCommentReq struct {
	FilePath string                 `json:"file_path" binding:"required,max=1024"`
	Side     PullRequestCommentSide `json:"side" binding:"required,oneof=old new"`
	Line     int                    `json:"line" binding:"required,gt=0"`
	Body     string                 `json:"body" binding:"required,max=10000"`
}

type CreatePullRequestReviewReq struct {
	Version PullRequestVersion `json:"version"`
	GetPullRequestReq
	Kind     PullRequestReviewKind               `json:"kind"`
	Body     string                              `json:"body" binding:"max=10000"`
	Comments []CreatePullRequestReviewCommentReq `json:"comments" binding:"required,min=1,max=100,dive"`
}
