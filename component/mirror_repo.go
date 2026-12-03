package component

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"path"
	"strings"

	"opencsg.com/csghub-server/builder/multisync"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/types/enum"
	"opencsg.com/csghub-server/common/utils/common"
)

// mirrorMetadataClientFactory creates an OpenCSG API client for one mirror source.
type mirrorMetadataClientFactory func(endpoint, accessToken string) multisync.Client

// openCSGSaaSMetadataEndpoint is the trusted metadata API endpoint for OpenCSG SaaS Git repositories.
const openCSGSaaSMetadataEndpoint = "https://hub.opencsg.com"

// mirrorRepoMetadata contains type-specific metadata fetched before transactional mirror creation.
type mirrorRepoMetadata struct {
	mcpServer *types.MCPServer
	skill     *types.Skill
}

// requeueMirrorRepoTask atomically schedules a new sync for an existing mirror target.
func (m *mirrorComponentImpl) requeueMirrorRepoTask(ctx context.Context, repo *database.Repository, mirror *database.Mirror, username, accessToken *string, priority types.MirrorPriority, urgent bool) (database.MirrorTask, error) {
	metadata, err := m.prepareExistingMirrorRepoMetadataUpdate(ctx, repo, mirror, username, accessToken)
	if err != nil {
		return database.MirrorTask{}, err
	}
	return m.requeueMirrorRepoTaskWithMetadata(ctx, repo, mirror, username, accessToken, priority, urgent, metadata)
}

// prepareExistingMirrorRepoMetadataUpdate converts an existing mirror into one metadata update payload.
func (m *mirrorComponentImpl) prepareExistingMirrorRepoMetadataUpdate(ctx context.Context, repo *database.Repository, mirror *database.Mirror, username, accessToken *string) (*database.MirrorRepoMetadataUpdate, error) {
	if repo.RepositoryType != types.MCPServerRepo && repo.RepositoryType != types.SkillRepo {
		return nil, nil
	}
	sourcePath := strings.Trim(strings.TrimSuffix(mirror.SourceRepoPath, ".git"), "/")
	if sourcePath == "" {
		_, sourcePath, _ = common.GetSourceTypeAndPathFromURL(mirror.SourceUrl)
		sourcePath = strings.Trim(strings.TrimSuffix(sourcePath, ".git"), "/")
		if sourcePath == "" {
			parsedURL, err := url.Parse(mirror.SourceUrl)
			if err == nil {
				sourcePath = strings.Trim(strings.TrimSuffix(parsedURL.Path, ".git"), "/")
			}
		}
	}
	sourceNamespace, sourceName := path.Split(sourcePath)
	sourceNamespace = strings.Trim(sourceNamespace, "/")
	if sourceNamespace == "" || sourceName == "" {
		return nil, fmt.Errorf("failed to resolve source repository path for %s metadata refresh", repo.RepositoryType)
	}
	sourceUsername, sourceAccessToken := mirror.Username, mirror.AccessToken
	if username != nil && accessToken != nil {
		sourceUsername, sourceAccessToken = *username, *accessToken
	}
	req := types.CreateMirrorRepoReq{
		SourceNamespace:   sourceNamespace,
		SourceName:        sourceName,
		MirrorSourceID:    mirror.MirrorSourceID,
		RepoType:          repo.RepositoryType,
		SourceGitCloneUrl: mirror.SourceUrl,
		Username:          sourceUsername,
		AccessToken:       sourceAccessToken,
	}
	metadata, err := m.prepareExistingMirrorRepoMetadata(ctx, repo, req)
	if err != nil {
		return nil, err
	}
	return buildMirrorRepoMetadataUpdate(req, repo, metadata)
}

// prepareExistingMirrorRepoMetadata fetches and applies source API metadata to an existing repository.
func (m *mirrorComponentImpl) prepareExistingMirrorRepoMetadata(ctx context.Context, repo *database.Repository, req types.CreateMirrorRepoReq) (*mirrorRepoMetadata, error) {
	if repo.RepositoryType != types.MCPServerRepo && repo.RepositoryType != types.SkillRepo {
		return nil, nil
	}
	metadata, err := m.fetchMirrorRepoMetadata(ctx, req)
	if err != nil {
		return nil, err
	}
	applyMirrorRepoMetadataToExistingRepository(repo, metadata)
	return metadata, nil
}

// requeueMirrorRepoTaskWithMetadata schedules a new sync task and optionally applies source metadata atomically.
func (m *mirrorComponentImpl) requeueMirrorRepoTaskWithMetadata(ctx context.Context, repo *database.Repository, mirror *database.Mirror, username, accessToken *string, priority types.MirrorPriority, urgent bool, metadata *database.MirrorRepoMetadataUpdate) (database.MirrorTask, error) {
	task, err := m.mirrorTaskJobStore.RequeueMirrorRepoTask(ctx, database.RequeueMirrorRepoTaskInput{
		MirrorID:        mirror.ID,
		RepositoryID:    repo.ID,
		Username:        username,
		AccessToken:     accessToken,
		Priority:        priority,
		Urgent:          urgent,
		JobClient:       m.mirrorRepoJobClient,
		JobCancelClient: m.mirrorJobClient,
		Metadata:        metadata,
	})
	if err != nil {
		return database.MirrorTask{}, fmt.Errorf("failed to create mirror task: %w", err)
	}
	return task, nil
}

// requeueMirrorFromSaas atomically replaces existing SaaS mirror work without fetching source API metadata.
func (m *mirrorComponentImpl) requeueMirrorFromSaas(ctx context.Context, repo *database.Repository, mirror *database.Mirror) (database.MirrorTask, error) {
	return m.requeueMirrorRepoTaskWithMetadata(ctx, repo, mirror, nil, nil, types.LowMirrorPriority, false, nil)
}

// CreateMirrorRepo creates or binds one mirror source to one target repository.
func (m *mirrorComponentImpl) CreateMirrorRepo(ctx context.Context, req types.CreateMirrorRepoReq) (*database.Mirror, error) {
	plan, err := m.prepareMirrorOperation(ctx, req, newMirrorPreparation())
	if err != nil {
		if plan != nil {
			return plan.existing, err
		}
		return nil, err
	}
	if plan.Create != nil {
		mirror, err := m.mirrorRepoStore.CreateMirrorRepoRecords(ctx, *plan.Create)
		if err != nil {
			return nil, fmt.Errorf("failed to create mirror repo records: %w", err)
		}
		return mirror, nil
	}
	input := plan.Requeue
	if _, err := m.mirrorTaskJobStore.RequeueMirrorRepoTask(ctx, *input); err != nil {
		return nil, fmt.Errorf("failed to sync mirror repo: %w", err)
	}
	if input.Username != nil {
		plan.existing.Username = *input.Username
		plan.existing.AccessToken = *input.AccessToken
	}
	return plan.existing, nil
}

type preparedMirrorOperation struct {
	database.MirrorBatchItem
	existing *database.Mirror
}

// A preparation belongs to one actor and one request. Existing repositories have their own ACL.
type mirrorPreparation struct {
	writable   map[string]bool
	namespaces map[string]database.Namespace
	user       *database.User
	hosts      map[string]bool
}

func newMirrorPreparation() *mirrorPreparation {
	return &mirrorPreparation{writable: map[string]bool{}, namespaces: map[string]database.Namespace{}, hosts: map[string]bool{}}
}

func (m *mirrorComponentImpl) prepareMirrorOperation(ctx context.Context, req types.CreateMirrorRepoReq, shared *mirrorPreparation) (*preparedMirrorOperation, error) {
	if req.CurrentUser == "" {
		err := fmt.Errorf("current user is required")
		return nil, errorx.BadRequest(err, errorx.Ctx().Set("current user", req.CurrentUser))
	}
	if strings.TrimSpace(req.SourceNamespace) == "" || strings.TrimSpace(req.SourceName) == "" ||
		strings.TrimSpace(req.ForkNamespace) == "" || strings.TrimSpace(req.ForkName) == "" {
		return nil, errorx.BadRequest(
			errors.New("source namespace, source name, fork namespace and fork name are required"), nil,
		)
	}
	priority, err := normalizeMirrorPriority(req.Priority)
	if err != nil {
		return nil, err
	}
	req.Priority = priority
	sourceURL, username, accessToken, err := normalizeMirrorSource(
		req.SourceGitCloneUrl, req.Username, req.AccessToken,
	)
	if err != nil {
		return nil, err
	}
	parsed, err := url.Parse(sourceURL)
	if err != nil {
		return nil, err
	}
	if !shared.hosts[parsed.Host] {
		if err := m.validateMirrorDestination(ctx, sourceURL); err != nil {
			return nil, err
		}
		shared.hosts[parsed.Host] = true
	}
	req.SourceGitCloneUrl = sourceURL
	req.Username = username
	req.AccessToken = accessToken

	namespace, name := resolveMirrorRepoTarget(req)
	if namespace == "" || name == "" {
		err := fmt.Errorf("fork namespace and fork name are required")
		return nil, errorx.BadRequest(err,
			errorx.Ctx().
				Set("fork namespace", namespace).
				Set("fork name", name),
		)
	}

	// Only the admin-protected handler can request organization preparation.
	// Existing organization namespaces are reconciled so retries repair any
	// ReBAC write that failed after the database transaction committed.
	if req.AllowAutoCreateOrganization {
		if err := m.ensureMirrorOrgNamespace(ctx, namespace, req.CurrentUser); err != nil {
			return nil, fmt.Errorf("failed to ensure mirror target organization: %w", err)
		}
	}

	repo, err := m.repoStore.FindByPath(ctx, req.RepoType, namespace, name)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("failed to check target repo existence, error: %w", err)
	}

	if repo != nil && repo.ID != 0 {
		return m.prepareExistingMirrorOperation(ctx, req, repo)
	}

	return m.prepareNewMirrorOperation(ctx, req, shared)
}

func (m *mirrorComponentImpl) prepareNewMirrorOperation(ctx context.Context, req types.CreateMirrorRepoReq, shared *mirrorPreparation) (*preparedMirrorOperation, error) {
	namespace, name := resolveMirrorRepoTarget(req)
	if !shared.writable[namespace] {
		canWrite, err := m.repoComp.CheckCurrentUserPermission(ctx, req.CurrentUser, namespace, rebac.NamespaceCanWrite)
		if err != nil {
			return nil, fmt.Errorf("failed to check mirror repo permission: %w", err)
		}
		if !canWrite {
			return nil, errorx.ErrForbiddenMsg("users do not have permission to create mirror in this namespace")
		}
		shared.writable[namespace] = true
	}
	if req.CreateTargetRepo != nil && !*req.CreateTargetRepo {
		return nil, errorx.RepoNotFound(
			errors.New("target repository does not exist"),
			errorx.Ctx().
				Set("repo type", req.RepoType).
				Set("target namespace", namespace).
				Set("target name", name),
		)
	}

	// Request ingress selects public defaults; internal callers retain their private fallback.
	private := true
	if req.Private != nil {
		private = *req.Private
	}
	metadata, err := m.fetchMirrorRepoMetadata(ctx, req)
	if err != nil {
		return nil, err
	}

	createRepoReq := types.CreateRepoReq{
		Username:      req.CurrentUser,
		Namespace:     namespace,
		Name:          name,
		Nickname:      name,
		Description:   req.Description,
		Private:       private,
		License:       req.License,
		DefaultBranch: req.DefaultBranch,
		RepoType:      req.RepoType,
		ToolCount:     len(req.MCPServerAttributes.Tools),
		StarCount:     req.MCPServerAttributes.StarCount,
	}
	applyMirrorRepoMetadata(&createRepoReq, metadata)

	sourceType, sourcePath := "", ""
	if !req.SkipSourcePath {
		sourceType, sourcePath, _ = common.GetSourceTypeAndPathFromURL(req.SourceGitCloneUrl)
	}
	dbRepo, targetNamespace, err := m.prepareMirrorRepository(ctx, createRepoReq, sourceType, sourcePath, shared)
	if err != nil {
		return nil, fmt.Errorf("failed to prepare mirror repository, error: %w", err)
	}
	// Models stay hidden until synchronization finishes; other types use the requested visibility immediately.
	if req.RepoType == types.ModelRepo {
		dbRepo.Private = true
		dbRepo.PendingPublish = !private
	}

	return prepareMirrorRecords(req, dbRepo, metadata, &targetNamespace)
}

func (m *mirrorComponentImpl) prepareExistingMirrorOperation(ctx context.Context, req types.CreateMirrorRepoReq, repo *database.Repository) (*preparedMirrorOperation, error) {
	namespace, name := resolveMirrorRepoTarget(req)
	canWrite, err := m.repoComp.CheckUserRepoPermission(ctx, req.CurrentUser, repo, rebac.RepositoryCanWrite)
	if err != nil {
		return nil, fmt.Errorf("failed to check existing mirror repo permission: %w", err)
	}
	if !canWrite {
		return nil, errorx.ErrForbiddenMsg("users do not have permission to create mirror for this repo")
	}
	if req.CreateTargetRepo != nil && *req.CreateTargetRepo {
		return nil, errorx.ErrRepoAlreadyExist
	}

	mirror, err := m.mirrorStore.FindByRepoID(ctx, repo.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("failed to find mirror by target repo, error: %w", err)
	}

	// mirror exists
	if mirror != nil && mirror.ID != 0 {
		if mirror.SourceUrl == req.SourceGitCloneUrl {
			return m.prepareMirrorRetry(ctx, req, repo, mirror)
		}
		return &preparedMirrorOperation{existing: &database.Mirror{RepositoryID: repo.ID}}, errorx.MirrorSourceConflict(
			fmt.Errorf("target repo already has mirror source url: %s", mirror.SourceUrl),
			errorx.Ctx().
				Set("repo type", req.RepoType).
				Set("target namespace", namespace).
				Set("target name", name).
				Set("source url", req.SourceGitCloneUrl),
		)
	}

	if req.RejectUnmirroredTarget {
		return nil, errorx.ErrRepoAlreadyExist
	}

	metadata, err := m.prepareExistingMirrorRepoMetadata(ctx, repo, req)
	if err != nil {
		return nil, err
	}
	return prepareMirrorRecords(req, repo, metadata, nil)
}

func (m *mirrorComponentImpl) prepareMirrorRetry(ctx context.Context, req types.CreateMirrorRepoReq, repo *database.Repository, mirror *database.Mirror) (*preparedMirrorOperation, error) {
	if req.RejectUnmirroredTarget && req.Private != nil && *req.Private && !repo.Private {
		return nil, fmt.Errorf("cannot sync a private source into an existing public repository: %w", errorx.ErrMirrorTargetConflict)
	}
	metadata, err := m.prepareExistingMirrorRepoMetadata(ctx, repo, req)
	if err != nil {
		return nil, err
	}
	metadataUpdate, err := buildMirrorRepoMetadataUpdate(req, repo, metadata)
	if err != nil {
		return nil, err
	}

	var usernamePtr, accessTokenPtr *string
	if req.Username != "" {
		usernamePtr = &req.Username
		accessTokenPtr = &req.AccessToken
	}
	retry := &database.RequeueMirrorRepoTaskInput{
		MirrorID: mirror.ID, RepositoryID: repo.ID,
		Username: usernamePtr, AccessToken: accessTokenPtr,
		Priority: req.Priority, Urgent: req.Urgent, Metadata: metadataUpdate,
		JobClient: m.mirrorRepoJobClient, JobCancelClient: m.mirrorJobClient,
	}
	item := database.MirrorBatchItem{
		Requeue: retry, SourceURL: req.SourceGitCloneUrl, SourceID: req.MirrorSourceID,
		Private: req.Private != nil && *req.Private,
	}
	return &preparedMirrorOperation{existing: mirror, MirrorBatchItem: item}, nil
}

// fetchMirrorRepoMetadata imports MCP or skill metadata from the source API before repository creation.
func (m *mirrorComponentImpl) fetchMirrorRepoMetadata(ctx context.Context, req types.CreateMirrorRepoReq) (*mirrorRepoMetadata, error) {
	if req.RepoType != types.MCPServerRepo && req.RepoType != types.SkillRepo {
		return nil, nil
	}
	// Explicit MCP attributes remain authoritative for compatibility with existing callers.
	if req.RepoType == types.MCPServerRepo && hasMCPServerAttributes(req.MCPServerAttributes) {
		return nil, nil
	}

	endpoint, err := m.resolveMirrorMetadataEndpoint(ctx, req)
	if err != nil {
		// A source host that is neither OpenCSG SaaS nor backed by a configured
		// mirror source has no metadata API to call. Skip the fetch instead of
		// aborting creation; repository fields stay empty and README content is
		// supplied by the mirrored Git repository itself.
		if errors.Is(err, errorx.ErrMirrorSourceURLInvalid) {
			slog.InfoContext(ctx, "skip mirror metadata fetch: source host is not OpenCSG SaaS and has no configured mirror source",
				slog.String("repo type", string(req.RepoType)),
				slog.String("source url", req.SourceGitCloneUrl))
			return nil, nil
		}
		return nil, err
	}

	clientFactory := m.mirrorMetadataClientFactory
	if clientFactory == nil {
		clientFactory = multisync.FromOpenCSG
	}
	client := clientFactory(endpoint, req.AccessToken)
	version := types.SyncVersion{
		RepoPath: path.Join(path.Base(strings.TrimSpace(req.SourceNamespace)), req.SourceName),
		RepoType: req.RepoType,
	}
	metadata := &mirrorRepoMetadata{}
	switch req.RepoType {
	case types.MCPServerRepo:
		metadata.mcpServer, err = client.MCPServerInfo(ctx, version)
		if err == nil && metadata.mcpServer == nil {
			err = errors.New("source returned empty mcp server metadata")
		}
	case types.SkillRepo:
		metadata.skill, err = client.SkillInfo(ctx, version)
		if err == nil && metadata.skill == nil {
			err = errors.New("source returned empty skill metadata")
		}
	}
	if err != nil {
		return nil, fmt.Errorf("failed to fetch %s mirror metadata: %w", req.RepoType, err)
	}
	return metadata, nil
}

// resolveMirrorMetadataEndpoint returns a trusted OpenCSG-compatible API endpoint for MCP and skill metadata.
func (m *mirrorComponentImpl) resolveMirrorMetadataEndpoint(ctx context.Context, req types.CreateMirrorRepoReq) (string, error) {
	parsedURL, err := url.Parse(req.SourceGitCloneUrl)
	if err != nil {
		return "", errorx.BadRequest(
			fmt.Errorf("failed to parse source git clone url for metadata: %w", err),
			errorx.Ctx().Set("source url", req.SourceGitCloneUrl),
		)
	}
	isOpenCSGSaaS := isOpenCSGSaaSHost(parsedURL.Hostname())

	if req.MirrorSourceID != 0 {
		source, err := m.mirrorSourceStore.Get(ctx, req.MirrorSourceID)
		if errors.Is(err, sql.ErrNoRows) {
			return "", errorx.BadRequest(
				fmt.Errorf("mirror source %d does not exist", req.MirrorSourceID),
				errorx.Ctx().Set("mirror source id", req.MirrorSourceID),
			)
		}
		if err != nil {
			return "", fmt.Errorf("failed to get mirror source metadata endpoint: %w", err)
		}
		if source == nil {
			return "", errorx.BadRequest(
				fmt.Errorf("mirror source %d does not exist", req.MirrorSourceID),
				errorx.Ctx().Set("mirror source id", req.MirrorSourceID),
			)
		}
		if strings.TrimSpace(source.InfoAPIUrl) == "" {
			if isOpenCSGSaaS {
				return openCSGSaaSMetadataEndpoint, nil
			}
			return "", errorx.MirrorSourceURLInvalid(
				fmt.Errorf("source host %q is neither configured by mirror source %d nor OpenCSG SaaS", parsedURL.Hostname(), req.MirrorSourceID),
				errorx.Ctx().
					Set("mirror source id", req.MirrorSourceID).
					Set("repo type", req.RepoType).
					Set("source host", parsedURL.Hostname()).
					Set("source url", req.SourceGitCloneUrl),
			)
		}
		endpoint, err := normalizeMirrorMetadataEndpoint(source.InfoAPIUrl)
		if err != nil {
			return "", errorx.BadRequest(
				fmt.Errorf("invalid info_api_url for mirror source %d: %w", req.MirrorSourceID, err),
				errorx.Ctx().Set("mirror source id", req.MirrorSourceID).Set("info api url", source.InfoAPIUrl),
			)
		}
		return endpoint, nil
	}

	if isOpenCSGSaaS {
		return openCSGSaaSMetadataEndpoint, nil
	}

	return "", errorx.MirrorSourceURLInvalid(
		fmt.Errorf("source host %q is neither a configured mirror source nor OpenCSG SaaS", parsedURL.Hostname()),
		errorx.Ctx().
			Set("repo type", req.RepoType).
			Set("source host", parsedURL.Hostname()).
			Set("source url", req.SourceGitCloneUrl),
	)
}

// isOpenCSGSaaSHost reports whether a Git host uses the trusted OpenCSG SaaS metadata API.
func isOpenCSGSaaSHost(host string) bool {
	switch strings.ToLower(strings.TrimSpace(host)) {
	case "opencsg.com", "hub.opencsg.com":
		return true
	default:
		return false
	}
}

// normalizeMirrorMetadataEndpoint validates a configured OpenCSG API base URL.
func normalizeMirrorMetadataEndpoint(endpoint string) (string, error) {
	endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
	parsedURL, err := url.Parse(endpoint)
	if err != nil {
		return "", fmt.Errorf("invalid mirror metadata endpoint: %w", err)
	}
	if (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") || parsedURL.Hostname() == "" {
		return "", errors.New("mirror metadata endpoint must be an HTTP(S) URL with a host")
	}
	if parsedURL.RawQuery != "" || parsedURL.Fragment != "" {
		return "", errors.New("mirror metadata endpoint must not contain query or fragment")
	}
	return endpoint, nil
}

// hasMCPServerAttributes reports whether a caller supplied legacy MCP metadata explicitly.
func hasMCPServerAttributes(attributes types.MCPServerAttributes) bool {
	return attributes.StarCount != 0 || len(attributes.Tools) != 0 || attributes.AvatarURL != "" ||
		attributes.Configuration.Type != "" || len(attributes.Configuration.Properties) != 0 ||
		len(attributes.Configuration.Required) != 0
}

// applyMirrorRepoMetadata fills API metadata fields while leaving README content to the mirrored Git repository.
func applyMirrorRepoMetadata(req *types.CreateRepoReq, metadata *mirrorRepoMetadata) {
	if metadata == nil {
		return
	}

	var nickname, description, license, defaultBranch string
	switch {
	case metadata.mcpServer != nil:
		nickname = metadata.mcpServer.Nickname
		description = metadata.mcpServer.Description
		license = metadata.mcpServer.License
		defaultBranch = metadata.mcpServer.DefaultBranch
		req.ToolCount = metadata.mcpServer.ToolsNum
		req.StarCount = metadata.mcpServer.StarNum
	case metadata.skill != nil:
		nickname = metadata.skill.Nickname
		description = metadata.skill.Description
		license = metadata.skill.License
		defaultBranch = metadata.skill.DefaultBranch
	}
	if nickname != "" {
		req.Nickname = nickname
	}
	if req.Description == "" {
		req.Description = description
	}
	if req.License == "" {
		req.License = license
	}
	if req.DefaultBranch == "" {
		req.DefaultBranch = defaultBranch
	}
}

// applyMirrorRepoMetadataToExistingRepository refreshes source-owned fields before task creation.
func applyMirrorRepoMetadataToExistingRepository(repo *database.Repository, metadata *mirrorRepoMetadata) {
	if metadata == nil {
		return
	}
	metadataReq := types.CreateRepoReq{
		Nickname:  repo.Nickname,
		StarCount: repo.StarCount,
	}
	applyMirrorRepoMetadata(&metadataReq, metadata)
	if metadataReq.Nickname != "" {
		repo.Nickname = metadataReq.Nickname
	}
	repo.Description = metadataReq.Description
	repo.License = metadataReq.License
	if metadataReq.DefaultBranch != "" {
		repo.DefaultBranch = metadataReq.DefaultBranch
	}
	repo.StarCount = metadataReq.StarCount
}

// buildMirrorRepoMetadataUpdate converts fetched metadata into one transactional update payload.
func buildMirrorRepoMetadataUpdate(req types.CreateMirrorRepoReq, repo *database.Repository, metadata *mirrorRepoMetadata) (*database.MirrorRepoMetadataUpdate, error) {
	if metadata == nil && !(req.RepoType == types.MCPServerRepo && hasMCPServerAttributes(req.MCPServerAttributes)) {
		return nil, nil
	}
	update := &database.MirrorRepoMetadataUpdate{Repository: *repo}
	if req.RepoType == types.MCPServerRepo {
		mcpServer, properties, err := buildMCPServerRows(req.RepoType, req.MCPServerAttributes, metadata)
		if err != nil {
			return nil, err
		}
		update.MCPServer = mcpServer
		update.MCPServerProperties = properties
	}
	if metadata != nil && metadata.skill != nil && !metadata.skill.UpdatedAt.IsZero() {
		updatedAt := metadata.skill.UpdatedAt
		update.SkillLastUpdatedAt = &updatedAt
	}
	return update, nil
}

// normalizeMirrorPriority defaults an omitted priority and rejects values unsupported by workhub.
func normalizeMirrorPriority(priority types.MirrorPriority) (types.MirrorPriority, error) {
	if priority == 0 {
		return types.LowMirrorPriority, nil
	}
	if priority < types.ASAPMirrorPriority || priority > types.LowMirrorPriority {
		err := fmt.Errorf("priority must be between %d and %d", types.ASAPMirrorPriority, types.LowMirrorPriority)
		return 0, errorx.BadRequest(err, errorx.Ctx().Set("priority", priority))
	}
	return priority, nil
}

// ValidateMirrorSourceURL checks a source URL, including embedded credentials, without accessing external dependencies.
// Handlers can use it to report an invalid URL when derived source fields are missing.
func ValidateMirrorSourceURL(sourceURL string) error {
	_, _, _, err := normalizeMirrorSource(sourceURL, "", "")
	return err
}

// normalizeMirrorSource validates and canonicalizes an HTTP(S) mirror source and its credentials.
// Sources must include a namespace and repository; invalid URLs return ErrMirrorSourceURLInvalid.
// Nested namespaces are supported, and credential errors retain their own error type.
func normalizeMirrorSource(sourceURL, username, accessToken string) (string, string, string, error) {
	hasUsername := username != ""
	hasAccessToken := accessToken != ""
	if hasUsername != hasAccessToken {
		return "", "", "", errorx.MirrorSourceRepoAuthInvalid(
			errors.New("username and access token must be provided together"), errorx.Ctx(),
		)
	}

	sourceURL = strings.TrimRight(strings.TrimSpace(sourceURL), "/")
	parsedURL, err := url.Parse(sourceURL)
	if err != nil {
		return "", "", "", errorx.MirrorSourceURLInvalid(
			fmt.Errorf("invalid source git clone url: %w", err), errorx.Ctx(),
		)
	}
	if parsedURL.Scheme != "http" && parsedURL.Scheme != "https" {
		return "", "", "", errorx.MirrorSourceURLInvalid(
			errors.New("source git clone url scheme must be http or https"), errorx.Ctx(),
		)
	}
	if parsedURL.Host == "" || parsedURL.Hostname() == "" {
		return "", "", "", errorx.MirrorSourceURLInvalid(
			errors.New("source git clone url must have a host"), errorx.Ctx(),
		)
	}
	if parsedURL.Path == "" || parsedURL.Path == "/" {
		return "", "", "", errorx.MirrorSourceURLInvalid(
			errors.New("source git clone url must have a repository path"), errorx.Ctx(),
		)
	}
	if parsedURL.RawQuery != "" || parsedURL.Fragment != "" {
		return "", "", "", errorx.MirrorSourceURLInvalid(
			errors.New("source git clone url must not contain query or fragment"), errorx.Ctx(),
		)
	}
	if _, err := mirrorSourcePathSegments(parsedURL.Path); err != nil {
		return "", "", "", err
	}
	if parsedURL.User != nil {
		if hasUsername {
			return "", "", "", errorx.MirrorSourceRepoAuthInvalid(
				errors.New("source URL and explicit credentials must not both contain authentication"), errorx.Ctx(),
			)
		}
		urlAccessToken, hasURLAccessToken := parsedURL.User.Password()
		if parsedURL.User.Username() == "" || !hasURLAccessToken || urlAccessToken == "" {
			return "", "", "", errorx.MirrorSourceRepoAuthInvalid(
				errors.New("source URL username and access token must be provided together"), errorx.Ctx(),
			)
		}
		username = parsedURL.User.Username()
		accessToken = urlAccessToken
		parsedURL.User = nil
	}
	if !strings.HasSuffix(parsedURL.Path, ".git") {
		parsedURL.Path += ".git"
	}
	if _, err := common.ValidatePublicHTTPURL(parsedURL.String()); err != nil {
		return "", "", "", errorx.MirrorSourceURLInvalid(err, errorx.Ctx())
	}
	return parsedURL.String(), username, accessToken, nil
}

// mirrorSourcePathSegments validates the namespace and repository path shared by mirror writes.
// A trailing slash and optional .git suffix are ignored, but empty segments are rejected.
func mirrorSourcePathSegments(sourcePath string) ([]string, error) {
	sourcePath = strings.TrimSuffix(strings.TrimRight(sourcePath, "/"), ".git")
	segments := strings.Split(strings.TrimPrefix(sourcePath, "/"), "/")
	if len(segments) < 2 {
		return nil, errorx.MirrorSourceURLInvalid(errors.New("source git clone url must include a namespace and repository"), errorx.Ctx())
	}
	for _, segment := range segments {
		if strings.TrimSpace(segment) == "" {
			return nil, errorx.MirrorSourceURLInvalid(errors.New("source git clone url must not contain empty namespace or repository path segments"), errorx.Ctx())
		}
	}
	return segments, nil
}

// resolveMirrorRepoTarget trims the explicit local target selected by the single-repository API.
func resolveMirrorRepoTarget(req types.CreateMirrorRepoReq) (string, string) {
	return strings.TrimSpace(req.ForkNamespace), strings.TrimSpace(req.ForkName)
}

// prepareMirrorRecords builds the inputs shared by the single and batch transactions.
func prepareMirrorRecords(req types.CreateMirrorRepoReq, repo *database.Repository, metadata *mirrorRepoMetadata, targetNamespace *database.Namespace) (*preparedMirrorOperation, error) {
	createRepository := repo.ID == 0
	namespace, _ := repo.NamespaceAndName()
	if createRepository && targetNamespace == nil {
		return nil, fmt.Errorf("mirror repository namespace is required")
	}
	mirror := buildMirrorRepoRecord(req, repo, namespace, repo.Name)
	if !createRepository && !req.SkipSourcePath {
		sourceType, sourcePath, _ := common.GetSourceTypeAndPathFromURL(req.SourceGitCloneUrl)
		applyMirrorRepositorySourcePath(repo, sourceType, sourcePath)
	}
	mcpServer, mcpServerProperties, err := buildMCPServerRows(req.RepoType, req.MCPServerAttributes, metadata)
	if err != nil {
		return nil, err
	}
	var metadataUpdate *database.MirrorRepoMetadataUpdate
	if !createRepository {
		metadataUpdate, err = buildMirrorRepoMetadataUpdate(req, repo, metadata)
		if err != nil {
			return nil, err
		}
	}

	records := &database.CreateMirrorRepoRecordsInput{
		Repository:          repo,
		CreateRepository:    createRepository,
		Metadata:            metadataUpdate,
		MCPServer:           mcpServer,
		MCPServerProperties: mcpServerProperties,
		Mirror:              mirror,
		Urgent:              req.Urgent,
	}
	item := database.MirrorBatchItem{Create: records}
	if targetNamespace != nil {
		item.NamespaceID = targetNamespace.ID
	}
	return &preparedMirrorOperation{MirrorBatchItem: item}, nil
}

// prepareMirrorRepository validates repo creation inputs and builds the repository row.
func (m *mirrorComponentImpl) prepareMirrorRepository(ctx context.Context, req types.CreateRepoReq, sourceType, sourcePath string, shared *mirrorPreparation) (*database.Repository, database.Namespace, error) {
	valid, err := common.IsValidName(req.Name)
	if !valid {
		slog.ErrorContext(ctx, "repo name is invalid", slog.Any("error", err))
		return nil, database.Namespace{}, errorx.ErrRepoNameInvalid
	}

	namespace, ok := shared.namespaces[req.Namespace]
	if !ok {
		namespace, err = m.namespaceStore.FindByPath(ctx, req.Namespace)
		if err != nil {
			return nil, database.Namespace{}, errorx.ErrNamespaceNotFound
		}
		shared.namespaces[req.Namespace] = namespace
	}
	if shared.user == nil {
		user, err := m.userStore.FindByUsername(ctx, req.Username)
		if err != nil {
			return nil, database.Namespace{}, errorx.ErrUserNotFound
		}
		if user.Email == "" {
			return nil, database.Namespace{}, errorx.ErrUserEmailEmpty
		}
		shared.user = &user
	}
	user := shared.user

	if req.DefaultBranch == "" {
		req.DefaultBranch = types.MainBranch
	}
	complianceStatus, commercialPermission := types.ClassifyRepositoryLicenseForType(req.RepoType, req.License)

	repoPath := path.Join(namespace.Path, req.Name)
	repo := &database.Repository{
		UserID:               user.ID,
		Path:                 repoPath,
		GitPath:              fmt.Sprintf("%ss_%s", string(req.RepoType), repoPath),
		Name:                 req.Name,
		Nickname:             req.Nickname,
		Description:          req.Description,
		Private:              req.Private,
		License:              req.License,
		ComplianceStatus:     complianceStatus,
		CommercialPermission: commercialPermission,
		Readme:               req.Readme,
		DefaultBranch:        req.DefaultBranch,
		RepositoryType:       req.RepoType,
		StarCount:            req.StarCount,
		User:                 *user,
	}
	applyMirrorRepositorySourcePath(repo, sourceType, sourcePath)
	return repo, namespace, nil
}

// applyMirrorRepositorySourcePath stores known upstream source paths on new repositories.
func applyMirrorRepositorySourcePath(repo *database.Repository, sourceType, sourcePath string) {
	switch sourceType {
	case enum.CSGSource:
		repo.CSGPath = sourcePath
	case enum.HFSource:
		repo.HFPath = sourcePath
	case enum.MSSource:
		repo.MSPath = sourcePath
	case enum.GitHubSource:
		repo.GithubPath = sourcePath
	}
}

// buildMCPServerRows converts fetched or caller-provided MCP metadata into transactional database rows.
func buildMCPServerRows(repoType types.RepositoryType, attributes types.MCPServerAttributes, metadata *mirrorRepoMetadata) (*database.MCPServer, []database.MCPServerProperty, error) {
	if repoType != types.MCPServerRepo {
		return nil, nil, nil
	}
	if metadata != nil && metadata.mcpServer != nil {
		return buildFetchedMCPServerRows(metadata.mcpServer)
	}

	configuration, err := json.Marshal(attributes.Configuration)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to marshal mcp configuration: %w", err)
	}
	tools, err := json.Marshal(struct {
		Tools []types.MCPTool `json:"tools"`
	}{
		Tools: attributes.Tools,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("failed to marshal mcp tools: %w", err)
	}

	mcpServer := &database.MCPServer{
		ToolsNum:      len(attributes.Tools),
		Configuration: string(configuration),
		Schema:        string(tools),
		AvatarURL:     attributes.AvatarURL,
	}
	properties := make([]database.MCPServerProperty, 0, len(attributes.Tools))
	for _, tool := range attributes.Tools {
		schema, err := json.Marshal(tool.InputSchema)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to marshal tool input schema: %w", err)
		}
		properties = append(properties, database.MCPServerProperty{
			Kind:        types.MCPPropTool,
			Name:        tool.Name,
			Description: tool.Description,
			Schema:      string(schema),
		})
	}
	return mcpServer, properties, nil
}

// buildFetchedMCPServerRows preserves full MCP metadata and derives tool properties when the schema includes tools.
func buildFetchedMCPServerRows(metadata *types.MCPServer) (*database.MCPServer, []database.MCPServerProperty, error) {
	mcpServer := &database.MCPServer{
		ToolsNum:        metadata.ToolsNum,
		Configuration:   metadata.Configuration,
		Schema:          metadata.Schema,
		ProgramLanguage: metadata.ProgramLanguage,
		RunMode:         metadata.RunMode,
		InstallDepsCmds: metadata.InstallDepsCmds,
		BuildCmds:       metadata.BuildCmds,
		LaunchCmds:      metadata.LaunchCmds,
		AvatarURL:       metadata.AvatarURL,
	}
	if strings.TrimSpace(metadata.Schema) == "" {
		return mcpServer, nil, nil
	}

	var schema struct {
		Tools []types.MCPTool `json:"tools"`
	}
	if err := json.Unmarshal([]byte(metadata.Schema), &schema); err != nil {
		// The MCP schema is still persisted verbatim when it is not the legacy tools wrapper.
		return mcpServer, nil, nil
	}
	if mcpServer.ToolsNum == 0 {
		mcpServer.ToolsNum = len(schema.Tools)
	}
	properties := make([]database.MCPServerProperty, 0, len(schema.Tools))
	for _, tool := range schema.Tools {
		inputSchema, err := json.Marshal(tool.InputSchema)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to marshal fetched mcp tool input schema: %w", err)
		}
		properties = append(properties, database.MCPServerProperty{
			Kind:        types.MCPPropTool,
			Name:        tool.Name,
			Description: tool.Description,
			Schema:      string(inputSchema),
		})
	}
	return mcpServer, properties, nil
}

// buildMirrorRepoRecord builds the mirror row that will be inserted transactionally.
func buildMirrorRepoRecord(req types.CreateMirrorRepoReq, repo *database.Repository, namespace, name string) database.Mirror {
	mirror := database.Mirror{
		SourceUrl:      req.SourceGitCloneUrl,
		MirrorSourceID: req.MirrorSourceID,
		Username:       req.Username,
		AccessToken:    req.AccessToken,
		Repository:     repo,
		SourceRepoPath: fmt.Sprintf("%s/%s", req.SourceNamespace, req.SourceName),
		Priority:       req.Priority,
	}

	sourceType, _, err := common.GetSourceTypeAndPathFromURL(req.SourceGitCloneUrl)
	if err != nil {
		sourceType = enum.OtherSource
	}
	mirror.LocalRepoPath = fmt.Sprintf("%s_%s_%s_%s", sourceType, req.RepoType, namespace, name)
	return mirror
}

// validateMirrorDestination rejects non-public DNS answers before mirror persistence.
func (m *mirrorComponentImpl) validateMirrorDestination(ctx context.Context, sourceURL string) error {
	if _, err := m.sourcePolicy.ResolveURL(ctx, sourceURL); err != nil {
		return errorx.MirrorSourceURLInvalid(err, errorx.Ctx())
	}
	return nil
}
