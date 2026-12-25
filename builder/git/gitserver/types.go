package gitserver

import (
	"net/http"

	"opencsg.com/csghub-server/common/modelmirror"
	"opencsg.com/csghub-server/common/types"
)

type CreateUserRequest struct {
	// Display name of the user
	Nickname string `json:"name"`
	// the login name
	Username string `json:"username"`
	Email    string `json:"email"`
}

type CreateUserResponse struct {
	// Display name of the user
	NickName string `json:"name"`
	// the login name
	Username string `json:"username"`
	Email    string `json:"email"`
	GitID    int64  `json:"git_id"`
	Password string `json:"-"`
}

type UpdateUserRequest struct {
	// Display name of the user
	Nickname *string `json:"name"`
	// the login name
	Username string  `json:"username"`
	Email    *string `json:"email"`
}

// CheckRepoReq identifies a repository whose storage existence should be checked.
type CheckRepoReq struct {
	RepoType  types.RepositoryType `json:"type"`
	Namespace string               `json:"namespace" example:"user_or_org_name"`
	Name      string               `json:"name" example:"model_name_1"`
	// RelativePath bypasses repository metadata lookup when the caller already knows the Gitaly path.
	RelativePath string `json:"-"`
}

// CreateRepoReq contains repository metadata required to create Git storage.
type CreateRepoReq struct {
	Username      string               `json:"username" example:"creator_user_name"`
	Namespace     string               `json:"namespace" example:"user_or_org_name"`
	Name          string               `json:"name" example:"model_name_1"`
	Nickname      string               `json:"nickname" example:"model display name"`
	Description   string               `json:"description"`
	Labels        string               `json:"labels" example:""`
	License       string               `json:"license" example:"MIT"`
	Readme        string               `json:"readme"`
	DefaultBranch string               `json:"default_branch" example:"main"`
	RepoType      types.RepositoryType `json:"type"`
	Private       bool                 `json:"private"`
	// RelativePath bypasses repository metadata lookup when the caller already knows the Gitaly path.
	RelativePath string `json:"-"`
}

type CreateRepoResp struct {
	Username      string               `json:"username" example:"creator_user_name"`
	Namespace     string               `json:"namespace" example:"user_or_org_name"`
	Name          string               `json:"name" example:"model_name_1"`
	Nickname      string               `json:"nickname" example:"model display name"`
	Description   string               `json:"description"`
	Labels        string               `json:"labels" example:""`
	License       string               `json:"license" example:"MIT"`
	Readme        string               `json:"readme"`
	DefaultBranch string               `json:"default_branch" example:"main"`
	RepoType      types.RepositoryType `json:"type"`
	GitPath       string               `json:"git_path"`
	SshCloneURL   string               `json:"ssh_clone_url"`
	HttpCloneURL  string               `json:"http_clone_url"`
	Private       bool                 `json:"private"`
}

type UpdateRepoReq struct {
	Username      string               `json:"username" example:"creator_user_name"`
	Namespace     string               `json:"namespace" example:"user_or_org_name"`
	OriginName    string               `json:"origin_name"`
	Name          string               `json:"name" example:"model_name_1"`
	Nickname      string               `json:"nickname" example:"model display name"`
	Description   string               `json:"description"`
	Labels        string               `json:"labels" example:""`
	License       string               `json:"license" example:"MIT"`
	Readme        string               `json:"readme"`
	DefaultBranch string               `json:"default_branch" example:"main"`
	RepoType      types.RepositoryType `json:"type"`
	Private       bool                 `json:"private"`
}

// DeleteRepoReq identifies a repository for lookup or deletion operations.
type DeleteRepoReq struct {
	Namespace string               `json:"namespace"`
	Name      string               `json:"name"`
	RepoType  types.RepositoryType `json:"repo_type"`
	// RelativePath bypasses repository metadata lookup when the caller already knows the Gitaly path.
	RelativePath string `json:"-"`
}

type GetRepoReq = DeleteRepoReq

type GetBranchesReq struct {
	ExpectedRepoID int64                `json:"-"`
	Namespace      string               `json:"namespace"`
	Name           string               `json:"name"`
	Per            int                  `json:"per"`
	Page           int                  `json:"page"`
	RepoType       types.RepositoryType `json:"repo_type"`
}

type CreateBranchReq struct {
	CreateOnly     bool                 `json:"-"`
	ExpectedRepoID int64                `json:"-"`
	OnlyIfAbsent   bool                 `json:"-"`
	Namespace      string               `json:"namespace"`
	Name           string               `json:"name"`
	BranchName     string               `json:"branch_name"`
	CommitID       string               `json:"commit_id"`
	RepoType       types.RepositoryType `json:"repo_type"`
}

type SetDefaultBranchReq struct {
	RelativePath   string               `json:"-" form:"-"`
	ExpectedRepoID int64                `json:"-" form:"-"`
	Namespace      string               `json:"namespace"`
	Name           string               `json:"name"`
	BranchName     string               `json:"branch_name"`
	RepoType       types.RepositoryType `json:"repo_type"`
}

type GetBranchReq struct {
	ExpectedRepoID int64                `json:"-"`
	Namespace      string               `json:"namespace"`
	Name           string               `json:"name"`
	Ref            string               `json:"ref"`
	RepoType       types.RepositoryType `json:"repo_type"`
}

type DeleteBranchReq struct {
	UserID         int64                `json:"-"`
	ExpectedOldOID string               `json:"-"`
	ExpectedRepoID int64                `json:"-"`
	CommitSession  bool                 `json:"-"`
	Namespace      string               `json:"namespace"`
	Name           string               `json:"name"`
	Ref            string               `json:"ref"`
	RepoType       types.RepositoryType `json:"repo_type"`
	Username       string               `json:"username"`
	Email          string               `json:"email"`
}

type GetRepoCommitsReq struct {
	Namespace string               `json:"namespace"`
	Name      string               `json:"name"`
	Per       int                  `json:"per"`
	Page      int                  `json:"page"`
	Ref       string               `json:"ref"`
	RepoType  types.RepositoryType `json:"repo_type"`
}

// GetRepoLastCommitReq identifies a repository revision whose latest commit is requested.
type GetRepoLastCommitReq struct {
	Namespace string               `json:"namespace"`
	Name      string               `json:"name"`
	Ref       string               `json:"ref"`
	RepoType  types.RepositoryType `json:"repo_type"`
	// RelativePath bypasses repository metadata lookup when the caller already knows the Gitaly path.
	RelativePath string `json:"-"`
}

type GetArchiveReq struct {
	ExpectedRepoID int64                `json:"-"`
	Namespace      string               `json:"namespace"`
	Name           string               `json:"name"`
	Revision       string               `json:"revision"`
	RepoType       types.RepositoryType `json:"repo_type"`
}

// GetDiffBetweenTwoCommitsReq identifies the repository and revisions used to build a push callback.
type GetDiffBetweenTwoCommitsReq struct {
	// RequireComplete fails when a changed path cannot be classified.
	RequireComplete bool `json:"-"`

	ExpectedRepoID int64                `json:"-"`
	Namespace      string               `json:"namespace"`
	Name           string               `json:"name"`
	Ref            string               `json:"ref"`
	RepoType       types.RepositoryType `json:"repo_type"`
	LeftCommitId   string               `json:"left_commit_id"`
	RightCommitId  string               `json:"right_commit_id"`
	Private        bool                 `json:"private"`
	DefaultBranch  string               `json:"default_branch"`
	// RelativePath bypasses repository metadata lookup when the caller already knows the Gitaly path.
	RelativePath string `json:"-"`
}

type RepoBasicReq struct {
	Namespace string               `json:"namespace"`
	Name      string               `json:"name"`
	RepoType  types.RepositoryType `json:"repo_type"`
}

type GetRepoInfoByPathReq struct {
	ExpectedRepoID int64                `json:"-"`
	Namespace      string               `json:"namespace"`
	Name           string               `json:"name"`
	Ref            string               `json:"ref"`
	Path           string               `json:"path"`
	RepoType       types.RepositoryType `json:"repo_type"`
	File           bool                 `json:"file"`
	// limit file size, don't return file content if file size is greater than MaxFileSize
	MaxFileSize int64 `json:"max_file_size"`
	// Limit is the maximum number of bytes read from the beginning of the file; zero means unlimited.
	Limit                                 int64    `json:"-"`
	GitObjectDirectoryRelative            string   `json:"git_object_directory_relative"`
	GitAlternateObjectDirectoriesRelative []string `json:"git_alternate_object_directories_relative"`
}

// GetRepoAllFilesReq identifies a repository revision for full file or LFS pointer scans.
type GetRepoAllFilesReq struct {
	Namespace string               `json:"namespace"`
	Name      string               `json:"name"`
	Ref       string               `json:"ref"`
	RepoType  types.RepositoryType `json:"repo_type"`
	// RelativePath bypasses repository metadata lookup when the caller already knows the Gitaly path.
	RelativePath string `json:"-"`
	Limit        int32  `json:"-"`
	// LFSRevisions limits discovery to objects reachable from the admitted snapshot.
	LFSRevisions []string `json:"-"`
}

type CreateMirrorRepoReq struct {
	Namespace   string `json:"namespace"`
	Name        string `json:"name"`
	CloneUrl    string `json:"clone_url"`
	Username    string `json:"username"`
	AccessToken string `json:"access_token"`
	Private     bool   `json:"private"`
	Description string `json:"description"`
	MirrorToken string `json:"mirror_token"`
	RepoType    types.RepositoryType
}

// MirrorSyncReq contains the local repository path and remote credentials for a mirror fetch.
type MirrorSyncReq struct {
	Namespace   string `json:"namespace"`
	Name        string `json:"name"`
	RepoType    types.RepositoryType
	CloneUrl    string `json:"clone_url"`
	Username    string `json:"username"`
	AccessToken string `json:"access_token"`
	MirrorToken string `json:"mirror_token"`
	// RelativePath bypasses repository metadata lookup when the caller already knows the Gitaly path.
	RelativePath string                  `json:"-"`
	AdmitCommit  modelmirror.AdmitCommit `json:"-"`
	// ModelSnapshot receives the admitted source HEAD and branch/tag object IDs.
	ModelSnapshot *modelmirror.Snapshot `json:"-"`
}

type PublicGitTransferReq struct {
	Namespace string
	Name      string
	RepoType  types.RepositoryType
	RepoID    int64
}

type PublicGitTransfer struct {
	RelativePath     string
	GitConfigOptions []string
}

type InfoRefsReq struct {
	RepoID      int64                `json:"-"`
	Namespace   string               `json:"namespace"`
	Name        string               `json:"name"`
	RepoType    types.RepositoryType `json:"repo_type"`
	Rpc         string               `json:"rpc"`
	GitProtocol string               `json:"git_protocol"`
}

type UploadPackReq struct {
	RepoID      int64                `json:"-"`
	Namespace   string               `json:"namespace"`
	Name        string               `json:"name"`
	RepoType    types.RepositoryType `json:"repo_type"`
	GitProtocol string               `json:"git_protocol"`
	Request     *http.Request        `json:"reader"`
	Writer      http.ResponseWriter  `json:"writer"`
	UserId      int64                `json:"user_id"`
	Username    string               `json:"username"`
}

type ReceivePackReq = UploadPackReq

type GetRepoFilesReq struct {
	Namespace                             string               `json:"namespace"`
	Name                                  string               `json:"name"`
	Ref                                   string               `json:"ref"`
	RepoType                              types.RepositoryType `json:"repo_type"`
	Revisions                             []string             `json:"revision"`
	GitObjectDirectoryRelative            string               `json:"git_object_directory_relative"`
	GitAlternateObjectDirectoriesRelative []string             `json:"git_alternate_object_directories_relative"`
}

type CommitFilesReq struct {
	ExpectedRepoID int64                `json:"-"`
	CommitSession  bool                 `json:"-"`
	Namespace      string               `json:"namespace"`
	Name           string               `json:"name"`
	RepoType       types.RepositoryType `json:"repo_type"`
	Revision       string               `json:"revision"`
	Username       string               `json:"username"`
	Email          string               `json:"email"`
	// UserId identifies the real Git actor for hook authorization.
	UserId  int64        `json:"-"`
	Message string       `json:"message"`
	Files   []CommitFile `json:"files"`
	// StartSha is the parent commit of the new commit. When set, the target
	// reference must still point at StartSha, which makes the commit a
	// compare-and-swap on that revision.
	StartSha string `json:"start_sha"`
	// Force allows the target reference to move to a non-fast-forward commit.
	Force bool `json:"force"`
}

// SquashCommitReq describes a squash of a commit range into one commit.
type SquashCommitReq struct {
	Namespace string               `json:"namespace"`
	Name      string               `json:"name"`
	RepoType  types.RepositoryType `json:"repo_type"`
	Username  string               `json:"username"`
	Email     string               `json:"email"`
	StartSha  string               `json:"start_sha"`
	EndSha    string               `json:"end_sha"`
	Message   string               `json:"message"`
}

// FFBranchReq describes a fast-forward update of a branch.
type FFBranchReq struct {
	UserID int64
	// Publish the target, consume staging and record the result in one transaction.
	ResultBranch   string
	StagingBranch  string
	StagingTip     string
	Namespace      string               `json:"namespace"`
	Name           string               `json:"name"`
	RepoType       types.RepositoryType `json:"repo_type"`
	Username       string               `json:"username"`
	Email          string               `json:"email"`
	Branch         string               `json:"branch"`
	CommitID       string               `json:"commit_id"`
	ExpectedOldOid string               `json:"expected_old_oid"`
}

type CommitFile struct {
	Path    string       `json:"path"`
	Content string       `json:"content"`
	Action  CommitAction `json:"action"`
}

type CommitAction string

const (
	CommitActionCreate CommitAction = "create"
	CommitActionUpdate CommitAction = "update"
	CommitActionDelete CommitAction = "delete"
)

// UpdateRefReq describes one repository reference update.
type UpdateRefReq struct {
	ModelSnapshot *modelmirror.Snapshot `json:"-"`
	Namespace     string                `json:"namespace"`
	Name          string                `json:"name"`
	RepoType      types.RepositoryType  `json:"repo_type"`
	Ref           string                `json:"ref"`
	OldObjectId   string                `json:"old_object_id"`
	NewObjectId   string                `json:"new_object_id"`
	// RelativePath bypasses repository metadata lookup when the caller already knows the Gitaly path.
	RelativePath string `json:"-"`
}

type CopyRepositoryReq struct {
	Namespace string               `json:"namespace"`
	Name      string               `json:"name"`
	RepoType  types.RepositoryType `json:"repo_type"`
	NewPath   string               `json:"new_path"`
}

type ReplicateRepositoryReq struct {
	FromRelativePath string `json:"from_relative_path"`
	ToRelativePath   string `json:"to_relative_path"`
}

type GetFilesByRevisionAndPathsReq struct {
	// TreeMetadata returns the same file types and LFS metadata as GetTree.
	TreeMetadata bool
	// PathsOnly skips LFS metadata when testing file existence.
	PathsOnly bool
	Namespace string               `json:"namespace"`
	Name      string               `json:"name"`
	RepoType  types.RepositoryType `json:"repo_type"`
	Revision  string               `json:"revision"`
	Paths     []string             `json:"paths"`
}

type CreateForkReq struct {
	// Source repository information
	SourceRepoType  types.RepositoryType `json:"source_repo_type"`
	SourceNamespace string               `json:"source_namespace"`
	SourceName      string               `json:"source_name"`
	// Target repository information
	TargetRepoType  types.RepositoryType `json:"target_repo_type"`
	TargetNamespace string               `json:"target_namespace"`
	TargetName      string               `json:"target_name"`
	// Revision to fork from (optional)
	Revision string `json:"revision"`
}

// GetMergeBaseReq identifies two revisions whose best common ancestor is needed.
type GetMergeBaseReq struct {
	ExpectedRepoID int64                `json:"-"`
	Namespace      string               `json:"namespace"`
	Name           string               `json:"name"`
	RepoType       types.RepositoryType `json:"repo_type"`
	LeftCommitID   string               `json:"left_commit_id"`
	RightCommitID  string               `json:"right_commit_id"`
}

// GetDiffStatsReq identifies the revisions used for per-path diff statistics.
type GetDiffStatsReq struct {
	ExpectedRepoID int64                `json:"-"`
	Namespace      string               `json:"namespace"`
	Name           string               `json:"name"`
	RepoType       types.RepositoryType `json:"repo_type"`
	LeftCommitID   string               `json:"left_commit_id"`
	RightCommitID  string               `json:"right_commit_id"`
}

// DiffStat describes one changed path.
type DiffStat struct {
	Path      string `json:"path"`
	OldPath   string `json:"old_path,omitempty"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
}

type GetFilePatchesReq struct {
	GetDiffStatsReq
	Paths []string
}

type FilePatch struct {
	Text      string
	Binary    bool
	Truncated bool
}

// MergeBranchReq creates a merge commit for SourceCommitID on TargetBranch.
type MergeBranchReq struct {
	// BeforeApply persists the proposed commit before the target reference is updated.
	BeforeApply    func(string) error   `json:"-"`
	ExpectedRepoID int64                `json:"-"`
	Namespace      string               `json:"namespace"`
	Name           string               `json:"name"`
	RepoType       types.RepositoryType `json:"repo_type"`
	SourceCommitID string               `json:"source_commit_id"`
	TargetBranch   string               `json:"target_branch"`
	ExpectedOldOID string               `json:"expected_old_oid"`
	Message        string               `json:"message"`
	UserID         int64                `json:"-"`
	Username       string               `json:"username"`
	Email          string               `json:"email"`
}

// FastForwardBranchReq moves TargetBranch to SourceCommitID.
type FastForwardBranchReq struct {
	ExpectedRepoID int64                `json:"-"`
	Namespace      string               `json:"namespace"`
	Name           string               `json:"name"`
	RepoType       types.RepositoryType `json:"repo_type"`
	SourceCommitID string               `json:"source_commit_id"`
	TargetBranch   string               `json:"target_branch"`
	ExpectedOldOID string               `json:"expected_old_oid"`
	UserID         int64                `json:"-"`
	Username       string               `json:"username"`
	Email          string               `json:"email"`
}

// SquashCommitsReq collapses StartSHA..EndSHA into one commit.
type SquashCommitsReq struct {
	ExpectedRepoID int64                `json:"-"`
	Namespace      string               `json:"namespace"`
	Name           string               `json:"name"`
	RepoType       types.RepositoryType `json:"repo_type"`
	StartSHA       string               `json:"start_sha"`
	EndSHA         string               `json:"end_sha"`
	Message        string               `json:"message"`
	AuthorName     string               `json:"author_name"`
	AuthorEmail    string               `json:"author_email"`
	UserID         int64                `json:"-"`
	Username       string               `json:"username"`
	Email          string               `json:"email"`
}
