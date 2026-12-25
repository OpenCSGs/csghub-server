package types

import (
	"fmt"
	"strings"
)

type ImageBuilderRequest struct {
	ClusterID      string     `json:"cluster_id"`
	SpaceName      string     `json:"space_name"`
	OrgName        string     `json:"org_name"`
	SpaceURL       string     `json:"space_url"`
	Sdk            string     `json:"sdk"`
	Sdk_version    string     `json:"sdk_version"`
	PythonVersion  string     `json:"python_version"`
	Hardware       string     `json:"hardware,omitempty"`
	DriverVersion  string     `json:"driver_version,omitempty"`
	FactoryBuild   bool       `json:"factory_build,omitempty"`
	GitRef         string     `json:"git_ref"`
	UserId         string     `json:"user_id"`
	GitAccessToken string     `json:"git_access_token"`
	LastCommitID   string     `json:"last_commit_id"`
	DeployId       string     `json:"deploy_id,omitempty"`
	TaskId         int64      `json:"task_id,omitempty"`
	RepoId         int64      `json:"repo_id,omitempty"`
	Scheduler      *Scheduler `json:"scheduler,omitempty"`
}

type ImageBuilderEvent struct {
	DeployId    string `json:"deploy_id,omitempty"`
	TaskId      int64  `json:"task_id,omitempty"`
	Status      string `json:"status,omitempty"`
	Message     string `json:"message,omitempty"`
	ImagetPath  string `json:"imaget_path"`
	ImageDigest string `json:"image_digest,omitempty"`
	CommitSHA   string `json:"commit_sha,omitempty"`
	RepoId      int64  `json:"repo_id,omitempty"`
}

// SpaceBuildImageName is the registry-relative tag shared by the task creator
// and the builder. Its shortened commit is for display, not release identity.
func SpaceBuildImageName(orgName, spaceName string, repoID int64, commitID string) string {
	if len(commitID) > 10 {
		commitID = commitID[:10]
	}
	return fmt.Sprintf("%s-%s-%d:%s", strings.ToLower(orgName), strings.ToLower(spaceName), repoID, commitID)
}

type ImageBuildStopReq struct {
	OrgName   string `json:"org_name"`
	SpaceName string `json:"space_name"`
	DeployId  string `json:"deploy_id"`
	TaskId    string `json:"task_id"`
	ClusterID string `json:"cluster_id"`
}

type ImageBuildResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}
