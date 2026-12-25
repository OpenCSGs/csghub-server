package rpc

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	utils "opencsg.com/csghub-server/common/utils/common"
)

const PRINT_STRING_LEN = 1000

const defaultModerationSvcTimeout = 5 * time.Second

type ModerationSvcClient interface {
	PassTextCheck(ctx context.Context, scenario types.SensitiveScenario, text string) (*CheckResult, error)
	PassImageCheck(ctx context.Context, scenario types.SensitiveScenario, ossBucketName, ossObjectName string) (*CheckResult, error)
	PassImageURLCheck(ctx context.Context, scenario types.SensitiveScenario, imageURL string) (*CheckResult, error)
	PassLLMRespCheck(ctx context.Context, req types.LLMCheckRequest) (*CheckResult, error)
	PassLLMPromptCheck(ctx context.Context, req types.LLMCheckRequest) (*CheckResult, error)
	SubmitRepoCheck(ctx context.Context, repoType types.RepositoryType, namespace, name string) error
	SubmitRepoRevision(ctx context.Context, req types.RepoModerationRequest) error
	// SubmitMediaModeration submits one audio/video URL for asynchronous
	// moderation and returns the provider task handle.
	SubmitMediaModeration(ctx context.Context, req types.MediaModerationRequest) (*types.MediaModerationSubmission, error)
	// QueryMediaModerationResult polls a submitted media moderation task.
	QueryMediaModerationResult(ctx context.Context, req types.MediaModerationRequest) (*types.MediaModerationResult, error)
}

type CheckResult struct {
	PolicyRevision *int64 `json:"policy_revision,omitempty"`
	IsSensitive    bool   `json:"is_sensitive"`
	Reason         string `json:"reason"`
	// Pending marks a verdict that is not authoritative yet: the check runs in
	// the background and its real outcome is applied to the response later.
	// Callers must not record a pending result as "checked and clean".
	Pending bool `json:"-"`
	// Skipped marks a verdict that was never produced because the input
	// exceeded the moderation limits. Callers must not record it as "checked
	// and clean" either.
	Skipped bool `json:"-"`
}

type ModerationSvcHttpClient struct {
	hc *HttpClient
}

// NewModerationSvcHttpClient requires the shared platform token: the moderation
// business endpoints reject unauthenticated calls, so the token is not optional.
// Construction fails fast when it is empty instead of sending an empty Bearer
// header that only surfaces as a runtime 401.
func NewModerationSvcHttpClient(endpoint, apiToken string) ModerationSvcClient {
	if err := RequireAPIToken(apiToken); err != nil {
		panic(fmt.Errorf("moderation svc client: %w", err))
	}
	hc := NewHttpClient(endpoint, AuthWithApiKey(apiToken))
	hc.SetTimeout(defaultModerationSvcTimeout)
	return &ModerationSvcHttpClient{
		hc: hc,
	}
}

func (c *ModerationSvcHttpClient) PassTextCheck(ctx context.Context, scenario types.SensitiveScenario, text string) (*CheckResult, error) {
	type CheckRequest struct {
		Scenario types.SensitiveScenario `json:"scenario"`
		Text     string                  `json:"text"`
	}

	req := &CheckRequest{
		Scenario: scenario,
		Text:     text,
	}
	const path = "/api/v1/text"
	var resp httpbase.R
	resp.Data = &CheckResult{}
	err := c.hc.Post(ctx, path, req, &resp)
	if err != nil {
		slog.ErrorContext(ctx, "call moderation service failed", slog.String("error", err.Error()), slog.Any("req", req))
		return nil, errorx.RemoteSvcFail(err,
			errorx.Ctx().
				Set("service", "moderation service").
				Set("action", "text check").
				Set("detail", err.Error()))
	}
	return resp.Data.(*CheckResult), nil
}

// If sessionID is set, used to check stream response; if not set, check non-stream.
func (c *ModerationSvcHttpClient) PassLLMRespCheck(ctx context.Context, req types.LLMCheckRequest) (*CheckResult, error) {
	req.Scenario = types.ScenarioLLMResModeration
	const path = "/api/v1/llmresp"
	var resp httpbase.R
	resp.Data = &CheckResult{}
	err := c.hc.Post(ctx, path, req, &resp)
	if err != nil {
		req.Text = utils.TruncStringByRune(req.Text, PRINT_STRING_LEN)
		slog.ErrorContext(ctx, "call moderation service failed", slog.String("error", err.Error()), slog.Any("req", req))
		return nil, errorx.RemoteSvcFail(err,
			errorx.Ctx().
				Set("service", "moderation service").
				Set("action", "llm response check"))
	}
	return resp.Data.(*CheckResult), nil
}

func (c *ModerationSvcHttpClient) PassImageCheck(ctx context.Context, scenario types.SensitiveScenario, ossBucketName, ossObjectName string) (*CheckResult, error) {
	type CheckRequest struct {
		Scenario      types.SensitiveScenario `json:"scenario"`
		OssBucketName string                  `json:"oss_bucket_name"`
		OssObjectName string                  `json:"oss_object_name"`
	}

	req := &CheckRequest{
		Scenario:      scenario,
		OssBucketName: ossBucketName,
		OssObjectName: ossObjectName,
	}
	var resp httpbase.R
	resp.Data = &CheckResult{}
	const path = "/api/v1/image"
	err := c.hc.Post(ctx, path, req, &resp)
	if err != nil {
		slog.ErrorContext(ctx, "call moderation service failed", slog.String("error", err.Error()))
		return nil, errorx.RemoteSvcFail(err,
			errorx.Ctx().
				Set("service", "moderation service").
				Set("action", "image check"))
	}
	return resp.Data.(*CheckResult), nil
}

func (c *ModerationSvcHttpClient) PassImageURLCheck(ctx context.Context, scenario types.SensitiveScenario, imageURL string) (*CheckResult, error) {
	type CheckRequest struct {
		Scenario types.SensitiveScenario `json:"scenario"`
		ImageURL string                  `json:"image_url"`
	}

	req := &CheckRequest{
		Scenario: scenario,
		ImageURL: imageURL,
	}
	const path = "/api/v1/image"
	var resp httpbase.R
	resp.Data = &CheckResult{}
	err := c.hc.Post(ctx, path, req, &resp)
	if err != nil {
		slog.ErrorContext(ctx, "call moderation service failed", slog.String("error", err.Error()))
		return nil, errorx.RemoteSvcFail(err,
			errorx.Ctx().
				Set("service", "moderation service").
				Set("action", "image url check"))
	}
	return resp.Data.(*CheckResult), nil
}

func (c *ModerationSvcHttpClient) SubmitRepoCheck(ctx context.Context, repoType types.RepositoryType, namespace, name string) error {
	return c.SubmitRepoRevision(ctx, types.RepoModerationRequest{
		Automatic: repoType == types.ModelRepo,
		RepoType:  repoType,
		Namespace: namespace,
		Name:      name,
	})
}

func (c *ModerationSvcHttpClient) SubmitRepoRevision(ctx context.Context, req types.RepoModerationRequest) error {
	const path = "/api/v1/repo"
	var resp httpbase.R
	err := c.hc.Post(ctx, path, req, &resp)
	if err != nil {
		slog.ErrorContext(ctx, "call moderation service failed", slog.String("error", err.Error()), slog.Any("req", req))
		return errorx.RemoteSvcFail(err,
			errorx.Ctx().
				Set("service", "moderation service").
				Set("action", "submit repo check"))
	}
	return nil
}

func (c *ModerationSvcHttpClient) SubmitMediaModeration(ctx context.Context, req types.MediaModerationRequest) (*types.MediaModerationSubmission, error) {
	const path = "/api/v1/media"
	var resp httpbase.R
	resp.Data = &types.MediaModerationSubmission{}
	err := c.hc.Post(ctx, path, req, &resp)
	if err != nil {
		slog.ErrorContext(ctx, "call moderation service failed", slog.String("error", err.Error()), slog.Any("req", req))
		return nil, errorx.RemoteSvcFail(err,
			errorx.Ctx().
				Set("service", "moderation service").
				Set("action", "submit media moderation"))
	}
	return resp.Data.(*types.MediaModerationSubmission), nil
}

func (c *ModerationSvcHttpClient) QueryMediaModerationResult(ctx context.Context, req types.MediaModerationRequest) (*types.MediaModerationResult, error) {
	const path = "/api/v1/media/result"
	var resp httpbase.R
	resp.Data = &types.MediaModerationResult{}
	err := c.hc.Post(ctx, path, req, &resp)
	if err != nil {
		slog.ErrorContext(ctx, "call moderation service failed", slog.String("error", err.Error()), slog.Any("req", req))
		return nil, errorx.RemoteSvcFail(err,
			errorx.Ctx().
				Set("service", "moderation service").
				Set("action", "query media moderation"))
	}
	return resp.Data.(*types.MediaModerationResult), nil
}

func (c *ModerationSvcHttpClient) PassLLMPromptCheck(ctx context.Context, req types.LLMCheckRequest) (*CheckResult, error) {
	req.Scenario = types.ScenarioLLMQueryModeration
	const path = "/api/v1/llmprompt"

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	var resp httpbase.R
	resp.Data = &CheckResult{}
	err := c.hc.Post(ctx, path, req, &resp)
	if err != nil {
		req.Text = utils.TruncStringByRune(req.Text, PRINT_STRING_LEN)
		slog.ErrorContext(ctx, "call moderation service failed", slog.String("error", err.Error()), slog.Any("req", req))
		return nil, errorx.RemoteSvcFail(err,
			errorx.Ctx().
				Set("service", "moderation service").
				Set("path", path))
	}
	return resp.Data.(*CheckResult), nil
}
