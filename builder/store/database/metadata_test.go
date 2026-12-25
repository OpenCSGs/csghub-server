package database_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

// TestMetadata_FindByRepoID checks repository joins and nested field mapping.
func TestMetadata_FindByRepoID(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	db.BunDB.RegisterModel((*database.RepositoryTag)(nil))
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		`FROM "metadata" LEFT JOIN "repositories" AS "repository" ON ("repository"."id" = "metadata"."repository_id")`,
		`WHERE (repository_id=7)`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "repository_id", "model_params", "tensor_type", "repository__id", "repository__path", "repository__private"}).AddRow(3, 7, 3.12, "fp16", 7, "foo/bar", true))
	got, err := database.NewMetadataStoreWithDB(db).FindByRepoID(context.Background(), 7)
	require.NoError(t, err)
	require.Equal(t, int64(7), got.RepositoryID)
	require.InDelta(t, 3.12, got.ModelParams, 0.001)
	require.Equal(t, "fp16", got.TensorType)
	require.NotNil(t, got.Repository)
	require.Equal(t, "foo/bar", got.Repository.Path)
	require.True(t, got.Repository.Private)
}

// TestMetadata_UpdatePDRecommendation checks replacement JSON fields and repository-scoped updates.
func TestMetadata_UpdatePDRecommendation(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewMetadataStoreWithDB(db)
	for _, tp := range []int{8, 4} {
		rec := &types.PDRecommendation{ModelName: "foo/bar", TotalParamsB: 235, Prefill: types.PDRoleConfig{TP: tp, TotalVRAMGB: 460}, Decode: types.PDRoleConfig{TP: tp}}
		mock.ExpectExec(mockSQLPattern(
			`UPDATE "metadata" AS "metadata" SET pd_recommendation = '{"model_name":"foo/bar","total_params_b":235`,
			fmt.Sprintf(`"prefill":{"tp":%d`, tp),
			`"total_vram_gb":460}`,
			fmt.Sprintf(`"decode":{"tp":%d`, tp),
			`WHERE (repository_id = 7)`,
		)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		require.NoError(t, store.UpdatePDRecommendation(context.Background(), 7, rec))
	}
	mock.ExpectExec(mockSQLPattern(`UPDATE "metadata" AS "metadata" SET pd_recommendation = NULL WHERE (repository_id = 7)`)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, store.UpdatePDRecommendation(context.Background(), 7, nil))
}

// TestMetadata_UpdateModelArchType checks both architecture values and database error propagation.
func TestMetadata_UpdateModelArchType(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewMetadataStoreWithDB(db)
	for _, arch := range []types.ModelArchType{types.ModelArchTypeMoE, types.ModelArchTypeDense} {
		mock.ExpectExec(mockSQLPattern(`UPDATE "metadata" AS "metadata" SET model_arch_type = '` + string(arch) + `' WHERE (repository_id = 7)`)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		require.NoError(t, store.UpdateModelArchType(context.Background(), 7, arch))
	}
	failure := errors.New("update failed")
	mock.ExpectExec(mockSQLPattern(`UPDATE "metadata" AS "metadata" SET model_arch_type = 'dense' WHERE (repository_id = 7)`)).WillReturnError(failure)
	require.ErrorIs(t, store.UpdateModelArchType(context.Background(), 7, types.ModelArchTypeDense), failure)
}

// TestMetadata_FindByRepoIDs_ToleratesMalformedQuantizations checks that legacy
// non-array jsonb values do not fail the batch metadata query used by the
// local model filter.
func TestMetadata_FindByRepoIDs_ToleratesMalformedQuantizations(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	mock.ExpectQuery(mockSQLPattern(
		`SELECT`,
		`FROM "metadata"`,
		`WHERE (repository_id IN (1, 2, 3))`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "repository_id", "quantizations"}).
			AddRow(1, 1, []byte(`[{"version":"Q4_K_M","type":"Q4_K_M","mini_gpu_memory_gb":5.2}]`)).
			AddRow(2, 2, []byte(`"abc"`)).
			AddRow(3, 3, []byte(`{"a":1}`)))

	rows, err := database.NewMetadataStoreWithDB(db).FindByRepoIDs(context.Background(), []int64{1, 2, 3})
	require.NoError(t, err)
	require.Len(t, rows, 3)
	require.Len(t, rows[0].Quantizations, 1)
	require.Equal(t, "Q4_K_M", rows[0].Quantizations[0].TYPE)
	require.Empty(t, rows[1].Quantizations)
	require.Empty(t, rows[2].Quantizations)
}
