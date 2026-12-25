package database_test

import (
	"context"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
	"testing"
	"testing/synctest"
	"time"
)

func TestStatSnapStore_AddAndGet(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesStatSnapshot)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ss := database.NewStatSnapStoreWithDB(db)

	snapshot := &database.StatSnapshot{
		TargetType:   types.StatTargetUser,
		DateType:     types.StatDateMonth,
		SnapshotDate: "2025-05-01",
		TrendData:    database.Trend{"1": 10, "2": 20},
		TotalCount:   30,
		NewCount:     5,
	}

	err := ss.Add(ctx, snapshot)
	require.NoError(t, err)

	req := types.StatSnapshotReq{
		TargetType:   snapshot.TargetType,
		DateType:     snapshot.DateType,
		SnapshotDate: snapshot.SnapshotDate,
	}
	got, err := ss.Get(ctx, req)
	require.NoError(t, err)
	require.Equal(t, snapshot.TotalCount, got.TotalCount)
	require.Equal(t, snapshot.NewCount, got.NewCount)
	require.Equal(t, snapshot.TrendData, got.TrendData)

	snapshot.TotalCount = 100
	snapshot.NewCount = 20
	snapshot.TrendData = database.Trend{"1": 50, "2": 50}

	err = ss.Add(ctx, snapshot)
	require.NoError(t, err)

	updateReq := types.StatSnapshotReq{
		TargetType:   snapshot.TargetType,
		DateType:     snapshot.DateType,
		SnapshotDate: snapshot.SnapshotDate,
	}

	updated, err := ss.Get(ctx, updateReq)
	require.NoError(t, err)
	require.Equal(t, 100, updated.TotalCount)
	require.Equal(t, 20, updated.NewCount)
	require.Equal(t, database.Trend{"1": 50, "2": 50}, updated.TrendData)
}

// TestStatSnapStore_QueryCumulativeCountByTime verifies ordered counts and hour bucket boundaries under a fixed clock.
func TestStatSnapStore_QueryCumulativeCountByTime(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		// Advance only this test's virtual clock; no wall-clock waiting is involved.
		time.Sleep(time.Until(time.Date(2026, time.November, 4, 17, 0, 0, 0, time.UTC)))
		type StatSnapshot struct {
			ID           int64                `bun:",pk,autoincrement" json:"id"`
			CreatedAt    time.Time            `bun:",nullzero,notnull,skipupdate,default:current_timestamp" json:"created_at"`
			UpdatedAt    time.Time            `bun:",nullzero,notnull,default:current_timestamp" json:"updated_at"`
			TargetType   types.StatTargetType `bun:",notnull" json:"target_type"`
			DateType     types.StatDateType   `bun:",notnull" json:"date_type"`
			SnapshotDate string               `bun:",notnull" json:"snapshot_date"`
			TotalCount   int                  `bun:",notnull" json:"total_count"`
			NewCount     int                  `bun:",notnull" json:"new_count"`
		}
		db := newFixtureStoreDB(t, sqlFixturesStatSnapshot)

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		now := time.Now().Truncate(time.Hour)

		users := []StatSnapshot{
			{TargetType: types.StatTargetUser, DateType: types.StatDateYear, SnapshotDate: "2025-05-01", TotalCount: 1, CreatedAt: now.Add(-2 * time.Hour), UpdatedAt: now.Add(-2 * time.Hour)},
			{TargetType: types.StatTargetUser, DateType: types.StatDateMonth, SnapshotDate: "2025-05-02", TotalCount: 1, CreatedAt: now.Add(-1 * time.Hour), UpdatedAt: now.Add(-1 * time.Hour)},
			{TargetType: types.StatTargetUser, DateType: types.StatDateWeek, SnapshotDate: "2025-05-03", TotalCount: 1, CreatedAt: now, UpdatedAt: now},
		}

		_, err := db.Operator.Core.NewInsert().Model(&users).Exec(ctx)
		require.NoError(t, err)

		ss := database.NewStatSnapStoreWithDB(db)

		points, err := ss.QueryCumulativeCountByTime(ctx, "stat_snapshots", "created_at", database.ByHour, 3)
		require.NoError(t, err)
		require.Len(t, points, 3)

		expectedCounts := []int{1, 2, 3} // 1 user at t-2h, 2 at t-1h, 3 at now
		for i, p := range points {
			require.Equal(t, expectedCounts[i], p.TotalCount, "unexpected count at point %d", i)
			wantPeriod := now.Add(time.Duration(i-1)*time.Hour - time.Second)
			require.True(t, wantPeriod.Equal(p.Period), "period %d: got %s, want %s", i, p.Period, wantPeriod)
		}
	})
}

// sqlFixturesStatSnapshot shares exact SQL and columns and decodes only the selected test.
var sqlFixturesStatSnapshot = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectStatSnapshots_f8b6fb5": `SELECT "stat_snapshot"."id", "stat_snapshot"."target_type", "stat_snapshot"."date_type", "stat_snapshot"."snapshot_date", "stat_snapshot"."trend_data", "stat_snapshot"."total_count", "stat_snapshot"."new_count", "stat_snapshot"."created_at", "stat_snapshot"."updated_at" FROM "stat_snapshots" AS "stat_snapshot" WHERE (target_type = 'users') AND (date_type = 'month') AND (snapshot_date = '2025-05-01') LIMIT 1`,
	},
	Tests: map[string]map[string]string{
		"TestStatSnapStore_AddAndGet": {
			"default": `[
{"sql":"INSERT INTO \"stat_snapshots\" AS \"stat_snapshot\" (\"id\", \"target_type\", \"date_type\", \"snapshot_date\", \"trend_data\", \"total_count\", \"new_count\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'users', 'month', '2025-05-01', '{\"1\":10,\"2\":20}', 30, 5, DEFAULT, DEFAULT) ON CONFLICT (snapshot_date, target_type, date_type) DO UPDATE SET trend_data = EXCLUDED.trend_data, total_count = EXCLUDED.total_count, new_count = EXCLUDED.new_count RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:18:46.999353Z"},{"time":"2026-11-04T17:18:46.999353Z"}]]},
{"columns":["id","target_type","date_type","snapshot_date","trend_data","total_count","new_count","created_at","updated_at"],"rows":[[1,"users","month","2025-05-01",{"text":"{\"1\": 10, \"2\": 20}"},30,5,{"time":"2026-11-04T17:18:46.999353Z"},{"time":"2026-11-04T17:18:46.999353Z"}]],"sql_ref":"selectStatSnapshots_f8b6fb5"},
{"sql":"INSERT INTO \"stat_snapshots\" AS \"stat_snapshot\" (\"id\", \"target_type\", \"date_type\", \"snapshot_date\", \"trend_data\", \"total_count\", \"new_count\", \"created_at\", \"updated_at\") VALUES (1, 'users', 'month', '2025-05-01', '{\"1\":50,\"2\":50}', 100, 20, '{{timestamp}}', '{{timestamp}}') ON CONFLICT (snapshot_date, target_type, date_type) DO UPDATE SET trend_data = EXCLUDED.trend_data, total_count = EXCLUDED.total_count, new_count = EXCLUDED.new_count","affected":1},
{"columns":["id","target_type","date_type","snapshot_date","trend_data","total_count","new_count","created_at","updated_at"],"rows":[[1,"users","month","2025-05-01",{"text":"{\"1\": 50, \"2\": 50}"},100,20,{"time":"2026-11-04T17:18:46.999353Z"},{"time":"2026-11-04T17:18:46.999353Z"}]],"sql_ref":"selectStatSnapshots_f8b6fb5"}
]`,
		},
		"TestStatSnapStore_QueryCumulativeCountByTime": {
			"default": `[
{"sql":"INSERT INTO \"stat_snapshots\" (\"id\", \"created_at\", \"updated_at\", \"target_type\", \"date_type\", \"snapshot_date\", \"total_count\", \"new_count\") VALUES (DEFAULT, '{{timestamp}}', '{{timestamp}}', 'users', 'year', '2025-05-01', 1, 0), (DEFAULT, '{{timestamp}}', '{{timestamp}}', 'users', 'month', '2025-05-02', 1, 0), (DEFAULT, '{{timestamp}}', '{{timestamp}}', 'users', 'week', '2025-05-03', 1, 0) RETURNING \"id\"","columns":["id"],"rows":[
  [2],
  [3],
  [4]
]},
{"sql":"WITH time_points AS ( SELECT generate_series( date_trunc('hour', now()) - interval '2 hour', date_trunc('hour', now()), interval '1 hour' ) + interval '1 hour - 1 second' AS period ), counts AS ( SELECT tp.period, ( SELECT COUNT(*) FROM stat_snapshots u WHERE u.created_at <= tp.period ) AS total_count FROM time_points tp ) SELECT * FROM counts ORDER BY period;","columns":["period","total_count"],"rows":[
  [{"time":"2026-11-04T15:59:59Z"},1],
  [{"time":"2026-11-04T16:59:59Z"},2],
  [{"time":"2026-11-04T17:59:59Z"},3]
]}
]`,
		},
	},
})
