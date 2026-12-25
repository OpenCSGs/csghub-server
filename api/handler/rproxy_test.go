package handler

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockcomponent "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/api/middleware"
	deploycommon "opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type RProxyTester struct {
	ctx     *gin.Context
	handler *RProxyHandler
	mocks   struct {
		space *mockcomponent.MockSpaceComponent
		repo  *mockcomponent.MockRepoComponent
	}
}

func NewRProxyTester(t *testing.T) *RProxyTester {
	r := &RProxyTester{}
	r.ctx, _ = gin.CreateTestContext(nil)
	r.ctx.Request, _ = http.NewRequest("GET", "/test", nil)
	r.mocks.space = mockcomponent.NewMockSpaceComponent(t)
	r.mocks.repo = mockcomponent.NewMockRepoComponent(t)

	r.handler = &RProxyHandler{
		spaceComp: r.mocks.space,
		repoComp:  r.mocks.repo,
	}

	return r
}

type customUIProxyComponentStub struct {
	info    *types.AgentCustomUIProxyInfo
	matched bool
	err     error
}

type rproxyDeployComponentStub struct {
	deploy *database.Deploy
	err    error
}

func (s *rproxyDeployComponentStub) GetDeployBySvcName(context.Context, string) (*database.Deploy, error) {
	return s.deploy, s.err
}

func (s *customUIProxyComponentStub) Resolve(context.Context, string) (*types.AgentCustomUIProxyInfo, bool, error) {
	return s.info, s.matched, s.err
}

func (t *RProxyTester) WithAuthType(authType httpbase.AuthType) *RProxyTester {
	httpbase.SetAuthType(t.ctx, authType)
	return t
}

func (t *RProxyTester) WithUser(username string) *RProxyTester {
	httpbase.SetCurrentUser(t.ctx, username)
	return t
}

func TestRProxyHandler_CheckAccessPermission(t *testing.T) {
	tests := []struct {
		name           string
		hasSpace       bool
		spaceSDK       string
		authType       httpbase.AuthType
		expectedAllow  bool
		expectedError  bool
		expectSpaceGet bool
		expectRepoCall bool
		repoAllow      bool
		repoError      bool
	}{
		{
			name:           "Non-MCP space with JWT auth",
			hasSpace:       true,
			spaceSDK:       "gradio",
			authType:       httpbase.AuthTypeJwt,
			expectedAllow:  true,
			expectedError:  false,
			expectSpaceGet: true,
			expectRepoCall: true,
			repoAllow:      true,
			repoError:      false,
		},
		{
			name:           "Non-MCP space with AccessToken auth",
			hasSpace:       true,
			spaceSDK:       "gradio",
			authType:       httpbase.AuthTypeAccessToken,
			expectedAllow:  true,
			expectedError:  false,
			expectSpaceGet: true,
			expectRepoCall: true,
			repoAllow:      true,
			repoError:      false,
		},
		{
			name:           "Non-MCP space with ApiKey auth",
			hasSpace:       true,
			spaceSDK:       "gradio",
			authType:       httpbase.AuthTypeSystemApiKey,
			expectedAllow:  false,
			expectedError:  true,
			expectSpaceGet: true,
			expectRepoCall: false,
			repoAllow:      false,
			repoError:      false,
		},
		{
			// AuthTypeUserOrgApiKey and AuthTypeMultiSyncToken are rejected
			// before any component call, so no space lookup happens.
			name:           "Non-MCP space with MultiSyncToken auth",
			hasSpace:       true,
			spaceSDK:       "gradio",
			authType:       httpbase.AuthTypeMultiSyncToken,
			expectedAllow:  false,
			expectedError:  true,
			expectSpaceGet: false,
			expectRepoCall: false,
			repoAllow:      false,
			repoError:      false,
		},
		{
			name:           "MCP space with JWT auth",
			hasSpace:       true,
			spaceSDK:       types.MCPSERVER.Name,
			authType:       httpbase.AuthTypeJwt,
			expectedAllow:  true,
			expectedError:  false,
			expectSpaceGet: true,
			expectRepoCall: true,
			repoAllow:      true,
			repoError:      false,
		},
		{
			name:           "MCP space with AccessToken auth",
			hasSpace:       true,
			spaceSDK:       types.MCPSERVER.Name,
			authType:       httpbase.AuthTypeAccessToken,
			expectedAllow:  true,
			expectedError:  false,
			expectSpaceGet: true,
			expectRepoCall: true,
			repoAllow:      true,
			repoError:      false,
		},
		{
			name:           "MCP space with AgentAccessToken auth",
			hasSpace:       true,
			spaceSDK:       types.MCPSERVER.Name,
			authType:       httpbase.AuthTypeAgentAccessToken,
			expectedAllow:  true,
			expectedError:  false,
			expectSpaceGet: true,
			expectRepoCall: true,
			repoAllow:      true,
			repoError:      false,
		},
		{
			name:           "Non-MCP space with AgentAccessToken auth",
			hasSpace:       true,
			spaceSDK:       "gradio",
			authType:       httpbase.AuthTypeAgentAccessToken,
			expectedAllow:  false,
			expectedError:  true,
			expectSpaceGet: true,
			expectRepoCall: false,
			repoAllow:      false,
			repoError:      false,
		},
		{
			name:           "MCP space with ApiKey auth",
			hasSpace:       true,
			spaceSDK:       types.MCPSERVER.Name,
			authType:       httpbase.AuthTypeSystemApiKey,
			expectedAllow:  true,
			expectedError:  false,
			expectSpaceGet: true,
			expectRepoCall: true,
			repoAllow:      true,
			repoError:      false,
		},
		{
			name:           "Non-space case",
			hasSpace:       false,
			spaceSDK:       "",
			authType:       httpbase.AuthTypeJwt,
			expectedAllow:  true,
			expectedError:  false,
			expectSpaceGet: false,
			expectRepoCall: true,
			repoAllow:      true,
			repoError:      false,
		},
		{
			name:           "Space get error",
			hasSpace:       true,
			spaceSDK:       "gradio",
			authType:       httpbase.AuthTypeJwt,
			expectedAllow:  false,
			expectedError:  true,
			expectSpaceGet: false,
			expectRepoCall: false,
			repoAllow:      false,
			repoError:      false,
		},
		{
			name:           "Repo allow access error",
			hasSpace:       true,
			spaceSDK:       "gradio",
			authType:       httpbase.AuthTypeJwt,
			expectedAllow:  false,
			expectedError:  true,
			expectSpaceGet: true,
			expectRepoCall: true,
			repoAllow:      false,
			repoError:      true,
		},
		{
			name:           "Public MCP space",
			hasSpace:       true,
			spaceSDK:       types.MCPSERVER.Name,
			expectedAllow:  true,
			expectedError:  false,
			expectSpaceGet: true,
			expectRepoCall: true,
			repoAllow:      true,
			repoError:      false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tester := NewRProxyTester(t).WithAuthType(tt.authType).WithUser("testuser")

			deploy := &database.Deploy{}
			if tt.hasSpace {
				deploy.SpaceID = 1
				deploy.RepoID = 1
				if tt.expectSpaceGet {
					tester.mocks.space.EXPECT().GetByID(tester.ctx.Request.Context(), int64(1)).Return(&database.Space{Sdk: tt.spaceSDK}, nil)
					if tt.expectRepoCall {
						if tt.repoError {
							if tt.spaceSDK == types.MCPSERVER.Name {
								tester.mocks.repo.EXPECT().AllowAccessEndpoint(tester.ctx.Request.Context(), "testuser", deploy).Return(false, errors.New("repo access error"))
							} else {
								tester.mocks.repo.EXPECT().AllowAccessByRepoID(tester.ctx.Request.Context(), int64(1), "testuser").Return(false, errors.New("repo access error"))
							}
						} else {
							if tt.spaceSDK == types.MCPSERVER.Name {
								tester.mocks.repo.EXPECT().AllowAccessEndpoint(tester.ctx.Request.Context(), "testuser", deploy).Return(tt.repoAllow, nil)
							} else {
								tester.mocks.repo.EXPECT().AllowAccessByRepoID(tester.ctx.Request.Context(), int64(1), "testuser").Return(tt.repoAllow, nil)
							}
						}
					}
				} else if tt.expectedError && tt.repoError == false && tt.authType == httpbase.AuthTypeMultiSyncToken {
					// AuthTypeUserOrgApiKey and AuthTypeMultiSyncToken are
					// rejected before any component call, so no space lookup
					// happens and no mock expectation is needed.
				} else {
					tester.mocks.space.EXPECT().GetByID(tester.ctx.Request.Context(), int64(1)).Return(nil, errors.New("space get error"))
				}
			} else {
				if tt.expectRepoCall {
					tester.mocks.repo.EXPECT().AllowAccessEndpoint(tester.ctx.Request.Context(), "testuser", deploy).Return(tt.repoAllow, nil)
				}
			}

			allow, err := tester.handler.checkAccessPermission(tester.ctx, deploy, "testuser")

			if tt.expectedError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tt.expectedAllow, allow)
		})
	}
}

func TestRProxyHandler_CustomUI(t *testing.T) {
	if !rproxyCustomUIEnabled {
		t.Skip("custom UI routing is available in EE and SaaS")
	}
	var upstreamPath, upstreamBaseURL, upstreamAgentBaseURL, upstreamAuthMode, upstreamAgentKind, upstreamAgentName, upstreamAuthorization, upstreamCookie, upstreamGuestID, upstreamGuestMaxCount string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamPath = r.URL.Path
		upstreamBaseURL = r.Header.Get(types.CSGHubBaseURLHeader)
		upstreamAgentBaseURL = r.Header.Get(types.CSGHubAgentBaseURLHeader)
		upstreamAuthMode = r.Header.Get(types.CSGHubAgentAuthModeHeader)
		upstreamAgentKind = r.Header.Get(types.CSGHubAgentKindHeader)
		upstreamAgentName = r.Header.Get(types.CSGBotHeaderAgentName)
		upstreamAuthorization = r.Header.Get("Authorization")
		upstreamCookie = r.Header.Get("Cookie")
		upstreamGuestID = r.Header.Get(types.CSGHubGuestIDHeader)
		upstreamGuestMaxCount = r.Header.Get(types.CSGHubAgentGuestMaxCountHeader)
		_, _ = w.Write([]byte("space frontend"))
	}))
	defer upstream.Close()

	repos := mockcomponent.NewMockRepoComponent(t)

	cfg := &config.Config{}
	cfg.AIGateway.PublicAIGatewayURL = "https://gateway.example.com/v1/"
	cfg.Frontend.URL = "https://opencsg.example.com/"
	recorder := &rproxyTestResponseWriter{ResponseRecorder: httptest.NewRecorder()}
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "http://my-agent.space.opencsg.com/assets/app.js", nil)
	ctx.Request.Header.Set("Authorization", "Bearer browser-token")
	ctx.Request.Header.Set("Cookie", "session=browser-session")
	ctx.Request.Header.Set(types.CSGHubBaseURLHeader, "https://attacker.example")
	ctx.Request.Header.Set(types.CSGHubAgentBaseURLHeader, "https://attacker.example/target")
	ctx.Request.Header.Set(types.CSGHubAgentAuthModeHeader, types.CSGHubAgentAuthModeUserToken)
	ctx.Request.Header.Set(types.CSGHubAgentKindHeader, string(types.AgentInstanceKindRuntime))
	ctx.Request.Header.Set(types.CSGBotHeaderAgentName, "attacker-agent")
	ctx.Request.Header.Set(types.CSGHubGuestIDHeader, "550e8400-e29b-41d4-a716-446655440000")
	ctx.Request.Header.Set(types.CSGHubAgentGuestMaxCountHeader, "999")
	guestMaxCount := int64(0)
	handler := &RProxyHandler{
		repoComp:     repos,
		rproxyDeploy: &rproxyDeployComponentStub{deploy: &database.Deploy{Type: types.SandboxType, Status: deploycommon.Running}},
		cfg:          cfg,
		customUIComp: &customUIProxyComponentStub{matched: true, info: &types.AgentCustomUIProxyInfo{
			AgentContentID: "my-agent", AgentName: "generic-assistant-lj1", ShareName: "s-a-11",
			Kind: types.AgentInstanceKindLogical, GuestUsageMaxCount: &guestMaxCount,
			SpaceSvcName: "ui-space", SpaceEndpoint: upstream.URL, Available: true,
		}},
	}

	handler.Proxy(ctx)

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, "/assets/app.js", upstreamPath)
	require.Equal(t, "https://opencsg.example.com", upstreamBaseURL)
	require.Equal(t, "https://gateway.example.com/v1/shared/sandboxes/s-a-11", upstreamAgentBaseURL)
	require.Equal(t, types.CSGHubAgentAuthModeAnonymous, upstreamAuthMode)
	require.Equal(t, string(types.AgentInstanceKindLogical), upstreamAgentKind)
	require.Equal(t, "generic-assistant-lj1", upstreamAgentName)
	require.Equal(t, "550e8400-e29b-41d4-a716-446655440000", upstreamGuestID)
	require.Equal(t, "0", upstreamGuestMaxCount)
	require.Empty(t, upstreamAuthorization)
	require.Empty(t, upstreamCookie)
	body, err := io.ReadAll(recorder.Body)
	require.NoError(t, err)
	require.Equal(t, "space frontend", string(body))

	configRecorder := &rproxyTestResponseWriter{ResponseRecorder: httptest.NewRecorder()}
	configCtx, _ := gin.CreateTestContext(configRecorder)
	configCtx.Request = httptest.NewRequest(http.MethodGet, "http://my-agent.space.opencsg.com/__csgclaw/config", nil)
	handler.Proxy(configCtx)
	require.Equal(t, http.StatusOK, configRecorder.Code)
	require.Equal(t, "space frontend", configRecorder.Body.String())

	endpointRecorder := &rproxyTestResponseWriter{ResponseRecorder: httptest.NewRecorder()}
	endpointCtx, _ := gin.CreateTestContext(endpointRecorder)
	endpointCtx.Request = httptest.NewRequest(http.MethodGet, "http://localhost/endpoint/my-agent/assets/app.js", nil)
	handler.Proxy(endpointCtx)
	require.Equal(t, http.StatusOK, endpointRecorder.Code)
	require.Equal(t, "/assets/app.js", upstreamPath)

	endpointConfigRecorder := &rproxyTestResponseWriter{ResponseRecorder: httptest.NewRecorder()}
	endpointConfigCtx, _ := gin.CreateTestContext(endpointConfigRecorder)
	endpointConfigCtx.Request = httptest.NewRequest(http.MethodGet, "http://localhost/endpoint/my-agent/__csgclaw/config", nil)
	handler.Proxy(endpointConfigCtx)
	require.Equal(t, http.StatusOK, endpointConfigRecorder.Code)
	require.Equal(t, "space frontend", endpointConfigRecorder.Body.String())
}

func TestRProxyHandler_CustomUIAuthenticationModes(t *testing.T) {
	if !rproxyCustomUIEnabled {
		t.Skip("custom UI routing is available in EE and SaaS")
	}
	tests := []struct {
		name                 string
		authType             httpbase.AuthType
		userUUID             string
		accessToken          string
		requestAuth          string
		requestCookie        string
		requestConnection    string
		wantBaseURL          string
		wantAuthMode         string
		wantAgentName        string
		wantScopedAgentToken bool
		wantGuestID          string
		// kind defaults to logical; runtime agents also get a sandbox base.
		kind                 types.AgentInstanceKind
		wantSandboxURL       string
		wantSandboxAgentName string
	}{
		{
			name: "browser JWT session", authType: httpbase.AuthTypeJwt, userUUID: "user-uuid",
			requestAuth: "Bearer attacker", requestCookie: "opencsg_jwt_session=validated-session; unrelated=private",
			wantBaseURL: "https://gateway.example.com/v1/agent/csgclaw", wantAuthMode: types.CSGHubAgentAuthModeUserToken,
			wantAgentName: "my-agent", wantScopedAgentToken: true,
		},
		{
			name: "validated Bearer JWT", authType: httpbase.AuthTypeJwt, userUUID: "user-uuid", accessToken: "validated.jwt",
			requestAuth: "Bearer attacker", requestCookie: "opencsg_jwt_session=stale-session",
			wantBaseURL: "https://gateway.example.com/v1/agent/csgclaw", wantAuthMode: types.CSGHubAgentAuthModeUserToken,
			wantAgentName: "my-agent", wantScopedAgentToken: true,
		},
		{
			name: "access token remains anonymous", authType: httpbase.AuthTypeAccessToken, userUUID: "user-uuid", accessToken: "access-token",
			requestAuth: "Bearer access-token", requestCookie: "opencsg_jwt_session=untrusted-session",
			wantBaseURL: "https://gateway.example.com/v1/shared/sandboxes/s-a-11", wantAuthMode: types.CSGHubAgentAuthModeAnonymous,
			wantAgentName: "manifest-agent", wantGuestID: "550e8400-e29b-41d4-a716-446655440000",
		},
		{
			name: "runtime agent with browser JWT session gets sandbox base", authType: httpbase.AuthTypeJwt, userUUID: "user-uuid",
			requestCookie: "opencsg_jwt_session=validated-session", kind: types.AgentInstanceKindRuntime,
			wantBaseURL: "https://gateway.example.com/v1/agent/csgclaw", wantAuthMode: types.CSGHubAgentAuthModeUserToken,
			wantAgentName: "my-agent", wantScopedAgentToken: true,
			wantSandboxURL: "https://gateway.example.com/v1/sandboxes/my-agent", wantSandboxAgentName: "manifest-agent",
		},
		{
			name: "runtime agent anonymous gets no sandbox base", authType: httpbase.AuthTypeAccessToken, userUUID: "user-uuid", accessToken: "access-token",
			requestAuth: "Bearer access-token", kind: types.AgentInstanceKindRuntime,
			wantBaseURL: "https://gateway.example.com/v1/shared/sandboxes/s-a-11", wantAuthMode: types.CSGHubAgentAuthModeAnonymous,
			wantAgentName: "manifest-agent", wantGuestID: "550e8400-e29b-41d4-a716-446655440000",
		},
		{
			name:     "browser JWT session with Connection hop-by-hop Authorization still receives scoped agent JWT on wire",
			authType: httpbase.AuthTypeJwt, userUUID: "user-uuid",
			requestAuth: "Bearer attacker", requestCookie: "opencsg_jwt_session=validated-session",
			requestConnection: "Authorization, Proxy-Authorization, Cookie",
			wantBaseURL:       "https://gateway.example.com/v1/agent/csgclaw", wantAuthMode: types.CSGHubAgentAuthModeUserToken,
			wantAgentName: "my-agent", wantScopedAgentToken: true,
		},
		{
			name: "custom UI scoped agent JWT never escalates to user-token mode", authType: httpbase.AuthTypeCustomUIAgentJwt, userUUID: "user-uuid",
			requestAuth: "Bearer scoped.custom.ui.jwt",
			wantBaseURL: "https://gateway.example.com/v1/shared/sandboxes/s-a-11", wantAuthMode: types.CSGHubAgentAuthModeAnonymous,
			wantAgentName: "manifest-agent", wantGuestID: "550e8400-e29b-41d4-a716-446655440000",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotOpenCSGBaseURL, gotBaseURL, gotAuthMode, gotAgentName, gotAuthorization, gotCookie, gotGuestID, gotRawQuery, gotSandboxURL, gotSandboxAgentName string
			var gotAdminRole, gotAdminUser, gotCSGHubRole, gotAgentExecID, gotSessionID string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotOpenCSGBaseURL = r.Header.Get(types.CSGHubBaseURLHeader)
				gotBaseURL = r.Header.Get(types.CSGHubAgentBaseURLHeader)
				gotAuthMode = r.Header.Get(types.CSGHubAgentAuthModeHeader)
				gotAgentName = r.Header.Get(types.CSGBotHeaderAgentName)
				gotAuthorization = r.Header.Get(types.HeaderAuthorization)
				gotCookie = r.Header.Get("Cookie")
				gotGuestID = r.Header.Get(types.CSGHubGuestIDHeader)
				gotRawQuery = r.URL.RawQuery
				gotSandboxURL = r.Header.Get(types.CSGHubAgentSandboxURLHeader)
				gotSandboxAgentName = r.Header.Get(types.CSGHubAgentSandboxAgentNameHeader)
				gotAdminRole = r.Header.Get("X-Admin-Role")
				gotAdminUser = r.Header.Get("X-Admin-User")
				gotCSGHubRole = r.Header.Get("X-CSGHub-Role")
				gotAgentExecID = r.Header.Get("X-CSG-Agent-Execution-ID")
				gotSessionID = r.Header.Get("X-CSG-Session-Id")
				w.WriteHeader(http.StatusOK)
			}))
			defer upstream.Close()

			ctx, _ := gin.CreateTestContext(&rproxyTestResponseWriter{ResponseRecorder: httptest.NewRecorder()})
			ctx.Request = httptest.NewRequest(http.MethodGet, "http://my-agent.space.opencsg.com/?jwt=secret&keep=1", nil)
			ctx.Request.Header.Set(types.HeaderAuthorization, tt.requestAuth)
			ctx.Request.Header.Set("Cookie", tt.requestCookie)
			ctx.Request.Header.Set(types.CSGHubGuestIDHeader, "550e8400-e29b-41d4-a716-446655440000")
			ctx.Request.Header.Set(types.CSGHubBaseURLHeader, "https://attacker.example")
			ctx.Request.Header.Set(types.CSGHubAgentSandboxURLHeader, "https://attacker.example/sandbox")
			ctx.Request.Header.Set(types.CSGHubAgentSandboxAgentNameHeader, "attacker-agent")
			ctx.Request.Header.Set("X-Admin-Role", "superadmin")
			ctx.Request.Header.Set("X-Admin-User", "root")
			ctx.Request.Header.Set("X-CSGHub-Role", "admin")
			ctx.Request.Header.Set("X-CSG-Agent-Execution-ID", "forged-exec")
			if tt.requestConnection != "" {
				ctx.Request.Header.Set("Connection", tt.requestConnection)
			}
			ctx.Request.Header.Set("X-CSG-Session-Id", "forged-session")
			httpbase.SetAuthType(ctx, tt.authType)
			httpbase.SetCurrentUserUUID(ctx, tt.userUUID)
			httpbase.SetAccessToken(ctx, tt.accessToken)

			kind := tt.kind
			if kind == "" {
				kind = types.AgentInstanceKindLogical
			}
			cfg := &config.Config{}
			cfg.AIGateway.PublicAIGatewayURL = "https://gateway.example.com/v1/"
			cfg.Frontend.URL = "https://opencsg.example.com/"
			cfg.JWT.SigningKey = "custom-ui-signing-key"
			handler := &RProxyHandler{
				cfg:          cfg,
				rproxyDeploy: &rproxyDeployComponentStub{deploy: &database.Deploy{Type: types.SandboxType, Status: deploycommon.Running}},
				customUIComp: &customUIProxyComponentStub{matched: true, info: &types.AgentCustomUIProxyInfo{
					AgentContentID: "my-agent", AgentName: "manifest-agent", ShareName: "s-a-11",
					Kind: kind, SpaceSvcName: "ui-space", SpaceEndpoint: upstream.URL, Available: true,
				}},
			}

			handler.Proxy(ctx)

			require.Equal(t, "https://opencsg.example.com", gotOpenCSGBaseURL)
			require.Equal(t, tt.wantBaseURL, gotBaseURL)
			require.Equal(t, tt.wantAuthMode, gotAuthMode)
			require.Equal(t, tt.wantAgentName, gotAgentName)
			require.Empty(t, gotCookie, "opencsg_jwt_session cookie must never reach third-party custom UI spaces")
			if tt.wantScopedAgentToken {
				require.True(t, strings.HasPrefix(gotAuthorization, types.HeaderBearerPrefix))
				scopedToken := strings.TrimPrefix(gotAuthorization, types.HeaderBearerPrefix)
				require.NotEqual(t, "attacker", scopedToken)
				require.NotEqual(t, "validated.jwt", scopedToken)
				// Must NOT validate as a full-privilege login JWT.
				loginClaims := new(types.JWTClaims)
				_, _ = jwt.ParseWithClaims(scopedToken, loginClaims, func(*jwt.Token) (interface{}, error) {
					return []byte(cfg.JWT.SigningKey), nil
				})
				require.Empty(t, loginClaims.UUID)
				// Must validate as a short-lived agent-scoped CustomUIAgentJWT.
				scopedClaims := new(types.CustomUIAgentJWTClaims)
				parsed, parseErr := jwt.ParseWithClaims(scopedToken, scopedClaims, func(*jwt.Token) (interface{}, error) {
					return []byte(cfg.JWT.SigningKey), nil
				}, jwt.WithAudience(types.CustomUIAgentJWTAudience), jwt.WithIssuer("OpenCSG"), jwt.WithExpirationRequired())
				require.NoError(t, parseErr)
				require.True(t, parsed.Valid)
				require.Equal(t, "user-uuid", scopedClaims.Subject)
				require.Equal(t, "my-agent", scopedClaims.AgentContentID)
				require.WithinDuration(t, time.Now().Add(5*time.Minute), scopedClaims.ExpiresAt.Time, time.Minute)
			} else {
				require.Empty(t, gotAuthorization)
			}
			require.Equal(t, tt.wantGuestID, gotGuestID)
			require.Equal(t, "keep=1", gotRawQuery)
			require.Equal(t, tt.wantSandboxURL, gotSandboxURL, "client-supplied sandbox URL never reaches the UI")
			require.Equal(t, tt.wantSandboxAgentName, gotSandboxAgentName)
			require.Empty(t, gotAdminRole)
			require.Empty(t, gotAdminUser)
			require.Empty(t, gotCSGHubRole)
			require.Empty(t, gotAgentExecID)
			require.Empty(t, gotSessionID)
		})
	}
}

func TestRProxyHandler_PrivateCustomUIIsDenied(t *testing.T) {
	if !rproxyCustomUIEnabled {
		t.Skip("custom UI routing is available in EE and SaaS")
	}
	repos := mockcomponent.NewMockRepoComponent(t)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "http://private-agent.space.opencsg.com/", nil)
	(&RProxyHandler{repoComp: repos, rproxyDeploy: &rproxyDeployComponentStub{deploy: &database.Deploy{Type: types.SandboxType, Status: deploycommon.Running}}, customUIComp: &customUIProxyComponentStub{matched: true, err: errorx.ErrForbidden}}).Proxy(ctx)
	require.Equal(t, http.StatusForbidden, ctx.Writer.Status())
}

func TestRProxyHandler_PrivateCustomUIIsDeniedBeforeSpaceLookup(t *testing.T) {
	if !rproxyCustomUIEnabled {
		t.Skip("custom UI routing is available in EE and SaaS")
	}
	repos := mockcomponent.NewMockRepoComponent(t)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodGet, "http://private-agent.space.opencsg.com/", nil)
	(&RProxyHandler{repoComp: repos, rproxyDeploy: &rproxyDeployComponentStub{deploy: &database.Deploy{Type: types.SandboxType, Status: deploycommon.Running}}, customUIComp: &customUIProxyComponentStub{matched: true, err: errorx.ErrForbidden}}).Proxy(ctx)
	require.Equal(t, http.StatusForbidden, ctx.Writer.Status())
}

func TestRProxyHandler_ExistingDeployDoesNotCheckAgentForCustomUI(t *testing.T) {
	if !rproxyCustomUIEnabled {
		t.Skip("custom UI routing is available in EE and SaaS")
	}
	repos := mockcomponent.NewMockRepoComponent(t)
	deploy := &database.Deploy{Type: types.SpaceType, Status: deploycommon.Running}
	repos.EXPECT().AllowAccessEndpoint(mock.Anything, mock.Anything, deploy).Return(false, nil)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodGet, "http://ordinary-space.space.opencsg.com/", nil)
	(&RProxyHandler{repoComp: repos, rproxyDeploy: &rproxyDeployComponentStub{deploy: deploy}}).Proxy(ctx)
	require.Equal(t, http.StatusForbidden, ctx.Writer.Status())
}

func TestRProxyHandler_RejectsMultiSyncAccountAcrossAuthTypes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name     string
		username string
		authType httpbase.AuthType
	}{
		{name: "multisync AccessToken", username: "multisync", authType: httpbase.AuthTypeAccessToken},
		{name: "MultiSync JWT", username: "MultiSync", authType: httpbase.AuthTypeJwt},
		{name: "normal user read-only token", username: "alice", authType: httpbase.AuthTypeAccessToken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodGet, "http://demo.space.opencsg.com/", nil)
			httpbase.SetCurrentUser(ctx, tc.username)
			httpbase.SetAuthType(ctx, tc.authType)
			if tc.username == "alice" {
				httpbase.SetCurrentTokenPermission(ctx, "read")
			}
			h := &RProxyHandler{cfg: &config.Config{}}
			allow, err := h.checkAccessPermission(ctx, &database.Deploy{ID: 1, SpaceID: 10}, tc.username)
			require.NoError(t, err)
			require.False(t, allow)
		})
	}
}

func TestRProxyHandler_OrdinaryDeployStripsAgentContextHeaders(t *testing.T) {
	var upstreamHeaders http.Header
	var upstreamQuery string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamQuery = r.URL.RawQuery
		upstreamHeaders = r.Header.Clone()
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	repos := mockcomponent.NewMockRepoComponent(t)
	deploy := &database.Deploy{ID: 1, Type: types.ServerlessType, Status: deploycommon.Running, Endpoint: upstream.URL}
	repos.EXPECT().AllowAccessEndpoint(mock.Anything, mock.Anything, deploy).Return(true, nil)
	recorder := &rproxyTestResponseWriter{ResponseRecorder: httptest.NewRecorder()}
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "http://ordinary-service.space.opencsg.com/?jwt=secret&jwt_token=app-value&keep=1", nil)
	ctx.Request.Header.Set(types.HeaderAuthorization, "Bearer user-jwt")
	ctx.Request.Header.Set("Proxy-Authorization", "Basic secret")
	ctx.Request.Header.Set("Cookie", "opencsg_jwt_session=secret")
	ctx.Request.Header.Set("X-Api-Key", "secret-x-key")
	ctx.Request.Header.Set("Api-Key", "secret-api-key")
	ctx.Request.Header.Set(types.CSGHubBaseURLHeader, "https://attacker.example")
	ctx.Request.Header.Set(types.CSGHubAgentBaseURLHeader, "https://attacker.example/target")
	ctx.Request.Header.Set(types.CSGHubAgentAuthModeHeader, types.CSGHubAgentAuthModeUserToken)
	ctx.Request.Header.Set(types.CSGHubAgentKindHeader, string(types.AgentInstanceKindLogical))
	ctx.Request.Header.Set(types.CSGBotHeaderAgentName, "attacker-agent")
	ctx.Request.Header.Set(types.CSGHubAgentGuestMaxCountHeader, "0")
	ctx.Request.Header.Set(types.CSGHubAgentSandboxURLHeader, "https://attacker.example/sandbox")
	ctx.Request.Header.Set(types.CSGHubAgentSandboxAgentNameHeader, "attacker-agent")
	ctx.Request.Header.Set("X-Admin-Role", "superadmin")
	ctx.Request.Header.Set("X-Admin-User", "root")
	ctx.Request.Header.Set("X-CSGHub-Role", "admin")
	ctx.Request.Header.Set("X-CSG-Agent-Execution-ID", "forged-exec")
	ctx.Request.Header.Set("X-CSG-Session-Id", "forged-session")
	ctx.Request.Header.Set(types.CSGHubGuestIDHeader, "550e8400-e29b-41d4-a716-446655440000")

	handler := &RProxyHandler{repoComp: repos, rproxyDeploy: &rproxyDeployComponentStub{deploy: deploy}, cfg: &config.Config{}}
	handler.Proxy(ctx)

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, "keep=1", upstreamQuery)
	for _, key := range []string{
		types.HeaderAuthorization,
		"Proxy-Authorization",
		"Cookie",
		"X-Api-Key",
		"Api-Key",
		types.CSGHubBaseURLHeader,
		types.CSGHubAgentBaseURLHeader,
		types.CSGHubAgentAuthModeHeader,
		types.CSGHubAgentKindHeader,
		types.CSGBotHeaderAgentName,
		types.CSGHubAgentGuestMaxCountHeader,
		types.CSGHubAgentSandboxURLHeader,
		types.CSGHubAgentSandboxAgentNameHeader,
		"X-Admin-Role",
		"X-Admin-User",
		"X-CSGHub-Role",
		"X-CSG-Agent-Execution-ID",
		"X-CSG-Session-Id",
		types.CSGHubGuestIDHeader,
	} {
		require.Empty(t, upstreamHeaders.Get(key), key)
	}
}

func TestRProxyAuthenticatorRejectsCustomUIAgentJWT(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfg := &config.Config{}
	cfg.JWT.SigningKey = "custom-ui-signing-key"
	cfg.Redis.Endpoint = mr.Addr()
	scopedToken, err := jwt.NewWithClaims(jwt.SigningMethodHS256, &types.CustomUIAgentJWTClaims{
		Username:       "alice",
		AgentContentID: "agent-123",
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "OpenCSG",
			Subject:   "user-uuid-1",
			Audience:  jwt.ClaimStrings{types.CustomUIAgentJWTAudience},
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(5 * time.Minute)),
		},
	}).SignedString([]byte(cfg.JWT.SigningKey))
	require.NoError(t, err)

	for _, targetPath := range []string{
		"/v1/agent/csgclaw/agents/agent-123/sessions/s1/responses",
		"/v1/sandboxes/agent-123/api/v1/agents/demo/sessions/s1/responses",
	} {
		t.Run(targetPath, func(t *testing.T) {
			called := false
			router := gin.New()
			router.Use(middleware.Authenticator(cfg))
			router.Any("/*api", func(c *gin.Context) {
				called = true
				c.Status(http.StatusOK)
			})
			req := httptest.NewRequest(http.MethodPost, "http://private-space.space.opencsg.com"+targetPath, nil)
			req.Header.Set(types.HeaderAuthorization, types.HeaderBearerPrefix+scopedToken)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			require.Equal(t, http.StatusUnauthorized, rec.Code)
			require.False(t, called, "RProxy must reject Custom UI restricted tokens regardless of URL path")
		})
	}
}

func TestRProxyHandler_OrdinarySpaceBrowserRedirectsAuthQueryParams(t *testing.T) {
	gin.SetMode(gin.TestMode)
	upstreamHits := 0
	var upstreamQuery string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits++
		upstreamQuery = r.URL.RawQuery
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	repos := mockcomponent.NewMockRepoComponent(t)
	deploy := &database.Deploy{ID: 42, Type: types.SpaceType, Status: deploycommon.Running, Endpoint: upstream.URL}
	repos.EXPECT().AllowAccessEndpoint(mock.Anything, mock.Anything, deploy).Return(true, nil)

	cfg := &config.Config{}
	cfg.JWT.SigningKey = "space-redirect-signing-key"
	h := &RProxyHandler{
		repoComp:     repos,
		rproxyDeploy: &rproxyDeployComponentStub{deploy: deploy},
		cfg:          cfg,
	}

	router := gin.New()
	router.Use(sessions.Sessions("opencsg_jwt_session", cookie.NewStore([]byte("session-secret"))))
	router.Use(middleware.BuildJwtSessionWithRevocationStore(cfg.JWT.SigningKey, nil))
	router.Any("/*api", h.Proxy)

	// 1. Mixed empty ?JWT= + ?jwt_token= on an ordinary Space must redirect cleanly
	// without loading the Space page on a URL containing jwt_token.
	for _, target := range []string{
		"http://ordinary-space.space.opencsg.com/app?JWT=&jwt_token=leaked-cb&keep=1",
		"http://ordinary-space.space.opencsg.com/app?jwt_token=leaked-cb&keep=1",
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		require.Equal(t, http.StatusFound, rec.Code, target)
		require.Equal(t, "/app?keep=1", rec.Header().Get("Location"), target)
		require.Equal(t, "no-store", rec.Header().Get("Cache-Control"), target)
		require.Equal(t, "no-referrer", rec.Header().Get("Referrer-Policy"), target)
		require.Equal(t, 0, upstreamHits, "ordinary Space must not load while browser URL holds auth query params")
	}

	// 2. Malformed jwt_token on an ordinary Space fails closed with 401.
	malformedRec := httptest.NewRecorder()
	router.ServeHTTP(malformedRec, httptest.NewRequest(http.MethodGet, "http://ordinary-space.space.opencsg.com/app?jwt_token=%ZZ&keep=1", nil))
	require.Equal(t, http.StatusUnauthorized, malformedRec.Code)
	require.Equal(t, 0, upstreamHits)

	// 3. Follow-up request to cleaned URL proxies to the ordinary Space cleanly.
	followRec := &rproxyTestResponseWriter{ResponseRecorder: httptest.NewRecorder()}
	router.ServeHTTP(followRec, httptest.NewRequest(http.MethodGet, "http://ordinary-space.space.opencsg.com/app?keep=1", nil))
	require.Equal(t, http.StatusOK, followRec.Code)
	require.Equal(t, 1, upstreamHits)
	require.Equal(t, "keep=1", upstreamQuery)
}

type rproxyTestResponseWriter struct {
	*httptest.ResponseRecorder
}

func (w *rproxyTestResponseWriter) CloseNotify() <-chan bool {
	return make(chan bool)
}
