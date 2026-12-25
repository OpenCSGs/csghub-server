package database_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
)

// TestAgentConfigStore_Get checks lookup predicates, JSON mapping, and empty/error results.
func TestAgentConfigStore_Get(t *testing.T) {
	t.Parallel()
	for _, outcome := range []string{"found", "empty", "error"} {
		t.Run(outcome, func(t *testing.T) {
			db, mock := newMockStoreDB(t)
			store := database.NewAgentConfigStoreWithDB(db)
			query := mock.ExpectQuery(mockSQLPattern("SELECT", `FROM "agent_configs" AS "agent_config" WHERE (name = 'assistant')`))
			rows := sqlmock.NewRows([]string{"id", "name", "config"})
			if outcome == "error" {
				query.WillReturnError(errors.New("lookup failed"))
			} else {
				if outcome == "found" {
					rows.AddRow(42, "assistant", `{"enabled":true}`)
				}
				query.WillReturnRows(rows)
			}
			got, err := store.GetByName(context.Background(), "assistant")
			if outcome == "error" {
				require.Error(t, err)
				require.Nil(t, got)
				return
			}
			require.NoError(t, err)
			if outcome == "empty" {
				require.Nil(t, got)
				return
			}
			require.Equal(t, int64(42), got.ID)
			require.Equal(t, "assistant", got.Name)
			require.Equal(t, true, got.Config["enabled"])
		})
	}
}

// TestAgentConfigStore_GetByID checks lookup predicates, JSON mapping, and empty/error results.
func TestAgentConfigStore_GetByID(t *testing.T) {
	t.Parallel()
	for _, outcome := range []string{"found", "empty", "error"} {
		t.Run(outcome, func(t *testing.T) {
			db, mock := newMockStoreDB(t)
			store := database.NewAgentConfigStoreWithDB(db)
			query := mock.ExpectQuery(mockSQLPattern("SELECT", `FROM "agent_configs" AS "agent_config" WHERE ("agent_config"."id" = 42)`))
			rows := sqlmock.NewRows([]string{"id", "name", "config"})
			if outcome == "error" {
				query.WillReturnError(errors.New("lookup failed"))
			} else {
				if outcome == "found" {
					rows.AddRow(42, "assistant", `{"enabled":true}`)
				}
				query.WillReturnRows(rows)
			}
			got, err := store.GetByID(context.Background(), 42)
			if outcome == "error" {
				require.Error(t, err)
				require.Nil(t, got)
				return
			}
			require.NoError(t, err)
			if outcome == "empty" {
				require.Nil(t, got)
				return
			}
			require.Equal(t, int64(42), got.ID)
			require.Equal(t, "assistant", got.Name)
			require.Equal(t, true, got.Config["enabled"])
		})
	}
}

// TestAgentConfigStore_Create checks JSON serialization and generated columns.
func TestAgentConfigStore_Create(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewAgentConfigStoreWithDB(db)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mock.ExpectQuery(mockSQLPattern(
		`INSERT INTO "agent_configs"`,
		`VALUES (DEFAULT, 'assistant', '{"enabled":true}'`,
		`RETURNING "id", "created_at", "updated_at"`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).AddRow(42, now, now))
	input := &database.AgentConfig{Name: "assistant", Config: map[string]any{"enabled": true}}
	require.NoError(t, store.Create(context.Background(), input))
	require.Equal(t, int64(42), input.ID)
	require.Equal(t, now, input.CreatedAt)
}

// TestAgentConfigStore_Update checks updated values, ID scope, and affected-row validation.
func TestAgentConfigStore_Update(t *testing.T) {
	t.Parallel()
	for _, affected := range []int64{1, 0} {
		t.Run(fmt.Sprint(affected), func(t *testing.T) {
			db, mock := newMockStoreDB(t)
			store := database.NewAgentConfigStoreWithDB(db)
			mock.ExpectExec(mockSQLPattern(
				`UPDATE "agent_configs" AS "agent_config" SET`,
				`"name" = 'assistant'`,
				`"config" = '{"enabled":false}'`,
				`WHERE (id = 42)`,
			)).
				WillReturnResult(sqlmock.NewResult(0, affected))
			err := store.Update(context.Background(), &database.AgentConfig{ID: 42, Name: "assistant", Config: map[string]any{"enabled": false}})
			if affected == 0 {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// TestAgentConfigStore_GetConfigValue checks present keys, missing keys, and missing configuration.
func TestAgentConfigStore_GetConfigValue(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, key        string
		found, wantError bool
	}{
		{"present", "enabled", true, false}, {"missing key", "unknown", true, true}, {"missing config", "enabled", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := newMockStoreDB(t)
			store := database.NewAgentConfigStoreWithDB(db)
			rows := sqlmock.NewRows([]string{"id", "config"})
			if tc.found {
				rows.AddRow(42, `{"enabled":true}`)
			}
			mock.ExpectQuery(mockSQLPattern("SELECT", `FROM "agent_configs" AS "agent_config" WHERE (name = 'assistant')`)).WillReturnRows(rows)
			value, err := store.GetConfigValue(context.Background(), "assistant", tc.key)
			if tc.wantError {
				require.Error(t, err)
				require.Nil(t, value)
				return
			}
			require.NoError(t, err)
			require.Equal(t, true, value)
		})
	}
}

// TestAgentConfigStore_CRUD checks write and delete failures without a database.
func TestAgentConfigStore_CRUD(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewAgentConfigStoreWithDB(db)
	failure := errors.New("write failed")
	mock.ExpectQuery(mockSQLPattern(
		`INSERT INTO "agent_configs"`,
		`VALUES (DEFAULT, 'assistant'`,
		`RETURNING "id", "created_at", "updated_at"`,
	)).
		WillReturnError(failure)
	require.ErrorIs(t, store.Create(context.Background(), &database.AgentConfig{Name: "assistant", Config: map[string]any{}}), failure)
	mock.ExpectExec(mockSQLPattern(`DELETE FROM "agent_configs" AS "agent_config" WHERE (id = 42)`)).WillReturnError(failure)
	require.Error(t, store.Delete(context.Background(), 42))
}

// TestAgentConfigStore_ComplexConfigStructure checks nested JSON values are decoded without type loss.
func TestAgentConfigStore_ComplexConfigStructure(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewAgentConfigStoreWithDB(db)
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		`FROM "agent_configs" AS "agent_config" WHERE (name = 'assistant')`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "config"}).AddRow(42, `{"models":[{"name":"chat","enabled":true,"limits":{"tokens":4096}}],"timeout":1.5,"optional":null}`))
	got, err := store.GetByName(context.Background(), "assistant")
	require.NoError(t, err)
	require.Equal(t, map[string]any{"models": []any{map[string]any{"name": "chat", "enabled": true, "limits": map[string]any{"tokens": float64(4096)}}}, "timeout": 1.5, "optional": nil}, got.Config)
}

// TestAgentConfigStore_List checks ordering and list mapping.
func TestAgentConfigStore_List(t *testing.T) {
	t.Parallel()
	db, mock := newMockStoreDB(t)
	store := database.NewAgentConfigStoreWithDB(db)
	mock.ExpectQuery(mockSQLPattern(
		"SELECT",
		`FROM "agent_configs" AS "agent_config" ORDER BY "updated_at" DESC`,
	)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "config"}).AddRow(2, "latest", `{"v":2}`).AddRow(1, "older", `{"v":1}`))
	got, err := store.List(context.Background())
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, "latest", got[0].Name)
	require.Equal(t, float64(1), got[1].Config["v"])
}

// TestAgentConfigStore_Delete checks ID scope and missing-row rejection.
func TestAgentConfigStore_Delete(t *testing.T) {
	t.Parallel()
	for _, affected := range []int64{1, 0} {
		t.Run(fmt.Sprint(affected), func(t *testing.T) {
			db, mock := newMockStoreDB(t)
			store := database.NewAgentConfigStoreWithDB(db)
			mock.ExpectExec(mockSQLPattern(`DELETE FROM "agent_configs" AS "agent_config" WHERE (id = 42)`)).WillReturnResult(sqlmock.NewResult(0, affected))
			err := store.Delete(context.Background(), 42)
			if affected == 0 {
				require.ErrorContains(t, err, "affected 0")
			} else {
				require.NoError(t, err)
			}
		})
	}
}
