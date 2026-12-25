package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockcomp "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
	mockuser "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/user/component"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type stubNamespaceLister struct {
	err error
}

func (s stubNamespaceLister) ListNamespaceAPIKeys(context.Context, *types.GetAccessTokenRequest) (*types.NamespaceAPIKeyList, error) {
	return nil, s.err
}

type forbiddenPersonalStub struct {
	personalTokenHandlerStub
}

func (forbiddenPersonalStub) CreatePersonal(context.Context, string, types.PersonalAccessTokenSettings) (types.PersonalAccessTokenSecret, error) {
	return types.PersonalAccessTokenSecret{}, errorx.ErrForbiddenMsg("multi-sync read-only account only allows mirror access tokens")
}

func TestAccessTokenHandler_MapsForbiddenErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tokenComp := mockuser.NewMockAccessTokenComponent(t)
	sensitiveComp := mockcomp.NewMockSensitiveComponent(t)
	sensitiveComp.EXPECT().CheckRequestV2(mock.Anything, mock.Anything).Return(true, nil).Maybe()

	forbiddenErr := errorx.ErrForbiddenMsg("multi-sync read-only account only allows mirror access tokens")
	tokenComp.EXPECT().Create(mock.Anything, mock.Anything).Return(nil, forbiddenErr).Times(2)
	tokenComp.EXPECT().GetOrCreateFirstAvaiToken(mock.Anything, "multisync", "git", "default").Return("", forbiddenErr).Once()
	tokenComp.EXPECT().GetOrCreateBuiltinAPIKey(mock.Anything, mock.Anything).Return(nil, forbiddenErr).Once()

	h := &AccessTokenHandler{
		c:             tokenComp,
		personal:      forbiddenPersonalStub{},
		namespaceKeys: stubNamespaceLister{err: forbiddenErr},
		sc:            sensitiveComp,
	}

	router := gin.New()
	router.Use(func(c *gin.Context) {
		httpbase.SetCurrentUser(c, "multisync")
		httpbase.SetCurrentUserUUID(c, "multisync-uuid")
		c.Next()
	})
	router.POST("/api/v1/user/:username/tokens", h.Create)
	router.POST("/api/v1/token/:app/:token_name", h.CreateAppToken)
	router.GET("/api/v1/user/:username/tokens/first", h.GetOrCreateFirstAvaiTokens)
	router.GET("/api/v1/namespaces/:uuid/apikeys/builtin", h.GetBuiltinKeys)
	router.GET("/api/v1/namespaces/:uuid/apikeys", h.GetAPIKeys)
	router.POST("/api/v1/user/:username/access-tokens", h.CreatePersonalAccessToken)

	for _, tc := range []struct {
		name   string
		method string
		target string
		body   string
	}{
		{name: "legacy create token", method: http.MethodPost, target: "/api/v1/user/multisync/tokens", body: `{"name":"tok","application":"git"}`},
		{name: "create app token", method: http.MethodPost, target: "/api/v1/token/git/tok", body: `{}`},
		{name: "get or create first token", method: http.MethodGet, target: "/api/v1/user/multisync/tokens/first?app=git&token_name=default"},
		{name: "get or create builtin api key", method: http.MethodGet, target: "/api/v1/namespaces/ns-uuid/apikeys/builtin"},
		{name: "list namespace api keys", method: http.MethodGet, target: "/api/v1/namespaces/ns-uuid/apikeys"},
		{name: "create personal access token", method: http.MethodPost, target: "/api/v1/user/multisync/access-tokens", body: `{"name":"my-pat"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.target, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
		})
	}
}
