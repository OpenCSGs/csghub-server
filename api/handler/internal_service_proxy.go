package handler

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/proxy"
	commonlog "opencsg.com/csghub-server/common/log"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/trace"
)

// oauthExchangeMaxBodyBytes bounds the JSON body buffered before OAuth validation.
const oauthExchangeMaxBodyBytes = 64 << 10

type InternalServiceProxyHandler struct {
	rp proxy.ReverseProxy
}

func NewInternalServiceProxyHandler(remoteEndpoint string) (*InternalServiceProxyHandler, error) {
	rp, err := proxy.NewReverseProxy(remoteEndpoint)
	if err != nil {
		return nil, fmt.Errorf("failed to create reverse proxy: %w", err)
	}
	return &InternalServiceProxyHandler{rp: rp}, nil
}

// Proxy send request to backend service, without change the request path
func (h *InternalServiceProxyHandler) Proxy(ctx *gin.Context) {
	// Log the request URL and header
	slog.Debug("http request", slog.Any("request", commonlog.SafeURL(ctx.Request.URL)), slog.Any("header", sanitizedHeaders(ctx.Request.Header)))

	// Propagate trace ID to backend service
	trace.PropagateTrace(ctx.Request.Context(), ctx.Request.Header)

	// Serve the request using the router
	h.rp.ServeHTTP(ctx.Writer, ctx.Request, "", "")
}

// ProxyToApi similar with Proxy, but change the request path
//
// the target request path can read params from the origin request path. This request will read 'username' from original request:
//
// apiGroup.PUT("/users/:username", userProxyHandler.ProxyToApi("/api/v1/user/%v", "username"))
func (h *InternalServiceProxyHandler) ProxyToApi(api string, originParams ...string) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		slog.Info("proxy user request", slog.Any("request", commonlog.SafeURL(ctx.Request.URL)), slog.Any("header", sanitizedHeaders(ctx.Request.Header)))

		// Propagate trace ID to backend service
		trace.PropagateTrace(ctx.Request.Context(), ctx.Request.Header)

		finalApi := api
		if len(originParams) > 0 {
			var params []any
			for _, op := range originParams {
				params = append(params, ctx.Param(op))
			}
			finalApi = fmt.Sprintf(finalApi, params...)
		}
		h.rp.ServeHTTP(ctx.Writer, ctx.Request, finalApi, "")
	}
}

func sanitizedHeaders(headers map[string][]string) map[string][]string {
	return commonlog.SafeHeaders(headers)
}

// ProxyOAuthExchange forwards an explicit public exchange request to the existing internal User endpoint.
// The public shape cannot invoke legacy login issuance by omitting type or purpose.
// @Summary Exchange an OAuth access token for a purpose-scoped user credential
// @Description OAuth is supplied in access_token. User allows only type=jwt and purpose=repo_read, with a repository and fixed 72-hour validity. The API supplies the internal service key. The request body is limited to 64 KiB.
// @Tags OAuth
// @Accept json
// @Produce json
// @Param body body types.OAuthTokenExchangeRequest true "OAuth credential, token type, purpose and repository"
// @Success 200 {object} types.Response{data=types.OAuthExchangeTokenResp}
// @Failure 400 {object} types.APIBadRequest
// @Failure 401 {object} types.APIUnauthorized
// @Failure 403 {object} types.APIForbidden
// @Failure 413 {object} httpbase.R "Request body too large"
// @Failure 500 {object} types.APIInternalServerError
// @Router /oauth/exchange [post]
func (h *InternalServiceProxyHandler) ProxyOAuthExchange(apiKey string) gin.HandlerFunc {
	forward := h.ProxyToApi("/api/v1/internal/oauth/exchange")
	return func(ctx *gin.Context) {
		if apiKey == "" {
			httpbase.ServerError(ctx, fmt.Errorf("internal OAuth exchange credentials are not configured"))
			return
		}
		ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, oauthExchangeMaxBodyBytes)
		var req types.OAuthTokenExchangeRequest
		if err := ctx.ShouldBindBodyWith(&req, binding.JSON); err != nil {
			if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
				ctx.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, httpbase.R{Msg: "OAuth exchange request body exceeds 64 KiB"})
				return
			}
			httpbase.BadRequest(ctx, "access_token, type, purpose and repository are required")
			return
		}
		// Restore the original body rather than converting the exchange into another RPC contract.
		body := ctx.MustGet(gin.BodyBytesKey).([]byte)
		ctx.Request.Body = io.NopCloser(bytes.NewReader(body))
		ctx.Request.Header.Set("Authorization", "Bearer "+apiKey)
		ctx.Request.Header.Set("Content-Type", "application/json")
		// External session cookies and impersonation query parameters must not reach an internal-key request.
		ctx.Request.Header.Del("Cookie")
		ctx.Request.URL.RawQuery = ""
		forward(ctx)
	}
}
