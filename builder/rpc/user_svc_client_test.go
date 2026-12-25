package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func setupTestClient(server *httptest.Server, opts ...RequestOption) *UserSvcHttpClient {
	return &UserSvcHttpClient{
		hc: &HttpClient{
			endpoint: server.URL,
			hc:       server.Client(),
			authOpts: opts,
			logger:   slog.New(slog.NewJSONHandler(os.Stdout, nil)),
		},
		allowLegacyTokenGetFallback: legacyTokenGetFallbackEnabled(),
	}
}

func TestGetNameSpaceInfo_Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/namespace/test-namespace", r.URL.Path)
		assert.Equal(t, http.MethodGet, r.Method)

		resp := httpbase.R{
			Data: &Namespace{Path: "test-namespace"},
		}
		err := json.NewEncoder(w).Encode(resp)
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := setupTestClient(server)

	ns, err := client.GetNameSpaceInfo(context.Background(), "test-namespace")

	assert.NoError(t, err)
	assert.NotNil(t, ns)
	assert.Equal(t, "test-namespace", ns.Path)
}

func TestGetNameSpaceInfoByUUID_Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/namespace/uuid/test-namespace-uuid", r.URL.Path)
		assert.Equal(t, http.MethodGet, r.Method)

		resp := httpbase.R{
			Data: &Namespace{
				Path:   "test-namespace",
				UUID:   "test-namespace-uuid",
				Type:   "user",
				Avatar: "avatar_url",
			},
		}
		err := json.NewEncoder(w).Encode(resp)
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := setupTestClient(server)

	ns, err := client.GetNameSpaceInfoByUUID(context.Background(), "test-namespace-uuid")

	assert.NoError(t, err)
	assert.NotNil(t, ns)
	assert.Equal(t, "test-namespace", ns.Path)
	assert.Equal(t, "test-namespace-uuid", ns.UUID)
	assert.Equal(t, "user", ns.Type)
	assert.Equal(t, "avatar_url", ns.Avatar)
}

func TestGetNameSpaceInfoByUUID_Failure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	client := setupTestClient(server)

	ns, err := client.GetNameSpaceInfoByUUID(context.Background(), "test-namespace-uuid")

	assert.Error(t, err)
	assert.Nil(t, ns)
}

func TestGetNamespaceNotificationRecipients_Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/internal/namespace/uuid/org-ns-uuid/notification-recipients", r.URL.Path)
		assert.Equal(t, "", r.URL.RawQuery)
		assert.Equal(t, http.MethodGet, r.Method)

		resp := httpbase.R{
			Msg:  "OK",
			Data: []string{"admin-a", "admin-b"},
		}
		err := json.NewEncoder(w).Encode(resp)
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := setupTestClient(server)

	recipients, err := client.GetNamespaceNotificationRecipients(context.Background(), "org-ns-uuid", "")
	require.NoError(t, err)
	require.Equal(t, []string{"admin-a", "admin-b"}, recipients)
}

func TestGetNamespaceNotificationRecipients_WithOperatorUUID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/internal/namespace/uuid/org-ns-uuid/notification-recipients", r.URL.Path)
		assert.Equal(t, "op-user-1", r.URL.Query().Get("operator_uuid"))
		assert.Equal(t, http.MethodGet, r.Method)

		resp := httpbase.R{
			Msg:  "OK",
			Data: []string{"op-user-1"},
		}
		err := json.NewEncoder(w).Encode(resp)
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := setupTestClient(server)

	recipients, err := client.GetNamespaceNotificationRecipients(context.Background(), "org-ns-uuid", "op-user-1")
	require.NoError(t, err)
	require.Equal(t, []string{"op-user-1"}, recipients)
}

func TestGetNamespaceNotificationRecipients_Failure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	client := setupTestClient(server)

	recipients, err := client.GetNamespaceNotificationRecipients(context.Background(), "org-ns-uuid", "")
	require.Error(t, err)
	require.Nil(t, recipients)
}

func TestGetUserInfo_Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/user/test-user?current_user=visitor", r.URL.String())
		assert.Equal(t, http.MethodGet, r.Method)

		resp := httpbase.R{
			Data: &User{Username: "test-user"},
		}
		err := json.NewEncoder(w).Encode(resp)
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := setupTestClient(server)

	user, err := client.GetUserInfo(context.Background(), "test-user", "visitor")

	assert.NoError(t, err)
	assert.NotNil(t, user)
	assert.Equal(t, "test-user", user.Username)
}

// TestUserRoleAuthorizationResponse verifies the super-administrator JSON contract and trusted RPC grants.
func TestUserRoleAuthorizationResponse(t *testing.T) {
	for _, tc := range []struct {
		name       string
		roles      []string
		admin      bool
		superAdmin bool
	}{
		{name: "ordinary role", roles: []string{"personal_user"}},
		{name: "legacy names without verified grants", roles: []string{"admin", "super_user"}},
		{name: "super administrator name without a grant", roles: []string{"super_admin"}, admin: true},
		{name: "module administrator", roles: []string{"asset_admin", "personal_user"}, admin: true},
		{name: "custom global administrator", roles: []string{"owner"}, admin: true, superAdmin: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := json.Marshal(httpbase.R{Data: &types.User{
				Username: "test-user", UUID: "test-user-uuid", Roles: tc.roles,
				Admin: tc.admin, SuperAdmin: tc.superAdmin,
			}})
			require.NoError(t, err)
			var response struct {
				Data map[string]json.RawMessage `json:"data"`
			}
			require.NoError(t, json.Unmarshal(payload, &response))
			require.NotContains(t, response.Data, "is_global_admin")
			if tc.superAdmin {
				require.JSONEq(t, "true", string(response.Data["is_super_admin"]))
			} else {
				require.NotContains(t, response.Data, "is_super_admin", "false grants must remain omitted")
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodGet, r.Method)
				w.Header().Set("Content-Type", "application/json")
				_, err := w.Write(payload)
				assert.NoError(t, err)
			}))
			defer server.Close()
			client := setupTestClient(server)
			ctx := context.Background()

			user, err := client.GetUserInfo(ctx, "test-user", "test-user")
			require.NoError(t, err)
			require.Equal(t, tc.roles, user.Roles)
			require.Equal(t, tc.admin, user.Admin)
			require.Equal(t, tc.superAdmin, user.SuperAdmin)

			byName, err := client.GetUserByName(ctx, "test-user")
			require.NoError(t, err)
			require.Equal(t, tc.roles, byName.Roles)
			require.Equal(t, tc.admin, byName.Admin)
			require.Equal(t, tc.superAdmin, byName.SuperAdmin)

			byUUID, err := client.GetUserByUUID(ctx, "test-user-uuid")
			require.NoError(t, err)
			require.Equal(t, tc.roles, byUUID.Roles)
			require.Equal(t, tc.admin, byUUID.Admin)
			require.Equal(t, tc.superAdmin, byUUID.SuperAdmin)
		})
	}
}

func TestGetOrCreateFirstAvaiTokens_Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/user/test-user/tokens/first?current_user=visitor&app=test-app&token_name=test-token", r.URL.String())
		assert.Equal(t, http.MethodGet, r.Method)

		resp := httpbase.R{
			Data: "test-token-value",
		}
		err := json.NewEncoder(w).Encode(resp)
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := setupTestClient(server)

	token, err := client.GetOrCreateFirstAvaiTokens(context.Background(), "test-user", "visitor", "test-app", "test-token")

	assert.NoError(t, err)
	assert.Equal(t, "test-token-value", token)
}

func TestVerifyByAccessToken_Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/internal/token/verify", r.URL.Path)
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Empty(t, r.URL.RawQuery)

		var req types.CheckAccessTokenReq
		err := json.NewDecoder(r.Body).Decode(&req)
		assert.NoError(t, err)
		assert.Equal(t, "test-token", req.Token)
		assert.False(t, req.IncludeQuotas)

		resp := httpbase.R{
			Data: &types.CheckAccessTokenResp{UserUUID: "123", Username: "test-user"},
		}
		err = json.NewEncoder(w).Encode(resp)
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := setupTestClient(server)

	result, err := client.VerifyByAccessToken(context.Background(), "test-token")

	assert.NoError(t, err)
	assert.NotNil(t, result)
	assert.Equal(t, "123", result.UserUUID)
	assert.Equal(t, "test-user", result.Username)
}

func TestVerifyByAccessTokenWithQuotas_Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/internal/token/verify", r.URL.Path)
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Empty(t, r.URL.RawQuery)

		var req types.CheckAccessTokenReq
		err := json.NewDecoder(r.Body).Decode(&req)
		assert.NoError(t, err)
		assert.Equal(t, "test-token", req.Token)
		assert.True(t, req.IncludeQuotas)

		resp := httpbase.R{
			Data: &types.CheckAccessTokenResp{
				UserUUID:     "123",
				Username:     "test-user",
				QuotasLoaded: true,
			},
		}
		err = json.NewEncoder(w).Encode(resp)
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := setupTestClient(server)

	result, err := client.VerifyByAccessTokenWithQuotas(context.Background(), "test-token")

	assert.NoError(t, err)
	assert.NotNil(t, result)
	assert.True(t, result.QuotasLoaded)
	assert.Equal(t, "123", result.UserUUID)
}

func TestVerifyByJWT_Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/internal/jwt/verify", r.URL.Path)
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Empty(t, r.URL.RawQuery)

		var req types.VerifyJWTReq
		err := json.NewDecoder(r.Body).Decode(&req)
		assert.NoError(t, err)
		assert.Equal(t, "secret.jwt.token", req.Token)

		resp := httpbase.R{
			Data: &types.User{UUID: "u-1", Username: "alice"},
		}
		err = json.NewEncoder(w).Encode(resp)
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := setupTestClient(server)

	user, err := client.VerifyByJWT(context.Background(), "secret.jwt.token")

	assert.NoError(t, err)
	assert.NotNil(t, user)
	assert.Equal(t, "u-1", user.UUID)
	assert.Equal(t, "alice", user.Username)
}

func TestVerifyByJWT_RejectsMalformedOrEmptyIdentityResponses(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "null_data", body: `{"msg":"OK","data":null}`},
		{name: "missing_data", body: `{"msg":"OK"}`},
		{name: "empty_user_object", body: `{"msg":"OK","data":{}}`},
		{name: "missing_uuid", body: `{"msg":"OK","data":{"username":"alice"}}`},
		{name: "whitespace_uuid", body: `{"msg":"OK","data":{"uuid":"   ","username":"alice"}}`},
		{name: "missing_username", body: `{"msg":"OK","data":{"uuid":"u-1"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			client := setupTestClient(server, AuthWithApiKey("internal-key"))
			user, err := client.VerifyByJWT(context.Background(), "secret.jwt.token")
			require.Error(t, err)
			require.Nil(t, user)
		})
	}
}

func TestVerifyByJWT_ViaUserSvcClientInterface(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/api/v1/internal/jwt/verify", r.URL.Path)
		_ = json.NewEncoder(w).Encode(httpbase.R{
			Data: &types.User{UUID: "u-iface", Username: "iface-user"},
		})
	}))
	defer server.Close()

	rawClient := NewUserSvcHttpClient(server.URL, AuthWithApiKey("internal-key")).(*UserSvcHttpClient)
	// TestMain activates httpmock on http.DefaultTransport; bind to the httptest server transport.
	rawClient.hc.hc.Transport = server.Client().Transport
	var ifaceClient UserSvcClient = rawClient
	user, err := ifaceClient.VerifyByJWT(context.Background(), "iface.jwt.token")
	require.NoError(t, err)
	require.NotNil(t, user)
	require.Equal(t, "u-iface", user.UUID)
	require.Equal(t, "iface-user", user.Username)
}

func TestVerifyByAccessToken_RejectsMalformedAndSupportsOrgKeyAcrossPostAndLegacyGet(t *testing.T) {
	invalidCases := []struct {
		name string
		body string
	}{
		{name: "null_data", body: `{"msg":"OK","data":null}`},
		{name: "missing_data", body: `{"msg":"OK"}`},
		{name: "empty_data_object", body: `{"msg":"OK","data":{}}`},
		{name: "whitespace_user_identity", body: `{"msg":"OK","data":{"user_uuid":"  ","user_name":"  "}}`},
		{name: "org_key_missing_ns_uuid", body: `{"msg":"OK","data":{"organization_key":true,"ns_uuid":"  "}}`},
	}

	for _, fallback := range []bool{false, true} {
		mode := "post"
		if fallback {
			mode = "legacy_get_fallback"
		}
		for _, tc := range invalidCases {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				if fallback {
					t.Setenv(EnvAllowLegacyTokenGetFallback, "true")
				} else {
					t.Setenv(EnvAllowLegacyTokenGetFallback, "")
				}
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if fallback && r.Method == http.MethodPost {
						w.Header().Set("Content-Type", "text/plain")
						w.WriteHeader(http.StatusNotFound)
						_, _ = w.Write([]byte("404 page not found"))
						return
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte(tc.body))
				}))
				defer server.Close()

				client := setupTestClient(server, AuthWithApiKey("internal-key"))
				res, err := client.VerifyByAccessToken(context.Background(), "tok-1")
				require.Error(t, err)
				require.Nil(t, res)

				res2, err2 := client.VerifyByAccessTokenWithQuotas(context.Background(), "tok-1")
				require.Error(t, err2)
				require.Nil(t, res2)
			})
		}

		t.Run(mode+"/org_key_with_ns_uuid_succeeds_without_user_fields", func(t *testing.T) {
			if fallback {
				t.Setenv(EnvAllowLegacyTokenGetFallback, "true")
			} else {
				t.Setenv(EnvAllowLegacyTokenGetFallback, "")
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if fallback && r.Method == http.MethodPost {
					w.Header().Set("Content-Type", "text/plain")
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte("404 page not found"))
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"msg":"OK","data":{"organization_key":true,"ns_uuid":"org-ns-1","token_name":"org-key"}}`))
			}))
			defer server.Close()

			client := setupTestClient(server, AuthWithApiKey("internal-key"))
			res, err := client.VerifyByAccessToken(context.Background(), "org-tok")
			require.NoError(t, err)
			require.NotNil(t, res)
			require.True(t, res.OrganizationKey)
			require.Equal(t, "org-ns-1", res.NSUUID)
		})
	}
}

func TestGetUserByName_Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/user/test-user", r.URL.Path)
		assert.Equal(t, http.MethodGet, r.Method)

		resp := httpbase.R{
			Data: &types.User{Username: "test-user", Email: "test@example.com"},
		}
		err := json.NewEncoder(w).Encode(resp)
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := setupTestClient(server)

	user, err := client.GetUserByName(context.Background(), "test-user")

	assert.NoError(t, err)
	assert.NotNil(t, user)
	assert.Equal(t, "test-user", user.Username)
	assert.Equal(t, "test@example.com", user.Email)
}

func TestGetUserByUUID_Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/user/test-uuid", r.URL.Path)
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "uuid", r.URL.Query().Get("type"))

		resp := httpbase.R{
			Data: &types.User{
				UUID:     "test-uuid",
				Username: "test-user",
				Email:    "test@example.com",
			},
		}
		err := json.NewEncoder(w).Encode(resp)
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := setupTestClient(server)

	user, err := client.GetUserByUUID(context.Background(), "test-uuid")

	assert.NoError(t, err)
	assert.NotNil(t, user)
	assert.Equal(t, "test-uuid", user.UUID)
	assert.Equal(t, "test-user", user.Username)
	assert.Equal(t, "test@example.com", user.Email)
}

func TestGetUserByUUID_Failure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	client := setupTestClient(server)

	user, err := client.GetUserByUUID(context.Background(), "test-uuid")

	assert.Error(t, err)
	assert.Nil(t, user)
}

func TestFindByUUIDs_Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/users/by-uuids", r.URL.Path)
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "uuids=uuid1&uuids=uuid2", r.URL.RawQuery)

		resp := struct {
			Msg  string        `json:"msg"`
			Data []*types.User `json:"data"`
		}{
			Data: []*types.User{
				{UUID: "uuid1", Username: "user1"},
				{UUID: "uuid2", Username: "user2"},
			},
		}
		err := json.NewEncoder(w).Encode(resp)
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := setupTestClient(server)

	result, err := client.FindByUUIDs(context.Background(), []string{"uuid1", "uuid2"})

	assert.NoError(t, err)
	assert.NotNil(t, result)
	assert.Len(t, result, 2)
	assert.Equal(t, "user1", result["uuid1"].Username)
	assert.Equal(t, "user2", result["uuid2"].Username)
}

func TestFindByUUIDs_Failure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	client := setupTestClient(server)

	result, err := client.FindByUUIDs(context.Background(), []string{"uuid1", "uuid2"})

	assert.Error(t, err)
	assert.Nil(t, result)
}

func TestFindByUUIDs_EmptyResult(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/users/by-uuids", r.URL.Path)
		assert.Equal(t, http.MethodGet, r.Method)

		resp := struct {
			Msg  string        `json:"msg"`
			Data []*types.User `json:"data"`
		}{
			Data: []*types.User{},
		}
		err := json.NewEncoder(w).Encode(resp)
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := setupTestClient(server)

	result, err := client.FindByUUIDs(context.Background(), []string{"uuid1"})

	assert.NoError(t, err)
	assert.NotNil(t, result)
	assert.Len(t, result, 0)
}

func TestFindByUUIDs_FiltersInvalidUsers(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/users/by-uuids", r.URL.Path)
		assert.Equal(t, http.MethodGet, r.Method)

		resp := struct {
			Msg  string        `json:"msg"`
			Data []*types.User `json:"data"`
		}{
			Data: []*types.User{
				{UUID: "uuid1", Username: "user1"},
				{UUID: "", Username: "user2"}, // Empty UUID should be filtered
				{UUID: "uuid3", Username: "user3"},
				nil, // Nil user should be filtered
			},
		}
		err := json.NewEncoder(w).Encode(resp)
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := setupTestClient(server)

	result, err := client.FindByUUIDs(context.Background(), []string{"uuid1", "uuid2", "uuid3"})

	assert.NoError(t, err)
	assert.NotNil(t, result)
	assert.Len(t, result, 2) // Only uuid1 and uuid3 should be in the result
	assert.Equal(t, "user1", result["uuid1"].Username)
	assert.Equal(t, "user3", result["uuid3"].Username)
	assert.Nil(t, result["uuid2"]) // uuid2 should not be in result
}

func TestGetUserUUIDs_Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/user/user_uuids", r.URL.Path)
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "10", r.URL.Query().Get("per"))
		assert.Equal(t, "1", r.URL.Query().Get("page"))

		resp := struct {
			Data struct {
				UserUUIDs []string `json:"data"`
				Total     int      `json:"total"`
			} `json:"data"`
		}{
			Data: struct {
				UserUUIDs []string `json:"data"`
				Total     int      `json:"total"`
			}{
				UserUUIDs: []string{"uuid1", "uuid2", "uuid3"},
				Total:     100,
			},
		}
		err := json.NewEncoder(w).Encode(resp)
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := setupTestClient(server)

	uuids, total, err := client.GetUserUUIDs(context.Background(), 10, 1)

	assert.NoError(t, err)
	assert.Len(t, uuids, 3)
	assert.Equal(t, 100, total)
	assert.Contains(t, uuids, "uuid1")
}

func TestGetAdminUserUUIDs(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "/api/v1/user/admin_uuids", r.URL.Path)
			assert.Equal(t, http.MethodGet, r.Method)
			err := json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"data":  []string{"admin-uuid", "super-user-uuid"},
					"total": 2,
				},
			})
			assert.NoError(t, err)
		}))
		defer server.Close()

		client := setupTestClient(server)
		uuids, total, err := client.GetAdminUserUUIDs(context.Background())

		assert.NoError(t, err)
		assert.Equal(t, []string{"admin-uuid", "super-user-uuid"}, uuids)
		assert.Equal(t, 2, total)
	})

	t.Run("remote error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "user service unavailable", http.StatusInternalServerError)
		}))
		defer server.Close()

		client := setupTestClient(server)
		uuids, total, err := client.GetAdminUserUUIDs(context.Background())

		assert.Error(t, err)
		assert.Nil(t, uuids)
		assert.Zero(t, total)
	})
}

func TestGetAdminEmails(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "/api/v1/user/admin_emails", r.URL.Path)
			assert.Equal(t, http.MethodGet, r.Method)
			err := json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"data":  []string{"admin@example.com", "super-user@example.com"},
					"total": 2,
				},
			})
			assert.NoError(t, err)
		}))
		defer server.Close()

		client := setupTestClient(server)
		emails, total, err := client.GetAdminEmails(context.Background())

		assert.NoError(t, err)
		assert.Equal(t, []string{"admin@example.com", "super-user@example.com"}, emails)
		assert.Equal(t, 2, total)
	})

	t.Run("remote error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "user service unavailable", http.StatusInternalServerError)
		}))
		defer server.Close()

		client := setupTestClient(server)
		emails, total, err := client.GetAdminEmails(context.Background())

		assert.Error(t, err)
		assert.Nil(t, emails)
		assert.Zero(t, total)
	})
}

func TestGetEmails_Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/internal/user/emails", r.URL.Path)
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "20", r.URL.Query().Get("per"))
		assert.Equal(t, "1", r.URL.Query().Get("page"))

		resp := struct {
			Msg   string   `json:"msg"`
			Data  []string `json:"data"`
			Total int      `json:"total"`
		}{
			Data:  []string{"test1@example.com", "test2@example.com"},
			Total: 50,
		}
		err := json.NewEncoder(w).Encode(resp)
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := setupTestClient(server)

	emails, total, err := client.GetEmails(context.Background(), 20, 1)

	assert.NoError(t, err)
	assert.Len(t, emails, 2)
	assert.Equal(t, 50, total)
	assert.Contains(t, emails, "test1@example.com")
}

func TestGetAPIKeyQuotas_Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/internal/token/quotas", r.URL.Path)
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Empty(t, r.URL.RawQuery)

		var req types.GetTokenQuotasReq
		err := json.NewDecoder(r.Body).Decode(&req)
		assert.NoError(t, err)
		assert.Equal(t, "test-key-name", req.Token)

		resp := struct {
			Msg  string                             `json:"msg"`
			Data []database.AccountAccessTokenQuota `json:"data"`
		}{
			Data: []database.AccountAccessTokenQuota{
				{QuotaType: types.AccountingQuotaTypeMonthly, ValueType: types.AccountingQuotaValueTypeFee, Usage: 50, Quota: 100},
				{QuotaType: types.AccountingQuotaTotal, ValueType: types.AccountingQuotaValueTypeFee, Usage: 200, Quota: 1000},
			},
		}
		err = json.NewEncoder(w).Encode(resp)
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := setupTestClient(server)

	quotas, err := client.GetTokenQuotas(context.Background(), "test-key-name")

	assert.NoError(t, err)
	assert.NotNil(t, quotas)
	assert.Len(t, quotas, 2)
	assert.Equal(t, types.AccountingQuotaTypeMonthly, quotas[0].QuotaType)
	assert.Equal(t, types.AccountingQuotaValueTypeFee, quotas[0].ValueType)
	assert.Equal(t, float64(50), quotas[0].Usage)
	assert.Equal(t, float64(100), quotas[0].Quota)
	assert.Equal(t, types.AccountingQuotaTotal, quotas[1].QuotaType)
	assert.Equal(t, types.AccountingQuotaValueTypeFee, quotas[1].ValueType)
	assert.Equal(t, float64(200), quotas[1].Usage)
	assert.Equal(t, float64(1000), quotas[1].Quota)
}

func TestGetAPIKeyQuotas_Failure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	client := setupTestClient(server)

	quotas, err := client.GetTokenQuotas(context.Background(), "test-key-name")

	assert.Error(t, err)
	assert.Nil(t, quotas)
}

func TestGetAPIKeyQuotas_EmptyResult(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/internal/token/quotas", r.URL.Path)
		assert.Equal(t, http.MethodPost, r.Method)

		var req types.GetTokenQuotasReq
		err := json.NewDecoder(r.Body).Decode(&req)
		assert.NoError(t, err)
		assert.Equal(t, "test-key", req.Token)

		resp := struct {
			Msg  string                             `json:"msg"`
			Data []database.AccountAccessTokenQuota `json:"data"`
		}{
			Data: []database.AccountAccessTokenQuota{},
		}
		err = json.NewEncoder(w).Encode(resp)
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := setupTestClient(server)

	quotas, err := client.GetTokenQuotas(context.Background(), "test-key")

	assert.NoError(t, err)
	assert.NotNil(t, quotas)
	assert.Len(t, quotas, 0)
}

func TestGetPlaygroundBuiltinKey(t *testing.T) {
	t.Run("returns the raw key from the internal endpoint", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "/api/v1/internal/playground/builtin-key", r.URL.Path)
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Equal(t, "alice", r.URL.Query().Get("current_user"))
			assert.Equal(t, "user-uuid", r.URL.Query().Get("current_user_uuid"))
			assert.Equal(t, "organization", r.URL.Query().Get("namespace_type"))
			assert.Equal(t, "org-uuid", r.URL.Query().Get("namespace_uuid"))
			_ = json.NewEncoder(w).Encode(httpbase.R{
				Data: &types.CheckAccessTokenResp{Token: "gk_playground"},
			})
		}))
		defer server.Close()

		key, err := setupTestClient(server).GetPlaygroundBuiltinKey(
			context.Background(), "alice", "user-uuid", "organization", "org-uuid")
		require.NoError(t, err)
		assert.Equal(t, "gk_playground", key)
	})

	t.Run("maps a forbidden response to the forbidden sentinel", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
		}))
		defer server.Close()

		_, err := setupTestClient(server).GetPlaygroundBuiltinKey(
			context.Background(), "alice", "user-uuid", "organization", "org-uuid")
		require.ErrorIs(t, err, errorx.ErrForbidden)
	})

	t.Run("maps other failures to a remote service error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer server.Close()

		_, err := setupTestClient(server).GetPlaygroundBuiltinKey(
			context.Background(), "alice", "user-uuid", "user", "")
		require.Error(t, err)
		require.False(t, errors.Is(err, errorx.ErrForbidden))
	})
}

func TestUserSvcHttpClient_RollingUpgradeFallback(t *testing.T) {
	const apiKey = "internal-api-key"
	const authHeader = "Bearer " + apiKey

	type endpointCase struct {
		name           string
		postPath       string
		legacyPath     string
		legacyRawQuery string
		call           func(t *testing.T, client *UserSvcHttpClient) error
		writeOK        func(w http.ResponseWriter)
	}

	cases := []endpointCase{
		{
			name:       "VerifyByAccessToken",
			postPath:   "/api/v1/internal/token/verify",
			legacyPath: "/api/v1/token/tok-secret",
			call: func(t *testing.T, client *UserSvcHttpClient) error {
				res, err := client.VerifyByAccessToken(context.Background(), "tok-secret")
				if err != nil {
					return err
				}
				require.NotNil(t, res)
				assert.Equal(t, "u-1", res.UserUUID)
				assert.Equal(t, "alice", res.Username)
				return nil
			},
			writeOK: func(w http.ResponseWriter) {
				_ = json.NewEncoder(w).Encode(httpbase.R{
					Data: &types.CheckAccessTokenResp{UserUUID: "u-1", Username: "alice"},
				})
			},
		},
		{
			name:           "VerifyByAccessTokenWithQuotas",
			postPath:       "/api/v1/internal/token/verify",
			legacyPath:     "/api/v1/token/tok-secret",
			legacyRawQuery: "include_quotas=true",
			call: func(t *testing.T, client *UserSvcHttpClient) error {
				res, err := client.VerifyByAccessTokenWithQuotas(context.Background(), "tok-secret")
				if err != nil {
					return err
				}
				require.NotNil(t, res)
				assert.Equal(t, "u-1", res.UserUUID)
				assert.True(t, res.QuotasLoaded)
				return nil
			},
			writeOK: func(w http.ResponseWriter) {
				_ = json.NewEncoder(w).Encode(httpbase.R{
					Data: &types.CheckAccessTokenResp{UserUUID: "u-1", Username: "alice", QuotasLoaded: true},
				})
			},
		},
		{
			name:       "VerifyByJWT",
			postPath:   "/api/v1/internal/jwt/verify",
			legacyPath: "/api/v1/jwt/hdr.pay.sig",
			call: func(t *testing.T, client *UserSvcHttpClient) error {
				user, err := client.VerifyByJWT(context.Background(), "hdr.pay.sig")
				if err != nil {
					return err
				}
				require.NotNil(t, user)
				assert.Equal(t, "u-jwt", user.UUID)
				assert.Equal(t, "bob", user.Username)
				return nil
			},
			writeOK: func(w http.ResponseWriter) {
				_ = json.NewEncoder(w).Encode(httpbase.R{
					Data: &types.User{UUID: "u-jwt", Username: "bob"},
				})
			},
		},
		{
			name:       "GetTokenQuotas",
			postPath:   "/api/v1/internal/token/quotas",
			legacyPath: "/api/v1/token/gk_secret/quotas",
			call: func(t *testing.T, client *UserSvcHttpClient) error {
				quotas, err := client.GetTokenQuotas(context.Background(), "gk_secret")
				if err != nil {
					return err
				}
				require.Len(t, quotas, 1)
				assert.Equal(t, float64(100), quotas[0].Quota)
				return nil
			},
			writeOK: func(w http.ResponseWriter) {
				_ = json.NewEncoder(w).Encode(struct {
					Msg  string                             `json:"msg"`
					Data []database.AccountAccessTokenQuota `json:"data"`
				}{
					Data: []database.AccountAccessTokenQuota{
						{QuotaType: types.AccountingQuotaTypeMonthly, ValueType: types.AccountingQuotaValueTypeFee, Quota: 100},
					},
				})
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name+"/new_server_uses_POST_only", func(t *testing.T) {
			var calls []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, r.Method+" "+r.URL.RequestURI())
				assert.Equal(t, authHeader, r.Header.Get("Authorization"))
				if r.Method == http.MethodPost && r.URL.Path == tc.postPath {
					tc.writeOK(w)
					return
				}
				t.Errorf("unexpected request: %s %s", r.Method, r.URL.RequestURI())
				w.WriteHeader(http.StatusInternalServerError)
			}))
			defer server.Close()

			client := setupTestClient(server, AuthWithApiKey(apiKey))
			require.NoError(t, tc.call(t, client))
			require.Equal(t, []string{http.MethodPost + " " + tc.postPath}, calls)
		})

		t.Run(tc.name+"/default_disabled_no_fallback_on_unrouted_404", func(t *testing.T) {
			t.Setenv(EnvAllowLegacyTokenGetFallback, "")
			var calls []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, r.Method+" "+r.URL.RequestURI())
				assert.Equal(t, authHeader, r.Header.Get("Authorization"))
				if r.Method == http.MethodGet {
					t.Errorf("must not fall back to GET when %s is unset", EnvAllowLegacyTokenGetFallback)
				}
				w.Header().Set("Content-Type", "text/plain")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte("404 page not found"))
			}))
			defer server.Close()

			client := setupTestClient(server, AuthWithApiKey(apiKey))
			err := tc.call(t, client)
			require.Error(t, err)
			require.Equal(t, []string{http.MethodPost + " " + tc.postPath}, calls)
		})

		t.Run(tc.name+"/opt_in_old_server_gin_unrouted_404_falls_back_to_authenticated_GET", func(t *testing.T) {
			t.Setenv(EnvAllowLegacyTokenGetFallback, "true")
			var calls []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, r.Method+" "+r.URL.RequestURI())
				assert.Equal(t, authHeader, r.Header.Get("Authorization"))
				if r.Method == http.MethodPost && r.URL.Path == tc.postPath {
					w.Header().Set("Content-Type", "text/plain; charset=utf-8")
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte("404 page not found"))
					return
				}
				if r.Method == http.MethodGet && r.URL.Path == tc.legacyPath && r.URL.RawQuery == tc.legacyRawQuery {
					tc.writeOK(w)
					return
				}
				t.Errorf("unexpected request: %s %s", r.Method, r.URL.RequestURI())
				w.WriteHeader(http.StatusInternalServerError)
			}))
			defer server.Close()

			client := setupTestClient(server, AuthWithApiKey(apiKey))
			require.NoError(t, tc.call(t, client))
			expectedLegacy := tc.legacyPath
			if tc.legacyRawQuery != "" {
				expectedLegacy += "?" + tc.legacyRawQuery
			}
			require.Equal(t, []string{
				http.MethodPost + " " + tc.postPath,
				http.MethodGet + " " + expectedLegacy,
			}, calls)
		})

		for _, nonFallbackStatus := range []int{
			http.StatusBadRequest,
			http.StatusUnauthorized,
			http.StatusForbidden,
			http.StatusMethodNotAllowed,
			http.StatusTooManyRequests,
			http.StatusInternalServerError,
			http.StatusServiceUnavailable,
		} {
			t.Run(tc.name+"/opt_in_no_fallback_on_"+http.StatusText(nonFallbackStatus), func(t *testing.T) {
				t.Setenv(EnvAllowLegacyTokenGetFallback, "true")
				var calls []string
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls = append(calls, r.Method+" "+r.URL.RequestURI())
					assert.Equal(t, authHeader, r.Header.Get("Authorization"))
					if r.Method == http.MethodGet {
						t.Errorf("must not fall back to GET on HTTP %d", nonFallbackStatus)
					}
					w.WriteHeader(nonFallbackStatus)
				}))
				defer server.Close()

				client := setupTestClient(server, AuthWithApiKey(apiKey))
				err := tc.call(t, client)
				require.Error(t, err)
				require.Equal(t, []string{http.MethodPost + " " + tc.postPath}, calls)
			})
		}
	}

	anomalous404s := []struct {
		name        string
		contentType string
		body        string
		expectNF    bool
	}{
		{
			name:        "business_err_not_found_json",
			contentType: "application/json; charset=utf-8",
			body:        `{"msg":"not found"}`,
			expectNF:    true,
		},
		{
			name:        "changed_business_message_json",
			contentType: "application/json; charset=utf-8",
			body:        `{"msg":"token record missing"}`,
		},
		{
			name:        "truncated_json_body",
			contentType: "application/json; charset=utf-8",
			body:        `{"msg":"not`,
		},
		{
			name:        "proxy_html_error_page",
			contentType: "text/html; charset=utf-8",
			body:        `<html><body>404 Not Found - nginx</body></html>`,
		},
		{
			name:        "empty_404_body",
			contentType: "text/plain",
			body:        ``,
		},
		{
			name:        "wrong_content_type_with_gin_text",
			contentType: "text/html",
			body:        `404 page not found`,
		},
		{
			name:        "malformed_text_plain_media_type_param",
			contentType: "text/plain; charset=",
			body:        `404 page not found`,
		},
		{
			name:        "malformed_semicolon_text_plain_param",
			contentType: "text/plain; ;",
			body:        `404 page not found`,
		},
		{
			name:        "unexpected_charset_text_plain_param",
			contentType: "text/plain; charset=iso-8859-1",
			body:        `404 page not found`,
		},
	}

	for _, tc := range anomalous404s {
		t.Run("VerifyByAccessToken/opt_in_no_fallback_on_"+tc.name, func(t *testing.T) {
			t.Setenv(EnvAllowLegacyTokenGetFallback, "true")
			var calls []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, r.Method+" "+r.URL.RequestURI())
				assert.Equal(t, authHeader, r.Header.Get("Authorization"))
				if r.Method == http.MethodGet {
					t.Errorf("must not fall back to GET on anomalous 404 (%s)", tc.name)
				}
				if tc.contentType != "" {
					w.Header().Set("Content-Type", tc.contentType)
				}
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			client := setupTestClient(server, AuthWithApiKey(apiKey))
			res, err := client.VerifyByAccessToken(context.Background(), "unknown-tok")
			require.Error(t, err)
			require.Nil(t, res)
			if tc.expectNF {
				require.ErrorIs(t, err, errorx.ErrNotFound)
			} else {
				require.False(t, errors.Is(err, errorx.ErrNotFound))
			}
			require.Equal(t, []string{http.MethodPost + " /api/v1/internal/token/verify"}, calls)
		})
	}

	for _, multiCT := range []struct {
		name   string
		values []string
	}{
		{name: "conflicting_content_type_headers", values: []string{"text/plain; charset=utf-8", "application/json"}},
		{name: "duplicate_text_plain_headers", values: []string{"text/plain; charset=utf-8", "text/plain; charset=utf-8"}},
	} {
		t.Run("VerifyByAccessToken/opt_in_no_fallback_on_"+multiCT.name, func(t *testing.T) {
			t.Setenv(EnvAllowLegacyTokenGetFallback, "true")
			var calls []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, r.Method+" "+r.URL.RequestURI())
				assert.Equal(t, authHeader, r.Header.Get("Authorization"))
				if r.Method == http.MethodGet {
					t.Errorf("must not fall back to GET on %s", multiCT.name)
				}
				for _, v := range multiCT.values {
					w.Header().Add("Content-Type", v)
				}
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte("404 page not found"))
			}))
			defer server.Close()

			client := setupTestClient(server, AuthWithApiKey(apiKey))
			res, err := client.VerifyByAccessToken(context.Background(), "unknown-tok")
			require.Error(t, err)
			require.Nil(t, res)
			require.False(t, errors.Is(err, errorx.ErrNotFound))
			require.Equal(t, []string{http.MethodPost + " /api/v1/internal/token/verify"}, calls)
		})
	}

	t.Run("disables_redirects_for_credential_verification_endpoints", func(t *testing.T) {
		t.Setenv(EnvAllowLegacyTokenGetFallback, "true")
		redirectTargetHit := false
		trapServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			redirectTargetHit = true
			t.Errorf("redirect target must never receive credential request: %s %s", r.Method, r.URL.RequestURI())
			w.WriteHeader(http.StatusOK)
		}))
		defer trapServer.Close()

		for _, status := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
			t.Run(http.StatusText(status), func(t *testing.T) {
				redirectHits := 0
				redirectServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					redirectHits++
					w.Header().Set("Location", trapServer.URL+"/steal")
					w.WriteHeader(status)
				}))
				defer redirectServer.Close()

				client := NewUserSvcHttpClient(redirectServer.URL, AuthWithApiKey(apiKey)).(*UserSvcHttpClient)
				// TestMain activates httpmock on http.DefaultTransport; use the httptest server transport
				// while preserving the CheckRedirect policy configured by NewUserSvcHttpClient.
				client.hc.hc.Transport = redirectServer.Client().Transport

				_, err := client.VerifyByAccessToken(context.Background(), "tok-secret")
				require.Error(t, err)
				require.NotContains(t, err.Error(), "no responder found")
				_, err = client.VerifyByAccessTokenWithQuotas(context.Background(), "tok-secret")
				require.Error(t, err)
				require.NotContains(t, err.Error(), "no responder found")
				_, err = client.VerifyByJWT(context.Background(), "hdr.pay.sig")
				require.Error(t, err)
				require.NotContains(t, err.Error(), "no responder found")
				_, err = client.GetTokenQuotas(context.Background(), "gk_secret")
				require.Error(t, err)
				require.NotContains(t, err.Error(), "no responder found")
				require.Equal(t, 4, redirectHits)
				require.False(t, redirectTargetHit)
			})
		}
	})
}
