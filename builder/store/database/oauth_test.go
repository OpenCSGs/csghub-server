package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

func TestOAuthStore_CreateClientBindsExplicitIsActive(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)

	cases := []struct {
		name      string
		isActive  bool
		wantQuery string
	}{
		{
			name:      "explicit false binds FALSE instead of DEFAULT",
			isActive:  false,
			wantQuery: `INSERT INTO "oauth_clients".*VALUES \(.*, FALSE,`,
		},
		{
			name:      "explicit true binds TRUE",
			isActive:  true,
			wantQuery: `INSERT INTO "oauth_clients".*VALUES \(.*, TRUE,`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := newMockDatabase(t)
			store := database.NewOAuthStoreWithDB(db)

			mock.ExpectQuery(tc.wantQuery).
				WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))

			client := &database.OAuthClient{
				ClientID:      "csg_cid_test",
				Name:          "Test Client",
				ClientType:    types.OAuthClientTypePublic,
				RedirectURIs:  []string{"http://127.0.0.1/callback"},
				AllowedScopes: []string{"*"},
				IsActive:      tc.isActive,
			}
			client.CreatedAt = now
			client.UpdatedAt = now

			err := store.CreateClient(context.Background(), client)
			require.NoError(t, err)
			require.Equal(t, tc.isActive, client.IsActive)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
