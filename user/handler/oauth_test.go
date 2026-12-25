package handler

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockcomp "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/user/component"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/user/component"
)

func TestOAuthHandler_RFCResponsesAndWebJWTGuard(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mc := mockcomp.NewMockOAuthComponent(t)
	cfg := &config.Config{}
	cfg.Frontend.URL = "https://portal.example.com"
	h := NewOAuthHandlerWithComponent(cfg, mc, nil)

	// 1. Metadata emits raw RFC JSON (not httpbase.OK wrapper).
	mc.EXPECT().Metadata(mock.Anything).Return(&types.OAuthMetadata{
		Issuer:                "https://hub.example.com",
		AuthorizationEndpoint: "https://hub.example.com/api/v1/oauth/authorize",
		TokenEndpoint:         "https://hub.example.com/api/v1/oauth/token",
		RevocationEndpoint:    "https://hub.example.com/api/v1/oauth/revoke",
		AuthorizationResponseIssParameterSupported: true,
	}, nil).Once()

	r := gin.New()
	r.GET("/api/v1/oauth/metadata", h.Metadata)
	r.POST("/api/v1/oauth/token", h.Token)
	r.GET("/api/v1/oauth/authorize/context", func(c *gin.Context) {
		httpbase.SetAuthType(c, httpbase.AuthType(c.GetHeader("X-Test-AuthType")))
		httpbase.SetCurrentUserUUID(c, c.GetHeader("X-Test-UUID"))
		h.AuthorizeContext(c)
	})
	r.POST("/api/v1/oauth/authorize/decision", func(c *gin.Context) {
		httpbase.SetAuthType(c, httpbase.AuthType(c.GetHeader("X-Test-AuthType")))
		httpbase.SetCurrentUserUUID(c, c.GetHeader("X-Test-UUID"))
		h.AuthorizeDecision(c)
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/oauth/metadata", nil)
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var meta map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &meta))
	require.Equal(t, "https://hub.example.com", meta["issuer"])
	require.NotContains(t, meta, "msg")

	// 2. Token Basic 401 returns WWW-Authenticate: Basic and raw RFC error JSON.
	mc.EXPECT().Token(mock.Anything, mock.MatchedBy(func(req types.OAuthTokenReq) bool {
		return req.UsedBasicAuth && req.BasicAuthClientID == "partner" && req.BasicAuthClientSecret == "bad"
	})).Return(nil, &component.OAuthProtocolError{
		HTTPStatus:         http.StatusUnauthorized,
		Code:               "invalid_client",
		Description:        "invalid client credentials",
		BasicAuthChallenge: true,
	}).Once()

	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"csg_rt_1"}}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("partner:bad")))
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
	require.Equal(t, `Basic realm="oauth"`, rec.Header().Get("WWW-Authenticate"))
	var errBody map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &errBody))
	require.Equal(t, "invalid_client", errBody["error"])

	// 3. AuthorizeContext & AuthorizeDecision reject OAuthAccessToken (anti-nesting).
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/oauth/authorize/context?flow_token=abc", nil)
	req.Header.Set("X-Test-AuthType", string(httpbase.AuthTypeOAuthAccessToken))
	req.Header.Set("X-Test-UUID", "user-1")
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusForbidden, rec.Code)

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/oauth/authorize/decision", bytes.NewBufferString(`{"flow_token":"abc","approved":true}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Test-AuthType", string(httpbase.AuthTypeOAuthAccessToken))
	req.Header.Set("X-Test-UUID", "user-1")
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusForbidden, rec.Code)

	// 3b. AuthorizeContext & AuthorizeDecision also reject SaaS legacy direct OAuth headers carrying AuthTypeJwt.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/oauth/authorize/context?flow_token=abc", nil)
	req.Header.Set("Authorization", types.HeaderOAuthPrefix+"legacy-oauth-token")
	req.Header.Set("X-Test-AuthType", string(httpbase.AuthTypeJwt))
	req.Header.Set("X-Test-UUID", "user-1")
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusForbidden, rec.Code)

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/oauth/authorize/decision", bytes.NewBufferString(`{"flow_token":"abc","approved":true}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", types.HeaderOAuthPrefix+"legacy-oauth-token")
	req.Header.Set("X-Test-AuthType", string(httpbase.AuthTypeJwt))
	req.Header.Set("X-Test-UUID", "user-1")
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusForbidden, rec.Code)

	// 4. AuthorizeDecision accepts Web AuthTypeJwt.
	mc.EXPECT().AuthorizeDecision(mock.Anything, "user-1", types.OAuthAuthorizeDecisionReq{
		FlowToken: "abc", Approved: true,
	}).Return(&types.OAuthAuthorizeDecisionResp{
		RedirectURL: "http://127.0.0.1:5000/callback?code=c1",
	}, nil).Once()

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/oauth/authorize/decision", bytes.NewBufferString(`{"flow_token":"abc","approved":true}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Test-AuthType", string(httpbase.AuthTypeJwt))
	req.Header.Set("X-Test-UUID", "user-1")
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "http://127.0.0.1:5000/callback?code=c1")

	// 4b. AuthorizeContext preserves 503 temporarily_unavailable.
	mc.EXPECT().AuthorizeContext(mock.Anything, "abc").Return(nil, &component.OAuthProtocolError{
		HTTPStatus:  http.StatusServiceUnavailable,
		Code:        "temporarily_unavailable",
		Description: "oauth state store unavailable",
	}).Once()
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/oauth/authorize/context?flow_token=abc", nil)
	req.Header.Set("X-Test-AuthType", string(httpbase.AuthTypeJwt))
	req.Header.Set("X-Test-UUID", "user-1")
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)

	// 5. RFC 6749 section 2.3.1: Basic auth decodes application/x-www-form-urlencoded client_id and client_secret.
	used, invalid, cid, csec := parseClientBasicAuth("Basic " + base64.StdEncoding.EncodeToString(
		[]byte(url.QueryEscape("cli:1")+":"+url.QueryEscape("abc+123/==")),
	))
	require.True(t, used)
	require.False(t, invalid)
	require.Equal(t, "cli:1", cid)
	require.Equal(t, "abc+123/==", csec)

	used, invalid, _, _ = parseClientBasicAuth("Basic " + base64.StdEncoding.EncodeToString([]byte("cli:%ZZ")))
	require.True(t, used)
	require.True(t, invalid)
}

func TestOAuthHandler_AdminClientEndpoints(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mc := mockcomp.NewMockOAuthComponent(t)
	h := NewOAuthHandlerWithComponent(&config.Config{}, mc, nil)

	r := gin.New()
	r.GET("/api/v1/admin/oauth/clients", h.AdminListClients)
	r.POST("/api/v1/admin/oauth/clients", h.AdminCreateClient)
	r.PUT("/api/v1/admin/oauth/clients/:client_id", h.AdminUpdateClient)
	r.POST("/api/v1/admin/oauth/clients/:client_id/rotate_secret", h.AdminRotateClientSecret)

	mc.EXPECT().AdminListClients(mock.Anything, "cli", 10, 2).Return(&types.AdminListOAuthClientsResp{
		Items: []types.OAuthClientItem{{ClientID: "my-cli", Name: "My CLI", ClientType: types.OAuthClientTypePublic, IsActive: true}},
		Total: 1,
	}, nil).Once()
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/oauth/clients?search=cli&per=10&page=2", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "my-cli")

	mc.EXPECT().AdminCreateClient(mock.Anything, mock.MatchedBy(func(req types.AdminCreateOAuthClientReq) bool {
		return req.Name == "Partner" && req.ClientType == types.OAuthClientTypeConfidential
	})).Return(&types.AdminCreateOAuthClientResp{
		Client:       types.OAuthClientItem{ClientID: "partner", Name: "Partner", ClientType: types.OAuthClientTypeConfidential, IsActive: true},
		ClientSecret: "csg_cs_secret1",
	}, nil).Once()
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/oauth/clients", bytes.NewBufferString(`{"name":"Partner","client_type":"confidential","redirect_uris":["https://partner.example.com/cb"]}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "csg_cs_secret1")

	mc.EXPECT().AdminUpdateClient(mock.Anything, "partner", mock.MatchedBy(func(req types.AdminUpdateOAuthClientReq) bool {
		return req.Name == "Partner v2" && !req.IsActive
	})).Return(&types.OAuthClientItem{ClientID: "partner", Name: "Partner v2", IsActive: false}, nil).Once()
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/admin/oauth/clients/partner", bytes.NewBufferString(`{"name":"Partner v2","redirect_uris":["https://partner.example.com/cb"],"is_active":false}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	mc.EXPECT().AdminRotateClientSecret(mock.Anything, "partner").Return(&types.AdminRotateOAuthClientSecretResp{
		ClientID: "partner", ClientSecret: "csg_cs_secret2",
	}, nil).Once()
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/admin/oauth/clients/partner/rotate_secret", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "csg_cs_secret2")
}

func TestOAuthHandler_AuthorizeErrorRedirect(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{}
	cfg.Frontend.URL = "https://portal.example.com"

	cases := []struct {
		name         string
		err          error
		wantLocation string
	}{
		{
			name: "invalid client redirects to portal oauth authorize with invalid_client",
			err: &component.OAuthProtocolError{
				HTTPStatus:  http.StatusBadRequest,
				Code:        "invalid_client",
				Description: "unknown client_id",
			},
			wantLocation: "https://portal.example.com/oauth/authorize?error_code=invalid_client",
		},
		{
			name: "invalid redirect_uri redirects to portal oauth authorize with invalid_redirect_uri",
			err: &component.OAuthProtocolError{
				HTTPStatus:  http.StatusBadRequest,
				Code:        "invalid_request",
				Description: "invalid redirect_uri",
			},
			wantLocation: "https://portal.example.com/oauth/authorize?error_code=invalid_redirect_uri",
		},
		{
			name: "server error redirects to portal oauth authorize with server_error",
			err: &component.OAuthProtocolError{
				HTTPStatus:  http.StatusInternalServerError,
				Code:        "server_error",
				Description: "oauth issuer is not configured",
			},
			wantLocation: "https://portal.example.com/oauth/authorize?error_code=server_error",
		},
		{
			name: "post-validation protocol error preserves client callback redirect",
			err: &component.OAuthProtocolError{
				HTTPStatus:  http.StatusFound,
				Code:        "invalid_scope",
				Description: "unsupported scope",
				RedirectURL: "http://127.0.0.1:63973/oauth/callback?error=invalid_scope",
			},
			wantLocation: "http://127.0.0.1:63973/oauth/callback?error=invalid_scope",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mc := mockcomp.NewMockOAuthComponent(t)
			h := NewOAuthHandlerWithComponent(cfg, mc, nil)
			mc.EXPECT().Authorize(mock.Anything, mock.Anything).Return(nil, tc.err).Once()

			r := gin.New()
			r.GET("/api/v1/oauth/authorize", h.Authorize)

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/oauth/authorize?client_id=cid&redirect_uri=http%3A%2F%2F127.0.0.1%3A63973%2Foauth%2Fcallback123", nil)
			r.ServeHTTP(rec, req)

			require.Equal(t, http.StatusFound, rec.Code)
			require.Equal(t, tc.wantLocation, rec.Header().Get("Location"))
		})
	}
}
