package rpc

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"golang.org/x/oauth2"
	"opencsg.com/csghub-server/common/config"
)

const (
	SSOTypeCasdoor  = "casdoor"
	SSOTypeParaview = "paraview"
	SSOTypePortico  = "portico"
)

type SSOInterface interface {
	UpdateUserInfo(ctx context.Context, userInfo *SSOUpdateUserInfo) error
	GetUserInfo(ctx context.Context, accessToken string) (*SSOUserInfo, error)
	GetOAuthToken(ctx context.Context, code, state string) (*oauth2.Token, error)
	// BuildAuthorizationURL starts a backend-initiated OAuth sign-in flow and
	// returns the URL of the SSO authorization endpoint together with the OAuth
	// state token. The returned state token must be bound to the initiating
	// browser (e.g. via an http-only session cookie) so the callback can reject
	// a code redeemed from a different browser. Supported by backend-initiated
	// SSO providers such as Casdoor and Portico.
	BuildAuthorizationURL(ctx context.Context, state string) (redirectURL, oauthState string, err error)
	DeleteUser(ctx context.Context, uuid string) error
	IsExistByName(ctx context.Context, name string) (bool, error)
	IsExistByEmail(ctx context.Context, email string) (bool, error)
	IsExistByPhone(ctx context.Context, phone string) (bool, error)
	CreateInvitation(ctx context.Context, code string) error
	GetInvitationCode(ctx context.Context, userUUID string) (string, error)
	CreateUser(ctx context.Context, userInfo *SSOCreateUserInfo) error
}

func NewSSOClient(config *config.Config) (SSOInterface, error) {
	switch config.SSOType {
	case SSOTypeCasdoor:
		certData, err := os.ReadFile(config.Casdoor.Certificate)
		if err != nil {
			return nil, fmt.Errorf("failed to read casdoor certificate file,error:%w", err)
		}
		redirectURI := ""
		if publicDomain := strings.TrimRight(strings.TrimSpace(config.APIServer.PublicDomain), "/"); publicDomain != "" {
			redirectURI = publicDomain + "/api/v1/callback/casdoor"
		}
		return NewCasdoorClientWithRedirectURI(&casdoorsdk.AuthConfig{
			Endpoint:         config.Casdoor.Endpoint,
			ClientId:         config.Casdoor.ClientID,
			ClientSecret:     config.Casdoor.ClientSecret,
			Certificate:      string(certData),
			OrganizationName: config.Casdoor.OrganizationName,
			ApplicationName:  config.Casdoor.ApplicationName,
		}, config.Casdoor.InvitationQuota, redirectURI), nil
	case SSOTypeParaview:
		return NewParaviewClient(config), nil
	case SSOTypePortico:
		return NewPorticoClient(config)
	default:
		return nil, fmt.Errorf("invalid sso type: %s", config.SSOType)
	}
}

type SSOUserInfo struct {
	WeChat         string
	Name           string
	Email          string
	UUID           string
	RegProvider    string
	Gender         string
	Phone          string
	PhoneArea      string
	LastSigninTime string
	Avatar         string
	Homepage       string
	Bio            string
}

type SSOUpdateUserInfo struct {
	UUID      string
	Name      string
	Email     string
	Gender    string
	Phone     string
	PhoneArea string
}

type SSOCreateUserInfo struct {
	Name     string
	Nickname string
	UUID     string
	Password string
}
