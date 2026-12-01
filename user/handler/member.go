package handler

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"opencsg.com/csghub-server/common/errorx"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
	"opencsg.com/csghub-server/user/component"
)

type MemberHandler struct {
	c component.MemberComponent
}

func NewMemberHandler(config *config.Config) (*MemberHandler, error) {
	mc, err := component.NewMemberComponent(config)
	if err != nil {
		return nil, err
	}
	return &MemberHandler{
		c: mc,
	}, nil
}

// GetOrganizationMembers godoc
// @Security     ApiKey
// @Summary      Get organization members. Org member can get more details.
// @Tags         Member
// @Accept       json
// @Produce      json
// @Param        current_user query string false "the op user"
// @param        namespace path string true "namespace"
// @Param        per query int false "per" default(50)
// @Param        page query int false "per page" default(1)
// @Success      200  {object}  types.ResponseWithTotal{data=types.Member, total=int} "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /organization/{namespace}/members [get]
func (h *MemberHandler) OrgMembers(ctx *gin.Context) {
	orgName := ctx.Param("namespace")
	if orgName == "" {
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(errors.New("org name is empty"), nil))
		return
	}
	pageSize, page, err := common.GetPerAndPageFromContext(ctx)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "Bad request format", "error", err)
		httpbase.BadRequestWithExt(ctx, err)
		return
	}
	currentUser := httpbase.GetCurrentUser(ctx)
	members, total, err := h.c.OrgMembers(ctx.Request.Context(), orgName, currentUser, pageSize, page)
	if err != nil {
		if errors.Is(err, errorx.ErrDatabaseNoRows) {
			httpbase.NotFoundError(ctx, err)
		} else {
			httpbase.ServerError(ctx, err)
		}
		return
	}

	respData := gin.H{
		"data":  members,
		"total": total,
	}
	httpbase.OK(ctx, respData)
}

// ListDirectMembers godoc
// @Security ApiKey
// @Summary Search direct organization members
// @Description Available in EE/SaaS only. Both modes search only the target organization's direct members and exclude deleted accounts and accounts frozen by closure. Email matching is supported.
// @Description Single-level mode requires the target organization's direct ReBAC admin relation; platform administrator status alone grants no access. Responses omit email.
// @Description Hierarchy mode permits members of the target's root organization hierarchy or platform administrators, and returns email, including empty values.
// @Tags Member
// @Produce json
// @Param organization_uuid path string true "Organization UUID"
// @Param search query string false "Case-insensitive username, display name, or email search"
// @Param role query string false "Direct member role filter: all, admin, write, or read" default(all)
// @Param page query int false "Page number" default(1)
// @Param per query int false "Page size" default(20)
// @Success 200 {object} types.Response{data=types.OrganizationMemberListResp}
// @Failure 400 {object} types.APIBadRequest
// @Failure 403 {object} types.APIForbidden
// @Failure 404 {object} types.APINotFound
// @Router /organizations/{organization_uuid}/members [get]
func (h *MemberHandler) ListDirectMembers(ctx *gin.Context) {
	req, err := directOrganizationMembersRequest(ctx)
	if err != nil {
		httpbase.BadRequestWithExt(ctx, err)
		return
	}
	result, err := h.c.ListDirectMembers(ctx.Request.Context(), req)
	switch {
	case err == nil:
		response := types.DirectOrganizationMemberListResp{Total: result.Total}
		if result.Data != nil {
			response.Data = make([]types.DirectOrganizationMember, len(result.Data))
		}
		for i, member := range result.Data {
			response.Data[i] = types.DirectOrganizationMember{
				UserUUID: member.UserUUID, Username: member.Username, Nickname: member.Nickname,
				Avatar: member.Avatar, UserRole: member.UserRole,
			}
		}
		httpbase.OK(ctx, response)
	case errors.Is(err, errorx.ErrReqParamInvalid):
		httpbase.BadRequestWithExt(ctx, err)
	case errors.Is(err, errorx.ErrOrganizationAccessForbidden):
		httpbase.ForbiddenError(ctx, err)
	case errors.Is(err, errorx.ErrDatabaseNoRows):
		httpbase.NotFoundError(ctx, err)
	default:
		httpbase.ServerError(ctx, err)
	}
}

// directOrganizationMembersRequest validates the organization UUID and keeps filters consistent across modes.
func directOrganizationMembersRequest(ctx *gin.Context) (types.ListOrganizationMembersReq, error) {
	organizationUUID, err := parseMemberOrganizationUUID(ctx.Param("organization_uuid"))
	if err != nil {
		return types.ListOrganizationMembersReq{}, err
	}
	per, page, err := common.GetPerAndPageFromContext(ctx)
	if err != nil {
		return types.ListOrganizationMembersReq{}, err
	}
	if ctx.Query("per") == "" {
		per = 20
	}
	return types.ListOrganizationMembersReq{
		OrganizationUUID: organizationUUID,
		CurrentUser:      httpbase.GetCurrentUser(ctx),
		Search:           ctx.Query("search"),
		Role:             ctx.Query("role"),
		Per:              per,
		Page:             page,
	}, nil
}

// parseMemberOrganizationUUID rejects malformed IDs before storage and normalizes accepted UUID forms.
func parseMemberOrganizationUUID(raw string) (string, error) {
	parsed, err := uuid.Parse(raw)
	if err != nil {
		return "", errorx.ReqParamInvalid(errors.New("invalid organization UUID"), nil)
	}
	return parsed.String(), nil
}

// UpdateMember   godoc
// @Security     ApiKey
// @Summary      update user membership
// @Tags         Member
// @Accept       json
// @Produce      json
// @Param        namespace path string true "org name"
// @Param        username path string true "user name"
// @Param        current_user query string false "the op user"
// @Param        body body handler.Update.updateMemberRequest true "body"
// @Success      200  {object}  types.Response{} "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /organization/{namespace}/members/{username} [put]
func (h *MemberHandler) Update(ctx *gin.Context) {
	type updateMemberRequest struct {
		OldRole string `json:"old_role" binding:"required"`
		NewRole string `json:"new_role" binding:"required"`
	}
	req := new(updateMemberRequest)
	if err := ctx.ShouldBindJSON(req); err != nil {
		httpbase.ServerError(ctx, fmt.Errorf("failed to unmarshal request body,caused by: %w", err))
		return
	}
	currentUser := httpbase.GetCurrentUser(ctx)
	org := ctx.Param("namespace")
	userName := ctx.Param("username")
	err := h.c.ChangeMemberRole(ctx, org, userName, currentUser, req.OldRole, req.NewRole)
	if err != nil {
		slog.ErrorContext(ctx, "change member role fail", slog.Any("error", err),
			slog.Group("request",
				slog.String("org", org), slog.String("username", userName),
				slog.String("old_role", req.OldRole), slog.String("new_role", req.NewRole),
				slog.String("op_user", currentUser),
			),
		)
		if errors.Is(err, errorx.ErrOrganizationModeIncompatible) {
			httpbase.BadRequestWithExt(ctx, err)
		} else {
			httpbase.ServerError(ctx, err)
		}
		return
	}

	httpbase.OK(ctx, nil)
}

// Create   godoc
// @Security     ApiKey
// @Summary      Create new membership between org and user
// @Description  user will be added to org with a role
// @Tags         Member
// @Accept       json
// @Produce      json
// @Param        namespace path string true "org name"
// @Param        current_user query string false "the op user"
// @Param        body body handler.Create.addMemberRequest true "body"
// @Success      200  {object}  types.Response{} "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /organization/{namespace}/members [post]
func (h *MemberHandler) Create(ctx *gin.Context) {
	type addMemberRequest struct {
		// name of user will be added to the org as a member
		Users string `json:"users" binding:"required" example:"user1,user2"`
		Role  string `json:"role" binding:"required"`
	}
	req := new(addMemberRequest)
	if err := ctx.ShouldBindJSON(req); err != nil {
		httpbase.ServerError(ctx, fmt.Errorf("failed to unmarshal request body,caused by: %w", err))
		return
	}
	users := strings.Split(req.Users, ",")
	if len(users) == 0 {
		httpbase.BadRequestWithExt(ctx, errorx.ReqParamInvalid(errors.New("user name is empty"), nil))
		return
	}
	currentUser := httpbase.GetCurrentUser(ctx)
	org := ctx.Param("namespace")
	err := h.c.AddMembers(ctx, org, users, currentUser, req.Role)
	if err != nil {
		slog.ErrorContext(ctx, "create member fail", slog.Any("error", err),
			slog.Group("request",
				slog.String("org", org), slog.String("user", req.Users), slog.String("role", req.Role), slog.String("op_user", currentUser),
			),
		)
		if errors.Is(err, errorx.ErrOrganizationModeIncompatible) {
			httpbase.BadRequestWithExt(ctx, err)
		} else {
			httpbase.ServerError(ctx, err)
		}
		return
	}

	httpbase.OK(ctx, nil)
}

// Delete   godoc
// @Security     ApiKey
// @Summary      Remove membership between org and user
// @Description  Remove a user's membership from an organization. The member role is resolved from the database.
// @Tags         Member
// @Produce      json
// @Param        namespace path string true "org name"
// @Param        username path string true "user name"
// @Param        current_user query string false "the op user"
// @Success      200  {object}  types.Response{} "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /organization/{namespace}/members/{username} [delete]
func (h *MemberHandler) Delete(ctx *gin.Context) {
	currentUser := httpbase.GetCurrentUser(ctx)
	org := ctx.Param("namespace")
	userName := ctx.Param("username")
	err := h.c.Delete(ctx, org, userName, currentUser)
	if err != nil {
		slog.ErrorContext(ctx, "delete member fail", slog.Any("error", err),
			slog.Group("request",
				slog.String("org", org), slog.String("username", userName),
				slog.String("op_user", currentUser),
			),
		)
		if errors.Is(err, errorx.ErrOrganizationModeIncompatible) || errors.Is(err, errorx.ErrReqParamInvalid) {
			httpbase.BadRequestWithExt(ctx, err)
		} else if errors.Is(err, errorx.ErrLastOrgAdmin) {
			httpbase.ConflictError(ctx, err)
		} else {
			httpbase.ServerError(ctx, err)
		}
		return
	}

	httpbase.OK(ctx, nil)
}

// GetMemberRole   godoc
// @Security     ApiKey
// @Summary      Get user's role in an org
// @Tags         Member
// @Accept       json
// @Produce      json
// @Param        namespace path string true "org name"
// @Param        username path string true "user name"
// @Param        current_user query string false "the op user"
// @Success      200  {object}  string "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Router       /organization/{namespace}/members/{username} [get]
func (h *MemberHandler) GetMemberRole(ctx *gin.Context) {
	org := ctx.Param("namespace")
	userName := ctx.Param("username")
	// Assuming GetMemberRole returns a role (or similar) and an error
	role, err := h.c.GetMemberRole(ctx.Request.Context(), org, userName)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "fail to get org member", slog.Any("org", org), slog.Any("member", userName), slog.Any("err", err))
		if errors.Is(err, errorx.ErrDatabaseNoRows) {
			httpbase.NotFoundError(ctx, err)
		} else {
			httpbase.ServerError(ctx, err)
		}
		return
	}

	httpbase.OK(ctx, role)
}

// GetMemberRole   godoc
// @Security     ApiKey
// @Summary      Get user's role in an org by uuid and username
// @Description Rejects malformed organization UUIDs with 400 and returns 404 for missing organizations.
// @Tags         Member
// @Accept       json
// @Produce      json
// @Param        uuid path string true "org uuid"
// @Param        username path string true "user name"
// @Param        current_user query string false "the op user"
// @Success      200  {object}  string "OK"
// @Failure      400  {object}  types.APIBadRequest "Bad request"
// @Failure      500  {object}  types.APIInternalServerError "Internal server error"
// @Failure      404  {object}  types.APINotFound "Organization not found"
// @Router       /organization/uuid/{uuid}/members/{username} [get]
func (h *MemberHandler) GetMemberRoleByUUID(ctx *gin.Context) {
	orgUUID, err := parseMemberOrganizationUUID(ctx.Param("uuid"))
	if err != nil {
		httpbase.BadRequestWithExt(ctx, err)
		return
	}
	userName := ctx.Param("username")
	role, err := h.c.GetMemberRoleByUUID(ctx.Request.Context(), orgUUID, userName)
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "fail to get org member by uuid", slog.Any("org_uuid", orgUUID), slog.Any("member", userName), slog.Any("err", err))
		if errors.Is(err, errorx.ErrDatabaseNoRows) {
			httpbase.NotFoundError(ctx, err)
		} else {
			httpbase.ServerError(ctx, err)
		}
		return
	}

	httpbase.OK(ctx, role)
}
