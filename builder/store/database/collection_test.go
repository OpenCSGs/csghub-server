package database_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestCollectionStore_CRUD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesCollection)
	ctx := context.TODO()

	store := database.NewCollectionStoreWithDB(db)

	_, err := store.CreateCollection(ctx, database.Collection{
		Namespace: "n",
		Name:      "col",
		Nickname:  "loc",
		UserID:    123,
	})
	require.Nil(t, err)

	dbc := &database.Collection{}
	err = db.Core.NewSelect().Model(dbc).Where("name=?", "col").Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "n", dbc.Namespace)
	require.Equal(t, "loc", dbc.Nickname)

	dbc.Nickname = "lll"
	_, err = store.UpdateCollection(ctx, *dbc)
	require.Nil(t, err)
	dbc = &database.Collection{}
	err = db.Core.NewSelect().Model(dbc).Where("name=?", "col").Scan(ctx)
	require.Nil(t, err)
	require.Equal(t, "lll", dbc.Nickname)

	col, err := store.FindById(ctx, dbc.ID)
	require.Nil(t, err)
	require.Equal(t, "n", col.Namespace)
	require.Equal(t, "lll", col.Nickname)

	err = store.DeleteCollection(ctx, col.ID, 123)
	require.Nil(t, err)
	dbc = &database.Collection{}
	err = db.Core.NewSelect().Model(dbc).Where("name=?", "col").Scan(ctx)
	require.NotNil(t, err)
}

func TestCollectionStore_CollectionRepo(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesCollection)
	ctx := context.TODO()

	store := database.NewCollectionStoreWithDB(db)

	dt := &database.Tag{}
	err := db.Core.NewInsert().Model(&database.Tag{
		Name:     "tag1",
		Category: "task",
	}).Scan(ctx, dt)
	require.Nil(t, err)
	tag1pk := dt.ID

	err = db.Core.NewInsert().Model(&database.Tag{
		Name:     "tag2",
		Category: "foo",
	}).Scan(ctx, dt)
	require.Nil(t, err)
	tag2pk := dt.ID

	dr := &database.Repository{}
	err = db.Core.NewInsert().Model(&database.Repository{
		Path: "foo/bar",
	}).Scan(ctx, dr)
	require.Nil(t, err)
	repopk := dr.ID

	for _, tpk := range []int64{tag1pk, tag2pk} {
		_, err = db.Core.NewInsert().Model(&database.RepositoryTag{
			RepositoryID: repopk,
			TagID:        tpk,
		}).Exec(ctx)
		require.Nil(t, err)
	}

	col, err := store.CreateCollection(ctx, database.Collection{
		Name:    "foo",
		Private: false,
	})
	require.Nil(t, err)
	err = store.AddCollectionRepos(ctx, []database.CollectionRepository{
		{CollectionID: col.ID, RepositoryID: repopk},
	})
	require.Nil(t, err)

	col, err = store.GetCollection(ctx, col.ID)
	require.Nil(t, err)
	require.Equal(t, 1, len(col.Repositories))
	require.Equal(t, "foo/bar", col.Repositories[0].Path)
	tags := []string{}
	for _, t := range col.Repositories[0].Tags {
		tags = append(tags, t.Name)
	}
	require.Equal(t, []string{"tag1"}, tags)

	err = store.RemoveCollectionRepos(ctx, []database.CollectionRepository{
		{CollectionID: col.ID, RepositoryID: repopk},
	})
	require.Nil(t, err)
	col, err = store.GetCollection(ctx, col.ID)
	require.Nil(t, err)
	require.Equal(t, 0, len(col.Repositories))

}

func TestCollectionStore_GetCollections(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesCollection)
	ctx := context.TODO()

	store := database.NewCollectionStoreWithDB(db)

	collections := []*database.Collection{
		{Name: "col1-1", Private: false, Likes: 20},
		{Name: "col1-2", Username: "user", Private: true, Likes: 40},
		{Name: "col1-3", Private: false, Likes: 50},
		{Name: "col2-1", Private: false, Likes: 30},
	}

	for _, col := range collections {
		dc, err := store.CreateCollection(ctx, *col)
		col.ID = dc.ID
		require.Nil(t, err)
	}

	names := func(cs []database.Collection) []string {
		names := []string{}
		for _, c := range cs {
			names = append(names, c.Name)
		}
		return names
	}
	cs, total, err := store.GetCollections(ctx, &types.CollectionFilter{}, 10, 1)
	require.Nil(t, err)
	require.Equal(t, 3, total)
	require.Equal(t, []string{"col1-1", "col1-3", "col2-1"}, names(cs))

	cs, total, err = store.GetCollections(ctx, &types.CollectionFilter{Username: "user"}, 10, 1)
	require.Nil(t, err)
	require.Equal(t, 4, total)
	require.Equal(t, []string{"col1-1", "col1-2", "col1-3", "col2-1"}, names(cs))

	cs, total, err = store.GetCollections(ctx, &types.CollectionFilter{
		Search: "cOl1",
	}, 10, 1)
	require.Nil(t, err)
	require.Equal(t, 2, total)
	require.Equal(t, []string{"col1-1", "col1-3"}, names(cs))

	cs, total, err = store.GetCollections(ctx, &types.CollectionFilter{
		Sort: "most_favorite",
	}, 10, 1)
	require.Nil(t, err)
	require.Equal(t, 3, total)
	require.Equal(t, []string{"col1-3", "col2-1", "col1-1"}, names(cs))

	weights := []int{3, 2, 11, 7}
	scores := []float64{150, 13, 12, 11}
	for i, col := range collections {

		repo := &database.Repository{
			Path:    fmt.Sprintf("foo/bar%d", i),
			GitPath: fmt.Sprintf("foo/bar%d", i),
		}
		err := db.Core.NewInsert().Model(repo).Scan(ctx, repo)
		require.Nil(t, err)
		err = store.AddCollectionRepos(ctx, []database.CollectionRepository{
			{CollectionID: col.ID, RepositoryID: repo.ID},
		})
		require.Nil(t, err)

		_, err = db.Core.NewInsert().Model(&database.RecomOpWeight{
			RepositoryID: repo.ID,
			Weight:       weights[i],
		}).Exec(ctx)
		require.Nil(t, err)

		_, err = db.Core.NewInsert().Model(&database.RecomRepoScore{
			RepositoryID: repo.ID,
			Score:        scores[i],
		}).Exec(ctx)
		require.Nil(t, err)

	}
	cs, total, err = store.GetCollections(ctx, &types.CollectionFilter{
		Sort: "trending",
	}, 10, 1)
	require.Nil(t, err)
	require.Equal(t, 3, total)
	require.Equal(t, []string{"col1-1", "col1-3", "col2-1"}, names(cs))

	cs, total, err = store.GetCollections(ctx, &types.CollectionFilter{
		Sort:     "trending",
		Username: "user",
	}, 10, 1)
	require.Nil(t, err)
	require.Equal(t, 4, total)
	require.Equal(t, []string{"col1-1", "col1-3", "col2-1", "col1-2"}, names(cs))

}

func TestCollectionStore_ByUserLikesOrgs(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesCollection)
	ctx := context.TODO()

	store := database.NewCollectionStoreWithDB(db)

	collections := []*database.Collection{
		{Name: "col1-1", Private: false, Namespace: "ns"},
		{Name: "col1-2", Private: false, Namespace: "ns"},
		{Name: "col1-3", Private: true, Namespace: "ns2"},
		{Name: "col2-1", Private: false, Namespace: "ns"},
	}

	for _, col := range collections {
		dc, err := store.CreateCollection(ctx, *col)
		col.ID = dc.ID
		require.Nil(t, err)
	}

	_, err := db.Core.NewInsert().Model(&database.UserLike{
		UserID:       123,
		CollectionID: collections[0].ID,
	}).Exec(ctx)
	require.Nil(t, err)

	_, err = db.Core.NewInsert().Model(&database.UserLike{
		UserID:       123,
		CollectionID: collections[3].ID,
	}).Exec(ctx)
	require.Nil(t, err)
	_, err = db.Core.NewInsert().Model(&database.UserLike{
		UserID:       123,
		CollectionID: collections[1].ID,
		DeletedAt:    time.Now(),
	}).Exec(ctx)
	require.Nil(t, err)

	cs, total, err := store.ByUserLikes(ctx, 123, 10, 1)
	require.Nil(t, err)
	require.Equal(t, 2, total)
	names := []string{}
	for _, c := range cs {
		names = append(names, c.Name)
	}
	require.ElementsMatch(t, []string{"col1-1", "col2-1"}, names)

	cs, total, err = store.ByUserOrgs(ctx, "ns2", 10, 1, false)
	require.Nil(t, err)
	require.Equal(t, 1, total)
	names = []string{}
	for _, c := range cs {
		names = append(names, c.Name)
	}
	require.Equal(t, []string{"col1-3"}, names)

	_, total, err = store.ByUserOrgs(ctx, "ns2", 10, 1, true)
	require.Nil(t, err)
	require.Equal(t, 0, total)

}

func TestCollectionStore_GetCollectionRepos(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesCollection)
	ctx := context.TODO()

	store := database.NewCollectionStoreWithDB(db)

	collection := &database.Collection{
		Name:    "col1",
		Private: false,
	}
	dc, err := store.CreateCollection(ctx, *collection)
	collection.ID = dc.ID
	require.Nil(t, err)

	repo := &database.Repository{
		Path: "foo/bar",
	}
	err = db.Core.NewInsert().Model(repo).Scan(ctx, repo)
	require.Nil(t, err)

	err = store.AddCollectionRepos(ctx, []database.CollectionRepository{
		{CollectionID: collection.ID, RepositoryID: repo.ID},
	})
	require.Nil(t, err)

	repos, err := store.GetCollectionRepos(ctx, collection.ID)
	require.Nil(t, err)
	require.Equal(t, 1, len(repos))
	require.Equal(t, collection.ID, repos[0].CollectionID)
	require.Equal(t, repo.ID, repos[0].RepositoryID)
	require.Equal(t, "", repos[0].Remark)
}

func TestCollectionStore_ByUsername(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesCollection)
	ctx := context.TODO()

	store := database.NewCollectionStoreWithDB(db)

	collection := &database.Collection{
		Name:     "col1",
		Private:  false,
		Username: "user",
	}
	dc, err := store.CreateCollection(ctx, *collection)
	collection.ID = dc.ID
	require.Nil(t, err)

	repo := &database.Repository{
		Path: "foo/bar",
	}
	err = db.Core.NewInsert().Model(repo).Scan(ctx, repo)
	require.Nil(t, err)

	err = store.AddCollectionRepos(ctx, []database.CollectionRepository{
		{CollectionID: collection.ID, RepositoryID: repo.ID},
	})
	require.Nil(t, err)

	cs, total, err := store.ByUsername(ctx, "user", 10, 1, false)
	require.Nil(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, collection.ID, cs[0].ID)
	require.Equal(t, repo.ID, cs[0].Repositories[0].ID)
	require.Equal(t, "user", cs[0].Username)
}

// TestCollectionStore_UpdateCollectionRepo owns setup and SQL expectations for each selected scenario.
func TestCollectionStore_UpdateCollectionRepo(t *testing.T) {
	t.Parallel()
	sqlFixturesCollection.RunCases(t, func(t *testing.T) []testutil.SQLFixtureCase {
		var fixtureCases []testutil.SQLFixtureCase

		db := newFixtureStoreDB(t, sqlFixturesCollection)
		ctx := context.TODO()

		store := database.NewCollectionStoreWithDB(db)

		collection := &database.Collection{
			Name:    "col1",
			Private: false,
		}
		dc, err := store.CreateCollection(ctx, *collection)
		collection.ID = dc.ID
		require.Nil(t, err)

		repo := &database.Repository{
			Path: "foo/bar",
		}
		err = db.Core.NewInsert().Model(repo).Scan(ctx, repo)
		require.Nil(t, err)

		err = store.AddCollectionRepos(ctx, []database.CollectionRepository{
			{CollectionID: collection.ID, RepositoryID: repo.ID},
		})
		require.Nil(t, err)

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "add remark", Run: func() {
			err = store.UpdateCollectionRepo(ctx, database.CollectionRepository{
				CollectionID: collection.ID,
				RepositoryID: repo.ID,
				Remark:       "test remark",
			})
			require.Nil(t, err)

			repos, err := store.GetCollectionRepos(ctx, collection.ID)
			require.Nil(t, err)
			require.Equal(t, 1, len(repos))
			require.Equal(t, "test remark", repos[0].Remark)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "update remark", Run: func() {
			err = store.UpdateCollectionRepo(ctx, database.CollectionRepository{
				CollectionID: collection.ID,
				RepositoryID: repo.ID,
				Remark:       "test remark 2",
			})
			require.Nil(t, err)

			repos, err := store.GetCollectionRepos(ctx, collection.ID)
			require.Nil(t, err)
			require.Equal(t, 1, len(repos))
			require.Equal(t, "test remark 2", repos[0].Remark)
		}})

		fixtureCases = append(fixtureCases, testutil.SQLFixtureCase{Name: "delete remark", Run: func() {
			err = store.UpdateCollectionRepo(ctx, database.CollectionRepository{
				CollectionID: collection.ID,
				RepositoryID: repo.ID,
				Remark:       "",
			})
			require.Nil(t, err)

			repos, err := store.GetCollectionRepos(ctx, collection.ID)
			require.Nil(t, err)
			require.Equal(t, 1, len(repos))
			require.Equal(t, "", repos[0].Remark)
		}})
		return fixtureCases
	})
}

// sqlFixturesCollection shares exact SQL and columns and decodes only the selected test.
var sqlFixturesCollection = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectRepositories_82256e3":           `SELECT "repository"."id", "repository"."download_count", "repository"."likes", "repository"."path", "repository"."private", "repository"."repository_type", "repository"."updated_at", "repository"."created_at", "repository"."user_id", "repository"."name", "repository"."nickname", "repository"."description" FROM "repositories" AS "repository" WHERE (repository.id IN (NULL)) AND "repository"."deleted_at" IS NULL ORDER BY "updated_at" DESC`,
		"insertRepositories_6b601e5":           `INSERT INTO "repositories" ("id", "user_id", "path", "git_path", "name", "nickname", "description", "private", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "default_branch", "likes", "download_count", "repository_type", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "migrated", "hashed", "org_inherit_blocked", "xnet_enabled", "current_xnet_migration_task_id", "xnet_migration_intent", "created_at", "updated_at") VALUES (DEFAULT, 0, 'foo/bar', '', '', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, FALSE, FALSE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "description", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "likes", "download_count", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "org_inherit_blocked", "xnet_migration_intent", "created_at", "updated_at"`,
		"selectCollections_baea24e":            `SELECT "collection"."id", "collection"."namespace", "collection"."username", "collection"."user_id", "collection"."name", "collection"."theme", "collection"."nickname", "collection"."description", "collection"."private", "collection"."likes", "collection"."deleted_at", "collection"."created_at", "collection"."updated_at" FROM "collections" AS "collection" WHERE (name='col') AND "collection"."deleted_at" IS NULL`,
		"selectCollections_ffa22b3":            `SELECT "collection"."id", "collection"."namespace", "collection"."username", "collection"."user_id", "collection"."name", "collection"."theme", "collection"."nickname", "collection"."description", "collection"."private", "collection"."likes", "collection"."deleted_at", "collection"."created_at", "collection"."updated_at" FROM "collections" AS "collection" WHERE (id =2) AND "collection"."deleted_at" IS NULL`,
		"selectRepositories_6953c62":           `SELECT "collection_repository"."collection_id", "repository"."id", "repository"."download_count", "repository"."likes", "repository"."path", "repository"."private", "repository"."repository_type", "repository"."updated_at", "repository"."created_at", "repository"."user_id", "repository"."name", "repository"."nickname", "repository"."description" FROM "repositories" AS "repository" JOIN "collection_repositories" AS "collection_repository" ON ("collection_repository"."collection_id") IN (2) WHERE ("repository"."id" = "collection_repository"."repository_id") AND "repository"."deleted_at" IS NULL ORDER BY updated_at DESC`,
		"insertCollections_8192a31":            `INSERT INTO "collections" ("id", "namespace", "username", "user_id", "name", "theme", "nickname", "description", "private", "likes", "deleted_at", "created_at", "updated_at") VALUES (DEFAULT, '', '', 0, 'col1', '', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "description", "likes", "deleted_at", "created_at", "updated_at"`,
		"selectCollections_9cbf23e":            `SELECT count(*) FROM "collections" AS "collection" WHERE (collection.private = FALSE) AND "collection"."deleted_at" IS NULL`,
		"withStatement_fe7adcd":                `WITH "rn_repositories" AS (SELECT "cr"."collection_id", repository.id as repository_id, ROW_NUMBER() OVER (PARTITION BY cr.collection_id ORDER BY repository.updated_at DESC) AS rn FROM repositories AS repository JOIN collection_repositories AS cr ON repository.id = cr.repository_id WHERE (repository.private = FALSE)) SELECT * FROM rn_repositories WHERE (rn <= 3) AND (collection_id IN (3, 5, 6))`,
		"selectCollectionRepositories_d0c2df8": `SELECT "collection_repository"."id", "collection_repository"."collection_id", "collection_repository"."repository_id", "collection_repository"."remark", "collection_repository"."created_at", "collection_repository"."updated_at" FROM "collection_repositories" AS "collection_repository" WHERE (collection_id = 13)`,
	},
	Columns: map[string][]string{
		"collectionsFields_f8a5a90":  {"id", "description", "likes", "deleted_at", "created_at", "updated_at"},
		"collectionsFields_1287b91":  {"id", "namespace", "username", "user_id", "name", "theme", "nickname", "description", "private", "likes", "deleted_at", "created_at", "updated_at"},
		"repositoriesFields_e608d00": {"id", "download_count", "likes", "path", "private", "repository_type", "updated_at", "created_at", "user_id", "name", "nickname", "description"},
		"repositoriesFields_18939ad": {"id", "description", "pending_publish", "labels", "license", "compliance_status", "commercial_permission", "readme", "likes", "download_count", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "org_inherit_blocked", "xnet_migration_intent", "created_at", "updated_at"},
		"repositoriesFields_a767510": {"collection_id", "id", "download_count", "likes", "path", "private", "repository_type", "updated_at", "created_at", "user_id", "name", "nickname", "description"},
		"tagsFields_4660b54":         {"repository_id", "id", "name", "category", "group", "scope", "built_in", "show_name", "i18n_key", "created_at", "updated_at"},
		"collectionsFields_46c4b57":  {"id", "namespace", "username", "user_id", "name", "theme", "nickname", "description", "private", "likes", "deleted_at", "created_at", "updated_at", "popularity"},
	},
	Tests: map[string]map[string]string{
		"TestCollectionStore_ByUserLikesOrgs": {
			"default": `[
{"sql":"INSERT INTO \"collections\" (\"id\", \"namespace\", \"username\", \"user_id\", \"name\", \"theme\", \"nickname\", \"description\", \"private\", \"likes\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns', '', 0, 'col1-1', '', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"likes\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[7,null,null,null,{"time":"2026-11-04T17:18:41.324697Z"},{"time":"2026-11-04T17:18:41.324697Z"}]],"columns_ref":"collectionsFields_f8a5a90"},
{"sql":"INSERT INTO \"collections\" (\"id\", \"namespace\", \"username\", \"user_id\", \"name\", \"theme\", \"nickname\", \"description\", \"private\", \"likes\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns', '', 0, 'col1-2', '', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"likes\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[8,null,null,null,{"time":"2026-11-04T17:18:41.324697Z"},{"time":"2026-11-04T17:18:41.324697Z"}]],"columns_ref":"collectionsFields_f8a5a90"},
{"sql":"INSERT INTO \"collections\" (\"id\", \"namespace\", \"username\", \"user_id\", \"name\", \"theme\", \"nickname\", \"description\", \"private\", \"likes\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns2', '', 0, 'col1-3', '', '', DEFAULT, TRUE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"likes\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[9,null,null,null,{"time":"2026-11-04T17:18:41.324697Z"},{"time":"2026-11-04T17:18:41.324697Z"}]],"columns_ref":"collectionsFields_f8a5a90"},
{"sql":"INSERT INTO \"collections\" (\"id\", \"namespace\", \"username\", \"user_id\", \"name\", \"theme\", \"nickname\", \"description\", \"private\", \"likes\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ns', '', 0, 'col2-1', '', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"likes\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[10,null,null,null,{"time":"2026-11-04T17:18:41.324697Z"},{"time":"2026-11-04T17:18:41.324697Z"}]],"columns_ref":"collectionsFields_f8a5a90"},
{"sql":"INSERT INTO \"user_likes\" (\"id\", \"user_id\", \"repo_id\", \"collection_id\", \"deleted_at\") VALUES (DEFAULT, 123, 0, 7, DEFAULT) RETURNING \"id\", \"deleted_at\"","columns":["id","deleted_at"],"rows":[[1,null]]},
{"sql":"INSERT INTO \"user_likes\" (\"id\", \"user_id\", \"repo_id\", \"collection_id\", \"deleted_at\") VALUES (DEFAULT, 123, 0, 10, DEFAULT) RETURNING \"id\", \"deleted_at\"","columns":["id","deleted_at"],"rows":[[2,null]]},
{"sql":"INSERT INTO \"user_likes\" (\"id\", \"user_id\", \"repo_id\", \"collection_id\", \"deleted_at\") VALUES (DEFAULT, 123, 0, 8, '{{timestamp}}') RETURNING \"id\"","columns":["id"],"rows":[[3]]},
{"sql":"SELECT \"collection\".\"id\", \"collection\".\"namespace\", \"collection\".\"username\", \"collection\".\"user_id\", \"collection\".\"name\", \"collection\".\"theme\", \"collection\".\"nickname\", \"collection\".\"description\", \"collection\".\"private\", \"collection\".\"likes\", \"collection\".\"deleted_at\", \"collection\".\"created_at\", \"collection\".\"updated_at\" FROM \"collections\" AS \"collection\" WHERE (collection.id in (select collection_id from user_likes where user_id=123 and deleted_at is NULL)) AND \"collection\".\"deleted_at\" IS NULL ORDER BY \"collection\".\"created_at\" DESC LIMIT 10","columns_ref":"collectionsFields_1287b91","rows":[
  [7,"ns","",0,"col1-1","","",null,false,null,null,{"time":"2026-11-04T17:18:41.324697Z"},{"time":"2026-11-04T17:18:41.324697Z"}],
  [10,"ns","",0,"col2-1","","",null,false,null,null,{"time":"2026-11-04T17:18:41.324697Z"},{"time":"2026-11-04T17:18:41.324697Z"}]
]},
{"sql":"SELECT count(*) FROM \"collections\" AS \"collection\" WHERE (collection.id in (select collection_id from user_likes where user_id=123 and deleted_at is NULL)) AND \"collection\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[2]]},
{"sql":"WITH \"rn_repositories\" AS (SELECT \"cr\".\"collection_id\", repository.id as repository_id, ROW_NUMBER() OVER (PARTITION BY cr.collection_id ORDER BY repository.updated_at DESC) AS rn FROM repositories AS repository JOIN collection_repositories AS cr ON repository.id = cr.repository_id WHERE (repository.private = FALSE)) SELECT * FROM rn_repositories WHERE (rn <= 3) AND (collection_id IN (7, 10))","columns":["collection_id","repository_id","rn"]},
{"sql_ref":"selectRepositories_82256e3","columns_ref":"repositoriesFields_e608d00"},
{"sql":"SELECT \"collection\".\"id\", \"collection\".\"namespace\", \"collection\".\"username\", \"collection\".\"user_id\", \"collection\".\"name\", \"collection\".\"theme\", \"collection\".\"nickname\", \"collection\".\"description\", \"collection\".\"private\", \"collection\".\"likes\", \"collection\".\"deleted_at\", \"collection\".\"created_at\", \"collection\".\"updated_at\" FROM \"collections\" AS \"collection\" WHERE (collection.namespace = 'ns2') AND \"collection\".\"deleted_at\" IS NULL ORDER BY \"collection\".\"created_at\" DESC LIMIT 10","rows":[[9,"ns2","",0,"col1-3","","",null,true,null,null,{"time":"2026-11-04T17:18:41.324697Z"},{"time":"2026-11-04T17:18:41.324697Z"}]],"columns_ref":"collectionsFields_1287b91"},
{"sql":"SELECT count(*) FROM \"collections\" AS \"collection\" WHERE (collection.namespace = 'ns2') AND \"collection\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"WITH \"rn_repositories\" AS (SELECT \"cr\".\"collection_id\", repository.id as repository_id, ROW_NUMBER() OVER (PARTITION BY cr.collection_id ORDER BY repository.updated_at DESC) AS rn FROM repositories AS repository JOIN collection_repositories AS cr ON repository.id = cr.repository_id) SELECT * FROM rn_repositories WHERE (rn <= 3) AND (collection_id IN (9))","columns":["collection_id","repository_id","rn"]},
{"sql_ref":"selectRepositories_82256e3","columns_ref":"repositoriesFields_e608d00"},
{"sql":"SELECT \"collection\".\"id\", \"collection\".\"namespace\", \"collection\".\"username\", \"collection\".\"user_id\", \"collection\".\"name\", \"collection\".\"theme\", \"collection\".\"nickname\", \"collection\".\"description\", \"collection\".\"private\", \"collection\".\"likes\", \"collection\".\"deleted_at\", \"collection\".\"created_at\", \"collection\".\"updated_at\" FROM \"collections\" AS \"collection\" WHERE (collection.namespace = 'ns2') AND (collection.private = FALSE) AND \"collection\".\"deleted_at\" IS NULL ORDER BY \"collection\".\"created_at\" DESC LIMIT 10","columns_ref":"collectionsFields_1287b91"},
{"sql":"SELECT count(*) FROM \"collections\" AS \"collection\" WHERE (collection.namespace = 'ns2') AND (collection.private = FALSE) AND \"collection\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[0]]},
{"sql":"WITH \"rn_repositories\" AS (SELECT \"cr\".\"collection_id\", repository.id as repository_id, ROW_NUMBER() OVER (PARTITION BY cr.collection_id ORDER BY repository.updated_at DESC) AS rn FROM repositories AS repository JOIN collection_repositories AS cr ON repository.id = cr.repository_id) SELECT * FROM rn_repositories WHERE (rn <= 3) AND (collection_id IN (NULL))","columns":["collection_id","repository_id","rn"]},
{"sql_ref":"selectRepositories_82256e3","columns_ref":"repositoriesFields_e608d00"}
]`,
		},
		"TestCollectionStore_ByUsername": {
			"default": `[
{"sql":"INSERT INTO \"collections\" (\"id\", \"namespace\", \"username\", \"user_id\", \"name\", \"theme\", \"nickname\", \"description\", \"private\", \"likes\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', 'user', 0, 'col1', '', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"likes\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[12,null,null,null,{"time":"2026-11-04T17:18:41.39721Z"},{"time":"2026-11-04T17:18:41.39721Z"}]],"columns_ref":"collectionsFields_f8a5a90"},
{"rows":[[16,null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:18:41.39721Z"},{"time":"2026-11-04T17:18:41.39721Z"}]],"sql_ref":"insertRepositories_6b601e5","columns_ref":"repositoriesFields_18939ad"},
{"sql":"INSERT INTO \"collection_repositories\" (\"id\", \"collection_id\", \"repository_id\", \"remark\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 12, 16, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"remark\", \"created_at\", \"updated_at\"","columns":["id","remark","created_at","updated_at"],"rows":[[7,"",{"time":"2026-11-04T17:18:41.39721Z"},{"time":"2026-11-04T17:18:41.39721Z"}]]},
{"sql":"SELECT \"collection\".\"id\", \"collection\".\"namespace\", \"collection\".\"username\", \"collection\".\"user_id\", \"collection\".\"name\", \"collection\".\"theme\", \"collection\".\"nickname\", \"collection\".\"description\", \"collection\".\"private\", \"collection\".\"likes\", \"collection\".\"deleted_at\", \"collection\".\"created_at\", \"collection\".\"updated_at\" FROM \"collections\" AS \"collection\" WHERE (collection.username = 'user') AND \"collection\".\"deleted_at\" IS NULL ORDER BY \"collection\".\"created_at\" DESC LIMIT 10","rows":[[12,"","user",0,"col1","","",null,false,null,null,{"time":"2026-11-04T17:18:41.39721Z"},{"time":"2026-11-04T17:18:41.39721Z"}]],"columns_ref":"collectionsFields_1287b91"},
{"sql":"SELECT \"collection_repository\".\"collection_id\", \"repository\".\"id\", \"repository\".\"download_count\", \"repository\".\"likes\", \"repository\".\"path\", \"repository\".\"private\", \"repository\".\"repository_type\", \"repository\".\"updated_at\", \"repository\".\"created_at\", \"repository\".\"user_id\", \"repository\".\"name\", \"repository\".\"nickname\", \"repository\".\"description\" FROM \"repositories\" AS \"repository\" JOIN \"collection_repositories\" AS \"collection_repository\" ON (\"collection_repository\".\"collection_id\") IN (12) WHERE (\"repository\".\"id\" = \"collection_repository\".\"repository_id\") AND \"repository\".\"deleted_at\" IS NULL ORDER BY updated_at DESC LIMIT 3","rows":[[12,16,null,null,"foo/bar",false,"",{"time":"2026-11-04T17:18:41.39721Z"},{"time":"2026-11-04T17:18:41.39721Z"},0,"","",null]],"columns_ref":"repositoriesFields_a767510"},
{"sql":"SELECT \"repository_tag\".\"repository_id\", \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" JOIN \"repository_tags\" AS \"repository_tag\" ON (\"repository_tag\".\"repository_id\") IN (16) WHERE (\"tag\".\"id\" = \"repository_tag\".\"tag_id\") AND (category = 'task')","columns_ref":"tagsFields_4660b54"},
{"sql":"SELECT count(*) FROM \"collections\" AS \"collection\" WHERE (collection.username = 'user') AND \"collection\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]}
]`,
		},
		"TestCollectionStore_CRUD": {
			"default": `[
{"sql":"INSERT INTO \"collections\" (\"id\", \"namespace\", \"username\", \"user_id\", \"name\", \"theme\", \"nickname\", \"description\", \"private\", \"likes\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'n', '', 123, 'col', '', 'loc', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"likes\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[1,null,null,null,{"time":"2026-11-04T17:18:41.219387Z"},{"time":"2026-11-04T17:18:41.219387Z"}]],"columns_ref":"collectionsFields_f8a5a90"},
{"rows":[[1,"n","",123,"col","","loc",null,false,null,null,{"time":"2026-11-04T17:18:41.219387Z"},{"time":"2026-11-04T17:18:41.219387Z"}]],"sql_ref":"selectCollections_baea24e","columns_ref":"collectionsFields_1287b91"},
{"sql":"UPDATE \"collections\" AS \"collection\" SET \"namespace\" = 'n', \"username\" = '', \"user_id\" = 123, \"name\" = 'col', \"theme\" = '', \"nickname\" = 'lll', \"description\" = NULL, \"private\" = FALSE, \"likes\" = NULL, \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE \"collection\".\"deleted_at\" IS NULL AND (\"collection\".\"id\" = 1)","affected":1},
{"rows":[[1,"n","",123,"col","","lll",null,false,null,null,{"time":"2026-11-04T17:18:41.219387Z"},{"time":"2026-11-04T17:18:41.221455Z"}]],"sql_ref":"selectCollections_baea24e","columns_ref":"collectionsFields_1287b91"},
{"sql":"SELECT \"collection\".\"id\", \"collection\".\"namespace\", \"collection\".\"username\", \"collection\".\"user_id\", \"collection\".\"name\", \"collection\".\"theme\", \"collection\".\"nickname\", \"collection\".\"description\", \"collection\".\"private\", \"collection\".\"likes\", \"collection\".\"deleted_at\", \"collection\".\"created_at\", \"collection\".\"updated_at\" FROM \"collections\" AS \"collection\" WHERE (id =1) AND \"collection\".\"deleted_at\" IS NULL","rows":[[1,"n","",123,"col","","lll",null,false,null,null,{"time":"2026-11-04T17:18:41.219387Z"},{"time":"2026-11-04T17:18:41.221455Z"}]],"columns_ref":"collectionsFields_1287b91"},
{"sql":"DELETE FROM \"collections\" AS \"collection\" WHERE (id =1) AND (user_id =123)","affected":1},
{"sql_ref":"selectCollections_baea24e","columns_ref":"collectionsFields_1287b91"}
]`,
		},
		"TestCollectionStore_CollectionRepo": {
			"default": `[
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag1', 'task', '', '', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[321,{"time":"2026-11-04T17:18:41.248782Z"},{"time":"2026-11-04T17:18:41.248782Z"}]]},
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag2', 'foo', '', '', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[322,{"time":"2026-11-04T17:18:41.248782Z"},{"time":"2026-11-04T17:18:41.248782Z"}]]},
{"rows":[[10,null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:18:41.248782Z"},{"time":"2026-11-04T17:18:41.248782Z"}]],"sql_ref":"insertRepositories_6b601e5","columns_ref":"repositoriesFields_18939ad"},
{"sql":"INSERT INTO \"repository_tags\" (\"id\", \"repository_id\", \"tag_id\", \"source\", \"count\") VALUES (DEFAULT, 10, 321, DEFAULT, DEFAULT) RETURNING \"id\", \"source\", \"count\"","columns":["id","source","count"],"rows":[[9,"auto",1]]},
{"sql":"INSERT INTO \"repository_tags\" (\"id\", \"repository_id\", \"tag_id\", \"source\", \"count\") VALUES (DEFAULT, 10, 322, DEFAULT, DEFAULT) RETURNING \"id\", \"source\", \"count\"","columns":["id","source","count"],"rows":[[10,"auto",1]]},
{"sql":"INSERT INTO \"collections\" (\"id\", \"namespace\", \"username\", \"user_id\", \"name\", \"theme\", \"nickname\", \"description\", \"private\", \"likes\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', '', 0, 'foo', '', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"likes\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[2,null,null,null,{"time":"2026-11-04T17:18:41.248782Z"},{"time":"2026-11-04T17:18:41.248782Z"}]],"columns_ref":"collectionsFields_f8a5a90"},
{"sql":"INSERT INTO \"collection_repositories\" (\"id\", \"collection_id\", \"repository_id\", \"remark\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2, 10, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"remark\", \"created_at\", \"updated_at\"","columns":["id","remark","created_at","updated_at"],"rows":[[1,"",{"time":"2026-11-04T17:18:41.248782Z"},{"time":"2026-11-04T17:18:41.248782Z"}]]},
{"rows":[[2,"","",0,"foo","","",null,false,null,null,{"time":"2026-11-04T17:18:41.248782Z"},{"time":"2026-11-04T17:18:41.248782Z"}]],"sql_ref":"selectCollections_ffa22b3","columns_ref":"collectionsFields_1287b91"},
{"rows":[[2,10,null,null,"foo/bar",false,"",{"time":"2026-11-04T17:18:41.248782Z"},{"time":"2026-11-04T17:18:41.248782Z"},0,"","",null]],"sql_ref":"selectRepositories_6953c62","columns_ref":"repositoriesFields_a767510"},
{"sql":"SELECT \"repository_tag\".\"repository_id\", \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" JOIN \"repository_tags\" AS \"repository_tag\" ON (\"repository_tag\".\"repository_id\") IN (10) WHERE (\"tag\".\"id\" = \"repository_tag\".\"tag_id\") AND (category = 'task')","rows":[[10,321,"tag1","task","","",false,"","",{"time":"2026-11-04T17:18:41.248782Z"},{"time":"2026-11-04T17:18:41.248782Z"}]],"columns_ref":"tagsFields_4660b54"},
{"sql":"DELETE FROM \"collection_repositories\" AS \"collection_repository\" WHERE (collection_id = 2 AND repository_id = 10)","affected":1},
{"rows":[[2,"","",0,"foo","","",null,false,null,null,{"time":"2026-11-04T17:18:41.248782Z"},{"time":"2026-11-04T17:18:41.248782Z"}]],"sql_ref":"selectCollections_ffa22b3","columns_ref":"collectionsFields_1287b91"},
{"sql_ref":"selectRepositories_6953c62","columns_ref":"repositoriesFields_a767510"}
]`,
		},
		"TestCollectionStore_GetCollectionRepos": {
			"default": `[
{"rows":[[11,null,null,null,{"time":"2026-11-04T17:18:41.359588Z"},{"time":"2026-11-04T17:18:41.359588Z"}]],"sql_ref":"insertCollections_8192a31","columns_ref":"collectionsFields_f8a5a90"},
{"rows":[[15,null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:18:41.359588Z"},{"time":"2026-11-04T17:18:41.359588Z"}]],"sql_ref":"insertRepositories_6b601e5","columns_ref":"repositoriesFields_18939ad"},
{"sql":"INSERT INTO \"collection_repositories\" (\"id\", \"collection_id\", \"repository_id\", \"remark\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 11, 15, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"remark\", \"created_at\", \"updated_at\"","columns":["id","remark","created_at","updated_at"],"rows":[[6,"",{"time":"2026-11-04T17:18:41.359588Z"},{"time":"2026-11-04T17:18:41.359588Z"}]]},
{"sql":"SELECT \"collection_repository\".\"id\", \"collection_repository\".\"collection_id\", \"collection_repository\".\"repository_id\", \"collection_repository\".\"remark\", \"collection_repository\".\"created_at\", \"collection_repository\".\"updated_at\" FROM \"collection_repositories\" AS \"collection_repository\" WHERE (collection_id = 11)","columns":["id","collection_id","repository_id","remark","created_at","updated_at"],"rows":[[6,11,15,"",{"time":"2026-11-04T17:18:41.359588Z"},{"time":"2026-11-04T17:18:41.359588Z"}]]}
]`,
		},
		"TestCollectionStore_GetCollections": {
			"default": `[
{"sql":"INSERT INTO \"collections\" (\"id\", \"namespace\", \"username\", \"user_id\", \"name\", \"theme\", \"nickname\", \"description\", \"private\", \"likes\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', '', 0, 'col1-1', '', '', DEFAULT, FALSE, 20, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","description","deleted_at","created_at","updated_at"],"rows":[[3,null,null,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}]]},
{"sql":"INSERT INTO \"collections\" (\"id\", \"namespace\", \"username\", \"user_id\", \"name\", \"theme\", \"nickname\", \"description\", \"private\", \"likes\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', 'user', 0, 'col1-2', '', '', DEFAULT, TRUE, 40, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","description","deleted_at","created_at","updated_at"],"rows":[[4,null,null,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}]]},
{"sql":"INSERT INTO \"collections\" (\"id\", \"namespace\", \"username\", \"user_id\", \"name\", \"theme\", \"nickname\", \"description\", \"private\", \"likes\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', '', 0, 'col1-3', '', '', DEFAULT, FALSE, 50, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","description","deleted_at","created_at","updated_at"],"rows":[[5,null,null,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}]]},
{"sql":"INSERT INTO \"collections\" (\"id\", \"namespace\", \"username\", \"user_id\", \"name\", \"theme\", \"nickname\", \"description\", \"private\", \"likes\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', '', 0, 'col2-1', '', '', DEFAULT, FALSE, 30, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","description","deleted_at","created_at","updated_at"],"rows":[[6,null,null,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}]]},
{"sql":"SELECT \"collection\".\"id\", \"collection\".\"namespace\", \"collection\".\"username\", \"collection\".\"user_id\", \"collection\".\"name\", \"collection\".\"theme\", \"collection\".\"nickname\", \"collection\".\"description\", \"collection\".\"private\", \"collection\".\"likes\", \"collection\".\"deleted_at\", \"collection\".\"created_at\", \"collection\".\"updated_at\" FROM \"collections\" AS \"collection\" WHERE (collection.private = FALSE) AND \"collection\".\"deleted_at\" IS NULL LIMIT 10","columns_ref":"collectionsFields_1287b91","rows":[
  [3,"","",0,"col1-1","","",null,false,20,null,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}],
  [5,"","",0,"col1-3","","",null,false,50,null,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}],
  [6,"","",0,"col2-1","","",null,false,30,null,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}]
]},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectCollections_9cbf23e"},
{"columns":["collection_id","repository_id","rn"],"sql_ref":"withStatement_fe7adcd"},
{"sql_ref":"selectRepositories_82256e3","columns_ref":"repositoriesFields_e608d00"},
{"sql":"SELECT \"collection\".\"id\", \"collection\".\"namespace\", \"collection\".\"username\", \"collection\".\"user_id\", \"collection\".\"name\", \"collection\".\"theme\", \"collection\".\"nickname\", \"collection\".\"description\", \"collection\".\"private\", \"collection\".\"likes\", \"collection\".\"deleted_at\", \"collection\".\"created_at\", \"collection\".\"updated_at\" FROM \"collections\" AS \"collection\" WHERE ((collection.private = FALSE) OR (collection.username = 'user')) AND \"collection\".\"deleted_at\" IS NULL LIMIT 10","columns_ref":"collectionsFields_1287b91","rows":[
  [3,"","",0,"col1-1","","",null,false,20,null,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}],
  [4,"","user",0,"col1-2","","",null,true,40,null,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}],
  [5,"","",0,"col1-3","","",null,false,50,null,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}],
  [6,"","",0,"col2-1","","",null,false,30,null,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}]
]},
{"sql":"SELECT count(*) FROM \"collections\" AS \"collection\" WHERE ((collection.private = FALSE) OR (collection.username = 'user')) AND \"collection\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[4]]},
{"sql":"WITH \"rn_repositories\" AS (SELECT \"cr\".\"collection_id\", repository.id as repository_id, ROW_NUMBER() OVER (PARTITION BY cr.collection_id ORDER BY repository.updated_at DESC) AS rn FROM repositories AS repository JOIN collection_repositories AS cr ON repository.id = cr.repository_id WHERE (repository.private = FALSE)) SELECT * FROM rn_repositories WHERE (rn <= 3) AND (collection_id IN (3, 4, 5, 6))","columns":["collection_id","repository_id","rn"]},
{"sql_ref":"selectRepositories_82256e3","columns_ref":"repositoriesFields_e608d00"},
{"sql":"SELECT \"collection\".\"id\", \"collection\".\"namespace\", \"collection\".\"username\", \"collection\".\"user_id\", \"collection\".\"name\", \"collection\".\"theme\", \"collection\".\"nickname\", \"collection\".\"description\", \"collection\".\"private\", \"collection\".\"likes\", \"collection\".\"deleted_at\", \"collection\".\"created_at\", \"collection\".\"updated_at\" FROM \"collections\" AS \"collection\" WHERE (collection.private = FALSE) AND (LOWER(name) like '%col1%') AND \"collection\".\"deleted_at\" IS NULL LIMIT 10","columns_ref":"collectionsFields_1287b91","rows":[
  [3,"","",0,"col1-1","","",null,false,20,null,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}],
  [5,"","",0,"col1-3","","",null,false,50,null,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}]
]},
{"sql":"SELECT count(*) FROM \"collections\" AS \"collection\" WHERE (collection.private = FALSE) AND (LOWER(name) like '%col1%') AND \"collection\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[2]]},
{"sql":"WITH \"rn_repositories\" AS (SELECT \"cr\".\"collection_id\", repository.id as repository_id, ROW_NUMBER() OVER (PARTITION BY cr.collection_id ORDER BY repository.updated_at DESC) AS rn FROM repositories AS repository JOIN collection_repositories AS cr ON repository.id = cr.repository_id WHERE (repository.private = FALSE)) SELECT * FROM rn_repositories WHERE (rn <= 3) AND (collection_id IN (3, 5))","columns":["collection_id","repository_id","rn"]},
{"sql_ref":"selectRepositories_82256e3","columns_ref":"repositoriesFields_e608d00"},
{"sql":"SELECT \"collection\".\"id\", \"collection\".\"namespace\", \"collection\".\"username\", \"collection\".\"user_id\", \"collection\".\"name\", \"collection\".\"theme\", \"collection\".\"nickname\", \"collection\".\"description\", \"collection\".\"private\", \"collection\".\"likes\", \"collection\".\"deleted_at\", \"collection\".\"created_at\", \"collection\".\"updated_at\" FROM \"collections\" AS \"collection\" WHERE (collection.private = FALSE) AND \"collection\".\"deleted_at\" IS NULL ORDER BY \"likes\" DESC NULLS LAST LIMIT 10","columns_ref":"collectionsFields_1287b91","rows":[
  [5,"","",0,"col1-3","","",null,false,50,null,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}],
  [6,"","",0,"col2-1","","",null,false,30,null,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}],
  [3,"","",0,"col1-1","","",null,false,20,null,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}]
]},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectCollections_9cbf23e"},
{"sql":"WITH \"rn_repositories\" AS (SELECT \"cr\".\"collection_id\", repository.id as repository_id, ROW_NUMBER() OVER (PARTITION BY cr.collection_id ORDER BY repository.updated_at DESC) AS rn FROM repositories AS repository JOIN collection_repositories AS cr ON repository.id = cr.repository_id WHERE (repository.private = FALSE)) SELECT * FROM rn_repositories WHERE (rn <= 3) AND (collection_id IN (5, 6, 3))","columns":["collection_id","repository_id","rn"]},
{"sql_ref":"selectRepositories_82256e3","columns_ref":"repositoriesFields_e608d00"},
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'foo/bar0', 'foo/bar0', '', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, FALSE, FALSE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[11,null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}]],"columns_ref":"repositoriesFields_18939ad"},
{"sql":"INSERT INTO \"collection_repositories\" (\"id\", \"collection_id\", \"repository_id\", \"remark\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 3, 11, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"remark\", \"created_at\", \"updated_at\"","columns":["id","remark","created_at","updated_at"],"rows":[[2,"",{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}]]},
{"sql":"INSERT INTO \"recom_op_weights\" (\"repository_id\", \"weight\", \"created_at\", \"updated_at\") VALUES (11, 3, DEFAULT, DEFAULT) RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}]]},
{"sql":"INSERT INTO \"recom_repo_scores\" (\"id\", \"repository_id\", \"weight_name\", \"score\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 11, '', 150, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}]]},
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'foo/bar1', 'foo/bar1', '', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, FALSE, FALSE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[12,null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}]],"columns_ref":"repositoriesFields_18939ad"},
{"sql":"INSERT INTO \"collection_repositories\" (\"id\", \"collection_id\", \"repository_id\", \"remark\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 4, 12, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"remark\", \"created_at\", \"updated_at\"","columns":["id","remark","created_at","updated_at"],"rows":[[3,"",{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}]]},
{"sql":"INSERT INTO \"recom_op_weights\" (\"repository_id\", \"weight\", \"created_at\", \"updated_at\") VALUES (12, 2, DEFAULT, DEFAULT) RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}]]},
{"sql":"INSERT INTO \"recom_repo_scores\" (\"id\", \"repository_id\", \"weight_name\", \"score\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 12, '', 13, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[2,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}]]},
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'foo/bar2', 'foo/bar2', '', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, FALSE, FALSE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[13,null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}]],"columns_ref":"repositoriesFields_18939ad"},
{"sql":"INSERT INTO \"collection_repositories\" (\"id\", \"collection_id\", \"repository_id\", \"remark\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 5, 13, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"remark\", \"created_at\", \"updated_at\"","columns":["id","remark","created_at","updated_at"],"rows":[[4,"",{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}]]},
{"sql":"INSERT INTO \"recom_op_weights\" (\"repository_id\", \"weight\", \"created_at\", \"updated_at\") VALUES (13, 11, DEFAULT, DEFAULT) RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}]]},
{"sql":"INSERT INTO \"recom_repo_scores\" (\"id\", \"repository_id\", \"weight_name\", \"score\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 13, '', 12, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[3,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}]]},
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'foo/bar3', 'foo/bar3', '', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, FALSE, FALSE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[14,null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}]],"columns_ref":"repositoriesFields_18939ad"},
{"sql":"INSERT INTO \"collection_repositories\" (\"id\", \"collection_id\", \"repository_id\", \"remark\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 6, 14, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"remark\", \"created_at\", \"updated_at\"","columns":["id","remark","created_at","updated_at"],"rows":[[5,"",{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}]]},
{"sql":"INSERT INTO \"recom_op_weights\" (\"repository_id\", \"weight\", \"created_at\", \"updated_at\") VALUES (14, 7, DEFAULT, DEFAULT) RETURNING \"created_at\", \"updated_at\"","columns":["created_at","updated_at"],"rows":[[{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}]]},
{"sql":"INSERT INTO \"recom_repo_scores\" (\"id\", \"repository_id\", \"weight_name\", \"score\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 14, '', 11, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[4,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"}]]},
{"sql":"SELECT \"collection\".*, SUM(COALESCE(rors.score, 0)+COALESCE(ropw.weight, 0)) AS popularity FROM \"collections\" AS \"collection\" LEFT JOIN collection_repositories cr ON collection.id = cr.collection_id LEFT JOIN repositories r ON cr.repository_id = r.id LEFT JOIN recom_op_weights ropw ON r.id = ropw.repository_id LEFT JOIN recom_repo_scores rors ON r.id = rors.repository_id WHERE (collection.private = FALSE) AND \"collection\".\"deleted_at\" IS NULL GROUP BY \"collection\".\"id\" ORDER BY \"popularity\" DESC NULLS LAST LIMIT 10","columns_ref":"collectionsFields_46c4b57","rows":[
  [3,"","",0,"col1-1","","",null,false,20,null,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"},{"float":153}],
  [5,"","",0,"col1-3","","",null,false,50,null,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"},{"float":23}],
  [6,"","",0,"col2-1","","",null,false,30,null,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"},{"float":18}]
]},
{"sql":"WITH _count_wrapper AS (SELECT \"collection\".*, SUM(COALESCE(rors.score, 0)+COALESCE(ropw.weight, 0)) AS popularity FROM \"collections\" AS \"collection\" LEFT JOIN collection_repositories cr ON collection.id = cr.collection_id LEFT JOIN repositories r ON cr.repository_id = r.id LEFT JOIN recom_op_weights ropw ON r.id = ropw.repository_id LEFT JOIN recom_repo_scores rors ON r.id = rors.repository_id WHERE (collection.private = FALSE) AND \"collection\".\"deleted_at\" IS NULL GROUP BY \"collection\".\"id\") SELECT count(*) FROM _count_wrapper","columns":["count"],"rows":[[3]]},
{"columns":["collection_id","repository_id","rn"],"sql_ref":"withStatement_fe7adcd","rows":[
  [3,11,1],
  [5,13,1],
  [6,14,1]
]},
{"sql":"SELECT \"repository\".\"id\", \"repository\".\"download_count\", \"repository\".\"likes\", \"repository\".\"path\", \"repository\".\"private\", \"repository\".\"repository_type\", \"repository\".\"updated_at\", \"repository\".\"created_at\", \"repository\".\"user_id\", \"repository\".\"name\", \"repository\".\"nickname\", \"repository\".\"description\" FROM \"repositories\" AS \"repository\" WHERE (repository.id IN (11, 13, 14)) AND \"repository\".\"deleted_at\" IS NULL ORDER BY \"updated_at\" DESC","columns_ref":"repositoriesFields_e608d00","rows":[
  [14,null,null,"foo/bar3",false,"",{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"},0,"","",null],
  [13,null,null,"foo/bar2",false,"",{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"},0,"","",null],
  [11,null,null,"foo/bar0",false,"",{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"},0,"","",null]
]},
{"sql":"SELECT \"repository_tag\".\"repository_id\", \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" JOIN \"repository_tags\" AS \"repository_tag\" ON (\"repository_tag\".\"repository_id\") IN (14, 13, 11) WHERE (\"tag\".\"id\" = \"repository_tag\".\"tag_id\") AND (category = 'task')","columns_ref":"tagsFields_4660b54"},
{"sql":"SELECT \"collection\".*, SUM(COALESCE(rors.score, 0)+COALESCE(ropw.weight, 0)) AS popularity FROM \"collections\" AS \"collection\" LEFT JOIN collection_repositories cr ON collection.id = cr.collection_id LEFT JOIN repositories r ON cr.repository_id = r.id LEFT JOIN recom_op_weights ropw ON r.id = ropw.repository_id LEFT JOIN recom_repo_scores rors ON r.id = rors.repository_id WHERE ((collection.private = FALSE) OR (collection.username = 'user')) AND \"collection\".\"deleted_at\" IS NULL GROUP BY \"collection\".\"id\" ORDER BY \"popularity\" DESC NULLS LAST LIMIT 10","columns_ref":"collectionsFields_46c4b57","rows":[
  [3,"","",0,"col1-1","","",null,false,20,null,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"},{"float":153}],
  [5,"","",0,"col1-3","","",null,false,50,null,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"},{"float":23}],
  [6,"","",0,"col2-1","","",null,false,30,null,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"},{"float":18}],
  [4,"","user",0,"col1-2","","",null,true,40,null,{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"},{"float":15}]
]},
{"sql":"WITH _count_wrapper AS (SELECT \"collection\".*, SUM(COALESCE(rors.score, 0)+COALESCE(ropw.weight, 0)) AS popularity FROM \"collections\" AS \"collection\" LEFT JOIN collection_repositories cr ON collection.id = cr.collection_id LEFT JOIN repositories r ON cr.repository_id = r.id LEFT JOIN recom_op_weights ropw ON r.id = ropw.repository_id LEFT JOIN recom_repo_scores rors ON r.id = rors.repository_id WHERE ((collection.private = FALSE) OR (collection.username = 'user')) AND \"collection\".\"deleted_at\" IS NULL GROUP BY \"collection\".\"id\") SELECT count(*) FROM _count_wrapper","columns":["count"],"rows":[[4]]},
{"sql":"WITH \"rn_repositories\" AS (SELECT \"cr\".\"collection_id\", repository.id as repository_id, ROW_NUMBER() OVER (PARTITION BY cr.collection_id ORDER BY repository.updated_at DESC) AS rn FROM repositories AS repository JOIN collection_repositories AS cr ON repository.id = cr.repository_id WHERE (repository.private = FALSE)) SELECT * FROM rn_repositories WHERE (rn <= 3) AND (collection_id IN (3, 5, 6, 4))","columns":["collection_id","repository_id","rn"],"rows":[
  [3,11,1],
  [4,12,1],
  [5,13,1],
  [6,14,1]
]},
{"sql":"SELECT \"repository\".\"id\", \"repository\".\"download_count\", \"repository\".\"likes\", \"repository\".\"path\", \"repository\".\"private\", \"repository\".\"repository_type\", \"repository\".\"updated_at\", \"repository\".\"created_at\", \"repository\".\"user_id\", \"repository\".\"name\", \"repository\".\"nickname\", \"repository\".\"description\" FROM \"repositories\" AS \"repository\" WHERE (repository.id IN (11, 12, 13, 14)) AND \"repository\".\"deleted_at\" IS NULL ORDER BY \"updated_at\" DESC","columns_ref":"repositoriesFields_e608d00","rows":[
  [14,null,null,"foo/bar3",false,"",{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"},0,"","",null],
  [13,null,null,"foo/bar2",false,"",{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"},0,"","",null],
  [12,null,null,"foo/bar1",false,"",{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"},0,"","",null],
  [11,null,null,"foo/bar0",false,"",{"time":"2026-11-04T17:18:41.283996Z"},{"time":"2026-11-04T17:18:41.283996Z"},0,"","",null]
]},
{"sql":"SELECT \"repository_tag\".\"repository_id\", \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" JOIN \"repository_tags\" AS \"repository_tag\" ON (\"repository_tag\".\"repository_id\") IN (14, 13, 12, 11) WHERE (\"tag\".\"id\" = \"repository_tag\".\"tag_id\") AND (category = 'task')","columns_ref":"tagsFields_4660b54"}
]`,
		},
		"TestCollectionStore_UpdateCollectionRepo/add_remark": {
			"default": `[
{"rows":[[13,null,null,null,{"time":"2026-11-04T17:18:41.440624Z"},{"time":"2026-11-04T17:18:41.440624Z"}]],"sql_ref":"insertCollections_8192a31","columns_ref":"collectionsFields_f8a5a90"},
{"rows":[[17,null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:18:41.440624Z"},{"time":"2026-11-04T17:18:41.440624Z"}]],"sql_ref":"insertRepositories_6b601e5","columns_ref":"repositoriesFields_18939ad"},
{"sql":"INSERT INTO \"collection_repositories\" (\"id\", \"collection_id\", \"repository_id\", \"remark\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 13, 17, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"remark\", \"created_at\", \"updated_at\"","columns":["id","remark","created_at","updated_at"],"rows":[[8,"",{"time":"2026-11-04T17:18:41.440624Z"},{"time":"2026-11-04T17:18:41.440624Z"}]]},
{"sql":"UPDATE \"collection_repositories\" AS \"collection_repository\" SET remark = 'test remark', updated_at = '{{timestamp}}' WHERE (collection_id = 13 AND repository_id = 17)","affected":1},
{"columns":["id","collection_id","repository_id","remark","created_at","updated_at"],"rows":[[8,13,17,"test remark",{"time":"2026-11-04T17:18:41.440624Z"},{"time":"2026-11-04T17:18:41.444739Z"}]],"sql_ref":"selectCollectionRepositories_d0c2df8"}
]`,
		},
		"TestCollectionStore_UpdateCollectionRepo/update_remark": {
			"default": `[
{"rows":[[13,null,null,null,{"time":"2026-11-04T17:18:41.440624Z"},{"time":"2026-11-04T17:18:41.440624Z"}]],"sql_ref":"insertCollections_8192a31","columns_ref":"collectionsFields_f8a5a90"},
{"rows":[[17,null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:18:41.440624Z"},{"time":"2026-11-04T17:18:41.440624Z"}]],"sql_ref":"insertRepositories_6b601e5","columns_ref":"repositoriesFields_18939ad"},
{"sql":"INSERT INTO \"collection_repositories\" (\"id\", \"collection_id\", \"repository_id\", \"remark\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 13, 17, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"remark\", \"created_at\", \"updated_at\"","columns":["id","remark","created_at","updated_at"],"rows":[[8,"",{"time":"2026-11-04T17:18:41.440624Z"},{"time":"2026-11-04T17:18:41.440624Z"}]]},
{"sql":"UPDATE \"collection_repositories\" AS \"collection_repository\" SET remark = 'test remark 2', updated_at = '{{timestamp}}' WHERE (collection_id = 13 AND repository_id = 17)","affected":1},
{"columns":["id","collection_id","repository_id","remark","created_at","updated_at"],"rows":[[8,13,17,"test remark 2",{"time":"2026-11-04T17:18:41.440624Z"},{"time":"2026-11-04T17:18:41.445239Z"}]],"sql_ref":"selectCollectionRepositories_d0c2df8"}
]`,
		},
		"TestCollectionStore_UpdateCollectionRepo/delete_remark": {
			"default": `[
{"rows":[[13,null,null,null,{"time":"2026-11-04T17:18:41.440624Z"},{"time":"2026-11-04T17:18:41.440624Z"}]],"sql_ref":"insertCollections_8192a31","columns_ref":"collectionsFields_f8a5a90"},
{"rows":[[17,null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:18:41.440624Z"},{"time":"2026-11-04T17:18:41.440624Z"}]],"sql_ref":"insertRepositories_6b601e5","columns_ref":"repositoriesFields_18939ad"},
{"sql":"INSERT INTO \"collection_repositories\" (\"id\", \"collection_id\", \"repository_id\", \"remark\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 13, 17, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"remark\", \"created_at\", \"updated_at\"","columns":["id","remark","created_at","updated_at"],"rows":[[8,"",{"time":"2026-11-04T17:18:41.440624Z"},{"time":"2026-11-04T17:18:41.440624Z"}]]},
{"sql":"UPDATE \"collection_repositories\" AS \"collection_repository\" SET remark = '', updated_at = '{{timestamp}}' WHERE (collection_id = 13 AND repository_id = 17)","affected":1},
{"columns":["id","collection_id","repository_id","remark","created_at","updated_at"],"rows":[[8,13,17,"",{"time":"2026-11-04T17:18:41.440624Z"},{"time":"2026-11-04T17:18:41.445747Z"}]],"sql_ref":"selectCollectionRepositories_d0c2df8"}
]`,
		},
	},
})
