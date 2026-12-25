package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/api/middleware"
	deploycommon "opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/proxy"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	commonlog "opencsg.com/csghub-server/common/log"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
	"opencsg.com/csghub-server/component"
)

var ErrUnauthorized = errors.New("user not found in session, please access with jwt token first")

type RProxyHandler struct {
	clusterComp     component.ClusterComponent
	spaceComp       component.SpaceComponent
	repoComp        component.RepoComponent
	rproxyDeploy    component.RProxyDeployComponent
	customUIComp    component.AgentCustomUIProxyComponent
	instanceShare   component.InstanceShareComponent
	modSvcClient    rpc.ModerationSvcClient
	revocationStore *middleware.JWTRevocationStore
	cfg             *config.Config
}

func NewRProxyHandler(config *config.Config) (*RProxyHandler, error) {
	return NewRProxyHandlerWithRevocationStore(config, nil)
}

// NewRProxyHandlerWithRevocationStore creates an RProxyHandler sharing an
// externally owned JWTRevocationStore so the router maintains a single Redis
// connection pool across query-JWT exchange, authentication, and Custom UI
// callbacks. When revocationStore is nil, one is initialized from config.
func NewRProxyHandlerWithRevocationStore(config *config.Config, revocationStore *middleware.JWTRevocationStore) (*RProxyHandler, error) {
	spaceComp, err := component.NewSpaceComponent(config)
	if err != nil {
		return nil, fmt.Errorf("failed to create space component,%w", err)
	}
	repoComp, err := component.NewRepoComponent(config)
	if err != nil {
		return nil, fmt.Errorf("failed to create repo component,%w", err)
	}
	instanceShare, err := component.NewInstanceShareComponent(config)
	if err != nil {
		return nil, fmt.Errorf("failed to create instance share component,%w", err)
	}

	var modSvcClient rpc.ModerationSvcClient
	if config.SensitiveCheck.Enable {
		modSvcClient = rpc.NewModerationSvcHttpClient(fmt.Sprintf("%s:%d", config.Moderation.Host, config.Moderation.Port), config.APIToken)
	}

	clusterComp, err := component.NewClusterComponent(config)
	if err != nil {
		return nil, fmt.Errorf("failed to create cluster component,%w", err)
	}

	if revocationStore == nil {
		revocationStore = middleware.NewJWTRevocationStore(config)
	}

	r := &RProxyHandler{
		clusterComp:     clusterComp,
		spaceComp:       spaceComp,
		repoComp:        repoComp,
		rproxyDeploy:    component.NewRProxyDeployComponent(),
		instanceShare:   instanceShare,
		modSvcClient:    modSvcClient,
		revocationStore: revocationStore,
		cfg:             config,
	}
	r.initCustomUIComponent()
	return r, nil
}

func (r *RProxyHandler) Proxy(ctx *gin.Context) {
	if ctx.Request.URL.Path == "/healthz" {
		ctx.Status(http.StatusOK)
		return
	}

	slog.Debug("http request proxy", slog.Any("request", commonlog.SafeURL(ctx.Request.URL)), slog.Any("header", commonlog.SafeHeaders(ctx.Request.Header)))
	appSvcName := r.getSvcName(ctx)
	deploy, err := r.rproxyDeploy.GetDeployBySvcName(ctx.Request.Context(), appSvcName)
	isSandboxDeploy := err == nil && deploy != nil && types.IsSandboxType(deploy.Type)
	isDeletedDeploy := err == nil && deploy != nil && deploy.Status == deploycommon.Deleted
	if (errors.Is(err, errorx.ErrDatabaseNoRows) || isSandboxDeploy || isDeletedDeploy) && r.tryCustomUI(ctx, appSvcName) {
		return
	}
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "failed to get deploy in rproxy", slog.Any("error", err), slog.Any("appSrvName", appSvcName), slog.Any("request", commonlog.SafeURL(ctx.Request.URL)), slog.Any("header", commonlog.SafeHeaders(ctx.Request.Header)))
		httpbase.ServerError(ctx, fmt.Errorf("failed to get deploy, %w", err))
		return
	}
	if deploy.Status == deploycommon.Deleted {
		ctx.Status(http.StatusNotFound)
		return
	}
	username := httpbase.GetCurrentUser(ctx)
	allow, err := r.checkAccessPermission(ctx, deploy, username)

	if err != nil {
		if errors.Is(err, ErrUnauthorized) {
			httpbase.UnauthorizedError(ctx, ErrUnauthorized)
			return
		}

		slog.ErrorContext(ctx.Request.Context(), "failed to check user permission", "error", err)
		httpbase.ServerError(ctx, fmt.Errorf("failed to check user permission,%w", err))
		return
	}

	if allow {
		if httpbase.ShouldRedirectAfterAuthQueryStrip(ctx) {
			_, hasJWT, malformedJWT := common.ExtractQueryParamFold(ctx.Request.URL.RawQuery, "jwt")
			_, hasJWTToken, malformedJWTToken := common.ExtractQueryParamFold(ctx.Request.URL.RawQuery, "jwt_token")
			if malformedJWT || malformedJWTToken {
				httpbase.UnauthorizedError(ctx, errorx.InvalidAuthHeader(errors.New("malformed auth query parameter"), nil))
				return
			}
			if hasJWT || hasJWTToken {
				cleanURL := *ctx.Request.URL
				common.StripAuthQueryParams(&cleanURL)
				httpbase.RedirectAfterAuthQueryStrip(ctx, http.StatusFound, &cleanURL)
				return
			}
		}
		apiname := ctx.Param("api")
		target, host, err := r.getSvcTargetAddress(ctx.Request.Context(), appSvcName, deploy)
		if err != nil {
			slog.ErrorContext(ctx.Request.Context(), "failed to get svc target address", slog.Any("error", err), slog.Any("appSvcName", appSvcName), slog.Any("request", commonlog.SafeURL(ctx.Request.URL)), slog.Any("header", commonlog.SafeHeaders(ctx.Request.Header)))
			httpbase.ServerError(ctx, fmt.Errorf("failed to forward request for svc %s, %w", appSvcName, err))
			return
		}
		slog.Info("proxy target", slog.Any("appSvcName", appSvcName), slog.Any("target", target),
			slog.Any("set-header-host", host), slog.Any("apiname", apiname))
		rp, err := proxy.NewReverseProxy(target, proxy.WithoutAuthCredentials())
		if err != nil {
			slog.ErrorContext(ctx.Request.Context(), "failed to create reverse proxy", slog.Any("error", err), slog.Any("appSvcName", appSvcName))
			httpbase.ServerError(ctx, fmt.Errorf("failed to create reverse proxy for svc %s, %w", appSvcName, err))
			return
		}
		if deploy.Type == types.InferenceType || deploy.Type == types.ServerlessType {
			// no need context path for inference
			contextPath := fmt.Sprintf("/%s/%s", "endpoint", appSvcName)
			apiname = strings.TrimPrefix(apiname, contextPath)
		}
		request := ctx.Request.Clone(ctx.Request.Context())
		common.SanitizeUntrustedProxyRequest(request)
		rp.ServeHTTP(ctx.Writer, request, apiname, host)
	} else {
		slog.Warn("user not allowed to call endpoint api", slog.String("svc_name", appSvcName), slog.Any("user_name", username), slog.Any("deployID", deploy.ID))
		ctx.Status(http.StatusForbidden)
	}
}

func (r *RProxyHandler) checkAccessPermission(ctx *gin.Context, deploy *database.Deploy, username string) (bool, error) {
	var (
		allow bool
		err   error
		space *database.Space
	)
	authType := httpbase.GetAuthType(ctx)
	if authType == httpbase.AuthTypeUserOrgApiKey || authType == httpbase.AuthTypeMultiSyncToken {
		return false, ErrUnauthorized
	}
	if middleware.IsReadOnlyMultiSyncRequest(ctx, r.cfg) || (authType != httpbase.AuthTypeSystemApiKey && r.cfg.IsMultiSyncReadOnlyAccount(username)) {
		return false, nil
	}

	if deploy.SpaceID < 1 {
		// check endpoint for non-space deploy
		allow, err = r.repoComp.AllowAccessEndpoint(ctx.Request.Context(), username, deploy)
		return allow, err
	}

	// get space for deploy
	space, err = r.spaceComp.GetByID(ctx.Request.Context(), deploy.SpaceID)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "failed to get space by id", slog.Any("spaceID", deploy.SpaceID), slog.Any("error", err))
		return false, fmt.Errorf("failed to get space, %w", err)
	}

	if space.Sdk == types.MCPSERVER.Name {
		// check endpoint for mcp type space deploy
		allow, err = r.repoComp.AllowAccessEndpoint(ctx.Request.Context(), username, deploy)
		return allow, err
	}

	// user must login to visit space
	if authType != httpbase.AuthTypeJwt && authType != httpbase.AuthTypeAccessToken {
		slog.ErrorContext(ctx.Request.Context(), "invalid auth type in proxy", slog.Any("AuthType(ctx)", authType), slog.Any("URI", ctx.Request.RequestURI))
		return false, ErrUnauthorized
	}

	// check non-mcp-type space deploy permission
	allow, err = r.repoComp.AllowAccessByRepoID(ctx.Request.Context(), deploy.RepoID, username)
	if err == nil && !allow && r.instanceShare != nil && username != "" {
		res, shareErr := r.instanceShare.ResolveAccess(ctx.Request.Context(), types.InstanceShareTypeSpace, space.ID, username)
		if shareErr != nil {
			return false, shareErr
		}
		allow = res.Allowed
	}

	return allow, err
}

// get service name based on request
func (r *RProxyHandler) getSvcName(ctx *gin.Context) string {
	path := ctx.Request.URL.Path
	host := ctx.Request.Host
	//check if request is from internal endpoint
	if strings.HasPrefix(path, "/endpoint/") {
		//for case: http://127.0.0.1:8080/endpoint/dx1jpfny9hq8
		parts := strings.SplitN(ctx.Request.URL.Path, "/", 5)
		return parts[2]
	} else {
		// for case: https://dx1jpfny9hq8.cn-beijing.aliyun.space.opencsg.com
		domainParts := strings.SplitN(host, ".", 2)
		appSrvName := domainParts[0]
		return appSrvName
	}
}

func (r *RProxyHandler) getSvcTargetAddress(ctx context.Context, appSvcName string, deploy *database.Deploy) (string, string, error) {
	return r.getSvcTargetAddressForFields(ctx, appSvcName, deploy.Endpoint, deploy.ClusterID)
}

func (r *RProxyHandler) getSvcTargetAddressForFields(ctx context.Context, appSvcName, endpoint, clusterID string) (string, string, error) {
	target := fmt.Sprintf("http://%s.%s", appSvcName, r.cfg.Space.InternalRootDomain)
	if endpoint != "" {
		//support multi-cluster
		target = endpoint
	}
	host := ""

	if len(clusterID) < 1 {
		slog.Warn("cluster id of deploy svc is empty", slog.Any("svc", appSvcName))
		return target, host, nil
	}

	req := types.EndpointReq{
		ClusterID: clusterID,
		Target:    target,
		Host:      host,
		Endpoint:  endpoint,
		SvcName:   appSvcName,
	}

	cluster, err := r.clusterComp.GetClusterByID(ctx, req.ClusterID)
	if err != nil {
		return "", "", fmt.Errorf("failed to get cluster by id %s, error: %w", req.ClusterID, err)
	}

	target, host, err = common.ExtractDeployTargetAndHost(ctx, cluster, req)
	return target, host, err
}
