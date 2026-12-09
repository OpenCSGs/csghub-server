package tests

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun/migrate"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/store/database/migrations"
)

// InitReasoningTestDB starts a disposable PostgreSQL for reasoning integration tests.
func InitReasoningTestDB(t *testing.T) *database.DB {
	t.Helper()
	ctx := context.Background()
	out, err := exec.CommandContext(ctx, "docker", "run", "-d", "-e", "POSTGRES_PASSWORD=postgres", "-e", "POSTGRES_DB=csghub_test", "-p", "127.0.0.1::5432", "opencsg-registry.cn-beijing.cr.aliyuncs.com/opencsghq/postgres:15.18").CombinedOutput()
	require.NoError(t, err, string(out))
	id := strings.TrimSpace(string(out))
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", id).Run() })
	out, err = exec.CommandContext(ctx, "docker", "port", id, "5432/tcp").CombinedOutput()
	require.NoError(t, err, string(out))
	_, port, err := net.SplitHostPort(strings.TrimSpace(string(out)))
	require.NoError(t, err)
	dsn := fmt.Sprintf("postgres://postgres:postgres@127.0.0.1:%s/csghub_test?sslmode=disable", port)
	var db *database.DB
	for deadline := time.Now().Add(120 * time.Second); time.Now().Before(deadline); time.Sleep(time.Second) {
		db, err = database.NewDB(ctx, database.DBConfig{Dialect: database.DialectPostgres, DSN: dsn})
		if err == nil {
			err = db.BunDB.PingContext(ctx)
			if err == nil {
				break
			}
			_ = db.Close()
		}
	}
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	migrator := migrate.NewMigrator(db.BunDB, migrations.Migrations)
	migrationCtx := migrations.WithDatabase(ctx, db)
	require.NoError(t, migrator.Init(migrationCtx))
	_, err = migrator.Migrate(migrationCtx)
	require.NoError(t, err)
	return db
}
