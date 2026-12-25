package handler

import (
	"bufio"
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockcomp "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/user/component"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// Round-trip through net/http so the handler sees a decoded chunked body,
// including the zero-length final chunk, with unknown content length.
func chunkedRefreshRequest(t *testing.T, path, body string) *http.Request {
	t.Helper()
	req, err := http.NewRequest(http.MethodPut, "http://example.test"+path, io.NopCloser(strings.NewReader(body)))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	var wire bytes.Buffer
	require.NoError(t, req.Write(&wire))
	incoming, err := http.ReadRequest(bufio.NewReader(&wire))
	require.NoError(t, err)
	t.Cleanup(func() { _ = incoming.Body.Close() })
	require.EqualValues(t, -1, incoming.ContentLength)
	require.Equal(t, []string{"chunked"}, incoming.TransferEncoding)
	return incoming
}

func TestTokenExpirationChunkedRefreshRoutes(t *testing.T) {
	expiry := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	stamp := expiry.Format(time.RFC3339)
	for _, route := range []struct {
		path string
		want types.RefreshTokenReq
	}{
		{"/api/v1/token/starship/personal", types.RefreshTokenReq{Username: "owner", App: "starship", TokenName: "personal"}},
		{"/api/v1/namespaces/ns/apikeys/builtin/refresh", types.RefreshTokenReq{Username: "owner", App: "aigateway", TokenName: "builtin", OpUUID: "owner-uuid", NSUUID: "ns"}},
	} {
		t.Run(route.want.App, func(t *testing.T) {
			comp := mockcomp.NewMockAccessTokenComponent(t)
			h := &AccessTokenHandler{c: comp}
			r := gin.New()
			r.Use(func(c *gin.Context) {
				httpbase.SetCurrentUser(c, "owner")
				httpbase.SetCurrentUserUUID(c, "owner-uuid")
			})
			r.PUT("/api/v1/token/:app/:token_name", h.Refresh)
			r.PUT("/api/v1/namespaces/:uuid/apikeys/builtin/refresh", h.RefreshBuiltinKey)
			check := func(query, body string, status int) {
				t.Helper()
				res := httptest.NewRecorder()
				r.ServeHTTP(res, chunkedRefreshRequest(t, route.path+query, body))
				require.Equal(t, status, res.Code, "query %q, body %q", query, body)
			}
			want := route.want
			comp.EXPECT().RefreshToken(mock.Anything, &want).Return(types.CheckAccessTokenResp{}, nil).Once()
			check("", "", http.StatusOK)
			withExpiry := route.want
			withExpiry.NewExpiredAt = expiry
			comp.EXPECT().RefreshToken(mock.Anything, &withExpiry).Return(types.CheckAccessTokenResp{}, nil).Twice()
			check("?expired_at="+stamp, "", http.StatusOK)
			check("", `{"new_expired_at":"`+stamp+`"}`, http.StatusOK)
			check("?expired_at=invalid", "", http.StatusBadRequest)
			check("?expired_at="+stamp+"&new_expired_at="+stamp, "", http.StatusBadRequest)
			permanent := route.want
			permanent.ClearExpiration = true
			comp.EXPECT().RefreshToken(mock.Anything, &permanent).Return(types.CheckAccessTokenResp{}, nil).Once()
			check("", `{"expired_at":null}`, http.StatusOK)
			check("?expired_at="+stamp, `{"expired_at":null}`, http.StatusBadRequest)
			check("", `{"new_expired_at":42}`, http.StatusBadRequest)
			check("?expired_at="+stamp, `{"expired_at":`, http.StatusBadRequest)
			check("?expired_at="+stamp, `{"new_expired_at":"`+stamp+`"}`, http.StatusBadRequest)
		})
	}
}

func TestTokenExpirationRefreshRoutes(t *testing.T) {
	comp := mockcomp.NewMockAccessTokenComponent(t)
	h := &AccessTokenHandler{c: comp}
	r := gin.New()
	r.Use(func(c *gin.Context) { httpbase.SetCurrentUser(c, "owner") })
	r.PUT("/token/:app/:token_name", h.Refresh)
	r.PUT("/namespaces/:uuid/apikeys/builtin/refresh", h.RefreshBuiltinKey)
	for _, path := range []string{"/token/starship/my-token", "/namespaces/ns/apikeys/builtin/refresh"} {
		check := func(query, body string) {
			req := httptest.NewRequest(http.MethodPut, path+query, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			res := httptest.NewRecorder()
			r.ServeHTTP(res, req)
			require.Equal(t, http.StatusBadRequest, res.Code)
		}
		check("?expired_at=", "")
		check("?expired_at=2030-01-01T00:00:00Z&expired_at=2030-01-01T00:00:00Z", "")
		check("", `{"expired_at":""}`)
		check("", `{"new_expired_at":"0001-01-01T00:00:00Z"}`)
		check("?new_expired_at=2030-01-01T00:00:00Z", `{"expired_at":"2030-01-01T00:00:00Z"}`)
		comp.EXPECT().RefreshToken(mock.Anything, mock.MatchedBy(func(req *types.RefreshTokenReq) bool {
			return req.Username == "owner" && req.NewExpiredAt.Equal(time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC))
		})).Return(types.CheckAccessTokenResp{}, errorx.ErrReqParamInvalid).Twice()
		check("?expired_at=2001-01-01T00:00:00Z", "")
		check("", `{"new_expired_at":"2001-01-01T00:00:00Z"}`)
	}
}
