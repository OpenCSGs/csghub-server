package database_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestPlatformLicenseSelectionExcludesCustomerProducts(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLicense)
	ctx := context.Background()
	store := database.NewLicenseStoreWithDB(db)
	now := time.Now()
	create := func(key, product string, start time.Time) {
		t.Helper()
		require.NoError(t, store.Create(ctx, database.License{
			Key: key, Product: product, Company: "customer", Email: "customer@example.com",
			Edition: "Enterprise", MaxUser: 1, UserUUID: "owner",
			StartTime: start, ExpireTime: now.Add(4 * time.Hour),
		}))
	}
	// Imported customer licenses have no issuer; product must still exclude them.
	create("customer-active", "CSGLite", now.Add(-time.Hour))
	create("customer-upcoming", "CSGLite", now.Add(time.Hour))
	_, err := store.GetLatestActivePlatform(ctx)
	require.ErrorIs(t, err, sql.ErrNoRows)
	_, err = store.GetNextUpcomingPlatform(ctx)
	require.ErrorIs(t, err, sql.ErrNoRows)
	create("platform-active", "CSGHub", now.Add(-time.Hour))
	create("platform-upcoming", "CSGHub", now.Add(2*time.Hour))
	create("newer-customer-active", "CSGLite", now.Add(-time.Hour))
	active, err := store.GetLatestActivePlatform(ctx)
	require.NoError(t, err)
	require.Equal(t, "platform-active", active.Key)
	upcoming, err := store.GetNextUpcomingPlatform(ctx)
	require.NoError(t, err)
	require.Equal(t, "platform-upcoming", upcoming.Key)
	// Existing list-status lookups continue selecting across products.
	active, err = store.GetLatestActive(ctx)
	require.NoError(t, err)
	require.Equal(t, "newer-customer-active", active.Key)
	upcoming, err = store.GetNextUpcoming(ctx)
	require.NoError(t, err)
	require.Equal(t, "customer-upcoming", upcoming.Key)
	licenses, total, err := store.List(ctx, types.QueryLicenseReq{Per: 20, Page: 1, Product: "CSGLite"})
	require.NoError(t, err)
	require.Equal(t, 3, total)
	require.Len(t, licenses, 3)
}

func TestLicenseStore_CRUD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesLicense)
	ctx := context.TODO()

	store := database.NewLicenseStoreWithDB(db)

	err := store.Create(ctx, database.License{
		Key:        "key",
		Company:    "foo",
		Email:      "test@example.com",
		Product:    "test",
		Edition:    "standard",
		MaxUser:    10,
		StartTime:  time.Now().Add(-1 * time.Minute),
		ExpireTime: time.Now().Add(-1 * time.Hour),
		UserUUID:   "test-user-uuid",
		Issuer:     "tester",
	})
	require.Nil(t, err)

	l := &database.License{}
	err = db.Core.NewSelect().Model(l).Where("key=?", "key").Scan(ctx, l)
	require.Nil(t, err)
	require.Equal(t, "foo", l.Company)

	l, err = store.GetByID(ctx, l.ID)
	require.Nil(t, err)
	require.Equal(t, "foo", l.Company)

	l.Company = "bar"
	err = store.Update(ctx, *l)
	require.Nil(t, err)

	lVerify := &database.License{}
	err = db.Core.NewSelect().Model(lVerify).Where("key=?", "key").Scan(ctx, lVerify)
	require.Nil(t, err)
	require.Equal(t, "bar", lVerify.Company)

	l, err = store.GetByID(ctx, l.ID)
	require.Nil(t, err)
	require.Equal(t, "bar", l.Company)

	_, err = store.GetLatestActive(ctx)
	require.NotNil(t, err)

	l.ExpireTime = time.Now().Add(time.Hour)
	err = store.Update(ctx, *l)
	require.Nil(t, err)

	startTime := time.Now().Add(time.Hour)
	err = store.Create(ctx, database.License{
		Key:        "future-key",
		Company:    "foo",
		Email:      "future@example.com",
		Product:    "test",
		Edition:    "standard",
		MaxUser:    10,
		StartTime:  startTime,
		ExpireTime: startTime.Add(time.Hour),
		UserUUID:   "test-user-uuid",
		Issuer:     "tester",
	})
	require.NoError(t, err)
	upcoming, err := store.GetNextUpcoming(ctx)
	require.NoError(t, err)
	require.Equal(t, "future-key", upcoming.Key)

	lVerify2 := &database.License{}
	err = db.Core.NewSelect().Model(lVerify2).Where("key=?", "key").Scan(ctx, lVerify2)
	require.Nil(t, err)

	err = store.Delete(ctx, *l)
	require.Nil(t, err)
	_, err = store.GetByID(ctx, l.ID)
	require.NotNil(t, err)

}

// TestLicenseStore_List owns setup and SQL expectations for each selected scenario.
func TestLicenseStore_List(t *testing.T) {
	t.Parallel()
	sqlFixturesLicense.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		phase4DB := newFixtureStoreDB(t, sqlFixturesLicense)

		cases := []struct {
			req      types.QueryLicenseReq
			expected []string
		}{
			{
				req:      types.QueryLicenseReq{Product: "p1"},
				expected: []string{"k1"},
			},
			{
				req:      types.QueryLicenseReq{Edition: "e1"},
				expected: []string{"k3", "k1"},
			},
			{
				req:      types.QueryLicenseReq{Product: "p2", Edition: "e1"},
				expected: []string{},
			},
			{
				req:      types.QueryLicenseReq{Search: "foo"},
				expected: []string{"k2", "k1"},
			},
			{
				req:      types.QueryLicenseReq{Search: "bar", Edition: "e2"},
				expected: []string{"k4"},
			},
			{
				// Issue #2495: "pp" only appears in k5's remark ("approved by bob"),
				// not in company/email. After narrowing search to company+email,
				// remark is no longer matched, so this returns nothing.
				req:      types.QueryLicenseReq{Search: "pp"},
				expected: []string{},
			},
		}

		for _, c := range cases {
			fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: fmt.Sprintf("%+v", c.req), Run: func() {
				c.req.Page = 1
				c.req.Per = 10
				db := phase4DB

				ctx := context.TODO()

				store := database.NewLicenseStoreWithDB(db)
				ls := []database.License{
					{
						Key: "k1", Product: "p1",
						Edition: "e1", Company: "foo",
						Email: "u1@foo.com", Remark: "foo",
						MaxUser: 10, StartTime: time.Now(),
						ExpireTime: time.Now().Add(time.Hour),
						UserUUID:   "user1",
					},
					{
						Key: "k2", Product: "p2",
						Edition: "e2", Company: "foo",
						Email: "u2@foo.com", Remark: "foo-v2",
						MaxUser: 20, StartTime: time.Now(),
						ExpireTime: time.Now().Add(time.Hour),
						UserUUID:   "user2",
					},
					{
						Key: "k3", Product: "p3",
						Edition: "e1", Company: "bar",
						Email: "u1@bar.com", Remark: "bar",
						MaxUser: 30, StartTime: time.Now(),
						ExpireTime: time.Now().Add(time.Hour),
						UserUUID:   "user3",
					},
					{
						Key: "k4", Product: "p3",
						Edition: "e2", Company: "bar",
						Email: "u1@bar.com", Remark: "bar",
						MaxUser: 40, StartTime: time.Now(),
						ExpireTime: time.Now().Add(time.Hour),
						UserUUID:   "user4",
					},
					{
						// Issue #2495: remark uniquely contains "pp" (in "approved"),
						// while company/email do not — proves remark is no longer searched.
						Key: "k5", Product: "p4",
						Edition: "e3", Company: "acme",
						Email: "admin@acme.com", Remark: "approved by bob",
						MaxUser: 50, StartTime: time.Now(),
						ExpireTime: time.Now().Add(time.Hour),
						UserUUID:   "user5",
					},
				}
				for _, l := range ls {
					_, err := db.Core.NewInsert().Model(&l).Exec(ctx)
					require.Nil(t, err)
				}

				data, total, err := store.List(ctx, c.req)
				require.Nil(t, err)
				keys := []string{}
				for _, d := range data {
					keys = append(keys, d.Key)
				}
				require.Equal(t, c.expected, keys)
				require.Equal(t, len(c.expected), total)
			}})
		}
		return fixtureCases
	})
}

// sqlFixturesLicense shares exact SQL and columns and decodes only the selected test.
var sqlFixturesLicense = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectLicenses_ecef8e7": `SELECT "license"."id", "license"."key", "license"."company", "license"."email", "license"."product", "license"."edition", "license"."version", "license"."status", "license"."max_user", "license"."start_time", "license"."expire_time", "license"."extra", "license"."remark", "license"."user_uuid", "license"."issuer", "license"."deleted_at", "license"."created_at", "license"."updated_at" FROM "licenses" AS "license" WHERE (key='key') AND "license"."deleted_at" IS NULL`,
		"selectLicenses_55429cc": `SELECT "license"."id", "license"."key", "license"."company", "license"."email", "license"."product", "license"."edition", "license"."version", "license"."status", "license"."max_user", "license"."start_time", "license"."expire_time", "license"."extra", "license"."remark", "license"."user_uuid", "license"."issuer", "license"."deleted_at", "license"."created_at", "license"."updated_at" FROM "licenses" AS "license" WHERE (id = 12) AND "license"."deleted_at" IS NULL`,
		"updateLicenses_4fbbe5c": `UPDATE "licenses" AS "license" SET "key" = 'key', "company" = 'bar', "email" = 'test@example.com', "product" = 'test', "edition" = 'standard', "version" = NULL, "status" = NULL, "max_user" = 10, "start_time" = '{{timestamp}}', "expire_time" = '{{timestamp}}', "extra" = NULL, "remark" = NULL, "user_uuid" = 'test-user-uuid', "issuer" = 'tester', "deleted_at" = NULL, "updated_at" = '{{timestamp}}' WHERE "license"."deleted_at" IS NULL AND ("license"."id" = 12)`,
		"selectLicenses_102ce5f": `SELECT "license"."id", "license"."key", "license"."company", "license"."email", "license"."product", "license"."edition", "license"."version", "license"."status", "license"."max_user", "license"."start_time", "license"."expire_time", "license"."extra", "license"."remark", "license"."user_uuid", "license"."issuer", "license"."deleted_at", "license"."created_at", "license"."updated_at" FROM "licenses" AS "license" WHERE (start_time <= NOW() AND expire_time >= NOW()) AND "license"."deleted_at" IS NULL ORDER BY "id" DESC LIMIT 1`,
		"selectLicenses_bf4005a": `SELECT "license"."id", "license"."key", "license"."company", "license"."email", "license"."product", "license"."edition", "license"."version", "license"."status", "license"."max_user", "license"."start_time", "license"."expire_time", "license"."extra", "license"."remark", "license"."user_uuid", "license"."issuer", "license"."deleted_at", "license"."created_at", "license"."updated_at" FROM "licenses" AS "license" WHERE (start_time > NOW() AND expire_time >= NOW()) AND "license"."deleted_at" IS NULL ORDER BY "start_time" ASC, "id" DESC LIMIT 1`,
		"selectLicenses_739a21a": `SELECT "license"."id", "license"."key", "license"."company", "license"."email", "license"."product", "license"."edition", "license"."version", "license"."status", "license"."max_user", "license"."start_time", "license"."expire_time", "license"."extra", "license"."remark", "license"."user_uuid", "license"."issuer", "license"."deleted_at", "license"."created_at", "license"."updated_at" FROM "licenses" AS "license" WHERE (start_time <= NOW() AND expire_time >= NOW()) AND (product = 'CSGHub') AND "license"."deleted_at" IS NULL ORDER BY "id" DESC LIMIT 1`,
		"selectLicenses_3befff4": `SELECT "license"."id", "license"."key", "license"."company", "license"."email", "license"."product", "license"."edition", "license"."version", "license"."status", "license"."max_user", "license"."start_time", "license"."expire_time", "license"."extra", "license"."remark", "license"."user_uuid", "license"."issuer", "license"."deleted_at", "license"."created_at", "license"."updated_at" FROM "licenses" AS "license" WHERE (start_time > NOW() AND expire_time >= NOW()) AND (product = 'CSGHub') AND "license"."deleted_at" IS NULL ORDER BY "start_time" ASC, "id" DESC LIMIT 1`,
		"insertLicenses_6c47be9": `INSERT INTO "licenses" ("id", "key", "company", "email", "product", "edition", "version", "status", "max_user", "start_time", "expire_time", "extra", "remark", "user_uuid", "issuer", "deleted_at", "created_at", "updated_at") VALUES (DEFAULT, 'k1', 'foo', 'u1@foo.com', 'p1', 'e1', DEFAULT, DEFAULT, 10, '{{timestamp}}', '{{timestamp}}', DEFAULT, 'foo', 'user1', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "version", "status", "extra", "issuer", "deleted_at", "created_at", "updated_at"`,
		"insertLicenses_2e4c6b6": `INSERT INTO "licenses" ("id", "key", "company", "email", "product", "edition", "version", "status", "max_user", "start_time", "expire_time", "extra", "remark", "user_uuid", "issuer", "deleted_at", "created_at", "updated_at") VALUES (DEFAULT, 'k2', 'foo', 'u2@foo.com', 'p2', 'e2', DEFAULT, DEFAULT, 20, '{{timestamp}}', '{{timestamp}}', DEFAULT, 'foo-v2', 'user2', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "version", "status", "extra", "issuer", "deleted_at", "created_at", "updated_at"`,
		"insertLicenses_94c3871": `INSERT INTO "licenses" ("id", "key", "company", "email", "product", "edition", "version", "status", "max_user", "start_time", "expire_time", "extra", "remark", "user_uuid", "issuer", "deleted_at", "created_at", "updated_at") VALUES (DEFAULT, 'k3', 'bar', 'u1@bar.com', 'p3', 'e1', DEFAULT, DEFAULT, 30, '{{timestamp}}', '{{timestamp}}', DEFAULT, 'bar', 'user3', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "version", "status", "extra", "issuer", "deleted_at", "created_at", "updated_at"`,
		"insertLicenses_438f8b1": `INSERT INTO "licenses" ("id", "key", "company", "email", "product", "edition", "version", "status", "max_user", "start_time", "expire_time", "extra", "remark", "user_uuid", "issuer", "deleted_at", "created_at", "updated_at") VALUES (DEFAULT, 'k4', 'bar', 'u1@bar.com', 'p3', 'e2', DEFAULT, DEFAULT, 40, '{{timestamp}}', '{{timestamp}}', DEFAULT, 'bar', 'user4', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "version", "status", "extra", "issuer", "deleted_at", "created_at", "updated_at"`,
		"insertLicenses_e7b1470": `INSERT INTO "licenses" ("id", "key", "company", "email", "product", "edition", "version", "status", "max_user", "start_time", "expire_time", "extra", "remark", "user_uuid", "issuer", "deleted_at", "created_at", "updated_at") VALUES (DEFAULT, 'k5', 'acme', 'admin@acme.com', 'p4', 'e3', DEFAULT, DEFAULT, 50, '{{timestamp}}', '{{timestamp}}', DEFAULT, 'approved by bob', 'user5', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "version", "status", "extra", "issuer", "deleted_at", "created_at", "updated_at"`,
	},
	Columns: map[string][]string{
		"licensesFields_c216326": {"id", "key", "company", "email", "product", "edition", "version", "status", "max_user", "start_time", "expire_time", "extra", "remark", "user_uuid", "issuer", "deleted_at", "created_at", "updated_at"},
		"licensesFields_1886301": {"id", "version", "status", "extra", "remark", "issuer", "deleted_at", "created_at", "updated_at"},
		"licensesFields_fb1bbdd": {"id", "version", "status", "extra", "issuer", "deleted_at", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestLicenseStore_CRUD": {
			"default": `[
{"sql":"INSERT INTO \"licenses\" (\"id\", \"key\", \"company\", \"email\", \"product\", \"edition\", \"version\", \"status\", \"max_user\", \"start_time\", \"expire_time\", \"extra\", \"remark\", \"user_uuid\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'key', 'foo', 'test@example.com', 'test', 'standard', DEFAULT, DEFAULT, 10, '{{timestamp}}', '{{timestamp}}', DEFAULT, DEFAULT, 'test-user-uuid', 'tester', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"version\", \"status\", \"extra\", \"remark\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","version","status","extra","remark","deleted_at","created_at","updated_at"],"rows":[[12,null,null,null,null,null,{"time":"2026-11-04T17:18:43.409512Z"},{"time":"2026-11-04T17:18:43.409512Z"}]]},
{"rows":[[12,"key","foo","test@example.com","test","standard",null,null,10,{"time":"2026-11-04T17:17:43.410229Z"},{"time":"2026-11-04T16:18:43.41023Z"},null,null,"test-user-uuid","tester",null,{"time":"2026-11-04T17:18:43.409512Z"},{"time":"2026-11-04T17:18:43.409512Z"}]],"sql_ref":"selectLicenses_ecef8e7","columns_ref":"licensesFields_c216326"},
{"rows":[[12,"key","foo","test@example.com","test","standard",null,null,10,{"time":"2026-11-04T17:17:43.410229Z"},{"time":"2026-11-04T16:18:43.41023Z"},null,null,"test-user-uuid","tester",null,{"time":"2026-11-04T17:18:43.409512Z"},{"time":"2026-11-04T17:18:43.409512Z"}]],"sql_ref":"selectLicenses_55429cc","columns_ref":"licensesFields_c216326"},
{"affected":1,"sql_ref":"updateLicenses_4fbbe5c"},
{"rows":[[12,"key","bar","test@example.com","test","standard",null,null,10,{"time":"2026-11-04T17:17:43.410229Z"},{"time":"2026-11-04T16:18:43.41023Z"},null,null,"test-user-uuid","tester",null,{"time":"2026-11-04T17:18:43.409512Z"},{"time":"2026-11-04T17:18:43.411885Z"}]],"sql_ref":"selectLicenses_ecef8e7","columns_ref":"licensesFields_c216326"},
{"rows":[[12,"key","bar","test@example.com","test","standard",null,null,10,{"time":"2026-11-04T17:17:43.410229Z"},{"time":"2026-11-04T16:18:43.41023Z"},null,null,"test-user-uuid","tester",null,{"time":"2026-11-04T17:18:43.409512Z"},{"time":"2026-11-04T17:18:43.411885Z"}]],"sql_ref":"selectLicenses_55429cc","columns_ref":"licensesFields_c216326"},
{"sql_ref":"selectLicenses_102ce5f","columns_ref":"licensesFields_c216326"},
{"affected":1,"sql_ref":"updateLicenses_4fbbe5c"},
{"sql":"INSERT INTO \"licenses\" (\"id\", \"key\", \"company\", \"email\", \"product\", \"edition\", \"version\", \"status\", \"max_user\", \"start_time\", \"expire_time\", \"extra\", \"remark\", \"user_uuid\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'future-key', 'foo', 'future@example.com', 'test', 'standard', DEFAULT, DEFAULT, 10, '{{timestamp}}', '{{timestamp}}', DEFAULT, DEFAULT, 'test-user-uuid', 'tester', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"version\", \"status\", \"extra\", \"remark\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","version","status","extra","remark","deleted_at","created_at","updated_at"],"rows":[[13,null,null,null,null,null,{"time":"2026-11-04T17:18:43.409512Z"},{"time":"2026-11-04T17:18:43.409512Z"}]]},
{"rows":[[13,"future-key","foo","future@example.com","test","standard",null,null,10,{"time":"2026-11-04T18:18:43.413055Z"},{"time":"2026-11-04T19:18:43.413055Z"},null,null,"test-user-uuid","tester",null,{"time":"2026-11-04T17:18:43.409512Z"},{"time":"2026-11-04T17:18:43.409512Z"}]],"sql_ref":"selectLicenses_bf4005a","columns_ref":"licensesFields_c216326"},
{"rows":[[12,"key","bar","test@example.com","test","standard",null,null,10,{"time":"2026-11-04T17:17:43.410229Z"},{"time":"2026-11-04T18:18:43.412844Z"},null,null,"test-user-uuid","tester",null,{"time":"2026-11-04T17:18:43.409512Z"},{"time":"2026-11-04T17:18:43.412847Z"}]],"sql_ref":"selectLicenses_ecef8e7","columns_ref":"licensesFields_c216326"},
{"sql":"UPDATE \"licenses\" AS \"license\" SET \"deleted_at\" = '{{timestamp}}' WHERE \"license\".\"deleted_at\" IS NULL AND (\"license\".\"id\" = 12)","affected":1},
{"sql_ref":"selectLicenses_55429cc","columns_ref":"licensesFields_c216326"}
]`,
		},
		"TestPlatformLicenseSelectionExcludesCustomerProducts": {
			"default": `[
{"sql":"INSERT INTO \"licenses\" (\"id\", \"key\", \"company\", \"email\", \"product\", \"edition\", \"version\", \"status\", \"max_user\", \"start_time\", \"expire_time\", \"extra\", \"remark\", \"user_uuid\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'customer-active', 'customer', 'customer@example.com', 'CSGLite', 'Enterprise', DEFAULT, DEFAULT, 1, '{{timestamp}}', '{{timestamp}}', DEFAULT, DEFAULT, 'owner', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"version\", \"status\", \"extra\", \"remark\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[7,null,null,null,null,null,null,{"time":"2026-11-04T17:18:43.372667Z"},{"time":"2026-11-04T17:18:43.372667Z"}]],"columns_ref":"licensesFields_1886301"},
{"sql":"INSERT INTO \"licenses\" (\"id\", \"key\", \"company\", \"email\", \"product\", \"edition\", \"version\", \"status\", \"max_user\", \"start_time\", \"expire_time\", \"extra\", \"remark\", \"user_uuid\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'customer-upcoming', 'customer', 'customer@example.com', 'CSGLite', 'Enterprise', DEFAULT, DEFAULT, 1, '{{timestamp}}', '{{timestamp}}', DEFAULT, DEFAULT, 'owner', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"version\", \"status\", \"extra\", \"remark\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[8,null,null,null,null,null,null,{"time":"2026-11-04T17:18:43.372667Z"},{"time":"2026-11-04T17:18:43.372667Z"}]],"columns_ref":"licensesFields_1886301"},
{"sql_ref":"selectLicenses_739a21a","columns_ref":"licensesFields_c216326"},
{"sql_ref":"selectLicenses_3befff4","columns_ref":"licensesFields_c216326"},
{"sql":"INSERT INTO \"licenses\" (\"id\", \"key\", \"company\", \"email\", \"product\", \"edition\", \"version\", \"status\", \"max_user\", \"start_time\", \"expire_time\", \"extra\", \"remark\", \"user_uuid\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'platform-active', 'customer', 'customer@example.com', 'CSGHub', 'Enterprise', DEFAULT, DEFAULT, 1, '{{timestamp}}', '{{timestamp}}', DEFAULT, DEFAULT, 'owner', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"version\", \"status\", \"extra\", \"remark\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[9,null,null,null,null,null,null,{"time":"2026-11-04T17:18:43.372667Z"},{"time":"2026-11-04T17:18:43.372667Z"}]],"columns_ref":"licensesFields_1886301"},
{"sql":"INSERT INTO \"licenses\" (\"id\", \"key\", \"company\", \"email\", \"product\", \"edition\", \"version\", \"status\", \"max_user\", \"start_time\", \"expire_time\", \"extra\", \"remark\", \"user_uuid\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'platform-upcoming', 'customer', 'customer@example.com', 'CSGHub', 'Enterprise', DEFAULT, DEFAULT, 1, '{{timestamp}}', '{{timestamp}}', DEFAULT, DEFAULT, 'owner', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"version\", \"status\", \"extra\", \"remark\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[10,null,null,null,null,null,null,{"time":"2026-11-04T17:18:43.372667Z"},{"time":"2026-11-04T17:18:43.372667Z"}]],"columns_ref":"licensesFields_1886301"},
{"sql":"INSERT INTO \"licenses\" (\"id\", \"key\", \"company\", \"email\", \"product\", \"edition\", \"version\", \"status\", \"max_user\", \"start_time\", \"expire_time\", \"extra\", \"remark\", \"user_uuid\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'newer-customer-active', 'customer', 'customer@example.com', 'CSGLite', 'Enterprise', DEFAULT, DEFAULT, 1, '{{timestamp}}', '{{timestamp}}', DEFAULT, DEFAULT, 'owner', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"version\", \"status\", \"extra\", \"remark\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[11,null,null,null,null,null,null,{"time":"2026-11-04T17:18:43.372667Z"},{"time":"2026-11-04T17:18:43.372667Z"}]],"columns_ref":"licensesFields_1886301"},
{"rows":[[9,"platform-active","customer","customer@example.com","CSGHub","Enterprise",null,null,1,{"time":"2026-11-04T16:18:43.373477Z"},{"time":"2026-11-04T21:18:43.373477Z"},null,null,"owner",null,null,{"time":"2026-11-04T17:18:43.372667Z"},{"time":"2026-11-04T17:18:43.372667Z"}]],"sql_ref":"selectLicenses_739a21a","columns_ref":"licensesFields_c216326"},
{"rows":[[10,"platform-upcoming","customer","customer@example.com","CSGHub","Enterprise",null,null,1,{"time":"2026-11-04T19:18:43.373477Z"},{"time":"2026-11-04T21:18:43.373477Z"},null,null,"owner",null,null,{"time":"2026-11-04T17:18:43.372667Z"},{"time":"2026-11-04T17:18:43.372667Z"}]],"sql_ref":"selectLicenses_3befff4","columns_ref":"licensesFields_c216326"},
{"rows":[[11,"newer-customer-active","customer","customer@example.com","CSGLite","Enterprise",null,null,1,{"time":"2026-11-04T16:18:43.373477Z"},{"time":"2026-11-04T21:18:43.373477Z"},null,null,"owner",null,null,{"time":"2026-11-04T17:18:43.372667Z"},{"time":"2026-11-04T17:18:43.372667Z"}]],"sql_ref":"selectLicenses_102ce5f","columns_ref":"licensesFields_c216326"},
{"rows":[[8,"customer-upcoming","customer","customer@example.com","CSGLite","Enterprise",null,null,1,{"time":"2026-11-04T18:18:43.373477Z"},{"time":"2026-11-04T21:18:43.373477Z"},null,null,"owner",null,null,{"time":"2026-11-04T17:18:43.372667Z"},{"time":"2026-11-04T17:18:43.372667Z"}]],"sql_ref":"selectLicenses_bf4005a","columns_ref":"licensesFields_c216326"},
{"sql":"SELECT count(*) FROM \"licenses\" AS \"license\" WHERE (product = 'CSGLite') AND \"license\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[3]]},
{"sql":"SELECT \"license\".\"id\", \"license\".\"key\", \"license\".\"company\", \"license\".\"email\", \"license\".\"product\", \"license\".\"edition\", \"license\".\"version\", \"license\".\"status\", \"license\".\"max_user\", \"license\".\"start_time\", \"license\".\"expire_time\", \"license\".\"extra\", \"license\".\"remark\", \"license\".\"user_uuid\", \"license\".\"issuer\", \"license\".\"deleted_at\", \"license\".\"created_at\", \"license\".\"updated_at\" FROM \"licenses\" AS \"license\" WHERE (product = 'CSGLite') AND \"license\".\"deleted_at\" IS NULL ORDER BY \"id\" DESC LIMIT 20","columns_ref":"licensesFields_c216326","rows":[
  [11,"newer-customer-active","customer","customer@example.com","CSGLite","Enterprise",null,null,1,{"time":"2026-11-04T16:18:43.373477Z"},{"time":"2026-11-04T21:18:43.373477Z"},null,null,"owner",null,null,{"time":"2026-11-04T17:18:43.372667Z"},{"time":"2026-11-04T17:18:43.372667Z"}],
  [8,"customer-upcoming","customer","customer@example.com","CSGLite","Enterprise",null,null,1,{"time":"2026-11-04T18:18:43.373477Z"},{"time":"2026-11-04T21:18:43.373477Z"},null,null,"owner",null,null,{"time":"2026-11-04T17:18:43.372667Z"},{"time":"2026-11-04T17:18:43.372667Z"}],
  [7,"customer-active","customer","customer@example.com","CSGLite","Enterprise",null,null,1,{"time":"2026-11-04T16:18:43.373477Z"},{"time":"2026-11-04T21:18:43.373477Z"},null,null,"owner",null,null,{"time":"2026-11-04T17:18:43.372667Z"},{"time":"2026-11-04T17:18:43.372667Z"}]
]}
]`,
		},
		"TestLicenseStore_List/{Product:p1_Edition:_Search:_CurrentUser:_Page:0_Per:0}": {
			"default": `[
{"rows":[[19,null,null,null,null,null,{"time":"2026-11-04T17:38:16.915857Z"},{"time":"2026-11-04T17:38:16.915857Z"}]],"sql_ref":"insertLicenses_6c47be9","columns_ref":"licensesFields_fb1bbdd"},
{"rows":[[20,null,null,null,null,null,{"time":"2026-11-04T17:38:16.915857Z"},{"time":"2026-11-04T17:38:16.915857Z"}]],"sql_ref":"insertLicenses_2e4c6b6","columns_ref":"licensesFields_fb1bbdd"},
{"rows":[[21,null,null,null,null,null,{"time":"2026-11-04T17:38:16.915857Z"},{"time":"2026-11-04T17:38:16.915857Z"}]],"sql_ref":"insertLicenses_94c3871","columns_ref":"licensesFields_fb1bbdd"},
{"rows":[[22,null,null,null,null,null,{"time":"2026-11-04T17:38:16.915857Z"},{"time":"2026-11-04T17:38:16.915857Z"}]],"sql_ref":"insertLicenses_438f8b1","columns_ref":"licensesFields_fb1bbdd"},
{"rows":[[23,null,null,null,null,null,{"time":"2026-11-04T17:38:16.915857Z"},{"time":"2026-11-04T17:38:16.915857Z"}]],"sql_ref":"insertLicenses_e7b1470","columns_ref":"licensesFields_fb1bbdd"},
{"sql":"SELECT count(*) FROM \"licenses\" AS \"license\" WHERE (product = 'p1') AND \"license\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"license\".\"id\", \"license\".\"key\", \"license\".\"company\", \"license\".\"email\", \"license\".\"product\", \"license\".\"edition\", \"license\".\"version\", \"license\".\"status\", \"license\".\"max_user\", \"license\".\"start_time\", \"license\".\"expire_time\", \"license\".\"extra\", \"license\".\"remark\", \"license\".\"user_uuid\", \"license\".\"issuer\", \"license\".\"deleted_at\", \"license\".\"created_at\", \"license\".\"updated_at\" FROM \"licenses\" AS \"license\" WHERE (product = 'p1') AND \"license\".\"deleted_at\" IS NULL ORDER BY \"id\" DESC LIMIT 10","rows":[[19,"k1","foo","u1@foo.com","p1","e1",null,null,10,{"time":"2026-11-04T17:38:16.916611Z"},{"time":"2026-11-04T18:38:16.916611Z"},null,"foo","user1",null,null,{"time":"2026-11-04T17:38:16.915857Z"},{"time":"2026-11-04T17:38:16.915857Z"}]],"columns_ref":"licensesFields_c216326"}
]`,
		},
		"TestLicenseStore_List/{Product:_Edition:e1_Search:_CurrentUser:_Page:0_Per:0}": {
			"default": `[
{"rows":[[24,null,null,null,null,null,{"time":"2026-11-04T17:38:16.952376Z"},{"time":"2026-11-04T17:38:16.952376Z"}]],"sql_ref":"insertLicenses_6c47be9","columns_ref":"licensesFields_fb1bbdd"},
{"rows":[[25,null,null,null,null,null,{"time":"2026-11-04T17:38:16.952376Z"},{"time":"2026-11-04T17:38:16.952376Z"}]],"sql_ref":"insertLicenses_2e4c6b6","columns_ref":"licensesFields_fb1bbdd"},
{"rows":[[26,null,null,null,null,null,{"time":"2026-11-04T17:38:16.952376Z"},{"time":"2026-11-04T17:38:16.952376Z"}]],"sql_ref":"insertLicenses_94c3871","columns_ref":"licensesFields_fb1bbdd"},
{"rows":[[27,null,null,null,null,null,{"time":"2026-11-04T17:38:16.952376Z"},{"time":"2026-11-04T17:38:16.952376Z"}]],"sql_ref":"insertLicenses_438f8b1","columns_ref":"licensesFields_fb1bbdd"},
{"rows":[[28,null,null,null,null,null,{"time":"2026-11-04T17:38:16.952376Z"},{"time":"2026-11-04T17:38:16.952376Z"}]],"sql_ref":"insertLicenses_e7b1470","columns_ref":"licensesFields_fb1bbdd"},
{"sql":"SELECT count(*) FROM \"licenses\" AS \"license\" WHERE (edition = 'e1') AND \"license\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[2]]},
{"sql":"SELECT \"license\".\"id\", \"license\".\"key\", \"license\".\"company\", \"license\".\"email\", \"license\".\"product\", \"license\".\"edition\", \"license\".\"version\", \"license\".\"status\", \"license\".\"max_user\", \"license\".\"start_time\", \"license\".\"expire_time\", \"license\".\"extra\", \"license\".\"remark\", \"license\".\"user_uuid\", \"license\".\"issuer\", \"license\".\"deleted_at\", \"license\".\"created_at\", \"license\".\"updated_at\" FROM \"licenses\" AS \"license\" WHERE (edition = 'e1') AND \"license\".\"deleted_at\" IS NULL ORDER BY \"id\" DESC LIMIT 10","columns_ref":"licensesFields_c216326","rows":[[26,"k3","bar","u1@bar.com","p3","e1",null,null,30,{"time":"2026-11-04T17:38:16.953067Z"},{"time":"2026-11-04T18:38:16.953067Z"},null,"bar","user3",null,null,{"time":"2026-11-04T17:38:16.952376Z"},{"time":"2026-11-04T17:38:16.952376Z"}],[24,"k1","foo","u1@foo.com","p1","e1",null,null,10,{"time":"2026-11-04T17:38:16.953067Z"},{"time":"2026-11-04T18:38:16.953067Z"},null,"foo","user1",null,null,{"time":"2026-11-04T17:38:16.952376Z"},{"time":"2026-11-04T17:38:16.952376Z"}]]}
]`,
		},
		"TestLicenseStore_List/{Product:p2_Edition:e1_Search:_CurrentUser:_Page:0_Per:0}": {
			"default": `[
{"rows":[[29,null,null,null,null,null,{"time":"2026-11-04T17:38:16.988065Z"},{"time":"2026-11-04T17:38:16.988065Z"}]],"sql_ref":"insertLicenses_6c47be9","columns_ref":"licensesFields_fb1bbdd"},
{"rows":[[30,null,null,null,null,null,{"time":"2026-11-04T17:38:16.988065Z"},{"time":"2026-11-04T17:38:16.988065Z"}]],"sql_ref":"insertLicenses_2e4c6b6","columns_ref":"licensesFields_fb1bbdd"},
{"rows":[[31,null,null,null,null,null,{"time":"2026-11-04T17:38:16.988065Z"},{"time":"2026-11-04T17:38:16.988065Z"}]],"sql_ref":"insertLicenses_94c3871","columns_ref":"licensesFields_fb1bbdd"},
{"rows":[[32,null,null,null,null,null,{"time":"2026-11-04T17:38:16.988065Z"},{"time":"2026-11-04T17:38:16.988065Z"}]],"sql_ref":"insertLicenses_438f8b1","columns_ref":"licensesFields_fb1bbdd"},
{"rows":[[33,null,null,null,null,null,{"time":"2026-11-04T17:38:16.988065Z"},{"time":"2026-11-04T17:38:16.988065Z"}]],"sql_ref":"insertLicenses_e7b1470","columns_ref":"licensesFields_fb1bbdd"},
{"sql":"SELECT count(*) FROM \"licenses\" AS \"license\" WHERE (product = 'p2') AND (edition = 'e1') AND \"license\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[0]]},
{"sql":"SELECT \"license\".\"id\", \"license\".\"key\", \"license\".\"company\", \"license\".\"email\", \"license\".\"product\", \"license\".\"edition\", \"license\".\"version\", \"license\".\"status\", \"license\".\"max_user\", \"license\".\"start_time\", \"license\".\"expire_time\", \"license\".\"extra\", \"license\".\"remark\", \"license\".\"user_uuid\", \"license\".\"issuer\", \"license\".\"deleted_at\", \"license\".\"created_at\", \"license\".\"updated_at\" FROM \"licenses\" AS \"license\" WHERE (product = 'p2') AND (edition = 'e1') AND \"license\".\"deleted_at\" IS NULL ORDER BY \"id\" DESC LIMIT 10","columns_ref":"licensesFields_c216326"}
]`,
		},
		"TestLicenseStore_List/{Product:_Edition:_Search:foo_CurrentUser:_Page:0_Per:0}": {
			"default": `[
{"rows":[[34,null,null,null,null,null,{"time":"2026-11-04T17:38:17.019236Z"},{"time":"2026-11-04T17:38:17.019236Z"}]],"sql_ref":"insertLicenses_6c47be9","columns_ref":"licensesFields_fb1bbdd"},
{"rows":[[35,null,null,null,null,null,{"time":"2026-11-04T17:38:17.019236Z"},{"time":"2026-11-04T17:38:17.019236Z"}]],"sql_ref":"insertLicenses_2e4c6b6","columns_ref":"licensesFields_fb1bbdd"},
{"rows":[[36,null,null,null,null,null,{"time":"2026-11-04T17:38:17.019236Z"},{"time":"2026-11-04T17:38:17.019236Z"}]],"sql_ref":"insertLicenses_94c3871","columns_ref":"licensesFields_fb1bbdd"},
{"rows":[[37,null,null,null,null,null,{"time":"2026-11-04T17:38:17.019236Z"},{"time":"2026-11-04T17:38:17.019236Z"}]],"sql_ref":"insertLicenses_438f8b1","columns_ref":"licensesFields_fb1bbdd"},
{"rows":[[38,null,null,null,null,null,{"time":"2026-11-04T17:38:17.019236Z"},{"time":"2026-11-04T17:38:17.019236Z"}]],"sql_ref":"insertLicenses_e7b1470","columns_ref":"licensesFields_fb1bbdd"},
{"sql":"SELECT count(*) FROM \"licenses\" AS \"license\" WHERE (company LIKE '%foo%' OR email LIKE '%foo%') AND \"license\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[2]]},
{"sql":"SELECT \"license\".\"id\", \"license\".\"key\", \"license\".\"company\", \"license\".\"email\", \"license\".\"product\", \"license\".\"edition\", \"license\".\"version\", \"license\".\"status\", \"license\".\"max_user\", \"license\".\"start_time\", \"license\".\"expire_time\", \"license\".\"extra\", \"license\".\"remark\", \"license\".\"user_uuid\", \"license\".\"issuer\", \"license\".\"deleted_at\", \"license\".\"created_at\", \"license\".\"updated_at\" FROM \"licenses\" AS \"license\" WHERE (company LIKE '%foo%' OR email LIKE '%foo%') AND \"license\".\"deleted_at\" IS NULL ORDER BY \"id\" DESC LIMIT 10","columns_ref":"licensesFields_c216326","rows":[[35,"k2","foo","u2@foo.com","p2","e2",null,null,20,{"time":"2026-11-04T17:38:17.019999Z"},{"time":"2026-11-04T18:38:17.019999Z"},null,"foo-v2","user2",null,null,{"time":"2026-11-04T17:38:17.019236Z"},{"time":"2026-11-04T17:38:17.019236Z"}],[34,"k1","foo","u1@foo.com","p1","e1",null,null,10,{"time":"2026-11-04T17:38:17.019999Z"},{"time":"2026-11-04T18:38:17.019999Z"},null,"foo","user1",null,null,{"time":"2026-11-04T17:38:17.019236Z"},{"time":"2026-11-04T17:38:17.019236Z"}]]}
]`,
		},
		"TestLicenseStore_List/{Product:_Edition:e2_Search:bar_CurrentUser:_Page:0_Per:0}": {
			"default": `[
{"rows":[[39,null,null,null,null,null,{"time":"2026-11-04T17:38:17.054775Z"},{"time":"2026-11-04T17:38:17.054775Z"}]],"sql_ref":"insertLicenses_6c47be9","columns_ref":"licensesFields_fb1bbdd"},
{"rows":[[40,null,null,null,null,null,{"time":"2026-11-04T17:38:17.054775Z"},{"time":"2026-11-04T17:38:17.054775Z"}]],"sql_ref":"insertLicenses_2e4c6b6","columns_ref":"licensesFields_fb1bbdd"},
{"rows":[[41,null,null,null,null,null,{"time":"2026-11-04T17:38:17.054775Z"},{"time":"2026-11-04T17:38:17.054775Z"}]],"sql_ref":"insertLicenses_94c3871","columns_ref":"licensesFields_fb1bbdd"},
{"rows":[[42,null,null,null,null,null,{"time":"2026-11-04T17:38:17.054775Z"},{"time":"2026-11-04T17:38:17.054775Z"}]],"sql_ref":"insertLicenses_438f8b1","columns_ref":"licensesFields_fb1bbdd"},
{"rows":[[43,null,null,null,null,null,{"time":"2026-11-04T17:38:17.054775Z"},{"time":"2026-11-04T17:38:17.054775Z"}]],"sql_ref":"insertLicenses_e7b1470","columns_ref":"licensesFields_fb1bbdd"},
{"sql":"SELECT count(*) FROM \"licenses\" AS \"license\" WHERE (edition = 'e2') AND (company LIKE '%bar%' OR email LIKE '%bar%') AND \"license\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"license\".\"id\", \"license\".\"key\", \"license\".\"company\", \"license\".\"email\", \"license\".\"product\", \"license\".\"edition\", \"license\".\"version\", \"license\".\"status\", \"license\".\"max_user\", \"license\".\"start_time\", \"license\".\"expire_time\", \"license\".\"extra\", \"license\".\"remark\", \"license\".\"user_uuid\", \"license\".\"issuer\", \"license\".\"deleted_at\", \"license\".\"created_at\", \"license\".\"updated_at\" FROM \"licenses\" AS \"license\" WHERE (edition = 'e2') AND (company LIKE '%bar%' OR email LIKE '%bar%') AND \"license\".\"deleted_at\" IS NULL ORDER BY \"id\" DESC LIMIT 10","rows":[[42,"k4","bar","u1@bar.com","p3","e2",null,null,40,{"time":"2026-11-04T17:38:17.055501Z"},{"time":"2026-11-04T18:38:17.055501Z"},null,"bar","user4",null,null,{"time":"2026-11-04T17:38:17.054775Z"},{"time":"2026-11-04T17:38:17.054775Z"}]],"columns_ref":"licensesFields_c216326"}
]`,
		},
		"TestLicenseStore_List/{Product:_Edition:_Search:pp_CurrentUser:_Page:0_Per:0}": {
			"default": `[
{"rows":[[44,null,null,null,null,null,{"time":"2026-11-04T17:38:17.091151Z"},{"time":"2026-11-04T17:38:17.091151Z"}]],"sql_ref":"insertLicenses_6c47be9","columns_ref":"licensesFields_fb1bbdd"},
{"rows":[[45,null,null,null,null,null,{"time":"2026-11-04T17:38:17.091151Z"},{"time":"2026-11-04T17:38:17.091151Z"}]],"sql_ref":"insertLicenses_2e4c6b6","columns_ref":"licensesFields_fb1bbdd"},
{"rows":[[46,null,null,null,null,null,{"time":"2026-11-04T17:38:17.091151Z"},{"time":"2026-11-04T17:38:17.091151Z"}]],"sql_ref":"insertLicenses_94c3871","columns_ref":"licensesFields_fb1bbdd"},
{"rows":[[47,null,null,null,null,null,{"time":"2026-11-04T17:38:17.091151Z"},{"time":"2026-11-04T17:38:17.091151Z"}]],"sql_ref":"insertLicenses_438f8b1","columns_ref":"licensesFields_fb1bbdd"},
{"rows":[[48,null,null,null,null,null,{"time":"2026-11-04T17:38:17.091151Z"},{"time":"2026-11-04T17:38:17.091151Z"}]],"sql_ref":"insertLicenses_e7b1470","columns_ref":"licensesFields_fb1bbdd"},
{"sql":"SELECT count(*) FROM \"licenses\" AS \"license\" WHERE (company LIKE '%pp%' OR email LIKE '%pp%') AND \"license\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[0]]},
{"sql":"SELECT \"license\".\"id\", \"license\".\"key\", \"license\".\"company\", \"license\".\"email\", \"license\".\"product\", \"license\".\"edition\", \"license\".\"version\", \"license\".\"status\", \"license\".\"max_user\", \"license\".\"start_time\", \"license\".\"expire_time\", \"license\".\"extra\", \"license\".\"remark\", \"license\".\"user_uuid\", \"license\".\"issuer\", \"license\".\"deleted_at\", \"license\".\"created_at\", \"license\".\"updated_at\" FROM \"licenses\" AS \"license\" WHERE (company LIKE '%pp%' OR email LIKE '%pp%') AND \"license\".\"deleted_at\" IS NULL ORDER BY \"id\" DESC LIMIT 10","columns_ref":"licensesFields_c216326"}
]`,
		},
	},
})
