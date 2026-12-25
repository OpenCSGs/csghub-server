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

func TestAgentKnowledgeBaseStore_CRUD(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesAgentKnowledgeBase)

	ctx := context.TODO()

	store := database.NewAgentKnowledgeBaseStoreWithRebacTupleJobClient(db, fixtureOptions.jobs(db))

	// Test Create
	userUUID := fixtureUUID().String()
	kb := &database.AgentKnowledgeBase{
		UserUUID:      userUUID,
		NsUUID:        userUUID,
		NamespaceType: database.UserNamespace,
		Name:          "Test Knowledge Base",
		Description:   "Test knowledge base description",
		ContentID:     fixtureUUID().String(),
		Public:        false,
		Metadata:      map[string]any{"key": "value"},
	}

	createdKB, err := store.Create(ctx, kb)
	require.NoError(t, err)
	require.NotZero(t, createdKB.ID)
	require.Equal(t, kb.UserUUID, createdKB.UserUUID)
	require.Equal(t, kb.NsUUID, createdKB.NsUUID)
	require.Equal(t, database.UserNamespace, createdKB.NamespaceType)
	require.Equal(t, types.AgentKnowledgeBaseTypeLangflow, createdKB.Type)
	require.Equal(t, kb.Name, createdKB.Name)
	require.Equal(t, kb.Description, createdKB.Description)
	require.Equal(t, kb.ContentID, createdKB.ContentID)
	require.Equal(t, kb.Public, createdKB.Public)
	require.Equal(t, kb.Metadata, createdKB.Metadata)
	// Update the original kb with the created one for further tests
	*kb = *createdKB

	// Test FindByID
	foundKB, err := store.FindByID(ctx, kb.ID)
	require.NoError(t, err)
	require.Equal(t, kb.ID, foundKB.ID)
	require.Equal(t, kb.UserUUID, foundKB.UserUUID)
	require.Equal(t, kb.NsUUID, foundKB.NsUUID)
	require.Equal(t, database.UserNamespace, foundKB.NamespaceType)
	require.Equal(t, types.AgentKnowledgeBaseTypeLangflow, foundKB.Type)
	require.Equal(t, kb.Name, foundKB.Name)
	require.Equal(t, kb.Description, foundKB.Description)
	require.Equal(t, kb.ContentID, foundKB.ContentID)
	require.Equal(t, kb.Public, foundKB.Public)
	require.Equal(t, kb.Metadata, foundKB.Metadata)

	// Test FindByContentID
	foundKBByContentID, err := store.FindByContentID(ctx, kb.ContentID)
	require.NoError(t, err)
	require.Equal(t, kb.ID, foundKBByContentID.ID)
	require.Equal(t, kb.ContentID, foundKBByContentID.ContentID)

	// Test Update
	kb.Name = "Updated Knowledge Base Name"
	kb.Description = "Updated knowledge base description"
	kb.Public = true
	kb.Metadata = map[string]any{"updated_key": "updated_value"}
	err = store.Update(ctx, kb, &kb.Public)
	require.NoError(t, err)

	// Verify update
	updatedKB, err := store.FindByID(ctx, kb.ID)
	require.NoError(t, err)
	require.Equal(t, "Updated Knowledge Base Name", updatedKB.Name)
	require.Equal(t, "Updated knowledge base description", updatedKB.Description)
	require.True(t, updatedKB.Public)
	require.Equal(t, map[string]any{"updated_key": "updated_value"}, updatedKB.Metadata)

	// Test Delete
	err = store.Delete(ctx, kb.ID)
	require.NoError(t, err)

	// Verify deletion
	_, err = store.FindByID(ctx, kb.ID)
	require.Error(t, err)
}

func TestAgentKnowledgeBaseStore_List_WithPublicAndPrivate(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesAgentKnowledgeBase)

	ctx := context.TODO()

	store := database.NewAgentKnowledgeBaseStoreWithRebacTupleJobClient(db, fixtureOptions.jobs(db))

	userUUID1 := fixtureUUID().String()
	userUUID2 := fixtureUUID().String()

	// Create private knowledge base for user1
	privateKB := &database.AgentKnowledgeBase{
		NsUUID:      userUUID1,
		Name:        "Private Knowledge Base",
		Description: "Private knowledge base description",
		ContentID:   fixtureUUID().String(),
		Public:      false,
	}
	_, err := store.Create(ctx, privateKB)
	require.NoError(t, err)

	// Create public knowledge base for user1
	publicKB := &database.AgentKnowledgeBase{
		NsUUID:      userUUID1,
		Name:        "Public Knowledge Base",
		Description: "Public knowledge base description",
		ContentID:   fixtureUUID().String(),
		Public:      true,
	}
	_, err = store.Create(ctx, publicKB)
	require.NoError(t, err)

	// Create private knowledge base for user2
	user2KB := &database.AgentKnowledgeBase{
		NsUUID:      userUUID2,
		Name:        "User2 Knowledge Base",
		Description: "User2 knowledge base description",
		ContentID:   fixtureUUID().String(),
		Public:      false,
	}
	_, err = store.Create(ctx, user2KB)
	require.NoError(t, err)

	// Test List for user1 - should return both private and public knowledge bases from user1
	knowledgeBases, total, err := store.List(ctx, types.AgentKnowledgeBaseFilter{NsUUID: userUUID1}, 10, 1)
	require.NoError(t, err)
	require.Len(t, knowledgeBases, 2)
	require.Equal(t, 2, total)

	// Test List for user2 - should return public knowledge base from user1 and private knowledge base from user2
	knowledgeBases, total, err = store.List(ctx, types.AgentKnowledgeBaseFilter{NsUUID: userUUID2}, 10, 1)
	require.NoError(t, err)
	require.Len(t, knowledgeBases, 2) // public KB from user1 + private KB from user2
	require.Equal(t, 2, total)
}

func TestAgentKnowledgeBaseStore_NotFound(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentKnowledgeBase)
	ctx := context.TODO()

	store := database.NewAgentKnowledgeBaseStoreWithDB(db)

	// Test FindByID with non-existent ID
	_, err := store.FindByID(ctx, 99999)
	require.Error(t, err)

	// Test FindByContentID with non-existent content ID
	_, err = store.FindByContentID(ctx, "non-existent-content-id")
	require.Error(t, err)

	// Test List with non-existent user
	knowledgeBases, total, err := store.List(ctx, types.AgentKnowledgeBaseFilter{NsUUID: "non-existent-user"}, 10, 1)
	require.NoError(t, err)
	require.Len(t, knowledgeBases, 0)
	require.Equal(t, 0, total)
}

func TestAgentKnowledgeBaseStore_Update_NonExistent(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesAgentKnowledgeBase)

	ctx := context.TODO()

	store := database.NewAgentKnowledgeBaseStoreWithRebacTupleJobClient(db, fixtureOptions.jobs(db))

	// Test Update with non-existent knowledge base
	nonExistentKB := &database.AgentKnowledgeBase{
		ID:          99999,
		NsUUID:      fixtureUUID().String(),
		Name:        "Non-existent Knowledge Base",
		Description: "Non-existent knowledge base description",
		ContentID:   fixtureUUID().String(),
		Public:      false,
	}

	err := store.Update(ctx, nonExistentKB, nil)
	require.Error(t, err)
}

func TestAgentKnowledgeBaseStore_Delete_NonExistent(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesAgentKnowledgeBase)

	ctx := context.TODO()

	store := database.NewAgentKnowledgeBaseStoreWithRebacTupleJobClient(db, fixtureOptions.jobs(db))

	// Test Delete with non-existent ID
	err := store.Delete(ctx, 99999)
	require.Error(t, err)
}

func TestAgentKnowledgeBaseStore_List_WithFilters(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesAgentKnowledgeBase)

	ctx := context.TODO()

	store := database.NewAgentKnowledgeBaseStoreWithRebacTupleJobClient(db, fixtureOptions.jobs(db))

	userUUID := fixtureUUID().String()

	// Create knowledge bases with different names
	kb1 := &database.AgentKnowledgeBase{
		NsUUID:      userUUID,
		Name:        "Python Knowledge Base",
		Description: "A knowledge base for Python programming",
		ContentID:   fixtureUUID().String(),
		Public:      false,
	}
	_, err := store.Create(ctx, kb1)
	require.NoError(t, err)

	kb2 := &database.AgentKnowledgeBase{
		NsUUID:      userUUID,
		Name:        "Go Knowledge Base",
		Description: "A knowledge base for Go programming",
		ContentID:   fixtureUUID().String(),
		Public:      true,
		Type:        types.AgentKnowledgeBaseTypeLLMWiki,
	}
	_, err = store.Create(ctx, kb2)
	require.NoError(t, err)

	kb3 := &database.AgentKnowledgeBase{
		NsUUID:      userUUID,
		Name:        "Another Python KB",
		Description: "Another Python knowledge base",
		ContentID:   fixtureUUID().String(),
		Public:      false,
	}
	_, err = store.Create(ctx, kb3)
	require.NoError(t, err)

	// ReBAC object IDs replace the legacy namespace/public visibility predicate.
	knowledgeBases, total, err := store.List(ctx, types.AgentKnowledgeBaseFilter{
		NsUUID:        fixtureUUID().String(),
		AuthorizedIDs: []int64{kb2.ID},
	}, 10, 1)
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, knowledgeBases, 1)
	require.Equal(t, kb2.ID, knowledgeBases[0].ID)

	knowledgeBases, total, err = store.List(ctx, types.AgentKnowledgeBaseFilter{
		NsUUID:        userUUID,
		AuthorizedIDs: []int64{},
	}, 10, 1)
	require.NoError(t, err)
	require.Zero(t, total)
	require.Empty(t, knowledgeBases)

	// Test search filter
	publicTrue := true
	knowledgeBases, total, err = store.List(ctx, types.AgentKnowledgeBaseFilter{
		NsUUID: userUUID,
		Search: "Python",
	}, 10, 1)
	require.NoError(t, err)
	require.Len(t, knowledgeBases, 2) // Should find both Python knowledge bases
	require.Equal(t, 2, total)

	// Test search filter also matches description when the term is not in the name
	knowledgeBases, total, err = store.List(ctx, types.AgentKnowledgeBaseFilter{
		NsUUID: userUUID,
		Search: "programming",
	}, 10, 1)
	require.NoError(t, err)
	require.Len(t, knowledgeBases, 2) // "programming" only appears in the descriptions of kb1 and kb2
	require.Equal(t, 2, total)

	// Test public filter
	knowledgeBases, total, err = store.List(ctx, types.AgentKnowledgeBaseFilter{
		NsUUID: userUUID,
		Public: &publicTrue,
	}, 10, 1)
	require.NoError(t, err)
	require.Len(t, knowledgeBases, 1) // Should find only the public knowledge base
	require.Equal(t, 1, total)

	// Test type filter
	knowledgeBases, total, err = store.List(ctx, types.AgentKnowledgeBaseFilter{
		NsUUID: userUUID,
		Type:   types.AgentKnowledgeBaseTypeLLMWiki,
	}, 10, 1)
	require.NoError(t, err)
	require.Len(t, knowledgeBases, 1)
	require.Equal(t, types.AgentKnowledgeBaseTypeLLMWiki, knowledgeBases[0].Type)
	require.Equal(t, 1, total)

	// Test editable filter (true = owned by user)
	editableTrue := true
	knowledgeBases, total, err = store.List(ctx, types.AgentKnowledgeBaseFilter{
		NsUUID:   userUUID,
		Editable: &editableTrue,
	}, 10, 1)
	require.NoError(t, err)
	require.Len(t, knowledgeBases, 3) // Should find all knowledge bases owned by user
	require.Equal(t, 3, total)

	// Test editable filter (false = not owned by user)
	editableFalse := false
	knowledgeBases, total, err = store.List(ctx, types.AgentKnowledgeBaseFilter{
		NsUUID:   userUUID,
		Editable: &editableFalse,
	}, 10, 1)
	require.NoError(t, err)
	require.Len(t, knowledgeBases, 0) // Should find no knowledge bases not owned by user
	require.Equal(t, 0, total)

	// Test combined filters
	knowledgeBases, total, err = store.List(ctx, types.AgentKnowledgeBaseFilter{
		NsUUID: userUUID,
		Search: "Go",
		Public: &publicTrue,
	}, 10, 1)
	require.NoError(t, err)
	require.Len(t, knowledgeBases, 1) // Should find only "Go Knowledge Base" (public and name contains "Go")
	require.Equal(t, 1, total)

	// Test pagination
	knowledgeBases, total, err = store.List(ctx, types.AgentKnowledgeBaseFilter{
		NsUUID: userUUID,
	}, 2, 1)
	require.NoError(t, err)
	require.Len(t, knowledgeBases, 2) // Should return only 2 knowledge bases due to limit
	require.Equal(t, 3, total)        // But total should be 3

	// Test second page
	knowledgeBases, total, err = store.List(ctx, types.AgentKnowledgeBaseFilter{
		NsUUID: userUUID,
	}, 2, 2)
	require.NoError(t, err)
	require.Len(t, knowledgeBases, 1) // Should return 1 knowledge base on second page
	require.Equal(t, 3, total)        // Total should still be 3
}

func TestAgentKnowledgeBaseStore_Create_WithEmptyDescription(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesAgentKnowledgeBase)

	ctx := context.TODO()

	store := database.NewAgentKnowledgeBaseStoreWithRebacTupleJobClient(db, fixtureOptions.jobs(db))

	userUUID := fixtureUUID().String()
	kb := &database.AgentKnowledgeBase{
		NsUUID:    userUUID,
		Name:      "Knowledge Base Without Description",
		ContentID: fixtureUUID().String(),
		Public:    false,
	}

	createdKB, err := store.Create(ctx, kb)
	require.NoError(t, err)
	require.NotZero(t, createdKB.ID)
	require.Empty(t, createdKB.Description)
}

func TestAgentKnowledgeBaseStore_Create_WithEmptyMetadata(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesAgentKnowledgeBase)

	ctx := context.TODO()

	store := database.NewAgentKnowledgeBaseStoreWithRebacTupleJobClient(db, fixtureOptions.jobs(db))

	userUUID := fixtureUUID().String()
	kb := &database.AgentKnowledgeBase{
		NsUUID:      userUUID,
		Name:        "Knowledge Base Without Metadata",
		Description: "Test description",
		ContentID:   fixtureUUID().String(),
		Public:      false,
	}

	createdKB, err := store.Create(ctx, kb)
	require.NoError(t, err)
	require.NotZero(t, createdKB.ID)
	require.Nil(t, createdKB.Metadata)
}

func TestAgentKnowledgeBaseStore_List_OrderByUpdatedAt(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesAgentKnowledgeBase)

	ctx := context.TODO()

	store := database.NewAgentKnowledgeBaseStoreWithRebacTupleJobClient(db, fixtureOptions.jobs(db))

	userUUID := fixtureUUID().String()

	// Create knowledge bases
	kb1 := &database.AgentKnowledgeBase{
		NsUUID:      userUUID,
		Name:        "First Knowledge Base",
		Description: "First description",
		ContentID:   fixtureUUID().String(),
		Public:      false,
	}
	createdKB1, err := store.Create(ctx, kb1)
	require.NoError(t, err)

	kb2 := &database.AgentKnowledgeBase{
		NsUUID:      userUUID,
		Name:        "Second Knowledge Base",
		Description: "Second description",
		ContentID:   fixtureUUID().String(),
		Public:      false,
	}
	createdKB2, err := store.Create(ctx, kb2)
	require.NoError(t, err)
	baseTime := time.Now().UTC().Add(-time.Hour)
	_, err = db.BunDB.ExecContext(ctx, "UPDATE agent_knowledge_bases SET updated_at = ? WHERE id = ?", baseTime, createdKB2.ID)
	require.NoError(t, err)

	// Update first knowledge base and give it a later timestamp.
	createdKB1.Name = "Updated First Knowledge Base"
	err = store.Update(ctx, createdKB1, nil)
	require.NoError(t, err)
	_, err = db.BunDB.ExecContext(ctx, "UPDATE agent_knowledge_bases SET updated_at = ? WHERE id = ?", baseTime.Add(time.Minute), createdKB1.ID)
	require.NoError(t, err)

	// List should return in order of updated_at DESC (most recently updated first)
	knowledgeBases, total, err := store.List(ctx, types.AgentKnowledgeBaseFilter{
		NsUUID: userUUID,
	}, 10, 1)
	require.NoError(t, err)
	require.Len(t, knowledgeBases, 2)
	require.Equal(t, 2, total)
	// First item should be the most recently updated (kb1)
	require.Equal(t, createdKB1.ID, knowledgeBases[0].ID)
	require.Equal(t, "Updated First Knowledge Base", knowledgeBases[0].Name)
	// Second item should be kb2
	require.Equal(t, createdKB2.ID, knowledgeBases[1].ID)
	require.Equal(t, "Second Knowledge Base", knowledgeBases[1].Name)
}

func TestAgentKnowledgeBaseStore_ExistsByContentID(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesAgentKnowledgeBase)

	ctx := context.TODO()

	store := database.NewAgentKnowledgeBaseStoreWithRebacTupleJobClient(db, fixtureOptions.jobs(db))

	userUUID := fixtureUUID().String()
	contentID := fixtureUUID().String()

	// Test case 1: Knowledge base does not exist
	exists, err := store.ExistsByContentID(ctx, contentID)
	require.NoError(t, err)
	require.False(t, exists)

	// Test case 2: Create a knowledge base and verify it exists
	kb := &database.AgentKnowledgeBase{
		NsUUID:      userUUID,
		Name:        "Test Knowledge Base",
		Description: "Test description",
		ContentID:   contentID,
		Public:      false,
	}

	createdKB, err := store.Create(ctx, kb)
	require.NoError(t, err)
	require.NotZero(t, createdKB.ID)

	// Verify the knowledge base exists
	exists, err = store.ExistsByContentID(ctx, contentID)
	require.NoError(t, err)
	require.True(t, exists)

	// Test case 3: Different content ID
	exists, err = store.ExistsByContentID(ctx, fixtureUUID().String())
	require.NoError(t, err)
	require.False(t, exists)

	// Test case 4: Verify it still exists after update
	createdKB.Name = "Updated Name"
	err = store.Update(ctx, createdKB, nil)
	require.NoError(t, err)

	exists, err = store.ExistsByContentID(ctx, contentID)
	require.NoError(t, err)
	require.True(t, exists)

	// Test case 5: Verify it doesn't exist after deletion
	err = store.Delete(ctx, createdKB.ID)
	require.NoError(t, err)

	exists, err = store.ExistsByContentID(ctx, contentID)
	require.NoError(t, err)
	require.False(t, exists)
}

func TestAgentKnowledgeBaseStore_ExistsByContentID_MultipleKnowledgeBases(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesAgentKnowledgeBase)

	ctx := context.TODO()

	store := database.NewAgentKnowledgeBaseStoreWithRebacTupleJobClient(db, fixtureOptions.jobs(db))

	userUUID := fixtureUUID().String()

	// Create multiple knowledge bases with different content IDs
	knowledgeBases := []*database.AgentKnowledgeBase{
		{
			NsUUID:      userUUID,
			Name:        "Knowledge Base 1",
			Description: "Description 1",
			ContentID:   fixtureUUID().String(),
			Public:      false,
		},
		{
			NsUUID:      userUUID,
			Name:        "Knowledge Base 2",
			Description: "Description 2",
			ContentID:   fixtureUUID().String(),
			Public:      true,
		},
		{
			NsUUID:      fixtureUUID().String(),
			Name:        "Knowledge Base 3",
			Description: "Description 3",
			ContentID:   fixtureUUID().String(),
			Public:      false,
		},
	}

	// Create all knowledge bases
	for _, kb := range knowledgeBases {
		_, err := store.Create(ctx, kb)
		require.NoError(t, err)
	}

	// Test each knowledge base exists
	for _, kb := range knowledgeBases {
		exists, err := store.ExistsByContentID(ctx, kb.ContentID)
		require.NoError(t, err)
		require.True(t, exists, "Knowledge base with content_id %s should exist", kb.ContentID)
	}

	// Test non-existent content ID
	exists, err := store.ExistsByContentID(ctx, fixtureUUID().String())
	require.NoError(t, err)
	require.False(t, exists, "Non-existent knowledge base should not exist")
}

func TestAgentKnowledgeBaseStore_List_WithPinned(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesAgentKnowledgeBase)

	ctx := context.TODO()

	store := database.NewAgentKnowledgeBaseStoreWithRebacTupleJobClient(db, fixtureOptions.jobs(db))
	preferenceStore := database.NewAgentUserPreferenceStoreWithDB(db)

	userUUID := fixtureUUID().String()

	// Create knowledge bases
	kb1 := &database.AgentKnowledgeBase{
		NsUUID:      userUUID,
		Name:        "First Knowledge Base",
		Description: "First description",
		ContentID:   fixtureUUID().String(),
		Public:      false,
	}
	createdKB1, err := store.Create(ctx, kb1)
	require.NoError(t, err)

	kb2 := &database.AgentKnowledgeBase{
		NsUUID:      userUUID,
		Name:        "Second Knowledge Base",
		Description: "Second description",
		ContentID:   fixtureUUID().String(),
		Public:      false,
	}
	createdKB2, err := store.Create(ctx, kb2)
	require.NoError(t, err)

	// Pin kb2
	pinPreference := &database.AgentUserPreference{
		UserUUID:   userUUID,
		EntityType: types.AgentUserPreferenceEntityTypeAgentKnowledgeBase,
		EntityID:   fmt.Sprintf("%d", createdKB2.ID),
		Action:     types.AgentUserPreferenceActionPin,
	}
	err = preferenceStore.Create(ctx, pinPreference)
	require.NoError(t, err)

	// List knowledge bases - pinned should appear first
	knowledgeBases, total, err := store.List(ctx, types.AgentKnowledgeBaseFilter{
		NsUUID: userUUID,
	}, 10, 1)
	require.NoError(t, err)
	require.Equal(t, 2, total)
	require.Len(t, knowledgeBases, 2)

	// Find the pinned knowledge base
	var pinnedKB *database.AgentKnowledgeBase
	for i := range knowledgeBases {
		if knowledgeBases[i].ID == createdKB2.ID {
			pinnedKB = &knowledgeBases[i]
			break
		}
	}
	require.NotNil(t, pinnedKB, "Pinned knowledge base should be found")
	require.True(t, pinnedKB.IsPinned, "Knowledge base should be marked as pinned")
	require.NotNil(t, pinnedKB.PinnedAt, "PinnedAt should be set")

	// The pinned knowledge base should be first in the list
	require.Equal(t, createdKB2.ID, knowledgeBases[0].ID, "Pinned knowledge base should be first")
	require.True(t, knowledgeBases[0].IsPinned, "First knowledge base should be pinned")

	// Verify both knowledge bases are in the list
	foundKB1 := false
	foundKB2 := false
	for _, kb := range knowledgeBases {
		if kb.ID == createdKB1.ID {
			foundKB1 = true
			require.False(t, kb.IsPinned, "KB1 should not be pinned")
		}
		if kb.ID == createdKB2.ID {
			foundKB2 = true
			require.True(t, kb.IsPinned, "KB2 should be pinned")
		}
	}
	require.True(t, foundKB1, "KB1 should be in the list")
	require.True(t, foundKB2, "KB2 should be in the list")
}

func TestAgentKnowledgeBaseStore_List_OrderByPinnedTypeAndUpdatedAt(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesAgentKnowledgeBase)

	ctx := context.TODO()

	store := database.NewAgentKnowledgeBaseStoreWithRebacTupleJobClient(db, fixtureOptions.jobs(db))
	preferenceStore := database.NewAgentUserPreferenceStoreWithDB(db)
	userUUID := fixtureUUID().String()
	baseTime := time.Now().UTC().Add(-time.Hour)

	createKnowledgeBase := func(name string, kbType types.AgentKnowledgeBaseType, updatedAt time.Time) *database.AgentKnowledgeBase {
		t.Helper()
		kb, err := store.Create(ctx, &database.AgentKnowledgeBase{
			NsUUID:    userUUID,
			Type:      kbType,
			Name:      name,
			ContentID: fixtureUUID().String(),
		})
		require.NoError(t, err)
		_, err = db.BunDB.ExecContext(ctx, "UPDATE agent_knowledge_bases SET updated_at = ? WHERE id = ?", updatedAt, kb.ID)
		require.NoError(t, err)
		return kb
	}
	pinKnowledgeBase := func(kb *database.AgentKnowledgeBase) {
		t.Helper()
		err := preferenceStore.Create(ctx, &database.AgentUserPreference{
			UserUUID:   userUUID,
			EntityType: types.AgentUserPreferenceEntityTypeAgentKnowledgeBase,
			EntityID:   fmt.Sprintf("%d", kb.ID),
			Action:     types.AgentUserPreferenceActionPin,
		})
		require.NoError(t, err)
	}

	pinnedLLMWiki := createKnowledgeBase("Pinned LLM-Wiki", types.AgentKnowledgeBaseTypeLLMWiki, baseTime)
	pinnedLangflow := createKnowledgeBase("Pinned Langflow", types.AgentKnowledgeBaseTypeLangflow, baseTime.Add(50*time.Minute))
	newerLLMWiki := createKnowledgeBase("Newer LLM-Wiki", types.AgentKnowledgeBaseTypeLLMWiki, baseTime.Add(40*time.Minute))
	olderLLMWiki := createKnowledgeBase("Older LLM-Wiki", types.AgentKnowledgeBaseTypeLLMWiki, baseTime.Add(10*time.Minute))
	langflow := createKnowledgeBase("Langflow", types.AgentKnowledgeBaseTypeLangflow, baseTime.Add(30*time.Minute))
	unknown := createKnowledgeBase("Unknown", types.AgentKnowledgeBaseType("future"), baseTime.Add(55*time.Minute))

	// Pin LLM-Wiki first so pin time cannot accidentally produce the expected type order.
	pinKnowledgeBase(pinnedLLMWiki)
	pinKnowledgeBase(pinnedLangflow)

	expectedPages := [][]int64{
		{pinnedLLMWiki.ID, pinnedLangflow.ID},
		{newerLLMWiki.ID, olderLLMWiki.ID},
		{langflow.ID, unknown.ID},
	}
	for page, expectedIDs := range expectedPages {
		knowledgeBases, total, err := store.List(ctx, types.AgentKnowledgeBaseFilter{NsUUID: userUUID}, 2, page+1)
		require.NoError(t, err)
		require.Equal(t, 6, total)
		require.Len(t, knowledgeBases, 2)
		require.Equal(t, expectedIDs, []int64{knowledgeBases[0].ID, knowledgeBases[1].ID})
	}
}

func TestAgentKnowledgeBaseStore_Exists(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	fixtureOptions := storeFixtureOptions{nextUUID: fixtureUUID, tupleJobs: &sqlFixtureTupleJobs{}}
	db := newFixtureStoreDB(t, sqlFixturesAgentKnowledgeBase)

	ctx := context.TODO()

	store := database.NewAgentKnowledgeBaseStoreWithRebacTupleJobClient(db, fixtureOptions.jobs(db))

	userUUID1 := fixtureUUID().String()
	userUUID2 := fixtureUUID().String()

	// Test case 1: Knowledge base does not exist
	exists, err := store.Exists(ctx, userUUID1, "NonExistent KB")
	require.NoError(t, err)
	require.False(t, exists)

	// Test case 2: Create a knowledge base and verify it exists
	kb := &database.AgentKnowledgeBase{
		NsUUID:      userUUID1,
		Name:        "Test Knowledge Base",
		Description: "Test description",
		ContentID:   fixtureUUID().String(),
		Public:      false,
	}

	createdKB, err := store.Create(ctx, kb)
	require.NoError(t, err)
	require.NotZero(t, createdKB.ID)

	// Verify the knowledge base exists for the same user
	exists, err = store.Exists(ctx, userUUID1, "Test Knowledge Base")
	require.NoError(t, err)
	require.True(t, exists)

	// Test case 3: Different user with same name (should not exist for user2)
	exists, err = store.Exists(ctx, userUUID2, "Test Knowledge Base")
	require.NoError(t, err)
	require.False(t, exists)

	// Test case 4: Case sensitivity test
	exists, err = store.Exists(ctx, userUUID1, "test knowledge base")
	require.NoError(t, err)
	require.False(t, exists, "Name check should be case sensitive")

	// Test case 5: Verify it still exists after update
	createdKB.Name = "Updated Name"
	err = store.Update(ctx, createdKB, nil)
	require.NoError(t, err)

	exists, err = store.Exists(ctx, userUUID1, "Updated Name")
	require.NoError(t, err)
	require.True(t, exists)

	// Old name should not exist
	exists, err = store.Exists(ctx, userUUID1, "Test Knowledge Base")
	require.NoError(t, err)
	require.False(t, exists)

	// Test case 6: Verify it doesn't exist after deletion
	err = store.Delete(ctx, createdKB.ID)
	require.NoError(t, err)

	exists, err = store.Exists(ctx, userUUID1, "Updated Name")
	require.NoError(t, err)
	require.False(t, exists)
}

// sqlFixturesAgentKnowledgeBase shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAgentKnowledgeBase = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectAgentKnowledgeBases_d024898":  `SELECT "agent_knowledge_base"."id", "agent_knowledge_base"."user_uuid", "agent_knowledge_base"."ns_uuid", "agent_knowledge_base"."namespace_type", "agent_knowledge_base"."type", "agent_knowledge_base"."name", "agent_knowledge_base"."description", "agent_knowledge_base"."content_id", "agent_knowledge_base"."public", "agent_knowledge_base"."metadata", "agent_knowledge_base"."created_at", "agent_knowledge_base"."updated_at", "user"."id" AS "user__id", "user"."git_id" AS "user__git_id", "user"."name" AS "user__name", "user"."username" AS "user__username", "user"."email" AS "user__email", "user"."password" AS "user__password", "user"."namespace_id" AS "user__namespace_id", "user"."uuid" AS "user__uuid", "user"."account_status" AS "user__account_status", "user"."status_id" AS "user__status_id", "user"."reg_provider" AS "user__reg_provider", "user"."gender" AS "user__gender", "user"."role_mask" AS "user__role_mask", "user"."phone" AS "user__phone", "user"."phone_area" AS "user__phone_area", "user"."phone_verified" AS "user__phone_verified", "user"."email_verified" AS "user__email_verified", "user"."last_login_at" AS "user__last_login_at", "user"."avatar" AS "user__avatar", "user"."company_verified" AS "user__company_verified", "user"."password_hash" AS "user__password_hash", "user"."homepage" AS "user__homepage", "user"."bio" AS "user__bio", "user"."can_change_user_name" AS "user__can_change_user_name", "user"."verify_status" AS "user__verify_status", "user"."labels" AS "user__labels", "user"."deleted_at" AS "user__deleted_at", "user"."login_frozen" AS "user__login_frozen", "user"."retain_data" AS "user__retain_data", "user"."created_at" AS "user__created_at", "user"."updated_at" AS "user__updated_at" FROM "agent_knowledge_bases" AS "agent_knowledge_base" LEFT JOIN "users" AS "user" ON ("user"."uuid" = "agent_knowledge_base"."user_uuid") AND "user"."deleted_at" IS NULL WHERE (agent_knowledge_base.id = 99999)`,
		"selectAgentKnowledgeBases_27f9775":  `SELECT "agent_knowledge_base"."id", "agent_knowledge_base"."user_uuid", "agent_knowledge_base"."ns_uuid", "agent_knowledge_base"."namespace_type", "agent_knowledge_base"."type", "agent_knowledge_base"."name", "agent_knowledge_base"."description", "agent_knowledge_base"."content_id", "agent_knowledge_base"."public", "agent_knowledge_base"."metadata", "agent_knowledge_base"."created_at", "agent_knowledge_base"."updated_at", "user"."id" AS "user__id", "user"."git_id" AS "user__git_id", "user"."name" AS "user__name", "user"."username" AS "user__username", "user"."email" AS "user__email", "user"."password" AS "user__password", "user"."namespace_id" AS "user__namespace_id", "user"."uuid" AS "user__uuid", "user"."account_status" AS "user__account_status", "user"."status_id" AS "user__status_id", "user"."reg_provider" AS "user__reg_provider", "user"."gender" AS "user__gender", "user"."role_mask" AS "user__role_mask", "user"."phone" AS "user__phone", "user"."phone_area" AS "user__phone_area", "user"."phone_verified" AS "user__phone_verified", "user"."email_verified" AS "user__email_verified", "user"."last_login_at" AS "user__last_login_at", "user"."avatar" AS "user__avatar", "user"."company_verified" AS "user__company_verified", "user"."password_hash" AS "user__password_hash", "user"."homepage" AS "user__homepage", "user"."bio" AS "user__bio", "user"."can_change_user_name" AS "user__can_change_user_name", "user"."verify_status" AS "user__verify_status", "user"."labels" AS "user__labels", "user"."deleted_at" AS "user__deleted_at", "user"."login_frozen" AS "user__login_frozen", "user"."retain_data" AS "user__retain_data", "user"."created_at" AS "user__created_at", "user"."updated_at" AS "user__updated_at" FROM "agent_knowledge_bases" AS "agent_knowledge_base" LEFT JOIN "users" AS "user" ON ("user"."uuid" = "agent_knowledge_base"."user_uuid") AND "user"."deleted_at" IS NULL WHERE (agent_knowledge_base.content_id = 'non-existent-content-id')`,
		"selectStatement_6b6879d":            `SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'non-existent-user' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'non-existent-user' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = 'non-existent-user' OR COALESCE(cur.unlisted, false) = false)`,
		"selectStatement_ee10b5b":            `SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'non-existent-user' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'non-existent-user' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = 'non-existent-user' OR COALESCE(cur.unlisted, false) = false) ORDER BY (pin_pref.id IS NOT NULL) DESC, recommended DESC, cur.weight DESC NULLS LAST, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10`,
		"selectAgentKnowledgeBases_ac5245f":  `SELECT "agent_knowledge_base"."id", "agent_knowledge_base"."user_uuid", "agent_knowledge_base"."ns_uuid", "agent_knowledge_base"."namespace_type", "agent_knowledge_base"."type", "agent_knowledge_base"."name", "agent_knowledge_base"."description", "agent_knowledge_base"."content_id", "agent_knowledge_base"."public", "agent_knowledge_base"."metadata", "agent_knowledge_base"."created_at", "agent_knowledge_base"."updated_at", "user"."id" AS "user__id", "user"."git_id" AS "user__git_id", "user"."name" AS "user__name", "user"."username" AS "user__username", "user"."email" AS "user__email", "user"."password" AS "user__password", "user"."namespace_id" AS "user__namespace_id", "user"."uuid" AS "user__uuid", "user"."account_status" AS "user__account_status", "user"."status_id" AS "user__status_id", "user"."reg_provider" AS "user__reg_provider", "user"."gender" AS "user__gender", "user"."role_mask" AS "user__role_mask", "user"."phone" AS "user__phone", "user"."phone_area" AS "user__phone_area", "user"."phone_verified" AS "user__phone_verified", "user"."email_verified" AS "user__email_verified", "user"."last_login_at" AS "user__last_login_at", "user"."avatar" AS "user__avatar", "user"."company_verified" AS "user__company_verified", "user"."password_hash" AS "user__password_hash", "user"."homepage" AS "user__homepage", "user"."bio" AS "user__bio", "user"."can_change_user_name" AS "user__can_change_user_name", "user"."verify_status" AS "user__verify_status", "user"."labels" AS "user__labels", "user"."deleted_at" AS "user__deleted_at", "user"."login_frozen" AS "user__login_frozen", "user"."retain_data" AS "user__retain_data", "user"."created_at" AS "user__created_at", "user"."updated_at" AS "user__updated_at" FROM "agent_knowledge_bases" AS "agent_knowledge_base" LEFT JOIN "users" AS "user" ON ("user"."uuid" = "agent_knowledge_base"."user_uuid") AND "user"."deleted_at" IS NULL WHERE (agent_knowledge_base.id = 1)`,
		"selectAgentKnowledgeBases_37f8d42":  `SELECT EXISTS (SELECT "agent_knowledge_base"."id", "agent_knowledge_base"."user_uuid", "agent_knowledge_base"."ns_uuid", "agent_knowledge_base"."namespace_type", "agent_knowledge_base"."type", "agent_knowledge_base"."name", "agent_knowledge_base"."description", "agent_knowledge_base"."content_id", "agent_knowledge_base"."public", "agent_knowledge_base"."metadata", "agent_knowledge_base"."created_at", "agent_knowledge_base"."updated_at" FROM "agent_knowledge_bases" AS "agent_knowledge_base" WHERE (ns_uuid = '29e12a30-4056-57c4-bd01-0aa768288c5f' AND name = 'Test Knowledge Base'))`,
		"selectAgentKnowledgeBases_ad0f15e":  `SELECT EXISTS (SELECT "agent_knowledge_base"."id", "agent_knowledge_base"."user_uuid", "agent_knowledge_base"."ns_uuid", "agent_knowledge_base"."namespace_type", "agent_knowledge_base"."type", "agent_knowledge_base"."name", "agent_knowledge_base"."description", "agent_knowledge_base"."content_id", "agent_knowledge_base"."public", "agent_knowledge_base"."metadata", "agent_knowledge_base"."created_at", "agent_knowledge_base"."updated_at" FROM "agent_knowledge_bases" AS "agent_knowledge_base" WHERE (ns_uuid = '29e12a30-4056-57c4-bd01-0aa768288c5f' AND name = 'Updated Name'))`,
		"selectAgentKnowledgeBases_c2849fd":  `SELECT EXISTS (SELECT "agent_knowledge_base"."id", "agent_knowledge_base"."user_uuid", "agent_knowledge_base"."ns_uuid", "agent_knowledge_base"."namespace_type", "agent_knowledge_base"."type", "agent_knowledge_base"."name", "agent_knowledge_base"."description", "agent_knowledge_base"."content_id", "agent_knowledge_base"."public", "agent_knowledge_base"."metadata", "agent_knowledge_base"."created_at", "agent_knowledge_base"."updated_at" FROM "agent_knowledge_bases" AS "agent_knowledge_base" WHERE (content_id = '972d406e-4998-5009-849c-2185c37b5786'))`,
		"insertAgentKnowledgeBases_8743ccb":  `INSERT INTO "agent_knowledge_bases" ("id", "user_uuid", "ns_uuid", "namespace_type", "type", "name", "description", "content_id", "public", "metadata", "created_at", "updated_at") VALUES (DEFAULT, '', '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b', DEFAULT, 'llmwiki', 'Pinned LLM-Wiki', DEFAULT, '1c680c98-5dc1-5000-81b0-72d2226aff5c', FALSE, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "namespace_type", "description", "metadata", "created_at", "updated_at"`,
		"insertAgentKnowledgeBases_fd808af":  `INSERT INTO "agent_knowledge_bases" ("id", "user_uuid", "ns_uuid", "namespace_type", "type", "name", "description", "content_id", "public", "metadata", "created_at", "updated_at") VALUES (DEFAULT, '', '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b', DEFAULT, 'langflow', 'Pinned Langflow', DEFAULT, '36d1e66f-53f8-5706-b8e4-b14a6d8be718', FALSE, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "namespace_type", "description", "metadata", "created_at", "updated_at"`,
		"insertAgentKnowledgeBases_7256e32":  `INSERT INTO "agent_knowledge_bases" ("id", "user_uuid", "ns_uuid", "namespace_type", "type", "name", "description", "content_id", "public", "metadata", "created_at", "updated_at") VALUES (DEFAULT, '', '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b', DEFAULT, 'llmwiki', 'Newer LLM-Wiki', DEFAULT, '96108789-a1f6-5b81-9bb6-1efa6f07643b', FALSE, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "namespace_type", "description", "metadata", "created_at", "updated_at"`,
		"insertAgentKnowledgeBases_d19fca5":  `INSERT INTO "agent_knowledge_bases" ("id", "user_uuid", "ns_uuid", "namespace_type", "type", "name", "description", "content_id", "public", "metadata", "created_at", "updated_at") VALUES (DEFAULT, '', '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b', DEFAULT, 'llmwiki', 'Older LLM-Wiki', DEFAULT, '9452fee5-c9a8-5f4f-9608-25a3486026fd', FALSE, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "namespace_type", "description", "metadata", "created_at", "updated_at"`,
		"insertAgentKnowledgeBases_a074e0d":  `INSERT INTO "agent_knowledge_bases" ("id", "user_uuid", "ns_uuid", "namespace_type", "type", "name", "description", "content_id", "public", "metadata", "created_at", "updated_at") VALUES (DEFAULT, '', '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b', DEFAULT, 'langflow', 'Langflow', DEFAULT, '3b24667a-6657-5da9-9043-b8e39666ddd3', FALSE, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "namespace_type", "description", "metadata", "created_at", "updated_at"`,
		"insertAgentKnowledgeBases_f42af5f":  `INSERT INTO "agent_knowledge_bases" ("id", "user_uuid", "ns_uuid", "namespace_type", "type", "name", "description", "content_id", "public", "metadata", "created_at", "updated_at") VALUES (DEFAULT, '', '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b', DEFAULT, 'future', 'Unknown', DEFAULT, '974aa641-c03b-568b-be9e-6a151cf3b434', FALSE, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "namespace_type", "description", "metadata", "created_at", "updated_at"`,
		"selectStatement_95a8efd":            `SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b' OR akb.public = TRUE)`,
		"updateStatement_3bcfa55":            `UPDATE agent_knowledge_bases SET updated_at = '{{timestamp}}' WHERE id = 11`,
		"insertAgentUserPreferences_c3ef41f": `INSERT INTO "agent_user_preferences" AS "agent_user_preference" ("id", "user_uuid", "entity_type", "entity_id", "action", "value", "created_at", "updated_at") VALUES (DEFAULT, '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b', 'agent_knowledge_base', '11', 'pin', DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (user_uuid, action, entity_type, entity_id) DO UPDATE SET value = EXCLUDED.value RETURNING "id", "value", "created_at", "updated_at"`,
		"insertAgentUserPreferences_e0aa3bd": `INSERT INTO "agent_user_preferences" AS "agent_user_preference" ("id", "user_uuid", "entity_type", "entity_id", "action", "value", "created_at", "updated_at") VALUES (DEFAULT, '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b', 'agent_knowledge_base', '12', 'pin', DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (user_uuid, action, entity_type, entity_id) DO UPDATE SET value = EXCLUDED.value RETURNING "id", "value", "created_at", "updated_at"`,
		"selectStatement_215d73f":            `SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b' OR COALESCE(cur.unlisted, false) = false)`,
		"selectStatement_affd41a":            `SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b' OR COALESCE(cur.unlisted, false) = false) ORDER BY (pin_pref.id IS NOT NULL) DESC, recommended DESC, cur.weight DESC NULLS LAST, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 2`,
		"selectStatement_1514de5":            `SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b' OR COALESCE(cur.unlisted, false) = false) ORDER BY (pin_pref.id IS NOT NULL) DESC, recommended DESC, cur.weight DESC NULLS LAST, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 2 OFFSET 2`,
		"selectStatement_9391da3":            `SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b' OR COALESCE(cur.unlisted, false) = false) ORDER BY (pin_pref.id IS NOT NULL) DESC, recommended DESC, cur.weight DESC NULLS LAST, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 2 OFFSET 4`,
		"insertAgentKnowledgeBases_3bb64a6":  `INSERT INTO "agent_knowledge_bases" ("id", "user_uuid", "ns_uuid", "namespace_type", "type", "name", "description", "content_id", "public", "metadata", "created_at", "updated_at") VALUES (DEFAULT, '', '869919e0-cb0a-5981-a2d9-b7483a7dbeb5', DEFAULT, DEFAULT, 'First Knowledge Base', 'First description', '8a8fb4c1-41dd-5c63-afb7-ed15bce87971', FALSE, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "namespace_type", "type", "metadata", "created_at", "updated_at"`,
		"insertAgentKnowledgeBases_4e6949a":  `INSERT INTO "agent_knowledge_bases" ("id", "user_uuid", "ns_uuid", "namespace_type", "type", "name", "description", "content_id", "public", "metadata", "created_at", "updated_at") VALUES (DEFAULT, '', '869919e0-cb0a-5981-a2d9-b7483a7dbeb5', DEFAULT, DEFAULT, 'Second Knowledge Base', 'Second description', '6727dc45-c373-5732-96be-30477ff1db01', FALSE, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "namespace_type", "type", "metadata", "created_at", "updated_at"`,
		"updateAgentKnowledgeBases_9f0c929":  `UPDATE "agent_knowledge_bases" AS "agent_knowledge_base" SET "user_uuid" = '', "ns_uuid" = '869919e0-cb0a-5981-a2d9-b7483a7dbeb5', "namespace_type" = 'user', "type" = 'langflow', "name" = 'Updated First Knowledge Base', "description" = 'First description', "content_id" = '8a8fb4c1-41dd-5c63-afb7-ed15bce87971', "metadata" = NULL, "updated_at" = '{{timestamp}}' WHERE (id = 7)`,
		"selectStatement_4a03a76":            `SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '869919e0-cb0a-5981-a2d9-b7483a7dbeb5' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = '869919e0-cb0a-5981-a2d9-b7483a7dbeb5' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = '869919e0-cb0a-5981-a2d9-b7483a7dbeb5' OR COALESCE(cur.unlisted, false) = false)`,
		"selectStatement_b779360":            `SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '869919e0-cb0a-5981-a2d9-b7483a7dbeb5' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = '869919e0-cb0a-5981-a2d9-b7483a7dbeb5' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = '869919e0-cb0a-5981-a2d9-b7483a7dbeb5' OR COALESCE(cur.unlisted, false) = false) ORDER BY (pin_pref.id IS NOT NULL) DESC, recommended DESC, cur.weight DESC NULLS LAST, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10`,
		"insertAgentKnowledgeBases_45469ad":  `INSERT INTO "agent_knowledge_bases" ("id", "user_uuid", "ns_uuid", "namespace_type", "type", "name", "description", "content_id", "public", "metadata", "created_at", "updated_at") VALUES (DEFAULT, '', 'b1a204a7-c731-5887-92ce-c80f56d10d2b', DEFAULT, DEFAULT, 'Python Knowledge Base', 'A knowledge base for Python programming', 'ec3c33be-989e-5e25-82f1-21a148396641', FALSE, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "namespace_type", "type", "metadata", "created_at", "updated_at"`,
		"insertAgentKnowledgeBases_f2a8c27":  `INSERT INTO "agent_knowledge_bases" ("id", "user_uuid", "ns_uuid", "namespace_type", "type", "name", "description", "content_id", "public", "metadata", "created_at", "updated_at") VALUES (DEFAULT, '', 'b1a204a7-c731-5887-92ce-c80f56d10d2b', DEFAULT, 'llmwiki', 'Go Knowledge Base', 'A knowledge base for Go programming', '896329de-fe44-5112-8d16-945d9d9a4cde', TRUE, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "namespace_type", "metadata", "created_at", "updated_at"`,
		"insertAgentKnowledgeBases_1495a0e":  `INSERT INTO "agent_knowledge_bases" ("id", "user_uuid", "ns_uuid", "namespace_type", "type", "name", "description", "content_id", "public", "metadata", "created_at", "updated_at") VALUES (DEFAULT, '', 'b1a204a7-c731-5887-92ce-c80f56d10d2b', DEFAULT, DEFAULT, 'Another Python KB', 'Another Python knowledge base', '5d5ad374-b938-56a8-a90e-91d89dbccfa8', FALSE, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "namespace_type", "type", "metadata", "created_at", "updated_at"`,
		"selectStatement_cc9574e":            `SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE)`,
		"selectStatement_e9f6307":            `SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '83bd2e49-4863-53c3-98a6-c5ab1e2673a4' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (NOT akb.public OR akb.ns_uuid = '83bd2e49-4863-53c3-98a6-c5ab1e2673a4' OR COALESCE(cur.unlisted, false) = false) AND (akb.id IN (5))`,
		"selectStatement_71d6f83":            `SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '83bd2e49-4863-53c3-98a6-c5ab1e2673a4' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (NOT akb.public OR akb.ns_uuid = '83bd2e49-4863-53c3-98a6-c5ab1e2673a4' OR COALESCE(cur.unlisted, false) = false) AND (akb.id IN (5)) ORDER BY (pin_pref.id IS NOT NULL) DESC, recommended DESC, cur.weight DESC NULLS LAST, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10`,
		"selectStatement_00d0d76":            `SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (NOT akb.public OR akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR COALESCE(cur.unlisted, false) = false) AND (FALSE)`,
		"selectStatement_7f08204":            `SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (NOT akb.public OR akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR COALESCE(cur.unlisted, false) = false) AND (FALSE) ORDER BY (pin_pref.id IS NOT NULL) DESC, recommended DESC, cur.weight DESC NULLS LAST, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10`,
		"selectStatement_e87ac14":            `SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR COALESCE(cur.unlisted, false) = false) AND (LOWER(akb.name) LIKE LOWER('%Python%') OR LOWER(akb.description) LIKE LOWER('%Python%'))`,
		"selectStatement_07f9630":            `SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR COALESCE(cur.unlisted, false) = false) AND (LOWER(akb.name) LIKE LOWER('%Python%') OR LOWER(akb.description) LIKE LOWER('%Python%')) ORDER BY (pin_pref.id IS NOT NULL) DESC, recommended DESC, cur.weight DESC NULLS LAST, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10`,
		"selectStatement_e0d1642":            `SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR COALESCE(cur.unlisted, false) = false) AND (LOWER(akb.name) LIKE LOWER('%programming%') OR LOWER(akb.description) LIKE LOWER('%programming%'))`,
		"selectStatement_673d4f5":            `SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR COALESCE(cur.unlisted, false) = false) AND (LOWER(akb.name) LIKE LOWER('%programming%') OR LOWER(akb.description) LIKE LOWER('%programming%')) ORDER BY (pin_pref.id IS NOT NULL) DESC, recommended DESC, cur.weight DESC NULLS LAST, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10`,
		"selectStatement_ee54a41":            `SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR COALESCE(cur.unlisted, false) = false) AND (akb.public = TRUE)`,
		"selectStatement_ab57476":            `SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR COALESCE(cur.unlisted, false) = false) AND (akb.public = TRUE) ORDER BY (pin_pref.id IS NOT NULL) DESC, recommended DESC, cur.weight DESC NULLS LAST, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10`,
		"selectStatement_740e5e1":            `SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR COALESCE(cur.unlisted, false) = false) AND (akb.type = 'llmwiki')`,
		"selectStatement_9ac2141":            `SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR COALESCE(cur.unlisted, false) = false) AND (akb.type = 'llmwiki') ORDER BY (pin_pref.id IS NOT NULL) DESC, recommended DESC, cur.weight DESC NULLS LAST, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10`,
		"selectStatement_c2cc315":            `SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR COALESCE(cur.unlisted, false) = false) AND (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b')`,
		"selectStatement_f54404d":            `SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR COALESCE(cur.unlisted, false) = false) AND (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b') ORDER BY (pin_pref.id IS NOT NULL) DESC, recommended DESC, cur.weight DESC NULLS LAST, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10`,
		"selectStatement_b53b3c3":            `SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR COALESCE(cur.unlisted, false) = false) AND (akb.ns_uuid != 'b1a204a7-c731-5887-92ce-c80f56d10d2b')`,
		"selectStatement_5ca2b8b":            `SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR COALESCE(cur.unlisted, false) = false) AND (akb.ns_uuid != 'b1a204a7-c731-5887-92ce-c80f56d10d2b') ORDER BY (pin_pref.id IS NOT NULL) DESC, recommended DESC, cur.weight DESC NULLS LAST, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10`,
		"selectStatement_9528352":            `SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR COALESCE(cur.unlisted, false) = false) AND (LOWER(akb.name) LIKE LOWER('%Go%') OR LOWER(akb.description) LIKE LOWER('%Go%')) AND (akb.public = TRUE)`,
		"selectStatement_44cd0b6":            `SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR COALESCE(cur.unlisted, false) = false) AND (LOWER(akb.name) LIKE LOWER('%Go%') OR LOWER(akb.description) LIKE LOWER('%Go%')) AND (akb.public = TRUE) ORDER BY (pin_pref.id IS NOT NULL) DESC, recommended DESC, cur.weight DESC NULLS LAST, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10`,
		"selectStatement_c593b50":            `SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR COALESCE(cur.unlisted, false) = false)`,
		"selectStatement_b7c186a":            `SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR COALESCE(cur.unlisted, false) = false) ORDER BY (pin_pref.id IS NOT NULL) DESC, recommended DESC, cur.weight DESC NULLS LAST, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 2`,
		"selectStatement_59e5ecb":            `SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR COALESCE(cur.unlisted, false) = false) ORDER BY (pin_pref.id IS NOT NULL) DESC, recommended DESC, cur.weight DESC NULLS LAST, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 2 OFFSET 2`,
		"insertAgentKnowledgeBases_327310c":  `INSERT INTO "agent_knowledge_bases" ("id", "user_uuid", "ns_uuid", "namespace_type", "type", "name", "description", "content_id", "public", "metadata", "created_at", "updated_at") VALUES (DEFAULT, '', 'b5c5d6ca-400e-5be2-933f-998b57ecde8e', DEFAULT, DEFAULT, 'First Knowledge Base', 'First description', '6d2f3524-42d5-5c80-b277-1551c06ad23e', FALSE, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "namespace_type", "type", "metadata", "created_at", "updated_at"`,
		"insertAgentKnowledgeBases_b936c09":  `INSERT INTO "agent_knowledge_bases" ("id", "user_uuid", "ns_uuid", "namespace_type", "type", "name", "description", "content_id", "public", "metadata", "created_at", "updated_at") VALUES (DEFAULT, '', 'b5c5d6ca-400e-5be2-933f-998b57ecde8e', DEFAULT, DEFAULT, 'Second Knowledge Base', 'Second description', 'b69da913-2eec-5f2c-b1fe-d0ae69d2dfa2', FALSE, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "namespace_type", "type", "metadata", "created_at", "updated_at"`,
		"insertAgentUserPreferences_a9d7238": `INSERT INTO "agent_user_preferences" AS "agent_user_preference" ("id", "user_uuid", "entity_type", "entity_id", "action", "value", "created_at", "updated_at") VALUES (DEFAULT, 'b5c5d6ca-400e-5be2-933f-998b57ecde8e', 'agent_knowledge_base', '10', 'pin', DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (user_uuid, action, entity_type, entity_id) DO UPDATE SET value = EXCLUDED.value RETURNING "id", "value", "created_at", "updated_at"`,
		"selectStatement_d1c4fc3":            `SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b5c5d6ca-400e-5be2-933f-998b57ecde8e' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b5c5d6ca-400e-5be2-933f-998b57ecde8e' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = 'b5c5d6ca-400e-5be2-933f-998b57ecde8e' OR COALESCE(cur.unlisted, false) = false)`,
		"selectStatement_cffd030":            `SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b5c5d6ca-400e-5be2-933f-998b57ecde8e' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b5c5d6ca-400e-5be2-933f-998b57ecde8e' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = 'b5c5d6ca-400e-5be2-933f-998b57ecde8e' OR COALESCE(cur.unlisted, false) = false) ORDER BY (pin_pref.id IS NOT NULL) DESC, recommended DESC, cur.weight DESC NULLS LAST, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10`,
		"insertAgentKnowledgeBases_811bed9":  `INSERT INTO "agent_knowledge_bases" ("id", "user_uuid", "ns_uuid", "namespace_type", "type", "name", "description", "content_id", "public", "metadata", "created_at", "updated_at") VALUES (DEFAULT, '', 'a2dd8957-b5a6-5593-840b-f6219dd5b4ab', DEFAULT, DEFAULT, 'Private Knowledge Base', 'Private knowledge base description', '97025dcb-6f49-5751-b92a-311976cf6ef9', FALSE, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "namespace_type", "type", "metadata", "created_at", "updated_at"`,
		"insertAgentKnowledgeBases_85b26aa":  `INSERT INTO "agent_knowledge_bases" ("id", "user_uuid", "ns_uuid", "namespace_type", "type", "name", "description", "content_id", "public", "metadata", "created_at", "updated_at") VALUES (DEFAULT, '', 'a2dd8957-b5a6-5593-840b-f6219dd5b4ab', DEFAULT, DEFAULT, 'Public Knowledge Base', 'Public knowledge base description', '4d24943b-ed66-506a-af9b-5f46c40d99f3', TRUE, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "namespace_type", "type", "metadata", "created_at", "updated_at"`,
		"insertAgentKnowledgeBases_886a076":  `INSERT INTO "agent_knowledge_bases" ("id", "user_uuid", "ns_uuid", "namespace_type", "type", "name", "description", "content_id", "public", "metadata", "created_at", "updated_at") VALUES (DEFAULT, '', 'd489e9ba-4460-5bd9-aa13-a653094ac083', DEFAULT, DEFAULT, 'User2 Knowledge Base', 'User2 knowledge base description', 'b839a8ea-a416-5447-be3c-6395f8a587cf', FALSE, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "namespace_type", "type", "metadata", "created_at", "updated_at"`,
		"selectStatement_34f9943":            `SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'a2dd8957-b5a6-5593-840b-f6219dd5b4ab' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'a2dd8957-b5a6-5593-840b-f6219dd5b4ab' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = 'a2dd8957-b5a6-5593-840b-f6219dd5b4ab' OR COALESCE(cur.unlisted, false) = false)`,
		"selectStatement_ae7d98c":            `SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'a2dd8957-b5a6-5593-840b-f6219dd5b4ab' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'a2dd8957-b5a6-5593-840b-f6219dd5b4ab' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = 'a2dd8957-b5a6-5593-840b-f6219dd5b4ab' OR COALESCE(cur.unlisted, false) = false) ORDER BY (pin_pref.id IS NOT NULL) DESC, recommended DESC, cur.weight DESC NULLS LAST, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10`,
		"selectStatement_2288028":            `SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'd489e9ba-4460-5bd9-aa13-a653094ac083' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'd489e9ba-4460-5bd9-aa13-a653094ac083' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = 'd489e9ba-4460-5bd9-aa13-a653094ac083' OR COALESCE(cur.unlisted, false) = false)`,
		"selectStatement_124d6aa":            `SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, COALESCE(cur.recommended, false) AS recommended FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'd489e9ba-4460-5bd9-aa13-a653094ac083' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) LEFT JOIN agent_resource_curations AS cur ON cur.entity_type = 'agent_knowledge_base' AND cur.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'd489e9ba-4460-5bd9-aa13-a653094ac083' OR akb.public = TRUE) AND (NOT akb.public OR akb.ns_uuid = 'd489e9ba-4460-5bd9-aa13-a653094ac083' OR COALESCE(cur.unlisted, false) = false) ORDER BY (pin_pref.id IS NOT NULL) DESC, recommended DESC, cur.weight DESC NULLS LAST, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10`,
	},
	Columns: map[string][]string{
		"agentKnowledgeBasesFields_fba418a": {"id", "user_uuid", "ns_uuid", "namespace_type", "type", "name", "description", "content_id", "public", "metadata", "created_at", "updated_at", "user__id", "user__git_id", "user__name", "user__username", "user__email", "user__password", "user__namespace_id", "user__uuid", "user__account_status", "user__status_id", "user__reg_provider", "user__gender", "user__role_mask", "user__phone", "user__phone_area", "user__phone_verified", "user__email_verified", "user__last_login_at", "user__avatar", "user__company_verified", "user__password_hash", "user__homepage", "user__bio", "user__can_change_user_name", "user__verify_status", "user__labels", "user__deleted_at", "user__login_frozen", "user__retain_data", "user__created_at", "user__updated_at"},
		"statementFields_acb06c0":           {"id", "user_uuid", "name", "description", "content_id", "public", "metadata", "created_at", "updated_at", "ns_uuid", "namespace_type", "type", "is_pinned", "pinned_at"},
		"statementFields_e2b69be":           {"id", "user_uuid", "name", "description", "content_id", "public", "metadata", "created_at", "updated_at", "ns_uuid", "namespace_type", "type", "is_pinned", "pinned_at", "recommended"},
		"agentKnowledgeBasesFields_da46f93": {"id", "user_uuid", "ns_uuid", "namespace_type", "type", "name", "description", "content_id", "public", "metadata", "created_at", "updated_at"},
		"agentKnowledgeBasesFields_61e5403": {"id", "namespace_type", "type", "metadata", "created_at", "updated_at"},
		"agentKnowledgeBasesFields_d652231": {"id", "namespace_type", "description", "metadata", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestAgentKnowledgeBaseStore_NotFound": {
			"default": `[
{"sql_ref":"selectAgentKnowledgeBases_d024898","columns_ref":"agentKnowledgeBasesFields_fba418a"},
{"sql_ref":"selectAgentKnowledgeBases_27f9775","columns_ref":"agentKnowledgeBasesFields_fba418a"},
{"sql":"SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'non-existent-user' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'non-existent-user' OR akb.public = TRUE)","columns":["count"],"rows":[[0]]},
{"sql":"SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'non-existent-user' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'non-existent-user' OR akb.public = TRUE) ORDER BY (pin_pref.id IS NOT NULL) DESC, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10","columns_ref":"statementFields_acb06c0"}
]`,
			"ee": `[
{"rows":[],"sql_ref":"selectAgentKnowledgeBases_d024898","columns_ref":"agentKnowledgeBasesFields_fba418a"},
{"rows":[],"sql_ref":"selectAgentKnowledgeBases_27f9775","columns_ref":"agentKnowledgeBasesFields_fba418a"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_6b6879d"},
{"rows":[],"sql_ref":"selectStatement_ee10b5b","columns_ref":"statementFields_e2b69be"}
]`,
			"saas": `[
{"rows":[],"sql_ref":"selectAgentKnowledgeBases_d024898","columns_ref":"agentKnowledgeBasesFields_fba418a"},
{"rows":[],"sql_ref":"selectAgentKnowledgeBases_27f9775","columns_ref":"agentKnowledgeBasesFields_fba418a"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_6b6879d"},
{"rows":[],"sql_ref":"selectStatement_ee10b5b","columns_ref":"statementFields_e2b69be"}
]`,
		},
		"TestAgentKnowledgeBaseStore_CRUD": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"agent_knowledge_bases\" (\"id\", \"user_uuid\", \"ns_uuid\", \"namespace_type\", \"type\", \"name\", \"description\", \"content_id\", \"public\", \"metadata\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'a3271ce1-1f5b-5df6-8373-2a50282b3841', 'a3271ce1-1f5b-5df6-8373-2a50282b3841', 'user', DEFAULT, 'Test Knowledge Base', 'Test knowledge base description', 'dc879449-0d5f-53f2-adcb-23986ed5010f', FALSE, '{\"key\":\"value\"}', DEFAULT, DEFAULT) RETURNING \"id\", \"type\", \"created_at\", \"updated_at\"","columns":["id","type","created_at","updated_at"],"rows":[[1,"langflow",{"time":"2026-11-05T13:58:17.760984Z"},{"time":"2026-11-05T13:58:17.760984Z"}]]},
{"tx":"commit"},
{"rows":[[1,"a3271ce1-1f5b-5df6-8373-2a50282b3841","a3271ce1-1f5b-5df6-8373-2a50282b3841","user","langflow","Test Knowledge Base","Test knowledge base description","dc879449-0d5f-53f2-adcb-23986ed5010f",false,{"text":"{\"key\": \"value\"}"},{"time":"2026-11-05T13:58:17.760984Z"},{"time":"2026-11-05T13:58:17.760984Z"},null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectAgentKnowledgeBases_ac5245f","columns_ref":"agentKnowledgeBasesFields_fba418a"},
{"sql":"SELECT \"agent_knowledge_base\".\"id\", \"agent_knowledge_base\".\"user_uuid\", \"agent_knowledge_base\".\"ns_uuid\", \"agent_knowledge_base\".\"namespace_type\", \"agent_knowledge_base\".\"type\", \"agent_knowledge_base\".\"name\", \"agent_knowledge_base\".\"description\", \"agent_knowledge_base\".\"content_id\", \"agent_knowledge_base\".\"public\", \"agent_knowledge_base\".\"metadata\", \"agent_knowledge_base\".\"created_at\", \"agent_knowledge_base\".\"updated_at\", \"user\".\"id\" AS \"user__id\", \"user\".\"git_id\" AS \"user__git_id\", \"user\".\"name\" AS \"user__name\", \"user\".\"username\" AS \"user__username\", \"user\".\"email\" AS \"user__email\", \"user\".\"password\" AS \"user__password\", \"user\".\"namespace_id\" AS \"user__namespace_id\", \"user\".\"uuid\" AS \"user__uuid\", \"user\".\"account_status\" AS \"user__account_status\", \"user\".\"status_id\" AS \"user__status_id\", \"user\".\"reg_provider\" AS \"user__reg_provider\", \"user\".\"gender\" AS \"user__gender\", \"user\".\"role_mask\" AS \"user__role_mask\", \"user\".\"phone\" AS \"user__phone\", \"user\".\"phone_area\" AS \"user__phone_area\", \"user\".\"phone_verified\" AS \"user__phone_verified\", \"user\".\"email_verified\" AS \"user__email_verified\", \"user\".\"last_login_at\" AS \"user__last_login_at\", \"user\".\"avatar\" AS \"user__avatar\", \"user\".\"company_verified\" AS \"user__company_verified\", \"user\".\"password_hash\" AS \"user__password_hash\", \"user\".\"homepage\" AS \"user__homepage\", \"user\".\"bio\" AS \"user__bio\", \"user\".\"can_change_user_name\" AS \"user__can_change_user_name\", \"user\".\"verify_status\" AS \"user__verify_status\", \"user\".\"labels\" AS \"user__labels\", \"user\".\"deleted_at\" AS \"user__deleted_at\", \"user\".\"login_frozen\" AS \"user__login_frozen\", \"user\".\"retain_data\" AS \"user__retain_data\", \"user\".\"created_at\" AS \"user__created_at\", \"user\".\"updated_at\" AS \"user__updated_at\" FROM \"agent_knowledge_bases\" AS \"agent_knowledge_base\" LEFT JOIN \"users\" AS \"user\" ON (\"user\".\"uuid\" = \"agent_knowledge_base\".\"user_uuid\") AND \"user\".\"deleted_at\" IS NULL WHERE (agent_knowledge_base.content_id = 'dc879449-0d5f-53f2-adcb-23986ed5010f')","rows":[[1,"a3271ce1-1f5b-5df6-8373-2a50282b3841","a3271ce1-1f5b-5df6-8373-2a50282b3841","user","langflow","Test Knowledge Base","Test knowledge base description","dc879449-0d5f-53f2-adcb-23986ed5010f",false,{"text":"{\"key\": \"value\"}"},{"time":"2026-11-05T13:58:17.760984Z"},{"time":"2026-11-05T13:58:17.760984Z"},null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"columns_ref":"agentKnowledgeBasesFields_fba418a"},
{"tx":"begin"},
{"sql":"UPDATE \"agent_knowledge_bases\" AS \"agent_knowledge_base\" SET \"user_uuid\" = 'a3271ce1-1f5b-5df6-8373-2a50282b3841', \"ns_uuid\" = 'a3271ce1-1f5b-5df6-8373-2a50282b3841', \"namespace_type\" = 'user', \"type\" = 'langflow', \"name\" = 'Updated Knowledge Base Name', \"description\" = 'Updated knowledge base description', \"content_id\" = 'dc879449-0d5f-53f2-adcb-23986ed5010f', \"public\" = TRUE, \"metadata\" = '{\"updated_key\":\"updated_value\"}', \"updated_at\" = '{{timestamp}}' WHERE (id = 1)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:17.765002+00:00"}],"affected":1},
{"tx":"commit"},
{"rows":[[1,"a3271ce1-1f5b-5df6-8373-2a50282b3841","a3271ce1-1f5b-5df6-8373-2a50282b3841","user","langflow","Updated Knowledge Base Name","Updated knowledge base description","dc879449-0d5f-53f2-adcb-23986ed5010f",true,{"text":"{\"updated_key\": \"updated_value\"}"},{"time":"2026-11-05T13:58:17.760984Z"},{"time":"2026-11-05T13:58:17.765002Z"},null,null,null,null,null,null,0,null,"active",null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null,null]],"sql_ref":"selectAgentKnowledgeBases_ac5245f","columns_ref":"agentKnowledgeBasesFields_fba418a"},
{"tx":"begin"},
{"sql":"SELECT \"agent_knowledge_base\".\"id\", \"agent_knowledge_base\".\"user_uuid\", \"agent_knowledge_base\".\"ns_uuid\", \"agent_knowledge_base\".\"namespace_type\", \"agent_knowledge_base\".\"type\", \"agent_knowledge_base\".\"name\", \"agent_knowledge_base\".\"description\", \"agent_knowledge_base\".\"content_id\", \"agent_knowledge_base\".\"public\", \"agent_knowledge_base\".\"metadata\", \"agent_knowledge_base\".\"created_at\", \"agent_knowledge_base\".\"updated_at\" FROM \"agent_knowledge_bases\" AS \"agent_knowledge_base\" WHERE (id = 1) FOR UPDATE","rows":[[1,"a3271ce1-1f5b-5df6-8373-2a50282b3841","a3271ce1-1f5b-5df6-8373-2a50282b3841","user","langflow","Updated Knowledge Base Name","Updated knowledge base description","dc879449-0d5f-53f2-adcb-23986ed5010f",true,{"text":"{\"updated_key\": \"updated_value\"}"},{"time":"2026-11-05T13:58:17.760984Z"},{"time":"2026-11-05T13:58:17.765002Z"}]],"columns_ref":"agentKnowledgeBasesFields_da46f93"},
{"sql":"DELETE FROM \"agent_knowledge_bases\" AS \"agent_knowledge_base\" WHERE (\"agent_knowledge_base\".\"id\" = 1)","affected":1},
{"tx":"commit"},
{"sql_ref":"selectAgentKnowledgeBases_ac5245f","columns_ref":"agentKnowledgeBasesFields_fba418a"}
]`,
		},
		"TestAgentKnowledgeBaseStore_Create_WithEmptyDescription": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"agent_knowledge_bases\" (\"id\", \"user_uuid\", \"ns_uuid\", \"namespace_type\", \"type\", \"name\", \"description\", \"content_id\", \"public\", \"metadata\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', '408e85cd-b1d5-5e72-a6ff-ba6a886c0ef3', DEFAULT, DEFAULT, 'Knowledge Base Without Description', DEFAULT, '7aa39cd1-266a-5ae0-abda-4e6090c1d7a0', FALSE, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_type\", \"type\", \"description\", \"metadata\", \"created_at\", \"updated_at\"","columns":["id","namespace_type","type","description","metadata","created_at","updated_at"],"rows":[[8,"user","langflow",null,null,{"time":"2026-11-05T13:58:17.953778Z"},{"time":"2026-11-05T13:58:17.953778Z"}]]},
{"tx":"commit"}
]`,
		},
		"TestAgentKnowledgeBaseStore_Create_WithEmptyMetadata": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"agent_knowledge_bases\" (\"id\", \"user_uuid\", \"ns_uuid\", \"namespace_type\", \"type\", \"name\", \"description\", \"content_id\", \"public\", \"metadata\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', 'ef693fda-e007-5d18-8216-107b9b9e8b40', DEFAULT, DEFAULT, 'Knowledge Base Without Metadata', 'Test description', '5fdc5cb0-c4a2-5c78-9dfa-fa4b0ea419fe', FALSE, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_type\", \"type\", \"metadata\", \"created_at\", \"updated_at\"","rows":[[9,"user","langflow",null,{"time":"2026-11-05T13:58:17.989609Z"},{"time":"2026-11-05T13:58:17.989609Z"}]],"columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"}
]`,
		},
		"TestAgentKnowledgeBaseStore_Delete_NonExistent": {
			"default": `[
{"tx":"begin"},
{"sql":"SELECT \"agent_knowledge_base\".\"id\", \"agent_knowledge_base\".\"user_uuid\", \"agent_knowledge_base\".\"ns_uuid\", \"agent_knowledge_base\".\"namespace_type\", \"agent_knowledge_base\".\"type\", \"agent_knowledge_base\".\"name\", \"agent_knowledge_base\".\"description\", \"agent_knowledge_base\".\"content_id\", \"agent_knowledge_base\".\"public\", \"agent_knowledge_base\".\"metadata\", \"agent_knowledge_base\".\"created_at\", \"agent_knowledge_base\".\"updated_at\" FROM \"agent_knowledge_bases\" AS \"agent_knowledge_base\" WHERE (id = 99999) FOR UPDATE","columns_ref":"agentKnowledgeBasesFields_da46f93"},
{"tx":"rollback"}
]`,
		},
		"TestAgentKnowledgeBaseStore_Exists": {
			"default": `[
{"sql":"SELECT EXISTS (SELECT \"agent_knowledge_base\".\"id\", \"agent_knowledge_base\".\"user_uuid\", \"agent_knowledge_base\".\"ns_uuid\", \"agent_knowledge_base\".\"namespace_type\", \"agent_knowledge_base\".\"type\", \"agent_knowledge_base\".\"name\", \"agent_knowledge_base\".\"description\", \"agent_knowledge_base\".\"content_id\", \"agent_knowledge_base\".\"public\", \"agent_knowledge_base\".\"metadata\", \"agent_knowledge_base\".\"created_at\", \"agent_knowledge_base\".\"updated_at\" FROM \"agent_knowledge_bases\" AS \"agent_knowledge_base\" WHERE (ns_uuid = '29e12a30-4056-57c4-bd01-0aa768288c5f' AND name = 'NonExistent KB'))","columns":["exists"],"rows":[[false]]},
{"tx":"begin"},
{"sql":"INSERT INTO \"agent_knowledge_bases\" (\"id\", \"user_uuid\", \"ns_uuid\", \"namespace_type\", \"type\", \"name\", \"description\", \"content_id\", \"public\", \"metadata\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', '29e12a30-4056-57c4-bd01-0aa768288c5f', DEFAULT, DEFAULT, 'Test Knowledge Base', 'Test description', '6ed925c5-9f77-5aa4-96cd-752bec9a5e62', FALSE, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_type\", \"type\", \"metadata\", \"created_at\", \"updated_at\"","rows":[[24,"user","langflow",null,{"time":"2026-11-05T13:58:18.208093Z"},{"time":"2026-11-05T13:58:18.208093Z"}]],"columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAgentKnowledgeBases_37f8d42"},
{"sql":"SELECT EXISTS (SELECT \"agent_knowledge_base\".\"id\", \"agent_knowledge_base\".\"user_uuid\", \"agent_knowledge_base\".\"ns_uuid\", \"agent_knowledge_base\".\"namespace_type\", \"agent_knowledge_base\".\"type\", \"agent_knowledge_base\".\"name\", \"agent_knowledge_base\".\"description\", \"agent_knowledge_base\".\"content_id\", \"agent_knowledge_base\".\"public\", \"agent_knowledge_base\".\"metadata\", \"agent_knowledge_base\".\"created_at\", \"agent_knowledge_base\".\"updated_at\" FROM \"agent_knowledge_bases\" AS \"agent_knowledge_base\" WHERE (ns_uuid = '19918508-c731-5d63-a494-88e7da248404' AND name = 'Test Knowledge Base'))","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"agent_knowledge_base\".\"id\", \"agent_knowledge_base\".\"user_uuid\", \"agent_knowledge_base\".\"ns_uuid\", \"agent_knowledge_base\".\"namespace_type\", \"agent_knowledge_base\".\"type\", \"agent_knowledge_base\".\"name\", \"agent_knowledge_base\".\"description\", \"agent_knowledge_base\".\"content_id\", \"agent_knowledge_base\".\"public\", \"agent_knowledge_base\".\"metadata\", \"agent_knowledge_base\".\"created_at\", \"agent_knowledge_base\".\"updated_at\" FROM \"agent_knowledge_bases\" AS \"agent_knowledge_base\" WHERE (ns_uuid = '29e12a30-4056-57c4-bd01-0aa768288c5f' AND name = 'test knowledge base'))","columns":["exists"],"rows":[[false]]},
{"tx":"begin"},
{"sql":"UPDATE \"agent_knowledge_bases\" AS \"agent_knowledge_base\" SET \"user_uuid\" = '', \"ns_uuid\" = '29e12a30-4056-57c4-bd01-0aa768288c5f', \"namespace_type\" = 'user', \"type\" = 'langflow', \"name\" = 'Updated Name', \"description\" = 'Test description', \"content_id\" = '6ed925c5-9f77-5aa4-96cd-752bec9a5e62', \"metadata\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE (id = 24)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:18.211317+00:00"}],"affected":1},
{"tx":"commit"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAgentKnowledgeBases_ad0f15e"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAgentKnowledgeBases_37f8d42"},
{"tx":"begin"},
{"sql":"SELECT \"agent_knowledge_base\".\"id\", \"agent_knowledge_base\".\"user_uuid\", \"agent_knowledge_base\".\"ns_uuid\", \"agent_knowledge_base\".\"namespace_type\", \"agent_knowledge_base\".\"type\", \"agent_knowledge_base\".\"name\", \"agent_knowledge_base\".\"description\", \"agent_knowledge_base\".\"content_id\", \"agent_knowledge_base\".\"public\", \"agent_knowledge_base\".\"metadata\", \"agent_knowledge_base\".\"created_at\", \"agent_knowledge_base\".\"updated_at\" FROM \"agent_knowledge_bases\" AS \"agent_knowledge_base\" WHERE (id = 24) FOR UPDATE","rows":[[24,"","29e12a30-4056-57c4-bd01-0aa768288c5f","user","langflow","Updated Name","Test description","6ed925c5-9f77-5aa4-96cd-752bec9a5e62",false,null,{"time":"2026-11-05T13:58:18.208093Z"},{"time":"2026-11-05T13:58:18.211317Z"}]],"columns_ref":"agentKnowledgeBasesFields_da46f93"},
{"sql":"DELETE FROM \"agent_knowledge_bases\" AS \"agent_knowledge_base\" WHERE (\"agent_knowledge_base\".\"id\" = 24)","affected":1},
{"tx":"commit"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAgentKnowledgeBases_ad0f15e"}
]`,
		},
		"TestAgentKnowledgeBaseStore_ExistsByContentID": {
			"default": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAgentKnowledgeBases_c2849fd"},
{"tx":"begin"},
{"sql":"INSERT INTO \"agent_knowledge_bases\" (\"id\", \"user_uuid\", \"ns_uuid\", \"namespace_type\", \"type\", \"name\", \"description\", \"content_id\", \"public\", \"metadata\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', '522da59e-a91f-550a-a5dd-7dfd01e2f148', DEFAULT, DEFAULT, 'Test Knowledge Base', 'Test description', '972d406e-4998-5009-849c-2185c37b5786', FALSE, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_type\", \"type\", \"metadata\", \"created_at\", \"updated_at\"","rows":[[12,"user","langflow",null,{"time":"2026-11-05T13:58:18.070488Z"},{"time":"2026-11-05T13:58:18.070488Z"}]],"columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAgentKnowledgeBases_c2849fd"},
{"sql":"SELECT EXISTS (SELECT \"agent_knowledge_base\".\"id\", \"agent_knowledge_base\".\"user_uuid\", \"agent_knowledge_base\".\"ns_uuid\", \"agent_knowledge_base\".\"namespace_type\", \"agent_knowledge_base\".\"type\", \"agent_knowledge_base\".\"name\", \"agent_knowledge_base\".\"description\", \"agent_knowledge_base\".\"content_id\", \"agent_knowledge_base\".\"public\", \"agent_knowledge_base\".\"metadata\", \"agent_knowledge_base\".\"created_at\", \"agent_knowledge_base\".\"updated_at\" FROM \"agent_knowledge_bases\" AS \"agent_knowledge_base\" WHERE (content_id = '22898b37-51fa-5396-b579-0d52772c8fff'))","columns":["exists"],"rows":[[false]]},
{"tx":"begin"},
{"sql":"UPDATE \"agent_knowledge_bases\" AS \"agent_knowledge_base\" SET \"user_uuid\" = '', \"ns_uuid\" = '522da59e-a91f-550a-a5dd-7dfd01e2f148', \"namespace_type\" = 'user', \"type\" = 'langflow', \"name\" = 'Updated Name', \"description\" = 'Test description', \"content_id\" = '972d406e-4998-5009-849c-2185c37b5786', \"metadata\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE (id = 12)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:18.07345+00:00"}],"affected":1},
{"tx":"commit"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAgentKnowledgeBases_c2849fd"},
{"tx":"begin"},
{"sql":"SELECT \"agent_knowledge_base\".\"id\", \"agent_knowledge_base\".\"user_uuid\", \"agent_knowledge_base\".\"ns_uuid\", \"agent_knowledge_base\".\"namespace_type\", \"agent_knowledge_base\".\"type\", \"agent_knowledge_base\".\"name\", \"agent_knowledge_base\".\"description\", \"agent_knowledge_base\".\"content_id\", \"agent_knowledge_base\".\"public\", \"agent_knowledge_base\".\"metadata\", \"agent_knowledge_base\".\"created_at\", \"agent_knowledge_base\".\"updated_at\" FROM \"agent_knowledge_bases\" AS \"agent_knowledge_base\" WHERE (id = 12) FOR UPDATE","rows":[[12,"","522da59e-a91f-550a-a5dd-7dfd01e2f148","user","langflow","Updated Name","Test description","972d406e-4998-5009-849c-2185c37b5786",false,null,{"time":"2026-11-05T13:58:18.070488Z"},{"time":"2026-11-05T13:58:18.07345Z"}]],"columns_ref":"agentKnowledgeBasesFields_da46f93"},
{"sql":"DELETE FROM \"agent_knowledge_bases\" AS \"agent_knowledge_base\" WHERE (\"agent_knowledge_base\".\"id\" = 12)","affected":1},
{"tx":"commit"},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAgentKnowledgeBases_c2849fd"}
]`,
		},
		"TestAgentKnowledgeBaseStore_ExistsByContentID_MultipleKnowledgeBases": {
			"default": `[
{"tx":"begin"},
{"sql":"INSERT INTO \"agent_knowledge_bases\" (\"id\", \"user_uuid\", \"ns_uuid\", \"namespace_type\", \"type\", \"name\", \"description\", \"content_id\", \"public\", \"metadata\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', '012e40a8-bd95-54a2-8efb-acccd17dc40c', DEFAULT, DEFAULT, 'Knowledge Base 1', 'Description 1', '25d93f6e-9647-5953-96f7-9d6053c12c4c', FALSE, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_type\", \"type\", \"metadata\", \"created_at\", \"updated_at\"","rows":[[13,"user","langflow",null,{"time":"2026-11-05T13:58:18.106081Z"},{"time":"2026-11-05T13:58:18.106081Z"}]],"columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"agent_knowledge_bases\" (\"id\", \"user_uuid\", \"ns_uuid\", \"namespace_type\", \"type\", \"name\", \"description\", \"content_id\", \"public\", \"metadata\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', '012e40a8-bd95-54a2-8efb-acccd17dc40c', DEFAULT, DEFAULT, 'Knowledge Base 2', 'Description 2', '43628f34-2d64-52bd-8d41-c20d1ac222bf', TRUE, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_type\", \"type\", \"metadata\", \"created_at\", \"updated_at\"","rows":[[14,"user","langflow",null,{"time":"2026-11-05T13:58:18.106081Z"},{"time":"2026-11-05T13:58:18.106081Z"}]],"columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"INSERT INTO \"agent_knowledge_bases\" (\"id\", \"user_uuid\", \"ns_uuid\", \"namespace_type\", \"type\", \"name\", \"description\", \"content_id\", \"public\", \"metadata\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '', '375ce017-df04-5d39-8d32-bbee9a00924e', DEFAULT, DEFAULT, 'Knowledge Base 3', 'Description 3', '0551e50a-7433-5949-ad3a-13ca01f2ca30', FALSE, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"namespace_type\", \"type\", \"metadata\", \"created_at\", \"updated_at\"","rows":[[15,"user","langflow",null,{"time":"2026-11-05T13:58:18.106081Z"},{"time":"2026-11-05T13:58:18.106081Z"}]],"columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"sql":"SELECT EXISTS (SELECT \"agent_knowledge_base\".\"id\", \"agent_knowledge_base\".\"user_uuid\", \"agent_knowledge_base\".\"ns_uuid\", \"agent_knowledge_base\".\"namespace_type\", \"agent_knowledge_base\".\"type\", \"agent_knowledge_base\".\"name\", \"agent_knowledge_base\".\"description\", \"agent_knowledge_base\".\"content_id\", \"agent_knowledge_base\".\"public\", \"agent_knowledge_base\".\"metadata\", \"agent_knowledge_base\".\"created_at\", \"agent_knowledge_base\".\"updated_at\" FROM \"agent_knowledge_bases\" AS \"agent_knowledge_base\" WHERE (content_id = '25d93f6e-9647-5953-96f7-9d6053c12c4c'))","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT EXISTS (SELECT \"agent_knowledge_base\".\"id\", \"agent_knowledge_base\".\"user_uuid\", \"agent_knowledge_base\".\"ns_uuid\", \"agent_knowledge_base\".\"namespace_type\", \"agent_knowledge_base\".\"type\", \"agent_knowledge_base\".\"name\", \"agent_knowledge_base\".\"description\", \"agent_knowledge_base\".\"content_id\", \"agent_knowledge_base\".\"public\", \"agent_knowledge_base\".\"metadata\", \"agent_knowledge_base\".\"created_at\", \"agent_knowledge_base\".\"updated_at\" FROM \"agent_knowledge_bases\" AS \"agent_knowledge_base\" WHERE (content_id = '43628f34-2d64-52bd-8d41-c20d1ac222bf'))","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT EXISTS (SELECT \"agent_knowledge_base\".\"id\", \"agent_knowledge_base\".\"user_uuid\", \"agent_knowledge_base\".\"ns_uuid\", \"agent_knowledge_base\".\"namespace_type\", \"agent_knowledge_base\".\"type\", \"agent_knowledge_base\".\"name\", \"agent_knowledge_base\".\"description\", \"agent_knowledge_base\".\"content_id\", \"agent_knowledge_base\".\"public\", \"agent_knowledge_base\".\"metadata\", \"agent_knowledge_base\".\"created_at\", \"agent_knowledge_base\".\"updated_at\" FROM \"agent_knowledge_bases\" AS \"agent_knowledge_base\" WHERE (content_id = '0551e50a-7433-5949-ad3a-13ca01f2ca30'))","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT EXISTS (SELECT \"agent_knowledge_base\".\"id\", \"agent_knowledge_base\".\"user_uuid\", \"agent_knowledge_base\".\"ns_uuid\", \"agent_knowledge_base\".\"namespace_type\", \"agent_knowledge_base\".\"type\", \"agent_knowledge_base\".\"name\", \"agent_knowledge_base\".\"description\", \"agent_knowledge_base\".\"content_id\", \"agent_knowledge_base\".\"public\", \"agent_knowledge_base\".\"metadata\", \"agent_knowledge_base\".\"created_at\", \"agent_knowledge_base\".\"updated_at\" FROM \"agent_knowledge_bases\" AS \"agent_knowledge_base\" WHERE (content_id = '1a35bcb6-157f-5ade-8d2f-d28d40d631a8'))","columns":["exists"],"rows":[[false]]}
]`,
		},
		"TestAgentKnowledgeBaseStore_List_OrderByPinnedTypeAndUpdatedAt": {
			"default": `[
{"tx":"begin"},
{"rows":[[18,"user",null,null,{"time":"2026-11-05T13:58:18.171702Z"},{"time":"2026-11-05T13:58:18.171702Z"}]],"sql_ref":"insertAgentKnowledgeBases_8743ccb","columns_ref":"agentKnowledgeBasesFields_d652231"},
{"tx":"commit"},
{"sql":"UPDATE agent_knowledge_bases SET updated_at = '{{timestamp}}' WHERE id = 18","bindings":[{"kind":"timestamp","value":"2026-11-05 12:58:18.17269+00:00"}],"affected":1},
{"tx":"begin"},
{"rows":[[19,"user",null,null,{"time":"2026-11-05T13:58:18.171702Z"},{"time":"2026-11-05T13:58:18.171702Z"}]],"sql_ref":"insertAgentKnowledgeBases_fd808af","columns_ref":"agentKnowledgeBasesFields_d652231"},
{"tx":"commit"},
{"sql":"UPDATE agent_knowledge_bases SET updated_at = '{{timestamp}}' WHERE id = 19","bindings":[{"kind":"timestamp","value":"2026-11-05 13:48:18.17269+00:00"}],"affected":1},
{"tx":"begin"},
{"rows":[[20,"user",null,null,{"time":"2026-11-05T13:58:18.171702Z"},{"time":"2026-11-05T13:58:18.171702Z"}]],"sql_ref":"insertAgentKnowledgeBases_7256e32","columns_ref":"agentKnowledgeBasesFields_d652231"},
{"tx":"commit"},
{"sql":"UPDATE agent_knowledge_bases SET updated_at = '{{timestamp}}' WHERE id = 20","bindings":[{"kind":"timestamp","value":"2026-11-05 13:38:18.17269+00:00"}],"affected":1},
{"tx":"begin"},
{"rows":[[21,"user",null,null,{"time":"2026-11-05T13:58:18.171702Z"},{"time":"2026-11-05T13:58:18.171702Z"}]],"sql_ref":"insertAgentKnowledgeBases_d19fca5","columns_ref":"agentKnowledgeBasesFields_d652231"},
{"tx":"commit"},
{"sql":"UPDATE agent_knowledge_bases SET updated_at = '{{timestamp}}' WHERE id = 21","bindings":[{"kind":"timestamp","value":"2026-11-05 13:08:18.17269+00:00"}],"affected":1},
{"tx":"begin"},
{"rows":[[22,"user",null,null,{"time":"2026-11-05T13:58:18.171702Z"},{"time":"2026-11-05T13:58:18.171702Z"}]],"sql_ref":"insertAgentKnowledgeBases_a074e0d","columns_ref":"agentKnowledgeBasesFields_d652231"},
{"tx":"commit"},
{"sql":"UPDATE agent_knowledge_bases SET updated_at = '{{timestamp}}' WHERE id = 22","bindings":[{"kind":"timestamp","value":"2026-11-05 13:28:18.17269+00:00"}],"affected":1},
{"tx":"begin"},
{"rows":[[23,"user",null,null,{"time":"2026-11-05T13:58:18.171702Z"},{"time":"2026-11-05T13:58:18.171702Z"}]],"sql_ref":"insertAgentKnowledgeBases_f42af5f","columns_ref":"agentKnowledgeBasesFields_d652231"},
{"tx":"commit"},
{"sql":"UPDATE agent_knowledge_bases SET updated_at = '{{timestamp}}' WHERE id = 23","bindings":[{"kind":"timestamp","value":"2026-11-05 13:53:18.17269+00:00"}],"affected":1},
{"sql":"INSERT INTO \"agent_user_preferences\" AS \"agent_user_preference\" (\"id\", \"user_uuid\", \"entity_type\", \"entity_id\", \"action\", \"value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b', 'agent_knowledge_base', '18', 'pin', DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (user_uuid, action, entity_type, entity_id) DO UPDATE SET value = EXCLUDED.value RETURNING \"id\", \"value\", \"created_at\", \"updated_at\"","columns":["id","value","created_at","updated_at"],"rows":[[3,null,{"time":"2026-11-05T13:58:18.171702Z"},{"time":"2026-11-05T13:58:18.171702Z"}]]},
{"sql":"INSERT INTO \"agent_user_preferences\" AS \"agent_user_preference\" (\"id\", \"user_uuid\", \"entity_type\", \"entity_id\", \"action\", \"value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b', 'agent_knowledge_base', '19', 'pin', DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (user_uuid, action, entity_type, entity_id) DO UPDATE SET value = EXCLUDED.value RETURNING \"id\", \"value\", \"created_at\", \"updated_at\"","columns":["id","value","created_at","updated_at"],"rows":[[4,null,{"time":"2026-11-05T13:58:18.171702Z"},{"time":"2026-11-05T13:58:18.171702Z"}]]},
{"columns":["count"],"rows":[[6]],"sql_ref":"selectStatement_95a8efd"},
{"sql":"SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b' OR akb.public = TRUE) ORDER BY (pin_pref.id IS NOT NULL) DESC, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 2","columns_ref":"statementFields_acb06c0","rows":[
  [18,"","Pinned LLM-Wiki",null,"1c680c98-5dc1-5000-81b0-72d2226aff5c",false,null,{"time":"2026-11-05T13:58:18.171702Z"},{"time":"2026-11-05T12:58:18.17269Z"},"4d9f6799-f58a-52f3-bdd0-b9b803d37a9b","user","llmwiki",true,{"time":"2026-11-05T13:58:18.171702Z"}],
  [19,"","Pinned Langflow",null,"36d1e66f-53f8-5706-b8e4-b14a6d8be718",false,null,{"time":"2026-11-05T13:58:18.171702Z"},{"time":"2026-11-05T13:48:18.17269Z"},"4d9f6799-f58a-52f3-bdd0-b9b803d37a9b","user","langflow",true,{"time":"2026-11-05T13:58:18.171702Z"}]
]},
{"columns":["count"],"rows":[[6]],"sql_ref":"selectStatement_95a8efd"},
{"sql":"SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b' OR akb.public = TRUE) ORDER BY (pin_pref.id IS NOT NULL) DESC, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 2 OFFSET 2","columns_ref":"statementFields_acb06c0","rows":[
  [20,"","Newer LLM-Wiki",null,"96108789-a1f6-5b81-9bb6-1efa6f07643b",false,null,{"time":"2026-11-05T13:58:18.171702Z"},{"time":"2026-11-05T13:38:18.17269Z"},"4d9f6799-f58a-52f3-bdd0-b9b803d37a9b","user","llmwiki",false,null],
  [21,"","Older LLM-Wiki",null,"9452fee5-c9a8-5f4f-9608-25a3486026fd",false,null,{"time":"2026-11-05T13:58:18.171702Z"},{"time":"2026-11-05T13:08:18.17269Z"},"4d9f6799-f58a-52f3-bdd0-b9b803d37a9b","user","llmwiki",false,null]
]},
{"columns":["count"],"rows":[[6]],"sql_ref":"selectStatement_95a8efd"},
{"sql":"SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = '4d9f6799-f58a-52f3-bdd0-b9b803d37a9b' OR akb.public = TRUE) ORDER BY (pin_pref.id IS NOT NULL) DESC, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 2 OFFSET 4","columns_ref":"statementFields_acb06c0","rows":[
  [22,"","Langflow",null,"3b24667a-6657-5da9-9043-b8e39666ddd3",false,null,{"time":"2026-11-05T13:58:18.171702Z"},{"time":"2026-11-05T13:28:18.17269Z"},"4d9f6799-f58a-52f3-bdd0-b9b803d37a9b","user","langflow",false,null],
  [23,"","Unknown",null,"974aa641-c03b-568b-be9e-6a151cf3b434",false,null,{"time":"2026-11-05T13:58:18.171702Z"},{"time":"2026-11-05T13:53:18.17269Z"},"4d9f6799-f58a-52f3-bdd0-b9b803d37a9b","user","future",false,null]
]}
]`,
			"ee": `[
{"tx":"begin"},
{"rows":[[11,"user",null,null,{"clock_offset_us":-11041},{"clock_offset_us":-11041}]],"sql_ref":"insertAgentKnowledgeBases_8743ccb","columns_ref":"agentKnowledgeBasesFields_d652231"},
{"tx":"commit"},
{"affected":1,"bindings":[{"kind":"timestamp","value":"2026-11-13 14:45:14.138173+00:00"}],"sql_ref":"updateStatement_3bcfa55"},
{"tx":"begin"},
{"rows":[[12,"user",null,null,{"clock_offset_us":-11041},{"clock_offset_us":-11041}]],"sql_ref":"insertAgentKnowledgeBases_fd808af","columns_ref":"agentKnowledgeBasesFields_d652231"},
{"tx":"commit"},
{"affected":1,"sql":"UPDATE agent_knowledge_bases SET updated_at = '{{timestamp}}' WHERE id = 12","bindings":[{"kind":"timestamp","value":"2026-11-13 15:35:14.138173+00:00"}]},
{"tx":"begin"},
{"rows":[[13,"user",null,null,{"clock_offset_us":-11041},{"clock_offset_us":-11041}]],"sql_ref":"insertAgentKnowledgeBases_7256e32","columns_ref":"agentKnowledgeBasesFields_d652231"},
{"tx":"commit"},
{"affected":1,"sql":"UPDATE agent_knowledge_bases SET updated_at = '{{timestamp}}' WHERE id = 13","bindings":[{"kind":"timestamp","value":"2026-11-13 15:25:14.138173+00:00"}]},
{"tx":"begin"},
{"rows":[[14,"user",null,null,{"clock_offset_us":-11041},{"clock_offset_us":-11041}]],"sql_ref":"insertAgentKnowledgeBases_d19fca5","columns_ref":"agentKnowledgeBasesFields_d652231"},
{"tx":"commit"},
{"affected":1,"sql":"UPDATE agent_knowledge_bases SET updated_at = '{{timestamp}}' WHERE id = 14","bindings":[{"kind":"timestamp","value":"2026-11-13 14:55:14.138173+00:00"}]},
{"tx":"begin"},
{"rows":[[15,"user",null,null,{"clock_offset_us":-11041},{"clock_offset_us":-11041}]],"sql_ref":"insertAgentKnowledgeBases_a074e0d","columns_ref":"agentKnowledgeBasesFields_d652231"},
{"tx":"commit"},
{"affected":1,"sql":"UPDATE agent_knowledge_bases SET updated_at = '{{timestamp}}' WHERE id = 15","bindings":[{"kind":"timestamp","value":"2026-11-13 15:15:14.138173+00:00"}]},
{"tx":"begin"},
{"rows":[[16,"user",null,null,{"clock_offset_us":-11041},{"clock_offset_us":-11041}]],"sql_ref":"insertAgentKnowledgeBases_f42af5f","columns_ref":"agentKnowledgeBasesFields_d652231"},
{"tx":"commit"},
{"affected":1,"sql":"UPDATE agent_knowledge_bases SET updated_at = '{{timestamp}}' WHERE id = 16","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:14.138173+00:00"}]},
{"columns":["id","value","created_at","updated_at"],"rows":[[2,null,{"clock_offset_us":-11041},{"clock_offset_us":-11041}]],"sql_ref":"insertAgentUserPreferences_c3ef41f"},
{"columns":["id","value","created_at","updated_at"],"rows":[[3,null,{"clock_offset_us":-11041},{"clock_offset_us":-11041}]],"sql_ref":"insertAgentUserPreferences_e0aa3bd"},
{"columns":["count"],"rows":[[6]],"sql_ref":"selectStatement_215d73f"},
{"sql_ref":"selectStatement_affd41a","columns_ref":"statementFields_e2b69be","rows":[
  [11,"","Pinned LLM-Wiki",null,"1c680c98-5dc1-5000-81b0-72d2226aff5c",false,null,{"clock_offset_us":-11041},{"time":"2026-11-13T14:45:14.138173Z"},"4d9f6799-f58a-52f3-bdd0-b9b803d37a9b","user","llmwiki",true,{"clock_offset_us":-11041},false],
  [12,"","Pinned Langflow",null,"36d1e66f-53f8-5706-b8e4-b14a6d8be718",false,null,{"clock_offset_us":-11041},{"time":"2026-11-13T15:35:14.138173Z"},"4d9f6799-f58a-52f3-bdd0-b9b803d37a9b","user","langflow",true,{"clock_offset_us":-11041},false]
]},
{"columns":["count"],"rows":[[6]],"sql_ref":"selectStatement_215d73f"},
{"sql_ref":"selectStatement_1514de5","columns_ref":"statementFields_e2b69be","rows":[
  [13,"","Newer LLM-Wiki",null,"96108789-a1f6-5b81-9bb6-1efa6f07643b",false,null,{"clock_offset_us":-11041},{"time":"2026-11-13T15:25:14.138173Z"},"4d9f6799-f58a-52f3-bdd0-b9b803d37a9b","user","llmwiki",false,null,false],
  [14,"","Older LLM-Wiki",null,"9452fee5-c9a8-5f4f-9608-25a3486026fd",false,null,{"clock_offset_us":-11041},{"time":"2026-11-13T14:55:14.138173Z"},"4d9f6799-f58a-52f3-bdd0-b9b803d37a9b","user","llmwiki",false,null,false]
]},
{"columns":["count"],"rows":[[6]],"sql_ref":"selectStatement_215d73f"},
{"sql_ref":"selectStatement_9391da3","columns_ref":"statementFields_e2b69be","rows":[
  [15,"","Langflow",null,"3b24667a-6657-5da9-9043-b8e39666ddd3",false,null,{"clock_offset_us":-11041},{"time":"2026-11-13T15:15:14.138173Z"},"4d9f6799-f58a-52f3-bdd0-b9b803d37a9b","user","langflow",false,null,false],
  [16,"","Unknown",null,"974aa641-c03b-568b-be9e-6a151cf3b434",false,null,{"clock_offset_us":-11041},{"time":"2026-11-13T15:40:14.138173Z"},"4d9f6799-f58a-52f3-bdd0-b9b803d37a9b","user","future",false,null,false]
]}
]`,
			"saas": `[
{"tx":"begin"},
{"rows":[[11,"user",null,null,{"clock_offset_us":-11041},{"clock_offset_us":-11041}]],"sql_ref":"insertAgentKnowledgeBases_8743ccb","columns_ref":"agentKnowledgeBasesFields_d652231"},
{"tx":"commit"},
{"affected":1,"bindings":[{"kind":"timestamp","value":"2026-11-13 14:45:14.138173+00:00"}],"sql_ref":"updateStatement_3bcfa55"},
{"tx":"begin"},
{"rows":[[12,"user",null,null,{"clock_offset_us":-11041},{"clock_offset_us":-11041}]],"sql_ref":"insertAgentKnowledgeBases_fd808af","columns_ref":"agentKnowledgeBasesFields_d652231"},
{"tx":"commit"},
{"affected":1,"sql":"UPDATE agent_knowledge_bases SET updated_at = '{{timestamp}}' WHERE id = 12","bindings":[{"kind":"timestamp","value":"2026-11-13 15:35:14.138173+00:00"}]},
{"tx":"begin"},
{"rows":[[13,"user",null,null,{"clock_offset_us":-11041},{"clock_offset_us":-11041}]],"sql_ref":"insertAgentKnowledgeBases_7256e32","columns_ref":"agentKnowledgeBasesFields_d652231"},
{"tx":"commit"},
{"affected":1,"sql":"UPDATE agent_knowledge_bases SET updated_at = '{{timestamp}}' WHERE id = 13","bindings":[{"kind":"timestamp","value":"2026-11-13 15:25:14.138173+00:00"}]},
{"tx":"begin"},
{"rows":[[14,"user",null,null,{"clock_offset_us":-11041},{"clock_offset_us":-11041}]],"sql_ref":"insertAgentKnowledgeBases_d19fca5","columns_ref":"agentKnowledgeBasesFields_d652231"},
{"tx":"commit"},
{"affected":1,"sql":"UPDATE agent_knowledge_bases SET updated_at = '{{timestamp}}' WHERE id = 14","bindings":[{"kind":"timestamp","value":"2026-11-13 14:55:14.138173+00:00"}]},
{"tx":"begin"},
{"rows":[[15,"user",null,null,{"clock_offset_us":-11041},{"clock_offset_us":-11041}]],"sql_ref":"insertAgentKnowledgeBases_a074e0d","columns_ref":"agentKnowledgeBasesFields_d652231"},
{"tx":"commit"},
{"affected":1,"sql":"UPDATE agent_knowledge_bases SET updated_at = '{{timestamp}}' WHERE id = 15","bindings":[{"kind":"timestamp","value":"2026-11-13 15:15:14.138173+00:00"}]},
{"tx":"begin"},
{"rows":[[16,"user",null,null,{"clock_offset_us":-11041},{"clock_offset_us":-11041}]],"sql_ref":"insertAgentKnowledgeBases_f42af5f","columns_ref":"agentKnowledgeBasesFields_d652231"},
{"tx":"commit"},
{"affected":1,"sql":"UPDATE agent_knowledge_bases SET updated_at = '{{timestamp}}' WHERE id = 16","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:14.138173+00:00"}]},
{"columns":["id","value","created_at","updated_at"],"rows":[[2,null,{"clock_offset_us":-11041},{"clock_offset_us":-11041}]],"sql_ref":"insertAgentUserPreferences_c3ef41f"},
{"columns":["id","value","created_at","updated_at"],"rows":[[3,null,{"clock_offset_us":-11041},{"clock_offset_us":-11041}]],"sql_ref":"insertAgentUserPreferences_e0aa3bd"},
{"columns":["count"],"rows":[[6]],"sql_ref":"selectStatement_215d73f"},
{"sql_ref":"selectStatement_affd41a","columns_ref":"statementFields_e2b69be","rows":[
  [11,"","Pinned LLM-Wiki",null,"1c680c98-5dc1-5000-81b0-72d2226aff5c",false,null,{"clock_offset_us":-11041},{"time":"2026-11-13T14:45:14.138173Z"},"4d9f6799-f58a-52f3-bdd0-b9b803d37a9b","user","llmwiki",true,{"clock_offset_us":-11041},false],
  [12,"","Pinned Langflow",null,"36d1e66f-53f8-5706-b8e4-b14a6d8be718",false,null,{"clock_offset_us":-11041},{"time":"2026-11-13T15:35:14.138173Z"},"4d9f6799-f58a-52f3-bdd0-b9b803d37a9b","user","langflow",true,{"clock_offset_us":-11041},false]
]},
{"columns":["count"],"rows":[[6]],"sql_ref":"selectStatement_215d73f"},
{"sql_ref":"selectStatement_1514de5","columns_ref":"statementFields_e2b69be","rows":[
  [13,"","Newer LLM-Wiki",null,"96108789-a1f6-5b81-9bb6-1efa6f07643b",false,null,{"clock_offset_us":-11041},{"time":"2026-11-13T15:25:14.138173Z"},"4d9f6799-f58a-52f3-bdd0-b9b803d37a9b","user","llmwiki",false,null,false],
  [14,"","Older LLM-Wiki",null,"9452fee5-c9a8-5f4f-9608-25a3486026fd",false,null,{"clock_offset_us":-11041},{"time":"2026-11-13T14:55:14.138173Z"},"4d9f6799-f58a-52f3-bdd0-b9b803d37a9b","user","llmwiki",false,null,false]
]},
{"columns":["count"],"rows":[[6]],"sql_ref":"selectStatement_215d73f"},
{"sql_ref":"selectStatement_9391da3","columns_ref":"statementFields_e2b69be","rows":[
  [15,"","Langflow",null,"3b24667a-6657-5da9-9043-b8e39666ddd3",false,null,{"clock_offset_us":-11041},{"time":"2026-11-13T15:15:14.138173Z"},"4d9f6799-f58a-52f3-bdd0-b9b803d37a9b","user","langflow",false,null,false],
  [16,"","Unknown",null,"974aa641-c03b-568b-be9e-6a151cf3b434",false,null,{"clock_offset_us":-11041},{"time":"2026-11-13T15:40:14.138173Z"},"4d9f6799-f58a-52f3-bdd0-b9b803d37a9b","user","future",false,null,false]
]}
]`,
		},
		"TestAgentKnowledgeBaseStore_List_OrderByUpdatedAt": {
			"default": `[
{"tx":"begin"},
{"rows":[[10,"user","langflow",null,{"time":"2026-11-05T13:58:18.029385Z"},{"time":"2026-11-05T13:58:18.029385Z"}]],"sql_ref":"insertAgentKnowledgeBases_3bb64a6","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[11,"user","langflow",null,{"time":"2026-11-05T13:58:18.029385Z"},{"time":"2026-11-05T13:58:18.029385Z"}]],"sql_ref":"insertAgentKnowledgeBases_4e6949a","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"bindings":[{"kind":"timestamp","value":"2026-11-05 12:58:18.032104+00:00"}],"affected":1,"sql_ref":"updateStatement_3bcfa55"},
{"tx":"begin"},
{"sql":"UPDATE \"agent_knowledge_bases\" AS \"agent_knowledge_base\" SET \"user_uuid\" = '', \"ns_uuid\" = '869919e0-cb0a-5981-a2d9-b7483a7dbeb5', \"namespace_type\" = 'user', \"type\" = 'langflow', \"name\" = 'Updated First Knowledge Base', \"description\" = 'First description', \"content_id\" = '8a8fb4c1-41dd-5c63-afb7-ed15bce87971', \"metadata\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE (id = 10)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:18.032594+00:00"}],"affected":1},
{"tx":"commit"},
{"sql":"UPDATE agent_knowledge_bases SET updated_at = '{{timestamp}}' WHERE id = 10","bindings":[{"kind":"timestamp","value":"2026-11-05 12:59:18.032104+00:00"}],"affected":1},
{"sql":"SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '869919e0-cb0a-5981-a2d9-b7483a7dbeb5' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = '869919e0-cb0a-5981-a2d9-b7483a7dbeb5' OR akb.public = TRUE)","columns":["count"],"rows":[[2]]},
{"sql":"SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '869919e0-cb0a-5981-a2d9-b7483a7dbeb5' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = '869919e0-cb0a-5981-a2d9-b7483a7dbeb5' OR akb.public = TRUE) ORDER BY (pin_pref.id IS NOT NULL) DESC, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10","columns_ref":"statementFields_acb06c0","rows":[
  [10,"","Updated First Knowledge Base","First description","8a8fb4c1-41dd-5c63-afb7-ed15bce87971",false,null,{"time":"2026-11-05T13:58:18.029385Z"},{"time":"2026-11-05T12:59:18.032104Z"},"869919e0-cb0a-5981-a2d9-b7483a7dbeb5","user","langflow",false,null],
  [11,"","Second Knowledge Base","Second description","6727dc45-c373-5732-96be-30477ff1db01",false,null,{"time":"2026-11-05T13:58:18.029385Z"},{"time":"2026-11-05T12:58:18.032104Z"},"869919e0-cb0a-5981-a2d9-b7483a7dbeb5","user","langflow",false,null]
]}
]`,
			"ee": `[
{"tx":"begin"},
{"rows":[[7,"user","langflow",null,{"clock_offset_us":-7603},{"clock_offset_us":-7603}]],"sql_ref":"insertAgentKnowledgeBases_3bb64a6","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[8,"user","langflow",null,{"clock_offset_us":-7603},{"clock_offset_us":-7603}]],"sql_ref":"insertAgentKnowledgeBases_4e6949a","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"affected":1,"sql":"UPDATE agent_knowledge_bases SET updated_at = '{{timestamp}}' WHERE id = 8","bindings":[{"kind":"timestamp","value":"2026-11-13 14:45:14.122194+00:00"}]},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"timestamp","value":"2026-11-13 15:45:14.122715+00:00"}],"sql_ref":"updateAgentKnowledgeBases_9f0c929"},
{"tx":"commit"},
{"affected":1,"sql":"UPDATE agent_knowledge_bases SET updated_at = '{{timestamp}}' WHERE id = 7","bindings":[{"kind":"timestamp","value":"2026-11-13 14:46:14.122194+00:00"}]},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectStatement_4a03a76"},
{"sql_ref":"selectStatement_b779360","columns_ref":"statementFields_e2b69be","rows":[
  [7,"","Updated First Knowledge Base","First description","8a8fb4c1-41dd-5c63-afb7-ed15bce87971",false,null,{"clock_offset_us":-7603},{"time":"2026-11-13T14:46:14.122194Z"},"869919e0-cb0a-5981-a2d9-b7483a7dbeb5","user","langflow",false,null,false],
  [8,"","Second Knowledge Base","Second description","6727dc45-c373-5732-96be-30477ff1db01",false,null,{"clock_offset_us":-7603},{"time":"2026-11-13T14:45:14.122194Z"},"869919e0-cb0a-5981-a2d9-b7483a7dbeb5","user","langflow",false,null,false]
]}
]`,
			"saas": `[
{"tx":"begin"},
{"rows":[[7,"user","langflow",null,{"clock_offset_us":-7603},{"clock_offset_us":-7603}]],"sql_ref":"insertAgentKnowledgeBases_3bb64a6","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[8,"user","langflow",null,{"clock_offset_us":-7603},{"clock_offset_us":-7603}]],"sql_ref":"insertAgentKnowledgeBases_4e6949a","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"affected":1,"sql":"UPDATE agent_knowledge_bases SET updated_at = '{{timestamp}}' WHERE id = 8","bindings":[{"kind":"timestamp","value":"2026-11-13 14:45:14.122194+00:00"}]},
{"tx":"begin"},
{"affected":1,"bindings":[{"kind":"timestamp","value":"2026-11-13 15:45:14.122715+00:00"}],"sql_ref":"updateAgentKnowledgeBases_9f0c929"},
{"tx":"commit"},
{"affected":1,"sql":"UPDATE agent_knowledge_bases SET updated_at = '{{timestamp}}' WHERE id = 7","bindings":[{"kind":"timestamp","value":"2026-11-13 14:46:14.122194+00:00"}]},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectStatement_4a03a76"},
{"sql_ref":"selectStatement_b779360","columns_ref":"statementFields_e2b69be","rows":[
  [7,"","Updated First Knowledge Base","First description","8a8fb4c1-41dd-5c63-afb7-ed15bce87971",false,null,{"clock_offset_us":-7603},{"time":"2026-11-13T14:46:14.122194Z"},"869919e0-cb0a-5981-a2d9-b7483a7dbeb5","user","langflow",false,null,false],
  [8,"","Second Knowledge Base","Second description","6727dc45-c373-5732-96be-30477ff1db01",false,null,{"clock_offset_us":-7603},{"time":"2026-11-13T14:45:14.122194Z"},"869919e0-cb0a-5981-a2d9-b7483a7dbeb5","user","langflow",false,null,false]
]}
]`,
		},
		"TestAgentKnowledgeBaseStore_List_WithFilters": {
			"default": `[
{"tx":"begin"},
{"rows":[[5,"user","langflow",null,{"time":"2026-11-05T13:58:17.910418Z"},{"time":"2026-11-05T13:58:17.910418Z"}]],"sql_ref":"insertAgentKnowledgeBases_45469ad","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["id","namespace_type","metadata","created_at","updated_at"],"rows":[[6,"user",null,{"time":"2026-11-05T13:58:17.910418Z"},{"time":"2026-11-05T13:58:17.910418Z"}]],"sql_ref":"insertAgentKnowledgeBases_f2a8c27"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[7,"user","langflow",null,{"time":"2026-11-05T13:58:17.910418Z"},{"time":"2026-11-05T13:58:17.910418Z"}]],"sql_ref":"insertAgentKnowledgeBases_1495a0e","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"sql":"SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '83bd2e49-4863-53c3-98a6-c5ab1e2673a4' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.id IN (6))","columns":["count"],"rows":[[1]]},
{"sql":"SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '83bd2e49-4863-53c3-98a6-c5ab1e2673a4' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.id IN (6)) ORDER BY (pin_pref.id IS NOT NULL) DESC, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10","rows":[[6,"","Go Knowledge Base","A knowledge base for Go programming","896329de-fe44-5112-8d16-945d9d9a4cde",true,null,{"time":"2026-11-05T13:58:17.910418Z"},{"time":"2026-11-05T13:58:17.910418Z"},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","llmwiki",false,null]],"columns_ref":"statementFields_acb06c0"},
{"sql":"SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (FALSE)","columns":["count"],"rows":[[0]]},
{"sql":"SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (FALSE) ORDER BY (pin_pref.id IS NOT NULL) DESC, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10","columns_ref":"statementFields_acb06c0"},
{"sql":"SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (LOWER(akb.name) LIKE LOWER('%Python%') OR LOWER(akb.description) LIKE LOWER('%Python%'))","columns":["count"],"rows":[[2]]},
{"sql":"SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (LOWER(akb.name) LIKE LOWER('%Python%') OR LOWER(akb.description) LIKE LOWER('%Python%')) ORDER BY (pin_pref.id IS NOT NULL) DESC, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10","columns_ref":"statementFields_acb06c0","rows":[
  [7,"","Another Python KB","Another Python knowledge base","5d5ad374-b938-56a8-a90e-91d89dbccfa8",false,null,{"time":"2026-11-05T13:58:17.910418Z"},{"time":"2026-11-05T13:58:17.910418Z"},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","langflow",false,null],
  [5,"","Python Knowledge Base","A knowledge base for Python programming","ec3c33be-989e-5e25-82f1-21a148396641",false,null,{"time":"2026-11-05T13:58:17.910418Z"},{"time":"2026-11-05T13:58:17.910418Z"},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","langflow",false,null]
]},
{"sql":"SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (LOWER(akb.name) LIKE LOWER('%programming%') OR LOWER(akb.description) LIKE LOWER('%programming%'))","columns":["count"],"rows":[[2]]},
{"sql":"SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (LOWER(akb.name) LIKE LOWER('%programming%') OR LOWER(akb.description) LIKE LOWER('%programming%')) ORDER BY (pin_pref.id IS NOT NULL) DESC, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10","columns_ref":"statementFields_acb06c0","rows":[
  [6,"","Go Knowledge Base","A knowledge base for Go programming","896329de-fe44-5112-8d16-945d9d9a4cde",true,null,{"time":"2026-11-05T13:58:17.910418Z"},{"time":"2026-11-05T13:58:17.910418Z"},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","llmwiki",false,null],
  [5,"","Python Knowledge Base","A knowledge base for Python programming","ec3c33be-989e-5e25-82f1-21a148396641",false,null,{"time":"2026-11-05T13:58:17.910418Z"},{"time":"2026-11-05T13:58:17.910418Z"},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","langflow",false,null]
]},
{"sql":"SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (akb.public = TRUE)","columns":["count"],"rows":[[1]]},
{"sql":"SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (akb.public = TRUE) ORDER BY (pin_pref.id IS NOT NULL) DESC, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10","rows":[[6,"","Go Knowledge Base","A knowledge base for Go programming","896329de-fe44-5112-8d16-945d9d9a4cde",true,null,{"time":"2026-11-05T13:58:17.910418Z"},{"time":"2026-11-05T13:58:17.910418Z"},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","llmwiki",false,null]],"columns_ref":"statementFields_acb06c0"},
{"sql":"SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (akb.type = 'llmwiki')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (akb.type = 'llmwiki') ORDER BY (pin_pref.id IS NOT NULL) DESC, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10","rows":[[6,"","Go Knowledge Base","A knowledge base for Go programming","896329de-fe44-5112-8d16-945d9d9a4cde",true,null,{"time":"2026-11-05T13:58:17.910418Z"},{"time":"2026-11-05T13:58:17.910418Z"},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","llmwiki",false,null]],"columns_ref":"statementFields_acb06c0"},
{"sql":"SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b')","columns":["count"],"rows":[[3]]},
{"sql":"SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b') ORDER BY (pin_pref.id IS NOT NULL) DESC, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10","columns_ref":"statementFields_acb06c0","rows":[
  [6,"","Go Knowledge Base","A knowledge base for Go programming","896329de-fe44-5112-8d16-945d9d9a4cde",true,null,{"time":"2026-11-05T13:58:17.910418Z"},{"time":"2026-11-05T13:58:17.910418Z"},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","llmwiki",false,null],
  [7,"","Another Python KB","Another Python knowledge base","5d5ad374-b938-56a8-a90e-91d89dbccfa8",false,null,{"time":"2026-11-05T13:58:17.910418Z"},{"time":"2026-11-05T13:58:17.910418Z"},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","langflow",false,null],
  [5,"","Python Knowledge Base","A knowledge base for Python programming","ec3c33be-989e-5e25-82f1-21a148396641",false,null,{"time":"2026-11-05T13:58:17.910418Z"},{"time":"2026-11-05T13:58:17.910418Z"},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","langflow",false,null]
]},
{"sql":"SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (akb.ns_uuid != 'b1a204a7-c731-5887-92ce-c80f56d10d2b')","columns":["count"],"rows":[[0]]},
{"sql":"SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (akb.ns_uuid != 'b1a204a7-c731-5887-92ce-c80f56d10d2b') ORDER BY (pin_pref.id IS NOT NULL) DESC, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10","columns_ref":"statementFields_acb06c0"},
{"sql":"SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (LOWER(akb.name) LIKE LOWER('%Go%') OR LOWER(akb.description) LIKE LOWER('%Go%')) AND (akb.public = TRUE)","columns":["count"],"rows":[[1]]},
{"sql":"SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) AND (LOWER(akb.name) LIKE LOWER('%Go%') OR LOWER(akb.description) LIKE LOWER('%Go%')) AND (akb.public = TRUE) ORDER BY (pin_pref.id IS NOT NULL) DESC, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10","rows":[[6,"","Go Knowledge Base","A knowledge base for Go programming","896329de-fe44-5112-8d16-945d9d9a4cde",true,null,{"time":"2026-11-05T13:58:17.910418Z"},{"time":"2026-11-05T13:58:17.910418Z"},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","llmwiki",false,null]],"columns_ref":"statementFields_acb06c0"},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectStatement_cc9574e"},
{"sql":"SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) ORDER BY (pin_pref.id IS NOT NULL) DESC, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 2","columns_ref":"statementFields_acb06c0","rows":[
  [6,"","Go Knowledge Base","A knowledge base for Go programming","896329de-fe44-5112-8d16-945d9d9a4cde",true,null,{"time":"2026-11-05T13:58:17.910418Z"},{"time":"2026-11-05T13:58:17.910418Z"},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","llmwiki",false,null],
  [7,"","Another Python KB","Another Python knowledge base","5d5ad374-b938-56a8-a90e-91d89dbccfa8",false,null,{"time":"2026-11-05T13:58:17.910418Z"},{"time":"2026-11-05T13:58:17.910418Z"},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","langflow",false,null]
]},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectStatement_cc9574e"},
{"sql":"SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b1a204a7-c731-5887-92ce-c80f56d10d2b' OR akb.public = TRUE) ORDER BY (pin_pref.id IS NOT NULL) DESC, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 2 OFFSET 2","rows":[[5,"","Python Knowledge Base","A knowledge base for Python programming","ec3c33be-989e-5e25-82f1-21a148396641",false,null,{"time":"2026-11-05T13:58:17.910418Z"},{"time":"2026-11-05T13:58:17.910418Z"},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","langflow",false,null]],"columns_ref":"statementFields_acb06c0"}
]`,
			"ee": `[
{"tx":"begin"},
{"rows":[[4,"user","langflow",null,{"clock_offset_us":-11004},{"clock_offset_us":-11004}]],"sql_ref":"insertAgentKnowledgeBases_45469ad","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["id","namespace_type","metadata","created_at","updated_at"],"rows":[[5,"user",null,{"clock_offset_us":-11004},{"clock_offset_us":-11004}]],"sql_ref":"insertAgentKnowledgeBases_f2a8c27"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[6,"user","langflow",null,{"clock_offset_us":-11004},{"clock_offset_us":-11004}]],"sql_ref":"insertAgentKnowledgeBases_1495a0e","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_e9f6307"},
{"rows":[[5,"","Go Knowledge Base","A knowledge base for Go programming","896329de-fe44-5112-8d16-945d9d9a4cde",true,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","llmwiki",false,null,false]],"sql_ref":"selectStatement_71d6f83","columns_ref":"statementFields_e2b69be"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_00d0d76"},
{"rows":[],"sql_ref":"selectStatement_7f08204","columns_ref":"statementFields_e2b69be"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectStatement_e87ac14"},
{"sql_ref":"selectStatement_07f9630","columns_ref":"statementFields_e2b69be","rows":[
  [6,"","Another Python KB","Another Python knowledge base","5d5ad374-b938-56a8-a90e-91d89dbccfa8",false,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","langflow",false,null,false],
  [4,"","Python Knowledge Base","A knowledge base for Python programming","ec3c33be-989e-5e25-82f1-21a148396641",false,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","langflow",false,null,false]
]},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectStatement_e0d1642"},
{"sql_ref":"selectStatement_673d4f5","columns_ref":"statementFields_e2b69be","rows":[
  [5,"","Go Knowledge Base","A knowledge base for Go programming","896329de-fe44-5112-8d16-945d9d9a4cde",true,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","llmwiki",false,null,false],
  [4,"","Python Knowledge Base","A knowledge base for Python programming","ec3c33be-989e-5e25-82f1-21a148396641",false,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","langflow",false,null,false]
]},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_ee54a41"},
{"rows":[[5,"","Go Knowledge Base","A knowledge base for Go programming","896329de-fe44-5112-8d16-945d9d9a4cde",true,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","llmwiki",false,null,false]],"sql_ref":"selectStatement_ab57476","columns_ref":"statementFields_e2b69be"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_740e5e1"},
{"rows":[[5,"","Go Knowledge Base","A knowledge base for Go programming","896329de-fe44-5112-8d16-945d9d9a4cde",true,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","llmwiki",false,null,false]],"sql_ref":"selectStatement_9ac2141","columns_ref":"statementFields_e2b69be"},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectStatement_c2cc315"},
{"sql_ref":"selectStatement_f54404d","columns_ref":"statementFields_e2b69be","rows":[
  [5,"","Go Knowledge Base","A knowledge base for Go programming","896329de-fe44-5112-8d16-945d9d9a4cde",true,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","llmwiki",false,null,false],
  [6,"","Another Python KB","Another Python knowledge base","5d5ad374-b938-56a8-a90e-91d89dbccfa8",false,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","langflow",false,null,false],
  [4,"","Python Knowledge Base","A knowledge base for Python programming","ec3c33be-989e-5e25-82f1-21a148396641",false,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","langflow",false,null,false]
]},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_b53b3c3"},
{"rows":[],"sql_ref":"selectStatement_5ca2b8b","columns_ref":"statementFields_e2b69be"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_9528352"},
{"rows":[[5,"","Go Knowledge Base","A knowledge base for Go programming","896329de-fe44-5112-8d16-945d9d9a4cde",true,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","llmwiki",false,null,false]],"sql_ref":"selectStatement_44cd0b6","columns_ref":"statementFields_e2b69be"},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectStatement_c593b50"},
{"sql_ref":"selectStatement_b7c186a","columns_ref":"statementFields_e2b69be","rows":[
  [5,"","Go Knowledge Base","A knowledge base for Go programming","896329de-fe44-5112-8d16-945d9d9a4cde",true,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","llmwiki",false,null,false],
  [6,"","Another Python KB","Another Python knowledge base","5d5ad374-b938-56a8-a90e-91d89dbccfa8",false,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","langflow",false,null,false]
]},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectStatement_c593b50"},
{"rows":[[4,"","Python Knowledge Base","A knowledge base for Python programming","ec3c33be-989e-5e25-82f1-21a148396641",false,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","langflow",false,null,false]],"sql_ref":"selectStatement_59e5ecb","columns_ref":"statementFields_e2b69be"}
]`,
			"saas": `[
{"tx":"begin"},
{"rows":[[4,"user","langflow",null,{"clock_offset_us":-11004},{"clock_offset_us":-11004}]],"sql_ref":"insertAgentKnowledgeBases_45469ad","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["id","namespace_type","metadata","created_at","updated_at"],"rows":[[5,"user",null,{"clock_offset_us":-11004},{"clock_offset_us":-11004}]],"sql_ref":"insertAgentKnowledgeBases_f2a8c27"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[6,"user","langflow",null,{"clock_offset_us":-11004},{"clock_offset_us":-11004}]],"sql_ref":"insertAgentKnowledgeBases_1495a0e","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_e9f6307"},
{"rows":[[5,"","Go Knowledge Base","A knowledge base for Go programming","896329de-fe44-5112-8d16-945d9d9a4cde",true,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","llmwiki",false,null,false]],"sql_ref":"selectStatement_71d6f83","columns_ref":"statementFields_e2b69be"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_00d0d76"},
{"rows":[],"sql_ref":"selectStatement_7f08204","columns_ref":"statementFields_e2b69be"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectStatement_e87ac14"},
{"sql_ref":"selectStatement_07f9630","columns_ref":"statementFields_e2b69be","rows":[
  [6,"","Another Python KB","Another Python knowledge base","5d5ad374-b938-56a8-a90e-91d89dbccfa8",false,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","langflow",false,null,false],
  [4,"","Python Knowledge Base","A knowledge base for Python programming","ec3c33be-989e-5e25-82f1-21a148396641",false,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","langflow",false,null,false]
]},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectStatement_e0d1642"},
{"sql_ref":"selectStatement_673d4f5","columns_ref":"statementFields_e2b69be","rows":[
  [5,"","Go Knowledge Base","A knowledge base for Go programming","896329de-fe44-5112-8d16-945d9d9a4cde",true,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","llmwiki",false,null,false],
  [4,"","Python Knowledge Base","A knowledge base for Python programming","ec3c33be-989e-5e25-82f1-21a148396641",false,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","langflow",false,null,false]
]},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_ee54a41"},
{"rows":[[5,"","Go Knowledge Base","A knowledge base for Go programming","896329de-fe44-5112-8d16-945d9d9a4cde",true,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","llmwiki",false,null,false]],"sql_ref":"selectStatement_ab57476","columns_ref":"statementFields_e2b69be"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_740e5e1"},
{"rows":[[5,"","Go Knowledge Base","A knowledge base for Go programming","896329de-fe44-5112-8d16-945d9d9a4cde",true,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","llmwiki",false,null,false]],"sql_ref":"selectStatement_9ac2141","columns_ref":"statementFields_e2b69be"},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectStatement_c2cc315"},
{"sql_ref":"selectStatement_f54404d","columns_ref":"statementFields_e2b69be","rows":[
  [5,"","Go Knowledge Base","A knowledge base for Go programming","896329de-fe44-5112-8d16-945d9d9a4cde",true,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","llmwiki",false,null,false],
  [6,"","Another Python KB","Another Python knowledge base","5d5ad374-b938-56a8-a90e-91d89dbccfa8",false,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","langflow",false,null,false],
  [4,"","Python Knowledge Base","A knowledge base for Python programming","ec3c33be-989e-5e25-82f1-21a148396641",false,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","langflow",false,null,false]
]},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectStatement_b53b3c3"},
{"rows":[],"sql_ref":"selectStatement_5ca2b8b","columns_ref":"statementFields_e2b69be"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectStatement_9528352"},
{"rows":[[5,"","Go Knowledge Base","A knowledge base for Go programming","896329de-fe44-5112-8d16-945d9d9a4cde",true,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","llmwiki",false,null,false]],"sql_ref":"selectStatement_44cd0b6","columns_ref":"statementFields_e2b69be"},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectStatement_c593b50"},
{"sql_ref":"selectStatement_b7c186a","columns_ref":"statementFields_e2b69be","rows":[
  [5,"","Go Knowledge Base","A knowledge base for Go programming","896329de-fe44-5112-8d16-945d9d9a4cde",true,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","llmwiki",false,null,false],
  [6,"","Another Python KB","Another Python knowledge base","5d5ad374-b938-56a8-a90e-91d89dbccfa8",false,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","langflow",false,null,false]
]},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectStatement_c593b50"},
{"rows":[[4,"","Python Knowledge Base","A knowledge base for Python programming","ec3c33be-989e-5e25-82f1-21a148396641",false,null,{"clock_offset_us":-11004},{"clock_offset_us":-11004},"b1a204a7-c731-5887-92ce-c80f56d10d2b","user","langflow",false,null,false]],"sql_ref":"selectStatement_59e5ecb","columns_ref":"statementFields_e2b69be"}
]`,
		},
		"TestAgentKnowledgeBaseStore_List_WithPinned": {
			"default": `[
{"tx":"begin"},
{"rows":[[16,"user","langflow",null,{"time":"2026-11-05T13:58:18.137507Z"},{"time":"2026-11-05T13:58:18.137507Z"}]],"sql_ref":"insertAgentKnowledgeBases_327310c","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[17,"user","langflow",null,{"time":"2026-11-05T13:58:18.137507Z"},{"time":"2026-11-05T13:58:18.137507Z"}]],"sql_ref":"insertAgentKnowledgeBases_b936c09","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"sql":"INSERT INTO \"agent_user_preferences\" AS \"agent_user_preference\" (\"id\", \"user_uuid\", \"entity_type\", \"entity_id\", \"action\", \"value\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'b5c5d6ca-400e-5be2-933f-998b57ecde8e', 'agent_knowledge_base', '17', 'pin', DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (user_uuid, action, entity_type, entity_id) DO UPDATE SET value = EXCLUDED.value RETURNING \"id\", \"value\", \"created_at\", \"updated_at\"","columns":["id","value","created_at","updated_at"],"rows":[[2,null,{"time":"2026-11-05T13:58:18.137507Z"},{"time":"2026-11-05T13:58:18.137507Z"}]]},
{"sql":"SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b5c5d6ca-400e-5be2-933f-998b57ecde8e' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b5c5d6ca-400e-5be2-933f-998b57ecde8e' OR akb.public = TRUE)","columns":["count"],"rows":[[2]]},
{"sql":"SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b5c5d6ca-400e-5be2-933f-998b57ecde8e' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'b5c5d6ca-400e-5be2-933f-998b57ecde8e' OR akb.public = TRUE) ORDER BY (pin_pref.id IS NOT NULL) DESC, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10","columns_ref":"statementFields_acb06c0","rows":[
  [17,"","Second Knowledge Base","Second description","b69da913-2eec-5f2c-b1fe-d0ae69d2dfa2",false,null,{"time":"2026-11-05T13:58:18.137507Z"},{"time":"2026-11-05T13:58:18.137507Z"},"b5c5d6ca-400e-5be2-933f-998b57ecde8e","user","langflow",true,{"time":"2026-11-05T13:58:18.137507Z"}],
  [16,"","First Knowledge Base","First description","6d2f3524-42d5-5c80-b277-1551c06ad23e",false,null,{"time":"2026-11-05T13:58:18.137507Z"},{"time":"2026-11-05T13:58:18.137507Z"},"b5c5d6ca-400e-5be2-933f-998b57ecde8e","user","langflow",false,null]
]}
]`,
			"ee": `[
{"tx":"begin"},
{"rows":[[9,"user","langflow",null,{"clock_offset_us":-7620},{"clock_offset_us":-7620}]],"sql_ref":"insertAgentKnowledgeBases_327310c","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[10,"user","langflow",null,{"clock_offset_us":-7620},{"clock_offset_us":-7620}]],"sql_ref":"insertAgentKnowledgeBases_b936c09","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"columns":["id","value","created_at","updated_at"],"rows":[[1,null,{"clock_offset_us":-7620},{"clock_offset_us":-7620}]],"sql_ref":"insertAgentUserPreferences_a9d7238"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectStatement_d1c4fc3"},
{"sql_ref":"selectStatement_cffd030","columns_ref":"statementFields_e2b69be","rows":[
  [10,"","Second Knowledge Base","Second description","b69da913-2eec-5f2c-b1fe-d0ae69d2dfa2",false,null,{"clock_offset_us":-7620},{"clock_offset_us":-7620},"b5c5d6ca-400e-5be2-933f-998b57ecde8e","user","langflow",true,{"clock_offset_us":-7620},false],
  [9,"","First Knowledge Base","First description","6d2f3524-42d5-5c80-b277-1551c06ad23e",false,null,{"clock_offset_us":-7620},{"clock_offset_us":-7620},"b5c5d6ca-400e-5be2-933f-998b57ecde8e","user","langflow",false,null,false]
]}
]`,
			"saas": `[
{"tx":"begin"},
{"rows":[[9,"user","langflow",null,{"clock_offset_us":-7620},{"clock_offset_us":-7620}]],"sql_ref":"insertAgentKnowledgeBases_327310c","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[10,"user","langflow",null,{"clock_offset_us":-7620},{"clock_offset_us":-7620}]],"sql_ref":"insertAgentKnowledgeBases_b936c09","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"columns":["id","value","created_at","updated_at"],"rows":[[1,null,{"clock_offset_us":-7620},{"clock_offset_us":-7620}]],"sql_ref":"insertAgentUserPreferences_a9d7238"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectStatement_d1c4fc3"},
{"sql_ref":"selectStatement_cffd030","columns_ref":"statementFields_e2b69be","rows":[
  [10,"","Second Knowledge Base","Second description","b69da913-2eec-5f2c-b1fe-d0ae69d2dfa2",false,null,{"clock_offset_us":-7620},{"clock_offset_us":-7620},"b5c5d6ca-400e-5be2-933f-998b57ecde8e","user","langflow",true,{"clock_offset_us":-7620},false],
  [9,"","First Knowledge Base","First description","6d2f3524-42d5-5c80-b277-1551c06ad23e",false,null,{"clock_offset_us":-7620},{"clock_offset_us":-7620},"b5c5d6ca-400e-5be2-933f-998b57ecde8e","user","langflow",false,null,false]
]}
]`,
		},
		"TestAgentKnowledgeBaseStore_List_WithPublicAndPrivate": {
			"default": `[
{"tx":"begin"},
{"rows":[[2,"user","langflow",null,{"time":"2026-11-05T13:58:17.798216Z"},{"time":"2026-11-05T13:58:17.798216Z"}]],"sql_ref":"insertAgentKnowledgeBases_811bed9","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[3,"user","langflow",null,{"time":"2026-11-05T13:58:17.798216Z"},{"time":"2026-11-05T13:58:17.798216Z"}]],"sql_ref":"insertAgentKnowledgeBases_85b26aa","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[4,"user","langflow",null,{"time":"2026-11-05T13:58:17.798216Z"},{"time":"2026-11-05T13:58:17.798216Z"}]],"sql_ref":"insertAgentKnowledgeBases_886a076","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"sql":"SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'a2dd8957-b5a6-5593-840b-f6219dd5b4ab' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'a2dd8957-b5a6-5593-840b-f6219dd5b4ab' OR akb.public = TRUE)","columns":["count"],"rows":[[2]]},
{"sql":"SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'a2dd8957-b5a6-5593-840b-f6219dd5b4ab' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'a2dd8957-b5a6-5593-840b-f6219dd5b4ab' OR akb.public = TRUE) ORDER BY (pin_pref.id IS NOT NULL) DESC, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10","columns_ref":"statementFields_acb06c0","rows":[
  [3,"","Public Knowledge Base","Public knowledge base description","4d24943b-ed66-506a-af9b-5f46c40d99f3",true,null,{"time":"2026-11-05T13:58:17.798216Z"},{"time":"2026-11-05T13:58:17.798216Z"},"a2dd8957-b5a6-5593-840b-f6219dd5b4ab","user","langflow",false,null],
  [2,"","Private Knowledge Base","Private knowledge base description","97025dcb-6f49-5751-b92a-311976cf6ef9",false,null,{"time":"2026-11-05T13:58:17.798216Z"},{"time":"2026-11-05T13:58:17.798216Z"},"a2dd8957-b5a6-5593-840b-f6219dd5b4ab","user","langflow",false,null]
]},
{"sql":"SELECT count(*) FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'd489e9ba-4460-5bd9-aa13-a653094ac083' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'd489e9ba-4460-5bd9-aa13-a653094ac083' OR akb.public = TRUE)","columns":["count"],"rows":[[2]]},
{"sql":"SELECT akb.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at FROM agent_knowledge_bases AS akb LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'd489e9ba-4460-5bd9-aa13-a653094ac083' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_knowledge_base' AND pin_pref.entity_id = CAST(akb.id AS TEXT) WHERE (akb.ns_uuid = 'd489e9ba-4460-5bd9-aa13-a653094ac083' OR akb.public = TRUE) ORDER BY (pin_pref.id IS NOT NULL) DESC, CASE akb.type WHEN 'llmwiki' THEN 0 WHEN 'langflow' THEN 1 ELSE 2 END, akb.updated_at DESC, akb.id DESC LIMIT 10","columns_ref":"statementFields_acb06c0","rows":[
  [4,"","User2 Knowledge Base","User2 knowledge base description","b839a8ea-a416-5447-be3c-6395f8a587cf",false,null,{"time":"2026-11-05T13:58:17.798216Z"},{"time":"2026-11-05T13:58:17.798216Z"},"d489e9ba-4460-5bd9-aa13-a653094ac083","user","langflow",false,null],
  [3,"","Public Knowledge Base","Public knowledge base description","4d24943b-ed66-506a-af9b-5f46c40d99f3",true,null,{"time":"2026-11-05T13:58:17.798216Z"},{"time":"2026-11-05T13:58:17.798216Z"},"a2dd8957-b5a6-5593-840b-f6219dd5b4ab","user","langflow",false,null]
]}
]`,
			"ee": `[
{"tx":"begin"},
{"rows":[[1,"user","langflow",null,{"clock_offset_us":-8066},{"clock_offset_us":-8066}]],"sql_ref":"insertAgentKnowledgeBases_811bed9","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[2,"user","langflow",null,{"clock_offset_us":-8066},{"clock_offset_us":-8066}]],"sql_ref":"insertAgentKnowledgeBases_85b26aa","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[3,"user","langflow",null,{"clock_offset_us":-8066},{"clock_offset_us":-8066}]],"sql_ref":"insertAgentKnowledgeBases_886a076","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectStatement_34f9943"},
{"sql_ref":"selectStatement_ae7d98c","columns_ref":"statementFields_e2b69be","rows":[
  [2,"","Public Knowledge Base","Public knowledge base description","4d24943b-ed66-506a-af9b-5f46c40d99f3",true,null,{"clock_offset_us":-8066},{"clock_offset_us":-8066},"a2dd8957-b5a6-5593-840b-f6219dd5b4ab","user","langflow",false,null,false],
  [1,"","Private Knowledge Base","Private knowledge base description","97025dcb-6f49-5751-b92a-311976cf6ef9",false,null,{"clock_offset_us":-8066},{"clock_offset_us":-8066},"a2dd8957-b5a6-5593-840b-f6219dd5b4ab","user","langflow",false,null,false]
]},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectStatement_2288028"},
{"sql_ref":"selectStatement_124d6aa","columns_ref":"statementFields_e2b69be","rows":[
  [3,"","User2 Knowledge Base","User2 knowledge base description","b839a8ea-a416-5447-be3c-6395f8a587cf",false,null,{"clock_offset_us":-8066},{"clock_offset_us":-8066},"d489e9ba-4460-5bd9-aa13-a653094ac083","user","langflow",false,null,false],
  [2,"","Public Knowledge Base","Public knowledge base description","4d24943b-ed66-506a-af9b-5f46c40d99f3",true,null,{"clock_offset_us":-8066},{"clock_offset_us":-8066},"a2dd8957-b5a6-5593-840b-f6219dd5b4ab","user","langflow",false,null,false]
]}
]`,
			"saas": `[
{"tx":"begin"},
{"rows":[[1,"user","langflow",null,{"clock_offset_us":-8066},{"clock_offset_us":-8066}]],"sql_ref":"insertAgentKnowledgeBases_811bed9","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[2,"user","langflow",null,{"clock_offset_us":-8066},{"clock_offset_us":-8066}]],"sql_ref":"insertAgentKnowledgeBases_85b26aa","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[3,"user","langflow",null,{"clock_offset_us":-8066},{"clock_offset_us":-8066}]],"sql_ref":"insertAgentKnowledgeBases_886a076","columns_ref":"agentKnowledgeBasesFields_61e5403"},
{"tx":"commit"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectStatement_34f9943"},
{"sql_ref":"selectStatement_ae7d98c","columns_ref":"statementFields_e2b69be","rows":[
  [2,"","Public Knowledge Base","Public knowledge base description","4d24943b-ed66-506a-af9b-5f46c40d99f3",true,null,{"clock_offset_us":-8066},{"clock_offset_us":-8066},"a2dd8957-b5a6-5593-840b-f6219dd5b4ab","user","langflow",false,null,false],
  [1,"","Private Knowledge Base","Private knowledge base description","97025dcb-6f49-5751-b92a-311976cf6ef9",false,null,{"clock_offset_us":-8066},{"clock_offset_us":-8066},"a2dd8957-b5a6-5593-840b-f6219dd5b4ab","user","langflow",false,null,false]
]},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectStatement_2288028"},
{"sql_ref":"selectStatement_124d6aa","columns_ref":"statementFields_e2b69be","rows":[
  [3,"","User2 Knowledge Base","User2 knowledge base description","b839a8ea-a416-5447-be3c-6395f8a587cf",false,null,{"clock_offset_us":-8066},{"clock_offset_us":-8066},"d489e9ba-4460-5bd9-aa13-a653094ac083","user","langflow",false,null,false],
  [2,"","Public Knowledge Base","Public knowledge base description","4d24943b-ed66-506a-af9b-5f46c40d99f3",true,null,{"clock_offset_us":-8066},{"clock_offset_us":-8066},"a2dd8957-b5a6-5593-840b-f6219dd5b4ab","user","langflow",false,null,false]
]}
]`,
		},
		"TestAgentKnowledgeBaseStore_Update_NonExistent": {
			"default": `[
{"tx":"begin"},
{"sql":"UPDATE \"agent_knowledge_bases\" AS \"agent_knowledge_base\" SET \"user_uuid\" = '', \"ns_uuid\" = '87e89f8c-6a4e-5bdf-8218-1e3e54c26390', \"namespace_type\" = '', \"type\" = '', \"name\" = 'Non-existent Knowledge Base', \"description\" = 'Non-existent knowledge base description', \"content_id\" = 'db21356b-276c-5fd5-929a-77e8239c904f', \"metadata\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE (id = 99999)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:17.838207+00:00"}],"affected":0},
{"tx":"rollback"}
]`,
		},
	},
})
