//go:build !ee && !saas

package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/handler"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/api/middleware"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestAIGatewayMultiSyncReadOnlyEnforcement_CE(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, sqlMock := testutil.NewMockBunDB(t)
	previous := database.GetDB()
	database.SetDB(&database.DB{BunDB: db, Operator: database.Operator{Core: db}})
	t.Cleanup(func() { database.SetDB(previous) })
	sqlMock.ExpectQuery("SELECT.*account_status.*login_frozen.*uuid = 'multisync-uuid'").
		WillReturnRows(sqlmock.NewRows([]string{"account_status", "login_frozen"}).AddRow("active", false))
	userService := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/internal/token/verify" {
			t.Errorf("unexpected user-service request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected request", http.StatusInternalServerError)
			return
		}
		if !assert.Equal(t, "Bearer system-key", r.Header.Get("Authorization")) {
			http.Error(w, "unexpected service credential", http.StatusInternalServerError)
			return
		}
		var req types.CheckAccessTokenReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("failed to decode verification body: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		switch req.Token {
		case "multisync-access":
			assert.NoError(t, json.NewEncoder(w).Encode(httpbase.R{Data: &types.CheckAccessTokenResp{
				Application: types.AccessTokenAppCSGHub, Username: "multisync", UserUUID: "multisync-uuid",
			}}))
		case "multisync-apikey":
			assert.NoError(t, json.NewEncoder(w).Encode(httpbase.R{Data: &types.CheckAccessTokenResp{
				Application: types.AccessTokenAppAIGateway, Username: "multisync", UserUUID: "multisync-uuid", NSUUID: "multisync-uuid", TokenName: "builtin",
			}}))
		case "owner-apikey":
			assert.NoError(t, json.NewEncoder(w).Encode(httpbase.R{Data: &types.CheckAccessTokenResp{
				Application: types.AccessTokenAppAIGateway, Username: "owner", UserUUID: "owner-uuid", NSUUID: "owner-uuid", TokenName: "builtin",
			}}))
		default:
			t.Errorf("unexpected token verification request: %q", req.Token)
			http.Error(w, "unexpected token", http.StatusInternalServerError)
		}
	}))
	t.Cleanup(userService.Close)

	address, err := url.Parse(userService.URL)
	require.NoError(t, err)
	port, err := strconv.Atoi(address.Port())
	require.NoError(t, err)
	cfg := &config.Config{APIToken: "system-key"}
	cfg.User.Host = address.Scheme + "://" + address.Hostname()
	cfg.User.Port = port
	cfg.Redis.Endpoint = miniredis.RunT(t).Addr()

	engine := gin.New()
	reached := false
	noop := func(c *gin.Context) { c.Next() }
	createAuthenticatedRoutes(engine, cfg, &handler.OpenAIHandlerImpl{}, inferenceMiddlewares{
		apiKey: middleware.MustUserOrgApiKey(cfg),
		quota: func(c *gin.Context) {
			reached = true
			c.AbortWithStatus(http.StatusNoContent)
		},
		scope: noop, userTags: noop, metrics: noop,
	})

	for _, tc := range []struct {
		name       string
		method     string
		path       string
		token      string
		wantStatus int
	}{
		{name: "multisync API key POST /v1/chat/completions forbidden", method: http.MethodPost, path: "/v1/chat/completions", token: "multisync-apikey", wantStatus: http.StatusForbidden},
		{name: "multisync API key GET /v1/realtime forbidden", method: http.MethodGet, path: "/v1/realtime", token: "multisync-apikey", wantStatus: http.StatusForbidden},
		{name: "multisync AccessToken POST /v1/chat/completions forbidden", method: http.MethodPost, path: "/v1/chat/completions", token: "multisync-access", wantStatus: http.StatusForbidden},
		{name: "owner API key POST /v1/chat/completions allowed", method: http.MethodPost, path: "/v1/chat/completions", token: "owner-apikey", wantStatus: http.StatusNoContent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reached = false
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`))
			req.Header.Set("Authorization", "Bearer "+tc.token)
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)

			require.Equal(t, tc.wantStatus, w.Code, w.Body.String())
			require.Equal(t, tc.wantStatus == http.StatusNoContent, reached)
		})
	}
}
