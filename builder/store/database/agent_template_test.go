package database_test

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestAgentTemplateStore_CRUD(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentTemplate)

	ctx := context.TODO()

	store := database.NewAgentTemplateStoreWithDB(db)

	// Test Create
	userUUID := phase4UUID().String()
	template := &database.AgentTemplate{
		Type:        "langflow",
		UserUUID:    userUUID,
		Name:        "Test Template",
		Description: "Test template description",
		Content:     "test template content",
		Public:      false,
	}

	createdTemplate, err := store.Create(ctx, template)
	require.NoError(t, err)
	require.NotZero(t, createdTemplate.ID)
	// Update the original template with the created one for further tests
	*template = *createdTemplate

	// Test FindByID
	foundTemplate, err := store.FindByID(ctx, template.ID)
	require.NoError(t, err)
	require.Equal(t, template.ID, foundTemplate.ID)
	require.Equal(t, template.Type, foundTemplate.Type)
	require.Equal(t, template.UserUUID, foundTemplate.UserUUID)
	require.Equal(t, template.Name, foundTemplate.Name)
	require.Equal(t, template.Description, foundTemplate.Description)
	require.Equal(t, template.Content, foundTemplate.Content)
	require.Equal(t, template.Public, foundTemplate.Public)

	// Test ListByUserUUID
	templates, total, err := store.ListByUserUUID(ctx, userUUID, types.AgentTemplateFilter{}, 10, 1)
	require.NoError(t, err)
	require.Len(t, templates, 1)
	require.Equal(t, 1, total)
	require.Equal(t, template.ID, templates[0].ID)

	// Test Update
	template.Name = "Updated Template Name"
	template.Description = "Updated template description"
	template.Content = "updated template content"
	template.Public = true
	err = store.Update(ctx, template)
	require.NoError(t, err)

	// Verify update
	updatedTemplate, err := store.FindByID(ctx, template.ID)
	require.NoError(t, err)
	require.Equal(t, "Updated Template Name", updatedTemplate.Name)
	require.Equal(t, "Updated template description", updatedTemplate.Description)
	require.Equal(t, "updated template content", updatedTemplate.Content)
	require.True(t, updatedTemplate.Public)

	// Test Delete
	err = store.Delete(ctx, template.ID)
	require.NoError(t, err)

	// Verify deletion - FindByID should not find soft-deleted template
	_, err = store.FindByID(ctx, template.ID)
	require.Error(t, err)

	// Verify deletion - ListByUserUUID should not include soft-deleted template
	templatesAfterDelete, _, err := store.ListByUserUUID(ctx, userUUID, types.AgentTemplateFilter{}, 10, 1)
	require.NoError(t, err)
	// Verify deleted template is not in results
	found := false
	for _, tmpl := range templatesAfterDelete {
		if tmpl.ID == template.ID {
			found = true
			break
		}
	}
	require.False(t, found, "Deleted template should not be found in list results")
}

func TestAgentTemplateStore_ListByUserUUID_WithPublicTemplates(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentTemplate)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentTemplateStoreWithDB(db)

	userUUID1 := fixtureUUID().String()
	userUUID2 := fixtureUUID().String()

	// Create private template for user1
	privateTemplate := &database.AgentTemplate{
		Type:        "langflow",
		UserUUID:    userUUID1,
		Name:        "Private Template",
		Description: "Private template description",
		Content:     "private template",
		Public:      false,
	}
	_, err := store.Create(ctx, privateTemplate)
	require.NoError(t, err)

	// Create public template for user1
	publicTemplate := &database.AgentTemplate{
		Type:        "agno",
		UserUUID:    userUUID1,
		Name:        "Public Template",
		Description: "Public template description",
		Content:     "public template",
		Public:      true,
	}
	_, err = store.Create(ctx, publicTemplate)
	require.NoError(t, err)

	// Create private template for user2
	user2Template := &database.AgentTemplate{
		Type:        "code",
		UserUUID:    userUUID2,
		Name:        "User2 Template",
		Description: "User2 template description",
		Content:     "user2 template",
		Public:      false,
	}
	_, err = store.Create(ctx, user2Template)
	require.NoError(t, err)
	_, err = store.Create(ctx, &database.AgentTemplate{Type: "csgclaw", UserUUID: userUUID1, Name: "hidden", IsInternal: true})
	require.NoError(t, err)

	// Test ListByUserUUID for user1 - should return both private and public templates
	templates, total, err := store.ListByUserUUID(ctx, userUUID1, types.AgentTemplateFilter{}, 10, 1)
	require.NoError(t, err)
	require.Len(t, templates, 2)
	require.Equal(t, 2, total)

	// Test ListByUserUUID for user2 - should return only public template from user1 and private template from user2
	templates, total, err = store.ListByUserUUID(ctx, userUUID2, types.AgentTemplateFilter{}, 10, 1)
	require.NoError(t, err)
	require.Len(t, templates, 2) // public template from user1 + private template from user2
	require.Equal(t, 2, total)

	// Anonymous callers receive public templates only.
	templates, total, err = store.ListByUserUUID(ctx, "", types.AgentTemplateFilter{}, 10, 1)
	require.NoError(t, err)
	require.Len(t, templates, 1)
	require.Equal(t, 1, total)
	require.Equal(t, publicTemplate.ID, templates[0].ID)
}

func TestAgentTemplateStore_NotFound(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentTemplate)
	ctx := context.TODO()

	store := database.NewAgentTemplateStoreWithDB(db)

	// Test FindByID with non-existent ID
	_, err := store.FindByID(ctx, 99999)
	require.Error(t, err)

	// Test ListByUserUUID with non-existent user
	templates, total, err := store.ListByUserUUID(ctx, "non-existent-user", types.AgentTemplateFilter{}, 10, 1)
	require.NoError(t, err)
	require.Len(t, templates, 0)
	require.Equal(t, 0, total)
}

func TestAgentTemplateStore_Update_NonExistent(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentTemplate)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentTemplateStoreWithDB(db)

	// Test Update with non-existent template
	nonExistentTemplate := &database.AgentTemplate{
		ID:          99999,
		Type:        "langflow",
		UserUUID:    fixtureUUID().String(),
		Name:        "Non-existent Template",
		Description: "Non-existent template description",
		Content:     "test content",
		Public:      false,
	}

	err := store.Update(ctx, nonExistentTemplate)
	require.Error(t, err)
}

func TestAgentTemplateStore_Delete_NonExistent(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentTemplate)

	ctx := context.TODO()

	store := database.NewAgentTemplateStoreWithDB(db)

	// Test Delete with non-existent ID
	err := store.Delete(ctx, 99999)
	require.Error(t, err)
}

func TestAgentTemplateStore_ListByUserUUID_WithFilters(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentTemplate)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentTemplateStoreWithDB(db)

	userUUID := fixtureUUID().String()

	// Create templates with different types and names
	template1 := &database.AgentTemplate{
		Type:        "langflow",
		UserUUID:    userUUID,
		Name:        "Langflow Agent",
		Description: "A langflow agent for automation",
		Content:     "langflow content",
		Public:      false,
	}
	_, err := store.Create(ctx, template1)
	require.NoError(t, err)

	template2 := &database.AgentTemplate{
		Type:        "agno",
		UserUUID:    userUUID,
		Name:        "Agno Assistant",
		Description: "An agno assistant for help",
		Content:     "agno content",
		Public:      false,
	}
	_, err = store.Create(ctx, template2)
	require.NoError(t, err)

	template3 := &database.AgentTemplate{
		Type:        "langflow",
		UserUUID:    userUUID,
		Name:        "Another Langflow",
		Description: "Another langflow agent",
		Content:     "another langflow content",
		Public:      false,
	}
	_, err = store.Create(ctx, template3)
	require.NoError(t, err)

	// Test search filter
	templates, total, err := store.ListByUserUUID(ctx, userUUID, types.AgentTemplateFilter{Search: "Langflow"}, 10, 1)
	require.NoError(t, err)
	require.Len(t, templates, 2) // Should find both langflow templates
	require.Equal(t, 2, total)

	// Test type filter
	templates, total, err = store.ListByUserUUID(ctx, userUUID, types.AgentTemplateFilter{Type: "agno"}, 10, 1)
	require.NoError(t, err)
	require.Len(t, templates, 1) // Should find only the agno template
	require.Equal(t, 1, total)

	// Test combined filters
	templates, total, err = store.ListByUserUUID(ctx, userUUID, types.AgentTemplateFilter{Search: "automation", Type: "langflow"}, 10, 1)
	require.NoError(t, err)
	require.Len(t, templates, 1) // Should find only "Langflow Agent" (has "automation" in description)
	require.Equal(t, 1, total)

	// Test pagination
	templates, total, err = store.ListByUserUUID(ctx, userUUID, types.AgentTemplateFilter{}, 2, 1)
	require.NoError(t, err)
	require.Len(t, templates, 2) // Should return only 2 templates due to limit
	require.Equal(t, 3, total)   // But total should be 3

	// Test second page
	templates, total, err = store.ListByUserUUID(ctx, userUUID, types.AgentTemplateFilter{}, 2, 2)
	require.NoError(t, err)
	require.Len(t, templates, 1) // Should return 1 template on second page
	require.Equal(t, 3, total)   // Total should still be 3
}

func TestAgentTemplateStore_ListByUserUUID_WithEditableFilter(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentTemplate)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentTemplateStoreWithDB(db)

	userUUID1 := fixtureUUID().String()
	userUUID2 := fixtureUUID().String()

	// Create user1's private template (owned by user1)
	user1Private := &database.AgentTemplate{
		Type:     "langflow",
		UserUUID: userUUID1,
		Name:     "User1 Private Template",
		Content:  "private",
		Public:   false,
	}
	_, err := store.Create(ctx, user1Private)
	require.NoError(t, err)

	// Create user1's public template (owned by user1)
	user1Public := &database.AgentTemplate{
		Type:     "code",
		UserUUID: userUUID1,
		Name:     "User1 Public Template",
		Content:  "public",
		Public:   true,
	}
	_, err = store.Create(ctx, user1Public)
	require.NoError(t, err)

	// Create user2's public template (not owned by user1)
	user2Public := &database.AgentTemplate{
		Type:     "agno",
		UserUUID: userUUID2,
		Name:     "User2 Public Template",
		Content:  "public",
		Public:   true,
	}
	_, err = store.Create(ctx, user2Public)
	require.NoError(t, err)

	// Create user2's private template (not owned by user1, excluded by base query)
	user2Private := &database.AgentTemplate{
		Type:     "langflow",
		UserUUID: userUUID2,
		Name:     "User2 Private Template",
		Content:  "private",
		Public:   false,
	}
	_, err = store.Create(ctx, user2Private)
	require.NoError(t, err)

	// Editable=true should return only templates owned by user1
	editableTrue := true
	templates, total, err := store.ListByUserUUID(ctx, userUUID1, types.AgentTemplateFilter{Editable: &editableTrue}, 10, 1)
	require.NoError(t, err)
	require.Len(t, templates, 2)
	require.Equal(t, 2, total)
	for _, tmpl := range templates {
		require.Equal(t, userUUID1, tmpl.UserUUID, "All templates should belong to user1 when Editable=true")
	}

	// Editable=false should return only public templates not owned by user1
	editableFalse := false
	templates, total, err = store.ListByUserUUID(ctx, userUUID1, types.AgentTemplateFilter{Editable: &editableFalse}, 10, 1)
	require.NoError(t, err)
	require.Len(t, templates, 1)
	require.Equal(t, 1, total)
	require.Equal(t, user2Public.ID, templates[0].ID, "Only user2's public template should be returned when Editable=false")

	// Combined filter (Editable=true + Type)
	templates, total, err = store.ListByUserUUID(ctx, userUUID1, types.AgentTemplateFilter{Editable: &editableTrue, Type: "langflow"}, 10, 1)
	require.NoError(t, err)
	require.Len(t, templates, 1)
	require.Equal(t, 1, total)
	require.Equal(t, user1Private.ID, templates[0].ID, "Only user1's private langflow template should be returned")

	// Combined filter (Editable=false + Type)
	templates, total, err = store.ListByUserUUID(ctx, userUUID1, types.AgentTemplateFilter{Editable: &editableFalse, Type: "agno"}, 10, 1)
	require.NoError(t, err)
	require.Len(t, templates, 1)
	require.Equal(t, 1, total)
	require.Equal(t, user2Public.ID, templates[0].ID, "Only user2's public agno template should be returned")

	// Combined filter (Editable=true + Search)
	templates, total, err = store.ListByUserUUID(ctx, userUUID1, types.AgentTemplateFilter{Editable: &editableTrue, Search: "Public"}, 10, 1)
	require.NoError(t, err)
	require.Len(t, templates, 1)
	require.Equal(t, 1, total)
	require.Equal(t, user1Public.ID, templates[0].ID, "Only user1's public template should match the search")
}

func TestAgentTemplateStore_Curation(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentTemplate)

	ctx := context.TODO()

	store := database.NewAgentTemplateStoreWithDB(db)
	curationStore := database.NewAgentResourceCurationStoreWithDB(db)

	ownerUUID := phase4UUID().String()
	otherUUID := phase4UUID().String()

	mkPublic := func(name string) *database.AgentTemplate {
		tmpl := &database.AgentTemplate{
			Type:     "langflow",
			UserUUID: ownerUUID,
			Name:     name,
			Public:   true,
		}
		_, err := store.Create(ctx, tmpl)
		require.NoError(t, err)
		return tmpl
	}
	tmplA := mkPublic("curation-tmpl-a")
	tmplB := mkPublic("curation-tmpl-b")
	internal := &database.AgentTemplate{Type: "csgclaw", UserUUID: ownerUUID, Name: "curation-internal", Public: true, IsInternal: true}
	_, err := store.Create(ctx, internal)
	require.NoError(t, err)
	idA := strconv.FormatInt(tmplA.ID, 10)
	idB := strconv.FormatInt(tmplB.ID, 10)

	listedByID := func(userUUID string) map[int64]database.AgentTemplate {
		templates, _, err := store.ListByUserUUID(ctx, userUUID, types.AgentTemplateFilter{}, 100, 1)
		require.NoError(t, err)
		byID := make(map[int64]database.AgentTemplate, len(templates))
		for _, tmpl := range templates {
			byID[tmpl.ID] = tmpl
		}
		return byID
	}

	// Unlisted hides the template from non-owners but not from the owner
	unlisted := true
	require.NoError(t, curationStore.UpsertFields(ctx, "agent_template", idA, database.AgentResourceCurationFields{Unlisted: &unlisted}))
	require.NotContains(t, listedByID(otherUUID), tmplA.ID, "unlisted template must be hidden from non-owners")
	require.Contains(t, listedByID(otherUUID), tmplB.ID)
	require.Contains(t, listedByID(ownerUUID), tmplA.ID, "owner still sees own unlisted template")

	// Admin list includes unlisted templates with curation state
	adminItems, adminTotal, err := store.ListPublicWithCuration(ctx, types.AgentCurationListFilter{}, 100, 1)
	require.NoError(t, err)
	require.GreaterOrEqual(t, adminTotal, 2)
	adminByID := make(map[int64]database.AgentTemplate, len(adminItems))
	for _, tmpl := range adminItems {
		adminByID[tmpl.ID] = tmpl
	}
	require.True(t, adminByID[tmplA.ID].Unlisted)
	require.False(t, adminByID[tmplB.ID].Unlisted)
	require.NotContains(t, adminByID, internal.ID)

	// Visible order excludes unlisted templates
	visible, err := store.ListVisiblePublicOrder(ctx)
	require.NoError(t, err)
	visibleIDs := make(map[int64]bool, len(visible))
	for _, item := range visible {
		visibleIDs[item.ID] = true
	}
	require.False(t, visibleIDs[tmplA.ID])
	require.True(t, visibleIDs[tmplB.ID])
	require.False(t, visibleIDs[internal.ID])

	// Recommended badge shows on the user list
	recommended := true
	require.NoError(t, curationStore.UpsertFields(ctx, "agent_template", idB, database.AgentResourceCurationFields{Recommended: &recommended}))
	require.True(t, listedByID(otherUUID)[tmplB.ID].Recommended)

	// Deleting a template removes its curation row
	require.NoError(t, store.Delete(ctx, tmplA.ID))
	curation, err := curationStore.GetByEntity(ctx, "agent_template", idA)
	require.NoError(t, err)
	require.Nil(t, curation)
}

// sqlFixturesAgentTemplate shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAgentTemplate = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectAgentTemplates_3fffac9": `SELECT "agent_template"."id", "agent_template"."type", "agent_template"."user_uuid", "agent_template"."repository_id", "agent_template"."name", "agent_template"."nickname", "agent_template"."description", "agent_template"."content", "agent_template"."public", "agent_template"."is_internal", "agent_template"."metadata", "agent_template"."deleted_at", "agent_template"."created_at", "agent_template"."updated_at" FROM "agent_templates" AS "agent_template" WHERE (id = 1) AND "agent_template"."deleted_at" IS NULL`,
		"selectStatement_3dcb8c0":      `SELECT count(*) FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '9bfd7de5-4f1c-5b91-a097-c9e55c01bdac' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = '9bfd7de5-4f1c-5b91-a097-c9e55c01bdac' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE))`,
		"selectStatement_9f7fb14":      `SELECT at.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '9bfd7de5-4f1c-5b91-a097-c9e55c01bdac' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = '9bfd7de5-4f1c-5b91-a097-c9e55c01bdac' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, at.updated_at DESC LIMIT 10`,
		"selectStatement_e83b92a":      `SELECT count(*) FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '859b7e28-e4e6-575b-8a89-1edd9c27aedc' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = '859b7e28-e4e6-575b-8a89-1edd9c27aedc' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE))`,
		"selectStatement_37dbb24":      `SELECT at.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '859b7e28-e4e6-575b-8a89-1edd9c27aedc' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = '859b7e28-e4e6-575b-8a89-1edd9c27aedc' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, at.updated_at DESC LIMIT 100`,
		"selectStatement_7e43f7d":      `SELECT count(*) FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b4000cf2-2032-5a96-a3ec-a84fce506c1d' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = 'b4000cf2-2032-5a96-a3ec-a84fce506c1d' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE))`,
	},
	Columns: map[string][]string{
		"agentTemplatesFields_f75bc59": {"id", "repository_id", "nickname", "is_internal", "deleted_at", "created_at", "updated_at"},
		"agentTemplatesFields_667d56b": {"id", "type", "user_uuid", "repository_id", "name", "nickname", "description", "content", "public", "is_internal", "metadata", "deleted_at", "created_at", "updated_at"},
		"statementFields_97959a2":      {"id", "type", "user_uuid", "content", "public", "created_at", "updated_at", "name", "description", "metadata", "deleted_at", "nickname", "is_internal", "is_pinned", "pinned_at", "recommended", "repository_id"},
		"agentTemplatesFields_030036b": {"id", "repository_id", "nickname", "description", "is_internal", "deleted_at", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestAgentTemplateStore_CRUD": {
			"default": `[
{"sql":"INSERT INTO \"agent_templates\" (\"id\", \"type\", \"user_uuid\", \"repository_id\", \"name\", \"nickname\", \"description\", \"content\", \"public\", \"is_internal\", \"metadata\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'langflow', '9bfd7de5-4f1c-5b91-a097-c9e55c01bdac', DEFAULT, 'Test Template', DEFAULT, 'Test template description', 'test template content', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"repository_id\", \"nickname\", \"is_internal\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[1,null,null,false,null,{"time":"2026-11-04T17:38:13.364326Z"},{"time":"2026-11-04T17:38:13.364326Z"}]],"columns_ref":"agentTemplatesFields_f75bc59"},
{"rows":[[1,"langflow","9bfd7de5-4f1c-5b91-a097-c9e55c01bdac",null,"Test Template",null,"Test template description","test template content",false,false,{"text":"null"},null,{"time":"2026-11-04T17:38:13.364326Z"},{"time":"2026-11-04T17:38:13.364326Z"}]],"sql_ref":"selectAgentTemplates_3fffac9","columns_ref":"agentTemplatesFields_667d56b"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_3dcb8c0"},
{"rows":[[1,"langflow","9bfd7de5-4f1c-5b91-a097-c9e55c01bdac","test template content",false,{"time":"2026-11-04T17:38:13.364326Z"},{"time":"2026-11-04T17:38:13.364326Z"},"Test Template","Test template description",{"text":"null"},null,null,false,false,null,false,null]],"sql_ref":"selectStatement_9f7fb14","columns_ref":"statementFields_97959a2"},
{"sql":"UPDATE \"agent_templates\" AS \"agent_template\" SET \"type\" = 'langflow', \"user_uuid\" = '9bfd7de5-4f1c-5b91-a097-c9e55c01bdac', \"repository_id\" = NULL, \"name\" = 'Updated Template Name', \"nickname\" = NULL, \"description\" = 'Updated template description', \"content\" = 'updated template content', \"public\" = TRUE, \"is_internal\" = FALSE, \"metadata\" = 'null', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE (id = 1) AND \"agent_template\".\"deleted_at\" IS NULL","affected":1},
{"rows":[[1,"langflow","9bfd7de5-4f1c-5b91-a097-c9e55c01bdac",null,"Updated Template Name",null,"Updated template description","updated template content",true,false,{"text":"null"},null,{"time":"2026-11-04T17:38:13.364326Z"},{"time":"2026-11-04T17:38:13.367868Z"}]],"sql_ref":"selectAgentTemplates_3fffac9","columns_ref":"agentTemplatesFields_667d56b"},
{"tx":"begin"},
{"sql":"DELETE FROM \"agent_resource_curations\" AS \"agent_resource_curation\" WHERE (entity_type IN ('agent_template', 'agent_quickstart_template')) AND (entity_id = '1')","affected":0},
{"sql":"UPDATE \"agent_templates\" AS \"agent_template\" SET \"deleted_at\" = '{{timestamp}}' WHERE (id = 1) AND \"agent_template\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"sql_ref":"selectAgentTemplates_3fffac9","columns_ref":"agentTemplatesFields_667d56b"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_3dcb8c0"},
{"sql_ref":"selectStatement_9f7fb14","columns_ref":"statementFields_97959a2"}
]`,
		},
		"TestAgentTemplateStore_Curation": {
			"default": `[
{"rows":[[4,null,null,null,false,null,{"clock_offset_us":-12965},{"clock_offset_us":-12965}]],"sql":"INSERT INTO \"agent_templates\" (\"id\", \"type\", \"user_uuid\", \"repository_id\", \"name\", \"nickname\", \"description\", \"content\", \"public\", \"is_internal\", \"metadata\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'langflow', '09ac6b86-254b-50ad-9438-b6753185b612', DEFAULT, 'curation-tmpl-a', DEFAULT, DEFAULT, '', TRUE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"repository_id\", \"nickname\", \"description\", \"is_internal\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"agentTemplatesFields_030036b"},
{"rows":[[5,null,null,null,false,null,{"clock_offset_us":-12965},{"clock_offset_us":-12965}]],"sql":"INSERT INTO \"agent_templates\" (\"id\", \"type\", \"user_uuid\", \"repository_id\", \"name\", \"nickname\", \"description\", \"content\", \"public\", \"is_internal\", \"metadata\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'langflow', '09ac6b86-254b-50ad-9438-b6753185b612', DEFAULT, 'curation-tmpl-b', DEFAULT, DEFAULT, '', TRUE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"repository_id\", \"nickname\", \"description\", \"is_internal\", \"deleted_at\", \"created_at\", \"updated_at\"","columns_ref":"agentTemplatesFields_030036b"},
{"columns":["id","repository_id","nickname","description","deleted_at","created_at","updated_at"],"rows":[[6,null,null,null,null,{"clock_offset_us":-12965},{"clock_offset_us":-12965}]],"sql":"INSERT INTO \"agent_templates\" (\"id\", \"type\", \"user_uuid\", \"repository_id\", \"name\", \"nickname\", \"description\", \"content\", \"public\", \"is_internal\", \"metadata\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'csgclaw', '09ac6b86-254b-50ad-9438-b6753185b612', DEFAULT, 'curation-internal', DEFAULT, DEFAULT, '', TRUE, TRUE, 'null', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"repository_id\", \"nickname\", \"description\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"columns":["id","weight","recommended","created_at","updated_at"],"rows":[[13,0,false,{"clock_offset_us":-12965},{"clock_offset_us":-12965}]],"sql":"INSERT INTO \"agent_resource_curations\" AS \"agent_resource_curation\" (\"id\", \"entity_type\", \"entity_id\", \"weight\", \"recommended\", \"unlisted\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'agent_template', '4', DEFAULT, DEFAULT, TRUE, DEFAULT, DEFAULT) ON CONFLICT (entity_type, entity_id) DO UPDATE SET unlisted = EXCLUDED.unlisted, updated_at = NOW() RETURNING \"id\", \"weight\", \"recommended\", \"created_at\", \"updated_at\""},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_e83b92a"},
{"rows":[[5,"langflow","09ac6b86-254b-50ad-9438-b6753185b612","",true,{"clock_offset_us":-12965},{"clock_offset_us":-12965},"curation-tmpl-b",null,{"bytes":"bnVsbA=="},null,null,false,false,null,false,null]],"sql_ref":"selectStatement_37dbb24","columns_ref":"statementFields_97959a2"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_e83b92a"},
{"rows":[[5,"langflow","09ac6b86-254b-50ad-9438-b6753185b612","",true,{"clock_offset_us":-12965},{"clock_offset_us":-12965},"curation-tmpl-b",null,{"bytes":"bnVsbA=="},null,null,false,false,null,false,null]],"sql_ref":"selectStatement_37dbb24","columns_ref":"statementFields_97959a2"},
{"columns":["count"],"rows":[[2]],"sql":"SELECT count(*) FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '09ac6b86-254b-50ad-9438-b6753185b612' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = '09ac6b86-254b-50ad-9438-b6753185b612' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE))"},
{"sql":"SELECT at.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '09ac6b86-254b-50ad-9438-b6753185b612' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = '09ac6b86-254b-50ad-9438-b6753185b612' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, at.updated_at DESC LIMIT 100","columns_ref":"statementFields_97959a2","rows":[[4,"langflow","09ac6b86-254b-50ad-9438-b6753185b612","",true,{"clock_offset_us":-12965},{"clock_offset_us":-12965},"curation-tmpl-a",null,{"bytes":"bnVsbA=="},null,null,false,false,null,false,null],[5,"langflow","09ac6b86-254b-50ad-9438-b6753185b612","",true,{"clock_offset_us":-12965},{"clock_offset_us":-12965},"curation-tmpl-b",null,{"bytes":"bnVsbA=="},null,null,false,false,null,false,null]]},
{"columns":["count"],"rows":[[2]],"sql":"SELECT count(*) FROM agent_templates AS at LEFT JOIN repositories AS repo ON repo.id = at.repository_id AND repo.deleted_at IS NULL LEFT JOIN users AS owner_u ON owner_u.uuid = at.user_uuid LEFT JOIN namespaces AS owner_ns ON owner_ns.user_id = owner_u.id AND owner_ns.namespace_type = 'user' AND owner_ns.deleted_at IS NULL LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.public = TRUE)"},
{"columns":["id","type","user_uuid","content","public","created_at","updated_at","name","description","metadata","deleted_at","nickname","is_internal","namespace_path","curation_weight","recommended","unlisted"],"sql":"SELECT at.*, COALESCE(NULLIF(split_part(repo.path, '/', 1), ''), owner_ns.path, '') AS namespace_path, COALESCE(cur.weight, 0) AS curation_weight, COALESCE(cur.recommended, false) AS recommended, COALESCE(cur.unlisted, false) AS unlisted FROM agent_templates AS at LEFT JOIN repositories AS repo ON repo.id = at.repository_id AND repo.deleted_at IS NULL LEFT JOIN users AS owner_u ON owner_u.uuid = at.user_uuid LEFT JOIN namespaces AS owner_ns ON owner_ns.user_id = owner_u.id AND owner_ns.namespace_type = 'user' AND owner_ns.deleted_at IS NULL LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.public = TRUE) ORDER BY recommended DESC, cur.weight DESC NULLS LAST, at.updated_at DESC LIMIT 100","rows":[[4,"langflow","09ac6b86-254b-50ad-9438-b6753185b612","",true,{"clock_offset_us":-12965},{"clock_offset_us":-12965},"curation-tmpl-a",null,{"bytes":"bnVsbA=="},null,null,false,"",0,false,true],[5,"langflow","09ac6b86-254b-50ad-9438-b6753185b612","",true,{"clock_offset_us":-12965},{"clock_offset_us":-12965},"curation-tmpl-b",null,{"bytes":"bnVsbA=="},null,null,false,"",0,false,false]]},
{"columns":["id","recommended"],"rows":[[5,false]],"sql":"SELECT at.id, COALESCE(cur.recommended, false) AS recommended FROM agent_templates AS at LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.public = TRUE) AND (COALESCE(cur.unlisted, false) = FALSE) ORDER BY recommended DESC, cur.weight DESC NULLS LAST, at.updated_at DESC"},
{"columns":["id","weight","unlisted","created_at","updated_at"],"rows":[[14,0,false,{"clock_offset_us":-12965},{"clock_offset_us":-12965}]],"sql":"INSERT INTO \"agent_resource_curations\" AS \"agent_resource_curation\" (\"id\", \"entity_type\", \"entity_id\", \"weight\", \"recommended\", \"unlisted\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'agent_template', '5', DEFAULT, TRUE, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (entity_type, entity_id) DO UPDATE SET recommended = EXCLUDED.recommended, updated_at = NOW() RETURNING \"id\", \"weight\", \"unlisted\", \"created_at\", \"updated_at\""},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_e83b92a"},
{"rows":[[5,"langflow","09ac6b86-254b-50ad-9438-b6753185b612","",true,{"clock_offset_us":-12965},{"clock_offset_us":-12965},"curation-tmpl-b",null,{"bytes":"bnVsbA=="},null,null,false,false,null,true,null]],"sql_ref":"selectStatement_37dbb24","columns_ref":"statementFields_97959a2"},
{"tx":"begin"},
{"affected":1,"sql":"DELETE FROM \"agent_resource_curations\" AS \"agent_resource_curation\" WHERE (entity_type IN ('agent_template', 'agent_quickstart_template')) AND (entity_id = '4')"},
{"affected":1,"sql":"UPDATE \"agent_templates\" AS \"agent_template\" SET \"deleted_at\" = '{{timestamp}}' WHERE (id = 4) AND \"agent_template\".\"deleted_at\" IS NULL","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:24.476569+00:00"}]},
{"tx":"commit"},
{"columns":["id","entity_type","entity_id","weight","recommended","unlisted","created_at","updated_at"],"rows":[],"sql":"SELECT \"agent_resource_curation\".\"id\", \"agent_resource_curation\".\"entity_type\", \"agent_resource_curation\".\"entity_id\", \"agent_resource_curation\".\"weight\", \"agent_resource_curation\".\"recommended\", \"agent_resource_curation\".\"unlisted\", \"agent_resource_curation\".\"created_at\", \"agent_resource_curation\".\"updated_at\" FROM \"agent_resource_curations\" AS \"agent_resource_curation\" WHERE (entity_type = 'agent_template') AND (entity_id = '4')"}
]`,
		},
		"TestAgentTemplateStore_Delete_NonExistent": {
			"default": `[
{"tx":"begin"},
{"sql":"DELETE FROM \"agent_resource_curations\" AS \"agent_resource_curation\" WHERE (entity_type IN ('agent_template', 'agent_quickstart_template')) AND (entity_id = '99999')","affected":0},
{"sql":"UPDATE \"agent_templates\" AS \"agent_template\" SET \"deleted_at\" = '{{timestamp}}' WHERE (id = 99999) AND \"agent_template\".\"deleted_at\" IS NULL","affected":0},
{"tx":"rollback"}
]`,
		},
		"TestAgentTemplateStore_ListByUserUUID_WithEditableFilter": {
			"default": `[
{"sql":"INSERT INTO \"agent_templates\" (\"id\", \"type\", \"user_uuid\", \"repository_id\", \"name\", \"nickname\", \"description\", \"content\", \"public\", \"is_internal\", \"metadata\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'langflow', '7c6d06cf-573f-5f54-a33a-ad11be0200b0', DEFAULT, 'User1 Private Template', DEFAULT, DEFAULT, 'private', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"repository_id\", \"nickname\", \"description\", \"is_internal\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[8,null,null,null,false,null,{"time":"2026-11-04T17:18:40.443134Z"},{"time":"2026-11-04T17:18:40.443134Z"}]],"columns_ref":"agentTemplatesFields_030036b"},
{"sql":"INSERT INTO \"agent_templates\" (\"id\", \"type\", \"user_uuid\", \"repository_id\", \"name\", \"nickname\", \"description\", \"content\", \"public\", \"is_internal\", \"metadata\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'code', '7c6d06cf-573f-5f54-a33a-ad11be0200b0', DEFAULT, 'User1 Public Template', DEFAULT, DEFAULT, 'public', TRUE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"repository_id\", \"nickname\", \"description\", \"is_internal\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[9,null,null,null,false,null,{"time":"2026-11-04T17:18:40.443134Z"},{"time":"2026-11-04T17:18:40.443134Z"}]],"columns_ref":"agentTemplatesFields_030036b"},
{"sql":"INSERT INTO \"agent_templates\" (\"id\", \"type\", \"user_uuid\", \"repository_id\", \"name\", \"nickname\", \"description\", \"content\", \"public\", \"is_internal\", \"metadata\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'agno', '51214744-a5db-5b02-b266-8c198b84e3be', DEFAULT, 'User2 Public Template', DEFAULT, DEFAULT, 'public', TRUE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"repository_id\", \"nickname\", \"description\", \"is_internal\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[10,null,null,null,false,null,{"time":"2026-11-04T17:18:40.443134Z"},{"time":"2026-11-04T17:18:40.443134Z"}]],"columns_ref":"agentTemplatesFields_030036b"},
{"sql":"INSERT INTO \"agent_templates\" (\"id\", \"type\", \"user_uuid\", \"repository_id\", \"name\", \"nickname\", \"description\", \"content\", \"public\", \"is_internal\", \"metadata\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'langflow', '51214744-a5db-5b02-b266-8c198b84e3be', DEFAULT, 'User2 Private Template', DEFAULT, DEFAULT, 'private', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"repository_id\", \"nickname\", \"description\", \"is_internal\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[11,null,null,null,false,null,{"time":"2026-11-04T17:18:40.443134Z"},{"time":"2026-11-04T17:18:40.443134Z"}]],"columns_ref":"agentTemplatesFields_030036b"},
{"sql":"SELECT count(*) FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '7c6d06cf-573f-5f54-a33a-ad11be0200b0' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = '7c6d06cf-573f-5f54-a33a-ad11be0200b0' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (at.user_uuid = '7c6d06cf-573f-5f54-a33a-ad11be0200b0')","columns":["count"],"rows":[[2]]},
{"sql":"SELECT at.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '7c6d06cf-573f-5f54-a33a-ad11be0200b0' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = '7c6d06cf-573f-5f54-a33a-ad11be0200b0' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (at.user_uuid = '7c6d06cf-573f-5f54-a33a-ad11be0200b0') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, at.updated_at DESC LIMIT 10","columns_ref":"statementFields_97959a2","rows":[[8,"langflow","7c6d06cf-573f-5f54-a33a-ad11be0200b0","private",false,{"time":"2026-11-04T17:18:40.443134Z"},{"time":"2026-11-04T17:18:40.443134Z"},"User1 Private Template",null,{"text":"null"},null,null,false,false,null,false,null],[9,"code","7c6d06cf-573f-5f54-a33a-ad11be0200b0","public",true,{"time":"2026-11-04T17:18:40.443134Z"},{"time":"2026-11-04T17:18:40.443134Z"},"User1 Public Template",null,{"text":"null"},null,null,false,false,null,false,null]]},
{"sql":"SELECT count(*) FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '7c6d06cf-573f-5f54-a33a-ad11be0200b0' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = '7c6d06cf-573f-5f54-a33a-ad11be0200b0' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (at.user_uuid != '7c6d06cf-573f-5f54-a33a-ad11be0200b0')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT at.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '7c6d06cf-573f-5f54-a33a-ad11be0200b0' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = '7c6d06cf-573f-5f54-a33a-ad11be0200b0' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (at.user_uuid != '7c6d06cf-573f-5f54-a33a-ad11be0200b0') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, at.updated_at DESC LIMIT 10","rows":[[10,"agno","51214744-a5db-5b02-b266-8c198b84e3be","public",true,{"time":"2026-11-04T17:18:40.443134Z"},{"time":"2026-11-04T17:18:40.443134Z"},"User2 Public Template",null,{"text":"null"},null,null,false,false,null,false,null]],"columns_ref":"statementFields_97959a2"},
{"sql":"SELECT count(*) FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '7c6d06cf-573f-5f54-a33a-ad11be0200b0' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = '7c6d06cf-573f-5f54-a33a-ad11be0200b0' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (at.type = 'langflow') AND (at.user_uuid = '7c6d06cf-573f-5f54-a33a-ad11be0200b0')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT at.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '7c6d06cf-573f-5f54-a33a-ad11be0200b0' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = '7c6d06cf-573f-5f54-a33a-ad11be0200b0' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (at.type = 'langflow') AND (at.user_uuid = '7c6d06cf-573f-5f54-a33a-ad11be0200b0') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, at.updated_at DESC LIMIT 10","rows":[[8,"langflow","7c6d06cf-573f-5f54-a33a-ad11be0200b0","private",false,{"time":"2026-11-04T17:18:40.443134Z"},{"time":"2026-11-04T17:18:40.443134Z"},"User1 Private Template",null,{"text":"null"},null,null,false,false,null,false,null]],"columns_ref":"statementFields_97959a2"},
{"sql":"SELECT count(*) FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '7c6d06cf-573f-5f54-a33a-ad11be0200b0' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = '7c6d06cf-573f-5f54-a33a-ad11be0200b0' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (at.type = 'agno') AND (at.user_uuid != '7c6d06cf-573f-5f54-a33a-ad11be0200b0')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT at.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '7c6d06cf-573f-5f54-a33a-ad11be0200b0' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = '7c6d06cf-573f-5f54-a33a-ad11be0200b0' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (at.type = 'agno') AND (at.user_uuid != '7c6d06cf-573f-5f54-a33a-ad11be0200b0') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, at.updated_at DESC LIMIT 10","rows":[[10,"agno","51214744-a5db-5b02-b266-8c198b84e3be","public",true,{"time":"2026-11-04T17:18:40.443134Z"},{"time":"2026-11-04T17:18:40.443134Z"},"User2 Public Template",null,{"text":"null"},null,null,false,false,null,false,null]],"columns_ref":"statementFields_97959a2"},
{"sql":"SELECT count(*) FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '7c6d06cf-573f-5f54-a33a-ad11be0200b0' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = '7c6d06cf-573f-5f54-a33a-ad11be0200b0' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (LOWER(at.name) LIKE LOWER('%Public%') OR LOWER(at.description) LIKE LOWER('%Public%')) AND (at.user_uuid = '7c6d06cf-573f-5f54-a33a-ad11be0200b0')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT at.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '7c6d06cf-573f-5f54-a33a-ad11be0200b0' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = '7c6d06cf-573f-5f54-a33a-ad11be0200b0' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (LOWER(at.name) LIKE LOWER('%Public%') OR LOWER(at.description) LIKE LOWER('%Public%')) AND (at.user_uuid = '7c6d06cf-573f-5f54-a33a-ad11be0200b0') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, at.updated_at DESC LIMIT 10","rows":[[9,"code","7c6d06cf-573f-5f54-a33a-ad11be0200b0","public",true,{"time":"2026-11-04T17:18:40.443134Z"},{"time":"2026-11-04T17:18:40.443134Z"},"User1 Public Template",null,{"text":"null"},null,null,false,false,null,false,null]],"columns_ref":"statementFields_97959a2"}
]`,
		},
		"TestAgentTemplateStore_ListByUserUUID_WithFilters": {
			"default": `[
{"sql":"INSERT INTO \"agent_templates\" (\"id\", \"type\", \"user_uuid\", \"repository_id\", \"name\", \"nickname\", \"description\", \"content\", \"public\", \"is_internal\", \"metadata\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'langflow', 'b4000cf2-2032-5a96-a3ec-a84fce506c1d', DEFAULT, 'Langflow Agent', DEFAULT, 'A langflow agent for automation', 'langflow content', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"repository_id\", \"nickname\", \"is_internal\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[5,null,null,false,null,{"time":"2026-11-04T17:18:40.413426Z"},{"time":"2026-11-04T17:18:40.413426Z"}]],"columns_ref":"agentTemplatesFields_f75bc59"},
{"sql":"INSERT INTO \"agent_templates\" (\"id\", \"type\", \"user_uuid\", \"repository_id\", \"name\", \"nickname\", \"description\", \"content\", \"public\", \"is_internal\", \"metadata\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'agno', 'b4000cf2-2032-5a96-a3ec-a84fce506c1d', DEFAULT, 'Agno Assistant', DEFAULT, 'An agno assistant for help', 'agno content', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"repository_id\", \"nickname\", \"is_internal\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[6,null,null,false,null,{"time":"2026-11-04T17:18:40.413426Z"},{"time":"2026-11-04T17:18:40.413426Z"}]],"columns_ref":"agentTemplatesFields_f75bc59"},
{"sql":"INSERT INTO \"agent_templates\" (\"id\", \"type\", \"user_uuid\", \"repository_id\", \"name\", \"nickname\", \"description\", \"content\", \"public\", \"is_internal\", \"metadata\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'langflow', 'b4000cf2-2032-5a96-a3ec-a84fce506c1d', DEFAULT, 'Another Langflow', DEFAULT, 'Another langflow agent', 'another langflow content', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"repository_id\", \"nickname\", \"is_internal\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[7,null,null,false,null,{"time":"2026-11-04T17:18:40.413426Z"},{"time":"2026-11-04T17:18:40.413426Z"}]],"columns_ref":"agentTemplatesFields_f75bc59"},
{"sql":"SELECT count(*) FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b4000cf2-2032-5a96-a3ec-a84fce506c1d' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = 'b4000cf2-2032-5a96-a3ec-a84fce506c1d' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (LOWER(at.name) LIKE LOWER('%Langflow%') OR LOWER(at.description) LIKE LOWER('%Langflow%'))","columns":["count"],"rows":[[2]]},
{"sql":"SELECT at.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b4000cf2-2032-5a96-a3ec-a84fce506c1d' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = 'b4000cf2-2032-5a96-a3ec-a84fce506c1d' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (LOWER(at.name) LIKE LOWER('%Langflow%') OR LOWER(at.description) LIKE LOWER('%Langflow%')) ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, at.updated_at DESC LIMIT 10","columns_ref":"statementFields_97959a2","rows":[[5,"langflow","b4000cf2-2032-5a96-a3ec-a84fce506c1d","langflow content",false,{"time":"2026-11-04T17:18:40.413426Z"},{"time":"2026-11-04T17:18:40.413426Z"},"Langflow Agent","A langflow agent for automation",{"text":"null"},null,null,false,false,null,false,null],[7,"langflow","b4000cf2-2032-5a96-a3ec-a84fce506c1d","another langflow content",false,{"time":"2026-11-04T17:18:40.413426Z"},{"time":"2026-11-04T17:18:40.413426Z"},"Another Langflow","Another langflow agent",{"text":"null"},null,null,false,false,null,false,null]]},
{"sql":"SELECT count(*) FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b4000cf2-2032-5a96-a3ec-a84fce506c1d' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = 'b4000cf2-2032-5a96-a3ec-a84fce506c1d' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (at.type = 'agno')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT at.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b4000cf2-2032-5a96-a3ec-a84fce506c1d' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = 'b4000cf2-2032-5a96-a3ec-a84fce506c1d' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (at.type = 'agno') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, at.updated_at DESC LIMIT 10","rows":[[6,"agno","b4000cf2-2032-5a96-a3ec-a84fce506c1d","agno content",false,{"time":"2026-11-04T17:18:40.413426Z"},{"time":"2026-11-04T17:18:40.413426Z"},"Agno Assistant","An agno assistant for help",{"text":"null"},null,null,false,false,null,false,null]],"columns_ref":"statementFields_97959a2"},
{"sql":"SELECT count(*) FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b4000cf2-2032-5a96-a3ec-a84fce506c1d' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = 'b4000cf2-2032-5a96-a3ec-a84fce506c1d' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (LOWER(at.name) LIKE LOWER('%automation%') OR LOWER(at.description) LIKE LOWER('%automation%')) AND (at.type = 'langflow')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT at.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b4000cf2-2032-5a96-a3ec-a84fce506c1d' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = 'b4000cf2-2032-5a96-a3ec-a84fce506c1d' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (LOWER(at.name) LIKE LOWER('%automation%') OR LOWER(at.description) LIKE LOWER('%automation%')) AND (at.type = 'langflow') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, at.updated_at DESC LIMIT 10","rows":[[5,"langflow","b4000cf2-2032-5a96-a3ec-a84fce506c1d","langflow content",false,{"time":"2026-11-04T17:18:40.413426Z"},{"time":"2026-11-04T17:18:40.413426Z"},"Langflow Agent","A langflow agent for automation",{"text":"null"},null,null,false,false,null,false,null]],"columns_ref":"statementFields_97959a2"},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectStatement_7e43f7d"},
{"sql":"SELECT at.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b4000cf2-2032-5a96-a3ec-a84fce506c1d' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = 'b4000cf2-2032-5a96-a3ec-a84fce506c1d' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, at.updated_at DESC LIMIT 2","columns_ref":"statementFields_97959a2","rows":[[5,"langflow","b4000cf2-2032-5a96-a3ec-a84fce506c1d","langflow content",false,{"time":"2026-11-04T17:18:40.413426Z"},{"time":"2026-11-04T17:18:40.413426Z"},"Langflow Agent","A langflow agent for automation",{"text":"null"},null,null,false,false,null,false,null],[6,"agno","b4000cf2-2032-5a96-a3ec-a84fce506c1d","agno content",false,{"time":"2026-11-04T17:18:40.413426Z"},{"time":"2026-11-04T17:18:40.413426Z"},"Agno Assistant","An agno assistant for help",{"text":"null"},null,null,false,false,null,false,null]]},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectStatement_7e43f7d"},
{"sql":"SELECT at.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b4000cf2-2032-5a96-a3ec-a84fce506c1d' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = 'b4000cf2-2032-5a96-a3ec-a84fce506c1d' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, at.updated_at DESC LIMIT 2 OFFSET 2","rows":[[7,"langflow","b4000cf2-2032-5a96-a3ec-a84fce506c1d","another langflow content",false,{"time":"2026-11-04T17:18:40.413426Z"},{"time":"2026-11-04T17:18:40.413426Z"},"Another Langflow","Another langflow agent",{"text":"null"},null,null,false,false,null,false,null]],"columns_ref":"statementFields_97959a2"}
]`,
		},
		"TestAgentTemplateStore_ListByUserUUID_WithPublicTemplates": {
			"default": `[
{"sql":"INSERT INTO \"agent_templates\" (\"id\", \"type\", \"user_uuid\", \"repository_id\", \"name\", \"nickname\", \"description\", \"content\", \"public\", \"is_internal\", \"metadata\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'langflow', 'e6c98c23-1b5f-5057-94a1-0122d534ad14', DEFAULT, 'Private Template', DEFAULT, 'Private template description', 'private template', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"repository_id\", \"nickname\", \"is_internal\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[1,null,null,false,null,{"time":"2026-11-04T17:18:40.328689Z"},{"time":"2026-11-04T17:18:40.328689Z"}]],"columns_ref":"agentTemplatesFields_f75bc59"},
{"sql":"INSERT INTO \"agent_templates\" (\"id\", \"type\", \"user_uuid\", \"repository_id\", \"name\", \"nickname\", \"description\", \"content\", \"public\", \"is_internal\", \"metadata\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'agno', 'e6c98c23-1b5f-5057-94a1-0122d534ad14', DEFAULT, 'Public Template', DEFAULT, 'Public template description', 'public template', TRUE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"repository_id\", \"nickname\", \"is_internal\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[2,null,null,false,null,{"time":"2026-11-04T17:18:40.328689Z"},{"time":"2026-11-04T17:18:40.328689Z"}]],"columns_ref":"agentTemplatesFields_f75bc59"},
{"sql":"INSERT INTO \"agent_templates\" (\"id\", \"type\", \"user_uuid\", \"repository_id\", \"name\", \"nickname\", \"description\", \"content\", \"public\", \"is_internal\", \"metadata\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'code', '47bb978a-d49c-5de6-b56b-f85f01a9da6a', DEFAULT, 'User2 Template', DEFAULT, 'User2 template description', 'user2 template', FALSE, DEFAULT, 'null', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"repository_id\", \"nickname\", \"is_internal\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[3,null,null,false,null,{"time":"2026-11-04T17:18:40.328689Z"},{"time":"2026-11-04T17:18:40.328689Z"}]],"columns_ref":"agentTemplatesFields_f75bc59"},
{"sql":"INSERT INTO \"agent_templates\" (\"id\", \"type\", \"user_uuid\", \"repository_id\", \"name\", \"nickname\", \"description\", \"content\", \"public\", \"is_internal\", \"metadata\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'csgclaw', 'e6c98c23-1b5f-5057-94a1-0122d534ad14', DEFAULT, 'hidden', DEFAULT, DEFAULT, '', FALSE, TRUE, 'null', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"repository_id\", \"nickname\", \"description\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","repository_id","nickname","description","deleted_at","created_at","updated_at"],"rows":[[4,null,null,null,null,{"time":"2026-11-04T17:18:40.328689Z"},{"time":"2026-11-04T17:18:40.328689Z"}]]},
{"sql":"SELECT count(*) FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'e6c98c23-1b5f-5057-94a1-0122d534ad14' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = 'e6c98c23-1b5f-5057-94a1-0122d534ad14' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE))","columns":["count"],"rows":[[2]]},
{"sql":"SELECT at.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'e6c98c23-1b5f-5057-94a1-0122d534ad14' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = 'e6c98c23-1b5f-5057-94a1-0122d534ad14' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, at.updated_at DESC LIMIT 10","columns_ref":"statementFields_97959a2","rows":[[1,"langflow","e6c98c23-1b5f-5057-94a1-0122d534ad14","private template",false,{"time":"2026-11-04T17:18:40.328689Z"},{"time":"2026-11-04T17:18:40.328689Z"},"Private Template","Private template description",{"text":"null"},null,null,false,false,null,false,null],[2,"agno","e6c98c23-1b5f-5057-94a1-0122d534ad14","public template",true,{"time":"2026-11-04T17:18:40.328689Z"},{"time":"2026-11-04T17:18:40.328689Z"},"Public Template","Public template description",{"text":"null"},null,null,false,false,null,false,null]]},
{"sql":"SELECT count(*) FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '47bb978a-d49c-5de6-b56b-f85f01a9da6a' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = '47bb978a-d49c-5de6-b56b-f85f01a9da6a' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE))","columns":["count"],"rows":[[2]]},
{"sql":"SELECT at.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '47bb978a-d49c-5de6-b56b-f85f01a9da6a' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = '47bb978a-d49c-5de6-b56b-f85f01a9da6a' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, at.updated_at DESC LIMIT 10","columns_ref":"statementFields_97959a2","rows":[[2,"agno","e6c98c23-1b5f-5057-94a1-0122d534ad14","public template",true,{"time":"2026-11-04T17:18:40.328689Z"},{"time":"2026-11-04T17:18:40.328689Z"},"Public Template","Public template description",{"text":"null"},null,null,false,false,null,false,null],[3,"code","47bb978a-d49c-5de6-b56b-f85f01a9da6a","user2 template",false,{"time":"2026-11-04T17:18:40.328689Z"},{"time":"2026-11-04T17:18:40.328689Z"},"User2 Template","User2 template description",{"text":"null"},null,null,false,false,null,false,null]]},
{"sql":"SELECT count(*) FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = '' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE))","columns":["count"],"rows":[[1]]},
{"sql":"SELECT at.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = '' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, at.updated_at DESC LIMIT 10","rows":[[2,"agno","e6c98c23-1b5f-5057-94a1-0122d534ad14","public template",true,{"time":"2026-11-04T17:18:40.328689Z"},{"time":"2026-11-04T17:18:40.328689Z"},"Public Template","Public template description",{"text":"null"},null,null,false,false,null,false,null]],"columns_ref":"statementFields_97959a2"}
]`,
		},
		"TestAgentTemplateStore_NotFound": {
			"default": `[
{"sql":"SELECT \"agent_template\".\"id\", \"agent_template\".\"type\", \"agent_template\".\"user_uuid\", \"agent_template\".\"repository_id\", \"agent_template\".\"name\", \"agent_template\".\"nickname\", \"agent_template\".\"description\", \"agent_template\".\"content\", \"agent_template\".\"public\", \"agent_template\".\"is_internal\", \"agent_template\".\"metadata\", \"agent_template\".\"deleted_at\", \"agent_template\".\"created_at\", \"agent_template\".\"updated_at\" FROM \"agent_templates\" AS \"agent_template\" WHERE (id = 99999) AND \"agent_template\".\"deleted_at\" IS NULL","columns_ref":"agentTemplatesFields_667d56b"},
{"sql":"SELECT count(*) FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'non-existent-user' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = 'non-existent-user' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE))","columns":["count"],"rows":[[0]]},
{"sql":"SELECT at.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_templates AS at LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'non-existent-user' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_template' AND pin_pref.entity_id = CAST(at.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_template' AND cur.entity_id = CAST(at.id AS TEXT) WHERE (at.deleted_at IS NULL) AND (at.is_internal = FALSE) AND (at.user_uuid = 'non-existent-user' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, at.updated_at DESC LIMIT 10","columns_ref":"statementFields_97959a2"}
]`,
		},
		"TestAgentTemplateStore_Update_NonExistent": {
			"default": `[
{"sql":"UPDATE \"agent_templates\" AS \"agent_template\" SET \"type\" = 'langflow', \"user_uuid\" = 'fb3cc0eb-9c2a-586e-bfb4-bdf4da02b4e1', \"repository_id\" = NULL, \"name\" = 'Non-existent Template', \"nickname\" = NULL, \"description\" = 'Non-existent template description', \"content\" = 'test content', \"public\" = FALSE, \"is_internal\" = FALSE, \"metadata\" = 'null', \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE (id = 99999) AND \"agent_template\".\"deleted_at\" IS NULL","affected":0}
]`,
		},
	},
})

// TestAgentTemplateRepositoryLinkMigrationRollbackAndForward checks that the down migration
// reverses every schema object created by the up migration, in reverse dependency order.
func TestAgentTemplateRepositoryLinkMigrationRollbackAndForward(t *testing.T) {
	t.Parallel()
	statements := func(direction string) []string {
		content, err := os.ReadFile("migrations/20261115084518_add_agent_template_repository_id." + direction + ".sql")
		require.NoError(t, err)
		var result []string
		for _, statement := range strings.Split(string(content), "--bun:split") {
			if statement = strings.TrimSpace(statement); statement != "" {
				result = append(result, statement)
			}
		}
		return result
	}

	up, down := statements("up"), statements("down")
	require.Equal(t, []string{
		"SET statement_timeout = 0;",
		"ALTER TABLE agent_templates ADD COLUMN repository_id BIGINT REFERENCES repositories(id) ON DELETE CASCADE;",
		"CREATE INDEX idx_agent_templates_repository_id ON agent_templates (repository_id);",
	}, up)
	require.Equal(t, []string{
		"SET statement_timeout = 0;",
		"DROP INDEX IF EXISTS idx_agent_templates_repository_id;",
		"ALTER TABLE agent_templates DROP COLUMN repository_id;",
	}, down)
}

// TestAgentTemplateStore_ListAccessibleRepositoryScope checks the repository access predicates
// applied to both the count and page queries for readable, editable and administered scopes.
func TestAgentTemplateStore_ListAccessibleRepositoryScope(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	columns := []string{"id", "type", "user_uuid", "repository_id", "name", "is_pinned", "recommended", "repository_private", "repository_path"}
	const joinAndBase = "LEFT JOIN repositories AS r ON r.id = at.repository_id AND r.deleted_at IS NULL AND r.repository_type = 'code'"
	const visible = "at.repository_id IS NULL AND (at.user_uuid = 'member' OR (at.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE))"
	const publicRepo = "r.id IS NOT NULL AND r.private = FALSE AND COALESCE(cur.unlisted, false) = FALSE"

	t.Run("no readable repository hides private linked templates", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectQuery(mockSQLPattern("SELECT count(*)", "FROM agent_templates AS at", joinAndBase, "at.is_internal = FALSE", visible, publicRepo, "")).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery(mockSQLPattern("", "FROM agent_templates AS at", joinAndBase, visible, publicRepo, "LIMIT 1", "")).
			WillReturnRows(sqlmock.NewRows(columns))

		items, total, err := database.NewAgentTemplateStoreWithDB(db).ListAccessible(ctx, "member", types.AgentTemplateFilter{}, types.AgentTemplateRepositoryScope{}, 1, 1)
		require.NoError(t, err)
		require.Zero(t, total)
		require.Empty(t, items)
	})

	t.Run("readable repository is included and mapped", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectQuery(mockSQLPattern("SELECT count(*)", visible, publicRepo, "r.id IN (7)", "")).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectQuery(mockSQLPattern("", "COALESCE(r.private, false) AS repository_private", "COALESCE(r.path, '') AS repository_path", visible, publicRepo, "r.id IN (7)", "LIMIT 1", "")).
			WillReturnRows(sqlmock.NewRows(columns).AddRow(5, "csgclaw", "owner", 7, "templateowner/private-template", false, false, true, "templateowner/private-template"))

		scope := types.AgentTemplateRepositoryScope{ReadableIDs: []int64{7}}
		items, total, err := database.NewAgentTemplateStoreWithDB(db).ListAccessible(ctx, "member", types.AgentTemplateFilter{}, scope, 1, 1)
		require.NoError(t, err)
		require.Equal(t, 1, total)
		require.Len(t, items, 1)
		require.Equal(t, int64(5), items[0].ID)
		require.True(t, items[0].RepositoryPrivate)
		require.Equal(t, "templateowner/private-template", items[0].RepositoryPath)
	})

	// Unlisted public templates stay hidden on every repository access path; only
	// private repositories, the creator and repository admins bypass curation.
	for _, tt := range []struct {
		name      string
		scope     types.AgentTemplateRepositoryScope
		predicate string
	}{
		{name: "readable repository hides unlisted public templates", scope: types.AgentTemplateRepositoryScope{ReadableIDs: []int64{7}},
			predicate: "r.id IN (7) AND (r.private = TRUE OR COALESCE(cur.unlisted, false) = FALSE OR at.user_uuid = 'member')"},
		{name: "repository admin still sees unlisted templates", scope: types.AgentTemplateRepositoryScope{ReadableIDs: []int64{7, 8}, AdminIDs: []int64{8}},
			predicate: "r.id IN (7, 8) AND (r.private = TRUE OR COALESCE(cur.unlisted, false) = FALSE OR at.user_uuid = 'member' OR r.id IN (8))"},
		{name: "platform admin hides unlisted public templates", scope: types.AgentTemplateRepositoryScope{IsAdmin: true},
			predicate: "r.id IS NOT NULL AND (r.private = TRUE OR COALESCE(cur.unlisted, false) = FALSE OR at.user_uuid = 'member')"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db, mock := newMockStoreDB(t)
			mock.ExpectQuery(mockSQLPattern("SELECT count(*)", visible, publicRepo, tt.predicate, "")).
				WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
			mock.ExpectQuery(mockSQLPattern("", visible, publicRepo, tt.predicate, "LIMIT 1", "")).
				WillReturnRows(sqlmock.NewRows(columns))

			_, _, err := database.NewAgentTemplateStoreWithDB(db).ListAccessible(ctx, "member", types.AgentTemplateFilter{}, tt.scope, 1, 1)
			require.NoError(t, err)
		})
	}

	editable := true
	editableOnlyOwned := "at.repository_id IS NULL AND at.user_uuid = 'member'"
	t.Run("editable filter excludes repositories without admin access", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectQuery(mockSQLPattern("SELECT count(*)", "r.id IN (7)", editableOnlyOwned, "")).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectQuery(mockSQLPattern("", "r.id IN (7)", editableOnlyOwned, "LIMIT 10", "")).
			WillReturnRows(sqlmock.NewRows(columns))

		scope := types.AgentTemplateRepositoryScope{ReadableIDs: []int64{7}}
		_, total, err := database.NewAgentTemplateStoreWithDB(db).ListAccessible(ctx, "member", types.AgentTemplateFilter{Editable: &editable}, scope, 10, 1)
		require.NoError(t, err)
		require.Zero(t, total)
	})

	t.Run("editable filter includes administered repositories", func(t *testing.T) {
		db, mock := newMockStoreDB(t)
		mock.ExpectQuery(mockSQLPattern("SELECT count(*)", "r.id IN (7)", editableOnlyOwned, "r.id IN (7)", "")).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectQuery(mockSQLPattern("", "r.id IN (7)", editableOnlyOwned, "r.id IN (7)", "LIMIT 10", "")).
			WillReturnRows(sqlmock.NewRows(columns).AddRow(5, "csgclaw", "owner", 7, "templateowner/private-template", false, false, true, "templateowner/private-template"))

		scope := types.AgentTemplateRepositoryScope{ReadableIDs: []int64{7}, AdminIDs: []int64{7}}
		items, total, err := database.NewAgentTemplateStoreWithDB(db).ListAccessible(ctx, "member", types.AgentTemplateFilter{Editable: &editable}, scope, 10, 1)
		require.NoError(t, err)
		require.Equal(t, 1, total)
		require.Len(t, items, 1)
	})
}
