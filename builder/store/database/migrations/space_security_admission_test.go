package migrations

import (
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestSpaceSecurityAdmissionMigration(t *testing.T) {
	db, mock := newMigrationMockDB(t)
	mock.ExpectBegin()
	for _, name := range []string{"security_scan_run_policies", "space_deploy_releases", "space_security_admission_audits"} {
		mock.ExpectExec("CREATE TABLE ." + name + ".").WillReturnResult(sqlmock.NewResult(0, 0))
	}
	for _, name := range []string{"idx_space_policy_version", "idx_space_release_deploy", "idx_space_admission_repo"} {
		mock.ExpectExec("CREATE INDEX ." + name + ".").WillReturnResult(sqlmock.NewResult(0, 0))
	}
	mock.ExpectCommit()
	require.NoError(t, createSpaceSecurityAdmission(t.Context(), db))
	mock.ExpectBegin()
	for _, name := range []string{"space_security_admission_audits", "space_deploy_releases", "security_scan_run_policies"} {
		mock.ExpectExec("DROP TABLE IF EXISTS ." + name + ".").WillReturnResult(sqlmock.NewResult(0, 0))
	}
	mock.ExpectCommit()
	require.NoError(t, dropSpaceSecurityAdmission(t.Context(), db))
	require.NoError(t, mock.ExpectationsWereMet())
}
