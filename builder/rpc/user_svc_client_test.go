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

func setupTestClient(server *httptest.Server) *UserSvcHttpClient {
	return &UserSvcHttpClient{
		hc: &HttpClient{
			endpoint: server.URL,
			hc:       server.Client(),
			logger:   slog.New(slog.NewJSONHandler(os.Stdout, nil)),
		},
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
		assert.Equal(t, "/api/v1/token/test-token", r.URL.Path)
		assert.Equal(t, http.MethodGet, r.Method)

		resp := httpbase.R{
			Data: &types.CheckAccessTokenResp{UserUUID: "123", Username: "test-user"},
		}
		err := json.NewEncoder(w).Encode(resp)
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
		assert.Equal(t, "/api/v1/token/test-key-name/quotas", r.URL.Path)
		assert.Equal(t, http.MethodGet, r.Method)

		resp := struct {
			Msg  string                             `json:"msg"`
			Data []database.AccountAccessTokenQuota `json:"data"`
		}{
			Data: []database.AccountAccessTokenQuota{
				{QuotaType: types.AccountingQuotaTypeMonthly, ValueType: types.AccountingQuotaValueTypeFee, Usage: 50, Quota: 100},
				{QuotaType: types.AccountingQuotaTotal, ValueType: types.AccountingQuotaValueTypeFee, Usage: 200, Quota: 1000},
			},
		}
		err := json.NewEncoder(w).Encode(resp)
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
		assert.Equal(t, "/api/v1/token/test-key/quotas", r.URL.Path)
		assert.Equal(t, http.MethodGet, r.Method)

		resp := struct {
			Msg  string                             `json:"msg"`
			Data []database.AccountAccessTokenQuota `json:"data"`
		}{
			Data: []database.AccountAccessTokenQuota{},
		}
		err := json.NewEncoder(w).Encode(resp)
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
