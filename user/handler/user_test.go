package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"github.com/gin-gonic/gin"
	jwtlib "github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockapicomp "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
	"opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/user/component"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/testutil"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	commonlog "opencsg.com/csghub-server/common/log"
	"opencsg.com/csghub-server/common/types"
	usercomponent "opencsg.com/csghub-server/user/component"
)

// TestUserHandler_IndexAll_ResponseContract verifies the retained-user handler returns the
// documented nested envelope (data.data and data.total) with soft-delete timestamps, and
// rejects invalid sorting before calling the component.
func TestUserHandler_IndexAll_ResponseContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	deletedAt := time.Date(2026, 12, 1, 8, 30, 0, 0, time.UTC)
	target := &types.User{ID: 9, Username: "gone-user", DeletedAt: &deletedAt}

	t.Run("returns nested data and total", func(t *testing.T) {
		mockUserComponent := component.NewMockUserComponent(t)
		mockUserComponent.EXPECT().IndexAll(mock.Anything, mock.Anything).Return([]*types.User{target}, 1, nil).Once()
		h := UserHandler{c: mockUserComponent}

		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/account/user/users/all?page=1&per=50", nil)
		w := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(w)
		ctx.Request = req
		h.IndexAll(ctx)

		require.Equal(t, http.StatusOK, w.Code)
		var envelope struct {
			Msg  string              `json:"msg"`
			Data types.AdminUserList `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
		require.Equal(t, "OK", envelope.Msg)
		require.Equal(t, 1, envelope.Data.Total)
		require.Len(t, envelope.Data.Data, 1)
		require.Equal(t, "gone-user", envelope.Data.Data[0].Username)
		require.NotNil(t, envelope.Data.Data[0].DeletedAt)
	})

	t.Run("forwards a valid verify status", func(t *testing.T) {
		mockUserComponent := component.NewMockUserComponent(t)
		mockUserComponent.EXPECT().IndexAll(mock.Anything, mock.MatchedBy(func(req types.UserListReq) bool {
			return req.VerifyStatus == string(types.VerifyStatusApproved)
		})).Return(nil, 0, nil).Once()
		h := UserHandler{c: mockUserComponent}

		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/account/user/users/all?verify_status=approved", nil)
		w := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(w)
		ctx.Request = req
		h.IndexAll(ctx)

		require.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("forwards repeated labels as separate filters", func(t *testing.T) {
		mockUserComponent := component.NewMockUserComponent(t)
		mockUserComponent.EXPECT().IndexAll(mock.Anything, mock.MatchedBy(func(req types.UserListReq) bool {
			return len(req.Labels) == 2 && req.Labels[0] == "vip" && req.Labels[1] == "basic"
		})).Return(nil, 0, nil).Once()
		h := UserHandler{c: mockUserComponent}

		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/account/user/users/all?labels=vip&labels=basic", nil)
		w := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(w)
		ctx.Request = req
		h.IndexAll(ctx)

		require.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("invalid sort is a bad request without component call", func(t *testing.T) {
		mockUserComponent := component.NewMockUserComponent(t)
		h := UserHandler{c: mockUserComponent}

		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/account/user/users/all?sort_by=deleted_at", nil)
		w := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(w)
		ctx.Request = req
		h.IndexAll(ctx)

		require.Equal(t, http.StatusBadRequest, w.Code)
		mockUserComponent.AssertNotCalled(t, "IndexAll", mock.Anything, mock.Anything)
	})
}

// TestUserHandler_RejectsLastOrganizationAdmin verifies deletion and account closure return lastOrgAdmin.
func TestUserHandler_RejectsLastOrganizationAdmin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	expectedErr := errorx.LastOrgAdmin(
		errors.New("cannot delete the last administrator of an organization"),
		errorx.Ctx().Set("username", "u"),
	)
	expectedCustomErr := expectedErr.(errorx.CustomError)
	expectedResponse := httpbase.R{
		Code:    expectedCustomErr.Code(),
		Msg:     expectedCustomErr.Error(),
		Context: expectedCustomErr.Context(),
	}

	t.Run("delete user", func(t *testing.T) {
		tester := testutil.NewGinTester()
		mockUserComponent := component.NewMockUserComponent(t)
		handler := &UserHandler{c: mockUserComponent}
		tester.Handler(handler.Delete)
		mockUserComponent.EXPECT().CheckOperatorAndUser(tester.Ctx(), "u", "u").Return(false, nil)
		mockUserComponent.EXPECT().CheckIfUserIsLastOrgAdmin(tester.Ctx(), "u").Return(true, nil)

		tester.WithUser().WithParam("username", "u").Execute()

		tester.ResponseEqSimple(t, http.StatusConflict, expectedResponse)
	})

	t.Run("close account", func(t *testing.T) {
		tester := testutil.NewGinTester()
		mockUserComponent := component.NewMockUserComponent(t)
		handler := &UserHandler{c: mockUserComponent}
		tester.Handler(handler.CloseAccount)
		mockUserComponent.EXPECT().CheckIfUserIsLastOrgAdmin(tester.Gctx(), "u").Return(true, nil)

		tester.WithUser().WithParam("username", "u").Execute()

		tester.ResponseEqSimple(t, http.StatusConflict, expectedResponse)
	})
}

// TestUserHandler_RejectsAdministratorDeletion stops before scheduling a workflow for an administrator target.
func TestUserHandler_RejectsAdministratorDeletion(t *testing.T) {
	tester := testutil.NewGinTester()
	userComponent := component.NewMockUserComponent(t)
	tester.Handler((&UserHandler{c: userComponent}).Delete)
	userComponent.EXPECT().CheckOperatorAndUser(tester.Ctx(), "u", "target").Return(false, errorx.ErrAdminUserCannotBeDeleted).Once()
	tester.WithUser().WithParam("username", "target").Execute()
	custom := errorx.ErrAdminUserCannotBeDeleted.(errorx.CustomError)
	tester.ResponseEqSimple(t, http.StatusBadRequest, httpbase.R{Code: custom.Code(), Msg: custom.Error()})
}

// TestUserHandler_DeleteUserErrorMapping verifies that deleting a missing target
// user returns 404 while a database lookup failure returns 500.
func TestUserHandler_DeleteUserErrorMapping(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
	}{
		{"missing target user", errorx.ErrNotFound, http.StatusNotFound},
		{"database lookup failure", errors.New("database unavailable"), http.StatusInternalServerError},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tester := testutil.NewGinTester()
			userComponent := component.NewMockUserComponent(t)
			tester.Handler((&UserHandler{c: userComponent}).Delete)
			userComponent.EXPECT().CheckOperatorAndUser(tester.Ctx(), "u", "target").Return(true, tc.err).Once()
			tester.WithUser().WithParam("username", "target").Execute()
			tester.ResponseEqCode(t, tc.status)
		})
	}
}

func TestUserHandler_ResetUserTags_Success(t *testing.T) {
	gin.SetMode(gin.TestMode)
	userUUID := "test-user-uuid"
	tagIDs := []int64{1, 2, 3}
	mockUserComponent := component.NewMockUserComponent(t)
	mockUserComponent.EXPECT().ResetUserTags(mock.Anything, mock.Anything, mock.Anything).Return(nil)
	handler := UserHandler{
		c: mockUserComponent,
	}
	body, _ := json.Marshal(tagIDs)
	req, err := http.NewRequest("POST", "/user/tags", strings.NewReader(string(body)))
	assert.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)
	ctx.Request = req

	ctx.Set(httpbase.CurrentUserUUIDCtxVar, userUUID)
	handler.ResetUserTags(ctx)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestUserHandler_ResetUserTags_Failure(t *testing.T) {
	gin.SetMode(gin.TestMode)

	userUUID := "test-user-uuid"
	tagIDs := []int64{1, 2, 3}

	mockUserComponent := component.NewMockUserComponent(t)
	mockUserComponent.EXPECT().ResetUserTags(mock.Anything, mock.Anything, mock.Anything).Return(errors.New("failed to reset user tags"))

	handler := UserHandler{
		c: mockUserComponent,
	}

	body, err := json.Marshal(tagIDs)
	assert.NoError(t, err)
	req, err := http.NewRequest("POST", "/user/tags", strings.NewReader(string(body)))
	assert.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")

	w := httptest.NewRecorder()

	ctx, _ := gin.CreateTestContext(w)
	ctx.Request = req

	ctx.Set(httpbase.CurrentUserUUIDCtxVar, userUUID)

	handler.ResetUserTags(ctx)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestUserHandler_AdminResetUserTags_MapsInvalidTagIDsTo400(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mockUserComponent := component.NewMockUserComponent(t)
	mockUserComponent.EXPECT().AdminResetUserTags(mock.Anything, "target", mock.Anything, mock.Anything, mock.Anything).
		Return(fmt.Errorf("%w: bad ids", usercomponent.ErrInvalidUserTagIDs))
	handler := UserHandler{c: mockUserComponent}

	body, _ := json.Marshal([]int64{129})
	req, err := http.NewRequest("PUT", "/admin/account/user/user/target/tags", strings.NewReader(string(body)))
	assert.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)
	ctx.Request = req
	ctx.Params = gin.Params{{Key: "identifier", Value: "target"}}

	handler.AdminResetUserTags(ctx)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestUserHandler_AdminResetUserTags_MapsMissingUserTo404(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mockUserComponent := component.NewMockUserComponent(t)
	mockUserComponent.EXPECT().AdminResetUserTags(mock.Anything, "ghost", mock.Anything, mock.Anything, mock.Anything).
		Return(errorx.ErrUserNotFound)
	handler := UserHandler{c: mockUserComponent}

	body, _ := json.Marshal([]int64{1})
	req, err := http.NewRequest("PUT", "/admin/account/user/user/ghost/tags", strings.NewReader(string(body)))
	assert.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)
	ctx.Request = req
	ctx.Params = gin.Params{{Key: "identifier", Value: "ghost"}}

	handler.AdminResetUserTags(ctx)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestUserHandler_AdminResetUserTags_RejectsNullBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mockUserComponent := component.NewMockUserComponent(t)
	handler := UserHandler{c: mockUserComponent}

	req, err := http.NewRequest("PUT", "/admin/account/user/user/target/tags", strings.NewReader("null"))
	assert.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)
	ctx.Request = req
	ctx.Params = gin.Params{{Key: "identifier", Value: "target"}}

	handler.AdminResetUserTags(ctx)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	// A null body must not reach the component as "clear the set".
	mockUserComponent.AssertNotCalled(t, "AdminResetUserTags", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

func TestUserHandler_AdminGetUserTags(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("success", func(t *testing.T) {
		mockUserComponent := component.NewMockUserComponent(t)
		mockUserComponent.EXPECT().AdminGetUserTags(mock.Anything, "target").
			Return([]types.RepoTag{{ID: 1, Name: "low_priority"}}, nil)
		handler := UserHandler{c: mockUserComponent}

		req, _ := http.NewRequest("GET", "/admin/account/user/user/target/tags", nil)
		w := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(w)
		ctx.Request = req
		ctx.Params = gin.Params{{Key: "identifier", Value: "target"}}

		handler.AdminGetUserTags(ctx)
		assert.Equal(t, http.StatusOK, w.Code)
		assert.Contains(t, w.Body.String(), "low_priority")
	})

	t.Run("missing user maps to 404", func(t *testing.T) {
		mockUserComponent := component.NewMockUserComponent(t)
		mockUserComponent.EXPECT().AdminGetUserTags(mock.Anything, "ghost").Return(nil, errorx.ErrUserNotFound)
		handler := UserHandler{c: mockUserComponent}

		req, _ := http.NewRequest("GET", "/admin/account/user/user/ghost/tags", nil)
		w := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(w)
		ctx.Request = req
		ctx.Params = gin.Params{{Key: "identifier", Value: "ghost"}}

		handler.AdminGetUserTags(ctx)
		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("store failure maps to 500", func(t *testing.T) {
		mockUserComponent := component.NewMockUserComponent(t)
		mockUserComponent.EXPECT().AdminGetUserTags(mock.Anything, "target").Return(nil, errors.New("db down"))
		handler := UserHandler{c: mockUserComponent}

		req, _ := http.NewRequest("GET", "/admin/account/user/user/target/tags", nil)
		w := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(w)
		ctx.Request = req
		ctx.Params = gin.Params{{Key: "identifier", Value: "target"}}

		handler.AdminGetUserTags(ctx)
		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestUserHandler_ResetUserTags_UserNotFound(t *testing.T) {
	gin.SetMode(gin.TestMode)

	userUUID := "non-existent-user"
	tagIDs := []int64{1, 2, 3}

	mockUserComponent := component.NewMockUserComponent(t)
	mockUserComponent.EXPECT().ResetUserTags(mock.Anything, mock.Anything, mock.Anything).Return(errorx.ErrUserNotFound)

	handler := UserHandler{
		c: mockUserComponent,
	}

	body, _ := json.Marshal(tagIDs)
	req, err := http.NewRequest("POST", "/user/tags", strings.NewReader(string(body)))
	assert.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")

	w := httptest.NewRecorder()

	ctx, _ := gin.CreateTestContext(w)
	ctx.Request = req

	ctx.Set(httpbase.CurrentUserUUIDCtxVar, userUUID)

	handler.ResetUserTags(ctx)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestUserHandler_GetAdminUserUUIDs(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		mockUserComponent := component.NewMockUserComponent(t)
		mockUserComponent.EXPECT().
			GetAdminUserUUIDs(mock.Anything).
			Return([]string{"admin-uuid", "super-user-uuid"}, nil)
		handler := UserHandler{c: mockUserComponent}
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/user/admin_uuids", nil)

		handler.GetAdminUserUUIDs(ctx)

		assert.Equal(t, http.StatusOK, recorder.Code)
		assert.JSONEq(t, `{
			"msg": "OK",
			"data": {
				"data": ["admin-uuid", "super-user-uuid"],
				"total": 2
			}
		}`, recorder.Body.String())
	})

	t.Run("component error", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		mockUserComponent := component.NewMockUserComponent(t)
		mockUserComponent.EXPECT().
			GetAdminUserUUIDs(mock.Anything).
			Return(nil, errors.New("component error"))
		handler := UserHandler{c: mockUserComponent}
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/user/admin_uuids", nil)

		handler.GetAdminUserUUIDs(ctx)

		assert.Equal(t, http.StatusInternalServerError, recorder.Code)
	})
}

func TestUserHandler_GetAdminEmails(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		mockUserComponent := component.NewMockUserComponent(t)
		mockUserComponent.EXPECT().
			GetAdminEmails(mock.Anything).
			Return([]string{"admin@example.com", "super-user@example.com"}, nil)
		handler := UserHandler{c: mockUserComponent}
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/user/admin_emails", nil)

		handler.GetAdminEmails(ctx)

		assert.Equal(t, http.StatusOK, recorder.Code)
		assert.JSONEq(t, `{
			"msg": "OK",
			"data": {
				"data": ["admin@example.com", "super-user@example.com"],
				"total": 2
			}
		}`, recorder.Body.String())
	})

	t.Run("component error", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		mockUserComponent := component.NewMockUserComponent(t)
		mockUserComponent.EXPECT().
			GetAdminEmails(mock.Anything).
			Return(nil, errors.New("component error"))
		handler := UserHandler{c: mockUserComponent}
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/user/admin_emails", nil)

		handler.GetAdminEmails(ctx)

		assert.Equal(t, http.StatusInternalServerError, recorder.Code)
	})
}

// TestUserHandler_Casdoor verifies redirect targets and keeps authentication tokens out of logs.
func TestUserHandler_Casdoor(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var logs bytes.Buffer
	originalLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() {
		slog.SetDefault(originalLogger)
		for _, secret := range []string{"signed_token", "starship_token", "csghub_token"} {
			assert.NotContains(t, logs.String(), secret)
		}
		assert.Contains(t, logs.String(), "generate login redirect url")
	})
	const (
		mockSigninSuccessRedirectURL       = "http://localhost:8080/signin/success"
		mockSigninFailureRedirectURL       = "http://localhost:8080/signin/failure"
		mockCodeSoulerVScodeRedirectURL    = "vscode://open"
		mockCodeSoulerJetbrainsRedirectURL = "jetbrains://open"
		mockLiteRedirectURL                = "http://127.0.0.1:11437/api/cloud/auth/callback"
	)

	cfg := &config.Config{
		APIServer: struct {
			Port         int    `env:"STARHUB_SERVER_SERVER_PORT" default:"8080"`
			PublicDomain string `env:"STARHUB_SERVER_PUBLIC_DOMAIN" default:"http://localhost:8080"`
			SSHDomain    string `env:"STARHUB_SERVER_SSH_DOMAIN" default:"ssh://git@localhost:2222"`
		}{
			PublicDomain: "http://localhost:8080",
		},
		ServerFailureRedirectURL: mockSigninFailureRedirectURL,
	}
	// Assign fields directly so unrelated User configuration additions do not break this fixture.
	cfg.User.SigninSuccessRedirectURL = mockSigninSuccessRedirectURL
	cfg.User.CodeSoulerVScodeRedirectURL = mockCodeSoulerVScodeRedirectURL
	cfg.User.CodeSoulerJetBrainsRedirectURL = mockCodeSoulerJetbrainsRedirectURL
	cfg.User.LiteRedirectURL = mockLiteRedirectURL
	cfg.User.FlowRedirects = config.FlowRedirects{
		{Name: "langflow", CallbackURL: "https://langflow.example.com/api/v1/callback/casdoor"},
		{Name: "tenant", CallbackURL: "https://tenant.example.com/callback?client_id=app"},
		{Name: "dev-loopback", CallbackURL: "http://localhost:9000/callback"},
	}
	cfg.User.NamespaceLookupMaxUUIDs = 100
	flowRedirects, err := parseFlowRedirects(cfg.User.FlowRedirects)
	require.NoError(t, err)

	t.Run("success signin with casdoor state", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request, _ = http.NewRequest(http.MethodGet, "/casdoor?code=123&state=casdoor", nil)

		mockUserComp := component.NewMockUserComponent(t)
		mockUserComp.EXPECT().Signin(mock.Anything, "123", CASDOOR).Return(&types.JWTClaims{CurrentUser: "testuser"}, "signed_token", nil)

		h := &UserHandler{
			c:                        mockUserComp,
			signinSuccessRedirectURL: mockSigninSuccessRedirectURL,
			signinFailureRedirectURL: mockSigninFailureRedirectURL,
			config:                   cfg,
		}

		h.Casdoor(c)

		assert.Equal(t, http.StatusFound, w.Code)
		assert.Equal(t, "http://localhost:8080/signin/success?jwt=signed_token", w.Header().Get("Location"))
		// Verify Content-Length is either empty or set to 0
		contentLength := w.Header().Get("Content-Length")
		assert.True(t, contentLength == "" || contentLength == "0", "Content-Length should be either empty or 0, got %s", contentLength)
		mockUserComp.AssertExpectations(t)
	})

	t.Run("success signin with vscode state", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request, _ = http.NewRequest(http.MethodGet, "/casdoor?code=123&state=vscode", nil)

		mockUserComp := component.NewMockUserComponent(t)
		mockUserComp.On("Signin", mock.Anything, "123", "vscode").Return(&types.JWTClaims{CurrentUser: "testuser"}, "signed_token", nil)
		mockAccessTokenComp := new(component.MockAccessTokenComponent)
		mockAccessTokenComp.On("GetOrCreateFirstAvaiToken", mock.Anything, "testuser", string(types.AccessTokenAppStarship), "codesouler-vscode").Return("starship_token", nil)

		h := &UserHandler{
			c:                              mockUserComp,
			atc:                            mockAccessTokenComp,
			signinSuccessRedirectURL:       mockSigninSuccessRedirectURL,
			signinFailureRedirectURL:       mockSigninFailureRedirectURL,
			codeSoulerVScodeRedirectURL:    mockCodeSoulerVScodeRedirectURL,
			codeSoulerJetbrainsRedirectURL: mockCodeSoulerJetbrainsRedirectURL,
			config:                         cfg,
		}

		h.Casdoor(c)

		assert.Equal(t, http.StatusFound, w.Code)
		expectedURL := fmt.Sprintf("%s?apikey=%s&portal_url=%s&jwt=%s", mockCodeSoulerVScodeRedirectURL, "starship_token", mockSigninSuccessRedirectURL, "signed_token")
		assert.Equal(t, expectedURL, w.Header().Get("Location"))
		// Verify Content-Length is either empty or set to 0
		contentLength := w.Header().Get("Content-Length")
		assert.True(t, contentLength == "" || contentLength == "0", "Content-Length should be either empty or 0, got %s", contentLength)
		mockUserComp.AssertExpectations(t)
		mockAccessTokenComp.AssertExpectations(t)
	})

	t.Run("success signin with jetbrains state", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request, _ = http.NewRequest(http.MethodGet, "/casdoor?code=123&state=jetbrains", nil)

		mockUserComp := component.NewMockUserComponent(t)
		mockUserComp.On("Signin", mock.Anything, "123", "jetbrains").Return(&types.JWTClaims{CurrentUser: "testuser"}, "signed_token", nil)
		mockAccessTokenComp := new(component.MockAccessTokenComponent)
		mockAccessTokenComp.On("GetOrCreateFirstAvaiToken", mock.Anything, "testuser", string(types.AccessTokenAppStarship), "codesouler-jetbrains").Return("starship_token", nil)

		h := &UserHandler{
			c:                              mockUserComp,
			atc:                            mockAccessTokenComp,
			signinSuccessRedirectURL:       mockSigninSuccessRedirectURL,
			signinFailureRedirectURL:       mockSigninFailureRedirectURL,
			codeSoulerVScodeRedirectURL:    mockCodeSoulerVScodeRedirectURL,
			codeSoulerJetbrainsRedirectURL: mockCodeSoulerJetbrainsRedirectURL,
			config:                         cfg,
		}

		h.Casdoor(c)

		assert.Equal(t, http.StatusFound, w.Code)
		expectedURL := fmt.Sprintf("%s?apikey=%s&portal_url=%s&jwt=%s", mockCodeSoulerJetbrainsRedirectURL, "starship_token", mockSigninSuccessRedirectURL, "signed_token")
		assert.Equal(t, expectedURL, w.Header().Get("Location"))
		// Verify Content-Length is either empty or set to 0
		contentLength := w.Header().Get("Content-Length")
		assert.True(t, contentLength == "" || contentLength == "0", "Content-Length should be either empty or 0, got %s", contentLength)
		mockUserComp.AssertExpectations(t)
		mockAccessTokenComp.AssertExpectations(t)
	})

	t.Run("success signin with lite state", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request, _ = http.NewRequest(http.MethodGet, "/casdoor?code=123&state=lite", nil)

		mockUserComp := component.NewMockUserComponent(t)
		mockUserComp.On("Signin", mock.Anything, "123", LITE).Return(&types.JWTClaims{CurrentUser: "testuser"}, "signed_token", nil)
		mockAccessTokenComp := new(component.MockAccessTokenComponent)
		mockAccessTokenComp.On("GetOrCreateFirstAvaiToken", mock.Anything, "testuser", string(types.AccessTokenAppCSGHub), "csglite").Return("csghub_token", nil)

		h := &UserHandler{
			c:                              mockUserComp,
			atc:                            mockAccessTokenComp,
			signinSuccessRedirectURL:       mockSigninSuccessRedirectURL,
			signinFailureRedirectURL:       mockSigninFailureRedirectURL,
			codeSoulerVScodeRedirectURL:    mockCodeSoulerVScodeRedirectURL,
			codeSoulerJetbrainsRedirectURL: mockCodeSoulerJetbrainsRedirectURL,
			liteRedirectURL:                mockLiteRedirectURL,
			config:                         cfg,
		}

		h.Casdoor(c)

		assert.Equal(t, http.StatusFound, w.Code)
		expectedURL := fmt.Sprintf("%s?token=%s&portal_url=%s&jwt=%s", mockLiteRedirectURL, "csghub_token", mockSigninSuccessRedirectURL, "signed_token")
		assert.Equal(t, expectedURL, w.Header().Get("Location"))
		contentLength := w.Header().Get("Content-Length")
		assert.True(t, contentLength == "" || contentLength == "0", "Content-Length should be either empty or 0, got %s", contentLength)
		mockUserComp.AssertExpectations(t)
		mockAccessTokenComp.AssertExpectations(t)
	})

	t.Run("success signin with flows state matching registered callback", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		state := "https://langflow.example.com/api/v1/callback/casdoor?url=http%3A%2F%2Flangflow.com%2Fflows"
		c.Request, _ = http.NewRequest(http.MethodGet, fmt.Sprintf("/casdoor?code=123&state=%s", url.QueryEscape(state)), nil)

		mockUserComp := component.NewMockUserComponent(t)
		mockUserComp.On("Signin", mock.Anything, "123", state).Return(&types.JWTClaims{CurrentUser: "testuser"}, "signed_token", nil)

		h := &UserHandler{
			c:                        mockUserComp,
			signinSuccessRedirectURL: mockSigninSuccessRedirectURL,
			signinFailureRedirectURL: mockSigninFailureRedirectURL,
			flowRedirects:            flowRedirects,
			config:                   cfg,
		}

		h.Casdoor(c)

		assert.Equal(t, http.StatusFound, w.Code)
		expectedURL := "https://langflow.example.com/api/v1/callback/casdoor?jwt_token=signed_token&url=http%3A%2F%2Flangflow.com%2Fflows"
		assert.Equal(t, expectedURL, w.Header().Get("Location"))
		assert.Equal(t, "no-referrer", w.Header().Get("Referrer-Policy"))
		assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		// Verify Content-Length is either empty or set to 0
		contentLength := w.Header().Get("Content-Length")
		assert.True(t, contentLength == "" || contentLength == "0", "Content-Length should be either empty or 0, got %s", contentLength)
		mockUserComp.AssertExpectations(t)
	})

	t.Run("success signin with registered flow name state", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request, _ = http.NewRequest(http.MethodGet, "/casdoor?code=123&state=langflow", nil)

		mockUserComp := component.NewMockUserComponent(t)
		mockUserComp.On("Signin", mock.Anything, "123", "langflow").Return(&types.JWTClaims{CurrentUser: "testuser"}, "signed_token", nil)

		h := &UserHandler{
			c:                        mockUserComp,
			signinSuccessRedirectURL: mockSigninSuccessRedirectURL,
			signinFailureRedirectURL: mockSigninFailureRedirectURL,
			flowRedirects:            flowRedirects,
			config:                   cfg,
		}

		h.Casdoor(c)

		assert.Equal(t, http.StatusFound, w.Code)
		assert.Equal(t, "https://langflow.example.com/api/v1/callback/casdoor?jwt_token=signed_token", w.Header().Get("Location"))
		mockUserComp.AssertExpectations(t)
	})

	t.Run("success signin with loopback http callback for dev", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request, _ = http.NewRequest(http.MethodGet, "/casdoor?code=123&state=http%3A%2F%2Flocalhost%3A9000%2Fcallback", nil)

		mockUserComp := component.NewMockUserComponent(t)
		mockUserComp.On("Signin", mock.Anything, "123", "http://localhost:9000/callback").Return(&types.JWTClaims{CurrentUser: "testuser"}, "signed_token", nil)

		h := &UserHandler{
			c:                        mockUserComp,
			signinSuccessRedirectURL: mockSigninSuccessRedirectURL,
			signinFailureRedirectURL: mockSigninFailureRedirectURL,
			flowRedirects:            flowRedirects,
			config:                   cfg,
		}

		h.Casdoor(c)

		assert.Equal(t, http.StatusFound, w.Code)
		assert.Equal(t, "http://localhost:9000/callback?jwt_token=signed_token", w.Header().Get("Location"))
		mockUserComp.AssertExpectations(t)
	})

	t.Run("success signin keeps registered callback query params", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request, _ = http.NewRequest(http.MethodGet, "/casdoor?code=123&state=tenant", nil)

		mockUserComp := component.NewMockUserComponent(t)
		mockUserComp.On("Signin", mock.Anything, "123", "tenant").Return(&types.JWTClaims{CurrentUser: "testuser"}, "signed_token", nil)

		h := &UserHandler{
			c:                        mockUserComp,
			signinSuccessRedirectURL: mockSigninSuccessRedirectURL,
			signinFailureRedirectURL: mockSigninFailureRedirectURL,
			flowRedirects:            flowRedirects,
			config:                   cfg,
		}

		h.Casdoor(c)

		assert.Equal(t, http.StatusFound, w.Code)
		assert.Equal(t, "https://tenant.example.com/callback?client_id=app&jwt_token=signed_token", w.Header().Get("Location"))
		mockUserComp.AssertExpectations(t)
	})

	t.Run("success signin merges state query into registered callback query", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		state := "https://tenant.example.com/callback?foo=bar"
		c.Request, _ = http.NewRequest(http.MethodGet, "/casdoor?"+url.Values{"code": {"123"}, "state": {state}}.Encode(), nil)

		mockUserComp := component.NewMockUserComponent(t)
		mockUserComp.On("Signin", mock.Anything, "123", state).Return(&types.JWTClaims{CurrentUser: "testuser"}, "signed_token", nil)

		h := &UserHandler{
			c:                        mockUserComp,
			signinSuccessRedirectURL: mockSigninSuccessRedirectURL,
			signinFailureRedirectURL: mockSigninFailureRedirectURL,
			flowRedirects:            flowRedirects,
			config:                   cfg,
		}

		h.Casdoor(c)

		assert.Equal(t, http.StatusFound, w.Code)
		assert.Equal(t, "https://tenant.example.com/callback?client_id=app&foo=bar&jwt_token=signed_token", w.Header().Get("Location"))
		mockUserComp.AssertExpectations(t)
	})

	t.Run("registered callback query wins over colliding state query", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		state := "https://tenant.example.com/callback?client_id=evil"
		c.Request, _ = http.NewRequest(http.MethodGet, "/casdoor?"+url.Values{"code": {"123"}, "state": {state}}.Encode(), nil)

		mockUserComp := component.NewMockUserComponent(t)
		mockUserComp.On("Signin", mock.Anything, "123", state).Return(&types.JWTClaims{CurrentUser: "testuser"}, "signed_token", nil)

		h := &UserHandler{
			c:                        mockUserComp,
			signinSuccessRedirectURL: mockSigninSuccessRedirectURL,
			signinFailureRedirectURL: mockSigninFailureRedirectURL,
			flowRedirects:            flowRedirects,
			config:                   cfg,
		}

		h.Casdoor(c)

		assert.Equal(t, http.StatusFound, w.Code)
		location := w.Header().Get("Location")
		assert.Equal(t, "https://tenant.example.com/callback?client_id=app&jwt_token=signed_token", location)
		assert.NotContains(t, location, "evil")
		mockUserComp.AssertExpectations(t)
	})

	t.Run("rejects untrusted flows state", func(t *testing.T) {
		cases := []struct {
			name  string
			state string
		}{
			{"userinfo host confusion", "https://langflow.example.com@evil.example/api/v1/callback/casdoor"},
			{"nested domain", "https://evil.langflow.example.com/api/v1/callback/casdoor"},
			{"unregistered host", "https://evil.example/api/v1/callback/casdoor"},
			{"protocol relative", "//langflow.example.com/api/v1/callback/casdoor"},
			{"https downgrade", "http://langflow.example.com/api/v1/callback/casdoor"},
			{"different port", "https://langflow.example.com:8443/api/v1/callback/casdoor"},
			{"different path", "https://langflow.example.com/api/v1/other"},
			{"path trailing slash", "https://langflow.example.com/api/v1/callback/casdoor/"},
			{"ip literal", "https://127.0.0.1/api/v1/callback/casdoor"},
			{"dangerous scheme", "javascript:alert(1)"},
			{"empty state", ""},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request, _ = http.NewRequest(http.MethodGet, "/casdoor?"+url.Values{"code": {"123"}, "state": {tc.state}}.Encode(), nil)

				mockUserComp := component.NewMockUserComponent(t)

				h := &UserHandler{
					c:                        mockUserComp,
					signinSuccessRedirectURL: mockSigninSuccessRedirectURL,
					signinFailureRedirectURL: mockSigninFailureRedirectURL,
					flowRedirects:            flowRedirects,
					config:                   cfg,
				}

				h.Casdoor(c)

				location := w.Header().Get("Location")
				assert.Equal(t, http.StatusFound, w.Code)
				assert.True(t, strings.HasPrefix(location, mockSigninFailureRedirectURL+"?error_code=500&error_message="), "unexpected redirect target %q", location)
				assert.NotContains(t, location, "jwt_token=signed_token")
				assert.NotContains(t, location, "evil.example", "redirect must never carry the attacker-controlled host")
				mockUserComp.AssertExpectations(t)
			})
		}
	})

	t.Run("signin failure", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request, _ = http.NewRequest(http.MethodGet, "/casdoor?code=123&state=casdoor", nil)

		mockUserComp := component.NewMockUserComponent(t)
		mockUserComp.On("Signin", mock.Anything, "123", "casdoor").Return(nil, "", errors.New("signin error"))

		h := &UserHandler{
			c:                        mockUserComp,
			signinSuccessRedirectURL: mockSigninSuccessRedirectURL,
			signinFailureRedirectURL: mockSigninFailureRedirectURL,
			config:                   cfg,
		}

		h.Casdoor(c)

		assert.Equal(t, http.StatusFound, w.Code)
		assert.Contains(t, w.Header().Get("Location"), mockSigninFailureRedirectURL)
		assert.Contains(t, w.Header().Get("Location"), "error_code=500")
		// Verify Content-Length is either empty or set to 0
		contentLength := w.Header().Get("Content-Length")
		assert.True(t, contentLength == "" || contentLength == "0", "Content-Length should be either empty or 0, got %s", contentLength)
		mockUserComp.AssertExpectations(t)
	})

	t.Run("invalid flows state", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request, _ = http.NewRequest(http.MethodGet, "/casdoor?code=123&state=flows%2Finvalid", nil)

		mockUserComp := component.NewMockUserComponent(t)

		h := &UserHandler{
			c:                        mockUserComp,
			signinSuccessRedirectURL: mockSigninSuccessRedirectURL,
			signinFailureRedirectURL: mockSigninFailureRedirectURL,
			config:                   cfg,
		}

		h.Casdoor(c)

		assert.Equal(t, http.StatusFound, w.Code)
		assert.Contains(t, w.Header().Get("Location"), mockSigninFailureRedirectURL)
		assert.Contains(t, w.Header().Get("Location"), "error_code=500")
		// Verify Content-Length is either empty or set to 0
		contentLength := w.Header().Get("Content-Length")
		assert.True(t, contentLength == "" || contentLength == "0", "Content-Length should be either empty or 0, got %s", contentLength)
		mockUserComp.AssertExpectations(t)
	})
}

func TestParseFlowRedirects(t *testing.T) {
	t.Run("accepts registered https and loopback http callbacks", func(t *testing.T) {
		parsed, err := parseFlowRedirects(config.FlowRedirects{
			{Name: "langflow", CallbackURL: "https://langflow.example.com/api/v1/callback/casdoor"},
			{Name: "dev", CallbackURL: "http://localhost:9000/callback"},
			{Name: "dev-ip", CallbackURL: "http://127.0.0.1:9000/callback"},
			{Name: "dev-ipv6", CallbackURL: "http://[::1]:9000/callback"},
		})
		require.NoError(t, err)
		assert.Len(t, parsed, 4)
		assert.Equal(t, "langflow.example.com", parsed["langflow"].Hostname())
		assert.Equal(t, "/api/v1/callback/casdoor", parsed["langflow"].Path)
	})

	t.Run("accepts empty allowlist", func(t *testing.T) {
		parsed, err := parseFlowRedirects(nil)
		require.NoError(t, err)
		assert.Empty(t, parsed)
	})

	for _, tc := range []struct {
		name     string
		callback string
	}{
		{"userinfo", "https://u@langflow.example.com/api/v1/callback/casdoor"},
		{"non-http scheme", "javascript://langflow.example.com/api/v1/callback/casdoor"},
		{"relative url", "/api/v1/callback/casdoor"},
		{"missing host", "https:///api/v1/callback/casdoor"},
		{"unparsable", "http://[::1"},
		{"non-loopback http", "http://flow.example.com/callback"},
		{"private ip http", "http://192.168.1.5/callback"},
	} {
		t.Run("rejects callback with "+tc.name, func(t *testing.T) {
			_, err := parseFlowRedirects(config.FlowRedirects{{Name: "langflow", CallbackURL: tc.callback}})
			require.Error(t, err)
		})
	}

	t.Run("rejects entry with empty name", func(t *testing.T) {
		_, err := parseFlowRedirects(config.FlowRedirects{{CallbackURL: "https://langflow.example.com/api/v1/callback/casdoor"}})
		require.Error(t, err)
	})
}

func TestUserHandler_CasdoorFailureDoesNotLogOAuthCredentials(t *testing.T) {
	var logs bytes.Buffer
	originalLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(originalLogger) })
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	state := rpc.FormatCasdoorSigninState(strings.Repeat("ab", 16), CASDOOR)
	c.Request = httptest.NewRequest(http.MethodGet, "/casdoor?code=code-secret&state="+url.QueryEscape(state), nil)
	c.Request.Header.Set("Cookie", casdoorSigninCookieName+"="+casdoorSigninStateDigest(state))
	comp := component.NewMockUserComponent(t)
	comp.EXPECT().Signin(mock.Anything, "code-secret", state).Return(nil, "", errors.New("signin failed"))
	h := &UserHandler{c: comp, signinFailureRedirectURL: "https://example.com/failure", config: &config.Config{}}
	h.Casdoor(c)
	assert.Equal(t, http.StatusFound, w.Code)
	assert.NotContains(t, logs.String(), "code-secret")
	assert.NotContains(t, logs.String(), state)
	assert.Contains(t, logs.String(), "code_fingerprint")
}

func TestUserHandler_CasdoorSigninAndStateBinding(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const successURL = "https://hub.example.com/signin/success"
	const failureURL = "https://hub.example.com/signin/failure"

	newCfg := func(strict bool) *config.Config {
		cfg := &config.Config{
			SSOType:                  rpc.SSOTypeCasdoor,
			ServerFailureRedirectURL: failureURL,
		}
		cfg.APIServer.PublicDomain = "https://hub.example.com"
		cfg.Casdoor.Endpoint = "https://casdoor.example.com"
		cfg.Casdoor.ClientID = "casdoor-client-id"
		cfg.User.SigninSuccessRedirectURL = successURL
		cfg.User.CasdoorStrictStateBinding = strict
		return cfg
	}

	casdoorSSO := rpc.NewCasdoorClientWithRedirectURI(&casdoorsdk.AuthConfig{
		Endpoint: "https://casdoor.example.com",
		ClientId: "casdoor-client-id",
	}, 0, "https://hub.example.com/api/v1/callback/casdoor")

	const (
		hex32FlowName       = "0123456789abcdef0123456789abcdef"
		hex32PrefixFlowName = "0123456789abcdef0123456789abcdef-legacy"
	)
	flowRedirects, err := parseFlowRedirects(config.FlowRedirects{
		{Name: "langflow", CallbackURL: "https://langflow.example.com/api/v1/callback/casdoor"},
		{Name: hex32FlowName, CallbackURL: "https://hexflow.example.com/api/v1/callback/casdoor"},
		{Name: hex32PrefixFlowName, CallbackURL: "https://hexprefix.example.com/api/v1/callback/casdoor"},
	})
	require.NoError(t, err)

	t.Run("CasdoorSignin delegates to BuildSigninRedirect and sets versioned state with __Host- cookie", func(t *testing.T) {
		for _, tc := range []struct {
			name          string
			queryState    string
			expectedRoute string
		}{
			{name: "default casdoor", queryState: "", expectedRoute: CASDOOR},
			{name: "vscode", queryState: VSCODE, expectedRoute: VSCODE},
			{name: "jetbrains", queryState: JETBRAINS, expectedRoute: JETBRAINS},
			{name: "lite", queryState: LITE, expectedRoute: LITE},
			{name: "registered flow", queryState: "langflow", expectedRoute: "langflow"},
			{name: "32-hex registered flow", queryState: hex32FlowName, expectedRoute: hex32FlowName},
		} {
			t.Run(tc.name, func(t *testing.T) {
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				target := "/api/v1/signin/casdoor"
				if tc.queryState != "" {
					target += "?state=" + url.QueryEscape(tc.queryState)
				}
				c.Request = httptest.NewRequest(http.MethodGet, target, nil)

				comp := component.NewMockUserComponent(t)
				comp.EXPECT().BuildSigninRedirect(mock.Anything, tc.expectedRoute).RunAndReturn(
					func(ctx context.Context, routingState string) (string, string, error) {
						return casdoorSSO.BuildAuthorizationURL(ctx, routingState)
					},
				).Once()

				h := &UserHandler{
					c:                        comp,
					signinSuccessRedirectURL: successURL,
					signinFailureRedirectURL: failureURL,
					flowRedirects:            flowRedirects,
					config:                   newCfg(true),
				}
				h.CasdoorSignin(c)

				require.Equal(t, http.StatusFound, w.Code)
				assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
				assert.Equal(t, "no-referrer", w.Header().Get("Referrer-Policy"))
				assert.Empty(t, w.Body.String())

				loc, err := url.Parse(w.Header().Get("Location"))
				require.NoError(t, err)
				assert.Equal(t, "https", loc.Scheme)
				assert.Equal(t, "casdoor.example.com", loc.Host)
				assert.Equal(t, "/login/oauth/authorize", loc.Path)
				q := loc.Query()
				assert.Equal(t, "casdoor-client-id", q.Get("client_id"))
				assert.Equal(t, "code", q.Get("response_type"))
				assert.Equal(t, "https://hub.example.com/api/v1/callback/casdoor", q.Get("redirect_uri"))

				oauthState := q.Get("state")
				assert.True(t, strings.HasPrefix(oauthState, "csg_v1."))
				nonce, route, ok := rpc.SplitCasdoorSigninState(oauthState)
				require.True(t, ok)
				assert.Len(t, nonce, 32)
				assert.Equal(t, tc.expectedRoute, route)

				cookies := w.Result().Cookies()
				require.Len(t, cookies, 1)
				assert.Equal(t, casdoorSigninCookieName, cookies[0].Name)
				assert.Equal(t, casdoorSigninStateDigest(oauthState), cookies[0].Value)
				assert.Len(t, cookies[0].Value, 64)
				assert.Equal(t, casdoorSigninCookieMaxAge, cookies[0].MaxAge)
				assert.True(t, cookies[0].HttpOnly)
				assert.True(t, cookies[0].Secure)
				assert.Equal(t, "/", cookies[0].Path)
				assert.Empty(t, cookies[0].Domain)
				assert.Equal(t, http.SameSiteLaxMode, cookies[0].SameSite)
				comp.AssertExpectations(t)
			})
		}
	})

	t.Run("CasdoorSignin fails closed on non-Casdoor SSO configuration", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			cfg  *config.Config
		}{
			{
				name: "portico sso",
				cfg: func() *config.Config {
					cfg := newCfg(true)
					cfg.SSOType = rpc.SSOTypePortico
					return cfg
				}(),
			},
			{
				name: "paraview sso",
				cfg: func() *config.Config {
					cfg := newCfg(true)
					cfg.SSOType = rpc.SSOTypeParaview
					return cfg
				}(),
			},
			{
				name: "empty sso type",
				cfg: func() *config.Config {
					cfg := newCfg(true)
					cfg.SSOType = ""
					return cfg
				}(),
			},
			{
				name: "nil config",
				cfg:  nil,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/signin/casdoor?state=casdoor", nil)

				comp := component.NewMockUserComponent(t)
				h := &UserHandler{
					c:                        comp,
					signinFailureRedirectURL: failureURL,
					flowRedirects:            flowRedirects,
					config:                   tc.cfg,
				}
				h.CasdoorSignin(c)

				require.Equal(t, http.StatusFound, w.Code)
				assert.True(t, strings.HasPrefix(w.Header().Get("Location"), failureURL+"?error_code=500&"))
				assert.NotContains(t, w.Header().Get("Location"), "casdoor.example.com")
				assert.Empty(t, w.Result().Cookies())
				comp.AssertExpectations(t)
			})
		}
	})

	t.Run("CasdoorSignin fails closed when BuildSigninRedirect fails or returns non-Casdoor state", func(t *testing.T) {
		t.Run("component error", func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/signin/casdoor?state=casdoor", nil)

			comp := component.NewMockUserComponent(t)
			comp.EXPECT().BuildSigninRedirect(mock.Anything, CASDOOR).Return("", "", errors.New("sso unavailable")).Once()
			h := &UserHandler{
				c:                        comp,
				signinFailureRedirectURL: failureURL,
				flowRedirects:            flowRedirects,
				config:                   newCfg(true),
			}
			h.CasdoorSignin(c)

			require.Equal(t, http.StatusFound, w.Code)
			assert.True(t, strings.HasPrefix(w.Header().Get("Location"), failureURL+"?error_code=500&"))
			assert.Empty(t, w.Result().Cookies())
			comp.AssertExpectations(t)
		})

		t.Run("unexpected state format from mismatched sso client", func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/signin/casdoor?state=casdoor", nil)

			comp := component.NewMockUserComponent(t)
			// Simulate a Portico-style unprefixed state returned from a mismatched client.
			comp.EXPECT().BuildSigninRedirect(mock.Anything, CASDOOR).Return("https://portico.example.com/authorize", strings.Repeat("ab", 16)+"casdoor", nil).Once()
			h := &UserHandler{
				c:                        comp,
				signinFailureRedirectURL: failureURL,
				flowRedirects:            flowRedirects,
				config:                   newCfg(true),
			}
			h.CasdoorSignin(c)

			require.Equal(t, http.StatusFound, w.Code)
			assert.True(t, strings.HasPrefix(w.Header().Get("Location"), failureURL+"?error_code=500&"))
			assert.Empty(t, w.Result().Cookies())
			comp.AssertExpectations(t)
		})
	})

	t.Run("CasdoorSignin rejects untrusted dynamic URL", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/signin/casdoor?state="+url.QueryEscape("https://evil.example.com/cb"), nil)

		comp := component.NewMockUserComponent(t)
		h := &UserHandler{
			c:                        comp,
			signinFailureRedirectURL: failureURL,
			flowRedirects:            flowRedirects,
			config:                   newCfg(true),
		}
		h.CasdoorSignin(c)

		require.Equal(t, http.StatusFound, w.Code)
		assert.True(t, strings.HasPrefix(w.Header().Get("Location"), failureURL+"?error_code=500&"))
		assert.Empty(t, w.Result().Cookies())
		comp.AssertExpectations(t)
	})

	nonce := strings.Repeat("cd", 16)

	t.Run("Casdoor callback succeeds with matching __Host- cookie even in strict mode and clears cookie", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		state := rpc.FormatCasdoorSigninState(nonce, CASDOOR)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/callback/casdoor?code=auth-code&state="+url.QueryEscape(state), nil)
		c.Request.Header.Set("Cookie", casdoorSigninCookieName+"="+casdoorSigninStateDigest(state))

		comp := component.NewMockUserComponent(t)
		comp.EXPECT().Signin(mock.Anything, "auth-code", state).Return(&types.JWTClaims{CurrentUser: "alice"}, "signed-jwt", nil).Once()
		h := &UserHandler{
			c:                        comp,
			signinSuccessRedirectURL: successURL,
			signinFailureRedirectURL: failureURL,
			config:                   newCfg(true),
		}
		h.Casdoor(c)

		require.Equal(t, http.StatusFound, w.Code)
		assert.Equal(t, successURL+"?jwt=signed-jwt", w.Header().Get("Location"))
		cookies := w.Result().Cookies()
		require.Len(t, cookies, 1)
		assert.Equal(t, casdoorSigninCookieName, cookies[0].Name)
		assert.Empty(t, cookies[0].Value)
		assert.Equal(t, -1, cookies[0].MaxAge)
		assert.True(t, cookies[0].HttpOnly)
		assert.True(t, cookies[0].Secure)
		assert.Equal(t, "/", cookies[0].Path)
		assert.Empty(t, cookies[0].Domain)
		assert.Equal(t, http.SameSiteLaxMode, cookies[0].SameSite)
		comp.AssertExpectations(t)
	})

	t.Run("Casdoor compatibility mode preserves registered 32-lowercase-hex FlowRedirects flow names", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			state       string
			expectedURL string
		}{
			{
				name:        "exact 32 lowercase hex flow name",
				state:       hex32FlowName,
				expectedURL: "https://hexflow.example.com/api/v1/callback/casdoor?jwt_token=signed-jwt",
			},
			{
				name:        "32 lowercase hex prefix flow name",
				state:       hex32PrefixFlowName,
				expectedURL: "https://hexprefix.example.com/api/v1/callback/casdoor?jwt_token=signed-jwt",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/callback/casdoor?code=auth-code&state="+url.QueryEscape(tc.state), nil)

				comp := component.NewMockUserComponent(t)
				comp.EXPECT().Signin(mock.Anything, "auth-code", tc.state).Return(&types.JWTClaims{CurrentUser: "alice"}, "signed-jwt", nil).Once()
				h := &UserHandler{
					c:                        comp,
					signinSuccessRedirectURL: successURL,
					signinFailureRedirectURL: failureURL,
					flowRedirects:            flowRedirects,
					config:                   newCfg(false),
				}
				h.Casdoor(c)

				require.Equal(t, http.StatusFound, w.Code)
				assert.Equal(t, tc.expectedURL, w.Header().Get("Location"))
				comp.AssertExpectations(t)
			})
		}

		t.Run("bound versioned state for 32-hex flow name still requires cookie in compatibility mode", func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			boundState := rpc.FormatCasdoorSigninState(nonce, hex32FlowName)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/callback/casdoor?code=auth-code&state="+url.QueryEscape(boundState), nil)

			comp := component.NewMockUserComponent(t)
			h := &UserHandler{
				c:                        comp,
				signinSuccessRedirectURL: successURL,
				signinFailureRedirectURL: failureURL,
				flowRedirects:            flowRedirects,
				config:                   newCfg(false),
			}
			h.Casdoor(c)

			require.Equal(t, http.StatusFound, w.Code)
			assert.True(t, strings.HasPrefix(w.Header().Get("Location"), failureURL+"?error_code=500&"))
			comp.AssertExpectations(t)
		})
	})

	t.Run("CasdoorSignin and callback roundtrip preserves percent-encoded FlowRedirects params", func(t *testing.T) {
		flowState := "https://langflow.example.com/api/v1/callback/casdoor?next=%2Fprojects%2Fdemo%3Ftab%3D1&tag=a+b&semi=x%3By"

		signinRecorder := httptest.NewRecorder()
		signinCtx, _ := gin.CreateTestContext(signinRecorder)
		signinCtx.Request = httptest.NewRequest(http.MethodGet, "/api/v1/signin/casdoor?state="+url.QueryEscape(flowState), nil)

		comp := component.NewMockUserComponent(t)
		comp.EXPECT().BuildSigninRedirect(mock.Anything, flowState).RunAndReturn(
			func(ctx context.Context, routingState string) (string, string, error) {
				return casdoorSSO.BuildAuthorizationURL(ctx, routingState)
			},
		).Once()
		h := &UserHandler{
			c:                        comp,
			signinSuccessRedirectURL: successURL,
			signinFailureRedirectURL: failureURL,
			flowRedirects:            flowRedirects,
			config:                   newCfg(true),
		}
		h.CasdoorSignin(signinCtx)

		require.Equal(t, http.StatusFound, signinRecorder.Code)
		authorizeLoc, err := url.Parse(signinRecorder.Header().Get("Location"))
		require.NoError(t, err)
		oauthState := authorizeLoc.Query().Get("state")
		_, route, ok := rpc.SplitCasdoorSigninState(oauthState)
		require.True(t, ok)
		assert.Equal(t, flowState, route)

		signinCookies := signinRecorder.Result().Cookies()
		require.Len(t, signinCookies, 1)
		assert.Equal(t, casdoorSigninStateDigest(oauthState), signinCookies[0].Value)
		assert.NotContains(t, signinCookies[0].Value, "%")
		assert.NotContains(t, signinCookies[0].Value, "+")
		assert.Equal(t, casdoorSigninCookieMaxAge, signinCookies[0].MaxAge)

		callbackRecorder := httptest.NewRecorder()
		callbackCtx, _ := gin.CreateTestContext(callbackRecorder)
		callbackCtx.Request = httptest.NewRequest(
			http.MethodGet,
			"/api/v1/callback/casdoor?code=auth-code&state="+url.QueryEscape(oauthState),
			nil,
		)
		callbackCtx.Request.AddCookie(signinCookies[0])

		comp.EXPECT().Signin(mock.Anything, "auth-code", oauthState).Return(&types.JWTClaims{CurrentUser: "alice"}, "signed-jwt", nil).Once()
		h.Casdoor(callbackCtx)

		require.Equal(t, http.StatusFound, callbackRecorder.Code)
		finalLoc, err := url.Parse(callbackRecorder.Header().Get("Location"))
		require.NoError(t, err)
		assert.Equal(t, "https", finalLoc.Scheme)
		assert.Equal(t, "langflow.example.com", finalLoc.Host)
		assert.Equal(t, "/api/v1/callback/casdoor", finalLoc.Path)
		assert.Equal(t, "/projects/demo?tab=1", finalLoc.Query().Get("next"))
		assert.Equal(t, "a b", finalLoc.Query().Get("tag"))
		assert.Equal(t, "x;y", finalLoc.Query().Get("semi"))
		assert.Equal(t, "signed-jwt", finalLoc.Query().Get("jwt_token"))

		clearedCookies := callbackRecorder.Result().Cookies()
		require.Len(t, clearedCookies, 1)
		assert.Equal(t, casdoorSigninCookieName, clearedCookies[0].Name)
		assert.Equal(t, -1, clearedCookies[0].MaxAge)
		assert.Empty(t, clearedCookies[0].Value)
		comp.AssertExpectations(t)
	})

	t.Run("same browser can run new bound flow followed by legacy static state flow when non-strict", func(t *testing.T) {
		jar, err := cookiejar.New(nil)
		require.NoError(t, err)
		hubURL, err := url.Parse("https://hub.example.com/api/v1/callback/casdoor")
		require.NoError(t, err)

		comp := component.NewMockUserComponent(t)
		comp.EXPECT().BuildSigninRedirect(mock.Anything, CASDOOR).RunAndReturn(
			func(ctx context.Context, routingState string) (string, string, error) {
				return casdoorSSO.BuildAuthorizationURL(ctx, routingState)
			},
		).Once()
		h := &UserHandler{
			c:                           comp,
			signinSuccessRedirectURL:    successURL,
			signinFailureRedirectURL:    failureURL,
			codeSoulerVScodeRedirectURL: "vscode://opencsg.codesouler/callback",
			flowRedirects:               flowRedirects,
			config:                      newCfg(false),
		}

		// Step 1: start new backend-initiated flow.
		signinRecorder := httptest.NewRecorder()
		signinCtx, _ := gin.CreateTestContext(signinRecorder)
		signinCtx.Request = httptest.NewRequest(http.MethodGet, "https://hub.example.com/api/v1/signin/casdoor?state=casdoor", nil)
		h.CasdoorSignin(signinCtx)
		require.Equal(t, http.StatusFound, signinRecorder.Code)
		jar.SetCookies(hubURL, signinRecorder.Result().Cookies())
		require.Len(t, jar.Cookies(hubURL), 1)

		authorizeLoc, err := url.Parse(signinRecorder.Header().Get("Location"))
		require.NoError(t, err)
		oauthState := authorizeLoc.Query().Get("state")

		// Step 2: complete bound callback and let browser apply Set-Cookie deletion.
		boundCallbackRecorder := httptest.NewRecorder()
		boundCallbackCtx, _ := gin.CreateTestContext(boundCallbackRecorder)
		boundCallbackCtx.Request = httptest.NewRequest(http.MethodGet, "https://hub.example.com/api/v1/callback/casdoor?code=code-1&state="+url.QueryEscape(oauthState), nil)
		for _, ck := range jar.Cookies(hubURL) {
			boundCallbackCtx.Request.AddCookie(ck)
		}
		comp.EXPECT().Signin(mock.Anything, "code-1", oauthState).Return(&types.JWTClaims{CurrentUser: "alice"}, "jwt-1", nil).Once()
		h.Casdoor(boundCallbackCtx)
		require.Equal(t, http.StatusFound, boundCallbackRecorder.Code)
		assert.Equal(t, successURL+"?jwt=jwt-1", boundCallbackRecorder.Header().Get("Location"))
		jar.SetCookies(hubURL, boundCallbackRecorder.Result().Cookies())
		assert.Empty(t, jar.Cookies(hubURL), "matching callback must clear __Host-casdoor_signin_state cookie")

		// Step 3: same browser later runs a legacy static-state flow (non-strict mode).
		legacyRecorder := httptest.NewRecorder()
		legacyCtx, _ := gin.CreateTestContext(legacyRecorder)
		legacyCtx.Request = httptest.NewRequest(http.MethodGet, "https://hub.example.com/api/v1/callback/casdoor?code=code-2&state=casdoor", nil)
		for _, ck := range jar.Cookies(hubURL) {
			legacyCtx.Request.AddCookie(ck)
		}
		comp.EXPECT().Signin(mock.Anything, "code-2", CASDOOR).Return(&types.JWTClaims{CurrentUser: "alice"}, "jwt-2", nil).Once()
		h.Casdoor(legacyCtx)
		require.Equal(t, http.StatusFound, legacyRecorder.Code)
		assert.Equal(t, successURL+"?jwt=jwt-2", legacyRecorder.Header().Get("Location"))
		comp.AssertExpectations(t)
	})

	t.Run("Casdoor callback rejects missing cookie in strict mode", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/callback/casdoor?code=auth-code&state=casdoor", nil)

		comp := component.NewMockUserComponent(t)
		h := &UserHandler{
			c:                        comp,
			signinSuccessRedirectURL: successURL,
			signinFailureRedirectURL: failureURL,
			config:                   newCfg(true),
		}
		h.Casdoor(c)

		require.Equal(t, http.StatusFound, w.Code)
		assert.True(t, strings.HasPrefix(w.Header().Get("Location"), failureURL+"?error_code=500&"))
		comp.AssertExpectations(t)
	})

	t.Run("Casdoor callback rejects mismatched cookie and non-__Host- cookie", func(t *testing.T) {
		boundCasdoorState := rpc.FormatCasdoorSigninState(nonce, CASDOOR)
		boundVSCodeState := rpc.FormatCasdoorSigninState(nonce, VSCODE)
		for _, tc := range []struct {
			name   string
			cookie string
		}{
			{name: "mismatched cookie", cookie: casdoorSigninCookieName + "=" + casdoorSigninStateDigest(boundVSCodeState)},
			{name: "raw unhashed state cookie", cookie: casdoorSigninCookieName + "=" + boundCasdoorState},
			{name: "forged non-host cookie", cookie: "casdoor_signin_state=" + casdoorSigninStateDigest(boundCasdoorState)},
			{name: "bound versioned state without cookie in non-strict mode", cookie: ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/callback/casdoor?code=auth-code&state="+url.QueryEscape(boundCasdoorState), nil)
				if tc.cookie != "" {
					c.Request.Header.Set("Cookie", tc.cookie)
				}

				comp := component.NewMockUserComponent(t)
				h := &UserHandler{
					c:                        comp,
					signinSuccessRedirectURL: successURL,
					signinFailureRedirectURL: failureURL,
					config:                   newCfg(false),
				}
				h.Casdoor(c)

				require.Equal(t, http.StatusFound, w.Code)
				assert.True(t, strings.HasPrefix(w.Header().Get("Location"), failureURL+"?error_code=500&"))
				assert.Empty(t, w.Result().Cookies())
				comp.AssertExpectations(t)
			})
		}
	})

	t.Run("CasdoorSignin authorize INFO log does not leak raw state or nonce", func(t *testing.T) {
		var logs bytes.Buffer
		originalLogger := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo})))
		t.Cleanup(func() { slog.SetDefault(originalLogger) })

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/signin/casdoor?state=langflow", nil)

		comp := component.NewMockUserComponent(t)
		comp.EXPECT().BuildSigninRedirect(mock.Anything, "langflow").RunAndReturn(
			func(ctx context.Context, routingState string) (string, string, error) {
				return casdoorSSO.BuildAuthorizationURL(ctx, routingState)
			},
		).Once()

		h := &UserHandler{
			c:                        comp,
			signinSuccessRedirectURL: successURL,
			signinFailureRedirectURL: failureURL,
			flowRedirects:            flowRedirects,
			config:                   newCfg(true),
		}
		h.CasdoorSignin(c)

		require.Equal(t, http.StatusFound, w.Code)
		loc, err := url.Parse(w.Header().Get("Location"))
		require.NoError(t, err)
		oauthState := loc.Query().Get("state")
		nonce, route, ok := rpc.SplitCasdoorSigninState(oauthState)
		require.True(t, ok)
		require.Equal(t, "langflow", route)

		logged := logs.String()
		assert.Contains(t, logged, "redirecting to casdoor authorization page")
		assert.Contains(t, logged, "https://casdoor.example.com/login/oauth/authorize")
		assert.Contains(t, logged, commonlog.CredentialFingerprint("oauth_state", oauthState))
		assert.NotContains(t, logged, oauthState)
		assert.NotContains(t, logged, url.QueryEscape(oauthState))
		assert.NotContains(t, logged, nonce)
		assert.NotContains(t, logged, "langflow")
		assert.NotContains(t, logged, "state=")
		comp.AssertExpectations(t)
	})
}

func TestHandleConflictCustomError(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name           string
		customErr      errorx.CustomError
		redirectURL    string
		expectedStatus int
		expectedURL    string
		expectRedirect bool
	}{
		{
			name:           "username conflict - successful redirect",
			customErr:      errorx.UsernameExists("testuser").(errorx.CustomError),
			redirectURL:    "https://example.com/error",
			expectedStatus: http.StatusFound,
			expectedURL:    "https://example.com/error?error_code=409&error_message_code=USER-ERR-12&field_name=username&field_value=testuser",
			expectRedirect: true,
		},
		{
			name:           "email conflict - successful redirect",
			customErr:      errorx.EmailExists("test@example.com").(errorx.CustomError),
			redirectURL:    "https://example.com/error",
			expectedStatus: http.StatusFound,
			expectedURL:    "https://example.com/error?error_code=409&error_message_code=USER-ERR-13&field_name=email&field_value=test%40example.com",
			expectRedirect: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(w)
			ctx.Request = httptest.NewRequest("GET", "/test", nil)

			result := handleConflictCustomError(ctx, tt.customErr, tt.redirectURL)

			assert.True(t, result, "handleConflictCustomError should return true for valid conflicts")
			assert.Equal(t, tt.expectedStatus, w.Code, "HTTP status code should be 301 Moved Permanently")

			assert.Equal(t, tt.expectedURL, w.Header().Get("Location"), "Redirect URL should match expected URL")
		})
	}
}

func TestHandleConflictCustomError_InvalidErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name         string
		customErr    errorx.CustomError
		redirectURL  string
		expectReturn bool
	}{
		{
			name:         "non-conflict error - should return false",
			customErr:    errorx.NewCustomError("USER-ERR", 1, nil, nil), // Some other error
			redirectURL:  "https://example.com/error",
			expectReturn: false,
		},
		{
			name:         "username conflict but no username in context",
			customErr:    errorx.NewCustomError("USER-ERR", 18, nil, map[string]interface{}{}), // UsernameExists but no username
			redirectURL:  "https://example.com/error",
			expectReturn: false,
		},
		{
			name:         "email conflict but no email in context",
			customErr:    errorx.NewCustomError("USER-ERR", 19, nil, map[string]interface{}{}), // EmailExists but no email
			redirectURL:  "https://example.com/error",
			expectReturn: false,
		},
		{
			name:         "username conflict but username is not string",
			customErr:    errorx.NewCustomError("USER-ERR", 18, nil, map[string]interface{}{"username": 123}), // UsernameExists but username is int
			redirectURL:  "https://example.com/error",
			expectReturn: false,
		},
		{
			name:         "email conflict but email is not string",
			customErr:    errorx.NewCustomError("USER-ERR", 19, nil, map[string]interface{}{"email": 123}), // EmailExists but email is int
			redirectURL:  "https://example.com/error",
			expectReturn: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(w)

			result := handleConflictCustomError(ctx, tt.customErr, tt.redirectURL)

			assert.Equal(t, tt.expectReturn, result, "handleConflictCustomError should return expected result")

		})
	}
}

func TestExtractConflictInfo(t *testing.T) {
	tests := []struct {
		name          string
		customErr     errorx.CustomError
		expectedField string
		expectedValue string
		expectedOk    bool
	}{
		{
			name:          "username conflict with valid username",
			customErr:     errorx.UsernameExists("testuser").(errorx.CustomError),
			expectedField: "username",
			expectedValue: "testuser",
			expectedOk:    true,
		},
		{
			name:          "email conflict with valid email",
			customErr:     errorx.EmailExists("test@example.com").(errorx.CustomError),
			expectedField: "email",
			expectedValue: "test@example.com",
			expectedOk:    true,
		},
		{
			name:          "username conflict with special characters",
			customErr:     errorx.UsernameExists("user@domain.com").(errorx.CustomError),
			expectedField: "username",
			expectedValue: "user@domain.com",
			expectedOk:    true,
		},
		{
			name:          "email conflict with special characters",
			customErr:     errorx.EmailExists("user+tag@domain.com").(errorx.CustomError),
			expectedField: "email",
			expectedValue: "user+tag@domain.com",
			expectedOk:    true,
		},
		{
			name:          "non-conflict error",
			customErr:     errorx.NewCustomError("USER-ERR", 1, nil, nil),
			expectedField: "",
			expectedValue: "",
			expectedOk:    false,
		},
		{
			name:          "username conflict but no username in context",
			customErr:     errorx.NewCustomError("USER-ERR", 18, nil, map[string]interface{}{}),
			expectedField: "",
			expectedValue: "",
			expectedOk:    false,
		},
		{
			name:          "email conflict but no email in context",
			customErr:     errorx.NewCustomError("USER-ERR", 19, nil, map[string]interface{}{}),
			expectedField: "",
			expectedValue: "",
			expectedOk:    false,
		},
		{
			name:          "username conflict but username is not string",
			customErr:     errorx.NewCustomError("USER-ERR", 18, nil, map[string]interface{}{"username": 123}),
			expectedField: "",
			expectedValue: "",
			expectedOk:    false,
		},
		{
			name:          "email conflict but email is not string",
			customErr:     errorx.NewCustomError("USER-ERR", 19, nil, map[string]interface{}{"email": 123}),
			expectedField: "",
			expectedValue: "",
			expectedOk:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			field, value, ok := extractConflictInfo(tt.customErr)

			assert.Equal(t, tt.expectedField, field, "Field should match expected value")
			assert.Equal(t, tt.expectedValue, value, "Value should match expected value")
			assert.Equal(t, tt.expectedOk, ok, "Ok should match expected value")
		})
	}
}

func TestHandleExportUserInfo(t *testing.T) {
	r := gin.Default()
	mockUserComp := component.NewMockUserComponent(t)
	h := &UserHandler{
		c: mockUserComp,
	}

	ch := make(chan types.UserIndexResp)
	go func() {
		defer close(ch)
		ch <- types.UserIndexResp{
			Users: []*types.User{
				{
					Username: "testuser",
					Email:    "test@example.com",
				},
			},
		}
	}()
	mockUserComp.EXPECT().StreamExportUsers(mock.Anything, mock.Anything).Return(ch, nil)
	r.GET("/users/stream-export", h.ExportUserInfo)

	req, _ := http.NewRequest("GET",
		"/users/stream-export?verify_status=approved&search=test_search&labels=vip&labels=basic",
		nil,
	)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code, "Status code should be 200 OK")
}

func TestRedirectWithoutBody(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name           string
		code           int
		url            string
		expectedStatus int
		expectedHeader string
	}{
		{
			name:           "redirect with 301 status",
			code:           http.StatusMovedPermanently,
			url:            "https://example.com/new-location",
			expectedStatus: http.StatusMovedPermanently,
			expectedHeader: "https://example.com/new-location",
		},
		{
			name:           "redirect with 302 status",
			code:           http.StatusFound,
			url:            "https://example.com/temporary-redirect",
			expectedStatus: http.StatusFound,
			expectedHeader: "https://example.com/temporary-redirect",
		},
		{
			name:           "redirect with 307 status",
			code:           http.StatusTemporaryRedirect,
			url:            "https://example.com/temp-redirect",
			expectedStatus: http.StatusTemporaryRedirect,
			expectedHeader: "https://example.com/temp-redirect",
		},
		{
			name:           "redirect with 308 status",
			code:           http.StatusPermanentRedirect,
			url:            "https://example.com/perm-redirect",
			expectedStatus: http.StatusPermanentRedirect,
			expectedHeader: "https://example.com/perm-redirect",
		},
		{
			name:           "redirect with query parameters",
			code:           http.StatusFound,
			url:            "https://example.com/callback?code=123&state=abc",
			expectedStatus: http.StatusFound,
			expectedHeader: "https://example.com/callback?code=123&state=abc",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(w)
			ctx.Request = httptest.NewRequest("GET", "/test", nil)

			redirectWithoutBody(ctx, tt.code, tt.url)

			// Verify the status code
			assert.Equal(t, tt.expectedStatus, w.Code, "HTTP status code should match")

			// Verify the Location header
			assert.Equal(t, tt.expectedHeader, w.Header().Get("Location"), "Location header should match")

			// Verify Content-Length is either empty or set to 0
			contentLength := w.Header().Get("Content-Length")
			assert.True(t, contentLength == "" || contentLength == "0", "Content-Length should be either empty or 0, got %s", contentLength)

			// Verify that there is no response body
			bodyBytes, err := io.ReadAll(w.Body)
			assert.NoError(t, err, "Should be able to read response body")
			assert.Empty(t, bodyBytes, "Response body should be empty")
			assert.Equal(t, 0, len(bodyBytes), "Response body length should be 0")

			// Verify that the response was aborted (no further processing)
			assert.True(t, ctx.IsAborted(), "Context should be aborted")
		})
	}
}

// TestUserHandler_RequestAdminAuthorization verifies user handlers forward request grants without relying on Gin context fallback.
func TestUserHandler_RequestAdminAuthorization(t *testing.T) {
	for _, authorized := range []bool{false, true} {
		for _, operation := range []string{"get", "internal get", "index", "update"} {
			t.Run(fmt.Sprintf("%s/authorized=%t", operation, authorized), func(t *testing.T) {
				requestContext := context.Background()
				if authorized {
					requestContext = types.WithAdminAuthorization(requestContext)
				}
				ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
				ctx.Request = httptest.NewRequest(http.MethodPut, "/user/target?page=2&per=20", strings.NewReader(`{"name":"Updated"}`)).WithContext(requestContext)
				ctx.Request.Header.Set("Content-Type", "application/json")
				ctx.Params = gin.Params{{Key: "username", Value: "target"}, {Key: "id", Value: "target-uuid"}}
				httpbase.SetCurrentUser(ctx, "operator")
				if operation == "internal get" {
					httpbase.SetAuthType(ctx, httpbase.AuthTypeSystemApiKey)
				}
				requestContext = ctx.Request.Context()
				users := component.NewMockUserComponent(t)
				h := &UserHandler{c: users}
				switch operation {
				case "get":
					users.EXPECT().Get(requestContext, "target", "operator", false).Return(&types.User{Username: "target"}, nil).Once()
					h.Get(ctx)
				case "internal get":
					users.EXPECT().GetInternal(requestContext, "target", false).Return(&types.User{Username: "target"}, nil).Once()
					h.Get(ctx)
				case "index":
					users.EXPECT().Index(requestContext, mock.MatchedBy(func(req types.UserListReq) bool {
						return req.VisitorName == "operator" && req.Page == 2 && req.Per == 20
					})).Return(nil, 0, nil).Once()
					h.Index(ctx)
				case "update":
					sensitive := mockapicomp.NewMockSensitiveComponent(t)
					sensitive.EXPECT().CheckRequestV2(ctx, mock.Anything).Return(true, nil).Once()
					h.sc = sensitive
					users.EXPECT().UpdateByUUID(requestContext, mock.MatchedBy(func(req *types.UpdateUserRequest) bool {
						return req.UUID != nil && *req.UUID == "target-uuid" && req.OpUser == "operator"
					})).Return(nil).Once()
					h.Update(ctx)
				}
				require.Equal(t, http.StatusOK, ctx.Writer.Status())
			})
		}
	}
}

// userVerificationContextMock embeds the component's private method and mocks only the tested HTTP operations.
type userVerificationContextMock struct {
	usercomponent.UserVerifyComponent
	mock.Mock
}

// Get records the request context and target UUID supplied by the verification handler.
func (m *userVerificationContextMock) Get(ctx context.Context, uuid string) (*database.UserVerify, error) {
	args := m.Called(ctx, uuid)
	return args.Get(0).(*database.UserVerify), args.Error(1)
}

// Update records the request context and unchanged verification update arguments.
func (m *userVerificationContextMock) Update(ctx context.Context, id int64, status types.VerifyStatus, reason string) (*database.UserVerify, error) {
	args := m.Called(ctx, id, status, reason)
	return args.Get(0).(*database.UserVerify), args.Error(1)
}

// TestUserHandler_UpdateVerifyValidation stops invalid requests before the component can update state or send notifications.
func TestUserHandler_UpdateVerifyValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name, body string
		status     types.VerifyStatus
		reason     string
		valid      bool
	}{
		{name: "pending is not a review result", body: `{"status":"pending"}`},
		{name: "unknown review status", body: `{"status":"unknown"}`},
		{name: "rejection without reason", body: `{"status":"rejected"}`},
		{name: "rejection with empty reason", body: `{"status":"rejected","reason":""}`},
		{name: "missing status", body: `{}`},
		{name: "malformed JSON", body: `{`},
		{name: "approval remains valid", body: `{"status":"approved"}`, status: types.VerifyStatusApproved, valid: true},
		{name: "rejection with reason remains valid", body: `{"status":"rejected","reason":"Material is unreadable"}`, status: types.VerifyStatusRejected, reason: "Material is unreadable", valid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := &userVerificationContextMock{}
			service.Test(t)
			t.Cleanup(func() { service.AssertExpectations(t) })
			if tc.valid {
				service.On("Update", mock.Anything, int64(42), tc.status, tc.reason).
					Return(&database.UserVerify{ID: 42, Status: tc.status, Reason: tc.reason}, nil).Once()
			}
			h := &UserHandler{uv: service}
			r := gin.New()
			r.PUT("/user/verify/:id", h.UpdateVerify)
			request := httptest.NewRequest(http.MethodPut, "/user/verify/42", strings.NewReader(tc.body))
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			r.ServeHTTP(response, request)
			var body httpbase.R
			// A single response also detects accidental writes after the 400 body.
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
			if tc.valid {
				require.Equal(t, http.StatusOK, response.Code)
			} else {
				require.Equal(t, http.StatusBadRequest, response.Code)
				// All verification writes and notification scheduling live behind Update.
				service.AssertNotCalled(t, "Update", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
			}
		})
	}
}

// assertVerificationRequestContext checks authorization and cancellation without enabling Gin context fallback.
func assertVerificationRequestContext(t *testing.T, actual, expected context.Context, authorized bool) {
	t.Helper()
	require.Same(t, expected, actual)
	require.Equal(t, authorized, types.IsAdminAuthorized(actual))
	expectedDeadline, expectedHasDeadline := expected.Deadline()
	deadline, hasDeadline := actual.Deadline()
	require.True(t, expectedHasDeadline)
	require.Equal(t, expectedHasDeadline, hasDeadline)
	require.Equal(t, expectedDeadline, deadline)
	require.Equal(t, expected.Done(), actual.Done())
	require.Equal(t, expected.Err(), actual.Err())
}

// TestUserHandler_VerificationRequestContext covers admin and ordinary verification reads and updates.
func TestUserHandler_VerificationRequestContext(t *testing.T) {
	for _, authorized := range []bool{false, true} {
		for _, canceled := range []bool{false, true} {
			for _, operation := range []string{"get", "update"} {
				t.Run(fmt.Sprintf("%s/admin=%t/canceled=%t", operation, authorized, canceled), func(t *testing.T) {
					requestContext, cancel := context.WithDeadline(context.Background(), time.Now().Add(time.Minute))
					t.Cleanup(cancel)
					if authorized {
						requestContext = types.WithAdminAuthorization(requestContext)
					}
					if canceled {
						cancel()
					}
					ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
					ctx.Request = httptest.NewRequest(http.MethodPut, "/user/verify/42", strings.NewReader(`{"status":"approved"}`)).WithContext(requestContext)
					ctx.Request.Header.Set("Content-Type", "application/json")
					verification := &database.UserVerify{ID: 42, UUID: "target-user", Status: types.VerifyStatusApproved}
					component := &userVerificationContextMock{}
					component.Test(t)
					t.Cleanup(func() { component.AssertExpectations(t) })
					checkContext := func(args mock.Arguments) {
						assertVerificationRequestContext(t, args.Get(0).(context.Context), requestContext, authorized)
					}
					h := &UserHandler{uv: component}
					if operation == "get" {
						ctx.Params = gin.Params{{Key: "id", Value: "target-user"}}
						component.On("Get", requestContext, "target-user").Run(checkContext).Return(verification, nil).Once()
						h.GetVerify(ctx)
					} else {
						ctx.Params = gin.Params{{Key: "id", Value: "42"}}
						component.On("Update", requestContext, int64(42), types.VerifyStatusApproved, "").Run(checkContext).Return(verification, nil).Once()
						h.UpdateVerify(ctx)
					}
					require.Equal(t, http.StatusOK, ctx.Writer.Status())
				})
			}
		}
	}
}

// TestJWTHandlerRefreshAdmin binds refresh to the authenticated JWT and preserves the component's expiry.
func TestJWTHandlerRefreshAdmin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	expiry := time.Now().UTC().Add(15 * time.Minute).Truncate(time.Second)
	for _, tc := range []struct {
		name, uuid, authorization, body string
		authType                        httpbase.AuthType
		componentErr                    error
		want                            int
		call                            bool
	}{
		{name: "current administrator", uuid: "self", authorization: "Bearer old-jwt", body: `{"uuid":"self","old_token":"old-jwt"}`, authType: httpbase.AuthTypeJwt, want: http.StatusOK, call: true},
		{name: "missing identity", authorization: "Bearer old-jwt", body: `{"uuid":"self","old_token":"old-jwt"}`, authType: httpbase.AuthTypeJwt, want: http.StatusUnauthorized},
		{name: "API key cannot refresh", uuid: "self", authorization: "Bearer old-jwt", body: `{"uuid":"self","old_token":"old-jwt"}`, authType: httpbase.AuthTypeSystemApiKey, want: http.StatusUnauthorized},
		{name: "PAT cannot refresh", uuid: "self", authorization: "Bearer old-jwt", body: `{"uuid":"self","old_token":"old-jwt"}`, authType: httpbase.AuthTypeAccessToken, want: http.StatusUnauthorized},
		{name: "missing bearer", uuid: "self", body: `{"uuid":"self","old_token":"old-jwt"}`, authType: httpbase.AuthTypeJwt, want: http.StatusUnauthorized},
		{name: "other user", uuid: "self", authorization: "Bearer old-jwt", body: `{"uuid":"other","old_token":"old-jwt"}`, authType: httpbase.AuthTypeJwt, want: http.StatusForbidden},
		{name: "other token", uuid: "self", authorization: "Bearer old-jwt", body: `{"uuid":"self","old_token":"other-jwt"}`, authType: httpbase.AuthTypeJwt, want: http.StatusForbidden},
		{name: "missing old token", uuid: "self", authorization: "Bearer old-jwt", body: `{"uuid":"self"}`, authType: httpbase.AuthTypeJwt, want: http.StatusBadRequest},
		{name: "invalid body", uuid: "self", authorization: "Bearer old-jwt", body: `{`, authType: httpbase.AuthTypeJwt, want: http.StatusBadRequest},
		{name: "expired token", uuid: "self", authorization: "Bearer old-jwt", body: `{"uuid":"self","old_token":"old-jwt"}`, authType: httpbase.AuthTypeJwt, componentErr: errorx.ErrInvalidJWT, want: http.StatusUnauthorized, call: true},
		{name: "component unavailable", uuid: "self", authorization: "Bearer old-jwt", body: `{"uuid":"self","old_token":"old-jwt"}`, authType: httpbase.AuthTypeJwt, componentErr: errors.New("unavailable"), want: http.StatusInternalServerError, call: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := component.NewMockJwtComponent(t)
			if tc.call {
				c.EXPECT().RefreshToken(mock.Anything, types.RefreshJWTReq{UUID: "self", OldToken: "old-jwt"}).Run(func(ctx context.Context, _ types.RefreshJWTReq) {
					require.False(t, types.IsAdminAuthorized(ctx))
					require.Equal(t, "self", ctx.Value(httpbase.CurrentUserUUIDCtxVar))
				}).Return(&types.JWTClaims{RegisteredClaims: jwtlib.RegisteredClaims{ExpiresAt: jwtlib.NewNumericDate(expiry)}}, "new-jwt", tc.componentErr)
			}
			engine := gin.New()
			engine.Use(func(ctx *gin.Context) {
				httpbase.SetCurrentUserUUID(ctx, tc.uuid)
				httpbase.SetAuthType(ctx, tc.authType)
			})
			engine.POST("/api/v1/admin/common/jwt/token", (&JWTHandler{c: c}).RefreshAdmin)
			request := httptest.NewRequest(http.MethodPost, "/api/v1/admin/common/jwt/token", strings.NewReader(tc.body))
			request.Header.Set("Authorization", tc.authorization)
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, request)
			require.Equal(t, tc.want, response.Code, response.Body.String())
			if tc.want == http.StatusOK {
				var result struct {
					Data types.CreateJWTResp `json:"data"`
				}
				require.NoError(t, json.Unmarshal(response.Body.Bytes(), &result))
				require.Equal(t, "new-jwt", result.Data.Token)
				require.Equal(t, expiry, result.Data.ExpireAt)
			}
		})
	}
}

// TestUserHandler_UserChoicesResponse restricts a single-submodule administrator to selector fields.
// The permission gate is simulated here; downstream route tests independently cover module isolation.
func TestUserHandler_UserChoicesResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, permission := range []types.AdminPermission{
		types.AdminAssetModel, types.AdminAssetDataset, types.AdminComputeNode,
		types.AdminAcademyUserPermission, types.AdminAccountOrganization, types.AdminAccountingComputeVoucher,
	} {
		t.Run(string(permission), func(t *testing.T) {
			userComponent := component.NewMockUserComponent(t)
			h := &UserHandler{c: userComponent}
			userComponent.EXPECT().UserChoices(mock.MatchedBy(func(ctx context.Context) bool {
				return types.IsAdminAuthorized(ctx)
			}), types.UserListReq{VisitorName: "module-admin", Search: "alice", Page: 2, Per: 10, ExactMatch: true, SortBy: "id", SortOrder: "asc"}).
				Return([]types.UserChoice{{ID: 42, UUID: "alice-uuid", Username: "alice", Nickname: "Alice", Avatar: "avatar.png"}}, 11, nil).Once()
			engine := gin.New()
			engine.GET("/users", func(ctx *gin.Context) {
				httpbase.SetCurrentUser(ctx, "module-admin")
				if ctx.GetHeader("X-Test-Permission") != string(permission) {
					ctx.AbortWithStatus(http.StatusForbidden)
					return
				}
				ctx.Request = ctx.Request.WithContext(types.WithAdminAuthorization(ctx.Request.Context()))
				ctx.Next()
			}, h.UserChoices)
			request := httptest.NewRequest(http.MethodGet, "/users?page=2&per=10&search=alice&exact_match=true", nil)
			request.Header.Set("X-Test-Permission", string(permission))
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, request)
			require.Equal(t, http.StatusOK, response.Code)
			require.JSONEq(t, `{"msg":"OK","data":{"data":[{"id":42,"uuid":"alice-uuid","username":"alice","nickname":"Alice","avatar":"avatar.png"}],"total":11}}`, response.Body.String())
		})
	}
}

// TestAdminCandidateUsers verifies that extra account filters cannot influence selector results.
func TestAdminCandidateUsers(t *testing.T) {
	for _, suffix := range []string{"", "&labels=staff&verify_status=verified&sort_by=last_login_at&sort_order=desc&exact_match=true"} {
		c := component.NewMockUserComponent(t)
		req := types.AdminCandidateSearch{Search: "alice", Per: 10, Page: 2}
		c.EXPECT().SearchAdminCandidates(mock.Anything, req).
			Return([]types.UserChoice{{ID: 42, UUID: "alice-uuid", Username: "alice", Nickname: "Alice", Avatar: "avatar.png"}}, 11, nil).Once()
		engine := gin.New()
		engine.GET("/candidates", (&UserHandler{c: c}).AdminCandidateUsers)
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/candidates?page=2&per=10&search=alice"+suffix, nil))
		require.Equal(t, http.StatusOK, response.Code)
		require.JSONEq(t, `{"msg":"OK","data":{"data":[{"id":42,"uuid":"alice-uuid","username":"alice","nickname":"Alice","avatar":"avatar.png"}],"total":11}}`, response.Body.String())
	}
	for _, key := range []string{"page", "per"} {
		c := component.NewMockUserComponent(t)
		tester := testutil.NewGinTester()
		tester.Handler((&UserHandler{c: c}).AdminCandidateUsers)
		tester.WithQuery(key, "invalid").Execute()
		tester.ResponseEqCode(t, http.StatusBadRequest)
	}
}

// TestUserHandler_UserListValidation keeps ordinary and selector validation consistent before component calls.
func TestUserHandler_UserListValidation(t *testing.T) {
	for _, query := range []struct{ key, value string }{
		{"exact_match", "invalid"}, {"page", "invalid"}, {"per", "invalid"},
		{"verify_status", "unknown"}, {"verify_status", "APPROVED"}, {"verify_status", "none; DELETE"},
		{"sort_by", "created_at"}, {"sort_by", "username"}, {"sort_by", "ID"},
		{"sort_by", "id; SELECT 1"}, {"sort_by", "(SELECT 1)"},
		{"sort_order", "invalid"}, {"sort_order", "asc nulls first"},
		{"sort_order", "desc nulls last"}, {"sort_order", "asc; SELECT 1"},
		{"sort_order", "desc--"}, {"sort_order", " asc"},
	} {
		for _, projection := range []string{"Index", "UserChoices", "IndexAll"} {
			t.Run(fmt.Sprintf("%s/%s", query.key, projection), func(t *testing.T) {
				userComponent := component.NewMockUserComponent(t)
				h := &UserHandler{c: userComponent}
				tester := testutil.NewGinTester()
				switch projection {
				case "UserChoices":
					tester.Handler(h.UserChoices)
				case "IndexAll":
					tester.Handler(h.IndexAll)
				default:
					tester.Handler(h.Index)
				}
				tester.WithQuery(query.key, query.value).Execute()
				tester.ResponseEqCode(t, http.StatusBadRequest)
				userComponent.AssertNotCalled(t, "Index", mock.Anything, mock.Anything)
				userComponent.AssertNotCalled(t, "UserChoices", mock.Anything, mock.Anything)
				userComponent.AssertNotCalled(t, "IndexAll", mock.Anything, mock.Anything)
			})
		}
	}
}

// TestUserHandler_AccountUserListResponse preserves full profile fields at the authorized account list entry.
func TestUserHandler_AccountUserListResponse(t *testing.T) {
	tester := testutil.NewGinTester()
	userComponent := component.NewMockUserComponent(t)
	ctx := types.WithAdminAuthorization(tester.Ctx())
	tester.Gctx().Request = tester.Gctx().Request.WithContext(ctx)
	users := []*types.User{{ID: 42, Username: "alice", Email: "private@example.com", Phone: "123456", Roles: []string{"personal_user"}}}
	userComponent.EXPECT().Index(ctx, types.UserListReq{VisitorName: "u", Per: 10, Page: 1, SortBy: "id", SortOrder: "asc"}).Return(users, 1, nil).Once()
	tester.Handler((&UserHandler{c: userComponent}).Index)
	tester.WithUser().AddPagination(1, 10).Execute()
	tester.ResponseEq(t, http.StatusOK, "OK", gin.H{"data": users, "total": 1})
}

// TestUserHandler_UserChoiceResponse proves a voucher administrator receives no account details for another user.
func TestUserHandler_UserChoiceResponse(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status int
	}{
		{name: "another user", status: http.StatusOK}, {name: "missing user", err: errorx.ErrDatabaseNoRows, status: http.StatusNotFound},
		{name: "store failure", err: errors.New("store unavailable"), status: http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			userComponent := component.NewMockUserComponent(t)
			userComponent.EXPECT().UserChoice(mock.MatchedBy(func(ctx context.Context) bool { return types.IsAdminAuthorized(ctx) }), "alice").
				Return(&types.UserChoiceDetail{UserChoice: types.UserChoice{ID: 42, UUID: "user-uuid", Username: "alice", Nickname: "Alice", Avatar: "avatar.png"},
					Namespaces: []types.NamespaceChoice{{Path: "alice", Type: "user", UUID: "personal-ns"}}}, tc.err).Once()
			engine := gin.New()
			engine.GET("/admin/accounting/compute_voucher/user/:username", func(ctx *gin.Context) {
				httpbase.SetCurrentUser(ctx, "voucher-only-admin")
				httpbase.SetAuthType(ctx, httpbase.AuthTypeSystemApiKey)
				ctx.Request = ctx.Request.WithContext(types.WithAdminAuthorization(ctx.Request.Context()))
				ctx.Next()
			}, (&UserHandler{c: userComponent}).UserChoice)
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/admin/accounting/compute_voucher/user/alice?type=uuid&full=true", nil))
			require.Equal(t, tc.status, response.Code)
			if tc.status == http.StatusOK {
				require.JSONEq(t, `{"msg":"OK","data":{"id":42,"uuid":"user-uuid","username":"alice","nickname":"Alice","avatar":"avatar.png","namespaces":[{"Path":"alice","Type":"user","UUID":"personal-ns"}]}}`, response.Body.String())
			}
		})
	}
}

// TestAccountStatusSignin redirects denied browser callbacks without exposing OAuth credentials or issuing a JWT.
func TestAccountStatusSignin(t *testing.T) {
	for _, accountErr := range []errorx.CustomError{errorx.ErrAccountBanned, errorx.ErrAccountClosed} {
		for _, failureURL := range []string{
			"https://portal.example/errors/server-error",
			"https://portal.example/custom/failure?locale=zh&tag=a&tag=b&empty=&error_code=500&error_code=409&error_message=old#fragment",
			"https://portal.example/errors/login-failed?source=login",
		} {
			for _, routingState := range []string{CASDOOR, VSCODE, "https://untrusted.example/callback"} {
				t.Run(accountErr.Code()+"/"+failureURL+"/"+routingState, func(t *testing.T) {
					comp := component.NewMockUserComponent(t)
					comp.EXPECT().Signin(mock.Anything, "secret-code", "secret-state").Return(nil, "", fmt.Errorf("signin: %w", accountErr)).Once()
					handler := &UserHandler{c: comp, signinFailureRedirectURL: failureURL}
					res := httptest.NewRecorder()
					ctx, _ := gin.CreateTestContext(res)
					ctx.Request = httptest.NewRequest(http.MethodGet, "/api/v1/callback/casdoor", nil)
					handler.handleSigninCallback(ctx, "secret-code", "secret-state", routingState)
					require.Equal(t, http.StatusFound, res.Code)
					configured, err := url.Parse(failureURL)
					require.NoError(t, err)
					actual, err := url.Parse(res.Header().Get("Location"))
					require.NoError(t, err)
					require.Equal(t, configured.Scheme, actual.Scheme)
					require.Equal(t, configured.Host, actual.Host)
					require.Equal(t, configured.Path, actual.Path)
					require.Equal(t, configured.Fragment, actual.Fragment)
					query := actual.Query()
					require.Equal(t, []string{accountErr.Code()}, query["error_code"])
					query.Del("error_code")
					originalQuery := configured.Query()
					originalQuery.Del("error_code")
					require.Equal(t, originalQuery, query)
					require.NotContains(t, actual.String(), "secret-code")
					require.NotContains(t, actual.String(), "secret-state")
					require.Empty(t, res.Body.String())
					require.Empty(t, res.Header().Values("Set-Cookie"))
				})
			}
		}
	}
}

// TestUserHandler_UserListSorting verifies both projections forward only normalized sorting options.
func TestUserHandler_UserListSorting(t *testing.T) {
	for _, tc := range []struct {
		name, by, order, wantBy, wantOrder string
	}{
		{"defaults", "", "", "id", "asc"},
		{"id descending", "id", "DESC", "id", "desc"},
		{"login ascending", "last_login_at", "ASC", "last_login_at", "asc"},
		{"login descending", "last_login_at", "dEsC", "last_login_at", "desc"},
		{"default column", "", "desc", "id", "desc"},
		{"default direction", "last_login_at", "", "last_login_at", "asc"},
	} {
		for _, projection := range []string{"Index", "UserChoices"} {
			t.Run(tc.name+"/"+projection, func(t *testing.T) {
				tester := testutil.NewGinTester()
				component := component.NewMockUserComponent(t)
				h := &UserHandler{c: component}
				req := types.UserListReq{
					VisitorName: "u", Per: 10, Page: 2,
					SortBy: tc.wantBy, SortOrder: tc.wantOrder,
				}
				if projection == "Index" {
					component.EXPECT().Index(tester.Ctx(), req).Return(nil, 0, nil).Once()
					tester.Handler(h.Index)
				} else {
					component.EXPECT().UserChoices(tester.Ctx(), req).Return(nil, 0, nil).Once()
					tester.Handler(h.UserChoices)
				}
				tester.WithUser().AddPagination(2, 10).
					WithQuery("sort_by", tc.by).WithQuery("sort_order", tc.order).Execute()
				tester.ResponseEqCode(t, http.StatusOK)
			})
		}
	}
}

// TestUserHandlerAccountStatus verifies trusted actor attribution, optional reasons, and error contracts.
func TestUserHandlerAccountStatus(t *testing.T) {
	for _, action := range []string{"ban", "unban"} {
		for _, tc := range []struct {
			name, body, actor string
			err               error
			code              int
		}{
			{"empty reason", `{}`, "trusted-admin", nil, 200},
			{"forged actor ignored", `{"reason":"abuse","revoke_reason":"appeal","operator_uuid":"forged"}`, "trusted-admin", nil, 200},
			{"missing identity", `{}`, "", nil, 401},
			{"invalid body", `{"reason":`, "trusted-admin", nil, 400},
			{"missing user", `{}`, "trusted-admin", errorx.ErrDatabaseNoRows, 404},
			{"unauthorized", `{}`, "trusted-admin", errorx.ErrForbidden, 403},
			{"last manager", `{}`, "trusted-admin", errorx.ErrLastAccountAdmin, 409},
			{"transaction failure", `{}`, "trusted-admin", errors.New("private database error"), 500},
		} {
			t.Run(action+"/"+tc.name, func(t *testing.T) {
				comp := component.NewMockUserComponent(t)
				state, reason := types.AccountStatusBanned, ""
				if action == "unban" {
					state = types.AccountStatusActive
				}
				if tc.name == "forged actor ignored" {
					reason = "abuse"
					if action == "unban" {
						reason = "appeal"
					}
				}
				if tc.code != 401 && tc.code != 400 {
					comp.EXPECT().ChangeAccountStatus(mock.Anything, types.ChangeUserAccountStatusReq{UserUUID: "target", OperatorUUID: tc.actor, AccountStatus: state, Reason: reason}).Return(&types.UserAccountStatusResult{UUID: "target", AccountStatus: state}, tc.err).Once()
				}
				handler := &UserHandler{c: comp}
				engine := gin.New()
				engine.Use(func(c *gin.Context) { httpbase.SetCurrentUserUUID(c, tc.actor) })
				engine.POST("/:uuid/ban", handler.BanAccount)
				engine.POST("/:uuid/unban", handler.UnbanAccount)
				res := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPost, "/target/"+action, strings.NewReader(tc.body))
				req.Header.Set("Content-Type", "application/json")
				engine.ServeHTTP(res, req)
				require.Equal(t, tc.code, res.Code, res.Body.String())
				if errors.Is(tc.err, errorx.ErrLastAccountAdmin) {
					require.Contains(t, res.Body.String(), errorx.ErrLastAccountAdmin.Code())
				}
				require.NotContains(t, res.Body.String(), "private database error")
			})
		}
	}
}

// TestUserListReqNormalizeSort covers defaults, case normalization, and the complete sorting allowlist.
func TestUserListReqNormalizeSort(t *testing.T) {
	for _, tc := range []struct {
		name, by, order, wantBy, wantOrder string
	}{
		{"defaults", "", "", "id", "asc"},
		{"id ascending", "id", "asc", "id", "asc"},
		{"id descending", "id", "desc", "id", "desc"},
		{"login ascending", "last_login_at", "ASC", "last_login_at", "asc"},
		{"login descending", "last_login_at", "DeSc", "last_login_at", "desc"},
		{"default field", "", "DESC", "id", "desc"},
		{"default direction", "last_login_at", "", "last_login_at", "asc"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := types.UserListReq{SortBy: tc.by, SortOrder: tc.order, Search: "alice", Page: 2, Per: 10}
			want := req
			want.SortBy, want.SortOrder = tc.wantBy, tc.wantOrder
			require.NoError(t, req.NormalizeSort())
			require.Equal(t, want, req)
			require.NoError(t, req.NormalizeSort())
			require.Equal(t, want, req)
		})
	}
	for _, tc := range []struct{ by, order string }{
		{"created_at", "asc"}, {"username", "asc"}, {"ID", "asc"},
		{" id", "asc"}, {"user.id", "asc"}, {"id,last_login_at", "asc"},
		{"id; SELECT 1", "asc"}, {"(SELECT 1)", "asc"},
		{"id", "invalid"}, {"id", " asc"}, {"id", "desc "},
		{"id", "asc nulls first"}, {"id", "desc nulls last"},
		{"id", "asc; SELECT 1"}, {"id", "desc--"},
	} {
		t.Run(tc.by+"/"+tc.order, func(t *testing.T) {
			req := types.UserListReq{SortBy: tc.by, SortOrder: tc.order}
			original := req
			require.Error(t, req.NormalizeSort())
			require.Equal(t, original, req)
		})
	}
}

// TestUserListReqValidateVerifyStatus covers the empty filter and the persisted
// verification-state allowlist; unknown or non-lowercase values are rejected.
func TestUserListReqValidateVerifyStatus(t *testing.T) {
	for _, tc := range []struct {
		status  string
		wantErr bool
	}{
		{status: ""},
		{status: string(types.VerifyStatusNone)},
		{status: string(types.VerifyStatusPending)},
		{status: string(types.VerifyStatusApproved)},
		{status: string(types.VerifyStatusRejected)},
		{status: "unknown", wantErr: true},
		{status: "APPROVED", wantErr: true},
		{status: " approved", wantErr: true},
		{status: "approved; DELETE", wantErr: true},
	} {
		t.Run(tc.status, func(t *testing.T) {
			req := types.UserListReq{VerifyStatus: tc.status}
			if tc.wantErr {
				require.Error(t, req.ValidateVerifyStatus())
				return
			}
			require.NoError(t, req.ValidateVerifyStatus())
		})
	}
}
