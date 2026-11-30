package types

import "time"

type GiteaCallbackPushReq struct {
	Publication *PublishedPackage               `json:"publication,omitempty"`
	Ref         string                          `json:"ref"`
	Commits     []GiteaCallbackPushReq_Commit   `json:"commits"`
	Repository  GiteaCallbackPushReq_Repository `json:"repository"`
	HeadCommit  GiteaCallbackPushReq_HeadCommit `json:"head_commit"`
}

type GiteaCallbackPushReq_Commit struct {
	Added    []string `json:"added"`
	Removed  []string `json:"removed"`
	Modified []string `json:"modified"`
}

type GiteaCallbackPushReq_Repository struct {
	FullName      string `json:"full_name"`
	Private       bool   `json:"private"`
	DefaultBranch string `json:"default_branch"`
}

type GiteaCallbackPushReq_HeadCommit struct {
	Id             string    `json:"id"`
	Timestamp      string    `json:"timestamp"`
	LastModifyTime time.Time `json:"last_modify_time"`
	Message        string    `json:"message"`
}
