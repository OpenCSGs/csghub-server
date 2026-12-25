package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestRepoFileStore_Create(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesRepositoryFile)
	ctx := context.TODO()

	store := database.NewRepoFileStoreWithDB(db)

	err := store.Create(ctx, &database.RepositoryFile{
		Path:         "foo",
		RepositoryID: 123,
	})
	require.Nil(t, err)

	rf := &database.RepositoryFile{}
	err = db.Core.NewSelect().Model(rf).Where("path=?", "foo").Scan(ctx, rf)
	require.Nil(t, err)
	require.Equal(t, "foo", rf.Path)

}

func TestRepoFileStore_BatchGet(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesRepositoryFile)
	ctx := context.TODO()

	store := database.NewRepoFileStoreWithDB(db)

	repo := &database.Repository{}
	err := db.Core.NewInsert().Model(repo).Scan(ctx, repo)
	require.Nil(t, err)

	// check failed file
	err = store.Create(ctx, &database.RepositoryFile{
		RepositoryID: repo.ID,
		Path:         "foo",
		Branch:       "main",
	})
	require.Nil(t, err)
	rf := &database.RepositoryFile{}
	err = db.Core.NewSelect().Model(rf).Where("path=?", "foo").Scan(ctx, rf)
	require.Nil(t, err)

	_, err = db.Core.NewInsert().Model(&database.RepositoryFileCheck{
		RepoFileID: rf.ID,
		Status:     types.SensitiveCheckFail,
	}).Exec(ctx)
	require.Nil(t, err)

	// check pass file
	err = store.Create(ctx, &database.RepositoryFile{
		RepositoryID: repo.ID,
		Path:         "bar",
		Branch:       "main",
	})
	require.Nil(t, err)
	rf = &database.RepositoryFile{}
	err = db.Core.NewSelect().Model(rf).Where("path=?", "bar").Scan(ctx, rf)
	require.Nil(t, err)

	_, err = db.Core.NewInsert().Model(&database.RepositoryFileCheck{
		RepoFileID: rf.ID,
		Status:     types.SensitiveCheckPass,
	}).Exec(ctx)
	require.Nil(t, err)

	rfs, err := store.BatchGet(ctx, repo.ID, 0, 10)
	require.Nil(t, err)
	ps := []string{}
	for _, rf := range rfs {
		ps = append(ps, rf.Path)
	}
	require.Equal(t, []string{"foo", "bar"}, ps)

	rfs, err = store.BatchGetUnchcked(ctx, repo.ID, 0, 10)
	require.Nil(t, err)
	ps = []string{}
	for _, rf := range rfs {
		ps = append(ps, rf.Path)
	}
	require.Equal(t, []string{}, ps)

	exist, err := store.ExistsSensitiveCheckRecord(ctx, repo.ID, "main", types.SensitiveCheckPass)
	require.Nil(t, err)
	require.True(t, exist)
	exist, err = store.ExistsSensitiveCheckRecord(ctx, repo.ID, "main", types.SensitiveCheckFail)
	require.Nil(t, err)
	require.True(t, exist)
	exist, err = store.ExistsSensitiveCheckRecord(ctx, repo.ID, "main", types.SensitiveCheckSkip)
	require.Nil(t, err)
	require.False(t, exist)
}

func TestRepoFileStore_Exists(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesRepositoryFile)
	ctx := context.TODO()

	store := database.NewRepoFileStoreWithDB(db)

	err := store.Create(ctx, &database.RepositoryFile{
		Path:         "foo",
		RepositoryID: 123,
		Branch:       "main",
		CommitSha:    "12321",
	})
	require.Nil(t, err)

	exist, err := store.Exists(ctx, database.RepositoryFile{
		Path:         "foo",
		RepositoryID: 123,
		Branch:       "main",
		CommitSha:    "12321",
	})
	require.Nil(t, err)
	require.True(t, exist)

	exist, err = store.Exists(ctx, database.RepositoryFile{
		Path:         "foo",
		RepositoryID: 123,
		Branch:       "main",
		CommitSha:    "12322",
	})
	require.Nil(t, err)
	require.False(t, exist)

}

// sqlFixturesRepositoryFile shares exact SQL and columns and decodes only the selected test.
var sqlFixturesRepositoryFile = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectRepositoryFiles_442d49c": `SELECT "repository_file"."upload_version", "repository_file"."upload_commit", "repository_file"."id", "repository_file"."repository_id", "repository_file"."path", "repository_file"."file_type", "repository_file"."size", "repository_file"."last_modify", "repository_file"."commit_sha", "repository_file"."lfs_relative_path", "repository_file"."branch" FROM "repository_files" AS "repository_file" WHERE (path='foo')`,
	},
	Columns: map[string][]string{
		"repositoryFilesFields_bbd20ac": {"upload_version", "upload_commit", "id", "repository_id", "path", "file_type", "size", "last_modify", "commit_sha", "lfs_relative_path", "branch"},
		"repositoryFilesFields_1a669ef": {"upload_version", "upload_commit", "id", "repository_id", "path", "file_type", "size", "last_modify", "commit_sha", "lfs_relative_path", "branch", "repository__id", "repository__user_id", "repository__path", "repository__git_path", "repository__name", "repository__nickname", "repository__description", "repository__private", "repository__pending_publish", "repository__labels", "repository__license", "repository__compliance_status", "repository__commercial_permission", "repository__readme", "repository__default_branch", "repository__likes", "repository__download_count", "repository__repository_type", "repository__http_clone_url", "repository__ssh_clone_url", "repository__source", "repository__sync_status", "repository__sensitive_check_status", "repository__ms_path", "repository__csg_path", "repository__hf_path", "repository__github_path", "repository__lfs_objects_size", "repository__star_count", "repository__deleted_at", "repository__migrated", "repository__hashed", "repository__org_inherit_blocked", "repository__xnet_enabled", "repository__current_xnet_migration_task_id", "repository__xnet_migration_intent", "repository__created_at", "repository__updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestRepoFileStore_BatchGet": {
			"default": `[
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', '', '', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, FALSE, FALSE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","columns":["id","description","pending_publish","labels","license","compliance_status","commercial_permission","readme","likes","download_count","http_clone_url","ssh_clone_url","source","sync_status","sensitive_check_status","ms_path","csg_path","hf_path","github_path","lfs_objects_size","star_count","deleted_at","org_inherit_blocked","xnet_migration_intent","created_at","updated_at"],"rows":[[50,null,false,null,null,"pending_review","custom_terms",null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-04T17:18:45.947426Z"},{"time":"2026-11-04T17:18:45.947426Z"}]]},
{"sql":"INSERT INTO \"repository_files\" (\"upload_version\", \"upload_commit\", \"id\", \"repository_id\", \"path\", \"file_type\", \"size\", \"last_modify\", \"commit_sha\", \"lfs_relative_path\", \"branch\") VALUES (DEFAULT, DEFAULT, DEFAULT, 50, 'foo', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'main') RETURNING \"upload_version\", \"upload_commit\", \"id\", \"size\", \"last_modify\", \"commit_sha\", \"lfs_relative_path\"","columns":["upload_version","upload_commit","id","size","last_modify","commit_sha","lfs_relative_path"],"rows":[[null,null,2,null,null,null,null]]},
{"rows":[[null,null,2,50,"foo","",null,null,null,null,"main"]],"sql_ref":"selectRepositoryFiles_442d49c","columns_ref":"repositoryFilesFields_bbd20ac"},
{"sql":"INSERT INTO \"repository_file_checks\" (\"id\", \"repo_file_id\", \"status\", \"message\", \"created_at\", \"task_id\") VALUES (DEFAULT, 2, -1, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"message\", \"created_at\", \"task_id\"","columns":["id","message","created_at","task_id"],"rows":[[2,null,{"time":"2026-11-04T17:18:45.947426Z"},null]]},
{"sql":"INSERT INTO \"repository_files\" (\"upload_version\", \"upload_commit\", \"id\", \"repository_id\", \"path\", \"file_type\", \"size\", \"last_modify\", \"commit_sha\", \"lfs_relative_path\", \"branch\") VALUES (DEFAULT, DEFAULT, DEFAULT, 50, 'bar', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, 'main') RETURNING \"upload_version\", \"upload_commit\", \"id\", \"size\", \"last_modify\", \"commit_sha\", \"lfs_relative_path\"","columns":["upload_version","upload_commit","id","size","last_modify","commit_sha","lfs_relative_path"],"rows":[[null,null,3,null,null,null,null]]},
{"sql":"SELECT \"repository_file\".\"upload_version\", \"repository_file\".\"upload_commit\", \"repository_file\".\"id\", \"repository_file\".\"repository_id\", \"repository_file\".\"path\", \"repository_file\".\"file_type\", \"repository_file\".\"size\", \"repository_file\".\"last_modify\", \"repository_file\".\"commit_sha\", \"repository_file\".\"lfs_relative_path\", \"repository_file\".\"branch\" FROM \"repository_files\" AS \"repository_file\" WHERE (path='bar')","rows":[[null,null,3,50,"bar","",null,null,null,null,"main"]],"columns_ref":"repositoryFilesFields_bbd20ac"},
{"sql":"INSERT INTO \"repository_file_checks\" (\"id\", \"repo_file_id\", \"status\", \"message\", \"created_at\", \"task_id\") VALUES (DEFAULT, 3, 1, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"message\", \"created_at\", \"task_id\"","columns":["id","message","created_at","task_id"],"rows":[[3,null,{"time":"2026-11-04T17:18:45.947426Z"},null]]},
{"sql":"SELECT \"repository_file\".\"upload_version\", \"repository_file\".\"upload_commit\", \"repository_file\".\"id\", \"repository_file\".\"repository_id\", \"repository_file\".\"path\", \"repository_file\".\"file_type\", \"repository_file\".\"size\", \"repository_file\".\"last_modify\", \"repository_file\".\"commit_sha\", \"repository_file\".\"lfs_relative_path\", \"repository_file\".\"branch\", \"repository\".\"id\" AS \"repository__id\", \"repository\".\"user_id\" AS \"repository__user_id\", \"repository\".\"path\" AS \"repository__path\", \"repository\".\"git_path\" AS \"repository__git_path\", \"repository\".\"name\" AS \"repository__name\", \"repository\".\"nickname\" AS \"repository__nickname\", \"repository\".\"description\" AS \"repository__description\", \"repository\".\"private\" AS \"repository__private\", \"repository\".\"pending_publish\" AS \"repository__pending_publish\", \"repository\".\"labels\" AS \"repository__labels\", \"repository\".\"license\" AS \"repository__license\", \"repository\".\"compliance_status\" AS \"repository__compliance_status\", \"repository\".\"commercial_permission\" AS \"repository__commercial_permission\", \"repository\".\"readme\" AS \"repository__readme\", \"repository\".\"default_branch\" AS \"repository__default_branch\", \"repository\".\"likes\" AS \"repository__likes\", \"repository\".\"download_count\" AS \"repository__download_count\", \"repository\".\"repository_type\" AS \"repository__repository_type\", \"repository\".\"http_clone_url\" AS \"repository__http_clone_url\", \"repository\".\"ssh_clone_url\" AS \"repository__ssh_clone_url\", \"repository\".\"source\" AS \"repository__source\", \"repository\".\"sync_status\" AS \"repository__sync_status\", \"repository\".\"sensitive_check_status\" AS \"repository__sensitive_check_status\", \"repository\".\"ms_path\" AS \"repository__ms_path\", \"repository\".\"csg_path\" AS \"repository__csg_path\", \"repository\".\"hf_path\" AS \"repository__hf_path\", \"repository\".\"github_path\" AS \"repository__github_path\", \"repository\".\"lfs_objects_size\" AS \"repository__lfs_objects_size\", \"repository\".\"star_count\" AS \"repository__star_count\", \"repository\".\"deleted_at\" AS \"repository__deleted_at\", \"repository\".\"migrated\" AS \"repository__migrated\", \"repository\".\"hashed\" AS \"repository__hashed\", \"repository\".\"org_inherit_blocked\" AS \"repository__org_inherit_blocked\", \"repository\".\"xnet_enabled\" AS \"repository__xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\" AS \"repository__current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\" AS \"repository__xnet_migration_intent\", \"repository\".\"created_at\" AS \"repository__created_at\", \"repository\".\"updated_at\" AS \"repository__updated_at\" FROM \"repository_files\" AS \"repository_file\" LEFT JOIN \"repositories\" AS \"repository\" ON (\"repository\".\"id\" = \"repository_file\".\"repository_id\") AND \"repository\".\"deleted_at\" IS NULL WHERE (COALESCE(repository_file.upload_commit, '') = '') AND (COALESCE(repository_file.upload_version, '') = '') AND (repository.id = 50) AND (repository_file.id > 0 ) ORDER BY \"repository_file\".\"id\" ASC LIMIT 10","columns_ref":"repositoryFilesFields_1a669ef","rows":[
  [null,null,2,50,"foo","",null,null,null,null,"main",50,0,"","","","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,false,false,false,false,0,"inactive",{"time":"2026-11-04T17:18:45.947426Z"},{"time":"2026-11-04T17:18:45.947426Z"}],
  [null,null,3,50,"bar","",null,null,null,null,"main",50,0,"","","","",null,false,false,null,null,"pending_review","custom_terms",null,"",null,null,"",null,null,"local",null,0,null,null,null,null,null,null,null,false,false,false,false,0,"inactive",{"time":"2026-11-04T17:18:45.947426Z"},{"time":"2026-11-04T17:18:45.947426Z"}]
]},
{"sql":"SELECT \"repository_file\".\"upload_version\", \"repository_file\".\"upload_commit\", \"repository_file\".\"id\", \"repository_file\".\"repository_id\", \"repository_file\".\"path\", \"repository_file\".\"file_type\", \"repository_file\".\"size\", \"repository_file\".\"last_modify\", \"repository_file\".\"commit_sha\", \"repository_file\".\"lfs_relative_path\", \"repository_file\".\"branch\", \"repository\".\"id\" AS \"repository__id\", \"repository\".\"user_id\" AS \"repository__user_id\", \"repository\".\"path\" AS \"repository__path\", \"repository\".\"git_path\" AS \"repository__git_path\", \"repository\".\"name\" AS \"repository__name\", \"repository\".\"nickname\" AS \"repository__nickname\", \"repository\".\"description\" AS \"repository__description\", \"repository\".\"private\" AS \"repository__private\", \"repository\".\"pending_publish\" AS \"repository__pending_publish\", \"repository\".\"labels\" AS \"repository__labels\", \"repository\".\"license\" AS \"repository__license\", \"repository\".\"compliance_status\" AS \"repository__compliance_status\", \"repository\".\"commercial_permission\" AS \"repository__commercial_permission\", \"repository\".\"readme\" AS \"repository__readme\", \"repository\".\"default_branch\" AS \"repository__default_branch\", \"repository\".\"likes\" AS \"repository__likes\", \"repository\".\"download_count\" AS \"repository__download_count\", \"repository\".\"repository_type\" AS \"repository__repository_type\", \"repository\".\"http_clone_url\" AS \"repository__http_clone_url\", \"repository\".\"ssh_clone_url\" AS \"repository__ssh_clone_url\", \"repository\".\"source\" AS \"repository__source\", \"repository\".\"sync_status\" AS \"repository__sync_status\", \"repository\".\"sensitive_check_status\" AS \"repository__sensitive_check_status\", \"repository\".\"ms_path\" AS \"repository__ms_path\", \"repository\".\"csg_path\" AS \"repository__csg_path\", \"repository\".\"hf_path\" AS \"repository__hf_path\", \"repository\".\"github_path\" AS \"repository__github_path\", \"repository\".\"lfs_objects_size\" AS \"repository__lfs_objects_size\", \"repository\".\"star_count\" AS \"repository__star_count\", \"repository\".\"deleted_at\" AS \"repository__deleted_at\", \"repository\".\"migrated\" AS \"repository__migrated\", \"repository\".\"hashed\" AS \"repository__hashed\", \"repository\".\"org_inherit_blocked\" AS \"repository__org_inherit_blocked\", \"repository\".\"xnet_enabled\" AS \"repository__xnet_enabled\", \"repository\".\"current_xnet_migration_task_id\" AS \"repository__current_xnet_migration_task_id\", \"repository\".\"xnet_migration_intent\" AS \"repository__xnet_migration_intent\", \"repository\".\"created_at\" AS \"repository__created_at\", \"repository\".\"updated_at\" AS \"repository__updated_at\" FROM \"repository_files\" AS \"repository_file\" LEFT JOIN \"repositories\" AS \"repository\" ON (\"repository\".\"id\" = \"repository_file\".\"repository_id\") AND \"repository\".\"deleted_at\" IS NULL LEFT JOIN repository_file_checks rfc ON rfc.repo_file_id = repository_file.id WHERE (COALESCE(repository_file.upload_commit, '') = '') AND (COALESCE(repository_file.upload_version, '') = '') AND (repository.id = 50) AND (repository_file.id > 0 and (rfc.status is null or rfc.status = 0)) ORDER BY \"repository_file\".\"id\" ASC LIMIT 10","columns_ref":"repositoryFilesFields_1a669ef"},
{"sql":"SELECT EXISTS (SELECT \"repository_file_check\".\"id\", \"repository_file_check\".\"repo_file_id\", \"repository_file_check\".\"status\", \"repository_file_check\".\"message\", \"repository_file_check\".\"created_at\", \"repository_file_check\".\"task_id\" FROM \"repository_file_checks\" AS \"repository_file_check\" INNER JOIN repository_files rf ON rf.id = repository_file_check.repo_file_id WHERE (COALESCE(rf.upload_commit, '') = '') AND (COALESCE(rf.upload_version, '') = '') AND (rf.repository_id = 50 and rf.branch = 'main' and repository_file_check.status = 1))","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT EXISTS (SELECT \"repository_file_check\".\"id\", \"repository_file_check\".\"repo_file_id\", \"repository_file_check\".\"status\", \"repository_file_check\".\"message\", \"repository_file_check\".\"created_at\", \"repository_file_check\".\"task_id\" FROM \"repository_file_checks\" AS \"repository_file_check\" INNER JOIN repository_files rf ON rf.id = repository_file_check.repo_file_id WHERE (COALESCE(rf.upload_commit, '') = '') AND (COALESCE(rf.upload_version, '') = '') AND (rf.repository_id = 50 and rf.branch = 'main' and repository_file_check.status = -1))","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT EXISTS (SELECT \"repository_file_check\".\"id\", \"repository_file_check\".\"repo_file_id\", \"repository_file_check\".\"status\", \"repository_file_check\".\"message\", \"repository_file_check\".\"created_at\", \"repository_file_check\".\"task_id\" FROM \"repository_file_checks\" AS \"repository_file_check\" INNER JOIN repository_files rf ON rf.id = repository_file_check.repo_file_id WHERE (COALESCE(rf.upload_commit, '') = '') AND (COALESCE(rf.upload_version, '') = '') AND (rf.repository_id = 50 and rf.branch = 'main' and repository_file_check.status = 2))","columns":["exists"],"rows":[[false]]}
]`,
		},
		"TestRepoFileStore_Create": {
			"default": `[
{"sql":"INSERT INTO \"repository_files\" (\"upload_version\", \"upload_commit\", \"id\", \"repository_id\", \"path\", \"file_type\", \"size\", \"last_modify\", \"commit_sha\", \"lfs_relative_path\", \"branch\") VALUES (DEFAULT, DEFAULT, DEFAULT, 123, 'foo', '', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"upload_version\", \"upload_commit\", \"id\", \"size\", \"last_modify\", \"commit_sha\", \"lfs_relative_path\", \"branch\"","columns":["upload_version","upload_commit","id","size","last_modify","commit_sha","lfs_relative_path","branch"],"rows":[[null,null,1,null,null,null,null,null]]},
{"rows":[[null,null,1,123,"foo","",null,null,null,null,null]],"sql_ref":"selectRepositoryFiles_442d49c","columns_ref":"repositoryFilesFields_bbd20ac"}
]`,
		},
		"TestRepoFileStore_Exists": {
			"default": `[
{"sql":"INSERT INTO \"repository_files\" (\"upload_version\", \"upload_commit\", \"id\", \"repository_id\", \"path\", \"file_type\", \"size\", \"last_modify\", \"commit_sha\", \"lfs_relative_path\", \"branch\") VALUES (DEFAULT, DEFAULT, DEFAULT, 123, 'foo', '', DEFAULT, DEFAULT, '12321', DEFAULT, 'main') RETURNING \"upload_version\", \"upload_commit\", \"id\", \"size\", \"last_modify\", \"lfs_relative_path\"","columns":["upload_version","upload_commit","id","size","last_modify","lfs_relative_path"],"rows":[[null,null,4,null,null,null]]},
{"sql":"SELECT EXISTS (SELECT \"repository_file\".\"upload_version\", \"repository_file\".\"upload_commit\", \"repository_file\".\"id\", \"repository_file\".\"repository_id\", \"repository_file\".\"path\", \"repository_file\".\"file_type\", \"repository_file\".\"size\", \"repository_file\".\"last_modify\", \"repository_file\".\"commit_sha\", \"repository_file\".\"lfs_relative_path\", \"repository_file\".\"branch\" FROM \"repository_files\" AS \"repository_file\" WHERE (COALESCE(upload_commit, '') = '') AND (COALESCE(upload_version, '') = '') AND (path = 'foo' and repository_id = 123 and branch = 'main' and COALESCE(commit_sha, '') = '12321'))","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT EXISTS (SELECT \"repository_file\".\"upload_version\", \"repository_file\".\"upload_commit\", \"repository_file\".\"id\", \"repository_file\".\"repository_id\", \"repository_file\".\"path\", \"repository_file\".\"file_type\", \"repository_file\".\"size\", \"repository_file\".\"last_modify\", \"repository_file\".\"commit_sha\", \"repository_file\".\"lfs_relative_path\", \"repository_file\".\"branch\" FROM \"repository_files\" AS \"repository_file\" WHERE (COALESCE(upload_commit, '') = '') AND (COALESCE(upload_version, '') = '') AND (path = 'foo' and repository_id = 123 and branch = 'main' and COALESCE(commit_sha, '') = '12322'))","columns":["exists"],"rows":[[false]]}
]`,
		},
	},
})
