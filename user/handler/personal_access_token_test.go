package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockcomponent "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/user/component"
)

// personalTokenHandlerStub captures dispatch and permissions for management requests.
type personalTokenHandlerStub struct {
	component.PersonalAccessTokenComponent
	list   func(string) ([]types.PersonalAccessToken, error)
	rotate func(string, int64) (types.PersonalAccessTokenSecret, error)
	set    func(string, int64, bool) error
	edit   func(string, int64, types.PersonalAccessTokenEdit) error
}

func (s personalTokenHandlerStub) ListPersonal(_ context.Context, owner string) ([]types.PersonalAccessToken, error) {
	return s.list(owner)
}

func (s personalTokenHandlerStub) RotatePersonal(_ context.Context, owner string, id int64) (types.PersonalAccessTokenSecret, error) {
	return s.rotate(owner, id)
}

func (s personalTokenHandlerStub) SetPersonalActive(_ context.Context, owner string, id int64, active bool) error {
	return s.set(owner, id, active)
}

// EditPersonal records the metadata fields bound by the edit endpoint.
func (s personalTokenHandlerStub) EditPersonal(_ context.Context, owner string, id int64, edit types.PersonalAccessTokenEdit) error {
	return s.edit(owner, id, edit)
}

// TestPersonalAccessTokenResponses checks how the API isolates one-time output
// from list and status responses, and distinguishes unknown IDs from valid ones.
func TestPersonalAccessTokenResponses(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(ctx *gin.Context) { httpbase.SetCurrentUser(ctx, "alice") })
	h := &AccessTokenHandler{personal: personalTokenHandlerStub{
		list: func(owner string) ([]types.PersonalAccessToken, error) {
			require.Equal(t, "alice", owner)
			return []types.PersonalAccessToken{{ID: 17, Token: "ab********cd"}}, nil
		},
		rotate: func(owner string, id int64) (types.PersonalAccessTokenSecret, error) {
			require.Equal(t, "alice", owner)
			if id != 17 {
				return types.PersonalAccessTokenSecret{}, errorx.ErrNotFound
			}
			return types.PersonalAccessTokenSecret{Token: "new-secret"}, nil
		},
		set: func(owner string, id int64, active bool) error {
			require.Equal(t, "alice", owner)
			require.EqualValues(t, 17, id)
			require.False(t, active)
			return nil
		},
	}}
	router.GET("/tokens", h.ListPersonalAccessTokens)
	router.POST("/tokens/:token_id/refresh", h.RefreshPersonalAccessToken)
	router.PATCH("/tokens/:token_id/status", h.SetPersonalAccessTokenStatus)

	request := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		result := httptest.NewRecorder()
		router.ServeHTTP(result, r)
		return result
	}

	refreshed := request(http.MethodPost, "/tokens/17/refresh", "")
	require.Equal(t, http.StatusOK, refreshed.Code)
	require.Equal(t, "no-store", refreshed.Header().Get("Cache-Control"))
	require.Contains(t, refreshed.Body.String(), "new-secret")
	require.Equal(t, http.StatusNotFound, request(http.MethodPost, "/tokens/99/refresh", "").Code)

	list := request(http.MethodGet, "/tokens", "")
	require.Equal(t, http.StatusOK, list.Code)
	require.Contains(t, list.Body.String(), "ab********cd")
	require.NotContains(t, list.Body.String(), "new-secret")

	disabled := request(http.MethodPatch, "/tokens/17/status", "{\"is_active\":false}")
	require.Equal(t, http.StatusOK, disabled.Code)
	require.NotContains(t, disabled.Body.String(), "new-secret")
	require.Equal(t, http.StatusBadRequest, request(http.MethodPatch, "/tokens/17/status", "{}").Code)
}

// TestEditPersonalAccessTokenFields checks partial edits, explicit clearing and
// rejection of invalid expiration values before dispatch to the component.
func TestEditPersonalAccessTokenFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	name := "renamed"
	expiry := time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		body string
		want types.PersonalAccessTokenEdit
		code int
	}{
		{`{"name":"renamed"}`, types.PersonalAccessTokenEdit{Name: &name}, http.StatusOK},
		{`{"expired_at":null}`, types.PersonalAccessTokenEdit{ExpirationProvided: true}, http.StatusOK},
		{`{"expired_at":"2028-01-01T00:00:00Z"}`, types.PersonalAccessTokenEdit{ExpirationProvided: true, ExpiredAt: &expiry}, http.StatusOK},
		{`{"name":"renamed","expired_at":null}`, types.PersonalAccessTokenEdit{Name: &name, ExpirationProvided: true}, http.StatusOK},
		{`{"expired_at":"0001-01-01T00:00:00Z"}`, types.PersonalAccessTokenEdit{}, http.StatusBadRequest},
		{`{"name":"renamed","expired_at":"0001-01-01T01:00:00+01:00"}`, types.PersonalAccessTokenEdit{}, http.StatusBadRequest},
		{`{"expired_at":"invalid"}`, types.PersonalAccessTokenEdit{}, http.StatusBadRequest},
	} {
		t.Run(tc.body, func(t *testing.T) {
			sensitive := mockcomponent.NewMockSensitiveComponent(t)
			if tc.want.Name != nil {
				sensitive.EXPECT().CheckRequestV2(mock.Anything, &types.PersonalAccessTokenSettings{Name: name}).
					Return(true, nil).Once()
			}
			h := &AccessTokenHandler{sc: sensitive, personal: personalTokenHandlerStub{
				edit: func(owner string, id int64, edit types.PersonalAccessTokenEdit) error {
					require.Equal(t, http.StatusOK, tc.code)
					require.Equal(t, "alice", owner)
					require.EqualValues(t, 17, id)
					require.Equal(t, tc.want, edit)
					return nil
				},
			}}
			router := gin.New()
			router.Use(func(ctx *gin.Context) { httpbase.SetCurrentUser(ctx, "alice") })
			router.PUT("/tokens/:token_id", h.EditPersonalAccessToken)
			request := httptest.NewRequest(http.MethodPut, "/tokens/17", strings.NewReader(tc.body))
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			require.Equal(t, tc.code, response.Code)
		})
	}
}
