package handler

import (
	"errors"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockcomponent "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
	"opencsg.com/csghub-server/builder/testutil"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type AccountingTester struct {
	*testutil.GinTester
	handler *AccountingHandler
	mocks   struct {
		accounting *mockcomponent.MockAccountingComponent
	}
}

func NewAccountingTester(t *testing.T) *AccountingTester {
	tester := &AccountingTester{GinTester: testutil.NewGinTester()}
	tester.mocks.accounting = mockcomponent.NewMockAccountingComponent(t)

	tester.handler = &AccountingHandler{
		accounting: tester.mocks.accounting,
		apiToken:   "testApiToken", // You can set this dynamically if needed
	}
	tester.WithParam("namespace", "u")
	tester.WithParam("name", "r")
	return tester
}

func (t *AccountingTester) WithHandleFunc(fn func(h *AccountingHandler) gin.HandlerFunc) *AccountingTester {
	t.Handler(fn(t.handler))
	return t
}

func TestAccountingHandler_QueryMeteringStatementByUserID(t *testing.T) {
	tester := NewAccountingTester(t).WithHandleFunc(func(h *AccountingHandler) gin.HandlerFunc {
		return h.QueryMeteringStatementByUserID
	})
	tester.WithUser()

	tester.mocks.accounting.EXPECT().ListMeteringsByUserIDAndTime(
		tester.Ctx(), types.ActStatementsReq{
			CurrentUser:  "u",
			UserUUID:     "1",
			Scene:        2,
			InstanceName: "in",
			StartTime:    "2020-10-20 12:34:05",
			EndTime:      "2020-11-21 12:34:05",
			Per:          10,
			Page:         1,
		},
	).Return("go", nil)
	tester.AddPagination(1, 10).WithParam("id", "1").WithQuery("instance_name", "in").WithQuery("scene", "2")
	tester.WithQuery("start_time", "2020-10-20 12:34:05").WithQuery("end_time", "2020-11-21 12:34:05")
	tester.Execute()

	tester.ResponseEq(t, 200, tester.OKText, "go")
}

// TestAccountingHandler_QueryMeteringStatementByUserIDErrorMapping keeps
// permission denials on the 403 contract with context while dependency
// failures stay 5xx (B2/B5).
func TestAccountingHandler_QueryMeteringStatementByUserIDErrorMapping(t *testing.T) {
	denyErr := errorx.Forbidden(nil, errorx.Ctx().Set("user_name", "u").Set("ns_uuid", "other-ns-uuid"))

	for _, tc := range []struct {
		name   string
		err    error
		status int
	}{
		{"forbidden returns 403 with context", denyErr, http.StatusForbidden},
		{"dependency failure returns 500", errors.New("target namespace not found"), http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tester := NewAccountingTester(t).WithHandleFunc(func(h *AccountingHandler) gin.HandlerFunc {
				return h.QueryMeteringStatementByUserID
			})
			tester.WithUser()
			tester.mocks.accounting.On("ListMeteringsByUserIDAndTime", tester.Ctx(), mock.Anything).Return(nil, tc.err).Once()
			tester.AddPagination(1, 10).WithParam("id", "1").WithQuery("scene", "2")
			tester.WithQuery("start_time", "2020-10-20 12:34:05").WithQuery("end_time", "2020-11-21 12:34:05")
			tester.Execute()

			tester.ResponseEqCode(t, tc.status)
			if tc.status == http.StatusForbidden {
				body := tester.Response().Body.String()
				require.Contains(t, body, `"code":"AUTH-ERR-2"`)
				require.Contains(t, body, `"user_name":"u"`)
				require.Contains(t, body, `"ns_uuid":"other-ns-uuid"`)
			}
		})
	}
}
