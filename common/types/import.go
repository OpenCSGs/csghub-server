package types

type ImportReq struct {
	TargetNamespace string          `json:"target_namespace,omitempty"`
	ImportRepos     []ImportBaseReq `json:"import_repos"`
	CurrentUser     string          `json:"-"`
	BaseURL         string          `json:"base_url" validate:"required,url"`
	AccessToken     string          `json:"access_token" validate:"required"`
}

type ImportBaseReq struct {
	Path       string `json:"path"`
	SourcePath string `json:"source_path"`
	Private    bool   `json:"private"`
}

type GetGitlabReposReq struct {
	CurrentUser string `json:"-"`
	BaseURL     string `json:"base_url" binding:"required"`
	AccessToken string `json:"access_token" binding:"required"`
	Search      string `json:"search"`
	Per         int    `json:"per" binding:"min=1,max=100"`
	Page        int    `json:"page" binding:"min=1"`
}

const MaxMirrorBatchSize = 200

type ImportStatusReq struct {
	BaseURL     string  `json:"-"`
	TaskIDs     []int64 `json:"-"`
	CurrentUser string  `json:"-"`
}

type ImportedRepository struct {
	TaskID       int64  `json:"mirror_task_id,string,omitempty"`
	SourcePath   string `json:"source_path"`
	LocalPath    string `json:"local_path"`
	Status       string `json:"status"`
	ErrorMessage string `json:"error_message,omitempty"`
}

// MirrorImportTask identifies one committed synchronization attempt.
type MirrorImportTask struct {
	RepositoryID int64  `json:"repository_id,string"`
	MirrorID     int64  `json:"mirror_id,string"`
	TaskID       int64  `json:"mirror_task_id,string"`
	SourcePath   string `json:"source_path"`
	LocalPath    string `json:"local_path"`
	Status       string `json:"status"`
	ErrorMessage string `json:"error_message,omitempty"`
}

type ImportResp struct {
	Tasks []MirrorImportTask `json:"tasks"`
}
type ImportStatusResp struct {
	ImportedRepositories []ImportedRepository `json:"imported_projects"`
	Tasks                []MirrorImportTask   `json:"tasks"`
}

type RemoteRepository struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	SourceURL string `json:"source_url"`
	Private   bool   `json:"private"`
}
