package component

import (
	"context"
	"errors"
	"net/url"
	"sync"
	"testing"

	"github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockrpc "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/common/config"
)

func TestUserComponent_BuildSigninRedirect(t *testing.T) {
	t.Run("delegates to sso client", func(t *testing.T) {
		ssomock := mockrpc.NewMockSSOInterface(t)
		uc := &userComponentImpl{
			sso:    ssomock,
			once:   &sync.Once{},
			config: &config.Config{},
		}
		ssomock.EXPECT().BuildAuthorizationURL(mock.Anything, "casdoor").Return("http://portico.example.com/authorize?state=ab", "ab", nil)

		redirectURL, oauthState, err := uc.BuildSigninRedirect(context.Background(), "casdoor")

		require.NoError(t, err)
		assert.Equal(t, "http://portico.example.com/authorize?state=ab", redirectURL)
		assert.Equal(t, "ab", oauthState)
	})

	t.Run("delegates to casdoor sso client", func(t *testing.T) {
		casdoorSSO := rpc.NewCasdoorClientWithRedirectURI(&casdoorsdk.AuthConfig{
			Endpoint: "https://casdoor.example.com",
			ClientId: "casdoor-client-id",
		}, 0, "https://hub.example.com/api/v1/callback/casdoor")
		uc := &userComponentImpl{
			sso:    casdoorSSO,
			once:   &sync.Once{},
			config: &config.Config{SSOType: rpc.SSOTypeCasdoor},
		}

		redirectURL, oauthState, err := uc.BuildSigninRedirect(context.Background(), "vscode")

		require.NoError(t, err)
		parsed, err := url.Parse(redirectURL)
		require.NoError(t, err)
		assert.Equal(t, "https://casdoor.example.com/login/oauth/authorize", parsed.Scheme+"://"+parsed.Host+parsed.Path)
		assert.Equal(t, oauthState, parsed.Query().Get("state"))
		_, route, ok := rpc.SplitCasdoorSigninState(oauthState)
		require.True(t, ok)
		assert.Equal(t, "vscode", route)
	})

	t.Run("fails closed when active sso client does not support backend authorize", func(t *testing.T) {
		paraviewCfg := &config.Config{SSOType: rpc.SSOTypeParaview}
		uc := &userComponentImpl{
			sso:    rpc.NewParaviewClient(paraviewCfg),
			once:   &sync.Once{},
			config: paraviewCfg,
		}

		_, _, err := uc.BuildSigninRedirect(context.Background(), "casdoor")

		require.Error(t, err)
		assert.Contains(t, err.Error(), "paraview")
	})

	t.Run("wraps sso client error", func(t *testing.T) {
		ssomock := mockrpc.NewMockSSOInterface(t)
		uc := &userComponentImpl{
			sso:    ssomock,
			once:   &sync.Once{},
			config: &config.Config{},
		}
		ssomock.EXPECT().BuildAuthorizationURL(mock.Anything, "casdoor").Return("", "", errors.New("cache unavailable"))

		_, _, err := uc.BuildSigninRedirect(context.Background(), "casdoor")

		require.Error(t, err)
		assert.Contains(t, err.Error(), "cache unavailable")
	})
}
