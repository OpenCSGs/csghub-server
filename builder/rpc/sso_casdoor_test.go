package rpc

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/casdoor/casdoor-go-sdk/casdoorsdk"
	"github.com/golang-jwt/jwt/v5"
	"github.com/jarcoal/httpmock"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
)

func TestCasdoorTokenFailureDoesNotExposeCredentials(t *testing.T) {
	for _, response := range []struct {
		name   string
		status int
		body   string
	}{
		{"error response", http.StatusBadRequest, `{"error":"invalid_grant","error_description":"upstream-secret"}`},
		{"JSON body", http.StatusBadRequest, `{"access_token":"upstream-secret"}`},
		{"SDK error token", http.StatusOK, `{"access_token":"error: upstream-secret","token_type":"Bearer"}`},
	} {
		t.Run(response.name, func(t *testing.T) {
			var logs bytes.Buffer
			original := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(original) })
			httpmock.RegisterResponder(http.MethodPost, "https://casdoor.test/api/login/oauth/access_token", httpmock.NewStringResponder(response.status, response.body))
			client := NewCasdoorClient(&casdoorsdk.AuthConfig{Endpoint: "https://casdoor.test", ClientId: "client", ClientSecret: "client-secret"}, 50)
			_, err := client.GetOAuthToken(context.Background(), "code-secret", "state-secret")
			require.ErrorIs(t, err, errorx.ErrRemoteServiceFail)
			for _, secret := range []string{"code-secret", "state-secret", "upstream-secret", "client-secret"} {
				require.NotContains(t, logs.String()+err.Error(), secret)
			}
			require.Contains(t, logs.String(), "code_fingerprint")
			if response.status == http.StatusBadRequest {
				var retrieveErr *oauth2.RetrieveError
				require.ErrorAs(t, err, &retrieveErr)
			}
		})
	}
}

func TestCasdoorOAuthErrorPreservesCause(t *testing.T) {
	err := &casdoorOAuthError{cause: context.DeadlineExceeded}
	require.True(t, errors.Is(err, context.DeadlineExceeded))
}

func TestCasdoorCreateInvitation(t *testing.T) {
	for _, tc := range []struct {
		name        string
		quota       int
		remoteError bool
	}{
		{name: "default quota", quota: 50},
		{name: "custom quota", quota: 100},
		{name: "remote failure", quota: 100, remoteError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			httpmock.RegisterResponder(http.MethodPost, "https://casdoor.test/api/add-invitation", func(r *http.Request) (*http.Response, error) {
				called = true
				var invitation casdoorsdk.Invitation
				require.NoError(t, json.NewDecoder(r.Body).Decode(&invitation))
				require.Equal(t, tc.quota, invitation.Quota)
				require.Equal(t, "TESTCODE", invitation.Code)
				require.Equal(t, "invitation-TESTCODE", invitation.Name)
				require.Equal(t, "test-app", invitation.Application)
				if tc.remoteError {
					return nil, errors.New("casdoor unavailable")
				}
				return httpmock.NewStringResponse(http.StatusOK, `{"status":"ok","data":"Affected"}`), nil
			})
			client := NewCasdoorClient(&casdoorsdk.AuthConfig{Endpoint: "https://casdoor.test", ApplicationName: "test-app"}, tc.quota)
			err := client.CreateInvitation(context.Background(), "TESTCODE")
			if tc.remoteError {
				require.ErrorIs(t, err, errorx.ErrRemoteServiceFail)
			} else {
				require.NoError(t, err)
			}
			require.True(t, called)
		})
	}
}

func TestCasdoorTokenSuccessPreservesToken(t *testing.T) {
	httpmock.RegisterResponder(http.MethodPost, "https://casdoor.test/api/login/oauth/access_token", httpmock.NewStringResponder(http.StatusOK, `{"access_token":"success-secret","token_type":"Bearer"}`))
	client := NewCasdoorClient(&casdoorsdk.AuthConfig{Endpoint: "https://casdoor.test", ClientId: "client", ClientSecret: "client-secret"}, 50)
	token, err := client.GetOAuthToken(context.Background(), "code-secret", "state-secret")
	require.NoError(t, err)
	require.Equal(t, "success-secret", token.AccessToken)
}

// TestCasdoorGetUserInfoRequiresAccessToken uses real signed claims rather than an SSO mock.
func TestCasdoorGetUserInfoRequiresAccessToken(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	publicKey, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	certificate := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: publicKey}))
	sdk := casdoorsdk.NewClientWithConf(&casdoorsdk.AuthConfig{Certificate: certificate})
	client := NewCasdoorClient(&casdoorsdk.AuthConfig{
		Certificate:      certificate,
		OrganizationName: "opencsg",
		ClientId:         "client-id",
		Endpoint:         "https://casdoor.example.com",
	}, 0)
	now := time.Now()
	for _, tc := range []struct {
		name    string
		refresh bool
		expiry  time.Time
	}{
		{name: "access token", expiry: now.Add(time.Hour)},
		{name: "refresh token", refresh: true, expiry: now.Add(24 * time.Hour)},
		{name: "expired access token", expiry: now.Add(-time.Hour)},
		{name: "missing expiration"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims := jwt.MapClaims{
				"id":    "casdoor-uuid",
				"name":  "alice",
				"email": "alice@example.com",
				"owner": "opencsg",
				"aud":   []string{"client-id"},
				"iss":   "https://casdoor.example.com",
			}
			if !tc.expiry.IsZero() {
				claims["exp"] = tc.expiry.Unix()
			}
			if tc.refresh {
				claims["TokenType"] = "refresh-token"
			}
			token, err := jwt.NewWithClaims(jwt.SigningMethodES256, claims).SignedString(key)
			require.NoError(t, err)
			if tc.refresh {
				parsed, err := sdk.ParseJwtToken(token)
				require.NoError(t, err, "the SDK accepts a correctly signed refresh token")
				require.True(t, parsed.IsRefreshToken())
			}
			info, err := client.GetUserInfo(context.Background(), token)
			if tc.name == "access token" {
				require.NoError(t, err)
				require.Equal(t, "casdoor-uuid", info.UUID)
				require.Equal(t, "alice", info.Name)
				require.Equal(t, "alice@example.com", info.Email)
				require.Equal(t, SSOTypeCasdoor, info.RegProvider)
			} else {
				require.Error(t, err)
				require.Nil(t, info)
				require.NotContains(t, err.Error(), token)
			}
		})
	}
}

func TestCasdoorGetUserInfoValidatesTenantAudienceAndIssuer(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	publicKey, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	certificate := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: publicKey}))

	sign := func(claims jwt.MapClaims) string {
		t.Helper()
		token, err := jwt.NewWithClaims(jwt.SigningMethodES256, claims).SignedString(key)
		require.NoError(t, err)
		return token
	}

	baseClaims := func() jwt.MapClaims {
		return jwt.MapClaims{
			"id":    "casdoor-uuid",
			"name":  "alice",
			"email": "alice@example.com",
			"owner": "opencsg",
			"aud":   []string{"csghub-client"},
			"iss":   "https://casdoor.example.com",
			"exp":   time.Now().Add(time.Hour).Unix(),
		}
	}

	client := NewCasdoorClient(&casdoorsdk.AuthConfig{
		Certificate:      certificate,
		OrganizationName: "opencsg",
		ClientId:         "csghub-client",
		Endpoint:         "https://casdoor.example.com",
	}, 0)

	t.Run("accepts matching owner, multi-audience, and trailing slash issuer", func(t *testing.T) {
		claims := baseClaims()
		claims["aud"] = []string{"other-app", "csghub-client"}
		claims["iss"] = "https://casdoor.example.com/"
		info, err := client.GetUserInfo(context.Background(), sign(claims))
		require.NoError(t, err)
		require.Equal(t, "casdoor-uuid", info.UUID)
	})

	t.Run("rejects wrong owner", func(t *testing.T) {
		claims := baseClaims()
		claims["owner"] = "admin-org"
		_, err := client.GetUserInfo(context.Background(), sign(claims))
		require.ErrorIs(t, err, errorx.ErrInvalidJWT)
	})

	t.Run("rejects missing owner", func(t *testing.T) {
		claims := baseClaims()
		delete(claims, "owner")
		_, err := client.GetUserInfo(context.Background(), sign(claims))
		require.ErrorIs(t, err, errorx.ErrInvalidJWT)
	})

	t.Run("rejects wrong audience", func(t *testing.T) {
		for _, aud := range []any{[]string{"Admin"}, []string{"CSGShip"}, nil} {
			claims := baseClaims()
			if aud == nil {
				delete(claims, "aud")
			} else {
				claims["aud"] = aud
			}
			_, err := client.GetUserInfo(context.Background(), sign(claims))
			require.ErrorIs(t, err, errorx.ErrInvalidJWT)
		}
	})

	t.Run("rejects wrong or missing issuer when endpoint configured", func(t *testing.T) {
		for _, iss := range []string{
			"",
			"https://casdoor.example.com.evil.com",
			"http://casdoor.example.com",
			"https://other.example.com",
		} {
			claims := baseClaims()
			if iss == "" {
				delete(claims, "iss")
			} else {
				claims["iss"] = iss
			}
			_, err := client.GetUserInfo(context.Background(), sign(claims))
			require.ErrorIs(t, err, errorx.ErrInvalidJWT)
		}
	})

	t.Run("enforces endpoint path prefix when endpoint includes subpath", func(t *testing.T) {
		subClient := NewCasdoorClient(&casdoorsdk.AuthConfig{
			Certificate:      certificate,
			OrganizationName: "opencsg",
			ClientId:         "csghub-client",
			Endpoint:         "https://example.com/casdoor",
		}, 0)

		okClaims := baseClaims()
		okClaims["iss"] = "https://example.com/casdoor/"
		_, err := subClient.GetUserInfo(context.Background(), sign(okClaims))
		require.NoError(t, err)

		badClaims := baseClaims()
		badClaims["iss"] = "https://example.com/casdoor-evil"
		_, err = subClient.GetUserInfo(context.Background(), sign(badClaims))
		require.ErrorIs(t, err, errorx.ErrInvalidJWT)
	})

	t.Run("normalizes default HTTP and HTTPS ports for issuer matching", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			endpoint string
			issuer   string
			wantOK   bool
		}{
			{name: "https omitted endpoint matches explicit 443 issuer", endpoint: "https://casdoor.example.com", issuer: "https://casdoor.example.com:443", wantOK: true},
			{name: "https explicit 443 endpoint matches omitted issuer", endpoint: "https://casdoor.example.com:443", issuer: "https://casdoor.example.com", wantOK: true},
			{name: "https uppercase host and explicit 443 issuer", endpoint: "https://casdoor.example.com", issuer: "HTTPS://CASDOOR.EXAMPLE.COM:443/", wantOK: true},
			{name: "https subpath explicit 443 endpoint matches omitted issuer", endpoint: "https://casdoor.example.com:443/sub", issuer: "https://casdoor.example.com/sub/", wantOK: true},
			{name: "http omitted endpoint matches explicit 80 issuer", endpoint: "http://casdoor.example.com", issuer: "http://casdoor.example.com:80", wantOK: true},
			{name: "http explicit 80 endpoint matches omitted issuer", endpoint: "http://casdoor.example.com:80", issuer: "http://casdoor.example.com", wantOK: true},
			{name: "ipv6 https omitted matches explicit 443", endpoint: "https://[::1]", issuer: "https://[::1]:443", wantOK: true},
			{name: "ipv6 compressed endpoint matches expanded issuer", endpoint: "https://[::1]", issuer: "https://[0:0:0:0:0:0:0:1]", wantOK: true},
			{name: "ipv6 expanded endpoint matches compressed issuer", endpoint: "https://[0:0:0:0:0:0:0:1]", issuer: "https://[::1]", wantOK: true},
			{name: "ipv6 expanded explicit 443 endpoint matches compressed omitted issuer", endpoint: "https://[2001:0db8:0000:0000::1]:443", issuer: "https://[2001:db8::1]", wantOK: true},
			{name: "ipv6 compressed endpoint matches uppercase expanded explicit 443 issuer", endpoint: "https://[2001:db8::1]", issuer: "https://[2001:0DB8:0000:0000::1]:443/", wantOK: true},
			{name: "ipv6 subpath compressed endpoint matches expanded explicit 443 issuer", endpoint: "https://[::1]/casdoor", issuer: "https://[0:0:0:0:0:0:0:1]:443/casdoor/", wantOK: true},
			{name: "ipv4-mapped ipv6 hex matches dotted quad", endpoint: "https://[::ffff:7f00:1]", issuer: "https://[::ffff:127.0.0.1]", wantOK: true},
			{name: "ipv4 endpoint rejects ipv4-mapped ipv6 issuer", endpoint: "https://127.0.0.1", issuer: "https://[::ffff:127.0.0.1]:443", wantOK: false},
			{name: "ipv4-mapped ipv6 endpoint rejects ipv4 issuer", endpoint: "https://[::ffff:127.0.0.1]", issuer: "https://127.0.0.1:443", wantOK: false},
			{name: "https matching non-default port", endpoint: "https://casdoor.example.com:8443", issuer: "https://casdoor.example.com:8443", wantOK: true},
			{name: "https rejects non-default 8443 against default", endpoint: "https://casdoor.example.com", issuer: "https://casdoor.example.com:8443", wantOK: false},
			{name: "https rejects default against non-default 8443", endpoint: "https://casdoor.example.com:8443", issuer: "https://casdoor.example.com", wantOK: false},
			{name: "https rejects port 80 against default 443", endpoint: "https://casdoor.example.com", issuer: "https://casdoor.example.com:80", wantOK: false},
			{name: "http rejects non-default 8080 against default", endpoint: "http://casdoor.example.com", issuer: "http://casdoor.example.com:8080", wantOK: false},
			{name: "http rejects port 443 against default 80", endpoint: "http://casdoor.example.com", issuer: "http://casdoor.example.com:443", wantOK: false},
			{name: "ipv6 https rejects non-default 8443", endpoint: "https://[::1]", issuer: "https://[::1]:8443", wantOK: false},
			{name: "ipv6 rejects distinct loopback vs ::2", endpoint: "https://[::1]", issuer: "https://[::2]", wantOK: false},
			{name: "ipv6 rejects distinct addresses", endpoint: "https://[2001:db8::1]", issuer: "https://[2001:db8::2]", wantOK: false},
			{name: "ipv6 rejects loopback vs ipv4 loopback", endpoint: "https://[::1]", issuer: "https://127.0.0.1", wantOK: false},
			{name: "rejects bracketed hostname", endpoint: "https://casdoor.example.com", issuer: "https://[casdoor.example.com]", wantOK: false},
			{name: "rejects bracketed ipv4 literal", endpoint: "https://127.0.0.1", issuer: "https://[127.0.0.1]", wantOK: false},
			{name: "rejects trailing empty colon port", endpoint: "https://casdoor.example.com", issuer: "https://casdoor.example.com:", wantOK: false},
			{name: "normalizes IDNA endpoint and punycode issuer", endpoint: "https://m\u00fcnchen.example.com", issuer: "https://xn--mnchen-3ya.example.com", wantOK: true},
			{name: "rejects invalid numeric ipv4 host", endpoint: "https://999.999.999.999", issuer: "https://999.999.999.999", wantOK: false},
			{name: "rejects abbreviated numeric ipv4 host", endpoint: "https://127.1", issuer: "https://127.1", wantOK: false},
			{name: "rejects unbracketed ipv6 issuer", endpoint: "https://[2001:db8::1]", issuer: "https://2001:db8::1:443", wantOK: false},
			{name: "rejects unbracketed ipv6 endpoint", endpoint: "https://2001:db8::1:443", issuer: "https://[2001:db8::1]", wantOK: false},
			{name: "rejects zoned ipv6 issuer and endpoint", endpoint: "https://[fe80::1%25eth0]", issuer: "https://[fe80::1%25eth0]", wantOK: false},
			{name: "rejects out-of-range port", endpoint: "https://casdoor.example.com", issuer: "https://casdoor.example.com:65536", wantOK: false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				portClient := NewCasdoorClient(&casdoorsdk.AuthConfig{
					Certificate:      certificate,
					OrganizationName: "opencsg",
					ClientId:         "csghub-client",
					Endpoint:         tc.endpoint,
				}, 0)
				claims := baseClaims()
				claims["iss"] = tc.issuer
				_, err := portClient.GetUserInfo(context.Background(), sign(claims))
				if tc.wantOK {
					require.NoError(t, err)
				} else {
					require.ErrorIs(t, err, errorx.ErrInvalidJWT)
				}
			})
		}
	})

	t.Run("fails closed when organization, client id, or endpoint is unconfigured or whitespace-only", func(t *testing.T) {
		for _, org := range []string{"", "   ", "\t\n "} {
			noOrg := NewCasdoorClient(&casdoorsdk.AuthConfig{
				Certificate:      certificate,
				OrganizationName: org,
				ClientId:         "csghub-client",
				Endpoint:         "https://casdoor.example.com",
			}, 0)
			for _, claimOwner := range []string{"", org, "opencsg"} {
				claims := baseClaims()
				claims["owner"] = claimOwner
				_, err := noOrg.GetUserInfo(context.Background(), sign(claims))
				require.ErrorIs(t, err, errorx.ErrInvalidJWT)
			}
		}

		for _, cid := range []string{"", "   ", "\t\n "} {
			noClient := NewCasdoorClient(&casdoorsdk.AuthConfig{
				Certificate:      certificate,
				OrganizationName: "opencsg",
				ClientId:         cid,
				Endpoint:         "https://casdoor.example.com",
			}, 0)
			for _, aud := range []any{nil, []string{""}, []string{cid}, []string{"csghub-client"}} {
				claims := baseClaims()
				if aud == nil {
					delete(claims, "aud")
				} else {
					claims["aud"] = aud
				}
				_, err := noClient.GetUserInfo(context.Background(), sign(claims))
				require.ErrorIs(t, err, errorx.ErrInvalidJWT)
			}
		}

		// Valid config must also reject whitespace-only owner and audience claims.
		wsOwnerClaims := baseClaims()
		wsOwnerClaims["owner"] = "   "
		_, err := client.GetUserInfo(context.Background(), sign(wsOwnerClaims))
		require.ErrorIs(t, err, errorx.ErrInvalidJWT)

		wsAudClaims := baseClaims()
		wsAudClaims["aud"] = []string{"   "}
		_, err = client.GetUserInfo(context.Background(), sign(wsAudClaims))
		require.ErrorIs(t, err, errorx.ErrInvalidJWT)

		for _, endpoint := range []string{"", "   ", "not-a-valid-endpoint"} {
			noEndpoint := NewCasdoorClient(&casdoorsdk.AuthConfig{
				Certificate:      certificate,
				OrganizationName: "opencsg",
				ClientId:         "csghub-client",
				Endpoint:         endpoint,
			}, 0)
			_, err = noEndpoint.GetUserInfo(context.Background(), sign(baseClaims()))
			require.ErrorIs(t, err, errorx.ErrInvalidJWT)

			missingIssClaims := baseClaims()
			delete(missingIssClaims, "iss")
			_, err = noEndpoint.GetUserInfo(context.Background(), sign(missingIssClaims))
			require.ErrorIs(t, err, errorx.ErrInvalidJWT)
		}
	})
}

func TestCasdoorBuildAuthorizationURLAndStateFormat(t *testing.T) {
	t.Run("builds authorize URL with versioned random state", func(t *testing.T) {
		client := NewCasdoorClientWithRedirectURI(&casdoorsdk.AuthConfig{
			Endpoint: "https://casdoor.example.com/subpath/",
			ClientId: "csghub-client",
		}, 0, "https://hub.example.com/api/v1/callback/casdoor")

		flowTarget := "https://langflow.example.com/api/v1/callback/casdoor?next=%2Fprojects%2F1"
		authURL1, state1, err := client.BuildAuthorizationURL(context.Background(), flowTarget)
		require.NoError(t, err)
		authURL2, state2, err := client.BuildAuthorizationURL(context.Background(), flowTarget)
		require.NoError(t, err)
		require.NotEqual(t, state1, state2)
		require.NotEqual(t, authURL1, authURL2)

		parsed, err := url.Parse(authURL1)
		require.NoError(t, err)
		require.Equal(t, "https", parsed.Scheme)
		require.Equal(t, "casdoor.example.com", parsed.Host)
		require.Equal(t, "/subpath/login/oauth/authorize", parsed.Path)
		q := parsed.Query()
		require.Equal(t, "csghub-client", q.Get("client_id"))
		require.Equal(t, "code", q.Get("response_type"))
		require.Equal(t, "https://hub.example.com/api/v1/callback/casdoor", q.Get("redirect_uri"))
		require.Equal(t, "read", q.Get("scope"))
		require.Equal(t, state1, q.Get("state"))
		require.True(t, strings.HasPrefix(state1, casdoorSigninStatePrefix))

		nonce, routingState, ok := SplitCasdoorSigninState(state1)
		require.True(t, ok)
		require.Len(t, nonce, casdoorSigninNonceLen)
		require.Equal(t, flowTarget, routingState)
	})

	t.Run("SplitCasdoorSigninState does not collide with raw 32-hex legacy flow names", func(t *testing.T) {
		for _, raw := range []string{
			"0123456789abcdef0123456789abcdef",
			"0123456789abcdef0123456789abcdefcasdoor",
			"csg_v1.0123456789abcdef0123456789abcdef:",
			"csg_v1.0123456789ABCDEF0123456789ABCDEF:casdoor",
			"csg_v1.short:casdoor",
			"csg_v1.0123456789abcdef0123456789abcdef-casdoor",
		} {
			_, _, ok := SplitCasdoorSigninState(raw)
			require.False(t, ok, "state %q should not parse as versioned bound state", raw)
		}
	})

	t.Run("fails closed on missing or invalid configuration", func(t *testing.T) {
		cases := []struct {
			name         string
			client       SSOInterface
			routingState string
		}{
			{
				name:         "empty routing state",
				client:       NewCasdoorClientWithRedirectURI(&casdoorsdk.AuthConfig{Endpoint: "https://casdoor.example.com", ClientId: "cid"}, 0, "https://hub.example.com/api/v1/callback/casdoor"),
				routingState: "",
			},
			{
				name:         "missing redirect uri",
				client:       NewCasdoorClient(&casdoorsdk.AuthConfig{Endpoint: "https://casdoor.example.com", ClientId: "cid"}, 0),
				routingState: "casdoor",
			},
			{
				name:         "invalid redirect uri",
				client:       NewCasdoorClientWithRedirectURI(&casdoorsdk.AuthConfig{Endpoint: "https://casdoor.example.com", ClientId: "cid"}, 0, "javascript:alert(1)"),
				routingState: "casdoor",
			},
			{
				name:         "blank endpoint",
				client:       NewCasdoorClientWithRedirectURI(&casdoorsdk.AuthConfig{Endpoint: "   ", ClientId: "cid"}, 0, "https://hub.example.com/api/v1/callback/casdoor"),
				routingState: "casdoor",
			},
			{
				name:         "blank client id",
				client:       NewCasdoorClientWithRedirectURI(&casdoorsdk.AuthConfig{Endpoint: "https://casdoor.example.com", ClientId: "   "}, 0, "https://hub.example.com/api/v1/callback/casdoor"),
				routingState: "casdoor",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, _, err := tc.client.BuildAuthorizationURL(context.Background(), tc.routingState)
				require.Error(t, err)
			})
		}
	})

	t.Run("NewSSOClient wires PublicDomain callback for Casdoor", func(t *testing.T) {
		certPath := filepath.Join(t.TempDir(), "cert.pem")
		require.NoError(t, os.WriteFile(certPath, []byte("dummy-cert"), 0o600))

		cfg := &config.Config{SSOType: SSOTypeCasdoor}
		cfg.APIServer.PublicDomain = "https://hub.example.com/"
		cfg.Casdoor.Endpoint = "https://casdoor.example.com"
		cfg.Casdoor.ClientID = "csghub-client"
		cfg.Casdoor.Certificate = certPath

		client, err := NewSSOClient(cfg)
		require.NoError(t, err)
		authURL, oauthState, err := client.BuildAuthorizationURL(context.Background(), "casdoor")
		require.NoError(t, err)
		parsed, err := url.Parse(authURL)
		require.NoError(t, err)
		require.Equal(t, "https://hub.example.com/api/v1/callback/casdoor", parsed.Query().Get("redirect_uri"))
		require.Equal(t, oauthState, parsed.Query().Get("state"))
	})
}

// TestCasdoorGetInvitationCode checks the invitation-code lookup uses the SDK's
// get-user request and authentication, and stops at the caller's deadline when
// Casdoor does not answer.
func TestCasdoorGetInvitationCode(t *testing.T) {
	// Other tests in this package route http.DefaultClient through httpmock,
	// so each case talks to its server through that server's own client.
	newClient := func(srv *httptest.Server) *casdoorClientImpl {
		c := NewCasdoorClient(&casdoorsdk.AuthConfig{
			Endpoint: srv.URL, ClientId: "client", ClientSecret: "secret", OrganizationName: "org",
		}, 0).(*casdoorClientImpl)
		c.httpClient = srv.Client()
		return c
	}

	t.Run("returns the user's invitation code", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, "/api/get-user", r.URL.Path)
			require.Equal(t, "org", r.URL.Query().Get("owner"))
			require.Equal(t, "user-1", r.URL.Query().Get("userId"))
			user, pass, ok := r.BasicAuth()
			require.True(t, ok)
			require.Equal(t, "client", user)
			require.Equal(t, "secret", pass)
			_, _ = w.Write([]byte(`{"status":"ok","data":{"owner":"org","name":"alice","invitationCode":"INVITE"}}`))
		}))
		defer srv.Close()

		code, err := newClient(srv).GetInvitationCode(context.Background(), "user-1")
		require.NoError(t, err)
		require.Equal(t, "INVITE", code)
	})

	t.Run("missing user is an error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"status":"ok","data":null}`))
		}))
		defer srv.Close()

		_, err := newClient(srv).GetInvitationCode(context.Background(), "user-1")
		require.ErrorContains(t, err, "user not found")
	})

	t.Run("casdoor error is reported", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"status":"error","msg":"permission denied"}`))
		}))
		defer srv.Close()

		_, err := newClient(srv).GetInvitationCode(context.Background(), "user-1")
		require.Error(t, err)
	})

	t.Run("stalled casdoor stops at the deadline", func(t *testing.T) {
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}))
		defer srv.Close()
		defer close(release)

		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, err := newClient(srv).GetInvitationCode(ctx, "user-1")
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Less(t, time.Since(start), 5*time.Second)
	})
}
