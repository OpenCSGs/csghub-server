package database_test

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

func TestInferenceModelAccess(t *testing.T) {
	db, mock := newMockStoreDB(t)
	store := database.NewLLMConfigStoreWithDB(db, &config.Config{}).(interface {
		InferenceModelAccess(context.Context, int64, *types.GatewayWhitelistCaller) (map[int64]types.InferenceDeploymentAccess, error)
	})
	caller := &types.GatewayWhitelistCaller{NamespaceUUID: "ns"}
	query := `(?s)^SELECT u.id, u.enabled, u.metadata->'internal_model_info' AS info .*LEFT JOIN ai_gateway_upstreams u ON u.llm_config_id = llm_config.id AND u.source = 'csghub'.*g.namespace_uuid = 'ns'.*llm_config.id = 7.*llm_config.enabled.*access_policy <> 'whitelist' OR gw.id IS NOT NULL.*$`
	columns := []string{"id", "enabled", "info"}
	for _, tc := range []struct {
		name string
		rows *sqlmock.Rows
		want map[int64]types.InferenceDeploymentAccess
	}{
		{"denied", sqlmock.NewRows(columns), nil},
		{"external", sqlmock.NewRows(columns).AddRow(nil, nil, nil), map[int64]types.InferenceDeploymentAccess{}},
		{"missing metadata", sqlmock.NewRows(columns).AddRow(8, true, nil), nil},
		{
			name: "deployments",
			rows: sqlmock.NewRows(columns).
				AddRow(8, false, `{"owner_uuid":"a","secure_level":2}`).
				AddRow(9, true, `{"svc_type":3}`),
			want: map[int64]types.InferenceDeploymentAccess{
				8: {Enabled: false, Info: types.InternalModelInfo{OwnerUUID: "a", SecureLevel: 2}},
				9: {Enabled: true, Info: types.InternalModelInfo{SvcType: 3}},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock.ExpectQuery(query).WillReturnRows(tc.rows)
			got, err := store.InferenceModelAccess(context.Background(), 7, caller)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}
