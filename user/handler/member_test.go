package handler

import (
	"errors"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/mock"
	mockcomp "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/user/component"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/testutil"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type MemberTester struct {
	*testutil.GinTester
	handler *MemberHandler
	mocks   struct {
		member *mockcomp.MockMemberComponent
	}
}

func NewMemberTester(t *testing.T) *MemberTester {
	tester := &MemberTester{GinTester: testutil.NewGinTester()}
	tester.mocks.member = mockcomp.NewMockMemberComponent(t)
	tester.handler = &MemberHandler{
		c: tester.mocks.member,
	}
	return tester
}

func (t *MemberTester) WithHandleFunc(fn func(h *MemberHandler) gin.HandlerFunc) *MemberTester {
	t.Handler(fn(t.handler))
	return t
}

// TestMemberHandler_ListDirectMembers verifies the common HTTP search contract.
func TestMemberHandler_ListDirectMembers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tester := NewMemberTester(t).WithHandleFunc(func(h *MemberHandler) gin.HandlerFunc {
		return h.ListDirectMembers
	})
	tester.mocks.member.EXPECT().ListDirectMembers(mock.Anything, types.ListOrganizationMembersReq{
		OrganizationUUID: "123e4567-e89b-12d3-a456-426614174000", CurrentUser: "u", Search: "alice@example.com", Per: 20, Page: 1,
	}).Return(&types.OrganizationMemberListResp{Data: []types.OrganizationMember{
		{UserUUID: "alice-uuid", Username: "alice", Nickname: "Alice", Avatar: "avatar", UserRole: types.UserRead, Email: "alice@example.com"},
		{UserUUID: "bob-uuid", Username: "bob"},
	}, Total: 2}, nil).Once()
	tester.WithUser().WithParam("organization_uuid", "123e4567-e89b-12d3-a456-426614174000").WithQuery("search", "alice@example.com").Execute()
	// Both populated and empty email values are absent; all other fields remain unchanged.
	tester.ResponseEq(t, 200, "OK", map[string]any{
		"data": []map[string]any{
			{"user_uuid": "alice-uuid", "username": "alice", "nickname": "Alice", "avatar": "avatar", "user_role": "read"},
			{"user_uuid": "bob-uuid", "username": "bob", "nickname": "", "avatar": "", "user_role": ""},
		}, "total": 2,
	})

	t.Run("empty list preserves pagination", func(t *testing.T) {
		tester := NewMemberTester(t).WithHandleFunc(func(h *MemberHandler) gin.HandlerFunc {
			return h.ListDirectMembers
		})
		tester.mocks.member.EXPECT().ListDirectMembers(mock.Anything, mock.Anything).
			Return(&types.OrganizationMemberListResp{Data: []types.OrganizationMember{}, Total: 0}, nil).Once()
		tester.WithUser().WithParam("organization_uuid", "123e4567-e89b-12d3-a456-426614174000").Execute()
		tester.ResponseEq(t, 200, "OK", map[string]any{"data": []any{}, "total": 0})
	})

	t.Run("non administrator returns forbidden", func(t *testing.T) {
		tester := NewMemberTester(t).WithHandleFunc(func(h *MemberHandler) gin.HandlerFunc {
			return h.ListDirectMembers
		})
		tester.mocks.member.EXPECT().ListDirectMembers(mock.Anything, mock.Anything).
			Return(nil, errorx.ErrOrganizationAccessForbidden).Once()
		tester.WithUser().WithParam("organization_uuid", "123e4567-e89b-12d3-a456-426614174000").Execute()
		tester.ResponseEqCode(t, 403)
	})
}

// TestMemberHandler_OrganizationUUID validates both entrypoints before component calls.
func TestMemberHandler_OrganizationUUID(t *testing.T) {
	for _, endpoint := range []string{"list", "role"} {
		t.Run(endpoint, func(t *testing.T) {
			for _, raw := range []string{"", "abc", "123e4567-e89b-12d3-a456-42661417400z", "123e4567_e89b-12d3-a456-426614174000"} {
				t.Run("invalid="+raw, func(t *testing.T) {
					tester := NewMemberTester(t).WithHandleFunc(func(h *MemberHandler) gin.HandlerFunc {
						if endpoint == "list" {
							return h.ListDirectMembers
						}
						return h.GetMemberRoleByUUID
					})
					// No mock expectations: malformed paths must not reach the component.
					tester.WithParam("organization_uuid", raw).WithParam("uuid", raw).WithParam("username", "user1").Execute()
					tester.ResponseEqCode(t, 400)
				})
			}
			for _, raw := range []string{"123E4567-E89B-12D3-A456-426614174000", "urn:uuid:123e4567-e89b-12d3-a456-426614174000"} {
				t.Run("normalized="+raw, func(t *testing.T) {
					tester := NewMemberTester(t).WithHandleFunc(func(h *MemberHandler) gin.HandlerFunc {
						if endpoint == "list" {
							return h.ListDirectMembers
						}
						return h.GetMemberRoleByUUID
					})
					const canonical = "123e4567-e89b-12d3-a456-426614174000"
					if endpoint == "list" {
						tester.mocks.member.EXPECT().ListDirectMembers(mock.Anything, mock.MatchedBy(func(req types.ListOrganizationMembersReq) bool {
							return req.OrganizationUUID == canonical
						})).Return(nil, errorx.ErrDatabaseNoRows).Once()
					} else {
						tester.mocks.member.EXPECT().GetMemberRoleByUUID(mock.Anything, canonical, "user1").Return("", errorx.ErrDatabaseNoRows).Once()
					}
					tester.WithParam("organization_uuid", raw).WithParam("uuid", raw).WithParam("username", "user1").Execute()
					tester.ResponseEqCode(t, 404)
				})
			}
		})
	}
}

func Test_Membership_Delete(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Run("delete success", func(t *testing.T) {
		tester := NewMemberTester(t).WithHandleFunc(func(h *MemberHandler) gin.HandlerFunc {
			return h.Delete
		})

		tester.mocks.member.EXPECT().Delete(tester.Gctx(), "org2", "u", "u").Return(nil)

		tester.WithUser().
			WithParam("namespace", "org2").
			WithParam("username", "u").Execute()

		tester.ResponseEqSimple(t, 200, httpbase.R{
			Msg: "OK",
		})
	})
	t.Run("only 1 member", func(t *testing.T) {
		tester := NewMemberTester(t).WithHandleFunc(func(h *MemberHandler) gin.HandlerFunc {
			return h.Delete
		})

		err := errorx.ReqParamInvalid(
			errors.New("can't remove the last member of this organization"),
			errorx.Ctx().
				Set("namespace", "org1").
				Set("detail", "can't remove the last member of this organization"),
		)
		tester.mocks.member.EXPECT().
			Delete(tester.Gctx(), "org1", "u", "u").
			Return(err)
		tester.WithUser().
			WithParam("namespace", "org1").
			WithParam("username", "u").Execute()
		tester.ResponseEqSimple(t, 400, httpbase.R{
			Code:    err.(errorx.CustomError).Code(),
			Msg:     err.Error(),
			Context: err.(errorx.CustomError).Context(),
		})
	})
}

func TestMemberHandler_GetMemberRoleByUUID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Run("get member role by uuid successfully", func(t *testing.T) {
		tester := NewMemberTester(t).WithHandleFunc(func(h *MemberHandler) gin.HandlerFunc {
			return h.GetMemberRoleByUUID
		})

		tester.mocks.member.EXPECT().
			GetMemberRoleByUUID(mock.Anything, "123e4567-e89b-12d3-a456-426614174000", "user1").
			Return("admin", nil)

		tester.WithParam("uuid", "123e4567-e89b-12d3-a456-426614174000").
			WithParam("username", "user1").
			Execute()

		tester.ResponseEq(t, 200, "OK", "admin")
	})

	t.Run("get member role by uuid not found", func(t *testing.T) {
		tester := NewMemberTester(t).WithHandleFunc(func(h *MemberHandler) gin.HandlerFunc {
			return h.GetMemberRoleByUUID
		})

		tester.mocks.member.EXPECT().
			GetMemberRoleByUUID(mock.Anything, "123e4567-e89b-12d3-a456-426614174000", "user1").
			Return("", errorx.ErrDatabaseNoRows)

		tester.WithParam("uuid", "123e4567-e89b-12d3-a456-426614174000").
			WithParam("username", "user1").
			Execute()

		tester.ResponseEqCode(t, 404)
	})

	t.Run("get member role by uuid with server error", func(t *testing.T) {
		tester := NewMemberTester(t).WithHandleFunc(func(h *MemberHandler) gin.HandlerFunc {
			return h.GetMemberRoleByUUID
		})

		tester.mocks.member.EXPECT().
			GetMemberRoleByUUID(mock.Anything, "123e4567-e89b-12d3-a456-426614174000", "user1").
			Return("", errors.New("internal server error"))

		tester.WithParam("uuid", "123e4567-e89b-12d3-a456-426614174000").
			WithParam("username", "user1").
			Execute()

		tester.ResponseEqCode(t, 500)
	})
}
