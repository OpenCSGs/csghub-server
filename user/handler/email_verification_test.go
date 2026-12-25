package handler

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockapi "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
	mockuser "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/user/component"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/types"
)

func TestEmailVerificationHandler(t *testing.T) {
	const email = "private@example.com"
	const body = `{"email":"private@example.com","email_verification_code":"007654"}`
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	for _, tc := range []struct {
		method string
		err    error
		status int
	}{
		{http.MethodPost, nil, http.StatusOK},
		{http.MethodPut, nil, http.StatusOK},
		{http.MethodPut, errors.New("private service failure"), http.StatusInternalServerError},
	} {
		w := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(w)
		ctx.Request = httptest.NewRequest(tc.method, "/user/user-id", strings.NewReader(body))
		ctx.Request.RemoteAddr = "10.0.0.7:4192"
		ctx.Request.Header.Set("X-Forwarded-For", "192.0.2.4")
		httpbase.SetCurrentUser(ctx, "owner")
		httpbase.SetCurrentUserUUID(ctx, "user-id")
		want := ctx.Request.Context()
		users := mockuser.NewMockUserComponent(t)
		sensitive := mockapi.NewMockSensitiveComponent(t)
		h := &UserHandler{c: users, sc: sensitive}
		if tc.method == http.MethodPost {
			ctx.Params = gin.Params{{Key: "email", Value: email}}
			users.EXPECT().GenerateVerificationCodeAndSendEmail(want, "user-id", email).Return(tc.err).Once()
			h.GenerateVerificationCodeAndSendEmail(ctx)
		} else {
			ctx.Params = gin.Params{{Key: "id", Value: "user-id"}}
			sensitive.EXPECT().CheckRequestV2(ctx, mock.Anything).Return(true, nil).Once()
			users.EXPECT().UpdateByUUID(want, mock.MatchedBy(func(req *types.UpdateUserRequest) bool {
				return req.OpUser == "owner" && *req.UUID == "user-id" && *req.Email == email && *req.EmailVerificationCode == "007654"
			})).Return(tc.err).Once()
			h.Update(ctx)
		}
		require.Equal(t, tc.status, w.Code)
	}
	require.NotContains(t, output.String(), email)
	require.NotContains(t, output.String(), "007654")
	require.NotContains(t, output.String(), "private service failure")
}
