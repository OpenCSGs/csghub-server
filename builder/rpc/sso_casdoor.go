package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"golang.org/x/oauth2"
	"opencsg.com/csghub-server/common/errorx"
	commonlog "opencsg.com/csghub-server/common/log"
	"opencsg.com/csghub-server/common/utils/common"
)

type casdoorClientImpl struct {
	casClient       *casdoorsdk.Client
	invitationQuota int
	// httpClient sends the requests this client issues itself instead of
	// through the SDK, so they can carry the caller's context.
	httpClient *http.Client
}

// casdoorOAuthError hides arbitrary SDK response text while preserving its cause.
type casdoorOAuthError struct{ cause error }

func (e *casdoorOAuthError) Error() string { return "casdoor OAuth token exchange failed" }
func (e *casdoorOAuthError) Unwrap() error { return e.cause }

var (
	_ SSOInterface = (*casdoorClientImpl)(nil)
)

func NewCasdoorClient(c *casdoorsdk.AuthConfig, invitationQuota int) SSOInterface {
	client := casdoorsdk.NewClientWithConf(c)
	return &casdoorClientImpl{
		casClient:       client,
		invitationQuota: invitationQuota,
		httpClient:      http.DefaultClient,
	}
}

func (c *casdoorClientImpl) UpdateUserInfo(ctx context.Context, userInfo *SSOUpdateUserInfo) error {
	casu, err := c.casClient.GetUserByUserId(userInfo.UUID)
	if err != nil {
		slog.Error("GetUserByUserId failed from casdoor", "err", err, "uuid", userInfo.UUID)
		return errorx.RemoteSvcFail(err,
			errorx.Ctx().Set("service", "casdoor").
				Set("uuid", userInfo.UUID),
		)
	}

	if casu == nil {
		return fmt.Errorf("user not found in casdoor by uuid:%s", userInfo.UUID)
	}

	if userInfo.Email != "" {
		casu.Email = userInfo.Email
	}

	if userInfo.Phone != "" {
		casu.Phone = userInfo.Phone
	}

	if userInfo.PhoneArea != "" {
		if !strings.HasPrefix(userInfo.PhoneArea, "+") {
			userInfo.PhoneArea = "+" + userInfo.PhoneArea
		}
		countryCode, err := common.GetCountryCodeByPhoneArea(casu.Phone, userInfo.PhoneArea)
		if err != nil {
			slog.Error("failed to get country code by phone area", "phone area", userInfo.PhoneArea, "error", err)
			return fmt.Errorf("failed to get country code by phone area:%s", userInfo.PhoneArea)
		}
		casu.CountryCode = countryCode
	}

	// casdoor update user api don't allow empty display name, so we set it
	if casu.DisplayName == "" {
		casu.DisplayName = casu.Name
	}

	if userInfo.Name != "" {
		casu.Name = userInfo.Name
	}
	_, err = c.casClient.UpdateUserByUserId(casu.Owner, casu.Id, casu)
	if err != nil {
		slog.Error("UpdateUserById failed from casdoor", "err", err, "id", casu.Id, "userInfo", userInfo)
		return errorx.RemoteSvcFail(err,
			errorx.Ctx().Set("service", "casdoor").
				Set("uuid", userInfo.UUID).
				Set("id", casu.Id).
				Set("owner", casu.Owner),
		)
	}

	return nil
}

// GetUserInfo verifies a Casdoor access token before mapping its user identity.
// The SDK validates signatures and expiry but also accepts refresh tokens and omitted expiry.
func (c *casdoorClientImpl) GetUserInfo(ctx context.Context, accessToken string) (*SSOUserInfo, error) {
	claims, err := c.casClient.ParseJwtToken(accessToken)
	if err != nil {
		slog.Error("ParseJwtToken failed from casdoor", "err", err)
		return nil, errorx.RemoteSvcFail(err,
			errorx.Ctx().Set("service", "casdoor").
				Set("operation", "parse access token"),
		)
	}
	if claims == nil || claims.IsRefreshToken() || claims.ExpiresAt == nil {
		return nil, errorx.InvalidJWT(fmt.Errorf("Casdoor access token with an expiration is required"), nil)
	}

	var phoneArea string
	if claims.User.Phone != "" && claims.User.CountryCode != "" {
		phoneArea, err = common.GetPhoneAreaByCountryCode(claims.User.Phone, claims.User.CountryCode)
		if err != nil {
			// since phone area(stored in db) isn't invoked in csghub side currently, we just print the warning log
			slog.Warn("failed to get phone area by country code", "name", claims.User.Name, "error", err)
		}
	}

	return &SSOUserInfo{
		WeChat:         claims.WeChat,
		Name:           claims.User.Name,
		Email:          claims.User.Email,
		UUID:           claims.User.Id,
		RegProvider:    SSOTypeCasdoor,
		Gender:         claims.User.Gender,
		Phone:          claims.User.Phone,
		PhoneArea:      phoneArea,
		LastSigninTime: claims.User.LastSigninTime,
		Avatar:         claims.User.Avatar,
		Homepage:       claims.User.Homepage,
		Bio:            claims.User.Bio,
	}, nil
}

func (c *casdoorClientImpl) GetOAuthToken(ctx context.Context, code, state string) (*oauth2.Token, error) {
	token, err := c.casClient.GetOAuthToken(code, state)
	if err != nil {
		safeErr := &casdoorOAuthError{cause: err}
		codeFingerprint := commonlog.CredentialFingerprint("oauth_code", code)
		stateFingerprint := commonlog.CredentialFingerprint("oauth_state", state)
		slog.ErrorContext(ctx, "GetOAuthToken failed from casdoor", "error", safeErr, "provider", "casdoor", "code_fingerprint", codeFingerprint, "state_fingerprint", stateFingerprint)
		return nil, errorx.RemoteSvcFail(safeErr,
			errorx.Ctx().Set("service", "casdoor").
				Set("code_fingerprint", codeFingerprint).Set("state_fingerprint", stateFingerprint),
		)
	}
	return token, nil
}

// BuildAuthorizationURL is not supported for casdoor, whose sign-in flow is
// built by the frontend with the casdoor SDK and does not mandate PKCE.
func (c *casdoorClientImpl) BuildAuthorizationURL(ctx context.Context, state string) (string, string, error) {
	return "", "", fmt.Errorf("BuildAuthorizationURL is not supported by casdoor sso client")
}

func (c *casdoorClientImpl) DeleteUser(ctx context.Context, uuid string) error {
	id, err := c.casClient.GetUserByUserId(uuid)
	if err != nil {
		return err
	}
	// Casdoor may return nil for an already removed user. Treat that state as
	// success so organization deletion can be retried safely.
	if id == nil {
		return nil
	}
	deleted, err := c.casClient.DeleteUser(id)
	if err != nil {
		slog.Error("DeleteUser failed from casdoor", "err", err, "uuid", uuid)
		return errorx.ErrRemoteServiceFail
	}

	if !deleted {
		return fmt.Errorf("Casdoor did not confirm user deletion")
	}
	return nil
}

func (c *casdoorClientImpl) IsExistByName(ctx context.Context, name string) (bool, error) {
	user, err := c.casClient.GetUser(name)
	if err != nil {
		return false, errorx.RemoteSvcFail(err,
			errorx.Ctx().Set("service", "casdoor").
				Set("name", name),
		)
	}
	return user != nil, nil
}

func (c *casdoorClientImpl) IsExistByEmail(ctx context.Context, email string) (bool, error) {
	user, err := c.casClient.GetUserByEmail(email)
	if err != nil {
		return false, errorx.RemoteSvcFail(err,
			errorx.Ctx().Set("service", "casdoor").
				Set("email", email),
		)
	}
	return user != nil, nil
}

func (c *casdoorClientImpl) IsExistByPhone(ctx context.Context, phone string) (bool, error) {
	user, err := c.casClient.GetUserByPhone(phone)
	if err != nil {
		return false, errorx.RemoteSvcFail(err,
			errorx.Ctx().Set("service", "casdoor").
				Set("phone", phone),
		)
	}
	return user != nil, nil
}

func (c *casdoorClientImpl) CreateInvitation(ctx context.Context, code string) error {
	invitation := &casdoorsdk.Invitation{
		Name:        fmt.Sprintf("invitation-%s", code),
		Code:        code,
		Quota:       c.invitationQuota,
		UsedCount:   0,
		State:       "Active",
		Application: c.casClient.ApplicationName,
		Username:    "",
		Email:       "",
		Phone:       "",
		SignupGroup: "",
		DefaultCode: code,
	}
	_, err := c.casClient.AddInvitation(invitation)
	if err != nil {
		return errorx.RemoteSvcFail(err,
			errorx.Ctx().Set("service", "casdoor").
				Set("code", code),
		)
	}
	return nil
}

func (c *casdoorClientImpl) CreateUser(ctx context.Context, userInfo *SSOCreateUserInfo) error {
	user := &casdoorsdk.User{
		Owner:       c.casClient.OrganizationName,
		Name:        userInfo.Name,
		DisplayName: userInfo.Nickname,
		Password:    userInfo.Password,
		Id:          userInfo.UUID,
	}
	_, err := c.casClient.AddUser(user)
	if err != nil {
		slog.Error("AddUser failed from casdoor", "err", err, "name", userInfo.Name)
		return errorx.RemoteSvcFail(err,
			errorx.Ctx().Set("service", "casdoor").
				Set("name", userInfo.Name),
		)
	}
	return nil
}

func (c *casdoorClientImpl) GetInvitationCode(ctx context.Context, userUUID string) (string, error) {
	user, err := c.getUserByUserID(ctx, userUUID)
	if err != nil {
		return "", errorx.RemoteSvcFail(err,
			errorx.Ctx().Set("service", "casdoor").
				Set("name_uuid", userUUID),
		)
	}
	if user == nil {
		return "", fmt.Errorf("user not found in casdoor by name_uuid:%s", userUUID)
	}

	return user.InvitationCode, nil
}

// getUserByUserID is the SDK's GetUserByUserId bound to ctx. The pinned SDK
// sends its requests without a context through a shared client that has no
// timeout, so a Casdoor that stops answering would hold the caller forever.
// The request URL and authentication are the SDK's own.
func (c *casdoorClientImpl) getUserByUserID(ctx context.Context, userID string) (*casdoorsdk.User, error) {
	requestURL := c.casClient.GetUrl("get-user", map[string]string{
		"owner":  c.casClient.OrganizationName,
		"userId": userID,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(c.casClient.ClientId, c.casClient.ClientSecret)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusForbidden {
		return nil, fmt.Errorf("casdoor get-user returned status %d", resp.StatusCode)
	}

	var response casdoorsdk.Response
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("decode casdoor get-user response: %w", err)
	}
	if response.Status != "ok" {
		return nil, errors.New(response.Msg)
	}
	if response.Data == nil {
		return nil, nil
	}
	raw, err := json.Marshal(response.Data)
	if err != nil {
		return nil, fmt.Errorf("encode casdoor user: %w", err)
	}
	var user casdoorsdk.User
	if err := json.Unmarshal(raw, &user); err != nil {
		return nil, fmt.Errorf("decode casdoor user: %w", err)
	}
	return &user, nil
}
