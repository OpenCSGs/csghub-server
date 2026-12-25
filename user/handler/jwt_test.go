package handler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockcomponent "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/user/component"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type failingJWTComponent struct{}

// GenerateGitReadToken keeps this failure fixture compatible with the shared signer interface.
func (failingJWTComponent) GenerateGitReadToken(context.Context, string, string) (*types.UserTokenCredential, error) {
	return nil, errors.New("not implemented")
}

func (failingJWTComponent) GenerateLoginToken(context.Context, types.CreateJWTReq) (*types.JWTClaims, string, error) {
	return nil, "", errors.New("not implemented")
}

func (failingJWTComponent) RefreshToken(context.Context, types.RefreshJWTReq) (*types.JWTClaims, string, error) {
	return nil, "", errors.New("not implemented")
}

func (failingJWTComponent) GenerateToken(context.Context, types.CreateJWTReq) (*types.JWTClaims, string, error) {
	return nil, "", errors.New("not implemented")
}

func (failingJWTComponent) ParseToken(context.Context, string) (*types.User, error) {
	return nil, errors.New("invalid token")
}

func TestJWTHandlerVerifyDoesNotExposeToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const secret = "header.payload.signature"

	var logs bytes.Buffer
	originalLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(originalLogger) })

	handler := &JWTHandler{c: failingJWTComponent{}}
	router := gin.New()
	router.GET("/jwt/:token", handler.Verify)
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/jwt/"+secret, nil)

	router.ServeHTTP(response, request)

	require.Equal(t, http.StatusInternalServerError, response.Code)
	require.NotContains(t, response.Body.String(), secret)
	require.NotContains(t, logs.String(), secret)
	require.Contains(t, logs.String(), "failed to verify JWT token")
}

// TestAccountStatusJWTHandler distinguishes missing identities, account denial, and dependency failures.
func TestAccountStatusJWTHandler(t *testing.T) {
	invalidJWTCode := errorx.ErrInvalidJWT.(errorx.CustomError).Code()
	for _, tc := range []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{name: "invalid JWT", err: errorx.ErrInvalidJWT, status: http.StatusUnauthorized, code: invalidJWTCode},
		{name: "deleted user", err: fmt.Errorf("find user: %w", errorx.ErrDatabaseNoRows), status: http.StatusUnauthorized, code: invalidJWTCode},
		{name: "missing identity", err: fmt.Errorf("find user: %w", errorx.ErrUserNotFound), status: http.StatusUnauthorized, code: invalidJWTCode},
		{name: "banned account", err: errorx.ErrAccountBanned, status: http.StatusForbidden, code: errorx.ErrAccountBanned.Code()},
		{name: "database unavailable", err: fmt.Errorf("find user: %w", errorx.HandleDBError(errors.New("database connection refused"), nil)), status: http.StatusInternalServerError},
		{name: "service unavailable", err: context.DeadlineExceeded, status: http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			component := mockcomponent.NewMockJwtComponent(t)
			component.EXPECT().ParseToken(mock.Anything, "retained-jwt").Return(nil, tc.err).Once()
			handler := &JWTHandler{c: component}
			router := gin.New()
			router.GET("/jwt/:token", handler.Verify)
			res := httptest.NewRecorder()
			router.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/jwt/retained-jwt", nil))
			require.Equal(t, tc.status, res.Code)
			if tc.code != "" {
				require.Contains(t, res.Body.String(), tc.code)
			}
		})
	}
}

func TestNewJWTHandler_RedisInit(t *testing.T) {
	mr := miniredis.RunT(t)
	cfg := &config.Config{}
	cfg.JWT.SigningKey = "signing-key"
	cfg.Redis.Endpoint = mr.Addr()

	h, err := NewJWTHandler(cfg)
	require.NoError(t, err)
	require.NotNil(t, h)

	mr.SetError("ERR redis unavailable")
	h, err = NewJWTHandler(cfg)
	require.Error(t, err)
	require.Nil(t, h)
}

func TestJWTHandler_RefreshAdminErrorMapping(t *testing.T) {
	gin.SetMode(gin.TestMode)
	expiresAt := time.Now().Add(2 * time.Hour).Truncate(time.Second)

	for _, tc := range []struct {
		name   string
		err    error
		status int
	}{
		{name: "success", status: http.StatusOK},
		{name: "idle expired maps to 401", err: fmt.Errorf("%w: admin jwt session idle expired", errorx.ErrInvalidJWT), status: http.StatusUnauthorized},
		{name: "redis failure maps to 500", err: errors.New("get admin jwt activity: redis unavailable"), status: http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			comp := mockcomponent.NewMockJwtComponent(t)
			reqBody := types.RefreshJWTReq{UUID: "admin-uuid", OldToken: "old-jwt-token"}
			if tc.err == nil {
				comp.EXPECT().RefreshToken(mock.Anything, reqBody).Return(&types.JWTClaims{
					UUID:             "admin-uuid",
					RegisteredClaims: jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(expiresAt)},
				}, "new-jwt-token", nil).Once()
			} else {
				comp.EXPECT().RefreshToken(mock.Anything, reqBody).Return(nil, "", tc.err).Once()
			}
			h := &JWTHandler{c: comp}
			router := gin.New()
			router.Use(func(c *gin.Context) {
				httpbase.SetCurrentUserUUID(c, "admin-uuid")
				httpbase.SetAuthType(c, httpbase.AuthTypeJwt)
				c.Next()
			})
			router.POST("/admin/common/jwt/token", h.RefreshAdmin)

			req := httptest.NewRequest(http.MethodPost, "/admin/common/jwt/token", strings.NewReader(`{"uuid":"admin-uuid","old_token":"old-jwt-token"}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer old-jwt-token")
			res := httptest.NewRecorder()
			router.ServeHTTP(res, req)
			require.Equal(t, tc.status, res.Code, res.Body.String())
		})
	}
}

func TestJWTHandler_VerifyAdminErrorMapping(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, tc := range []struct {
		name   string
		err    error
		status int
	}{
		{name: "idle expired maps to 401", err: fmt.Errorf("%w: admin jwt session idle expired", errorx.ErrInvalidJWT), status: http.StatusUnauthorized},
		{name: "redis failure maps to 500", err: errors.New("get admin jwt activity: redis unavailable"), status: http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			comp := mockcomponent.NewMockJwtComponent(t)
			comp.EXPECT().ParseToken(mock.Anything, "admin-jwt-token").Return(nil, tc.err).Once()

			h := &JWTHandler{c: comp}
			router := gin.New()
			router.GET("/api/v1/jwt/:token", h.Verify)

			req := httptest.NewRequest(http.MethodGet, "/api/v1/jwt/admin-jwt-token", nil)
			res := httptest.NewRecorder()
			router.ServeHTTP(res, req)
			require.Equal(t, tc.status, res.Code, res.Body.String())
		})
	}
}

func TestJWTHandler_VerifyInternal(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("verifies JWT from JSON body without logging secret", func(t *testing.T) {
		const secret = "header.payload.signature"
		var logs bytes.Buffer
		originalLogger := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
		t.Cleanup(func() { slog.SetDefault(originalLogger) })

		comp := mockcomponent.NewMockJwtComponent(t)
		comp.EXPECT().ParseToken(mock.Anything, secret).Return(&types.User{UUID: "u-1", Username: "alice"}, nil).Once()

		h := &JWTHandler{c: comp}
		router := gin.New()
		router.POST("/api/v1/internal/jwt/verify", h.VerifyInternal)

		req := httptest.NewRequest(http.MethodPost, "/api/v1/internal/jwt/verify", strings.NewReader(`{"token":"`+secret+`"}`))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)

		require.Equal(t, http.StatusOK, res.Code)
		require.Contains(t, res.Body.String(), `"alice"`)
		require.NotContains(t, logs.String(), secret)
	})

	t.Run("missing token returns 400", func(t *testing.T) {
		h := &JWTHandler{c: failingJWTComponent{}}
		router := gin.New()
		router.POST("/api/v1/internal/jwt/verify", h.VerifyInternal)

		req := httptest.NewRequest(http.MethodPost, "/api/v1/internal/jwt/verify", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)

		require.Equal(t, http.StatusBadRequest, res.Code)
	})
}
