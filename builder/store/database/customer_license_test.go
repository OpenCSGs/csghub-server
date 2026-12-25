package database_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/tests"
	"opencsg.com/csghub-server/common/testutil"
)

func TestCustomerLicenseStoreOwnershipAndValidity(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesCustomerLicense)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.Background()
	now := time.Date(2026, time.November, 4, 17, 18, 41, 513178000, time.UTC)
	owner := fixtureUUID().String()
	for _, row := range []struct {
		owner, product string
		start, end     time.Time
		deleted        bool
	}{
		{owner, "CSGLite", now.Add(-time.Hour), now.Add(time.Hour), false},
		{"other", "CSGLite", now.Add(-time.Hour), now.Add(2 * time.Hour), false},
		{owner, "CSGHub", now.Add(-time.Hour), now.Add(3 * time.Hour), false},
		{owner, "CSGLite", now.Add(-2 * time.Hour), now.Add(-time.Hour), false},
		{owner, "CSGLite", now.Add(time.Hour), now.Add(4 * time.Hour), false},
		{owner, "CSGLite", now.Add(-time.Hour), now.Add(5 * time.Hour), true},
	} {
		license := &database.License{Key: fixtureUUID().String(), Company: "customer", Product: row.product, Edition: "Enterprise", MaxUser: 1, UserUUID: row.owner, StartTime: row.start, ExpireTime: row.end}
		_, err := db.Core.NewInsert().Model(license).Exec(ctx)
		require.NoError(t, err)
		if row.deleted {
			require.NoError(t, database.NewLicenseStoreWithDB(db).Delete(ctx, *license))
		}
	}
	store := database.NewCustomerLicenseStoreWithDB(db)
	graceStart := now.Add(-14 * 24 * time.Hour)
	license, err := store.GetCurrentForUser(ctx, owner, "CSGLite", now, graceStart)
	require.NoError(t, err)
	require.Equal(t, owner, license.UserUUID)
	require.WithinDuration(t, now.Add(time.Hour), license.ExpireTime, time.Millisecond)
	_, err = store.GetCurrentForUser(ctx, "missing", "CSGLite", now, graceStart)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

// TestCustomerLicenseStoreLatestAndLookup checks customer License Store Latest And Lookup with isolated SQL expectations.
func TestCustomerLicenseStoreLatestAndLookup(t *testing.T) {
	t.Parallel()
	db := tests.InitSQLMockDB(t, sqlFixturesCustomerLicense)
	ctx := context.Background()
	now := time.Now()
	graceStart := now.Add(-14 * 24 * time.Hour)
	owner := uuid.NewString()

	expired := &database.License{Key: uuid.NewString(), Company: "customer", Product: "CSGLite", Edition: "Enterprise", MaxUser: 1, UserUUID: owner, StartTime: now.Add(-30 * 24 * time.Hour), ExpireTime: now.Add(-20 * 24 * time.Hour)}
	upcoming := &database.License{Key: uuid.NewString(), Company: "customer", Product: "CSGLite", Edition: "Enterprise", MaxUser: 1, UserUUID: owner, StartTime: now.Add(24 * time.Hour), ExpireTime: now.Add(30 * 24 * time.Hour)}
	for _, license := range []*database.License{expired, upcoming} {
		_, err := db.Core.NewInsert().Model(license).Exec(ctx)
		require.NoError(t, err)
	}

	store := database.NewCustomerLicenseStoreWithDB(db)
	// Nothing is usable yet, so the future license is returned as the latest.
	latest, err := store.GetLatestForUser(ctx, owner, "CSGLite", now, graceStart)
	require.NoError(t, err)
	require.Equal(t, upcoming.Key, latest.Key)
	require.Equal(t, "Enterprise", latest.Edition)

	// The download query excludes licenses beyond the grace period but keeps
	// the future one so it can be downloaded ahead of time.
	current, err := store.GetCurrentForUser(ctx, owner, "CSGLite", now, graceStart)
	require.NoError(t, err)
	require.Equal(t, upcoming.Key, current.Key)

	byKey, err := store.GetByKey(ctx, expired.Key)
	require.NoError(t, err)
	require.Equal(t, expired.ID, byKey.ID)
	require.Equal(t, owner, byKey.UserUUID)

	_, err = store.GetByKey(ctx, uuid.NewString())
	require.ErrorIs(t, err, sql.ErrNoRows)
}

// TestCustomerLicenseStoreUsableLicenseWins checks customer License Store Usable License Wins with isolated SQL expectations.
func TestCustomerLicenseStoreUsableLicenseWins(t *testing.T) {
	t.Parallel()
	sqlFixturesCustomerLicense.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		db := tests.InitSQLMockDB(t, sqlFixturesCustomerLicense)
		ctx := context.Background()
		now := time.Now()
		graceStart := now.Add(-14 * 24 * time.Hour)
		store := database.NewCustomerLicenseStoreWithDB(db)

		for _, tc := range []struct {
			name   string
			start  time.Time
			expire time.Time
		}{
			{"active over not_started", now.Add(-time.Hour), now.Add(time.Hour)},
			{"grace over not_started", now.Add(-48 * time.Hour), now.Add(-24 * time.Hour)},
		} {
			fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: tc.name, Run: func() {
				owner := uuid.NewString()
				usable := &database.License{Key: uuid.NewString(), Company: "customer", Product: "CSGLite", Edition: "Enterprise", MaxUser: 1, UserUUID: owner, StartTime: tc.start, ExpireTime: tc.expire}
				upcoming := &database.License{Key: uuid.NewString(), Company: "customer", Product: "CSGLite", Edition: "Enterprise", MaxUser: 1, UserUUID: owner, StartTime: now.Add(24 * time.Hour), ExpireTime: now.Add(30 * 24 * time.Hour)}
				for _, license := range []*database.License{usable, upcoming} {
					_, err := db.Core.NewInsert().Model(license).Exec(ctx)
					require.NoError(t, err)
				}

				latest, err := store.GetLatestForUser(ctx, owner, "CSGLite", now, graceStart)
				require.NoError(t, err)
				require.Equal(t, usable.Key, latest.Key)

				current, err := store.GetCurrentForUser(ctx, owner, "CSGLite", now, graceStart)
				require.NoError(t, err)
				require.Equal(t, usable.Key, current.Key)
			}})
		}
		return fixtureCases
	})
}

// TestCustomerLicenseStoreExcludesOtherProductsAndDeleted checks customer License Store Excludes Other Products And Deleted with isolated SQL expectations.
func TestCustomerLicenseStoreExcludesOtherProductsAndDeleted(t *testing.T) {
	t.Parallel()
	db := tests.InitSQLMockDB(t, sqlFixturesCustomerLicense)
	ctx := context.Background()
	now := time.Now()
	graceStart := now.Add(-14 * 24 * time.Hour)
	owner := uuid.NewString()

	csghub := &database.License{Key: uuid.NewString(), Company: "customer", Product: "CSGHub", Edition: "Enterprise", MaxUser: 1, UserUUID: owner, StartTime: now.Add(-time.Hour), ExpireTime: now.Add(time.Hour)}
	deleted := &database.License{Key: uuid.NewString(), Company: "customer", Product: "CSGLite", Edition: "Enterprise", MaxUser: 1, UserUUID: owner, StartTime: now.Add(-time.Hour), ExpireTime: now.Add(2 * time.Hour)}
	for _, license := range []*database.License{csghub, deleted} {
		_, err := db.Core.NewInsert().Model(license).Exec(ctx)
		require.NoError(t, err)
	}
	require.NoError(t, database.NewLicenseStoreWithDB(db).Delete(ctx, *deleted))

	store := database.NewCustomerLicenseStoreWithDB(db)
	_, err := store.GetCurrentForUser(ctx, owner, "CSGLite", now, graceStart)
	require.ErrorIs(t, err, sql.ErrNoRows)
	_, err = store.GetLatestForUser(ctx, owner, "CSGLite", now, graceStart)
	require.ErrorIs(t, err, sql.ErrNoRows)
	_, err = store.GetByKey(ctx, deleted.Key)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

// sqlFixturesCustomerLicense shares exact SQL and columns and decodes only the selected test.
var sqlFixturesCustomerLicense = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"insertLicenses_54498f9": `INSERT INTO "licenses" ("id", "key", "company", "email", "product", "edition", "version", "status", "max_user", "start_time", "expire_time", "extra", "remark", "user_uuid", "issuer", "deleted_at", "created_at", "updated_at") VALUES (DEFAULT, '{{uuid4}}', 'customer', '', 'CSGLite', 'Enterprise', DEFAULT, DEFAULT, 1, '{{timestamp}}', '{{timestamp}}', DEFAULT, DEFAULT, '{{uuid4}}', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "version", "status", "extra", "remark", "issuer", "deleted_at", "created_at", "updated_at"`,
		"selectLicenses_cbe3214": `SELECT "license"."id", "license"."key", "license"."company", "license"."email", "license"."product", "license"."edition", "license"."version", "license"."status", "license"."max_user", "license"."start_time", "license"."expire_time", "license"."extra", "license"."remark", "license"."user_uuid", "license"."issuer", "license"."deleted_at", "license"."created_at", "license"."updated_at" FROM "licenses" AS "license" WHERE (user_uuid = '{{uuid4}}') AND (product = 'CSGLite') AND "license"."deleted_at" IS NULL ORDER BY (start_time <= '{{timestamp}}' AND expire_time > '{{timestamp}}') DESC, expire_time DESC, id DESC LIMIT 1`,
		"selectLicenses_2a062ee": `SELECT "license"."id", "license"."key", "license"."company", "license"."email", "license"."product", "license"."edition", "license"."version", "license"."status", "license"."max_user", "license"."start_time", "license"."expire_time", "license"."extra", "license"."remark", "license"."user_uuid", "license"."issuer", "license"."deleted_at", "license"."created_at", "license"."updated_at" FROM "licenses" AS "license" WHERE (user_uuid = '{{uuid4}}') AND (product = 'CSGLite') AND (expire_time > '{{timestamp}}') AND "license"."deleted_at" IS NULL ORDER BY (start_time <= '{{timestamp}}' AND expire_time > '{{timestamp}}') DESC, expire_time DESC, id DESC LIMIT 1`,
		"selectLicenses_12a382f": `SELECT "license"."id", "license"."key", "license"."company", "license"."email", "license"."product", "license"."edition", "license"."version", "license"."status", "license"."max_user", "license"."start_time", "license"."expire_time", "license"."extra", "license"."remark", "license"."user_uuid", "license"."issuer", "license"."deleted_at", "license"."created_at", "license"."updated_at" FROM "licenses" AS "license" WHERE (key = '{{uuid4}}') AND "license"."deleted_at" IS NULL ORDER BY "id" DESC LIMIT 2`,
		"insertLicenses_21cd78d": `INSERT INTO "licenses" ("id", "key", "company", "email", "product", "edition", "version", "status", "max_user", "start_time", "expire_time", "extra", "remark", "user_uuid", "issuer", "deleted_at", "created_at", "updated_at") VALUES (DEFAULT, '{{uuid4}}', 'customer', '', 'CSGHub', 'Enterprise', DEFAULT, DEFAULT, 1, '{{timestamp}}', '{{timestamp}}', DEFAULT, DEFAULT, '{{uuid4}}', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "version", "status", "extra", "remark", "issuer", "deleted_at", "created_at", "updated_at"`,
	},
	Columns: map[string][]string{
		"licensesFields_1886301": {"id", "version", "status", "extra", "remark", "issuer", "deleted_at", "created_at", "updated_at"},
		"licensesFields_c216326": {"id", "key", "company", "email", "product", "edition", "version", "status", "max_user", "start_time", "expire_time", "extra", "remark", "user_uuid", "issuer", "deleted_at", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestCustomerLicenseStoreOwnershipAndValidity": {
			"default": `[
{"rows":[[13,null,null,null,null,null,null,{"clock_offset_us":-8805},{"clock_offset_us":-8805}]],"sql":"INSERT INTO \"licenses\" (\"id\", \"key\", \"company\", \"email\", \"product\", \"edition\", \"version\", \"status\", \"max_user\", \"start_time\", \"expire_time\", \"extra\", \"remark\", \"user_uuid\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'b71b4eca-97f7-58f0-a95d-56007c2dad93', 'customer', '', 'CSGLite', 'Enterprise', DEFAULT, DEFAULT, 1, '2026-11-04 16:18:41.513178+00:00', '2026-11-04 18:18:41.513178+00:00', DEFAULT, DEFAULT, 'bcb9af61-c7d9-5890-9f12-a6dc759addf5', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"version\", \"status\", \"extra\", \"remark\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"licensesFields_1886301"},
{"rows":[[14,null,null,null,null,null,null,{"clock_offset_us":-8805},{"clock_offset_us":-8805}]],"sql":"INSERT INTO \"licenses\" (\"id\", \"key\", \"company\", \"email\", \"product\", \"edition\", \"version\", \"status\", \"max_user\", \"start_time\", \"expire_time\", \"extra\", \"remark\", \"user_uuid\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'e1c7ce5a-8b0a-520d-a258-b53440c6d43a', 'customer', '', 'CSGLite', 'Enterprise', DEFAULT, DEFAULT, 1, '2026-11-04 16:18:41.513178+00:00', '2026-11-04 19:18:41.513178+00:00', DEFAULT, DEFAULT, 'other', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"version\", \"status\", \"extra\", \"remark\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"licensesFields_1886301"},
{"rows":[[15,null,null,null,null,null,null,{"clock_offset_us":-8805},{"clock_offset_us":-8805}]],"sql":"INSERT INTO \"licenses\" (\"id\", \"key\", \"company\", \"email\", \"product\", \"edition\", \"version\", \"status\", \"max_user\", \"start_time\", \"expire_time\", \"extra\", \"remark\", \"user_uuid\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2bfbfe43-3957-5d21-8d16-9e285b6cac35', 'customer', '', 'CSGHub', 'Enterprise', DEFAULT, DEFAULT, 1, '2026-11-04 16:18:41.513178+00:00', '2026-11-04 20:18:41.513178+00:00', DEFAULT, DEFAULT, 'bcb9af61-c7d9-5890-9f12-a6dc759addf5', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"version\", \"status\", \"extra\", \"remark\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"licensesFields_1886301"},
{"rows":[[16,null,null,null,null,null,null,{"clock_offset_us":-8805},{"clock_offset_us":-8805}]],"sql":"INSERT INTO \"licenses\" (\"id\", \"key\", \"company\", \"email\", \"product\", \"edition\", \"version\", \"status\", \"max_user\", \"start_time\", \"expire_time\", \"extra\", \"remark\", \"user_uuid\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '68ef5052-8881-5426-abe5-5ba5ae4b236f', 'customer', '', 'CSGLite', 'Enterprise', DEFAULT, DEFAULT, 1, '2026-11-04 15:18:41.513178+00:00', '2026-11-04 16:18:41.513178+00:00', DEFAULT, DEFAULT, 'bcb9af61-c7d9-5890-9f12-a6dc759addf5', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"version\", \"status\", \"extra\", \"remark\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"licensesFields_1886301"},
{"rows":[[17,null,null,null,null,null,null,{"clock_offset_us":-8805},{"clock_offset_us":-8805}]],"sql":"INSERT INTO \"licenses\" (\"id\", \"key\", \"company\", \"email\", \"product\", \"edition\", \"version\", \"status\", \"max_user\", \"start_time\", \"expire_time\", \"extra\", \"remark\", \"user_uuid\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '85d50e11-0473-5b5b-936c-a8478deb2e06', 'customer', '', 'CSGLite', 'Enterprise', DEFAULT, DEFAULT, 1, '2026-11-04 18:18:41.513178+00:00', '2026-11-04 21:18:41.513178+00:00', DEFAULT, DEFAULT, 'bcb9af61-c7d9-5890-9f12-a6dc759addf5', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"version\", \"status\", \"extra\", \"remark\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"licensesFields_1886301"},
{"rows":[[18,null,null,null,null,null,null,{"clock_offset_us":-8805},{"clock_offset_us":-8805}]],"sql":"INSERT INTO \"licenses\" (\"id\", \"key\", \"company\", \"email\", \"product\", \"edition\", \"version\", \"status\", \"max_user\", \"start_time\", \"expire_time\", \"extra\", \"remark\", \"user_uuid\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'a8b89cc0-2f68-54b0-a00c-208ac3a913f1', 'customer', '', 'CSGLite', 'Enterprise', DEFAULT, DEFAULT, 1, '2026-11-04 16:18:41.513178+00:00', '2026-11-04 22:18:41.513178+00:00', DEFAULT, DEFAULT, 'bcb9af61-c7d9-5890-9f12-a6dc759addf5', DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"version\", \"status\", \"extra\", \"remark\", \"issuer\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"licensesFields_1886301"},
{"affected":1,"sql":"UPDATE \"licenses\" AS \"license\" SET \"deleted_at\" = '{{timestamp}}' WHERE \"license\".\"deleted_at\" IS NULL AND (\"license\".\"id\" = 18)","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:24.486556+00:00"}]},
{"rows":[[13,"b71b4eca-97f7-58f0-a95d-56007c2dad93","customer","","CSGLite","Enterprise",null,null,1,{"time":"2026-11-04T16:18:41.513178Z"},{"time":"2026-11-04T18:18:41.513178Z"},null,null,"bcb9af61-c7d9-5890-9f12-a6dc759addf5",null,null,{"clock_offset_us":-8805},{"clock_offset_us":-8805}]],"sql":"SELECT \"license\".\"id\", \"license\".\"key\", \"license\".\"company\", \"license\".\"email\", \"license\".\"product\", \"license\".\"edition\", \"license\".\"version\", \"license\".\"status\", \"license\".\"max_user\", \"license\".\"start_time\", \"license\".\"expire_time\", \"license\".\"extra\", \"license\".\"remark\", \"license\".\"user_uuid\", \"license\".\"issuer\", \"license\".\"deleted_at\", \"license\".\"created_at\", \"license\".\"updated_at\" FROM \"licenses\" AS \"license\" WHERE (user_uuid = 'bcb9af61-c7d9-5890-9f12-a6dc759addf5') AND (product = 'CSGLite') AND (expire_time > '{{timestamp}}') AND \"license\".\"deleted_at\" IS NULL ORDER BY (start_time <= '{{timestamp}}' AND expire_time > '{{timestamp}}') DESC, expire_time DESC, id DESC LIMIT 1","bindings":[{"kind":"timestamp","value":"2026-10-21 17:18:41.513178+00:00"},{"kind":"timestamp","value":"2026-11-04 17:18:41.513178+00:00"},{"kind":"timestamp","value":"2026-10-21 17:18:41.513178+00:00"}],"columns_ref":"licensesFields_c216326"},
{"rows":[],"sql":"SELECT \"license\".\"id\", \"license\".\"key\", \"license\".\"company\", \"license\".\"email\", \"license\".\"product\", \"license\".\"edition\", \"license\".\"version\", \"license\".\"status\", \"license\".\"max_user\", \"license\".\"start_time\", \"license\".\"expire_time\", \"license\".\"extra\", \"license\".\"remark\", \"license\".\"user_uuid\", \"license\".\"issuer\", \"license\".\"deleted_at\", \"license\".\"created_at\", \"license\".\"updated_at\" FROM \"licenses\" AS \"license\" WHERE (user_uuid = 'missing') AND (product = 'CSGLite') AND (expire_time > '{{timestamp}}') AND \"license\".\"deleted_at\" IS NULL ORDER BY (start_time <= '{{timestamp}}' AND expire_time > '{{timestamp}}') DESC, expire_time DESC, id DESC LIMIT 1","bindings":[{"kind":"timestamp","value":"2026-10-21 17:18:41.513178+00:00"},{"kind":"timestamp","value":"2026-11-04 17:18:41.513178+00:00"},{"kind":"timestamp","value":"2026-10-21 17:18:41.513178+00:00"}],"columns_ref":"licensesFields_c216326"}
]`,
		},
		"TestCustomerLicenseStoreUsableLicenseWins/active_over_not_started": {
			"ee": `[
{"rows":[[19,null,null,null,null,null,null,{"clock_offset_us":-13661},{"clock_offset_us":-13661}]],"bindings":[{"kind":"uuid4","value":"a282e2a1-7671-4eab-9872-c239201468d1"},{"kind":"timestamp","value":"2026-11-13 15:49:34.223957+00:00"},{"kind":"timestamp","value":"2026-11-13 17:49:34.223957+00:00"},{"kind":"uuid4","value":"e54ffc2b-655b-4ef1-97d2-70a3e12a7857"}],"sql_ref":"insertLicenses_54498f9","columns_ref":"licensesFields_1886301"},
{"rows":[[20,null,null,null,null,null,null,{"clock_offset_us":-13661},{"clock_offset_us":-13661}]],"bindings":[{"kind":"uuid4","value":"3ffd0ca3-a1ad-402b-850b-307c667a69ea"},{"kind":"timestamp","value":"2026-11-14 16:49:34.223957+00:00"},{"kind":"timestamp","value":"2026-12-13 16:49:34.223957+00:00"},{"kind":"uuid4","value":"e54ffc2b-655b-4ef1-97d2-70a3e12a7857"}],"sql_ref":"insertLicenses_54498f9","columns_ref":"licensesFields_1886301"},
{"rows":[[19,"a282e2a1-7671-4eab-9872-c239201468d1","customer","","CSGLite","Enterprise",null,null,1,{"time":"2026-11-13T15:49:34.223957Z"},{"time":"2026-11-13T17:49:34.223957Z"},null,null,"e54ffc2b-655b-4ef1-97d2-70a3e12a7857",null,null,{"clock_offset_us":-13661},{"clock_offset_us":-13661}]],"bindings":[{"kind":"uuid4","value":"e54ffc2b-655b-4ef1-97d2-70a3e12a7857"},{"kind":"timestamp","value":"2026-11-13 16:49:34.223957+00:00"},{"kind":"timestamp","value":"2026-10-30 16:49:34.223957+00:00"}],"sql_ref":"selectLicenses_cbe3214","columns_ref":"licensesFields_c216326"},
{"rows":[[19,"a282e2a1-7671-4eab-9872-c239201468d1","customer","","CSGLite","Enterprise",null,null,1,{"time":"2026-11-13T15:49:34.223957Z"},{"time":"2026-11-13T17:49:34.223957Z"},null,null,"e54ffc2b-655b-4ef1-97d2-70a3e12a7857",null,null,{"clock_offset_us":-13661},{"clock_offset_us":-13661}]],"bindings":[{"kind":"uuid4","value":"e54ffc2b-655b-4ef1-97d2-70a3e12a7857"},{"kind":"timestamp","value":"2026-10-30 16:49:34.223957+00:00"},{"kind":"timestamp","value":"2026-11-13 16:49:34.223957+00:00"},{"kind":"timestamp","value":"2026-10-30 16:49:34.223957+00:00"}],"sql_ref":"selectLicenses_2a062ee","columns_ref":"licensesFields_c216326"}
]`,
			"saas": `[
{"rows":[[22,null,null,null,null,null,null,{"clock_offset_us":-4905},{"clock_offset_us":-4905}]],"bindings":[{"kind":"uuid4","value":"7b948542-5c42-48b9-b4eb-194f23ee3500"},{"kind":"timestamp","value":"2026-11-13 15:56:19.427323+00:00"},{"kind":"timestamp","value":"2026-11-13 17:56:19.427323+00:00"},{"kind":"uuid4","value":"80df60bf-6183-4347-9add-ee1b0c40f208"}],"sql_ref":"insertLicenses_54498f9","columns_ref":"licensesFields_1886301"},
{"rows":[[23,null,null,null,null,null,null,{"clock_offset_us":-4905},{"clock_offset_us":-4905}]],"bindings":[{"kind":"uuid4","value":"92fca738-931b-4efd-8e51-eacc8d548fec"},{"kind":"timestamp","value":"2026-11-14 16:56:19.427323+00:00"},{"kind":"timestamp","value":"2026-12-13 16:56:19.427323+00:00"},{"kind":"uuid4","value":"80df60bf-6183-4347-9add-ee1b0c40f208"}],"sql_ref":"insertLicenses_54498f9","columns_ref":"licensesFields_1886301"},
{"rows":[[22,"7b948542-5c42-48b9-b4eb-194f23ee3500","customer","","CSGLite","Enterprise",null,null,1,{"time":"2026-11-13T15:56:19.427323Z"},{"time":"2026-11-13T17:56:19.427323Z"},null,null,"80df60bf-6183-4347-9add-ee1b0c40f208",null,null,{"clock_offset_us":-4905},{"clock_offset_us":-4905}]],"bindings":[{"kind":"uuid4","value":"80df60bf-6183-4347-9add-ee1b0c40f208"},{"kind":"timestamp","value":"2026-11-13 16:56:19.427323+00:00"},{"kind":"timestamp","value":"2026-10-30 16:56:19.427323+00:00"}],"sql_ref":"selectLicenses_cbe3214","columns_ref":"licensesFields_c216326"},
{"rows":[[22,"7b948542-5c42-48b9-b4eb-194f23ee3500","customer","","CSGLite","Enterprise",null,null,1,{"time":"2026-11-13T15:56:19.427323Z"},{"time":"2026-11-13T17:56:19.427323Z"},null,null,"80df60bf-6183-4347-9add-ee1b0c40f208",null,null,{"clock_offset_us":-4905},{"clock_offset_us":-4905}]],"bindings":[{"kind":"uuid4","value":"80df60bf-6183-4347-9add-ee1b0c40f208"},{"kind":"timestamp","value":"2026-10-30 16:56:19.427323+00:00"},{"kind":"timestamp","value":"2026-11-13 16:56:19.427323+00:00"},{"kind":"timestamp","value":"2026-10-30 16:56:19.427323+00:00"}],"sql_ref":"selectLicenses_2a062ee","columns_ref":"licensesFields_c216326"}
]`,
			"default": `[
{"rows":[[7,null,null,null,null,null,null,{"clock_offset_us":-5147},{"clock_offset_us":-5147}]],"bindings":[{"kind":"uuid4","value":"cc46f016-bc7d-4003-8277-95be1b6dfe21"},{"kind":"timestamp","value":"2026-11-13 15:54:04.023961+00:00"},{"kind":"timestamp","value":"2026-11-13 17:54:04.023961+00:00"},{"kind":"uuid4","value":"45724db0-97af-4fb2-85c1-3053b6e89527"}],"sql_ref":"insertLicenses_54498f9","columns_ref":"licensesFields_1886301"},
{"rows":[[8,null,null,null,null,null,null,{"clock_offset_us":-5147},{"clock_offset_us":-5147}]],"bindings":[{"kind":"uuid4","value":"82cbeeca-d1ef-4199-ba45-84a7ef210f24"},{"kind":"timestamp","value":"2026-11-14 16:54:04.023961+00:00"},{"kind":"timestamp","value":"2026-12-13 16:54:04.023961+00:00"},{"kind":"uuid4","value":"45724db0-97af-4fb2-85c1-3053b6e89527"}],"sql_ref":"insertLicenses_54498f9","columns_ref":"licensesFields_1886301"},
{"rows":[[7,"cc46f016-bc7d-4003-8277-95be1b6dfe21","customer","","CSGLite","Enterprise",null,null,1,{"time":"2026-11-13T15:54:04.023961Z"},{"time":"2026-11-13T17:54:04.023961Z"},null,null,"45724db0-97af-4fb2-85c1-3053b6e89527",null,null,{"clock_offset_us":-5147},{"clock_offset_us":-5147}]],"bindings":[{"kind":"uuid4","value":"45724db0-97af-4fb2-85c1-3053b6e89527"},{"kind":"timestamp","value":"2026-11-13 16:54:04.023961+00:00"},{"kind":"timestamp","value":"2026-10-30 16:54:04.023961+00:00"}],"sql_ref":"selectLicenses_cbe3214","columns_ref":"licensesFields_c216326"},
{"rows":[[7,"cc46f016-bc7d-4003-8277-95be1b6dfe21","customer","","CSGLite","Enterprise",null,null,1,{"time":"2026-11-13T15:54:04.023961Z"},{"time":"2026-11-13T17:54:04.023961Z"},null,null,"45724db0-97af-4fb2-85c1-3053b6e89527",null,null,{"clock_offset_us":-5147},{"clock_offset_us":-5147}]],"bindings":[{"kind":"uuid4","value":"45724db0-97af-4fb2-85c1-3053b6e89527"},{"kind":"timestamp","value":"2026-10-30 16:54:04.023961+00:00"},{"kind":"timestamp","value":"2026-11-13 16:54:04.023961+00:00"},{"kind":"timestamp","value":"2026-10-30 16:54:04.023961+00:00"}],"sql_ref":"selectLicenses_2a062ee","columns_ref":"licensesFields_c216326"}
]`,
		},
		"TestCustomerLicenseStoreUsableLicenseWins/grace_over_not_started": {
			"ee": `[
{"rows":[[21,null,null,null,null,null,null,{"clock_offset_us":-13661},{"clock_offset_us":-13661}]],"bindings":[{"kind":"uuid4","value":"a7876239-e293-4da0-a5b6-24db751a66be"},{"kind":"timestamp","value":"2026-11-11 16:49:34.223957+00:00"},{"kind":"timestamp","value":"2026-11-12 16:49:34.223957+00:00"},{"kind":"uuid4","value":"876abdea-0138-448c-a4ff-cde5583d88d7"}],"sql_ref":"insertLicenses_54498f9","columns_ref":"licensesFields_1886301"},
{"rows":[[22,null,null,null,null,null,null,{"clock_offset_us":-13661},{"clock_offset_us":-13661}]],"bindings":[{"kind":"uuid4","value":"6d34bed4-998b-4b04-a33c-4b4b5bbc153e"},{"kind":"timestamp","value":"2026-11-14 16:49:34.223957+00:00"},{"kind":"timestamp","value":"2026-12-13 16:49:34.223957+00:00"},{"kind":"uuid4","value":"876abdea-0138-448c-a4ff-cde5583d88d7"}],"sql_ref":"insertLicenses_54498f9","columns_ref":"licensesFields_1886301"},
{"rows":[[21,"a7876239-e293-4da0-a5b6-24db751a66be","customer","","CSGLite","Enterprise",null,null,1,{"time":"2026-11-11T16:49:34.223957Z"},{"time":"2026-11-12T16:49:34.223957Z"},null,null,"876abdea-0138-448c-a4ff-cde5583d88d7",null,null,{"clock_offset_us":-13661},{"clock_offset_us":-13661}]],"bindings":[{"kind":"uuid4","value":"876abdea-0138-448c-a4ff-cde5583d88d7"},{"kind":"timestamp","value":"2026-11-13 16:49:34.223957+00:00"},{"kind":"timestamp","value":"2026-10-30 16:49:34.223957+00:00"}],"sql_ref":"selectLicenses_cbe3214","columns_ref":"licensesFields_c216326"},
{"rows":[[21,"a7876239-e293-4da0-a5b6-24db751a66be","customer","","CSGLite","Enterprise",null,null,1,{"time":"2026-11-11T16:49:34.223957Z"},{"time":"2026-11-12T16:49:34.223957Z"},null,null,"876abdea-0138-448c-a4ff-cde5583d88d7",null,null,{"clock_offset_us":-13661},{"clock_offset_us":-13661}]],"bindings":[{"kind":"uuid4","value":"876abdea-0138-448c-a4ff-cde5583d88d7"},{"kind":"timestamp","value":"2026-10-30 16:49:34.223957+00:00"},{"kind":"timestamp","value":"2026-11-13 16:49:34.223957+00:00"},{"kind":"timestamp","value":"2026-10-30 16:49:34.223957+00:00"}],"sql_ref":"selectLicenses_2a062ee","columns_ref":"licensesFields_c216326"}
]`,
			"saas": `[
{"rows":[[24,null,null,null,null,null,null,{"clock_offset_us":-4905},{"clock_offset_us":-4905}]],"bindings":[{"kind":"uuid4","value":"d39f7f56-db5e-41c9-a73a-beb12da696fe"},{"kind":"timestamp","value":"2026-11-11 16:56:19.427323+00:00"},{"kind":"timestamp","value":"2026-11-12 16:56:19.427323+00:00"},{"kind":"uuid4","value":"118fd7b2-f673-4b4b-a8ee-233c7f8f9aa5"}],"sql_ref":"insertLicenses_54498f9","columns_ref":"licensesFields_1886301"},
{"rows":[[25,null,null,null,null,null,null,{"clock_offset_us":-4905},{"clock_offset_us":-4905}]],"bindings":[{"kind":"uuid4","value":"ccbcd8e0-8eab-479c-846b-60119f35e6dc"},{"kind":"timestamp","value":"2026-11-14 16:56:19.427323+00:00"},{"kind":"timestamp","value":"2026-12-13 16:56:19.427323+00:00"},{"kind":"uuid4","value":"118fd7b2-f673-4b4b-a8ee-233c7f8f9aa5"}],"sql_ref":"insertLicenses_54498f9","columns_ref":"licensesFields_1886301"},
{"rows":[[24,"d39f7f56-db5e-41c9-a73a-beb12da696fe","customer","","CSGLite","Enterprise",null,null,1,{"time":"2026-11-11T16:56:19.427323Z"},{"time":"2026-11-12T16:56:19.427323Z"},null,null,"118fd7b2-f673-4b4b-a8ee-233c7f8f9aa5",null,null,{"clock_offset_us":-4905},{"clock_offset_us":-4905}]],"bindings":[{"kind":"uuid4","value":"118fd7b2-f673-4b4b-a8ee-233c7f8f9aa5"},{"kind":"timestamp","value":"2026-11-13 16:56:19.427323+00:00"},{"kind":"timestamp","value":"2026-10-30 16:56:19.427323+00:00"}],"sql_ref":"selectLicenses_cbe3214","columns_ref":"licensesFields_c216326"},
{"rows":[[24,"d39f7f56-db5e-41c9-a73a-beb12da696fe","customer","","CSGLite","Enterprise",null,null,1,{"time":"2026-11-11T16:56:19.427323Z"},{"time":"2026-11-12T16:56:19.427323Z"},null,null,"118fd7b2-f673-4b4b-a8ee-233c7f8f9aa5",null,null,{"clock_offset_us":-4905},{"clock_offset_us":-4905}]],"bindings":[{"kind":"uuid4","value":"118fd7b2-f673-4b4b-a8ee-233c7f8f9aa5"},{"kind":"timestamp","value":"2026-10-30 16:56:19.427323+00:00"},{"kind":"timestamp","value":"2026-11-13 16:56:19.427323+00:00"},{"kind":"timestamp","value":"2026-10-30 16:56:19.427323+00:00"}],"sql_ref":"selectLicenses_2a062ee","columns_ref":"licensesFields_c216326"}
]`,
			"default": `[
{"rows":[[9,null,null,null,null,null,null,{"clock_offset_us":-5147},{"clock_offset_us":-5147}]],"bindings":[{"kind":"uuid4","value":"d662fc8e-3431-4d45-a4c6-8d659f98db9a"},{"kind":"timestamp","value":"2026-11-11 16:54:04.023961+00:00"},{"kind":"timestamp","value":"2026-11-12 16:54:04.023961+00:00"},{"kind":"uuid4","value":"7d9efb4c-6b63-4ffc-bf20-d024ce8b1640"}],"sql_ref":"insertLicenses_54498f9","columns_ref":"licensesFields_1886301"},
{"rows":[[10,null,null,null,null,null,null,{"clock_offset_us":-5147},{"clock_offset_us":-5147}]],"bindings":[{"kind":"uuid4","value":"6dbf4a09-040d-4fce-858f-85655d898a42"},{"kind":"timestamp","value":"2026-11-14 16:54:04.023961+00:00"},{"kind":"timestamp","value":"2026-12-13 16:54:04.023961+00:00"},{"kind":"uuid4","value":"7d9efb4c-6b63-4ffc-bf20-d024ce8b1640"}],"sql_ref":"insertLicenses_54498f9","columns_ref":"licensesFields_1886301"},
{"rows":[[9,"d662fc8e-3431-4d45-a4c6-8d659f98db9a","customer","","CSGLite","Enterprise",null,null,1,{"time":"2026-11-11T16:54:04.023961Z"},{"time":"2026-11-12T16:54:04.023961Z"},null,null,"7d9efb4c-6b63-4ffc-bf20-d024ce8b1640",null,null,{"clock_offset_us":-5147},{"clock_offset_us":-5147}]],"bindings":[{"kind":"uuid4","value":"7d9efb4c-6b63-4ffc-bf20-d024ce8b1640"},{"kind":"timestamp","value":"2026-11-13 16:54:04.023961+00:00"},{"kind":"timestamp","value":"2026-10-30 16:54:04.023961+00:00"}],"sql_ref":"selectLicenses_cbe3214","columns_ref":"licensesFields_c216326"},
{"rows":[[9,"d662fc8e-3431-4d45-a4c6-8d659f98db9a","customer","","CSGLite","Enterprise",null,null,1,{"time":"2026-11-11T16:54:04.023961Z"},{"time":"2026-11-12T16:54:04.023961Z"},null,null,"7d9efb4c-6b63-4ffc-bf20-d024ce8b1640",null,null,{"clock_offset_us":-5147},{"clock_offset_us":-5147}]],"bindings":[{"kind":"uuid4","value":"7d9efb4c-6b63-4ffc-bf20-d024ce8b1640"},{"kind":"timestamp","value":"2026-10-30 16:54:04.023961+00:00"},{"kind":"timestamp","value":"2026-11-13 16:54:04.023961+00:00"},{"kind":"timestamp","value":"2026-10-30 16:54:04.023961+00:00"}],"sql_ref":"selectLicenses_2a062ee","columns_ref":"licensesFields_c216326"}
]`,
		},
		"TestCustomerLicenseStoreLatestAndLookup": {
			"ee": `[
{"rows":[[17,null,null,null,null,null,null,{"clock_offset_us":-12685},{"clock_offset_us":-12685}]],"bindings":[{"kind":"uuid4","value":"8fda3b37-87e2-481d-8e51-d47450aa2197"},{"kind":"timestamp","value":"2026-10-14 16:49:34.199637+00:00"},{"kind":"timestamp","value":"2026-10-24 16:49:34.199637+00:00"},{"kind":"uuid4","value":"588ccc54-0fd8-4edf-8159-97249794fa77"}],"sql_ref":"insertLicenses_54498f9","columns_ref":"licensesFields_1886301"},
{"rows":[[18,null,null,null,null,null,null,{"clock_offset_us":-12685},{"clock_offset_us":-12685}]],"bindings":[{"kind":"uuid4","value":"17c6b0c1-3b92-4de5-ab2b-1ae7ea7c0ec8"},{"kind":"timestamp","value":"2026-11-14 16:49:34.199637+00:00"},{"kind":"timestamp","value":"2026-12-13 16:49:34.199637+00:00"},{"kind":"uuid4","value":"588ccc54-0fd8-4edf-8159-97249794fa77"}],"sql_ref":"insertLicenses_54498f9","columns_ref":"licensesFields_1886301"},
{"rows":[[18,"17c6b0c1-3b92-4de5-ab2b-1ae7ea7c0ec8","customer","","CSGLite","Enterprise",null,null,1,{"time":"2026-11-14T16:49:34.199637Z"},{"time":"2026-12-13T16:49:34.199637Z"},null,null,"588ccc54-0fd8-4edf-8159-97249794fa77",null,null,{"clock_offset_us":-12685},{"clock_offset_us":-12685}]],"bindings":[{"kind":"uuid4","value":"588ccc54-0fd8-4edf-8159-97249794fa77"},{"kind":"timestamp","value":"2026-11-13 16:49:34.199637+00:00"},{"kind":"timestamp","value":"2026-10-30 16:49:34.199637+00:00"}],"sql_ref":"selectLicenses_cbe3214","columns_ref":"licensesFields_c216326"},
{"rows":[[18,"17c6b0c1-3b92-4de5-ab2b-1ae7ea7c0ec8","customer","","CSGLite","Enterprise",null,null,1,{"time":"2026-11-14T16:49:34.199637Z"},{"time":"2026-12-13T16:49:34.199637Z"},null,null,"588ccc54-0fd8-4edf-8159-97249794fa77",null,null,{"clock_offset_us":-12685},{"clock_offset_us":-12685}]],"bindings":[{"kind":"uuid4","value":"588ccc54-0fd8-4edf-8159-97249794fa77"},{"kind":"timestamp","value":"2026-10-30 16:49:34.199637+00:00"},{"kind":"timestamp","value":"2026-11-13 16:49:34.199637+00:00"},{"kind":"timestamp","value":"2026-10-30 16:49:34.199637+00:00"}],"sql_ref":"selectLicenses_2a062ee","columns_ref":"licensesFields_c216326"},
{"rows":[[17,"8fda3b37-87e2-481d-8e51-d47450aa2197","customer","","CSGLite","Enterprise",null,null,1,{"time":"2026-10-14T16:49:34.199637Z"},{"time":"2026-10-24T16:49:34.199637Z"},null,null,"588ccc54-0fd8-4edf-8159-97249794fa77",null,null,{"clock_offset_us":-12685},{"clock_offset_us":-12685}]],"bindings":[{"kind":"uuid4","value":"8fda3b37-87e2-481d-8e51-d47450aa2197"}],"sql_ref":"selectLicenses_12a382f","columns_ref":"licensesFields_c216326"},
{"rows":[],"bindings":[{"kind":"uuid4","value":"cfd3d257-de2e-4f02-925f-cc2a21daf867"}],"sql_ref":"selectLicenses_12a382f","columns_ref":"licensesFields_c216326"}
]`,
			"saas": `[
{"rows":[[20,null,null,null,null,null,null,{"clock_offset_us":-4481},{"clock_offset_us":-4481}]],"bindings":[{"kind":"uuid4","value":"559e5a17-0f76-40fe-9e59-4c74d94b3f85"},{"kind":"timestamp","value":"2026-10-14 16:56:19.418447+00:00"},{"kind":"timestamp","value":"2026-10-24 16:56:19.418447+00:00"},{"kind":"uuid4","value":"38422758-8365-4096-997d-de342cfaa5ec"}],"sql_ref":"insertLicenses_54498f9","columns_ref":"licensesFields_1886301"},
{"rows":[[21,null,null,null,null,null,null,{"clock_offset_us":-4481},{"clock_offset_us":-4481}]],"bindings":[{"kind":"uuid4","value":"2091c382-27de-4691-8602-adf0c2f3b2d4"},{"kind":"timestamp","value":"2026-11-14 16:56:19.418447+00:00"},{"kind":"timestamp","value":"2026-12-13 16:56:19.418447+00:00"},{"kind":"uuid4","value":"38422758-8365-4096-997d-de342cfaa5ec"}],"sql_ref":"insertLicenses_54498f9","columns_ref":"licensesFields_1886301"},
{"rows":[[21,"2091c382-27de-4691-8602-adf0c2f3b2d4","customer","","CSGLite","Enterprise",null,null,1,{"time":"2026-11-14T16:56:19.418447Z"},{"time":"2026-12-13T16:56:19.418447Z"},null,null,"38422758-8365-4096-997d-de342cfaa5ec",null,null,{"clock_offset_us":-4481},{"clock_offset_us":-4481}]],"bindings":[{"kind":"uuid4","value":"38422758-8365-4096-997d-de342cfaa5ec"},{"kind":"timestamp","value":"2026-11-13 16:56:19.418447+00:00"},{"kind":"timestamp","value":"2026-10-30 16:56:19.418447+00:00"}],"sql_ref":"selectLicenses_cbe3214","columns_ref":"licensesFields_c216326"},
{"rows":[[21,"2091c382-27de-4691-8602-adf0c2f3b2d4","customer","","CSGLite","Enterprise",null,null,1,{"time":"2026-11-14T16:56:19.418447Z"},{"time":"2026-12-13T16:56:19.418447Z"},null,null,"38422758-8365-4096-997d-de342cfaa5ec",null,null,{"clock_offset_us":-4481},{"clock_offset_us":-4481}]],"bindings":[{"kind":"uuid4","value":"38422758-8365-4096-997d-de342cfaa5ec"},{"kind":"timestamp","value":"2026-10-30 16:56:19.418447+00:00"},{"kind":"timestamp","value":"2026-11-13 16:56:19.418447+00:00"},{"kind":"timestamp","value":"2026-10-30 16:56:19.418447+00:00"}],"sql_ref":"selectLicenses_2a062ee","columns_ref":"licensesFields_c216326"},
{"rows":[[20,"559e5a17-0f76-40fe-9e59-4c74d94b3f85","customer","","CSGLite","Enterprise",null,null,1,{"time":"2026-10-14T16:56:19.418447Z"},{"time":"2026-10-24T16:56:19.418447Z"},null,null,"38422758-8365-4096-997d-de342cfaa5ec",null,null,{"clock_offset_us":-4481},{"clock_offset_us":-4481}]],"bindings":[{"kind":"uuid4","value":"559e5a17-0f76-40fe-9e59-4c74d94b3f85"}],"sql_ref":"selectLicenses_12a382f","columns_ref":"licensesFields_c216326"},
{"rows":[],"bindings":[{"kind":"uuid4","value":"98a7c9b9-5e14-42b1-ae9a-b85a9716173c"}],"sql_ref":"selectLicenses_12a382f","columns_ref":"licensesFields_c216326"}
]`,
			"default": `[
{"rows":[[5,null,null,null,null,null,null,{"clock_offset_us":-5029},{"clock_offset_us":-5029}]],"bindings":[{"kind":"uuid4","value":"1658ba10-dc64-43e7-894c-a6b996a3a33d"},{"kind":"timestamp","value":"2026-10-14 16:54:04.015251+00:00"},{"kind":"timestamp","value":"2026-10-24 16:54:04.015251+00:00"},{"kind":"uuid4","value":"56488eb8-2a1a-4913-a2e7-5f677e7e6dc2"}],"sql_ref":"insertLicenses_54498f9","columns_ref":"licensesFields_1886301"},
{"rows":[[6,null,null,null,null,null,null,{"clock_offset_us":-5029},{"clock_offset_us":-5029}]],"bindings":[{"kind":"uuid4","value":"5244ed87-d9d9-4581-a588-b829676c4f2e"},{"kind":"timestamp","value":"2026-11-14 16:54:04.015251+00:00"},{"kind":"timestamp","value":"2026-12-13 16:54:04.015251+00:00"},{"kind":"uuid4","value":"56488eb8-2a1a-4913-a2e7-5f677e7e6dc2"}],"sql_ref":"insertLicenses_54498f9","columns_ref":"licensesFields_1886301"},
{"rows":[[6,"5244ed87-d9d9-4581-a588-b829676c4f2e","customer","","CSGLite","Enterprise",null,null,1,{"time":"2026-11-14T16:54:04.015251Z"},{"time":"2026-12-13T16:54:04.015251Z"},null,null,"56488eb8-2a1a-4913-a2e7-5f677e7e6dc2",null,null,{"clock_offset_us":-5029},{"clock_offset_us":-5029}]],"bindings":[{"kind":"uuid4","value":"56488eb8-2a1a-4913-a2e7-5f677e7e6dc2"},{"kind":"timestamp","value":"2026-11-13 16:54:04.015251+00:00"},{"kind":"timestamp","value":"2026-10-30 16:54:04.015251+00:00"}],"sql_ref":"selectLicenses_cbe3214","columns_ref":"licensesFields_c216326"},
{"rows":[[6,"5244ed87-d9d9-4581-a588-b829676c4f2e","customer","","CSGLite","Enterprise",null,null,1,{"time":"2026-11-14T16:54:04.015251Z"},{"time":"2026-12-13T16:54:04.015251Z"},null,null,"56488eb8-2a1a-4913-a2e7-5f677e7e6dc2",null,null,{"clock_offset_us":-5029},{"clock_offset_us":-5029}]],"bindings":[{"kind":"uuid4","value":"56488eb8-2a1a-4913-a2e7-5f677e7e6dc2"},{"kind":"timestamp","value":"2026-10-30 16:54:04.015251+00:00"},{"kind":"timestamp","value":"2026-11-13 16:54:04.015251+00:00"},{"kind":"timestamp","value":"2026-10-30 16:54:04.015251+00:00"}],"sql_ref":"selectLicenses_2a062ee","columns_ref":"licensesFields_c216326"},
{"rows":[[5,"1658ba10-dc64-43e7-894c-a6b996a3a33d","customer","","CSGLite","Enterprise",null,null,1,{"time":"2026-10-14T16:54:04.015251Z"},{"time":"2026-10-24T16:54:04.015251Z"},null,null,"56488eb8-2a1a-4913-a2e7-5f677e7e6dc2",null,null,{"clock_offset_us":-5029},{"clock_offset_us":-5029}]],"bindings":[{"kind":"uuid4","value":"1658ba10-dc64-43e7-894c-a6b996a3a33d"}],"sql_ref":"selectLicenses_12a382f","columns_ref":"licensesFields_c216326"},
{"rows":[],"bindings":[{"kind":"uuid4","value":"5a215cab-b77b-4bf8-afa1-c2b00d9699a4"}],"sql_ref":"selectLicenses_12a382f","columns_ref":"licensesFields_c216326"}
]`,
		},
		"TestCustomerLicenseStoreExcludesOtherProductsAndDeleted": {
			"saas": `[
{"rows":[[26,null,null,null,null,null,null,{"clock_offset_us":-4429},{"clock_offset_us":-4429}]],"bindings":[{"kind":"uuid4","value":"8d2f9e84-74f4-4352-9941-97c6b1f65cca"},{"kind":"timestamp","value":"2026-11-13 15:56:19.435723+00:00"},{"kind":"timestamp","value":"2026-11-13 17:56:19.435723+00:00"},{"kind":"uuid4","value":"5625fbfc-1bd5-4bb2-b063-261202dc7fd0"}],"sql_ref":"insertLicenses_21cd78d","columns_ref":"licensesFields_1886301"},
{"rows":[[27,null,null,null,null,null,null,{"clock_offset_us":-4429},{"clock_offset_us":-4429}]],"bindings":[{"kind":"uuid4","value":"4a84e159-d5fb-4093-ac87-0ee9ce33cd76"},{"kind":"timestamp","value":"2026-11-13 15:56:19.435723+00:00"},{"kind":"timestamp","value":"2026-11-13 18:56:19.435723+00:00"},{"kind":"uuid4","value":"5625fbfc-1bd5-4bb2-b063-261202dc7fd0"}],"sql_ref":"insertLicenses_54498f9","columns_ref":"licensesFields_1886301"},
{"affected":1,"sql":"UPDATE \"licenses\" AS \"license\" SET \"deleted_at\" = '{{timestamp}}' WHERE \"license\".\"deleted_at\" IS NULL AND (\"license\".\"id\" = 27)","bindings":[{"kind":"timestamp","value":"2026-11-13 16:56:19.44207+00:00"}]},
{"rows":[],"bindings":[{"kind":"uuid4","value":"5625fbfc-1bd5-4bb2-b063-261202dc7fd0"},{"kind":"timestamp","value":"2026-10-30 16:56:19.435723+00:00"},{"kind":"timestamp","value":"2026-11-13 16:56:19.435723+00:00"},{"kind":"timestamp","value":"2026-10-30 16:56:19.435723+00:00"}],"sql_ref":"selectLicenses_2a062ee","columns_ref":"licensesFields_c216326"},
{"rows":[],"bindings":[{"kind":"uuid4","value":"5625fbfc-1bd5-4bb2-b063-261202dc7fd0"},{"kind":"timestamp","value":"2026-11-13 16:56:19.435723+00:00"},{"kind":"timestamp","value":"2026-10-30 16:56:19.435723+00:00"}],"sql_ref":"selectLicenses_cbe3214","columns_ref":"licensesFields_c216326"},
{"rows":[],"bindings":[{"kind":"uuid4","value":"4a84e159-d5fb-4093-ac87-0ee9ce33cd76"}],"sql_ref":"selectLicenses_12a382f","columns_ref":"licensesFields_c216326"}
]`,
			"ee": `[
{"rows":[[23,null,null,null,null,null,null,{"clock_offset_us":-9446},{"clock_offset_us":-9446}]],"bindings":[{"kind":"uuid4","value":"cbe489a3-a16c-4d51-b926-7bbf00334a04"},{"kind":"timestamp","value":"2026-11-13 15:49:34.248795+00:00"},{"kind":"timestamp","value":"2026-11-13 17:49:34.248795+00:00"},{"kind":"uuid4","value":"f6f35ee5-c7be-4de6-8609-5a7ff384693f"}],"sql_ref":"insertLicenses_21cd78d","columns_ref":"licensesFields_1886301"},
{"rows":[[24,null,null,null,null,null,null,{"clock_offset_us":-9446},{"clock_offset_us":-9446}]],"bindings":[{"kind":"uuid4","value":"9f3b78f7-27fb-471c-a6b4-03a6b22c375e"},{"kind":"timestamp","value":"2026-11-13 15:49:34.248795+00:00"},{"kind":"timestamp","value":"2026-11-13 18:49:34.248795+00:00"},{"kind":"uuid4","value":"f6f35ee5-c7be-4de6-8609-5a7ff384693f"}],"sql_ref":"insertLicenses_54498f9","columns_ref":"licensesFields_1886301"},
{"affected":1,"sql":"UPDATE \"licenses\" AS \"license\" SET \"deleted_at\" = '{{timestamp}}' WHERE \"license\".\"deleted_at\" IS NULL AND (\"license\".\"id\" = 24)","bindings":[{"kind":"timestamp","value":"2026-11-13 16:49:34.262983+00:00"}]},
{"rows":[],"bindings":[{"kind":"uuid4","value":"f6f35ee5-c7be-4de6-8609-5a7ff384693f"},{"kind":"timestamp","value":"2026-10-30 16:49:34.248795+00:00"},{"kind":"timestamp","value":"2026-11-13 16:49:34.248795+00:00"},{"kind":"timestamp","value":"2026-10-30 16:49:34.248795+00:00"}],"sql_ref":"selectLicenses_2a062ee","columns_ref":"licensesFields_c216326"},
{"rows":[],"bindings":[{"kind":"uuid4","value":"f6f35ee5-c7be-4de6-8609-5a7ff384693f"},{"kind":"timestamp","value":"2026-11-13 16:49:34.248795+00:00"},{"kind":"timestamp","value":"2026-10-30 16:49:34.248795+00:00"}],"sql_ref":"selectLicenses_cbe3214","columns_ref":"licensesFields_c216326"},
{"rows":[],"bindings":[{"kind":"uuid4","value":"9f3b78f7-27fb-471c-a6b4-03a6b22c375e"}],"sql_ref":"selectLicenses_12a382f","columns_ref":"licensesFields_c216326"}
]`,
			"default": `[
{"rows":[[11,null,null,null,null,null,null,{"clock_offset_us":-5039},{"clock_offset_us":-5039}]],"bindings":[{"kind":"uuid4","value":"49bc4429-a9a0-4ff2-aaef-3586208a1744"},{"kind":"timestamp","value":"2026-11-13 15:54:04.032635+00:00"},{"kind":"timestamp","value":"2026-11-13 17:54:04.032635+00:00"},{"kind":"uuid4","value":"f92c2f6e-b5e2-4136-bebe-8e4f18072005"}],"sql_ref":"insertLicenses_21cd78d","columns_ref":"licensesFields_1886301"},
{"rows":[[12,null,null,null,null,null,null,{"clock_offset_us":-5039},{"clock_offset_us":-5039}]],"bindings":[{"kind":"uuid4","value":"e2096630-b814-481c-ae87-54e0e1368451"},{"kind":"timestamp","value":"2026-11-13 15:54:04.032635+00:00"},{"kind":"timestamp","value":"2026-11-13 18:54:04.032635+00:00"},{"kind":"uuid4","value":"f92c2f6e-b5e2-4136-bebe-8e4f18072005"}],"sql_ref":"insertLicenses_54498f9","columns_ref":"licensesFields_1886301"},
{"affected":1,"sql":"UPDATE \"licenses\" AS \"license\" SET \"deleted_at\" = '{{timestamp}}' WHERE \"license\".\"deleted_at\" IS NULL AND (\"license\".\"id\" = 12)","bindings":[{"kind":"timestamp","value":"2026-11-13 16:54:04.039266+00:00"}]},
{"rows":[],"bindings":[{"kind":"uuid4","value":"f92c2f6e-b5e2-4136-bebe-8e4f18072005"},{"kind":"timestamp","value":"2026-10-30 16:54:04.032635+00:00"},{"kind":"timestamp","value":"2026-11-13 16:54:04.032635+00:00"},{"kind":"timestamp","value":"2026-10-30 16:54:04.032635+00:00"}],"sql_ref":"selectLicenses_2a062ee","columns_ref":"licensesFields_c216326"},
{"rows":[],"bindings":[{"kind":"uuid4","value":"f92c2f6e-b5e2-4136-bebe-8e4f18072005"},{"kind":"timestamp","value":"2026-11-13 16:54:04.032635+00:00"},{"kind":"timestamp","value":"2026-10-30 16:54:04.032635+00:00"}],"sql_ref":"selectLicenses_cbe3214","columns_ref":"licensesFields_c216326"},
{"rows":[],"bindings":[{"kind":"uuid4","value":"e2096630-b814-481c-ae87-54e0e1368451"}],"sql_ref":"selectLicenses_12a382f","columns_ref":"licensesFields_c216326"}
]`,
		},
	},
})
