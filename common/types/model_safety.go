package types

import "context"

// ModelSafetyRequest contains only the repository evidence to be classified.
type ModelSafetyRequest struct {
	Path        string `json:"path"`
	SourcePath  string `json:"source_path,omitempty"`
	Description string `json:"description,omitempty"`
	README      string `json:"readme,omitempty"`
}

type ModelSafetyResult struct {
	ObservedDecision string   `json:"observed_decision,omitempty"`
	Keywords         []string `json:"keywords,omitempty"`
	Decision         string   `json:"decision"`
	Reason           string   `json:"reason,omitempty"`
}

const (
	// ModelSafetySkipped is a local bypass, never an accepted wire verdict.
	ModelSafetySkipped = "skipped"
	ModelSafetyPass    = "pass"
	ModelSafetyReview  = "review"
	ModelSafetyReject  = "reject"
)

type ModelSafetyScan func(context.Context, ModelSafetyRequest) (ModelSafetyResult, error)

const (
	UploadPending  = "pending"
	UploadApproved = "approved"
	UploadRejected = "rejected"
)

// AllowsUploadReview accepts a successful scan or a namespace whitelist exemption.
// It never substitutes for approval of the current upload.
func (s SensitiveCheckStatus) AllowsUploadReview() bool {
	return s == SensitiveCheckPass || s == SensitiveCheckSkip
}

// UploadReview identifies one submission. Version changes even when metadata alone changes.
type UploadReview struct {
	Safety        *ModelSafetyResult   `json:"-" bun:"-"`
	Preview       *UploadReviewPreview `json:"preview,omitempty" bun:"-"`
	RepositoryID  int64                `json:"repository_id"`
	Version       string               `json:"version"`
	Commit        string               `json:"commit"`
	Status        string               `json:"status"`
	Reviewer      string               `json:"reviewer,omitempty"`
	RetryDeferred bool                 `json:"-"`
	CheckFailures int                  `json:"-"`
	// AutomaticAttempt travels only on internal workflow submissions. Nil
	// preserves explicit checks and workflows created before this field.
	AutomaticAttempt *int `json:"automatic_attempt,omitempty" bun:"-"`
}

// CanStartAutomaticCheck describes eligibility of a bound upload snapshot.
// The store rechecks it under the same lock as the transition to pending.
func (r UploadReview) CanStartAutomaticCheck(status SensitiveCheckStatus) bool {
	if r.Status != UploadPending && r.Status != UploadApproved {
		return false
	}
	return status == SensitiveCheckPending || status == SensitiveCheckException && !r.RetryDeferred
}

// UploadReviewPreview is transient evidence for the admin detail response only.
type UploadReviewPreview struct {
	Description string   `json:"description"`
	READMEs     []string `json:"readmes"`
	Incomplete  bool     `json:"incomplete"`
}

type UploadReviewRequest struct {
	Namespace string `json:"-"`
	Name      string `json:"-"`
	Reviewer  string `json:"-"`
	Version   string `json:"version" binding:"required"`
	Commit    string `json:"commit" binding:"required"`
	Status    string `json:"status" binding:"required,oneof=approved rejected"`
}

// UploadReviewWrite carries the metadata observed by the scanner for a conditional write.
type UploadReviewWrite struct {
	FillSafety bool
	UploadReview
	Path, Description, Branch string
	// ExpectedVersion is required when rebinding a pending review to a moved branch.
	ExpectedVersion string
}

// UploadPush reserves a single in-flight default branch update without replacing its review.
type UploadPush struct {
	// ApplyHead sets HEAD and reads the target SHA for a reserved default switch.
	ApplyHead                       func(context.Context) (string, error) `bun:"-" json:"-"`
	RepositoryID                    int64
	Version, Branch, OldOID, NewOID string
	WasPublic                       bool
	// Non-nil only for a callback that observed no push reservation.
	// An empty observed version means there was no review before reading Git.
	ObservedVersion *string `bun:"-" json:"-"`
}

// UploadReviewPage bounds the admin queue without reading Git for every row.
type UploadReviewPage struct {
	ModelSafety          string                `form:"model_safety" binding:"omitempty,oneof=pass review reject unknown"`
	ForSafetyBackfill    bool                  `form:"-"`
	Search               string                `form:"search"`
	SensitiveCheckStatus *SensitiveCheckStatus `form:"sensitive_check_status" binding:"omitempty,oneof=-1 0 1 2 3"`
	Page                 int                   `form:"page,default=1" binding:"min=1,max=1000000"`
	Per                  int                   `form:"per,default=20" binding:"min=1,max=100"`
}

type UploadReviewItem struct {
	ModelSafety          *ModelSafetyResult   `json:"model_safety,omitempty" bun:"model_safety,type:jsonb"`
	Nickname             string               `json:"nickname,omitempty"`
	RepositoryID         int64                `json:"repository_id"`
	Path                 string               `json:"path"`
	Version              string               `json:"version"`
	Commit               string               `json:"commit"`
	SensitiveCheckStatus SensitiveCheckStatus `json:"sensitive_check_status"`
}

const UploadNone = "none"
