package handler

import (
	"errors"
	"strings"

	"opencsg.com/csghub-server/common/types"
)

type hfCreateRepoRequest struct {
	types.CreateRepoReq
	Organization string  `json:"organization"`
	Visibility   *string `json:"visibility"`
	Private      *bool   `json:"private"`
}

func (body hfCreateRepoRequest) repoRequest(username string) (types.CreateRepoReq, error) {
	req := body.CreateRepoReq
	req.Username = username
	req.Namespace = username
	if body.Organization != "" {
		req.Namespace = body.Organization
	}
	if req.RepoType == "" {
		req.RepoType = types.ModelRepo
	}
	if body.Private != nil {
		req.Private = *body.Private
	}
	if body.Visibility == nil {
		return req, nil
	}

	switch strings.ToLower(*body.Visibility) {
	case "private":
		req.Private = true
	case "public":
		req.Private = false
	default:
		return req, errors.New("unsupported visibility")
	}
	if body.Private != nil && req.Private != *body.Private {
		return req, errors.New("private and visibility disagree")
	}
	return req, nil
}
