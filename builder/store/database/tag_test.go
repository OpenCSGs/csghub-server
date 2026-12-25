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

func TestTagStore_FindOrCreate(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesTag)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	ts := database.NewTagStoreWithDB(db)
	uuid := fixtureUUID().String()
	tag := database.Tag{
		Name:     "tag_" + uuid,
		Category: "task",
		Group:    "",
		Scope:    "model",
		BuiltIn:  true,
		ShowName: "Tag One",
	}
	newTag, err := ts.FindOrCreate(ctx, tag)
	require.Empty(t, err)
	require.NotEmpty(t, newTag.ID)
	require.Equal(t, tag.Name, newTag.Name)

	existingTag, err := ts.FindOrCreate(ctx, tag)
	require.Empty(t, err)
	require.Equal(t, newTag.ID, existingTag.ID)
}

func TestTagStore_AllTags(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesTag)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var err error
	//clear all existing data
	_, err = db.Core.NewDelete().Model(&database.Tag{}).Where("1=1").Exec(ctx)
	require.Empty(t, err)

	ts := database.NewTagStoreWithDB(db)
	tags, err := ts.AllTags(ctx, nil)
	require.Empty(t, err)
	require.Equal(t, 0, len(tags))

	tag := database.Tag{
		Category: "task",
		Name:     "tag_" + fixtureUUID().String(),
		Group:    "Group One",
		Scope:    types.ModelTagScope,
	}

	modelTag, err := ts.CreateTag(ctx, tag)
	require.Empty(t, err)

	tag = database.Tag{
		Category: "library",
		Name:     "tag_" + fixtureUUID().String(),
		Group:    "Group One",
		Scope:    types.DatasetTagScope,
	}
	datasetTag, err := ts.CreateTag(ctx, tag)
	require.Empty(t, err)

	tag = database.Tag{
		Category: "task",
		Name:     "tag_" + fixtureUUID().String() + "search",
		Group:    "Group One",
		Scope:    types.CodeTagScope,
	}
	codeTag, err := ts.CreateTag(ctx, tag)
	require.Empty(t, err)

	tag = database.Tag{
		Category: "library",
		Name:     "tag_" + fixtureUUID().String() + "search",
		Group:    "Group One",
		Scope:    types.PromptTagScope,
	}
	promptTag, err := ts.CreateTag(ctx, tag)
	require.Empty(t, err)

	tag = database.Tag{
		Category: "library",
		Name:     "tag_" + fixtureUUID().String(),
		Group:    "Group One",
		Scope:    types.SpaceTagScope,
	}
	spaceTag, err := ts.CreateTag(ctx, tag)
	require.Empty(t, err)

	tag = database.Tag{
		Category: "task",
		Name:     "tag_" + fixtureUUID().String(),
		Group:    "Group One",
		Scope:    types.MCPTagScope,
	}
	mcpTag, err := ts.CreateTag(ctx, tag)
	require.Empty(t, err)

	tags, err = ts.AllTags(ctx, nil)
	require.Empty(t, err)
	require.Equal(t, 6, len(tags))

	builtIn := false
	filter := &types.TagFilter{
		Scopes:     []types.TagScope{types.ModelTagScope, types.DatasetTagScope, types.CodeTagScope, types.PromptTagScope, types.SpaceTagScope},
		Categories: []string{"task"},
		BuiltIn:    &builtIn,
	}
	tags, err = ts.AllTags(ctx, filter)
	require.Empty(t, err)
	require.Equal(t, 2, len(tags))

	filterSearch := &types.TagFilter{
		Scopes:     []types.TagScope{types.ModelTagScope, types.DatasetTagScope, types.CodeTagScope, types.PromptTagScope, types.SpaceTagScope},
		Categories: []string{"task"},
		BuiltIn:    &builtIn,
		Search:     "search",
	}

	tags, err = ts.AllTags(ctx, filterSearch)
	require.Empty(t, err)
	require.Equal(t, 1, len(tags))

	filterSearchNoResult := &types.TagFilter{
		Scopes:     []types.TagScope{types.ModelTagScope, types.DatasetTagScope, types.CodeTagScope, types.PromptTagScope, types.SpaceTagScope},
		Categories: []string{"task"},
		BuiltIn:    &builtIn,
		Search:     "noResult",
	}

	tags, err = ts.AllTags(ctx, filterSearchNoResult)
	require.Empty(t, err)
	require.Equal(t, 0, len(tags))

	modelTags, err := ts.AllModelTags(ctx)
	require.Empty(t, err)
	require.Equal(t, 1, len(modelTags))
	require.Equal(t, modelTag.Name, modelTags[0].Name)

	datasetTags, err := ts.AllDatasetTags(ctx)
	require.Empty(t, err)
	require.Equal(t, 1, len(datasetTags))
	require.Equal(t, datasetTag.Name, datasetTags[0].Name)

	codeTags, err := ts.AllCodeTags(ctx)
	require.Empty(t, err)
	require.Equal(t, 1, len(codeTags))
	require.Equal(t, codeTag.Name, codeTags[0].Name)

	promptTags, err := ts.AllPromptTags(ctx)
	require.Empty(t, err)
	require.Equal(t, 1, len(promptTags))
	require.Equal(t, promptTag.Name, promptTags[0].Name)

	spaceTags, err := ts.AllSpaceTags(ctx)
	require.Empty(t, err)
	require.Equal(t, 1, len(spaceTags))
	require.Equal(t, spaceTag.Name, spaceTags[0].Name)

	mcpTags, err := ts.AllMCPTags(ctx)
	require.Empty(t, err)
	require.Equal(t, 1, len(mcpTags))
	require.Equal(t, mcpTag.Name, mcpTags[0].Name)
}

func TestTagStore_AllTagsWithPagination(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesTag)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var err error
	// clear all existing data
	_, err = db.Core.NewDelete().Model(&database.Tag{}).Where("1=1").Exec(ctx)
	require.Empty(t, err)

	ts := database.NewTagStoreWithDB(db)

	// insert 5 tags
	for i := 0; i < 5; i++ {
		_, err = ts.CreateTag(ctx, database.Tag{
			Category: "task",
			Name:     fmt.Sprintf("tag_%s_%d", fixtureUUID().String(), i),
			Group:    "Group One",
			Scope:    types.ModelTagScope,
		})
		require.Empty(t, err)
	}

	// no pagination (per=0, page=0) returns all
	tags, total, err := ts.AllTagsWithPagination(ctx, nil, 0, 0)
	require.Empty(t, err)
	require.Equal(t, 5, total)
	require.Equal(t, 5, len(tags))

	// page 1 with per=2
	tags, total, err = ts.AllTagsWithPagination(ctx, nil, 2, 1)
	require.Empty(t, err)
	require.Equal(t, 5, total)
	require.Equal(t, 2, len(tags))

	// page 2 with per=2
	tags, total, err = ts.AllTagsWithPagination(ctx, nil, 2, 2)
	require.Empty(t, err)
	require.Equal(t, 5, total)
	require.Equal(t, 2, len(tags))

	// page 3 with per=2 (last page, only 1 tag)
	tags, total, err = ts.AllTagsWithPagination(ctx, nil, 2, 3)
	require.Empty(t, err)
	require.Equal(t, 5, total)
	require.Equal(t, 1, len(tags))

	// with filter
	builtIn := false
	filter := &types.TagFilter{
		Scopes:     []types.TagScope{types.ModelTagScope},
		Categories: []string{"task"},
		BuiltIn:    &builtIn,
	}
	tags, total, err = ts.AllTagsWithPagination(ctx, filter, 3, 1)
	require.Empty(t, err)
	require.Equal(t, 5, total)
	require.Equal(t, 3, len(tags))

	// filter with no results
	filterSearchNoResult := &types.TagFilter{
		Scopes:     []types.TagScope{types.ModelTagScope},
		Categories: []string{"task"},
		BuiltIn:    &builtIn,
		Search:     "noResult",
	}
	tags, total, err = ts.AllTagsWithPagination(ctx, filterSearchNoResult, 10, 1)
	require.Empty(t, err)
	require.Equal(t, 0, total)
	require.Equal(t, 0, len(tags))
}

// TestAllModelCategories tests the AllModelCategories method
func TestTagStore_AllModelCategories(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesTag)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var err error
	//clear all existing data
	_, err = db.Core.NewDelete().Model(&database.TagCategory{}).Where("1=1").Exec(ctx)
	require.Empty(t, err)

	ts := database.NewTagStoreWithDB(db)
	tags, err := ts.AllModelCategories(ctx)
	require.Empty(t, err)
	require.Len(t, tags, 0)

	tc1 := &database.TagCategory{
		Name:  "tc_1",
		Scope: types.ModelTagScope,
	}
	tc2 := &database.TagCategory{
		Name:  "tc_2",
		Scope: types.DatasetTagScope,
	}
	_, err = db.Core.NewInsert().Model(tc1).Exec(ctx)
	require.Empty(t, err)
	_, err = db.Core.NewInsert().Model(tc2).Exec(ctx)
	require.Empty(t, err)

	tags, err = ts.AllModelCategories(ctx)
	require.Empty(t, err)
	require.Len(t, tags, 1)
}

// TestAllPromptCategories tests the AllPromptCategories method
func TestTagStore_AllPromptCategories(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesTag)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var err error
	//clear all existing data
	_, err = db.Core.NewDelete().Model(&database.TagCategory{}).Where("1=1").Exec(ctx)
	require.Empty(t, err)

	ts := database.NewTagStoreWithDB(db)
	tags, err := ts.AllPromptCategories(ctx)
	require.Empty(t, err)
	require.Len(t, tags, 0)

	tc1 := &database.TagCategory{
		Name:  "tc_1",
		Scope: types.ModelTagScope,
	}
	tc2 := &database.TagCategory{
		Name:  "tc_2",
		Scope: types.PromptTagScope,
	}
	_, err = db.Core.NewInsert().Model(tc1).Exec(ctx)
	require.Empty(t, err)
	_, err = db.Core.NewInsert().Model(tc2).Exec(ctx)
	require.Empty(t, err)

	tags, err = ts.AllPromptCategories(ctx)
	require.Empty(t, err)
	require.Len(t, tags, 1)
}

// TestAllDatasetCategories tests the AllDatasetCategories method
func TestTagStore_AllDatasetCategories(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesTag)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var err error
	//clear all existing data
	_, err = db.Core.NewDelete().Model(&database.TagCategory{}).Where("1=1").Exec(ctx)
	require.Empty(t, err)

	ts := database.NewTagStoreWithDB(db)
	tags, err := ts.AllDatasetCategories(ctx)
	require.Empty(t, err)
	require.Len(t, tags, 0)

	tc1 := &database.TagCategory{
		Name:  "tc_1",
		Scope: types.ModelTagScope,
	}
	tc2 := &database.TagCategory{
		Name:  "tc_2",
		Scope: types.DatasetTagScope,
	}
	_, err = db.Core.NewInsert().Model(tc1).Exec(ctx)
	require.Empty(t, err)
	_, err = db.Core.NewInsert().Model(tc2).Exec(ctx)
	require.Empty(t, err)

	tags, err = ts.AllDatasetCategories(ctx)
	require.Empty(t, err)
	require.Len(t, tags, 1)
}

// TestAllCodeCategories tests the AllCodeCategories method
func TestTagStore_AllCodeCategories(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesTag)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var err error
	//clear all existing data
	_, err = db.Core.NewDelete().Model(&database.TagCategory{}).Where("1=1").Exec(ctx)
	require.Empty(t, err)

	ts := database.NewTagStoreWithDB(db)
	tags, err := ts.AllCodeCategories(ctx)
	require.Empty(t, err)
	require.Len(t, tags, 0)

	tc1 := &database.TagCategory{
		Name:  "tc_1",
		Scope: types.ModelTagScope,
	}
	tc2 := &database.TagCategory{
		Name:  "tc_2",
		Scope: types.CodeTagScope,
	}
	_, err = db.Core.NewInsert().Model(tc1).Exec(ctx)
	require.Empty(t, err)
	_, err = db.Core.NewInsert().Model(tc2).Exec(ctx)
	require.Empty(t, err)

	tags, err = ts.AllCodeCategories(ctx)
	require.Empty(t, err)
	require.Len(t, tags, 1)
}

// TestAllSpaceCategories tests the AllSpaceCategories method
func TestTagStore_AllSpaceCategories(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesTag)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var err error
	//clear all existing data
	_, err = db.Core.NewDelete().Model(&database.TagCategory{}).Where("1=1").Exec(ctx)
	require.Empty(t, err)

	ts := database.NewTagStoreWithDB(db)
	tags, err := ts.AllSpaceCategories(ctx)
	require.Empty(t, err)
	require.Len(t, tags, 0)

	tc1 := &database.TagCategory{
		Name:  "tc_1",
		Scope: types.ModelTagScope,
	}
	tc2 := &database.TagCategory{
		Name:  "tc_2",
		Scope: types.SpaceTagScope,
	}
	_, err = db.Core.NewInsert().Model(tc1).Exec(ctx)
	require.Empty(t, err)
	_, err = db.Core.NewInsert().Model(tc2).Exec(ctx)
	require.Empty(t, err)

	tags, err = ts.AllSpaceCategories(ctx)
	require.Empty(t, err)
	require.Len(t, tags, 1)
}

// TestCreateTag tests the CreateTag method
func TestTagStore_CreateTag(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesTag)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var err error
	ts := database.NewTagStoreWithDB(db)
	tag := database.Tag{
		Category: "task",
		Name:     "tag_" + fixtureUUID().String(),
		Group:    "",
		Scope:    types.ModelTagScope,
	}
	t1, err := ts.CreateTag(ctx, tag)
	require.Empty(t, err)
	require.NotEmpty(t, t1.ID)
}

// TestSetMetaTags tests the SetMetaTags method
func TestTagStore_SetMetaTags(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesTag)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// insert a new repo
	rs := database.NewRepoStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db))
	userName := "user_name_" + fixtureUUID().String()
	repoName := "repo_name_" + fixtureUUID().String()
	repo, err := rs.CreateRepo(ctx, withTupleNamespace(t, db, database.Repository{
		UserID:         1,
		Path:           fmt.Sprintf("%s/%s", userName, repoName),
		GitPath:        fmt.Sprintf("models_%s/%s", userName, repoName),
		Name:           repoName,
		Nickname:       "",
		Description:    "",
		Private:        false,
		RepositoryType: types.ModelRepo,
	}, fixtureOptions))
	require.Empty(t, err)
	require.NotNil(t, repo)

	ts := database.NewTagStoreWithDB(db)
	var tags []*database.Tag
	_, err = ts.CreateCategory(ctx, database.TagCategory{
		Name: "industry",
	})
	require.Nil(t, err)
	_, err = ts.CreateCategory(ctx, database.TagCategory{Name: "task"})
	require.NoError(t, err)
	tag, err := ts.CreateTag(ctx, database.Tag{
		Name:     "xxx",
		Category: "industry",
		Scope:    types.ModelTagScope,
		BuiltIn:  true,
	})
	require.Nil(t, err)
	err = ts.UpsertRepoTags(ctx, repo.ID, []int64{}, []int64{tag.ID})
	require.Nil(t, err)

	getRepoTags, err := rs.Tags(ctx, repo.ID)
	require.Empty(t, err)
	require.Len(t, getRepoTags, 1)

	tags = append(tags, &database.Tag{
		Name:     "tag_" + fixtureUUID().String(),
		Category: "task",
		Group:    "",
		Scope:    types.ModelTagScope,
		BuiltIn:  true,
		ShowName: "",
	})
	tags = append(tags, &database.Tag{
		Name:     "tag_" + fixtureUUID().String(),
		Category: "framework",
		Group:    "",
		Scope:    types.ModelTagScope,
		BuiltIn:  true,
		ShowName: "",
	})
	for i, tag := range tags {
		updateTag, err := ts.CreateTag(ctx, *tag)
		require.NoError(t, err)
		tags[i] = updateTag
	}
	_, err = ts.SetMetaTags(ctx, types.ModelRepo, userName, repoName, tags)
	// should report err as framework tag is not allowed
	require.NotEmpty(t, err)

	tags = tags[:1]
	repoTags, err := ts.SetMetaTags(ctx, types.ModelRepo, userName, repoName, tags)
	require.Empty(t, err)
	require.Len(t, repoTags, 1)

	getRepoTags, err = rs.Tags(ctx, repo.ID)
	require.Empty(t, err)
	require.Len(t, getRepoTags, 2)
}

// TestSetLibraryTag tests the SetLibraryTag method
func TestTagStore_SetLibraryTag(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesTag)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// insert a new repo
	rs := database.NewRepoStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db))
	userName := "user_name_" + fixtureUUID().String()
	repoName := "repo_name_" + fixtureUUID().String()
	repo, err := rs.CreateRepo(ctx, withTupleNamespace(t, db, database.Repository{
		UserID:         1,
		Path:           fmt.Sprintf("%s/%s", userName, repoName),
		GitPath:        fmt.Sprintf("models_%s/%s", userName, repoName),
		Name:           repoName,
		Nickname:       "",
		Description:    "",
		Private:        false,
		RepositoryType: types.ModelRepo,
	}, fixtureOptions))
	require.Empty(t, err)
	require.NotNil(t, repo)

	ts := database.NewTagStoreWithDB(db)
	tag := database.Tag{
		Category: "task",
		Name:     "tag_" + fixtureUUID().String(),
		Group:    "",
		Scope:    types.ModelTagScope,
	}
	oldTag, err := ts.CreateTag(ctx, tag)
	require.Empty(t, err)

	tag = database.Tag{
		Category: "task",
		Name:     "tag_" + fixtureUUID().String(),
		Group:    "",
		Scope:    types.ModelTagScope,
	}
	newTag, err := ts.CreateTag(ctx, tag)
	require.Empty(t, err)

	err = ts.SetLibraryTag(ctx, types.ModelRepo, userName, repoName, newTag, oldTag)
	require.Empty(t, err)

	repoTagStore := database.NewRepoStoreWithDB(db)
	tags, err := repoTagStore.Tags(ctx, repo.ID)
	require.Empty(t, err)
	require.Len(t, tags, 1)
}

// TestUpsertRepoTags tests the UpsertRepoTags method
func TestTagStore_UpsertRepoTags(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesTag)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	ts := database.NewTagStoreWithDB(db)
	tag := database.Tag{
		Category: "task",
		Name:     "tag_" + fixtureUUID().String(),
		Group:    "",
		Scope:    types.ModelTagScope,
	}
	oldTag, err := ts.CreateTag(ctx, tag)
	require.Empty(t, err)

	// insert a new repo with tags
	rs := database.NewRepoStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db))
	userName := "user_name_" + fixtureUUID().String()
	repoName := "repo_name_" + fixtureUUID().String()
	repo, err := rs.CreateRepo(ctx, withTupleNamespace(t, db, database.Repository{
		UserID:         1,
		Path:           fmt.Sprintf("%s/%s", userName, repoName),
		GitPath:        fmt.Sprintf("models_%s/%s", userName, repoName),
		Name:           repoName,
		Nickname:       "",
		Description:    "",
		Private:        false,
		RepositoryType: types.ModelRepo,
		Tags:           []database.Tag{*oldTag},
	}, fixtureOptions))
	require.Empty(t, err)
	require.NotNil(t, repo)
	require.Len(t, repo.Tags, 1)

	oldTagIds := make([]int64, 0, len(repo.Tags))
	oldTagIds = append(oldTagIds, repo.Tags[0].ID)

	tag = database.Tag{
		Category: "task",
		Name:     "tag_" + fixtureUUID().String(),
		Group:    "",
		Scope:    types.ModelTagScope,
	}
	newTag, err := ts.CreateTag(ctx, tag)
	require.Empty(t, err)
	newTagIds := make([]int64, 0, 2)
	newTagIds = append(newTagIds, newTag.ID)
	newTagIds = append(newTagIds, oldTag.ID)

	err = ts.UpsertRepoTags(ctx, repo.ID, oldTagIds, newTagIds)
	require.Empty(t, err)
	repoTags, err := rs.Tags(ctx, repo.ID)
	require.Empty(t, err)
	require.Len(t, repoTags, 2)
}

// TestRemoveRepoTags tests the RemoveRepoTags method
func TestTagStore_RemoveRepoTags(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesTag)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	ts := database.NewTagStoreWithDB(db)
	tag := database.Tag{
		Category: "task",
		Name:     "tag_" + fixtureUUID().String(),
		Group:    "",
		Scope:    types.ModelTagScope,
	}
	tag1, err := ts.CreateTag(ctx, tag)
	require.Empty(t, err)
	require.NotEmpty(t, tag1.ID)
	tag = database.Tag{
		Category: "task",
		Name:     "tag_" + fixtureUUID().String(),
		Group:    "",
		Scope:    types.ModelTagScope,
	}
	tag2, err := ts.CreateTag(ctx, tag)
	require.Empty(t, err)
	require.NotEmpty(t, tag2.ID)

	// insert a new repo with tags
	rs := database.NewRepoStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db))
	userName := "user_name_" + fixtureUUID().String()
	repoName := "repo_name_" + fixtureUUID().String()
	repo, err := rs.CreateRepo(ctx, withTupleNamespace(t, db, database.Repository{
		UserID:         1,
		Path:           fmt.Sprintf("%s/%s", userName, repoName),
		GitPath:        fmt.Sprintf("models_%s/%s", userName, repoName),
		Name:           repoName,
		Nickname:       "",
		Description:    "",
		Private:        false,
		RepositoryType: types.ModelRepo,
	}, fixtureOptions))
	require.Empty(t, err)
	require.NotNil(t, repo)
	// set repo tags
	err = ts.UpsertRepoTags(ctx, repo.ID, []int64{}, []int64{tag1.ID, tag2.ID})
	require.Empty(t, err)

	removeTagIds := make([]int64, 0, 1)
	removeTagIds = append(removeTagIds, tag2.ID)

	err = ts.RemoveRepoTags(ctx, repo.ID, removeTagIds)
	require.Empty(t, err)
	repoTags, err := rs.Tags(ctx, repo.ID)
	require.Empty(t, err)
	require.Len(t, repoTags, 1)
	require.EqualValues(t, repoTags[0], *tag1)

}

// TestRemoveRepoTags tests the RemoveRepoTagsByCategory method
func TestTagStore_RemoveRepoTagsByCategory(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesTag)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	ts := database.NewTagStoreWithDB(db)
	tag := database.Tag{
		Category: "task",
		Name:     "tag_" + fixtureUUID().String(),
		Group:    "",
		Scope:    types.ModelTagScope,
	}
	tag1, err := ts.CreateTag(ctx, tag)
	require.Empty(t, err)
	require.NotEmpty(t, tag1.ID)
	tag = database.Tag{
		Category: "task",
		Name:     "tag_" + fixtureUUID().String(),
		Group:    "",
		Scope:    types.ModelTagScope,
	}
	tag2, err := ts.CreateTag(ctx, tag)
	require.Empty(t, err)
	require.NotEmpty(t, tag2.ID)

	// insert a new repo with tags
	rs := database.NewRepoStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db))
	userName := "user_name_" + fixtureUUID().String()
	repoName := "repo_name_" + fixtureUUID().String()
	repo, err := rs.CreateRepo(ctx, withTupleNamespace(t, db, database.Repository{
		UserID:         1,
		Path:           fmt.Sprintf("%s/%s", userName, repoName),
		GitPath:        fmt.Sprintf("models_%s/%s", userName, repoName),
		Name:           repoName,
		Nickname:       "",
		Description:    "",
		Private:        false,
		RepositoryType: types.ModelRepo,
	}, fixtureOptions))
	require.Empty(t, err)
	require.NotNil(t, repo)
	// set repo tags
	err = ts.UpsertRepoTags(ctx, repo.ID, []int64{}, []int64{tag1.ID, tag2.ID})
	require.Empty(t, err)

	err = ts.RemoveRepoTagsByCategory(ctx, repo.ID, []string{"task"})
	require.Nil(t, err)

}

func TestTagStore_ReplaceRepoTagsByCategoryAndSource_AutoKeepsManual(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesTag)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	ts := database.NewTagStoreWithDB(db)
	rs := database.NewRepoStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db))

	tag1, err := ts.CreateTag(ctx, database.Tag{
		Category: "industry",
		Name:     "finance_" + fixtureUUID().String(),
		Group:    "",
		Scope:    types.DatasetTagScope,
	})
	require.NoError(t, err)
	tag2, err := ts.CreateTag(ctx, database.Tag{
		Category: "industry",
		Name:     "healthcare_" + fixtureUUID().String(),
		Group:    "",
		Scope:    types.DatasetTagScope,
	})
	require.NoError(t, err)

	repo, err := rs.CreateRepo(ctx, withTupleNamespace(t, db, database.Repository{
		UserID:         1,
		Path:           fmt.Sprintf("user_%s/repo_%s", fixtureUUID().String(), fixtureUUID().String()),
		GitPath:        fmt.Sprintf("datasets_user_%s/repo_%s", fixtureUUID().String(), fixtureUUID().String()),
		Name:           "repo",
		Nickname:       "",
		Description:    "",
		Private:        false,
		RepositoryType: types.DatasetRepo,
	}, fixtureOptions))
	require.NoError(t, err)

	err = ts.UpsertRepoTags(ctx, repo.ID, nil, []int64{tag1.ID})
	require.NoError(t, err)

	err = ts.ReplaceRepoTagsByCategoryAndSource(ctx, repo.ID, "industry", types.TagSourceAuto, []int64{tag1.ID, tag2.ID})
	require.NoError(t, err)

	var repoTags []database.RepositoryTag
	err = db.Core.NewSelect().
		Model(&repoTags).
		Where("repository_id = ?", repo.ID).
		Order("tag_id ASC").
		Scan(ctx)
	require.NoError(t, err)
	require.Len(t, repoTags, 2)
	require.Equal(t, tag1.ID, repoTags[0].TagID)
	require.Equal(t, types.TagSourceManual, repoTags[0].Source)
	require.Equal(t, tag2.ID, repoTags[1].TagID)
	require.Equal(t, types.TagSourceAuto, repoTags[1].Source)
}

func TestTagStore_ReplaceRepoTagsByCategoryAndSource_ManualPromotesAuto(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesTag)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	ts := database.NewTagStoreWithDB(db)
	rs := database.NewRepoStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db))

	tag1, err := ts.CreateTag(ctx, database.Tag{
		Category: "industry",
		Name:     "finance_" + fixtureUUID().String(),
		Group:    "",
		Scope:    types.DatasetTagScope,
	})
	require.NoError(t, err)

	repo, err := rs.CreateRepo(ctx, withTupleNamespace(t, db, database.Repository{
		UserID:         1,
		Path:           fmt.Sprintf("user_%s/repo_%s", fixtureUUID().String(), fixtureUUID().String()),
		GitPath:        fmt.Sprintf("datasets_user_%s/repo_%s", fixtureUUID().String(), fixtureUUID().String()),
		Name:           "repo",
		Nickname:       "",
		Description:    "",
		Private:        false,
		RepositoryType: types.DatasetRepo,
	}, fixtureOptions))
	require.NoError(t, err)

	err = ts.ReplaceRepoTagsByCategoryAndSource(ctx, repo.ID, "industry", types.TagSourceAuto, []int64{tag1.ID})
	require.NoError(t, err)

	err = ts.ReplaceRepoTagsByCategoryAndSource(ctx, repo.ID, "industry", types.TagSourceManual, []int64{tag1.ID})
	require.NoError(t, err)

	var repoTag database.RepositoryTag
	err = db.Core.NewSelect().
		Model(&repoTag).
		Where("repository_id = ?", repo.ID).
		Where("tag_id = ?", tag1.ID).
		Scan(ctx)
	require.NoError(t, err)
	require.Equal(t, types.TagSourceManual, repoTag.Source)
}

func TestTagStore_FindTagByID(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesTag)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var err error
	ts := database.NewTagStoreWithDB(db)
	tag := database.Tag{
		Category: "task",
		Name:     "tag_" + fixtureUUID().String(),
		Group:    "",
		Scope:    types.ModelTagScope,
	}
	t1, err := ts.CreateTag(ctx, tag)
	require.Empty(t, err)
	require.NotEmpty(t, t1.ID)

	tag1, err := ts.FindTagByID(ctx, t1.ID)
	require.Empty(t, err)
	require.Equal(t, tag1.ID, t1.ID)
	require.Equal(t, tag1.Name, t1.Name)
}

func TestTagStore_UpdateTagByID(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesTag)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	ts := database.NewTagStoreWithDB(db)

	tag := database.Tag{
		Category: "task",
		Name:     "tag_" + fixtureUUID().String(),
		Group:    "",
		Scope:    types.ModelTagScope,
	}
	t1, err := ts.CreateTag(ctx, tag)
	require.Empty(t, err)
	require.NotEmpty(t, t1.ID)

	newName := "new_tag_" + fixtureUUID().String()

	t1.Name = newName

	tag1, err := ts.UpdateTagByID(ctx, t1)
	require.Empty(t, err)
	require.Equal(t, tag1.Name, newName)

}

func TestTagStore_DeleteTagByID(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesTag)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	ts := database.NewTagStoreWithDB(db)
	tag := database.Tag{
		Category: "task",
		Name:     "tag_" + fixtureUUID().String(),
		Group:    "",
		Scope:    types.ModelTagScope,
	}
	tag1, err := ts.CreateTag(ctx, tag)
	require.Empty(t, err)
	require.NotEmpty(t, tag1.ID)

	// insert a new repo with tags
	rs := database.NewRepoStoreWithDBAndJobClients(db, nil, fixtureOptions.jobs(db))
	userName := "user_name_" + fixtureUUID().String()
	repoName := "repo_name_" + fixtureUUID().String()
	repo, err := rs.CreateRepo(ctx, withTupleNamespace(t, db, database.Repository{
		UserID:         1,
		Path:           fmt.Sprintf("%s/%s", userName, repoName),
		GitPath:        fmt.Sprintf("models_%s/%s", userName, repoName),
		Name:           repoName,
		Nickname:       "",
		Description:    "",
		Private:        false,
		RepositoryType: types.ModelRepo,
	}, fixtureOptions))
	require.Empty(t, err)
	require.NotNil(t, repo)

	// set repo tags
	err = ts.UpsertRepoTags(ctx, repo.ID, []int64{}, []int64{tag1.ID})
	require.Empty(t, err)

	err = ts.DeleteTagByID(ctx, tag1.ID)
	require.Empty(t, err)

	_, err = ts.FindTagByID(ctx, tag1.ID)
	require.NotEmpty(t, err)

}

func TestTagStore_Category_CURD(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesTag)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	ts := database.NewTagStoreWithDB(db)

	categories, err := ts.AllCategories(ctx, "", "")
	require.Empty(t, err)
	require.NotEmpty(t, categories)

	total := len(categories)

	byName, err := ts.AllCategories(ctx, "", "frame")
	require.Empty(t, err)
	require.Len(t, byName, 1)
	require.Equal(t, "framework", byName[0].Name)

	byShowName, err := ts.AllCategories(ctx, "", "许可证")
	require.Empty(t, err)
	require.Len(t, byShowName, 4)
	for _, category := range byShowName {
		require.Equal(t, "license", category.Name)
	}

	catetory, err := ts.CreateCategory(ctx, database.TagCategory{
		Name:     "test-category",
		Scope:    "test-scope",
		ShowName: "测试分类",
		Enabled:  true,
	})
	require.Empty(t, err)
	require.NotEmpty(t, catetory)

	id := catetory.ID

	catetory, err = ts.UpdateCategory(ctx, database.TagCategory{
		ID:       1,
		Name:     "test-category1",
		Scope:    "test-scope1",
		ShowName: "测试分类1",
		Enabled:  false,
	})
	require.Empty(t, err)
	require.NotEmpty(t, catetory)

	categories, err = ts.AllCategories(ctx, "", "")
	require.Empty(t, err)
	require.NotEmpty(t, categories)
	require.Equal(t, "test-category1", categories[0].Name)
	require.Equal(t, "test-scope1", string(categories[0].Scope))
	require.Equal(t, "测试分类1", categories[0].ShowName)
	require.Equal(t, false, categories[0].Enabled)

	err = ts.DeleteCategory(ctx, id)
	require.Empty(t, err)

	categories, err = ts.AllCategories(ctx, "", "")
	require.Empty(t, err)
	require.Equal(t, total, len(categories))
}

func TestTagStore_CheckTagIDsExist(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesTag)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	ts := database.NewTagStoreWithDB(db)

	tagIDs := []int64{1, 2, 3}
	err := ts.CheckTagIDsExist(ctx, tagIDs)
	require.Empty(t, err)
}

func TestTagStore_CheckTagIDsExistInScope(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesTag)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	ts := database.NewTagStoreWithDB(db)

	// Look up seeded organization industry tags
	var tagInternet, tagFinance database.Tag
	err := db.Core.NewSelect().Model(&tagInternet).
		Where("name = ? AND category = ? AND scope = ?", "internet", "industry", "organization").
		Scan(ctx)
	require.Nil(t, err)
	err = db.Core.NewSelect().Model(&tagFinance).
		Where("name = ? AND category = ? AND scope = ?", "finance", "industry", "organization").
		Scan(ctx)
	require.Nil(t, err)

	// Valid: org-scoped tags exist
	err = ts.CheckTagIDsExistInScope(ctx, []int64{tagInternet.ID, tagFinance.ID}, types.OrganizationTagScope, string(types.IndustryCategory))
	require.Nil(t, err)

	// Invalid: non-existent ID
	err = ts.CheckTagIDsExistInScope(ctx, []int64{99999}, types.OrganizationTagScope, "")
	require.NotNil(t, err)
	require.Contains(t, err.Error(), "some tag IDs do not belong to the expected scope or do not exist")

	// Invalid: wrong scope (org tags queried as model scope)
	err = ts.CheckTagIDsExistInScope(ctx, []int64{tagInternet.ID}, types.ModelTagScope, "")
	require.NotNil(t, err)

	// Valid: correct scope without category filter
	err = ts.CheckTagIDsExistInScope(ctx, []int64{tagInternet.ID}, types.OrganizationTagScope, "")
	require.Nil(t, err)

	// Valid: empty IDs always pass
	err = ts.CheckTagIDsExistInScope(ctx, []int64{}, types.OrganizationTagScope, "")
	require.Nil(t, err)
}

// sqlFixturesTag shares exact SQL and columns and decodes only the selected test.
var sqlFixturesTag = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"deleteTagCategories_0985abb":  `DELETE FROM "tag_categories" AS "tag_category" WHERE (1=1)`,
		"selectTagCategories_9b680eb":  `SELECT "tag_category"."id", "tag_category"."name", "tag_category"."show_name", "tag_category"."scope", "tag_category"."enabled", "tag_category"."auto_detected" FROM "tag_categories" AS "tag_category" WHERE (scope = 'code') ORDER BY "id"`,
		"insertTagCategories_61de2c3":  `INSERT INTO "tag_categories" ("id", "name", "show_name", "scope", "enabled", "auto_detected") VALUES (DEFAULT, 'tc_1', '', 'model', DEFAULT, DEFAULT) RETURNING "id", "enabled", "auto_detected"`,
		"selectTagCategories_4e41ef7":  `SELECT "tag_category"."id", "tag_category"."name", "tag_category"."show_name", "tag_category"."scope", "tag_category"."enabled", "tag_category"."auto_detected" FROM "tag_categories" AS "tag_category" WHERE (scope = 'dataset') ORDER BY "id"`,
		"insertTagCategories_eaddcc5":  `INSERT INTO "tag_categories" ("id", "name", "show_name", "scope", "enabled", "auto_detected") VALUES (DEFAULT, 'tc_2', '', 'dataset', DEFAULT, DEFAULT) RETURNING "id", "enabled", "auto_detected"`,
		"selectTagCategories_411481a":  `SELECT "tag_category"."id", "tag_category"."name", "tag_category"."show_name", "tag_category"."scope", "tag_category"."enabled", "tag_category"."auto_detected" FROM "tag_categories" AS "tag_category" WHERE (scope = 'model') ORDER BY "id"`,
		"selectTagCategories_60cf4fb":  `SELECT "tag_category"."id", "tag_category"."name", "tag_category"."show_name", "tag_category"."scope", "tag_category"."enabled", "tag_category"."auto_detected" FROM "tag_categories" AS "tag_category" WHERE (scope = 'prompt') ORDER BY "id"`,
		"selectTagCategories_b20faa4":  `SELECT "tag_category"."id", "tag_category"."name", "tag_category"."show_name", "tag_category"."scope", "tag_category"."enabled", "tag_category"."auto_detected" FROM "tag_categories" AS "tag_category" WHERE (scope = 'space') ORDER BY "id"`,
		"selectTags_6d5ecf8":           `SELECT "tag"."id", "tag"."name", "tag"."category", "tag"."group", "tag"."scope", "tag"."built_in", "tag"."show_name", "tag"."i18n_key", "tag"."created_at", "tag"."updated_at" FROM "tags" AS "tag" ORDER BY "id" DESC`,
		"selectTagCategories_d7b6eef":  `SELECT "tag_category"."id", "tag_category"."name", "tag_category"."show_name", "tag_category"."scope", "tag_category"."enabled", "tag_category"."auto_detected" FROM "tag_categories" AS "tag_category" ORDER BY "id"`,
		"selectTags_0fb4375":           `SELECT "tag"."id", "tag"."name", "tag"."category", "tag"."group", "tag"."scope", "tag"."built_in", "tag"."show_name", "tag"."i18n_key", "tag"."created_at", "tag"."updated_at" FROM "tags" AS "tag" WHERE (name = 'tag_31e0c8ac-d3c7-54f6-90e1-a22a7f21fcb9' and category = 'task' and scope = 'model')`,
		"selectRepositoryTags_84f502f": `SELECT "repository_tag"."id", "repository_tag"."tag_id", "repository_tag"."source" FROM "repository_tags" AS "repository_tag" JOIN tags ON repository_tag.tag_id = tags.id WHERE (repository_tag.repository_id = 340) AND (tags.category = 'industry')`,
		"selectRepositoryTags_7342717": `SELECT tags.* FROM "repository_tags" AS "repository_tag" JOIN tags ON repository_tag.tag_id = tags.id WHERE (repository_tag.repository_id = 334) AND (repository_tag.count > 0)`,
		"selectRepositories_2366568":   `SELECT "repository"."id" FROM "repositories" AS "repository" WHERE (LOWER(git_path) = LOWER('models_user_name_74b9a14b-9c27-5c06-be8d-5970a6b22286/repo_name_3bf5e0ad-e85c-54e9-a7a8-44eab4f11db0')) AND "repository"."deleted_at" IS NULL`,
		"selectTags_ed2f6c7":           `SELECT "repository_tag"."repository_id", "tag"."id", "tag"."name", "tag"."category", "tag"."group", "tag"."scope", "tag"."built_in", "tag"."show_name", "tag"."i18n_key", "tag"."created_at", "tag"."updated_at" FROM "tags" AS "tag" JOIN "repository_tags" AS "repository_tag" ON ("repository_tag"."repository_id") IN (334) WHERE ("tag"."id" = "repository_tag"."tag_id")`,
	},
	Columns: map[string][]string{
		"tagCategoriesFields_f3abc42":  {"id", "name", "show_name", "scope", "enabled", "auto_detected"},
		"tagsFields_e59c01e":           {"id", "name", "category", "group", "scope", "built_in", "show_name", "i18n_key", "created_at", "updated_at"},
		"usersFields_c304ed0":          {"id", "git_id", "name", "username", "email", "password", "namespace_id", "uuid", "account_status", "status_id", "reg_provider", "gender", "role_mask", "phone", "phone_area", "phone_verified", "email_verified", "last_login_at", "avatar", "company_verified", "password_hash", "homepage", "bio", "can_change_user_name", "verify_status", "labels", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"usersFields_4dde1b0":          {"id", "email", "account_status", "status_id", "verify_status", "deleted_at", "login_frozen", "retain_data", "created_at", "updated_at"},
		"namespacesFields_8857af1":     {"id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at"},
		"repositoriesFields_24577f2":   {"id", "description", "pending_publish", "labels", "license", "readme", "likes", "download_count", "http_clone_url", "ssh_clone_url", "source", "sync_status", "sensitive_check_status", "ms_path", "csg_path", "hf_path", "github_path", "lfs_objects_size", "star_count", "deleted_at", "org_inherit_blocked", "xnet_migration_intent", "created_at", "updated_at"},
		"namespacesFields_5ba20a5":     {"id", "path", "user_id", "namespace_type", "mirrored", "deleted_at", "uuid", "created_at", "updated_at", "user__id", "user__git_id", "user__name", "user__username", "user__email", "user__password", "user__namespace_id", "user__uuid", "user__account_status", "user__status_id", "user__reg_provider", "user__gender", "user__role_mask", "user__phone", "user__phone_area", "user__phone_verified", "user__email_verified", "user__last_login_at", "user__avatar", "user__company_verified", "user__password_hash", "user__homepage", "user__bio", "user__can_change_user_name", "user__verify_status", "user__labels", "user__deleted_at", "user__login_frozen", "user__retain_data", "user__created_at", "user__updated_at"},
		"repositoryTagsFields_9f6a8e2": {"id", "name", "category", "group", "scope", "built_in", "show_name", "created_at", "updated_at", "i18n_key"},
		"tagsFields_4660b54":           {"repository_id", "id", "name", "category", "group", "scope", "built_in", "show_name", "i18n_key", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestTagStore_AllCodeCategories": {
			"default": `[
{"affected":27,"sql_ref":"deleteTagCategories_0985abb"},
{"sql_ref":"selectTagCategories_9b680eb","columns_ref":"tagCategoriesFields_f3abc42"},
{"columns":["id","enabled","auto_detected"],"rows":[[43,true,false]],"sql_ref":"insertTagCategories_61de2c3"},
{"sql":"INSERT INTO \"tag_categories\" (\"id\", \"name\", \"show_name\", \"scope\", \"enabled\", \"auto_detected\") VALUES (DEFAULT, 'tc_2', '', 'code', DEFAULT, DEFAULT) RETURNING \"id\", \"enabled\", \"auto_detected\"","columns":["id","enabled","auto_detected"],"rows":[[44,true,false]]},
{"rows":[[44,"tc_2","","code",true,false]],"sql_ref":"selectTagCategories_9b680eb","columns_ref":"tagCategoriesFields_f3abc42"}
]`,
		},
		"TestTagStore_AllDatasetCategories": {
			"default": `[
{"affected":27,"sql_ref":"deleteTagCategories_0985abb"},
{"sql_ref":"selectTagCategories_4e41ef7","columns_ref":"tagCategoriesFields_f3abc42"},
{"columns":["id","enabled","auto_detected"],"rows":[[41,true,false]],"sql_ref":"insertTagCategories_61de2c3"},
{"columns":["id","enabled","auto_detected"],"rows":[[42,true,false]],"sql_ref":"insertTagCategories_eaddcc5"},
{"rows":[[42,"tc_2","","dataset",true,false]],"sql_ref":"selectTagCategories_4e41ef7","columns_ref":"tagCategoriesFields_f3abc42"}
]`,
		},
		"TestTagStore_AllModelCategories": {
			"default": `[
{"affected":27,"sql_ref":"deleteTagCategories_0985abb"},
{"sql_ref":"selectTagCategories_411481a","columns_ref":"tagCategoriesFields_f3abc42"},
{"columns":["id","enabled","auto_detected"],"rows":[[37,true,false]],"sql_ref":"insertTagCategories_61de2c3"},
{"columns":["id","enabled","auto_detected"],"rows":[[38,true,false]],"sql_ref":"insertTagCategories_eaddcc5"},
{"rows":[[37,"tc_1","","model",true,false]],"sql_ref":"selectTagCategories_411481a","columns_ref":"tagCategoriesFields_f3abc42"}
]`,
		},
		"TestTagStore_AllPromptCategories": {
			"default": `[
{"affected":27,"sql_ref":"deleteTagCategories_0985abb"},
{"sql_ref":"selectTagCategories_60cf4fb","columns_ref":"tagCategoriesFields_f3abc42"},
{"columns":["id","enabled","auto_detected"],"rows":[[39,true,false]],"sql_ref":"insertTagCategories_61de2c3"},
{"sql":"INSERT INTO \"tag_categories\" (\"id\", \"name\", \"show_name\", \"scope\", \"enabled\", \"auto_detected\") VALUES (DEFAULT, 'tc_2', '', 'prompt', DEFAULT, DEFAULT) RETURNING \"id\", \"enabled\", \"auto_detected\"","columns":["id","enabled","auto_detected"],"rows":[[40,true,false]]},
{"rows":[[40,"tc_2","","prompt",true,false]],"sql_ref":"selectTagCategories_60cf4fb","columns_ref":"tagCategoriesFields_f3abc42"}
]`,
		},
		"TestTagStore_AllSpaceCategories": {
			"default": `[
{"affected":27,"sql_ref":"deleteTagCategories_0985abb"},
{"sql_ref":"selectTagCategories_b20faa4","columns_ref":"tagCategoriesFields_f3abc42"},
{"columns":["id","enabled","auto_detected"],"rows":[[45,true,false]],"sql_ref":"insertTagCategories_61de2c3"},
{"sql":"INSERT INTO \"tag_categories\" (\"id\", \"name\", \"show_name\", \"scope\", \"enabled\", \"auto_detected\") VALUES (DEFAULT, 'tc_2', '', 'space', DEFAULT, DEFAULT) RETURNING \"id\", \"enabled\", \"auto_detected\"","columns":["id","enabled","auto_detected"],"rows":[[46,true,false]]},
{"rows":[[46,"tc_2","","space",true,false]],"sql_ref":"selectTagCategories_b20faa4","columns_ref":"tagCategoriesFields_f3abc42"}
]`,
		},
		"TestTagStore_AllTags": {
			"default": `[
{"sql":"DELETE FROM \"tags\" AS \"tag\" WHERE (1=1)","affected":311},
{"sql_ref":"selectTags_6d5ecf8","columns_ref":"tagsFields_e59c01e"},
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_59698308-3988-5052-a2cc-9b2c53f94d65', 'task', 'Group One', 'model', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[330,{"time":"2026-11-04T17:18:47.176219Z"},{"time":"2026-11-04T17:18:47.176219Z"}]]},
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_2674041c-1d3e-5123-8c49-de38b38ffc1b', 'library', 'Group One', 'dataset', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[331,{"time":"2026-11-04T17:18:47.176219Z"},{"time":"2026-11-04T17:18:47.176219Z"}]]},
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_9541183e-9922-5c78-aaa8-12dfc93d496asearch', 'task', 'Group One', 'code', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[332,{"time":"2026-11-04T17:18:47.176219Z"},{"time":"2026-11-04T17:18:47.176219Z"}]]},
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_c41e52dc-921f-5857-b935-f4927f098bf8search', 'library', 'Group One', 'prompt', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[333,{"time":"2026-11-04T17:18:47.176219Z"},{"time":"2026-11-04T17:18:47.176219Z"}]]},
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_0a0dac82-1451-5faf-b6c2-a832dddf135d', 'library', 'Group One', 'space', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[334,{"time":"2026-11-04T17:18:47.176219Z"},{"time":"2026-11-04T17:18:47.176219Z"}]]},
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_c4cf89be-5bef-5e77-8723-b00fd1218edb', 'task', 'Group One', 'mcp', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[335,{"time":"2026-11-04T17:18:47.176219Z"},{"time":"2026-11-04T17:18:47.176219Z"}]]},
{"sql_ref":"selectTags_6d5ecf8","columns_ref":"tagsFields_e59c01e","rows":[
  [335,"tag_c4cf89be-5bef-5e77-8723-b00fd1218edb","task","Group One","mcp",false,"","",{"time":"2026-11-04T17:18:47.176219Z"},{"time":"2026-11-04T17:18:47.176219Z"}],
  [334,"tag_0a0dac82-1451-5faf-b6c2-a832dddf135d","library","Group One","space",false,"","",{"time":"2026-11-04T17:18:47.176219Z"},{"time":"2026-11-04T17:18:47.176219Z"}],
  [333,"tag_c41e52dc-921f-5857-b935-f4927f098bf8search","library","Group One","prompt",false,"","",{"time":"2026-11-04T17:18:47.176219Z"},{"time":"2026-11-04T17:18:47.176219Z"}],
  [332,"tag_9541183e-9922-5c78-aaa8-12dfc93d496asearch","task","Group One","code",false,"","",{"time":"2026-11-04T17:18:47.176219Z"},{"time":"2026-11-04T17:18:47.176219Z"}],
  [331,"tag_2674041c-1d3e-5123-8c49-de38b38ffc1b","library","Group One","dataset",false,"","",{"time":"2026-11-04T17:18:47.176219Z"},{"time":"2026-11-04T17:18:47.176219Z"}],
  [330,"tag_59698308-3988-5052-a2cc-9b2c53f94d65","task","Group One","model",false,"","",{"time":"2026-11-04T17:18:47.176219Z"},{"time":"2026-11-04T17:18:47.176219Z"}]
]},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" WHERE (scope in ('model', 'dataset', 'code', 'prompt', 'space')) AND (category in ('task')) AND (built_in = FALSE) ORDER BY \"id\" DESC","columns_ref":"tagsFields_e59c01e","rows":[
  [332,"tag_9541183e-9922-5c78-aaa8-12dfc93d496asearch","task","Group One","code",false,"","",{"time":"2026-11-04T17:18:47.176219Z"},{"time":"2026-11-04T17:18:47.176219Z"}],
  [330,"tag_59698308-3988-5052-a2cc-9b2c53f94d65","task","Group One","model",false,"","",{"time":"2026-11-04T17:18:47.176219Z"},{"time":"2026-11-04T17:18:47.176219Z"}]
]},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" WHERE (scope in ('model', 'dataset', 'code', 'prompt', 'space')) AND (category in ('task')) AND (built_in = FALSE) AND (name like '%search%' OR show_name like '%search%') ORDER BY \"id\" DESC","rows":[[332,"tag_9541183e-9922-5c78-aaa8-12dfc93d496asearch","task","Group One","code",false,"","",{"time":"2026-11-04T17:18:47.176219Z"},{"time":"2026-11-04T17:18:47.176219Z"}]],"columns_ref":"tagsFields_e59c01e"},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" WHERE (scope in ('model', 'dataset', 'code', 'prompt', 'space')) AND (category in ('task')) AND (built_in = FALSE) AND (name like '%noResult%' OR show_name like '%noResult%') ORDER BY \"id\" DESC","columns_ref":"tagsFields_e59c01e"},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" WHERE (scope in ('model')) ORDER BY \"id\" DESC","rows":[[330,"tag_59698308-3988-5052-a2cc-9b2c53f94d65","task","Group One","model",false,"","",{"time":"2026-11-04T17:18:47.176219Z"},{"time":"2026-11-04T17:18:47.176219Z"}]],"columns_ref":"tagsFields_e59c01e"},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" WHERE (scope in ('dataset')) ORDER BY \"id\" DESC","rows":[[331,"tag_2674041c-1d3e-5123-8c49-de38b38ffc1b","library","Group One","dataset",false,"","",{"time":"2026-11-04T17:18:47.176219Z"},{"time":"2026-11-04T17:18:47.176219Z"}]],"columns_ref":"tagsFields_e59c01e"},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" WHERE (scope in ('code')) ORDER BY \"id\" DESC","rows":[[332,"tag_9541183e-9922-5c78-aaa8-12dfc93d496asearch","task","Group One","code",false,"","",{"time":"2026-11-04T17:18:47.176219Z"},{"time":"2026-11-04T17:18:47.176219Z"}]],"columns_ref":"tagsFields_e59c01e"},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" WHERE (scope in ('prompt')) ORDER BY \"id\" DESC","rows":[[333,"tag_c41e52dc-921f-5857-b935-f4927f098bf8search","library","Group One","prompt",false,"","",{"time":"2026-11-04T17:18:47.176219Z"},{"time":"2026-11-04T17:18:47.176219Z"}]],"columns_ref":"tagsFields_e59c01e"},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" WHERE (scope in ('space')) ORDER BY \"id\" DESC","rows":[[334,"tag_0a0dac82-1451-5faf-b6c2-a832dddf135d","library","Group One","space",false,"","",{"time":"2026-11-04T17:18:47.176219Z"},{"time":"2026-11-04T17:18:47.176219Z"}]],"columns_ref":"tagsFields_e59c01e"},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" WHERE (scope in ('mcp')) ORDER BY \"id\" DESC","rows":[[335,"tag_c4cf89be-5bef-5e77-8723-b00fd1218edb","task","Group One","mcp",false,"","",{"time":"2026-11-04T17:18:47.176219Z"},{"time":"2026-11-04T17:18:47.176219Z"}]],"columns_ref":"tagsFields_e59c01e"}
]`,
		},
		"TestTagStore_AllTagsWithPagination": {
			"default": `[
{"sql":"DELETE FROM \"tags\" AS \"tag\" WHERE (1=1)","affected":311},
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_3f8c2692-ff9a-5a1e-8b64-75097338035f_0', 'task', 'Group One', 'model', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[336,{"time":"2026-11-04T17:18:47.216432Z"},{"time":"2026-11-04T17:18:47.216432Z"}]]},
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_e297239b-90f1-547f-94da-0f621b569e72_1', 'task', 'Group One', 'model', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[337,{"time":"2026-11-04T17:18:47.216432Z"},{"time":"2026-11-04T17:18:47.216432Z"}]]},
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_152caf27-a513-5720-9b1b-9472bec8b37b_2', 'task', 'Group One', 'model', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[338,{"time":"2026-11-04T17:18:47.216432Z"},{"time":"2026-11-04T17:18:47.216432Z"}]]},
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_fa8ed971-4eb0-5d74-ad88-9633cb0506c4_3', 'task', 'Group One', 'model', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[339,{"time":"2026-11-04T17:18:47.216432Z"},{"time":"2026-11-04T17:18:47.216432Z"}]]},
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_5161f447-a4b5-524f-ae0b-a0594068b360_4', 'task', 'Group One', 'model', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[340,{"time":"2026-11-04T17:18:47.216432Z"},{"time":"2026-11-04T17:18:47.216432Z"}]]},
{"sql":"SELECT count(*) FROM \"tags\" AS \"tag\"","columns":["count"],"rows":[[5]]},
{"sql_ref":"selectTags_6d5ecf8","columns_ref":"tagsFields_e59c01e","rows":[
  [340,"tag_5161f447-a4b5-524f-ae0b-a0594068b360_4","task","Group One","model",false,"","",{"time":"2026-11-04T17:18:47.216432Z"},{"time":"2026-11-04T17:18:47.216432Z"}],
  [339,"tag_fa8ed971-4eb0-5d74-ad88-9633cb0506c4_3","task","Group One","model",false,"","",{"time":"2026-11-04T17:18:47.216432Z"},{"time":"2026-11-04T17:18:47.216432Z"}],
  [338,"tag_152caf27-a513-5720-9b1b-9472bec8b37b_2","task","Group One","model",false,"","",{"time":"2026-11-04T17:18:47.216432Z"},{"time":"2026-11-04T17:18:47.216432Z"}],
  [337,"tag_e297239b-90f1-547f-94da-0f621b569e72_1","task","Group One","model",false,"","",{"time":"2026-11-04T17:18:47.216432Z"},{"time":"2026-11-04T17:18:47.216432Z"}],
  [336,"tag_3f8c2692-ff9a-5a1e-8b64-75097338035f_0","task","Group One","model",false,"","",{"time":"2026-11-04T17:18:47.216432Z"},{"time":"2026-11-04T17:18:47.216432Z"}]
]},
{"sql":"SELECT count(*) FROM \"tags\" AS \"tag\"","columns":["count"],"rows":[[5]]},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" ORDER BY \"id\" DESC LIMIT 2","columns_ref":"tagsFields_e59c01e","rows":[
  [340,"tag_5161f447-a4b5-524f-ae0b-a0594068b360_4","task","Group One","model",false,"","",{"time":"2026-11-04T17:18:47.216432Z"},{"time":"2026-11-04T17:18:47.216432Z"}],
  [339,"tag_fa8ed971-4eb0-5d74-ad88-9633cb0506c4_3","task","Group One","model",false,"","",{"time":"2026-11-04T17:18:47.216432Z"},{"time":"2026-11-04T17:18:47.216432Z"}]
]},
{"sql":"SELECT count(*) FROM \"tags\" AS \"tag\"","columns":["count"],"rows":[[5]]},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" ORDER BY \"id\" DESC LIMIT 2 OFFSET 2","columns_ref":"tagsFields_e59c01e","rows":[
  [338,"tag_152caf27-a513-5720-9b1b-9472bec8b37b_2","task","Group One","model",false,"","",{"time":"2026-11-04T17:18:47.216432Z"},{"time":"2026-11-04T17:18:47.216432Z"}],
  [337,"tag_e297239b-90f1-547f-94da-0f621b569e72_1","task","Group One","model",false,"","",{"time":"2026-11-04T17:18:47.216432Z"},{"time":"2026-11-04T17:18:47.216432Z"}]
]},
{"sql":"SELECT count(*) FROM \"tags\" AS \"tag\"","columns":["count"],"rows":[[5]]},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" ORDER BY \"id\" DESC LIMIT 2 OFFSET 4","rows":[[336,"tag_3f8c2692-ff9a-5a1e-8b64-75097338035f_0","task","Group One","model",false,"","",{"time":"2026-11-04T17:18:47.216432Z"},{"time":"2026-11-04T17:18:47.216432Z"}]],"columns_ref":"tagsFields_e59c01e"},
{"sql":"SELECT count(*) FROM \"tags\" AS \"tag\" WHERE (scope in ('model')) AND (category in ('task')) AND (built_in = FALSE)","columns":["count"],"rows":[[5]]},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" WHERE (scope in ('model')) AND (category in ('task')) AND (built_in = FALSE) ORDER BY \"id\" DESC LIMIT 3","columns_ref":"tagsFields_e59c01e","rows":[
  [340,"tag_5161f447-a4b5-524f-ae0b-a0594068b360_4","task","Group One","model",false,"","",{"time":"2026-11-04T17:18:47.216432Z"},{"time":"2026-11-04T17:18:47.216432Z"}],
  [339,"tag_fa8ed971-4eb0-5d74-ad88-9633cb0506c4_3","task","Group One","model",false,"","",{"time":"2026-11-04T17:18:47.216432Z"},{"time":"2026-11-04T17:18:47.216432Z"}],
  [338,"tag_152caf27-a513-5720-9b1b-9472bec8b37b_2","task","Group One","model",false,"","",{"time":"2026-11-04T17:18:47.216432Z"},{"time":"2026-11-04T17:18:47.216432Z"}]
]},
{"sql":"SELECT count(*) FROM \"tags\" AS \"tag\" WHERE (scope in ('model')) AND (category in ('task')) AND (built_in = FALSE) AND (name like '%noResult%' OR show_name like '%noResult%')","columns":["count"],"rows":[[0]]},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" WHERE (scope in ('model')) AND (category in ('task')) AND (built_in = FALSE) AND (name like '%noResult%' OR show_name like '%noResult%') ORDER BY \"id\" DESC LIMIT 10","columns_ref":"tagsFields_e59c01e"}
]`,
		},
		"TestTagStore_Category_CURD": {
			"default": `[
{"sql_ref":"selectTagCategories_d7b6eef","columns_ref":"tagCategoriesFields_f3abc42","rows":[
  [1,"task","任务","model",true,false],
  [2,"license","许可证","model",true,false],
  [3,"framework","框架","model",true,true],
  [4,"task","任务","dataset",true,false],
  [5,"license","许可证","dataset",true,false],
  [6,"size","大小","dataset",true,false],
  [7,"evaluation","","dataset",true,true],
  [8,"license","许可证","code",true,false],
  [9,"language","语言","model",true,false],
  [10,"language","语言","dataset",true,false],
  [11,"language","","code",true,false],
  [12,"language","","space",true,false],
  [13,"license","","space",true,false],
  [14,"industry","行业","model",true,false],
  [15,"industry","","dataset",true,false],
  [16,"industry","","code",true,false],
  [17,"industry","","space",true,false],
  [18,"task","Task","space",true,false],
  [19,"resource","resource","model",true,false],
  [20,"runtime_framework","runtime_framework","model",true,true],
  [21,"task","任务","skill",true,false],
  [22,"user","用户标签","user",true,false],
  [30,"program_language","编程语言","mcp",true,false],
  [31,"runmode","运行模式","mcp",true,false],
  [32,"publisher","发布者","mcp",true,false],
  [33,"task","任务","mcp",true,false],
  [34,"license","许可证","mcp",true,false]
]},
{"sql":"SELECT \"tag_category\".\"id\", \"tag_category\".\"name\", \"tag_category\".\"show_name\", \"tag_category\".\"scope\", \"tag_category\".\"enabled\", \"tag_category\".\"auto_detected\" FROM \"tag_categories\" AS \"tag_category\" WHERE (name like '%frame%' OR show_name like '%frame%') ORDER BY \"id\"","columns_ref":"tagCategoriesFields_f3abc42","rows":[
  [3,"framework","框架","model",true,true]
]},
{"sql":"SELECT \"tag_category\".\"id\", \"tag_category\".\"name\", \"tag_category\".\"show_name\", \"tag_category\".\"scope\", \"tag_category\".\"enabled\", \"tag_category\".\"auto_detected\" FROM \"tag_categories\" AS \"tag_category\" WHERE (name like '%许可证%' OR show_name like '%许可证%') ORDER BY \"id\"","columns_ref":"tagCategoriesFields_f3abc42","rows":[
  [2,"license","许可证","model",true,false],
  [5,"license","许可证","dataset",true,false],
  [8,"license","许可证","code",true,false],
  [34,"license","许可证","mcp",true,false]
]},
{"sql":"INSERT INTO \"tag_categories\" (\"id\", \"name\", \"show_name\", \"scope\", \"enabled\", \"auto_detected\") VALUES (DEFAULT, 'test-category', '测试分类', 'test-scope', TRUE, DEFAULT) RETURNING \"id\", \"auto_detected\"","columns":["id","auto_detected"],"rows":[[47,false]]},
{"sql":"UPDATE \"tag_categories\" AS \"tag_category\" SET \"name\" = 'test-category1', \"show_name\" = '测试分类1', \"scope\" = 'test-scope1', \"enabled\" = FALSE, \"auto_detected\" = FALSE WHERE (\"tag_category\".\"id\" = 1)","affected":1},
{"sql_ref":"selectTagCategories_d7b6eef","columns_ref":"tagCategoriesFields_f3abc42","rows":[
  [1,"test-category1","测试分类1","test-scope1",false,false],
  [2,"license","许可证","model",true,false],
  [3,"framework","框架","model",true,true],
  [4,"task","任务","dataset",true,false],
  [5,"license","许可证","dataset",true,false],
  [6,"size","大小","dataset",true,false],
  [7,"evaluation","","dataset",true,true],
  [8,"license","许可证","code",true,false],
  [9,"language","语言","model",true,false],
  [10,"language","语言","dataset",true,false],
  [11,"language","","code",true,false],
  [12,"language","","space",true,false],
  [13,"license","","space",true,false],
  [14,"industry","行业","model",true,false],
  [15,"industry","","dataset",true,false],
  [16,"industry","","code",true,false],
  [17,"industry","","space",true,false],
  [18,"task","Task","space",true,false],
  [19,"resource","resource","model",true,false],
  [20,"runtime_framework","runtime_framework","model",true,true],
  [21,"task","任务","skill",true,false],
  [22,"user","用户标签","user",true,false],
  [30,"program_language","编程语言","mcp",true,false],
  [31,"runmode","运行模式","mcp",true,false],
  [32,"publisher","发布者","mcp",true,false],
  [33,"task","任务","mcp",true,false],
  [34,"license","许可证","mcp",true,false],
  [47,"test-category","测试分类","test-scope",true,false]
]},
{"sql":"DELETE FROM \"tag_categories\" AS \"tag_category\" WHERE (id = 47)","affected":1},
{"sql_ref":"selectTagCategories_d7b6eef","columns_ref":"tagCategoriesFields_f3abc42","rows":[
  [1,"test-category1","测试分类1","test-scope1",false,false],
  [2,"license","许可证","model",true,false],
  [3,"framework","框架","model",true,true],
  [4,"task","任务","dataset",true,false],
  [5,"license","许可证","dataset",true,false],
  [6,"size","大小","dataset",true,false],
  [7,"evaluation","","dataset",true,true],
  [8,"license","许可证","code",true,false],
  [9,"language","语言","model",true,false],
  [10,"language","语言","dataset",true,false],
  [11,"language","","code",true,false],
  [12,"language","","space",true,false],
  [13,"license","","space",true,false],
  [14,"industry","行业","model",true,false],
  [15,"industry","","dataset",true,false],
  [16,"industry","","code",true,false],
  [17,"industry","","space",true,false],
  [18,"task","Task","space",true,false],
  [19,"resource","resource","model",true,false],
  [20,"runtime_framework","runtime_framework","model",true,true],
  [21,"task","任务","skill",true,false],
  [22,"user","用户标签","user",true,false],
  [30,"program_language","编程语言","mcp",true,false],
  [31,"runmode","运行模式","mcp",true,false],
  [32,"publisher","发布者","mcp",true,false],
  [33,"task","任务","mcp",true,false],
  [34,"license","许可证","mcp",true,false]
]}
]`,
		},
		"TestTagStore_CheckTagIDsExist": {
			"default": `[
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" WHERE (id IN (1, 2, 3))","columns_ref":"tagsFields_e59c01e","rows":[
  [1,"image-classification","task","computer_vision","model",true,"单标签图像分类","image-classification",{"time":"2026-11-04T17:18:35.436922Z"},{"time":"2026-11-04T17:18:35.436922Z"}],
  [2,"image-segmentation","task","computer_vision","model",true,"通用图像分割","image-segmentation",{"time":"2026-11-04T17:18:35.436922Z"},{"time":"2026-11-04T17:18:35.436922Z"}],
  [3,"ocr","task","computer_vision","model",true,"通用字符文字识别","ocr",{"time":"2026-11-04T17:18:35.436922Z"},{"time":"2026-11-04T17:18:35.436922Z"}]
]}
]`,
		},
		"TestTagStore_CheckTagIDsExistInScope": {
			"default": `[
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" WHERE (name = 'internet' AND category = 'industry' AND scope = 'organization')","rows":[[294,"internet","industry","industry","organization",true,"互联网","org_industry_internet",{"time":"2026-11-04T17:18:36.012563Z"},{"time":"2026-11-04T17:18:36.012563Z"}]],"columns_ref":"tagsFields_e59c01e"},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" WHERE (name = 'finance' AND category = 'industry' AND scope = 'organization')","rows":[[295,"finance","industry","industry","organization",true,"金融","org_industry_finance",{"time":"2026-11-04T17:18:36.013211Z"},{"time":"2026-11-04T17:18:36.013211Z"}]],"columns_ref":"tagsFields_e59c01e"},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" WHERE (id IN (294, 295)) AND (scope = 'organization') AND (category = 'industry')","columns_ref":"tagsFields_e59c01e","rows":[
  [294,"internet","industry","industry","organization",true,"互联网","org_industry_internet",{"time":"2026-11-04T17:18:36.012563Z"},{"time":"2026-11-04T17:18:36.012563Z"}],
  [295,"finance","industry","industry","organization",true,"金融","org_industry_finance",{"time":"2026-11-04T17:18:36.013211Z"},{"time":"2026-11-04T17:18:36.013211Z"}]
]},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" WHERE (id IN (99999)) AND (scope = 'organization')","columns_ref":"tagsFields_e59c01e"},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" WHERE (id IN (294)) AND (scope = 'model')","columns_ref":"tagsFields_e59c01e"},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" WHERE (id IN (294)) AND (scope = 'organization')","rows":[[294,"internet","industry","industry","organization",true,"互联网","org_industry_internet",{"time":"2026-11-04T17:18:36.012563Z"},{"time":"2026-11-04T17:18:36.012563Z"}]],"columns_ref":"tagsFields_e59c01e"}
]`,
		},
		"TestTagStore_CreateTag": {
			"default": `[
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_d483430a-2198-5c58-9f4d-ca67caed4de9', 'task', '', 'model', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[341,{"time":"2026-11-04T17:18:47.438445Z"},{"time":"2026-11-04T17:18:47.438445Z"}]]}
]`,
		},
		"TestTagStore_FindOrCreate": {
			"default": `[
{"sql_ref":"selectTags_0fb4375","columns_ref":"tagsFields_e59c01e"},
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_31e0c8ac-d3c7-54f6-90e1-a22a7f21fcb9', 'task', '', 'model', TRUE, 'Tag One', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[329,{"time":"2026-11-04T17:18:47.142357Z"},{"time":"2026-11-04T17:18:47.142357Z"}]]},
{"rows":[[329,"tag_31e0c8ac-d3c7-54f6-90e1-a22a7f21fcb9","task","","model",true,"Tag One","",{"time":"2026-11-04T17:18:47.142357Z"},{"time":"2026-11-04T17:18:47.142357Z"}]],"sql_ref":"selectTags_0fb4375","columns_ref":"tagsFields_e59c01e"}
]`,
		},
		"TestTagStore_FindTagByID": {
			"default": `[
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_02e878f7-2f4f-59a3-ad4c-211b87b95f9b', 'task', '', 'model', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[342,{"time":"2026-11-04T17:18:47.475261Z"},{"time":"2026-11-04T17:18:47.475261Z"}]]},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" WHERE (id = 342)","rows":[[342,"tag_02e878f7-2f4f-59a3-ad4c-211b87b95f9b","task","","model",false,"","",{"time":"2026-11-04T17:18:47.475261Z"},{"time":"2026-11-04T17:18:47.475261Z"}]],"columns_ref":"tagsFields_e59c01e"}
]`,
		},
		"TestTagStore_UpdateTagByID": {
			"default": `[
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_9d4ac1e9-2e49-575c-ae13-ee63773bf003', 'task', '', 'model', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[343,{"time":"2026-11-04T17:18:47.509321Z"},{"time":"2026-11-04T17:18:47.509321Z"}]]},
{"sql":"UPDATE \"tags\" AS \"tag\" SET \"name\" = 'new_tag_d83c269c-aacd-54a4-afd9-689bfdd23cea', \"category\" = 'task', \"group\" = '', \"scope\" = 'model', \"built_in\" = FALSE, \"show_name\" = '', \"i18n_key\" = '', \"updated_at\" = '{{timestamp}}' WHERE (\"tag\".\"id\" = 343)","affected":1}
]`,
		},
		"TestTagStore_DeleteTagByID": {
			"default": `[
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_21e3ab4f-4634-5a1f-9063-ce3e21ec44a6', 'task', '', 'model', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[377,{"time":"2026-11-05T13:58:27.917033Z"},{"time":"2026-11-05T13:58:27.917033Z"}]]},
{"sql":"SELECT EXISTS (SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (path = 'user_name_ee64ee27-3373-5ac9-8ec2-8ec256b088c8') AND \"namespace\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT \"user\".\"id\", \"user\".\"git_id\", \"user\".\"name\", \"user\".\"username\", \"user\".\"email\", \"user\".\"password\", \"user\".\"namespace_id\", \"user\".\"uuid\", \"user\".\"account_status\", \"user\".\"status_id\", \"user\".\"reg_provider\", \"user\".\"gender\", \"user\".\"role_mask\", \"user\".\"phone\", \"user\".\"phone_area\", \"user\".\"phone_verified\", \"user\".\"email_verified\", \"user\".\"last_login_at\", \"user\".\"avatar\", \"user\".\"company_verified\", \"user\".\"password_hash\", \"user\".\"homepage\", \"user\".\"bio\", \"user\".\"can_change_user_name\", \"user\".\"verify_status\", \"user\".\"labels\", \"user\".\"deleted_at\", \"user\".\"login_frozen\", \"user\".\"retain_data\", \"user\".\"created_at\", \"user\".\"updated_at\" FROM \"users\" AS \"user\" WHERE (username = 'user_name_ee64ee27-3373-5ac9-8ec2-8ec256b088c8') AND \"user\".\"deleted_at\" IS NULL","columns_ref":"usersFields_c304ed0"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'user_name_ee64ee27-3373-5ac9-8ec2-8ec256b088c8', DEFAULT, '', DEFAULT, '27d577eb-9704-5bee-8891-9fb483ff360c', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[217,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:27.917033Z"},{"time":"2026-11-05T13:58:27.917033Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user_name_ee64ee27-3373-5ac9-8ec2-8ec256b088c8', 217, 'user', FALSE, DEFAULT, '2b12de50-384a-5235-bd85-6156c2b51f28', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[288,null,{"time":"2026-11-05T13:58:27.917033Z"},{"time":"2026-11-05T13:58:27.917033Z"}]]},
{"tx":"begin"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (LOWER(path) = LOWER('user_name_ee64ee27-3373-5ac9-8ec2-8ec256b088c8')) ORDER BY deleted_at IS NULL DESC, (path = 'user_name_ee64ee27-3373-5ac9-8ec2-8ec256b088c8') DESC, id ASC LIMIT 1 FOR KEY SHARE","rows":[[288,"user_name_ee64ee27-3373-5ac9-8ec2-8ec256b088c8",217,"user",false,null,"2b12de50-384a-5235-bd85-6156c2b51f28",{"time":"2026-11-05T13:58:27.917033Z"},{"time":"2026-11-05T13:58:27.917033Z"}]],"columns_ref":"namespacesFields_8857af1"},
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'user_name_ee64ee27-3373-5ac9-8ec2-8ec256b088c8/repo_name_e3ca0ba6-732c-54d8-992b-92b9e3828b93', 'models_user_name_ee64ee27-3373-5ac9-8ec2-8ec256b088c8/repo_name_e3ca0ba6-732c-54d8-992b-92b9e3828b93', 'repo_name_e3ca0ba6-732c-54d8-992b-92b9e3828b93', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, 'pending_review', 'custom_terms', DEFAULT, '', DEFAULT, DEFAULT, 'model', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[341,null,false,null,null,null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-05T13:58:27.917033Z"},{"time":"2026-11-05T13:58:27.917033Z"}]],"columns_ref":"repositoriesFields_24577f2"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"namespaces\" AS \"namespace\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"namespace\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (LOWER(namespace.path) = LOWER('user_name_ee64ee27-3373-5ac9-8ec2-8ec256b088c8')) AND \"namespace\".\"deleted_at\" IS NULL ORDER BY (namespace.path = 'user_name_ee64ee27-3373-5ac9-8ec2-8ec256b088c8') DESC, namespace.id ASC LIMIT 1","rows":[[288,"user_name_ee64ee27-3373-5ac9-8ec2-8ec256b088c8",217,"user",false,null,"2b12de50-384a-5235-bd85-6156c2b51f28",{"time":"2026-11-05T13:58:27.917033Z"},{"time":"2026-11-05T13:58:27.917033Z"},217,0,"","user_name_ee64ee27-3373-5ac9-8ec2-8ec256b088c8",null,"",0,"27d577eb-9704-5bee-8891-9fb483ff360c","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:27.917033Z"},{"time":"2026-11-05T13:58:27.917033Z"}]],"columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"repository_tags\" AS \"repository_tag\" (\"id\", \"repository_id\", \"tag_id\", \"source\", \"count\") VALUES (DEFAULT, 341, 377, 'manual', 1) ON CONFLICT (repository_id, tag_id) DO UPDATE SET count = repository_tag.count+1, source = EXCLUDED.source RETURNING \"id\"","columns":["id"],"rows":[[57]]},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"DELETE FROM \"tags\" AS \"tag\" WHERE (id = 377)","affected":1},
{"sql":"DELETE FROM \"repository_tags\" AS \"repository_tag\" WHERE (tag_id = 377)","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"tag\".\"id\", \"tag\".\"name\", \"tag\".\"category\", \"tag\".\"group\", \"tag\".\"scope\", \"tag\".\"built_in\", \"tag\".\"show_name\", \"tag\".\"i18n_key\", \"tag\".\"created_at\", \"tag\".\"updated_at\" FROM \"tags\" AS \"tag\" WHERE (id = 377)","columns_ref":"tagsFields_e59c01e"}
]`,
		},
		"TestTagStore_RemoveRepoTags": {
			"default": `[
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_0634d44d-20be-5063-8f83-327c9bae4ce4', 'task', '', 'model', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[370,{"time":"2026-11-05T13:58:27.752282Z"},{"time":"2026-11-05T13:58:27.752282Z"}]]},
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_c7713e62-343e-5b1a-a309-5e06bd13bb36', 'task', '', 'model', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[371,{"time":"2026-11-05T13:58:27.752282Z"},{"time":"2026-11-05T13:58:27.752282Z"}]]},
{"sql":"SELECT EXISTS (SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (path = 'user_name_5e97bb9a-2a3c-5d7f-86fc-eccd53465052') AND \"namespace\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT \"user\".\"id\", \"user\".\"git_id\", \"user\".\"name\", \"user\".\"username\", \"user\".\"email\", \"user\".\"password\", \"user\".\"namespace_id\", \"user\".\"uuid\", \"user\".\"account_status\", \"user\".\"status_id\", \"user\".\"reg_provider\", \"user\".\"gender\", \"user\".\"role_mask\", \"user\".\"phone\", \"user\".\"phone_area\", \"user\".\"phone_verified\", \"user\".\"email_verified\", \"user\".\"last_login_at\", \"user\".\"avatar\", \"user\".\"company_verified\", \"user\".\"password_hash\", \"user\".\"homepage\", \"user\".\"bio\", \"user\".\"can_change_user_name\", \"user\".\"verify_status\", \"user\".\"labels\", \"user\".\"deleted_at\", \"user\".\"login_frozen\", \"user\".\"retain_data\", \"user\".\"created_at\", \"user\".\"updated_at\" FROM \"users\" AS \"user\" WHERE (username = 'user_name_5e97bb9a-2a3c-5d7f-86fc-eccd53465052') AND \"user\".\"deleted_at\" IS NULL","columns_ref":"usersFields_c304ed0"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'user_name_5e97bb9a-2a3c-5d7f-86fc-eccd53465052', DEFAULT, '', DEFAULT, 'b521f9d5-6027-5376-ac00-e2dc9e8536f8', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[213,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:27.752282Z"},{"time":"2026-11-05T13:58:27.752282Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user_name_5e97bb9a-2a3c-5d7f-86fc-eccd53465052', 213, 'user', FALSE, DEFAULT, '1cd8cafc-acf1-5968-ad8a-25829e68b2af', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[284,null,{"time":"2026-11-05T13:58:27.752282Z"},{"time":"2026-11-05T13:58:27.752282Z"}]]},
{"tx":"begin"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (LOWER(path) = LOWER('user_name_5e97bb9a-2a3c-5d7f-86fc-eccd53465052')) ORDER BY deleted_at IS NULL DESC, (path = 'user_name_5e97bb9a-2a3c-5d7f-86fc-eccd53465052') DESC, id ASC LIMIT 1 FOR KEY SHARE","rows":[[284,"user_name_5e97bb9a-2a3c-5d7f-86fc-eccd53465052",213,"user",false,null,"1cd8cafc-acf1-5968-ad8a-25829e68b2af",{"time":"2026-11-05T13:58:27.752282Z"},{"time":"2026-11-05T13:58:27.752282Z"}]],"columns_ref":"namespacesFields_8857af1"},
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'user_name_5e97bb9a-2a3c-5d7f-86fc-eccd53465052/repo_name_ec983386-0a72-57d8-8858-e6c34f973a0a', 'models_user_name_5e97bb9a-2a3c-5d7f-86fc-eccd53465052/repo_name_ec983386-0a72-57d8-8858-e6c34f973a0a', 'repo_name_ec983386-0a72-57d8-8858-e6c34f973a0a', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, 'pending_review', 'custom_terms', DEFAULT, '', DEFAULT, DEFAULT, 'model', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[337,null,false,null,null,null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-05T13:58:27.752282Z"},{"time":"2026-11-05T13:58:27.752282Z"}]],"columns_ref":"repositoriesFields_24577f2"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"namespaces\" AS \"namespace\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"namespace\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (LOWER(namespace.path) = LOWER('user_name_5e97bb9a-2a3c-5d7f-86fc-eccd53465052')) AND \"namespace\".\"deleted_at\" IS NULL ORDER BY (namespace.path = 'user_name_5e97bb9a-2a3c-5d7f-86fc-eccd53465052') DESC, namespace.id ASC LIMIT 1","rows":[[284,"user_name_5e97bb9a-2a3c-5d7f-86fc-eccd53465052",213,"user",false,null,"1cd8cafc-acf1-5968-ad8a-25829e68b2af",{"time":"2026-11-05T13:58:27.752282Z"},{"time":"2026-11-05T13:58:27.752282Z"},213,0,"","user_name_5e97bb9a-2a3c-5d7f-86fc-eccd53465052",null,"",0,"b521f9d5-6027-5376-ac00-e2dc9e8536f8","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:27.752282Z"},{"time":"2026-11-05T13:58:27.752282Z"}]],"columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"repository_tags\" AS \"repository_tag\" (\"id\", \"repository_id\", \"tag_id\", \"source\", \"count\") VALUES (DEFAULT, 337, 370, 'manual', 1) ON CONFLICT (repository_id, tag_id) DO UPDATE SET count = repository_tag.count+1, source = EXCLUDED.source RETURNING \"id\"","columns":["id"],"rows":[[50]]},
{"sql":"INSERT INTO \"repository_tags\" AS \"repository_tag\" (\"id\", \"repository_id\", \"tag_id\", \"source\", \"count\") VALUES (DEFAULT, 337, 371, 'manual', 1) ON CONFLICT (repository_id, tag_id) DO UPDATE SET count = repository_tag.count+1, source = EXCLUDED.source RETURNING \"id\"","columns":["id"],"rows":[[51]]},
{"tx":"commit"},
{"sql":"DELETE FROM \"repository_tags\" AS \"repository_tag\" WHERE (repository_id =337 and tag_id in (371))","affected":1},
{"sql":"SELECT tags.* FROM \"repository_tags\" AS \"repository_tag\" JOIN tags ON repository_tag.tag_id = tags.id WHERE (repository_tag.repository_id = 337) AND (repository_tag.count > 0)","rows":[[370,"tag_0634d44d-20be-5063-8f83-327c9bae4ce4","task","","model",false,"",{"time":"2026-11-05T13:58:27.752282Z"},{"time":"2026-11-05T13:58:27.752282Z"},""]],"columns_ref":"repositoryTagsFields_9f6a8e2"}
]`,
		},
		"TestTagStore_RemoveRepoTagsByCategory": {
			"default": `[
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_efabf8e8-6866-5964-bb5f-177e77a030ce', 'task', '', 'model', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[372,{"time":"2026-11-05T13:58:27.785821Z"},{"time":"2026-11-05T13:58:27.785821Z"}]]},
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_d9a2156e-d8a9-58af-80f5-64e9197b7a1b', 'task', '', 'model', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[373,{"time":"2026-11-05T13:58:27.785821Z"},{"time":"2026-11-05T13:58:27.785821Z"}]]},
{"sql":"SELECT EXISTS (SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (path = 'user_name_942d363e-e1ab-50c6-99f5-1c49cd6d717b') AND \"namespace\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT \"user\".\"id\", \"user\".\"git_id\", \"user\".\"name\", \"user\".\"username\", \"user\".\"email\", \"user\".\"password\", \"user\".\"namespace_id\", \"user\".\"uuid\", \"user\".\"account_status\", \"user\".\"status_id\", \"user\".\"reg_provider\", \"user\".\"gender\", \"user\".\"role_mask\", \"user\".\"phone\", \"user\".\"phone_area\", \"user\".\"phone_verified\", \"user\".\"email_verified\", \"user\".\"last_login_at\", \"user\".\"avatar\", \"user\".\"company_verified\", \"user\".\"password_hash\", \"user\".\"homepage\", \"user\".\"bio\", \"user\".\"can_change_user_name\", \"user\".\"verify_status\", \"user\".\"labels\", \"user\".\"deleted_at\", \"user\".\"login_frozen\", \"user\".\"retain_data\", \"user\".\"created_at\", \"user\".\"updated_at\" FROM \"users\" AS \"user\" WHERE (username = 'user_name_942d363e-e1ab-50c6-99f5-1c49cd6d717b') AND \"user\".\"deleted_at\" IS NULL","columns_ref":"usersFields_c304ed0"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'user_name_942d363e-e1ab-50c6-99f5-1c49cd6d717b', DEFAULT, '', DEFAULT, '30b8ec41-a699-5298-be0f-7349ab84d9da', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[214,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:27.785821Z"},{"time":"2026-11-05T13:58:27.785821Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user_name_942d363e-e1ab-50c6-99f5-1c49cd6d717b', 214, 'user', FALSE, DEFAULT, '95402803-ddc3-56fe-9721-03661a941caf', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[285,null,{"time":"2026-11-05T13:58:27.785821Z"},{"time":"2026-11-05T13:58:27.785821Z"}]]},
{"tx":"begin"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (LOWER(path) = LOWER('user_name_942d363e-e1ab-50c6-99f5-1c49cd6d717b')) ORDER BY deleted_at IS NULL DESC, (path = 'user_name_942d363e-e1ab-50c6-99f5-1c49cd6d717b') DESC, id ASC LIMIT 1 FOR KEY SHARE","rows":[[285,"user_name_942d363e-e1ab-50c6-99f5-1c49cd6d717b",214,"user",false,null,"95402803-ddc3-56fe-9721-03661a941caf",{"time":"2026-11-05T13:58:27.785821Z"},{"time":"2026-11-05T13:58:27.785821Z"}]],"columns_ref":"namespacesFields_8857af1"},
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'user_name_942d363e-e1ab-50c6-99f5-1c49cd6d717b/repo_name_cedd35e4-3534-597a-839f-295da3abf735', 'models_user_name_942d363e-e1ab-50c6-99f5-1c49cd6d717b/repo_name_cedd35e4-3534-597a-839f-295da3abf735', 'repo_name_cedd35e4-3534-597a-839f-295da3abf735', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, 'pending_review', 'custom_terms', DEFAULT, '', DEFAULT, DEFAULT, 'model', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[338,null,false,null,null,null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-05T13:58:27.785821Z"},{"time":"2026-11-05T13:58:27.785821Z"}]],"columns_ref":"repositoriesFields_24577f2"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"namespaces\" AS \"namespace\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"namespace\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (LOWER(namespace.path) = LOWER('user_name_942d363e-e1ab-50c6-99f5-1c49cd6d717b')) AND \"namespace\".\"deleted_at\" IS NULL ORDER BY (namespace.path = 'user_name_942d363e-e1ab-50c6-99f5-1c49cd6d717b') DESC, namespace.id ASC LIMIT 1","rows":[[285,"user_name_942d363e-e1ab-50c6-99f5-1c49cd6d717b",214,"user",false,null,"95402803-ddc3-56fe-9721-03661a941caf",{"time":"2026-11-05T13:58:27.785821Z"},{"time":"2026-11-05T13:58:27.785821Z"},214,0,"","user_name_942d363e-e1ab-50c6-99f5-1c49cd6d717b",null,"",0,"30b8ec41-a699-5298-be0f-7349ab84d9da","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:27.785821Z"},{"time":"2026-11-05T13:58:27.785821Z"}]],"columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"repository_tags\" AS \"repository_tag\" (\"id\", \"repository_id\", \"tag_id\", \"source\", \"count\") VALUES (DEFAULT, 338, 372, 'manual', 1) ON CONFLICT (repository_id, tag_id) DO UPDATE SET count = repository_tag.count+1, source = EXCLUDED.source RETURNING \"id\"","columns":["id"],"rows":[[52]]},
{"sql":"INSERT INTO \"repository_tags\" AS \"repository_tag\" (\"id\", \"repository_id\", \"tag_id\", \"source\", \"count\") VALUES (DEFAULT, 338, 373, 'manual', 1) ON CONFLICT (repository_id, tag_id) DO UPDATE SET count = repository_tag.count+1, source = EXCLUDED.source RETURNING \"id\"","columns":["id"],"rows":[[53]]},
{"tx":"commit"},
{"sql":"DELETE FROM \"repository_tags\" AS \"repository_tag\" WHERE (repository_id =338 and tag_id in (select id from tags where category in ('task')))","affected":2}
]`,
		},
		"TestTagStore_ReplaceRepoTagsByCategoryAndSource_AutoKeepsManual": {
			"default": `[
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'finance_d7ab2df4-8523-5a4f-8584-abc709214718', 'industry', '', 'dataset', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[374,{"time":"2026-11-05T13:58:27.821491Z"},{"time":"2026-11-05T13:58:27.821491Z"}]]},
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'healthcare_597978e7-e1ba-5af3-9040-094d7018194e', 'industry', '', 'dataset', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[375,{"time":"2026-11-05T13:58:27.821491Z"},{"time":"2026-11-05T13:58:27.821491Z"}]]},
{"sql":"SELECT EXISTS (SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (path = 'user_ff4a1930-0fb3-5d06-a208-bf9dcdb4ea79') AND \"namespace\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT \"user\".\"id\", \"user\".\"git_id\", \"user\".\"name\", \"user\".\"username\", \"user\".\"email\", \"user\".\"password\", \"user\".\"namespace_id\", \"user\".\"uuid\", \"user\".\"account_status\", \"user\".\"status_id\", \"user\".\"reg_provider\", \"user\".\"gender\", \"user\".\"role_mask\", \"user\".\"phone\", \"user\".\"phone_area\", \"user\".\"phone_verified\", \"user\".\"email_verified\", \"user\".\"last_login_at\", \"user\".\"avatar\", \"user\".\"company_verified\", \"user\".\"password_hash\", \"user\".\"homepage\", \"user\".\"bio\", \"user\".\"can_change_user_name\", \"user\".\"verify_status\", \"user\".\"labels\", \"user\".\"deleted_at\", \"user\".\"login_frozen\", \"user\".\"retain_data\", \"user\".\"created_at\", \"user\".\"updated_at\" FROM \"users\" AS \"user\" WHERE (username = 'user_ff4a1930-0fb3-5d06-a208-bf9dcdb4ea79') AND \"user\".\"deleted_at\" IS NULL","columns_ref":"usersFields_c304ed0"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'user_ff4a1930-0fb3-5d06-a208-bf9dcdb4ea79', DEFAULT, '', DEFAULT, '6839d9c5-54cf-56c3-9f70-b8d03fe60734', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[215,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:27.821491Z"},{"time":"2026-11-05T13:58:27.821491Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user_ff4a1930-0fb3-5d06-a208-bf9dcdb4ea79', 215, 'user', FALSE, DEFAULT, '79a46883-0a15-58cf-b8b2-b4e6244826d9', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[286,null,{"time":"2026-11-05T13:58:27.821491Z"},{"time":"2026-11-05T13:58:27.821491Z"}]]},
{"tx":"begin"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (LOWER(path) = LOWER('user_ff4a1930-0fb3-5d06-a208-bf9dcdb4ea79')) ORDER BY deleted_at IS NULL DESC, (path = 'user_ff4a1930-0fb3-5d06-a208-bf9dcdb4ea79') DESC, id ASC LIMIT 1 FOR KEY SHARE","rows":[[286,"user_ff4a1930-0fb3-5d06-a208-bf9dcdb4ea79",215,"user",false,null,"79a46883-0a15-58cf-b8b2-b4e6244826d9",{"time":"2026-11-05T13:58:27.821491Z"},{"time":"2026-11-05T13:58:27.821491Z"}]],"columns_ref":"namespacesFields_8857af1"},
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'user_ff4a1930-0fb3-5d06-a208-bf9dcdb4ea79/repo_a58db5f3-d291-56dc-abef-74634c743b66', 'datasets_user_9fdbe3be-89d7-523f-b5d9-70c257c2959e/repo_953f1e6e-bcfb-5155-b071-4eb3af55bd54', 'repo', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, 'pending_review', 'custom_terms', DEFAULT, '', DEFAULT, DEFAULT, 'dataset', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[339,null,false,null,null,null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-05T13:58:27.821491Z"},{"time":"2026-11-05T13:58:27.821491Z"}]],"columns_ref":"repositoriesFields_24577f2"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"namespaces\" AS \"namespace\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"namespace\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (LOWER(namespace.path) = LOWER('user_ff4a1930-0fb3-5d06-a208-bf9dcdb4ea79')) AND \"namespace\".\"deleted_at\" IS NULL ORDER BY (namespace.path = 'user_ff4a1930-0fb3-5d06-a208-bf9dcdb4ea79') DESC, namespace.id ASC LIMIT 1","rows":[[286,"user_ff4a1930-0fb3-5d06-a208-bf9dcdb4ea79",215,"user",false,null,"79a46883-0a15-58cf-b8b2-b4e6244826d9",{"time":"2026-11-05T13:58:27.821491Z"},{"time":"2026-11-05T13:58:27.821491Z"},215,0,"","user_ff4a1930-0fb3-5d06-a208-bf9dcdb4ea79",null,"",0,"6839d9c5-54cf-56c3-9f70-b8d03fe60734","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:27.821491Z"},{"time":"2026-11-05T13:58:27.821491Z"}]],"columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"repository_tags\" AS \"repository_tag\" (\"id\", \"repository_id\", \"tag_id\", \"source\", \"count\") VALUES (DEFAULT, 339, 374, 'manual', 1) ON CONFLICT (repository_id, tag_id) DO UPDATE SET count = repository_tag.count+1, source = EXCLUDED.source RETURNING \"id\"","columns":["id"],"rows":[[54]]},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"SELECT \"repository_tag\".\"id\", \"repository_tag\".\"tag_id\", \"repository_tag\".\"source\" FROM \"repository_tags\" AS \"repository_tag\" JOIN tags ON repository_tag.tag_id = tags.id WHERE (repository_tag.repository_id = 339) AND (tags.category = 'industry')","columns":["id","tag_id","source"],"rows":[[54,374,"manual"]]},
{"sql":"INSERT INTO \"repository_tags\" AS \"repository_tag\" (\"id\", \"repository_id\", \"tag_id\", \"source\", \"count\") VALUES (DEFAULT, 339, 375, 'auto', 1) ON CONFLICT (repository_id, tag_id) DO UPDATE SET source = CASE WHEN repository_tag.source = 'manual' THEN repository_tag.source ELSE EXCLUDED.source END, count = repository_tag.count RETURNING \"id\"","columns":["id"],"rows":[[55]]},
{"tx":"commit"},
{"sql":"SELECT \"repository_tag\".\"id\", \"repository_tag\".\"repository_id\", \"repository_tag\".\"tag_id\", \"repository_tag\".\"source\", \"repository_tag\".\"count\" FROM \"repository_tags\" AS \"repository_tag\" WHERE (repository_id = 339) ORDER BY \"tag_id\" ASC","columns":["id","repository_id","tag_id","source","count"],"rows":[
  [54,339,374,"manual",1],
  [55,339,375,"auto",1]
]}
]`,
		},
		"TestTagStore_ReplaceRepoTagsByCategoryAndSource_ManualPromotesAuto": {
			"default": `[
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'finance_01b9045d-bf50-5aa7-9008-0682c05c8199', 'industry', '', 'dataset', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[376,{"time":"2026-11-05T13:58:27.867255Z"},{"time":"2026-11-05T13:58:27.867255Z"}]]},
{"sql":"SELECT EXISTS (SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (path = 'user_f887ae20-3d8d-5d69-9228-65adc1e4d357') AND \"namespace\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT \"user\".\"id\", \"user\".\"git_id\", \"user\".\"name\", \"user\".\"username\", \"user\".\"email\", \"user\".\"password\", \"user\".\"namespace_id\", \"user\".\"uuid\", \"user\".\"account_status\", \"user\".\"status_id\", \"user\".\"reg_provider\", \"user\".\"gender\", \"user\".\"role_mask\", \"user\".\"phone\", \"user\".\"phone_area\", \"user\".\"phone_verified\", \"user\".\"email_verified\", \"user\".\"last_login_at\", \"user\".\"avatar\", \"user\".\"company_verified\", \"user\".\"password_hash\", \"user\".\"homepage\", \"user\".\"bio\", \"user\".\"can_change_user_name\", \"user\".\"verify_status\", \"user\".\"labels\", \"user\".\"deleted_at\", \"user\".\"login_frozen\", \"user\".\"retain_data\", \"user\".\"created_at\", \"user\".\"updated_at\" FROM \"users\" AS \"user\" WHERE (username = 'user_f887ae20-3d8d-5d69-9228-65adc1e4d357') AND \"user\".\"deleted_at\" IS NULL","columns_ref":"usersFields_c304ed0"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'user_f887ae20-3d8d-5d69-9228-65adc1e4d357', DEFAULT, '', DEFAULT, '92454cee-85c1-54a3-91fe-16795c77ab1d', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[216,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:27.867255Z"},{"time":"2026-11-05T13:58:27.867255Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user_f887ae20-3d8d-5d69-9228-65adc1e4d357', 216, 'user', FALSE, DEFAULT, '07a8e7c1-7696-5e50-9113-3dd570e327c6', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[287,null,{"time":"2026-11-05T13:58:27.867255Z"},{"time":"2026-11-05T13:58:27.867255Z"}]]},
{"tx":"begin"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (LOWER(path) = LOWER('user_f887ae20-3d8d-5d69-9228-65adc1e4d357')) ORDER BY deleted_at IS NULL DESC, (path = 'user_f887ae20-3d8d-5d69-9228-65adc1e4d357') DESC, id ASC LIMIT 1 FOR KEY SHARE","rows":[[287,"user_f887ae20-3d8d-5d69-9228-65adc1e4d357",216,"user",false,null,"07a8e7c1-7696-5e50-9113-3dd570e327c6",{"time":"2026-11-05T13:58:27.867255Z"},{"time":"2026-11-05T13:58:27.867255Z"}]],"columns_ref":"namespacesFields_8857af1"},
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'user_f887ae20-3d8d-5d69-9228-65adc1e4d357/repo_480c5cdc-8ffd-5f94-a2ec-af86007b7571', 'datasets_user_d4d6d070-3793-5747-9488-112978a959e0/repo_0835085b-5767-52a1-bb52-a937fe484966', 'repo', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, 'pending_review', 'custom_terms', DEFAULT, '', DEFAULT, DEFAULT, 'dataset', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[340,null,false,null,null,null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-05T13:58:27.867255Z"},{"time":"2026-11-05T13:58:27.867255Z"}]],"columns_ref":"repositoriesFields_24577f2"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"namespaces\" AS \"namespace\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"namespace\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (LOWER(namespace.path) = LOWER('user_f887ae20-3d8d-5d69-9228-65adc1e4d357')) AND \"namespace\".\"deleted_at\" IS NULL ORDER BY (namespace.path = 'user_f887ae20-3d8d-5d69-9228-65adc1e4d357') DESC, namespace.id ASC LIMIT 1","rows":[[287,"user_f887ae20-3d8d-5d69-9228-65adc1e4d357",216,"user",false,null,"07a8e7c1-7696-5e50-9113-3dd570e327c6",{"time":"2026-11-05T13:58:27.867255Z"},{"time":"2026-11-05T13:58:27.867255Z"},216,0,"","user_f887ae20-3d8d-5d69-9228-65adc1e4d357",null,"",0,"92454cee-85c1-54a3-91fe-16795c77ab1d","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:27.867255Z"},{"time":"2026-11-05T13:58:27.867255Z"}]],"columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["id","tag_id","source"],"sql_ref":"selectRepositoryTags_84f502f"},
{"sql":"INSERT INTO \"repository_tags\" AS \"repository_tag\" (\"id\", \"repository_id\", \"tag_id\", \"source\", \"count\") VALUES (DEFAULT, 340, 376, 'auto', 1) ON CONFLICT (repository_id, tag_id) DO UPDATE SET source = CASE WHEN repository_tag.source = 'manual' THEN repository_tag.source ELSE EXCLUDED.source END, count = repository_tag.count RETURNING \"id\"","columns":["id"],"rows":[[56]]},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["id","tag_id","source"],"rows":[[56,376,"auto"]],"sql_ref":"selectRepositoryTags_84f502f"},
{"sql":"UPDATE \"repository_tags\" AS \"repository_tag\" SET source = 'manual' WHERE (id = 56)","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"repository_tag\".\"id\", \"repository_tag\".\"repository_id\", \"repository_tag\".\"tag_id\", \"repository_tag\".\"source\", \"repository_tag\".\"count\" FROM \"repository_tags\" AS \"repository_tag\" WHERE (repository_id = 340) AND (tag_id = 376)","columns":["id","repository_id","tag_id","source","count"],"rows":[[56,340,376,"manual",1]]}
]`,
		},
		"TestTagStore_SetLibraryTag": {
			"default": `[
{"sql":"SELECT EXISTS (SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (path = 'user_name_55e15274-7824-5ad5-8892-df7243f475f2') AND \"namespace\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT \"user\".\"id\", \"user\".\"git_id\", \"user\".\"name\", \"user\".\"username\", \"user\".\"email\", \"user\".\"password\", \"user\".\"namespace_id\", \"user\".\"uuid\", \"user\".\"account_status\", \"user\".\"status_id\", \"user\".\"reg_provider\", \"user\".\"gender\", \"user\".\"role_mask\", \"user\".\"phone\", \"user\".\"phone_area\", \"user\".\"phone_verified\", \"user\".\"email_verified\", \"user\".\"last_login_at\", \"user\".\"avatar\", \"user\".\"company_verified\", \"user\".\"password_hash\", \"user\".\"homepage\", \"user\".\"bio\", \"user\".\"can_change_user_name\", \"user\".\"verify_status\", \"user\".\"labels\", \"user\".\"deleted_at\", \"user\".\"login_frozen\", \"user\".\"retain_data\", \"user\".\"created_at\", \"user\".\"updated_at\" FROM \"users\" AS \"user\" WHERE (username = 'user_name_55e15274-7824-5ad5-8892-df7243f475f2') AND \"user\".\"deleted_at\" IS NULL","columns_ref":"usersFields_c304ed0"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'user_name_55e15274-7824-5ad5-8892-df7243f475f2', DEFAULT, '', DEFAULT, 'e3056f3a-ab8d-5edd-add2-7b70f252c514', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[211,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:27.680861Z"},{"time":"2026-11-05T13:58:27.680861Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user_name_55e15274-7824-5ad5-8892-df7243f475f2', 211, 'user', FALSE, DEFAULT, 'e1a94476-3337-5c66-931b-10efd802abd9', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[282,null,{"time":"2026-11-05T13:58:27.680861Z"},{"time":"2026-11-05T13:58:27.680861Z"}]]},
{"tx":"begin"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (LOWER(path) = LOWER('user_name_55e15274-7824-5ad5-8892-df7243f475f2')) ORDER BY deleted_at IS NULL DESC, (path = 'user_name_55e15274-7824-5ad5-8892-df7243f475f2') DESC, id ASC LIMIT 1 FOR KEY SHARE","rows":[[282,"user_name_55e15274-7824-5ad5-8892-df7243f475f2",211,"user",false,null,"e1a94476-3337-5c66-931b-10efd802abd9",{"time":"2026-11-05T13:58:27.680861Z"},{"time":"2026-11-05T13:58:27.680861Z"}]],"columns_ref":"namespacesFields_8857af1"},
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'user_name_55e15274-7824-5ad5-8892-df7243f475f2/repo_name_5f500c1b-ba36-5d80-a62c-17de67f8b62c', 'models_user_name_55e15274-7824-5ad5-8892-df7243f475f2/repo_name_5f500c1b-ba36-5d80-a62c-17de67f8b62c', 'repo_name_5f500c1b-ba36-5d80-a62c-17de67f8b62c', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, 'pending_review', 'custom_terms', DEFAULT, '', DEFAULT, DEFAULT, 'model', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[335,null,false,null,null,null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-05T13:58:27.680861Z"},{"time":"2026-11-05T13:58:27.680861Z"}]],"columns_ref":"repositoriesFields_24577f2"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"namespaces\" AS \"namespace\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"namespace\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (LOWER(namespace.path) = LOWER('user_name_55e15274-7824-5ad5-8892-df7243f475f2')) AND \"namespace\".\"deleted_at\" IS NULL ORDER BY (namespace.path = 'user_name_55e15274-7824-5ad5-8892-df7243f475f2') DESC, namespace.id ASC LIMIT 1","rows":[[282,"user_name_55e15274-7824-5ad5-8892-df7243f475f2",211,"user",false,null,"e1a94476-3337-5c66-931b-10efd802abd9",{"time":"2026-11-05T13:58:27.680861Z"},{"time":"2026-11-05T13:58:27.680861Z"},211,0,"","user_name_55e15274-7824-5ad5-8892-df7243f475f2",null,"",0,"e3056f3a-ab8d-5edd-add2-7b70f252c514","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:27.680861Z"},{"time":"2026-11-05T13:58:27.680861Z"}]],"columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_767f6d19-eb0e-5226-bfdb-f5515aafff58', 'task', '', 'model', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[366,{"time":"2026-11-05T13:58:27.680861Z"},{"time":"2026-11-05T13:58:27.680861Z"}]]},
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_ca549470-be8e-56c4-8774-37c9a1747a77', 'task', '', 'model', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[367,{"time":"2026-11-05T13:58:27.680861Z"},{"time":"2026-11-05T13:58:27.680861Z"}]]},
{"sql":"SELECT \"repository\".\"id\" FROM \"repositories\" AS \"repository\" WHERE (LOWER(git_path) = LOWER('models_user_name_55e15274-7824-5ad5-8892-df7243f475f2/repo_name_5f500c1b-ba36-5d80-a62c-17de67f8b62c')) AND \"repository\".\"deleted_at\" IS NULL","columns":["id"],"rows":[[335]]},
{"tx":"begin"},
{"sql":"UPDATE \"repository_tags\" AS \"repository_tag\" SET count = count-1 WHERE (repository_id = 335 and tag_id = 366 and count > 0)","affected":0},
{"sql":"SELECT \"repository_tag\".\"id\", \"repository_tag\".\"repository_id\", \"repository_tag\".\"tag_id\", \"repository_tag\".\"source\", \"repository_tag\".\"count\" FROM \"repository_tags\" AS \"repository_tag\" WHERE (repository_id = 335 and tag_id = 367)","columns":["id","repository_id","tag_id","source","count"]},
{"sql":"INSERT INTO \"repository_tags\" (\"id\", \"repository_id\", \"tag_id\", \"source\", \"count\") VALUES (DEFAULT, 335, 367, 'manual', 1) RETURNING \"id\"","columns":["id"],"rows":[[47]]},
{"tx":"commit"},
{"sql":"SELECT tags.* FROM \"repository_tags\" AS \"repository_tag\" JOIN tags ON repository_tag.tag_id = tags.id WHERE (repository_tag.repository_id = 335) AND (repository_tag.count > 0)","rows":[[367,"tag_ca549470-be8e-56c4-8774-37c9a1747a77","task","","model",false,"",{"time":"2026-11-05T13:58:27.680861Z"},{"time":"2026-11-05T13:58:27.680861Z"},""]],"columns_ref":"repositoryTagsFields_9f6a8e2"}
]`,
		},
		"TestTagStore_SetMetaTags": {
			"default": `[
{"sql":"SELECT EXISTS (SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (path = 'user_name_74b9a14b-9c27-5c06-be8d-5970a6b22286') AND \"namespace\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT \"user\".\"id\", \"user\".\"git_id\", \"user\".\"name\", \"user\".\"username\", \"user\".\"email\", \"user\".\"password\", \"user\".\"namespace_id\", \"user\".\"uuid\", \"user\".\"account_status\", \"user\".\"status_id\", \"user\".\"reg_provider\", \"user\".\"gender\", \"user\".\"role_mask\", \"user\".\"phone\", \"user\".\"phone_area\", \"user\".\"phone_verified\", \"user\".\"email_verified\", \"user\".\"last_login_at\", \"user\".\"avatar\", \"user\".\"company_verified\", \"user\".\"password_hash\", \"user\".\"homepage\", \"user\".\"bio\", \"user\".\"can_change_user_name\", \"user\".\"verify_status\", \"user\".\"labels\", \"user\".\"deleted_at\", \"user\".\"login_frozen\", \"user\".\"retain_data\", \"user\".\"created_at\", \"user\".\"updated_at\" FROM \"users\" AS \"user\" WHERE (username = 'user_name_74b9a14b-9c27-5c06-be8d-5970a6b22286') AND \"user\".\"deleted_at\" IS NULL","columns_ref":"usersFields_c304ed0"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'user_name_74b9a14b-9c27-5c06-be8d-5970a6b22286', DEFAULT, '', DEFAULT, 'f68ead8e-8590-5c64-9e5d-452e9a6fdfa2', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[210,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:27.645979Z"},{"time":"2026-11-05T13:58:27.645979Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user_name_74b9a14b-9c27-5c06-be8d-5970a6b22286', 210, 'user', FALSE, DEFAULT, '8a8187ee-a57f-5bbe-8b65-6515154a7221', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[281,null,{"time":"2026-11-05T13:58:27.645979Z"},{"time":"2026-11-05T13:58:27.645979Z"}]]},
{"tx":"begin"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (LOWER(path) = LOWER('user_name_74b9a14b-9c27-5c06-be8d-5970a6b22286')) ORDER BY deleted_at IS NULL DESC, (path = 'user_name_74b9a14b-9c27-5c06-be8d-5970a6b22286') DESC, id ASC LIMIT 1 FOR KEY SHARE","rows":[[281,"user_name_74b9a14b-9c27-5c06-be8d-5970a6b22286",210,"user",false,null,"8a8187ee-a57f-5bbe-8b65-6515154a7221",{"time":"2026-11-05T13:58:27.645979Z"},{"time":"2026-11-05T13:58:27.645979Z"}]],"columns_ref":"namespacesFields_8857af1"},
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'user_name_74b9a14b-9c27-5c06-be8d-5970a6b22286/repo_name_3bf5e0ad-e85c-54e9-a7a8-44eab4f11db0', 'models_user_name_74b9a14b-9c27-5c06-be8d-5970a6b22286/repo_name_3bf5e0ad-e85c-54e9-a7a8-44eab4f11db0', 'repo_name_3bf5e0ad-e85c-54e9-a7a8-44eab4f11db0', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, 'pending_review', 'custom_terms', DEFAULT, '', DEFAULT, DEFAULT, 'model', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[334,null,false,null,null,null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-05T13:58:27.645979Z"},{"time":"2026-11-05T13:58:27.645979Z"}]],"columns_ref":"repositoriesFields_24577f2"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"namespaces\" AS \"namespace\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"namespace\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (LOWER(namespace.path) = LOWER('user_name_74b9a14b-9c27-5c06-be8d-5970a6b22286')) AND \"namespace\".\"deleted_at\" IS NULL ORDER BY (namespace.path = 'user_name_74b9a14b-9c27-5c06-be8d-5970a6b22286') DESC, namespace.id ASC LIMIT 1","rows":[[281,"user_name_74b9a14b-9c27-5c06-be8d-5970a6b22286",210,"user",false,null,"8a8187ee-a57f-5bbe-8b65-6515154a7221",{"time":"2026-11-05T13:58:27.645979Z"},{"time":"2026-11-05T13:58:27.645979Z"},210,0,"","user_name_74b9a14b-9c27-5c06-be8d-5970a6b22286",null,"",0,"f68ead8e-8590-5c64-9e5d-452e9a6fdfa2","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:27.645979Z"},{"time":"2026-11-05T13:58:27.645979Z"}]],"columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"sql":"INSERT INTO \"tag_categories\" (\"id\", \"name\", \"show_name\", \"scope\", \"enabled\", \"auto_detected\") VALUES (DEFAULT, 'industry', '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"enabled\", \"auto_detected\"","columns":["id","enabled","auto_detected"],"rows":[[37,true,false]]},
{"sql":"INSERT INTO \"tag_categories\" (\"id\", \"name\", \"show_name\", \"scope\", \"enabled\", \"auto_detected\") VALUES (DEFAULT, 'task', '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"enabled\", \"auto_detected\"","columns":["id","enabled","auto_detected"],"rows":[[38,true,false]]},
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'xxx', 'industry', '', 'model', TRUE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[363,{"time":"2026-11-05T13:58:27.645979Z"},{"time":"2026-11-05T13:58:27.645979Z"}]]},
{"tx":"begin"},
{"sql":"INSERT INTO \"repository_tags\" AS \"repository_tag\" (\"id\", \"repository_id\", \"tag_id\", \"source\", \"count\") VALUES (DEFAULT, 334, 363, 'manual', 1) ON CONFLICT (repository_id, tag_id) DO UPDATE SET count = repository_tag.count+1, source = EXCLUDED.source RETURNING \"id\"","columns":["id"],"rows":[[45]]},
{"tx":"commit"},
{"rows":[[363,"xxx","industry","","model",true,"",{"time":"2026-11-05T13:58:27.645979Z"},{"time":"2026-11-05T13:58:27.645979Z"},""]],"sql_ref":"selectRepositoryTags_7342717","columns_ref":"repositoryTagsFields_9f6a8e2"},
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_e5b6ee08-3314-5d17-bbe8-54ba38b5ed0f', 'task', '', 'model', TRUE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[364,{"time":"2026-11-05T13:58:27.645979Z"},{"time":"2026-11-05T13:58:27.645979Z"}]]},
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_4c0ff9e3-34b8-56d6-b862-148de78dc8f3', 'framework', '', 'model', TRUE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[365,{"time":"2026-11-05T13:58:27.645979Z"},{"time":"2026-11-05T13:58:27.645979Z"}]]},
{"columns":["id"],"rows":[[334]],"sql_ref":"selectRepositories_2366568"},
{"rows":[[334,363,"xxx","industry","","model",true,"","",{"time":"2026-11-05T13:58:27.645979Z"},{"time":"2026-11-05T13:58:27.645979Z"}]],"sql_ref":"selectTags_ed2f6c7","columns_ref":"tagsFields_4660b54"},
{"tx":"begin"},
{"sql":"DELETE FROM \"repository_tags\" AS \"repository_tag\" WHERE (repository_id =334 and tag_id in (NULL))","affected":0},
{"tx":"rollback"},
{"columns":["id"],"rows":[[334]],"sql_ref":"selectRepositories_2366568"},
{"rows":[[334,363,"xxx","industry","","model",true,"","",{"time":"2026-11-05T13:58:27.645979Z"},{"time":"2026-11-05T13:58:27.645979Z"}]],"sql_ref":"selectTags_ed2f6c7","columns_ref":"tagsFields_4660b54"},
{"tx":"begin"},
{"sql":"DELETE FROM \"repository_tags\" AS \"repository_tag\" WHERE (repository_id =334 and tag_id in (NULL))","affected":0},
{"sql":"INSERT INTO \"repository_tags\" (\"id\", \"repository_id\", \"tag_id\", \"source\", \"count\") VALUES (DEFAULT, 334, 364, 'manual', 1) RETURNING \"id\"","columns":["id"],"rows":[[46]]},
{"tx":"commit"},
{"sql_ref":"selectRepositoryTags_7342717","columns_ref":"repositoryTagsFields_9f6a8e2","rows":[
  [363,"xxx","industry","","model",true,"",{"time":"2026-11-05T13:58:27.645979Z"},{"time":"2026-11-05T13:58:27.645979Z"},""],
  [364,"tag_e5b6ee08-3314-5d17-bbe8-54ba38b5ed0f","task","","model",true,"",{"time":"2026-11-05T13:58:27.645979Z"},{"time":"2026-11-05T13:58:27.645979Z"},""]
]}
]`,
		},
		"TestTagStore_UpsertRepoTags": {
			"default": `[
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_bfe11454-b763-52dd-93a5-405a78027762', 'task', '', 'model', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[368,{"time":"2026-11-05T13:58:27.717897Z"},{"time":"2026-11-05T13:58:27.717897Z"}]]},
{"sql":"SELECT EXISTS (SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (path = 'user_name_2af0d028-36d6-5ded-b2df-dd8bf330c946') AND \"namespace\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT \"user\".\"id\", \"user\".\"git_id\", \"user\".\"name\", \"user\".\"username\", \"user\".\"email\", \"user\".\"password\", \"user\".\"namespace_id\", \"user\".\"uuid\", \"user\".\"account_status\", \"user\".\"status_id\", \"user\".\"reg_provider\", \"user\".\"gender\", \"user\".\"role_mask\", \"user\".\"phone\", \"user\".\"phone_area\", \"user\".\"phone_verified\", \"user\".\"email_verified\", \"user\".\"last_login_at\", \"user\".\"avatar\", \"user\".\"company_verified\", \"user\".\"password_hash\", \"user\".\"homepage\", \"user\".\"bio\", \"user\".\"can_change_user_name\", \"user\".\"verify_status\", \"user\".\"labels\", \"user\".\"deleted_at\", \"user\".\"login_frozen\", \"user\".\"retain_data\", \"user\".\"created_at\", \"user\".\"updated_at\" FROM \"users\" AS \"user\" WHERE (username = 'user_name_2af0d028-36d6-5ded-b2df-dd8bf330c946') AND \"user\".\"deleted_at\" IS NULL","columns_ref":"usersFields_c304ed0"},
{"sql":"INSERT INTO \"users\" (\"id\", \"git_id\", \"name\", \"username\", \"email\", \"password\", \"namespace_id\", \"uuid\", \"account_status\", \"status_id\", \"reg_provider\", \"gender\", \"role_mask\", \"phone\", \"phone_area\", \"phone_verified\", \"email_verified\", \"last_login_at\", \"avatar\", \"company_verified\", \"password_hash\", \"homepage\", \"bio\", \"can_change_user_name\", \"verify_status\", \"labels\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '', 'user_name_2af0d028-36d6-5ded-b2df-dd8bf330c946', DEFAULT, '', DEFAULT, 'a34032d0-b964-54dc-8509-2b52cbab3695', DEFAULT, DEFAULT, '', '', '', '', '', FALSE, FALSE, '', '', FALSE, '', '', '', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"email\", \"namespace_id\", \"account_status\", \"status_id\", \"verify_status\", \"deleted_at\", \"login_frozen\", \"retain_data\", \"created_at\", \"updated_at\"","rows":[[212,null,"active",null,"none",null,false,null,{"time":"2026-11-05T13:58:27.717897Z"},{"time":"2026-11-05T13:58:27.717897Z"}]],"columns_ref":"usersFields_4dde1b0"},
{"sql":"INSERT INTO \"namespaces\" (\"id\", \"path\", \"user_id\", \"namespace_type\", \"mirrored\", \"deleted_at\", \"uuid\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'user_name_2af0d028-36d6-5ded-b2df-dd8bf330c946', 212, 'user', FALSE, DEFAULT, '41eb4bc6-41b4-5f2e-a6ff-3935b46bac33', DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[283,null,{"time":"2026-11-05T13:58:27.717897Z"},{"time":"2026-11-05T13:58:27.717897Z"}]]},
{"tx":"begin"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\" FROM \"namespaces\" AS \"namespace\" WHERE (LOWER(path) = LOWER('user_name_2af0d028-36d6-5ded-b2df-dd8bf330c946')) ORDER BY deleted_at IS NULL DESC, (path = 'user_name_2af0d028-36d6-5ded-b2df-dd8bf330c946') DESC, id ASC LIMIT 1 FOR KEY SHARE","rows":[[283,"user_name_2af0d028-36d6-5ded-b2df-dd8bf330c946",212,"user",false,null,"41eb4bc6-41b4-5f2e-a6ff-3935b46bac33",{"time":"2026-11-05T13:58:27.717897Z"},{"time":"2026-11-05T13:58:27.717897Z"}]],"columns_ref":"namespacesFields_8857af1"},
{"sql":"INSERT INTO \"repositories\" (\"id\", \"user_id\", \"path\", \"git_path\", \"name\", \"nickname\", \"description\", \"private\", \"pending_publish\", \"labels\", \"license\", \"compliance_status\", \"commercial_permission\", \"readme\", \"default_branch\", \"likes\", \"download_count\", \"repository_type\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"migrated\", \"hashed\", \"org_inherit_blocked\", \"xnet_enabled\", \"current_xnet_migration_task_id\", \"xnet_migration_intent\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'user_name_2af0d028-36d6-5ded-b2df-dd8bf330c946/repo_name_1a25860c-17ea-5337-a50d-3181ec19be18', 'models_user_name_2af0d028-36d6-5ded-b2df-dd8bf330c946/repo_name_1a25860c-17ea-5337-a50d-3181ec19be18', 'repo_name_1a25860c-17ea-5337-a50d-3181ec19be18', '', DEFAULT, FALSE, DEFAULT, DEFAULT, DEFAULT, 'pending_review', 'custom_terms', DEFAULT, '', DEFAULT, DEFAULT, 'model', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, TRUE, TRUE, DEFAULT, FALSE, 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"description\", \"pending_publish\", \"labels\", \"license\", \"readme\", \"likes\", \"download_count\", \"http_clone_url\", \"ssh_clone_url\", \"source\", \"sync_status\", \"sensitive_check_status\", \"ms_path\", \"csg_path\", \"hf_path\", \"github_path\", \"lfs_objects_size\", \"star_count\", \"deleted_at\", \"org_inherit_blocked\", \"xnet_migration_intent\", \"created_at\", \"updated_at\"","rows":[[336,null,false,null,null,null,null,null,null,null,"local",null,0,null,null,null,null,null,null,null,false,"inactive",{"time":"2026-11-05T13:58:27.717897Z"},{"time":"2026-11-05T13:58:27.717897Z"}]],"columns_ref":"repositoriesFields_24577f2"},
{"sql":"SELECT \"namespace\".\"id\", \"namespace\".\"path\", \"namespace\".\"user_id\", \"namespace\".\"namespace_type\", \"namespace\".\"mirrored\", \"namespace\".\"deleted_at\", \"namespace\".\"uuid\", \"namespace\".\"created_at\", \"namespace\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"namespaces\" AS \"namespace\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"id\" = \"namespace\".\"user_id\") AND \"user\".\"deleted_at\" IS NULL WHERE (LOWER(namespace.path) = LOWER('user_name_2af0d028-36d6-5ded-b2df-dd8bf330c946')) AND \"namespace\".\"deleted_at\" IS NULL ORDER BY (namespace.path = 'user_name_2af0d028-36d6-5ded-b2df-dd8bf330c946') DESC, namespace.id ASC LIMIT 1","rows":[[283,"user_name_2af0d028-36d6-5ded-b2df-dd8bf330c946",212,"user",false,null,"41eb4bc6-41b4-5f2e-a6ff-3935b46bac33",{"time":"2026-11-05T13:58:27.717897Z"},{"time":"2026-11-05T13:58:27.717897Z"},212,0,"","user_name_2af0d028-36d6-5ded-b2df-dd8bf330c946",null,"",0,"a34032d0-b964-54dc-8509-2b52cbab3695","active",null,"","","","","",false,false,"","",false,"","","",false,"none",{"text":"null"},null,false,null,{"time":"2026-11-05T13:58:27.717897Z"},{"time":"2026-11-05T13:58:27.717897Z"}]],"columns_ref":"namespacesFields_5ba20a5"},
{"tx":"commit"},
{"sql":"INSERT INTO \"tags\" (\"id\", \"name\", \"category\", \"group\", \"scope\", \"built_in\", \"show_name\", \"i18n_key\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'tag_dfe71d28-15da-57c6-b66f-36dbf8dbf072', 'task', '', 'model', FALSE, '', '', DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[369,{"time":"2026-11-05T13:58:27.717897Z"},{"time":"2026-11-05T13:58:27.717897Z"}]]},
{"tx":"begin"},
{"sql":"UPDATE \"repository_tags\" AS \"repository_tag\" SET count = count-1 WHERE (repository_id = 336 and tag_id = 368 and count > 0)","affected":0},
{"sql":"INSERT INTO \"repository_tags\" AS \"repository_tag\" (\"id\", \"repository_id\", \"tag_id\", \"source\", \"count\") VALUES (DEFAULT, 336, 369, 'manual', 1) ON CONFLICT (repository_id, tag_id) DO UPDATE SET count = repository_tag.count+1, source = EXCLUDED.source RETURNING \"id\"","columns":["id"],"rows":[[48]]},
{"sql":"INSERT INTO \"repository_tags\" AS \"repository_tag\" (\"id\", \"repository_id\", \"tag_id\", \"source\", \"count\") VALUES (DEFAULT, 336, 368, 'manual', 1) ON CONFLICT (repository_id, tag_id) DO UPDATE SET count = repository_tag.count+1, source = EXCLUDED.source RETURNING \"id\"","columns":["id"],"rows":[[49]]},
{"tx":"commit"},
{"sql":"SELECT tags.* FROM \"repository_tags\" AS \"repository_tag\" JOIN tags ON repository_tag.tag_id = tags.id WHERE (repository_tag.repository_id = 336) AND (repository_tag.count > 0)","columns_ref":"repositoryTagsFields_9f6a8e2","rows":[
  [369,"tag_dfe71d28-15da-57c6-b66f-36dbf8dbf072","task","","model",false,"",{"time":"2026-11-05T13:58:27.717897Z"},{"time":"2026-11-05T13:58:27.717897Z"},""],
  [368,"tag_bfe11454-b763-52dd-93a5-405a78027762","task","","model",false,"",{"time":"2026-11-05T13:58:27.717897Z"},{"time":"2026-11-05T13:58:27.717897Z"},""]
]}
]`,
		},
	},
})
