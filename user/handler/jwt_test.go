package handler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockcomponent "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/user/component"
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
