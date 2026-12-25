package database_test

import (
	"context"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func TestAgentInstanceStore_CRUD(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentInstance)

	ctx := context.TODO()

	store := database.NewAgentInstanceStoreWithDB(db)

	// Test Create
	userUUID := phase4UUID().String()
	instance := &database.AgentInstance{
		TemplateID: 123,
		UserUUID:   userUUID,
		Type:       "langflow",
		ContentID:  "instance-123",
		Public:     false,
	}

	createdInstance, err := store.Create(ctx, instance)
	require.NoError(t, err)
	require.NotZero(t, createdInstance.ID)
	// Update the original instance with the created one for further tests
	*instance = *createdInstance

	// Test FindByID
	foundInstance, err := store.FindByID(ctx, instance.ID)
	require.NoError(t, err)
	require.Equal(t, instance.ID, foundInstance.ID)
	require.Equal(t, instance.TemplateID, foundInstance.TemplateID)
	require.Equal(t, instance.UserUUID, foundInstance.UserUUID)
	require.Equal(t, instance.Type, foundInstance.Type)
	require.Equal(t, instance.ContentID, foundInstance.ContentID)
	require.Equal(t, instance.Public, foundInstance.Public)

	// Test ListByUserUUID
	instances, total, err := store.ListByUserUUID(ctx, userUUID, types.AgentInstanceFilter{}, 10, 1)
	require.NoError(t, err)
	require.Len(t, instances, 7) // 1 user instance + 6 system instances (all public)
	require.Equal(t, 7, total)
	// Find our instance in the results
	found := false
	for _, inst := range instances {
		if inst.ID == instance.ID {
			found = true
			break
		}
	}
	require.True(t, found, "User instance should be found in results")

	// Test Update
	instance.ContentID = "updated-instance-123"
	instance.Public = true
	err = store.Update(ctx, instance)
	require.NoError(t, err)

	// Verify update
	updatedInstance, err := store.FindByID(ctx, instance.ID)
	require.NoError(t, err)
	require.Equal(t, "updated-instance-123", updatedInstance.ContentID)
	require.True(t, updatedInstance.Public)

	// Test Delete
	err = store.Delete(ctx, instance.ID)
	require.NoError(t, err)

	// Verify deletion - FindByID should not find soft-deleted instance
	_, err = store.FindByID(ctx, instance.ID)
	require.Error(t, err)

	// Verify deletion - ListByUserUUID should not include soft-deleted instance
	instances, total, err = store.ListByUserUUID(ctx, userUUID, types.AgentInstanceFilter{}, 10, 1)
	require.NoError(t, err)
	require.Len(t, instances, 6) // Only 6 system instances (all public), deleted instance should not appear
	require.Equal(t, 6, total)
	// Verify deleted instance is not in results
	found = false
	for _, inst := range instances {
		if inst.ID == instance.ID {
			found = true
			break
		}
	}
	require.False(t, found, "Deleted instance should not be found in list results")
}

func TestAgentInstanceStore_ListByUserUUID_WithPublicInstances(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstance)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentInstanceStoreWithDB(db)

	userUUID1 := fixtureUUID().String()
	userUUID2 := fixtureUUID().String()

	// Create private instance for user1
	privateInstance := &database.AgentInstance{
		TemplateID: 1,
		UserUUID:   userUUID1,
		Type:       "langflow",
		ContentID:  "private-instance",
		Public:     false,
	}
	_, err := store.Create(ctx, privateInstance)
	require.NoError(t, err)

	// Create public instance for user1
	publicInstance := &database.AgentInstance{
		TemplateID: 2,
		UserUUID:   userUUID1,
		Type:       "agno",
		ContentID:  "public-instance",
		Public:     true,
	}
	_, err = store.Create(ctx, publicInstance)
	require.NoError(t, err)

	// Create private instance for user2
	user2Instance := &database.AgentInstance{
		TemplateID: 3,
		UserUUID:   userUUID2,
		Type:       "code",
		ContentID:  "user2-instance",
		Public:     false,
	}
	_, err = store.Create(ctx, user2Instance)
	require.NoError(t, err)

	// Test ListByUserUUID for user1 - should return both private and public instances
	instances, total, err := store.ListByUserUUID(ctx, userUUID1, types.AgentInstanceFilter{}, 10, 1)
	require.NoError(t, err)
	require.Len(t, instances, 8) // 2 user instances + 6 system instances (all public)
	require.Equal(t, 8, total)

	// Test ListByUserUUID for user2 - should return only public instance from user1 and private instance from user2
	instances, total, err = store.ListByUserUUID(ctx, userUUID2, types.AgentInstanceFilter{}, 10, 1)
	require.NoError(t, err)
	require.Len(t, instances, 8) // public instance from user1 + private instance from user2 + 6 system instances
	require.Equal(t, 8, total)
}

func TestAgentInstanceStore_NotFound(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstance)
	ctx := context.TODO()

	store := database.NewAgentInstanceStoreWithDB(db)

	// Test FindByID with non-existent ID
	_, err := store.FindByID(ctx, 99999)
	require.Error(t, err)

	// Test ListByUserUUID with non-existent user
	instances, total, err := store.ListByUserUUID(ctx, "non-existent-user", types.AgentInstanceFilter{}, 10, 1)
	require.NoError(t, err)
	require.Len(t, instances, 6) // Only system instances (all public)
	require.Equal(t, 6, total)

}

func TestAgentInstanceStore_Update_NonExistent(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstance)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentInstanceStoreWithDB(db)

	// Test Update with non-existent instance
	nonExistentInstance := &database.AgentInstance{
		PublicationState: "deployed",
		ID:               99999,
		TemplateID:       123,
		UserUUID:         fixtureUUID().String(),
		Type:             "langflow",
		ContentID:        "test-content",
		Public:           false,
	}

	err := store.Update(ctx, nonExistentInstance)
	require.Error(t, err)
}

func TestAgentInstanceStore_Delete_NonExistent(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstance)

	ctx := context.TODO()

	store := database.NewAgentInstanceStoreWithDB(db)

	// Test Delete with non-existent ID
	err := store.Delete(ctx, 99999)
	require.Error(t, err)
}

func TestAgentInstanceStore_MultipleInstancesFromSameTemplate(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstance)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentInstanceStoreWithDB(db)

	userUUID := fixtureUUID().String()
	templateID := int64(200)

	// Create multiple instances from the same template
	instance1 := &database.AgentInstance{
		TemplateID: templateID,
		UserUUID:   userUUID,
		Type:       "langflow",
		ContentID:  "instance-1",
		Public:     false,
	}
	_, err := store.Create(ctx, instance1)
	require.NoError(t, err)

	instance2 := &database.AgentInstance{
		TemplateID: templateID,
		UserUUID:   userUUID,
		Type:       "langflow",
		ContentID:  "instance-2",
		Public:     true,
	}
	_, err = store.Create(ctx, instance2)
	require.NoError(t, err)

	// Test ListByUserUUID - should return both instances
	instances, total, err := store.ListByUserUUID(ctx, userUUID, types.AgentInstanceFilter{}, 10, 1)
	require.NoError(t, err)
	require.Len(t, instances, 8) // 2 user instances + 6 system instances (all public)
	require.Equal(t, 8, total)
}

func TestAgentInstanceStore_ListByUserUUID_WithFilters(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstance)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentInstanceStoreWithDB(db)

	userUUID := fixtureUUID().String()

	// Create instances with different types and names
	instance1 := &database.AgentInstance{
		TemplateID:  1,
		UserUUID:    userUUID,
		Type:        "langflow",
		ContentID:   "langflow-instance",
		Name:        "Langflow Agent",
		Description: "A langflow agent for automation",
		Public:      false,
	}
	_, err := store.Create(ctx, instance1)
	require.NoError(t, err)

	instance2 := &database.AgentInstance{
		TemplateID:  2,
		UserUUID:    userUUID,
		Type:        "agno",
		ContentID:   "agno-instance",
		Name:        "Agno Assistant",
		Description: "An agno assistant for help",
		Public:      false,
	}
	_, err = store.Create(ctx, instance2)
	require.NoError(t, err)

	instance3 := &database.AgentInstance{
		TemplateID:  3,
		UserUUID:    userUUID,
		Type:        "langflow",
		ContentID:   "another-langflow",
		Name:        "Another Langflow",
		Description: "Another langflow instance",
		Public:      false,
	}
	_, err = store.Create(ctx, instance3)
	require.NoError(t, err)

	// Test search filter
	instances, total, err := store.ListByUserUUID(ctx, userUUID, types.AgentInstanceFilter{Search: "langflow"}, 10, 1)
	require.NoError(t, err)
	require.Len(t, instances, 2) // Should find both langflow instances (system instances don't match "langflow")
	require.Equal(t, 2, total)

	// Test type filter
	instances, total, err = store.ListByUserUUID(ctx, userUUID, types.AgentInstanceFilter{Type: "agno"}, 10, 1)
	require.NoError(t, err)
	require.Len(t, instances, 1) // Should find only agno instance (system instances are type "code")
	require.Equal(t, 1, total)

	// Test combined filters
	instances, total, err = store.ListByUserUUID(ctx, userUUID, types.AgentInstanceFilter{Search: "another", Type: "langflow"}, 10, 1)
	require.NoError(t, err)
	require.Len(t, instances, 1) // Should find only the "Another Langflow" instance
	require.Equal(t, 1, total)

	// Test pagination
	instances, total, err = store.ListByUserUUID(ctx, userUUID, types.AgentInstanceFilter{}, 2, 1)
	require.NoError(t, err)
	require.Len(t, instances, 2) // Should return only 2 instances due to limit
	require.Equal(t, 9, total)   // But total should be 9 (3 user + 6 system)

	// Test second page
	instances, total, err = store.ListByUserUUID(ctx, userUUID, types.AgentInstanceFilter{}, 2, 2)
	require.NoError(t, err)
	require.Len(t, instances, 2) // Should return 2 instances on second page
	require.Equal(t, 9, total)   // Total should still be 9 (3 user + 6 system)
}

func TestAgentInstanceStore_ListByUserUUID_WithTemplateFilter(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstance)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentInstanceStoreWithDB(db)

	userUUID := fixtureUUID().String()
	templateID1 := int64(1)
	templateID2 := int64(2)

	// Create instances with different template IDs
	instance1 := &database.AgentInstance{
		TemplateID:  templateID1,
		UserUUID:    userUUID,
		Type:        "langflow",
		ContentID:   "langflow-instance-1",
		Name:        "Langflow Agent 1",
		Description: "A langflow agent for automation",
		Public:      false,
	}
	_, err := store.Create(ctx, instance1)
	require.NoError(t, err)

	instance2 := &database.AgentInstance{
		TemplateID:  templateID2,
		UserUUID:    userUUID,
		Type:        "agno",
		ContentID:   "agno-instance-1",
		Name:        "Agno Assistant 1",
		Description: "An agno assistant for help",
		Public:      false,
	}
	_, err = store.Create(ctx, instance2)
	require.NoError(t, err)

	instance3 := &database.AgentInstance{
		TemplateID:  templateID1,
		UserUUID:    userUUID,
		Type:        "langflow",
		ContentID:   "langflow-instance-2",
		Name:        "Langflow Agent 2",
		Description: "Another langflow agent",
		Public:      false,
	}
	_, err = store.Create(ctx, instance3)
	require.NoError(t, err)

	// Test template ID filter
	instances, total, err := store.ListByUserUUID(ctx, userUUID, types.AgentInstanceFilter{TemplateID: &templateID1}, 10, 1)
	require.NoError(t, err)
	require.Len(t, instances, 2) // Should find both instances from template 1
	require.Equal(t, 2, total)

	// Test template ID filter with different template
	instances, total, err = store.ListByUserUUID(ctx, userUUID, types.AgentInstanceFilter{TemplateID: &templateID2}, 10, 1)
	require.NoError(t, err)
	require.Len(t, instances, 1) // Should find only instance from template 2
	require.Equal(t, 1, total)

	// Test combined filters (template + type)
	instances, total, err = store.ListByUserUUID(ctx, userUUID, types.AgentInstanceFilter{TemplateID: &templateID1, Type: "langflow"}, 10, 1)
	require.NoError(t, err)
	require.Len(t, instances, 2) // Should find both langflow instances from template 1
	require.Equal(t, 2, total)

	// Test combined filters (template + search)
	instances, total, err = store.ListByUserUUID(ctx, userUUID, types.AgentInstanceFilter{TemplateID: &templateID1, Search: "Agent 1"}, 10, 1)
	require.NoError(t, err)
	require.Len(t, instances, 1) // Should find only "Langflow Agent 1"
	require.Equal(t, 1, total)
}

func TestAgentInstanceStore_ListByUserUUID_WithPublicFilter(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstance)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentInstanceStoreWithDB(db)

	userUUID := fixtureUUID().String()

	// Create public instance
	publicInstance := &database.AgentInstance{
		TemplateID:  1,
		UserUUID:    userUUID,
		Type:        "langflow",
		ContentID:   "public-instance",
		Name:        "Public Instance",
		Description: "A public instance",
		Public:      true,
	}
	_, err := store.Create(ctx, publicInstance)
	require.NoError(t, err)

	// Create private instance
	privateInstance := &database.AgentInstance{
		TemplateID:  2,
		UserUUID:    userUUID,
		Type:        "agno",
		ContentID:   "private-instance",
		Name:        "Private Instance",
		Description: "A private instance",
		Public:      false,
	}
	_, err = store.Create(ctx, privateInstance)
	require.NoError(t, err)

	// Test public filter - true
	publicTrue := true
	instances, total, err := store.ListByUserUUID(ctx, userUUID, types.AgentInstanceFilter{Public: &publicTrue}, 10, 1)
	require.NoError(t, err)
	// Should find public instance + system instances (all public)
	require.GreaterOrEqual(t, len(instances), 1, "Should find at least the public instance")
	require.GreaterOrEqual(t, total, 1)
	// Verify the public instance is in results
	found := false
	for _, inst := range instances {
		if inst.ID == publicInstance.ID {
			found = true
			require.True(t, inst.Public, "Instance should be public")
			break
		}
	}
	require.True(t, found, "Public instance should be found in results")

	// Test public filter - false
	publicFalse := false
	instances, total, err = store.ListByUserUUID(ctx, userUUID, types.AgentInstanceFilter{Public: &publicFalse}, 10, 1)
	require.NoError(t, err)
	// Should find only private instance (user's own private instance)
	require.GreaterOrEqual(t, len(instances), 1, "Should find at least the private instance")
	require.GreaterOrEqual(t, total, 1)
	// Verify the private instance is in results
	found = false
	for _, inst := range instances {
		if inst.ID == privateInstance.ID {
			found = true
			require.False(t, inst.Public, "Instance should be private")
			break
		}
	}
	require.True(t, found, "Private instance should be found in results")

	// Test combined filters (public + type)
	publicTrue = true
	instances, total, err = store.ListByUserUUID(ctx, userUUID, types.AgentInstanceFilter{Public: &publicTrue, Type: "langflow"}, 10, 1)
	require.NoError(t, err)
	// Should find public langflow instance
	require.GreaterOrEqual(t, len(instances), 1)
	require.GreaterOrEqual(t, total, 1)
	found = false
	for _, inst := range instances {
		if inst.ID == publicInstance.ID {
			found = true
			require.True(t, inst.Public)
			require.Equal(t, "langflow", inst.Type)
			break
		}
	}
	require.True(t, found, "Public langflow instance should be found in results")
}

func TestAgentInstanceStore_IsInstanceExistsByContentID(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstance)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentInstanceStoreWithDB(db)

	userUUID := fixtureUUID().String()
	instanceType := "langflow"
	contentID := "test-content-123"

	// Test case 1: Instance does not exist
	exists, err := store.IsInstanceExistsByContentID(ctx, instanceType, contentID)
	require.NoError(t, err)
	require.False(t, exists)

	// Test case 2: Create an instance and verify it exists
	instance := &database.AgentInstance{
		TemplateID: 123,
		UserUUID:   userUUID,
		Type:       instanceType,
		ContentID:  contentID,
		Public:     false,
	}

	createdInstance, err := store.Create(ctx, instance)
	require.NoError(t, err)
	require.NotZero(t, createdInstance.ID)

	// Verify the instance exists
	exists, err = store.IsInstanceExistsByContentID(ctx, instanceType, contentID)
	require.NoError(t, err)
	require.True(t, exists)

	// Test case 3: Different type, same content_id
	exists, err = store.IsInstanceExistsByContentID(ctx, "agno", contentID)
	require.NoError(t, err)
	require.False(t, exists)

	// Test case 4: Same type, different content_id
	exists, err = store.IsInstanceExistsByContentID(ctx, instanceType, "different-content-id")
	require.NoError(t, err)
	require.False(t, exists)

	// Test case 5: Both type and content_id different
	exists, err = store.IsInstanceExistsByContentID(ctx, "agno", "different-content-id")
	require.NoError(t, err)
	require.False(t, exists)
}

func TestAgentInstanceStore_IsInstanceExistsByContentID_MultipleInstances(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstance)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentInstanceStoreWithDB(db)

	userUUID := fixtureUUID().String()

	// Create multiple instances with different types and content IDs
	instances := []*database.AgentInstance{
		{
			TemplateID: 1,
			UserUUID:   userUUID,
			Type:       "langflow",
			ContentID:  "content-1",
			Public:     false,
		},
		{
			TemplateID: 2,
			UserUUID:   userUUID,
			Type:       "agno",
			ContentID:  "content-2",
			Public:     false,
		},
		{
			TemplateID: 3,
			UserUUID:   userUUID,
			Type:       "langflow",
			ContentID:  "content-3",
			Public:     false,
		},
	}

	// Create all instances
	for _, instance := range instances {
		_, err := store.Create(ctx, instance)
		require.NoError(t, err)
	}

	// Test each instance exists
	for _, instance := range instances {
		exists, err := store.IsInstanceExistsByContentID(ctx, instance.Type, instance.ContentID)
		require.NoError(t, err)
		require.True(t, exists, "Instance with type %s and content_id %s should exist", instance.Type, instance.ContentID)
	}

	// Test non-existent combinations
	testCases := []struct {
		instanceType string
		contentID    string
		description  string
	}{
		{"langflow", "non-existent", "langflow type with non-existent content_id"},
		{"agno", "content-1", "agno type with langflow content_id"},
		{"code", "content-2", "code type with agno content_id"},
		{"unknown", "content-3", "unknown type with langflow content_id"},
	}

	for _, tc := range testCases {
		exists, err := store.IsInstanceExistsByContentID(ctx, tc.instanceType, tc.contentID)
		require.NoError(t, err)
		require.False(t, exists, "Should not exist: %s", tc.description)
	}
}

func TestAgentInstanceStore_IsInstanceExistsByContentID_EmptyParameters(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstance)

	ctx := context.TODO()

	store := database.NewAgentInstanceStoreWithDB(db)

	// Test with empty type
	exists, err := store.IsInstanceExistsByContentID(ctx, "", "some-content-id")
	require.Error(t, err)
	require.False(t, exists)

	// Test with empty content_id
	exists, err = store.IsInstanceExistsByContentID(ctx, "langflow", "")
	require.Error(t, err)
	require.False(t, exists)

	// Test with both empty
	exists, err = store.IsInstanceExistsByContentID(ctx, "", "")
	require.Error(t, err)
	require.False(t, exists)
}

func TestAgentInstanceStore_CountByUserAndType(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstance)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentInstanceStoreWithDB(db)

	userUUID1 := fixtureUUID().String()
	userUUID2 := fixtureUUID().String()
	instanceType1 := "langflow"
	instanceType2 := "agno"

	// Test case 1: Count with no instances (should return 0)
	count, err := store.CountByUserAndType(ctx, userUUID1, instanceType1)
	require.NoError(t, err)
	require.Equal(t, 0, count)

	// Test case 2: Create instances for user1 with type1
	instance1 := &database.AgentInstance{
		TemplateID: 1,
		UserUUID:   userUUID1,
		Type:       instanceType1,
		ContentID:  "content-1",
		Public:     false,
	}
	_, err = store.Create(ctx, instance1)
	require.NoError(t, err)

	instance2 := &database.AgentInstance{
		TemplateID: 2,
		UserUUID:   userUUID1,
		Type:       instanceType1,
		ContentID:  "content-2",
		Public:     false,
	}
	_, err = store.Create(ctx, instance2)
	require.NoError(t, err)

	instance3 := &database.AgentInstance{
		TemplateID: 3,
		UserUUID:   userUUID1,
		Type:       instanceType1,
		ContentID:  "content-3",
		Public:     true,
	}
	_, err = store.Create(ctx, instance3)
	require.NoError(t, err)

	// Count should return 3 for user1 with type1
	count, err = store.CountByUserAndType(ctx, userUUID1, instanceType1)
	require.NoError(t, err)
	require.Equal(t, 3, count)

	// Test case 3: Create instances for user1 with type2
	instance4 := &database.AgentInstance{
		TemplateID: 4,
		UserUUID:   userUUID1,
		Type:       instanceType2,
		ContentID:  "content-4",
		Public:     false,
	}
	_, err = store.Create(ctx, instance4)
	require.NoError(t, err)

	// Count for user1 with type1 should still be 3
	count, err = store.CountByUserAndType(ctx, userUUID1, instanceType1)
	require.NoError(t, err)
	require.Equal(t, 3, count)

	// Count for user1 with type2 should be 1
	count, err = store.CountByUserAndType(ctx, userUUID1, instanceType2)
	require.NoError(t, err)
	require.Equal(t, 1, count)

	// Test case 4: Create instances for user2 with type1
	instance5 := &database.AgentInstance{
		TemplateID: 5,
		UserUUID:   userUUID2,
		Type:       instanceType1,
		ContentID:  "content-5",
		Public:     false,
	}
	_, err = store.Create(ctx, instance5)
	require.NoError(t, err)

	// Count for user1 with type1 should still be 3 (not affected by user2's instances)
	count, err = store.CountByUserAndType(ctx, userUUID1, instanceType1)
	require.NoError(t, err)
	require.Equal(t, 3, count)

	// Count for user2 with type1 should be 1
	count, err = store.CountByUserAndType(ctx, userUUID2, instanceType1)
	require.NoError(t, err)
	require.Equal(t, 1, count)

	// Test case 5: Count with non-existent user (should return 0)
	nonExistentUser := fixtureUUID().String()
	count, err = store.CountByUserAndType(ctx, nonExistentUser, instanceType1)
	require.NoError(t, err)
	require.Equal(t, 0, count)

	// Test case 6: Count with non-existent type (should return 0)
	count, err = store.CountByUserAndType(ctx, userUUID1, "non-existent-type")
	require.NoError(t, err)
	require.Equal(t, 0, count)

	// Test case 7: Built-in instances do not count against the user quota
	builtInInstance := &database.AgentInstance{
		TemplateID: 6,
		UserUUID:   userUUID1,
		Type:       instanceType1,
		ContentID:  "content-builtin",
		Public:     false,
		BuiltIn:    true,
	}
	_, err = store.Create(ctx, builtInInstance)
	require.NoError(t, err)

	count, err = store.CountByUserAndType(ctx, userUUID1, instanceType1)
	require.NoError(t, err)
	require.Equal(t, 3, count, "built-in instance should not be counted")
}

func TestAgentInstanceStore_Delete_WithCascadingSoftDelete(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentInstance)

	ctx := context.TODO()

	instanceStore := database.NewAgentInstanceStoreWithDB(db)
	sessionStore := database.NewAgentInstanceSessionStoreWithDB(db)
	historyStore := database.NewAgentInstanceSessionHistoryStoreWithDB(db)
	taskStore := database.NewAgentInstanceTaskStoreWithDB(db)

	// Create test data
	userUUID := phase4UUID().String()
	instance := &database.AgentInstance{
		TemplateID: 1,
		UserUUID:   userUUID,
		Type:       "langflow",
		ContentID:  "test-instance",
		Public:     false,
	}
	createdInstance, err := instanceStore.Create(ctx, instance)
	require.NoError(t, err)
	require.NotZero(t, createdInstance.ID)

	// Create sessions for this instance
	session1 := &database.AgentInstanceSession{
		UUID:       phase4UUID().String(),
		Name:       "Session 1",
		InstanceID: createdInstance.ID,
		UserUUID:   userUUID,
		Type:       "langflow",
	}
	createdSession1, err := sessionStore.Create(ctx, session1)
	require.NoError(t, err)

	session2 := &database.AgentInstanceSession{
		UUID:       phase4UUID().String(),
		Name:       "Session 2",
		InstanceID: createdInstance.ID,
		UserUUID:   userUUID,
		Type:       "langflow",
	}
	createdSession2, err := sessionStore.Create(ctx, session2)
	require.NoError(t, err)

	// Create session histories for session1
	history1 := &database.AgentInstanceSessionHistory{
		UUID:      phase4UUID().String(),
		SessionID: createdSession1.ID,
		Request:   true,
		Turn:      1,
		Content:   "User message 1",
	}
	err = historyStore.Create(ctx, history1)
	require.NoError(t, err)

	history2 := &database.AgentInstanceSessionHistory{
		UUID:      phase4UUID().String(),
		SessionID: createdSession1.ID,
		Request:   false,
		Turn:      1,
		Content:   "Assistant response 1",
	}
	err = historyStore.Create(ctx, history2)
	require.NoError(t, err)

	// Create session history for session2
	history3 := &database.AgentInstanceSessionHistory{
		UUID:      phase4UUID().String(),
		SessionID: createdSession2.ID,
		Request:   true,
		Turn:      1,
		Content:   "User message 2",
	}
	err = historyStore.Create(ctx, history3)
	require.NoError(t, err)

	// Create tasks for this instance
	task1 := &database.AgentInstanceTask{
		InstanceID:  createdInstance.ID,
		TaskType:    types.AgentTaskTypeFinetuneJob,
		TaskID:      "task-1",
		SessionUUID: createdSession1.UUID,
		UserUUID:    userUUID,
	}
	_, err = taskStore.Create(ctx, task1)
	require.NoError(t, err)

	task2 := &database.AgentInstanceTask{
		InstanceID:  createdInstance.ID,
		TaskType:    types.AgentTaskTypeInference,
		TaskID:      "task-2",
		SessionUUID: createdSession2.UUID,
		UserUUID:    userUUID,
	}
	_, err = taskStore.Create(ctx, task2)
	require.NoError(t, err)

	// Verify all records exist before deletion
	foundInstance, err := instanceStore.FindByID(ctx, createdInstance.ID)
	require.NoError(t, err)
	require.NotNil(t, foundInstance)

	sessions, _, err := sessionStore.ListByInstanceID(ctx, createdInstance.ID)
	require.NoError(t, err)
	require.Len(t, sessions, 2)

	histories1, err := historyStore.ListBySessionID(ctx, createdSession1.ID, nil)
	require.NoError(t, err)
	require.Len(t, histories1, 2)

	histories2, err := historyStore.ListBySessionID(ctx, createdSession2.ID, nil)
	require.NoError(t, err)
	require.Len(t, histories2, 1)

	// Delete the instance (should cascade soft-delete)
	err = instanceStore.Delete(ctx, createdInstance.ID)
	require.NoError(t, err)

	// Verify instance is deleted (not found in normal queries)
	_, err = instanceStore.FindByID(ctx, createdInstance.ID)
	require.Error(t, err, "Instance should not be found after delete")

	// Verify instance is not in ListByUserUUID results
	instances, _, err := instanceStore.ListByUserUUID(ctx, userUUID, types.AgentInstanceFilter{}, 10, 1)
	require.NoError(t, err)
	found := false
	for _, inst := range instances {
		if inst.ID == createdInstance.ID {
			found = true
			break
		}
	}
	require.False(t, found, "Deleted instance should not appear in ListByUserUUID results")

	// Verify sessions are deleted (not found in normal queries)
	sessions, _, err = sessionStore.ListByInstanceID(ctx, createdInstance.ID)
	require.NoError(t, err)
	require.Len(t, sessions, 0, "Sessions should not be found after delete")

	// Verify sessions are deleted
	_, err = sessionStore.FindByID(ctx, createdSession1.ID)
	require.Error(t, err, "Session 1 should not be found after delete")

	_, err = sessionStore.FindByID(ctx, createdSession2.ID)
	require.Error(t, err, "Session 2 should not be found after delete")

	// Verify session histories are deleted (not found in normal queries)
	histories1, err = historyStore.ListBySessionID(ctx, createdSession1.ID, nil)
	require.NoError(t, err)
	require.Len(t, histories1, 0, "Session histories should not be found after delete")

	histories2, err = historyStore.ListBySessionID(ctx, createdSession2.ID, nil)
	require.NoError(t, err)
	require.Len(t, histories2, 0, "Session histories should not be found after delete")

	// Verify each task source independently because their map order is unspecified.
	for _, taskType := range []types.AgentTaskType{types.AgentTaskTypeFinetuneJob, types.AgentTaskTypeInference} {
		tasks, _, err := taskStore.ListTasks(ctx, userUUID, types.AgentTaskFilter{TaskType: taskType}, 10, 1)
		require.NoError(t, err)
		for _, task := range tasks {
			require.NotEqual(t, createdInstance.ID, task.InstanceID, "Tasks should not be found after delete")
		}
	}
}

func TestAgentInstanceStore_Delete_WithNoRelatedRecords(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentInstance)

	ctx := context.TODO()

	store := database.NewAgentInstanceStoreWithDB(db)

	// Create an instance with no related records
	userUUID := phase4UUID().String()
	instance := &database.AgentInstance{
		TemplateID: 1,
		UserUUID:   userUUID,
		Type:       "langflow",
		ContentID:  "isolated-instance",
		Public:     false,
	}
	createdInstance, err := store.Create(ctx, instance)
	require.NoError(t, err)

	// Delete the instance
	err = store.Delete(ctx, createdInstance.ID)
	require.NoError(t, err)

	// Verify instance is deleted (not found in normal queries)
	_, err = store.FindByID(ctx, createdInstance.ID)
	require.Error(t, err, "Instance should not be found after delete")
}

func TestAgentInstanceStore_IsInstanceNameExists(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstance)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentInstanceStoreWithDB(db)

	userUUID1 := fixtureUUID().String()
	userUUID2 := fixtureUUID().String()
	instanceName := "test-instance-name"

	// Test case 1: Instance name does not exist
	exists, err := store.IsInstanceNameExists(ctx, userUUID1, instanceName)
	require.NoError(t, err)
	require.False(t, exists)

	// Test case 2: Create an instance with the name and verify it exists
	instance := &database.AgentInstance{
		TemplateID: 123,
		UserUUID:   userUUID1,
		Type:       "langflow",
		ContentID:  "content-123",
		Name:       instanceName,
		Public:     false,
	}

	createdInstance, err := store.Create(ctx, instance)
	require.NoError(t, err)
	require.NotZero(t, createdInstance.ID)

	// Verify the instance name exists for user1
	exists, err = store.IsInstanceNameExists(ctx, userUUID1, instanceName)
	require.NoError(t, err)
	require.True(t, exists)

	// Test case 3: Different user, same instance name
	exists, err = store.IsInstanceNameExists(ctx, userUUID2, instanceName)
	require.NoError(t, err)
	require.False(t, exists)

	// Test case 4: Same user, different instance name
	exists, err = store.IsInstanceNameExists(ctx, userUUID1, "different-instance-name")
	require.NoError(t, err)
	require.False(t, exists)

	// Test case 5: Both user and instance name different
	exists, err = store.IsInstanceNameExists(ctx, userUUID2, "different-instance-name")
	require.NoError(t, err)
	require.False(t, exists)
}

func TestAgentInstanceStore_IsInstanceNameExists_AcrossKinds(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstance)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentInstanceStoreWithDB(db)

	userUUID := fixtureUUID().String()
	instanceName := "test-cross-kind-name"

	exists, err := store.IsInstanceNameExists(ctx, userUUID, instanceName)
	require.NoError(t, err)
	require.False(t, exists)

	// The per-user name check sees both kinds (best-effort: the unique index
	// remains per-kind, so this is not a hard cross-kind uniqueness guarantee).
	runtimeInstance := &database.AgentInstance{
		UserUUID: userUUID, Type: "langflow", ContentID: "content-runtime", Name: instanceName,
	}
	_, err = store.Create(ctx, runtimeInstance)
	require.NoError(t, err)
	exists, err = store.IsInstanceNameExists(ctx, userUUID, instanceName)
	require.NoError(t, err)
	require.True(t, exists)

	mode := database.AgentServingModeReadOnly
	storagePolicy := database.AgentStoragePolicyNone
	logicalInstance := &database.AgentInstance{
		UserUUID: userUUID, Type: "csgclaw", ContentID: "content-logical", Name: "logical-" + instanceName,
		Kind: database.AgentInstanceKindLogical, EffectiveMode: &mode, StoragePolicy: &storagePolicy,
		Blueprint: map[string]any{"image_id": "image:tag"}, BlueprintSHA256: "blueprint-hash",
	}
	_, err = store.Create(ctx, logicalInstance)
	require.NoError(t, err)
	exists, err = store.IsInstanceNameExists(ctx, userUUID, "logical-"+instanceName)
	require.NoError(t, err)
	require.True(t, exists)
	exists, err = store.IsInstanceNameExists(ctx, fixtureUUID().String(), "logical-"+instanceName)
	require.NoError(t, err)
	require.False(t, exists)
}

func TestAgentInstanceStore_IsInstanceNameExists_MultipleInstances(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstance)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentInstanceStoreWithDB(db)

	userUUID1 := fixtureUUID().String()
	userUUID2 := fixtureUUID().String()

	// Create multiple instances with different names for user1
	instances := []*database.AgentInstance{
		{
			TemplateID: 1,
			UserUUID:   userUUID1,
			Type:       "langflow",
			ContentID:  "content-1",
			Name:       "instance-name-1",
			Public:     false,
		},
		{
			TemplateID: 2,
			UserUUID:   userUUID1,
			Type:       "agno",
			ContentID:  "content-2",
			Name:       "instance-name-2",
			Public:     false,
		},
		{
			TemplateID: 3,
			UserUUID:   userUUID1,
			Type:       "langflow",
			ContentID:  "content-3",
			Name:       "instance-name-3",
			Public:     false,
		},
	}

	// Create all instances
	for _, instance := range instances {
		_, err := store.Create(ctx, instance)
		require.NoError(t, err)
	}

	// Test each instance name exists for user1
	for _, instance := range instances {
		exists, err := store.IsInstanceNameExists(ctx, userUUID1, instance.Name)
		require.NoError(t, err)
		require.True(t, exists, "Instance name %s should exist for user %s", instance.Name, userUUID1)
	}

	// Test instance names don't exist for user2
	for _, instance := range instances {
		exists, err := store.IsInstanceNameExists(ctx, userUUID2, instance.Name)
		require.NoError(t, err)
		require.False(t, exists, "Instance name %s should not exist for user %s", instance.Name, userUUID2)
	}

	// Create an instance for user2 with a different name
	user2Instance := &database.AgentInstance{
		TemplateID: 4,
		UserUUID:   userUUID2,
		Type:       "code",
		ContentID:  "content-4",
		Name:       "user2-instance-name",
		Public:     false,
	}
	_, err := store.Create(ctx, user2Instance)
	require.NoError(t, err)

	// Verify user2's instance name exists for user2
	exists, err := store.IsInstanceNameExists(ctx, userUUID2, user2Instance.Name)
	require.NoError(t, err)
	require.True(t, exists)

	// Verify user2's instance name doesn't exist for user1
	exists, err = store.IsInstanceNameExists(ctx, userUUID1, user2Instance.Name)
	require.NoError(t, err)
	require.False(t, exists)

	// Test non-existent combinations
	testCases := []struct {
		userUUID     string
		instanceName string
		description  string
	}{
		{userUUID1, "non-existent-name", "user1 with non-existent name"},
		{userUUID2, "instance-name-1", "user2 with user1's instance name"},
		{fixtureUUID().String(), "instance-name-1", "non-existent user with existing name"},
		{fixtureUUID().String(), "non-existent-name", "non-existent user with non-existent name"},
	}

	for _, tc := range testCases {
		exists, err := store.IsInstanceNameExists(ctx, tc.userUUID, tc.instanceName)
		require.NoError(t, err)
		require.False(t, exists, "Should not exist: %s", tc.description)
	}
}

func TestAgentInstanceStore_IsInstanceNameExists_EmptyParameters(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstance)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentInstanceStoreWithDB(db)

	userUUID := fixtureUUID().String()

	// Test with empty user UUID
	exists, err := store.IsInstanceNameExists(ctx, "", "some-instance-name")
	require.NoError(t, err)
	require.False(t, exists)

	// Test with empty instance name
	exists, err = store.IsInstanceNameExists(ctx, userUUID, "")
	require.NoError(t, err)
	require.False(t, exists)

	// Test with both empty
	exists, err = store.IsInstanceNameExists(ctx, "", "")
	require.NoError(t, err)
	require.False(t, exists)
}

func TestAgentInstanceStore_IsInstanceNameExists_SameNameDifferentUsers(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstance)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentInstanceStoreWithDB(db)

	userUUID1 := fixtureUUID().String()
	userUUID2 := fixtureUUID().String()
	sharedName := "shared-instance-name"

	// Create instance for user1 with the name
	instance1 := &database.AgentInstance{
		TemplateID: 1,
		UserUUID:   userUUID1,
		Type:       "langflow",
		ContentID:  "content-1",
		Name:       sharedName,
		Public:     false,
	}
	_, err := store.Create(ctx, instance1)
	require.NoError(t, err)

	// Create instance for user2 with the same name
	instance2 := &database.AgentInstance{
		TemplateID: 2,
		UserUUID:   userUUID2,
		Type:       "agno",
		ContentID:  "content-2",
		Name:       sharedName,
		Public:     false,
	}
	_, err = store.Create(ctx, instance2)
	require.NoError(t, err)

	// Verify both users can have instances with the same name
	exists, err := store.IsInstanceNameExists(ctx, userUUID1, sharedName)
	require.NoError(t, err)
	require.True(t, exists, "Instance name should exist for user1")

	exists, err = store.IsInstanceNameExists(ctx, userUUID2, sharedName)
	require.NoError(t, err)
	require.True(t, exists, "Instance name should exist for user2")

	// This confirms the query correctly filters by both user_uuid and name
	// Both users can independently have instances with the same name
}

func TestAgentInstanceStore_ListByUserUUID_WithEditableFilter(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstance)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentInstanceStoreWithDB(db)

	userUUID1 := fixtureUUID().String()
	userUUID2 := fixtureUUID().String()

	// Create user's own editable instance (not built-in)
	userOwnedInstance := &database.AgentInstance{
		TemplateID:  1,
		UserUUID:    userUUID1,
		Type:        "langflow",
		ContentID:   "user-owned-instance",
		Name:        "User Owned Instance",
		Description: "A user-owned instance",
		Public:      false,
		BuiltIn:     false,
	}
	_, err := store.Create(ctx, userOwnedInstance)
	require.NoError(t, err)

	// Create user's own built-in instance (should not be editable)
	userOwnedBuiltInInstance := &database.AgentInstance{
		TemplateID:  2,
		UserUUID:    userUUID1,
		Type:        "code",
		ContentID:   "user-owned-builtin-instance",
		Name:        "User Owned Built-in Instance",
		Description: "A user-owned built-in instance",
		Public:      false,
		BuiltIn:     true,
	}
	_, err = store.Create(ctx, userOwnedBuiltInInstance)
	require.NoError(t, err)

	// Create another user's instance (should not be editable for user1)
	otherUserInstance := &database.AgentInstance{
		TemplateID:  3,
		UserUUID:    userUUID2,
		Type:        "agno",
		ContentID:   "other-user-instance",
		Name:        "Other User Instance",
		Description: "Another user's instance",
		Public:      true,
		BuiltIn:     false,
	}
	_, err = store.Create(ctx, otherUserInstance)
	require.NoError(t, err)

	// Create another user's built-in instance (should be editable=false for user1)
	otherUserBuiltInInstance := &database.AgentInstance{
		TemplateID:  4,
		UserUUID:    userUUID2,
		Type:        "code",
		ContentID:   "other-user-builtin-instance",
		Name:        "Other User Built-in Instance",
		Description: "Another user's built-in instance",
		Public:      true,
		BuiltIn:     true,
	}
	_, err = store.Create(ctx, otherUserBuiltInInstance)
	require.NoError(t, err)

	// Test Editable = true - should return only user's own instances (regardless of built_in)
	editableTrue := true
	instances, total, err := store.ListByUserUUID(ctx, userUUID1, types.AgentInstanceFilter{Editable: &editableTrue}, 10, 1)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(instances), 2, "Should find at least user's own instances")
	require.GreaterOrEqual(t, total, 2)
	// Verify all returned instances belong to user1
	for _, inst := range instances {
		require.Equal(t, userUUID1, inst.UserUUID, "All instances should belong to user1 when Editable=true")
	}
	// Verify user's own instances are in results
	foundUserOwned := false
	foundUserOwnedBuiltIn := false
	for _, inst := range instances {
		if inst.ID == userOwnedInstance.ID {
			foundUserOwned = true
		}
		if inst.ID == userOwnedBuiltInInstance.ID {
			foundUserOwnedBuiltIn = true
		}
	}
	require.True(t, foundUserOwned, "User's own instance should be found when Editable=true")
	require.True(t, foundUserOwnedBuiltIn, "User's own built-in instance should be found when Editable=true")

	// Test Editable = false - should return only instances not owned by user (regardless of built_in)
	editableFalse := false
	instances, total, err = store.ListByUserUUID(ctx, userUUID1, types.AgentInstanceFilter{Editable: &editableFalse}, 10, 1)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(instances), 2, "Should find at least instances not owned by user")
	require.GreaterOrEqual(t, total, 2)
	// Verify all returned instances are not owned by user1 (regardless of built_in status)
	for _, inst := range instances {
		require.NotEqual(t, userUUID1, inst.UserUUID, "All instances should not belong to user1 when Editable=false")
	}
	// Verify other user's instances are in results (both built-in and non-built-in)
	foundOtherUserBuiltIn := false
	foundOtherUser := false
	for _, inst := range instances {
		if inst.ID == otherUserBuiltInInstance.ID {
			foundOtherUserBuiltIn = true
		}
		if inst.ID == otherUserInstance.ID {
			foundOtherUser = true
		}
	}
	require.True(t, foundOtherUserBuiltIn, "Other user's built-in instance should be found when Editable=false")
	require.True(t, foundOtherUser, "Other user's instance should be found when Editable=false")
	// Verify user's own instances are NOT in results
	foundUserOwned = false
	foundUserOwnedBuiltIn = false
	for _, inst := range instances {
		if inst.ID == userOwnedInstance.ID {
			foundUserOwned = true
		}
		if inst.ID == userOwnedBuiltInInstance.ID {
			foundUserOwnedBuiltIn = true
		}
	}
	require.False(t, foundUserOwned, "User's own instance should not be found when Editable=false")
	require.False(t, foundUserOwnedBuiltIn, "User's own built-in instance should not be found when Editable=false")

	// Test combined filters (Editable + Type)
	editableTrue = true
	instances, total, err = store.ListByUserUUID(ctx, userUUID1, types.AgentInstanceFilter{Editable: &editableTrue, Type: "langflow"}, 10, 1)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(instances), 1)
	require.GreaterOrEqual(t, total, 1)
	// Verify all returned instances belong to user1 and are of type langflow
	for _, inst := range instances {
		require.Equal(t, userUUID1, inst.UserUUID, "All instances should belong to user1")
		require.Equal(t, "langflow", inst.Type, "All instances should be of type langflow")
	}
	// Verify user's own langflow instance is in results
	foundUserOwned = false
	for _, inst := range instances {
		if inst.ID == userOwnedInstance.ID {
			foundUserOwned = true
			break
		}
	}
	require.True(t, foundUserOwned, "User's own langflow instance should be found")

	// Test combined filters (Editable=false + Type)
	editableFalse = false
	instances, total, err = store.ListByUserUUID(ctx, userUUID1, types.AgentInstanceFilter{Editable: &editableFalse, Type: "code"}, 10, 1)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(instances), 1)
	require.GreaterOrEqual(t, total, 1)
	// Verify all returned instances are not owned by user1 and of type code
	for _, inst := range instances {
		require.NotEqual(t, userUUID1, inst.UserUUID, "All instances should not belong to user1")
		require.Equal(t, "code", inst.Type, "All instances should be of type code")
	}

	// Test combined filters (Editable + Search)
	editableTrue = true
	instances, total, err = store.ListByUserUUID(ctx, userUUID1, types.AgentInstanceFilter{Editable: &editableTrue, Search: "User Owned"}, 10, 1)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(instances), 1)
	require.GreaterOrEqual(t, total, 1)
	// Verify all returned instances belong to user1 and match search
	for _, inst := range instances {
		require.Equal(t, userUUID1, inst.UserUUID, "All instances should belong to user1")
	}
}

func TestAgentInstanceStore_ListByUserUUID_WithBuiltInFilter(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstance)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentInstanceStoreWithDB(db)

	userUUID := fixtureUUID().String()

	// Create user's own non-built-in instance
	userOwnedInstance := &database.AgentInstance{
		TemplateID:  1,
		UserUUID:    userUUID,
		Type:        "langflow",
		ContentID:   "user-owned-instance",
		Name:        "User Owned Instance",
		Description: "A user-owned instance",
		Public:      false,
		BuiltIn:     false,
	}
	_, err := store.Create(ctx, userOwnedInstance)
	require.NoError(t, err)

	// Create user's own built-in instance
	userOwnedBuiltInInstance := &database.AgentInstance{
		TemplateID:  2,
		UserUUID:    userUUID,
		Type:        "code",
		ContentID:   "user-owned-builtin-instance",
		Name:        "User Owned Built-in Instance",
		Description: "A user-owned built-in instance",
		Public:      false,
		BuiltIn:     true,
	}
	_, err = store.Create(ctx, userOwnedBuiltInInstance)
	require.NoError(t, err)

	// Test BuiltIn filter - true
	builtInTrue := true
	instances, total, err := store.ListByUserUUID(ctx, userUUID, types.AgentInstanceFilter{BuiltIn: &builtInTrue}, 10, 1)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(instances), 1, "Should find at least built-in instances")
	require.GreaterOrEqual(t, total, 1)
	// Verify all returned instances are built-in
	for _, inst := range instances {
		require.True(t, inst.BuiltIn, "All instances should be built-in when BuiltIn=true")
	}
	// Verify user's own built-in instance is in results
	foundUserOwnedBuiltIn := false
	for _, inst := range instances {
		if inst.ID == userOwnedBuiltInInstance.ID {
			foundUserOwnedBuiltIn = true
			break
		}
	}
	require.True(t, foundUserOwnedBuiltIn, "User's own built-in instance should be found when BuiltIn=true")

	// Test BuiltIn filter - false
	builtInFalse := false
	instances, total, err = store.ListByUserUUID(ctx, userUUID, types.AgentInstanceFilter{BuiltIn: &builtInFalse}, 10, 1)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(instances), 1, "Should find at least non-built-in instances")
	require.GreaterOrEqual(t, total, 1)
	// Verify all returned instances are not built-in
	for _, inst := range instances {
		require.False(t, inst.BuiltIn, "All instances should not be built-in when BuiltIn=false")
	}
	// Verify user's own non-built-in instance is in results
	foundUserOwned := false
	for _, inst := range instances {
		if inst.ID == userOwnedInstance.ID {
			foundUserOwned = true
			break
		}
	}
	require.True(t, foundUserOwned, "User's own non-built-in instance should be found when BuiltIn=false")

	// Test combined filters (BuiltIn + Type)
	builtInTrue = true
	instances, total, err = store.ListByUserUUID(ctx, userUUID, types.AgentInstanceFilter{BuiltIn: &builtInTrue, Type: "code"}, 10, 1)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(instances), 1)
	require.GreaterOrEqual(t, total, 1)
	// Verify all returned instances are built-in and of type code
	for _, inst := range instances {
		require.True(t, inst.BuiltIn, "All instances should be built-in")
		require.Equal(t, "code", inst.Type, "All instances should be of type code")
	}
}

func TestAgentInstanceStore_Curation(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentInstance)

	ctx := context.TODO()

	store := database.NewAgentInstanceStoreWithDB(db)
	curationStore := database.NewAgentResourceCurationStoreWithDB(db)

	ownerUUID := phase4UUID().String()
	otherUUID := phase4UUID().String()

	mkPublic := func(contentID string) *database.AgentInstance {
		inst := &database.AgentInstance{
			TemplateID: 1,
			UserUUID:   ownerUUID,
			Type:       "langflow",
			ContentID:  contentID,
			Public:     true,
		}
		_, err := store.Create(ctx, inst)
		require.NoError(t, err)
		return inst
	}
	instA := mkPublic("curation-a")
	instB := mkPublic("curation-b")
	idA := strconv.FormatInt(instA.ID, 10)
	idB := strconv.FormatInt(instB.ID, 10)

	listedByID := func(userUUID string) map[int64]database.AgentInstance {
		instances, _, err := store.ListByUserUUID(ctx, userUUID, types.AgentInstanceFilter{}, 100, 1)
		require.NoError(t, err)
		byID := make(map[int64]database.AgentInstance, len(instances))
		for _, inst := range instances {
			byID[inst.ID] = inst
		}
		return byID
	}

	// Unlisted hides the instance from non-owners but not from the owner
	unlisted := true
	require.NoError(t, curationStore.UpsertFields(ctx, "agent_instance", idA, database.AgentResourceCurationFields{Unlisted: &unlisted}))
	require.NotContains(t, listedByID(otherUUID), instA.ID, "unlisted instance must be hidden from non-owners")
	require.Contains(t, listedByID(otherUUID), instB.ID)
	require.Contains(t, listedByID(ownerUUID), instA.ID, "owner still sees own unlisted instance")

	// Admin list includes unlisted instances with curation state
	adminItems, adminTotal, err := store.ListPublicWithCuration(ctx, types.AgentCurationListFilter{}, 100, 1)
	require.NoError(t, err)
	require.GreaterOrEqual(t, adminTotal, 2)
	adminByID := make(map[int64]database.AgentInstance, len(adminItems))
	for _, inst := range adminItems {
		adminByID[inst.ID] = inst
	}
	require.True(t, adminByID[instA.ID].Unlisted)
	require.False(t, adminByID[instB.ID].Unlisted)

	// Visible order excludes unlisted instances
	visible, err := store.ListVisiblePublicOrder(ctx)
	require.NoError(t, err)
	visibleIDs := make(map[int64]bool, len(visible))
	for _, inst := range visible {
		visibleIDs[inst.ID] = true
	}
	require.False(t, visibleIDs[instA.ID])
	require.True(t, visibleIDs[instB.ID])

	// Recommended badge shows on the user list
	recommended := true
	require.NoError(t, curationStore.UpsertFields(ctx, "agent_instance", idB, database.AgentResourceCurationFields{Recommended: &recommended}))
	require.True(t, listedByID(otherUUID)[instB.ID].Recommended)

	// Weight drives ordering: recommended A with a lower weight sorts after
	// recommended B with a higher weight. Relist A and recommend it first.
	listed := false
	require.NoError(t, curationStore.UpsertFields(ctx, "agent_instance", idA, database.AgentResourceCurationFields{Unlisted: &listed, Recommended: &recommended}))
	require.NoError(t, curationStore.BatchUpsertWeights(ctx, "agent_instance", map[string]int64{idA: 1, idB: 2}))

	instances, _, err := store.ListByUserUUID(ctx, otherUUID, types.AgentInstanceFilter{}, 100, 1)
	require.NoError(t, err)
	idxA, idxB := -1, -1
	for i, inst := range instances {
		if inst.ID == instA.ID {
			idxA = i
		}
		if inst.ID == instB.ID {
			idxB = i
		}
	}
	require.NotEqual(t, -1, idxA)
	require.NotEqual(t, -1, idxB)
	require.Less(t, idxB, idxA, "higher weight must sort first within the recommended group")

	// Deleting an instance removes its curation row
	require.NoError(t, store.Delete(ctx, instA.ID))
	curation, err := curationStore.GetByEntity(ctx, "agent_instance", idA)
	require.NoError(t, err)
	require.Nil(t, curation)
}

// sqlFixturesAgentInstance shares exact SQL and columns and decodes only the selected test.
// SQL alternates preserve exact values while allowing both orders of the two map entries.
var sqlFixturesAgentInstance = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectStatement_697cc5c":                     `SELECT ai.*, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared FROM agent_instances AS ai WHERE (ai.deleted_at IS NULL) AND (ai.id = 8)`,
		"selectStatement_7a5d0e2":                     `SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '63f02bfb-b06b-5df5-a413-9ca6ea18b4d0' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = '63f02bfb-b06b-5df5-a413-9ca6ea18b4d0' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = '63f02bfb-b06b-5df5-a413-9ca6ea18b4d0' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')`,
		"selectStatement_f7a0d33":                     `SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '63f02bfb-b06b-5df5-a413-9ca6ea18b4d0' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = '63f02bfb-b06b-5df5-a413-9ca6ea18b4d0' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = '63f02bfb-b06b-5df5-a413-9ca6ea18b4d0' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 10`,
		"selectStatement_e84fb84":                     `SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '6764303f-98e4-5eaa-9574-a75a91360cb5' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = '6764303f-98e4-5eaa-9574-a75a91360cb5' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = '6764303f-98e4-5eaa-9574-a75a91360cb5' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')`,
		"selectStatement_9692a84":                     `SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '6764303f-98e4-5eaa-9574-a75a91360cb5' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = '6764303f-98e4-5eaa-9574-a75a91360cb5' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = '6764303f-98e4-5eaa-9574-a75a91360cb5' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 100`,
		"selectAgentInstanceSessions_72e84da":         `SELECT last_turn FROM "agent_instance_sessions" AS "agent_instance_session" WHERE (id = 14) AND "agent_instance_session"."deleted_at" IS NULL FOR UPDATE`,
		"selectStatement_eb835ff":                     `SELECT ai.*, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared FROM agent_instances AS ai WHERE (ai.deleted_at IS NULL) AND (ai.id = 9)`,
		"selectAgentInstanceSessions_b55d6ec":         `SELECT "agent_instance_session"."id", "agent_instance_session"."uuid", "agent_instance_session"."name", "agent_instance_session"."instance_id", "agent_instance_session"."user_uuid", "agent_instance_session"."type", "agent_instance_session"."last_turn", "agent_instance_session"."deleted_at", "agent_instance_session"."created_at", "agent_instance_session"."updated_at" FROM "agent_instance_sessions" AS "agent_instance_session" WHERE (instance_id = 9) AND "agent_instance_session"."deleted_at" IS NULL ORDER BY "updated_at" DESC`,
		"selectAgentInstanceSessionHistories_5f69433": `SELECT "agent_instance_session_history"."id", "agent_instance_session_history"."uuid", "agent_instance_session_history"."session_id", "agent_instance_session_history"."request", "agent_instance_session_history"."turn", "agent_instance_session_history"."content", "agent_instance_session_history"."feedback", "agent_instance_session_history"."feedback_reason", "agent_instance_session_history"."is_rewritten", "agent_instance_session_history"."deleted_at", "agent_instance_session_history"."created_at", "agent_instance_session_history"."updated_at" FROM "agent_instance_session_histories" AS "agent_instance_session_history" WHERE (session_id = 14) AND (is_rewritten = FALSE) AND "agent_instance_session_history"."deleted_at" IS NULL ORDER BY "turn" ASC, "request" DESC`,
		"selectAgentInstanceSessionHistories_d0aee9d": `SELECT "agent_instance_session_history"."id", "agent_instance_session_history"."uuid", "agent_instance_session_history"."session_id", "agent_instance_session_history"."request", "agent_instance_session_history"."turn", "agent_instance_session_history"."content", "agent_instance_session_history"."feedback", "agent_instance_session_history"."feedback_reason", "agent_instance_session_history"."is_rewritten", "agent_instance_session_history"."deleted_at", "agent_instance_session_history"."created_at", "agent_instance_session_history"."updated_at" FROM "agent_instance_session_histories" AS "agent_instance_session_history" WHERE (session_id = 15) AND (is_rewritten = FALSE) AND "agent_instance_session_history"."deleted_at" IS NULL ORDER BY "turn" ASC, "request" DESC`,
		"selectAgentInstances_7564c36":                `SELECT count(*) FROM "agent_instances" AS "agent_instance" WHERE (user_uuid = 'fbe774b7-23da-5063-93ee-60db9347fdcc' AND type = 'langflow' AND kind = 'runtime' AND built_in = FALSE AND source = 'platform') AND (publication_state NOT IN ('undeployed', 'deleting')) AND "agent_instance"."deleted_at" IS NULL`,
		"selectAgentInstances_d8f85e9":                `SELECT EXISTS (SELECT "agent_instance"."id", "agent_instance"."template_id", "agent_instance"."user_uuid", "agent_instance"."type", "agent_instance"."content_id", "agent_instance"."publication_state", "agent_instance"."draft_public", "agent_instance"."public", "agent_instance"."name", "agent_instance"."description", "agent_instance"."built_in", "agent_instance"."metadata", "agent_instance"."deleted_at", "agent_instance"."kind", "agent_instance"."source", "agent_instance"."relay_agent_id", "agent_instance"."deletion_started_at", "agent_instance"."effective_mode", "agent_instance"."storage_policy", "agent_instance"."blueprint", "agent_instance"."blueprint_sha256", "agent_instance"."sandbox_provider", "agent_instance"."created_at", "agent_instance"."updated_at" FROM "agent_instances" AS "agent_instance" WHERE (type = 'langflow' AND content_id = 'test-content-123') AND "agent_instance"."deleted_at" IS NULL)`,
		"selectAgentInstances_e00d1ed":                `SELECT EXISTS (SELECT "agent_instance"."id", "agent_instance"."template_id", "agent_instance"."user_uuid", "agent_instance"."type", "agent_instance"."content_id", "agent_instance"."publication_state", "agent_instance"."draft_public", "agent_instance"."public", "agent_instance"."name", "agent_instance"."description", "agent_instance"."built_in", "agent_instance"."metadata", "agent_instance"."deleted_at", "agent_instance"."kind", "agent_instance"."source", "agent_instance"."relay_agent_id", "agent_instance"."deletion_started_at", "agent_instance"."effective_mode", "agent_instance"."storage_policy", "agent_instance"."blueprint", "agent_instance"."blueprint_sha256", "agent_instance"."sandbox_provider", "agent_instance"."created_at", "agent_instance"."updated_at" FROM "agent_instances" AS "agent_instance" WHERE (user_uuid = 'df9d855f-66f7-5020-a853-ff88e9ba09ad' AND name = 'test-instance-name') AND "agent_instance"."deleted_at" IS NULL)`,
		"selectAgentInstances_397f1b6":                `SELECT EXISTS (SELECT "agent_instance"."id", "agent_instance"."template_id", "agent_instance"."user_uuid", "agent_instance"."type", "agent_instance"."content_id", "agent_instance"."publication_state", "agent_instance"."draft_public", "agent_instance"."public", "agent_instance"."name", "agent_instance"."description", "agent_instance"."built_in", "agent_instance"."metadata", "agent_instance"."deleted_at", "agent_instance"."kind", "agent_instance"."source", "agent_instance"."relay_agent_id", "agent_instance"."deletion_started_at", "agent_instance"."effective_mode", "agent_instance"."storage_policy", "agent_instance"."blueprint", "agent_instance"."blueprint_sha256", "agent_instance"."sandbox_provider", "agent_instance"."created_at", "agent_instance"."updated_at" FROM "agent_instances" AS "agent_instance" WHERE (user_uuid = '5bbbeb66-6971-5c30-95d4-bb4b2d5d1ea2' AND name = 'test-cross-kind-name') AND "agent_instance"."deleted_at" IS NULL)`,
		"selectAgentInstances_6848937":                `SELECT EXISTS (SELECT "agent_instance"."id", "agent_instance"."template_id", "agent_instance"."user_uuid", "agent_instance"."type", "agent_instance"."content_id", "agent_instance"."publication_state", "agent_instance"."draft_public", "agent_instance"."public", "agent_instance"."name", "agent_instance"."description", "agent_instance"."built_in", "agent_instance"."metadata", "agent_instance"."deleted_at", "agent_instance"."kind", "agent_instance"."source", "agent_instance"."relay_agent_id", "agent_instance"."deletion_started_at", "agent_instance"."effective_mode", "agent_instance"."storage_policy", "agent_instance"."blueprint", "agent_instance"."blueprint_sha256", "agent_instance"."sandbox_provider", "agent_instance"."created_at", "agent_instance"."updated_at" FROM "agent_instances" AS "agent_instance" WHERE (user_uuid = '95eb5c2c-5b83-57b3-ada5-65bcb5137779' AND name = 'instance-name-1') AND "agent_instance"."deleted_at" IS NULL)`,
		"selectStatement_94ba24f":                     `SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')`,
	},
	Columns: map[string][]string{
		"statementFields_1b77d8a":                     {"id", "template_id", "user_uuid", "type", "content_id", "publication_state", "draft_public", "public", "created_at", "updated_at", "name", "description", "built_in", "metadata", "deleted_at", "kind", "deletion_started_at", "effective_mode", "storage_policy", "blueprint", "blueprint_sha256", "source", "relay_agent_id", "is_shared"},
		"statementFields_2e05919":                     {"id", "template_id", "user_uuid", "type", "content_id", "publication_state", "draft_public", "public", "created_at", "updated_at", "name", "description", "built_in", "metadata", "deleted_at", "kind", "deletion_started_at", "effective_mode", "storage_policy", "blueprint", "blueprint_sha256", "source", "relay_agent_id", "is_pinned", "pinned_at", "config", "is_shared", "recommended"},
		"agentInstanceSessionsFields_4fc88cc":         {"id", "uuid", "name", "instance_id", "user_uuid", "type", "last_turn", "deleted_at", "created_at", "updated_at"},
		"agentInstanceSessionHistoriesFields_7477dc6": {"id", "uuid", "session_id", "request", "turn", "content", "feedback", "feedback_reason", "is_rewritten", "deleted_at", "created_at", "updated_at"},
		"statementFields_851120d":                     {"id", "task_id", "task_name", "task_type", "status", "instance_id", "session_uuid", "is_pinned", "pinned_at", "updated_at", "created_at"},
		"agentInstancesFields_0f65c9f_publication":    {"id", "publication_state", "description", "deleted_at", "kind", "source", "relay_agent_id", "deletion_started_at", "effective_mode", "storage_policy", "blueprint", "blueprint_sha256", "created_at", "updated_at"},
		"agentInstancesFields_45c5bdc_publication":    {"id", "publication_state", "name", "description", "deleted_at", "kind", "source", "relay_agent_id", "deletion_started_at", "effective_mode", "storage_policy", "blueprint", "blueprint_sha256", "created_at", "updated_at"},
		"agentInstancesFields_d2267ad_publication":    {"id", "publication_state", "deleted_at", "kind", "source", "relay_agent_id", "deletion_started_at", "effective_mode", "storage_policy", "blueprint", "blueprint_sha256", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestAgentInstanceStore_CRUD": {
			"default": `[
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 123, '63f02bfb-b06b-5df5-a413-9ca6ea18b4d0', 'langflow', 'instance-123', DEFAULT, FALSE, FALSE, DEFAULT, DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"name\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[8,"deployed",null,null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:38:12.515951Z"},{"time":"2026-11-04T17:38:12.515951Z"}]],"columns_ref":"agentInstancesFields_45c5bdc_publication"},
{"rows":[[8,123,"63f02bfb-b06b-5df5-a413-9ca6ea18b4d0","langflow","instance-123","deployed",false,false,{"time":"2026-11-04T17:38:12.515951Z"},{"time":"2026-11-04T17:38:12.515951Z"},null,null,false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false]],"sql_ref":"selectStatement_697cc5c","columns_ref":"statementFields_1b77d8a"},
{"columns":["count"],"rows":[[7]],"sql_ref":"selectStatement_7a5d0e2"},
{"sql_ref":"selectStatement_f7a0d33","columns_ref":"statementFields_2e05919","rows":[[8,123,"63f02bfb-b06b-5df5-a413-9ca6ea18b4d0","langflow","instance-123","deployed",false,false,{"time":"2026-11-04T17:38:12.515951Z"},{"time":"2026-11-04T17:38:12.515951Z"},null,null,false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[6,0,"system","code","system/genius-agent","deployed",false,true,{"time":"2026-11-04T17:38:06.78428Z"},{"time":"2026-11-04T17:38:06.812114Z"},"Genius Agent","General purpose assistant for complex reasoning and coding",true,{"text":"{\"model\": \"\", \"system_type\": \"genius\", \"capabilities\": [\"file-upload\", \"scheduler\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[5,0,"system","code","system/csghub-docs-agent","deployed",false,true,{"time":"2026-11-04T17:38:06.778662Z"},{"time":"2026-11-04T17:38:06.778662Z"},"CSGHub Docs Agent","Expert documentation assistant for CSGHub platform",true,{"text":"{\"model\": \"\", \"system_type\": \"csghub-docs\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[4,0,"system","code","system/superv2-agent","deployed",false,true,{"time":"2026-11-04T17:38:06.758176Z"},{"time":"2026-11-04T17:38:06.758176Z"},"Superv2 Agent","Advanced AI assistant v2 with comprehensive capabilities",true,{"text":"{\"model\": \"\", \"system_type\": \"superv2\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[1,0,"system","code","system/super-agent","deployed",false,true,{"time":"2026-11-04T17:38:06.749403Z"},{"time":"2026-11-04T17:38:06.749403Z"},"Super Agent","Advanced AI assistant with comprehensive capabilities",true,{"text":"{\"model\": \"\", \"system_type\": \"super\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[3,0,"system","code","system/codesouler-agent","deployed",false,true,{"time":"2026-11-04T17:38:06.749403Z"},{"time":"2026-11-04T17:38:06.749403Z"},"CodeSouler Agent","Expert coding assistant for software development tasks",true,{"text":"{\"model\": \"\", \"system_type\": \"codesouler\", \"capabilities\": []}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[2,0,"system","code","system/deepsearch-agent","deployed",false,true,{"time":"2026-11-04T17:38:06.749403Z"},{"time":"2026-11-04T17:38:06.749403Z"},"Deep Search Agent","Specialized agent for deep web search and information retrieval",true,{"text":"{\"model\": \"\", \"system_type\": \"deepsearch\", \"capabilities\": []}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]]},
{"sql":"UPDATE \"agent_instances\" AS \"agent_instance\" SET \"template_id\" = 123, \"user_uuid\" = '63f02bfb-b06b-5df5-a413-9ca6ea18b4d0', \"type\" = 'langflow', \"content_id\" = 'updated-instance-123', \"draft_public\" = FALSE, \"public\" = TRUE, \"name\" = NULL, \"description\" = NULL, \"built_in\" = FALSE, \"metadata\" = 'null', \"deleted_at\" = NULL, \"kind\" = 'runtime', \"source\" = 'platform', \"relay_agent_id\" = NULL, \"effective_mode\" = NULL, \"storage_policy\" = NULL, \"blueprint\" = NULL, \"blueprint_sha256\" = NULL, \"sandbox_provider\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE (id = 8 AND publication_state = 'deployed') AND \"agent_instance\".\"deleted_at\" IS NULL","affected":1},
{"rows":[[8,123,"63f02bfb-b06b-5df5-a413-9ca6ea18b4d0","langflow","updated-instance-123","deployed",false,true,{"time":"2026-11-04T17:38:12.515951Z"},{"time":"2026-11-04T17:38:12.521335Z"},null,null,false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false]],"sql_ref":"selectStatement_697cc5c","columns_ref":"statementFields_1b77d8a"},
{"tx":"begin"},
{"sql":"SELECT \"agent_instance_session\".\"id\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 8) AND \"agent_instance_session\".\"deleted_at\" IS NULL","columns":["id"]},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET \"deleted_at\" = '{{timestamp}}' WHERE (instance_id = 8) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":0},
{"sql":"UPDATE \"agent_instance_tasks\" AS \"agent_instance_task\" SET \"deleted_at\" = '{{timestamp}}' WHERE (instance_id = 8) AND \"agent_instance_task\".\"deleted_at\" IS NULL","affected":0},
{"sql":"DELETE FROM \"agent_resource_curations\" AS \"agent_resource_curation\" WHERE (entity_type = 'agent_instance') AND (entity_id = '8')","affected":0},
{"sql":"UPDATE \"agent_instances\" AS \"agent_instance\" SET \"deleted_at\" = '{{timestamp}}' WHERE (id = 8) AND \"agent_instance\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"sql_ref":"selectStatement_697cc5c","columns_ref":"statementFields_1b77d8a"},
{"columns":["count"],"rows":[[6]],"sql_ref":"selectStatement_7a5d0e2"},
{"sql_ref":"selectStatement_f7a0d33","columns_ref":"statementFields_2e05919","rows":[[6,0,"system","code","system/genius-agent","deployed",false,true,{"time":"2026-11-04T17:38:06.78428Z"},{"time":"2026-11-04T17:38:06.812114Z"},"Genius Agent","General purpose assistant for complex reasoning and coding",true,{"text":"{\"model\": \"\", \"system_type\": \"genius\", \"capabilities\": [\"file-upload\", \"scheduler\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[5,0,"system","code","system/csghub-docs-agent","deployed",false,true,{"time":"2026-11-04T17:38:06.778662Z"},{"time":"2026-11-04T17:38:06.778662Z"},"CSGHub Docs Agent","Expert documentation assistant for CSGHub platform",true,{"text":"{\"model\": \"\", \"system_type\": \"csghub-docs\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[4,0,"system","code","system/superv2-agent","deployed",false,true,{"time":"2026-11-04T17:38:06.758176Z"},{"time":"2026-11-04T17:38:06.758176Z"},"Superv2 Agent","Advanced AI assistant v2 with comprehensive capabilities",true,{"text":"{\"model\": \"\", \"system_type\": \"superv2\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[1,0,"system","code","system/super-agent","deployed",false,true,{"time":"2026-11-04T17:38:06.749403Z"},{"time":"2026-11-04T17:38:06.749403Z"},"Super Agent","Advanced AI assistant with comprehensive capabilities",true,{"text":"{\"model\": \"\", \"system_type\": \"super\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[2,0,"system","code","system/deepsearch-agent","deployed",false,true,{"time":"2026-11-04T17:38:06.749403Z"},{"time":"2026-11-04T17:38:06.749403Z"},"Deep Search Agent","Specialized agent for deep web search and information retrieval",true,{"text":"{\"model\": \"\", \"system_type\": \"deepsearch\", \"capabilities\": []}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[3,0,"system","code","system/codesouler-agent","deployed",false,true,{"time":"2026-11-04T17:38:06.749403Z"},{"time":"2026-11-04T17:38:06.749403Z"},"CodeSouler Agent","Expert coding assistant for software development tasks",true,{"text":"{\"model\": \"\", \"system_type\": \"codesouler\", \"capabilities\": []}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]]}
]`,
		},
		"TestAgentInstanceStore_Curation": {
			"default": `[
{"rows":[[34,"deployed",null,null,null,"runtime","platform",null,null,null,null,null,null,{"clock_offset_us":-19596},{"clock_offset_us":-19596}]],"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'b28ed842-dd84-5007-b7b9-5b5672710570', 'langflow', 'curation-a', DEFAULT, FALSE, TRUE, DEFAULT, DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"name\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","columns_ref":"agentInstancesFields_45c5bdc_publication"},
{"rows":[[35,"deployed",null,null,null,"runtime","platform",null,null,null,null,null,null,{"clock_offset_us":-19596},{"clock_offset_us":-19596}]],"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'b28ed842-dd84-5007-b7b9-5b5672710570', 'langflow', 'curation-b', DEFAULT, FALSE, TRUE, DEFAULT, DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"name\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","columns_ref":"agentInstancesFields_45c5bdc_publication"},
{"columns":["id","weight","recommended","created_at","updated_at"],"rows":[[8,0,false,{"clock_offset_us":-19596},{"clock_offset_us":-19596}]],"sql":"INSERT INTO \"agent_resource_curations\" AS \"agent_resource_curation\" (\"id\", \"entity_type\", \"entity_id\", \"weight\", \"recommended\", \"unlisted\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'agent_instance', '34', DEFAULT, DEFAULT, TRUE, DEFAULT, DEFAULT) ON CONFLICT (entity_type, entity_id) DO UPDATE SET unlisted = EXCLUDED.unlisted, updated_at = NOW() RETURNING \"id\", \"weight\", \"recommended\", \"created_at\", \"updated_at\""},
{"columns":["count"],"rows":[[7]],"sql_ref":"selectStatement_e84fb84"},
{"sql_ref":"selectStatement_9692a84","columns_ref":"statementFields_2e05919","rows":[[35,1,"b28ed842-dd84-5007-b7b9-5b5672710570","langflow","curation-b","deployed",false,true,{"clock_offset_us":-19596},{"clock_offset_us":-19596},null,null,false,{"bytes":"bnVsbA=="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[6,0,"system","code","system/genius-agent","deployed",false,true,{"clock_offset_us":-287161007},{"clock_offset_us":-287132695},"Genius Agent","General purpose assistant for complex reasoning and coding",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAiZ2VuaXVzIiwgImNhcGFiaWxpdGllcyI6IFsiZmlsZS11cGxvYWQiLCAic2NoZWR1bGVyIl19"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[5,0,"system","code","system/csghub-docs-agent","deployed",false,true,{"clock_offset_us":-287166351},{"clock_offset_us":-287166351},"CSGHub Docs Agent","Expert documentation assistant for CSGHub platform",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAiY3NnaHViLWRvY3MiLCAiY2FwYWJpbGl0aWVzIjogWyJmaWxlLXVwbG9hZCJdfQ=="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[4,0,"system","code","system/superv2-agent","deployed",false,true,{"clock_offset_us":-287187176},{"clock_offset_us":-287187176},"Superv2 Agent","Advanced AI assistant v2 with comprehensive capabilities",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAic3VwZXJ2MiIsICJjYXBhYmlsaXRpZXMiOiBbImZpbGUtdXBsb2FkIl19"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[1,0,"system","code","system/super-agent","deployed",false,true,{"clock_offset_us":-287195793},{"clock_offset_us":-287195793},"Super Agent","Advanced AI assistant with comprehensive capabilities",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAic3VwZXIiLCAiY2FwYWJpbGl0aWVzIjogWyJmaWxlLXVwbG9hZCJdfQ=="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[3,0,"system","code","system/codesouler-agent","deployed",false,true,{"clock_offset_us":-287195793},{"clock_offset_us":-287195793},"CodeSouler Agent","Expert coding assistant for software development tasks",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAiY29kZXNvdWxlciIsICJjYXBhYmlsaXRpZXMiOiBbXX0="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[2,0,"system","code","system/deepsearch-agent","deployed",false,true,{"clock_offset_us":-287195793},{"clock_offset_us":-287195793},"Deep Search Agent","Specialized agent for deep web search and information retrieval",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAiZGVlcHNlYXJjaCIsICJjYXBhYmlsaXRpZXMiOiBbXX0="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]]},
{"columns":["count"],"rows":[[7]],"sql_ref":"selectStatement_e84fb84"},
{"sql_ref":"selectStatement_9692a84","columns_ref":"statementFields_2e05919","rows":[[35,1,"b28ed842-dd84-5007-b7b9-5b5672710570","langflow","curation-b","deployed",false,true,{"clock_offset_us":-19596},{"clock_offset_us":-19596},null,null,false,{"bytes":"bnVsbA=="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[6,0,"system","code","system/genius-agent","deployed",false,true,{"clock_offset_us":-287161007},{"clock_offset_us":-287132695},"Genius Agent","General purpose assistant for complex reasoning and coding",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAiZ2VuaXVzIiwgImNhcGFiaWxpdGllcyI6IFsiZmlsZS11cGxvYWQiLCAic2NoZWR1bGVyIl19"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[5,0,"system","code","system/csghub-docs-agent","deployed",false,true,{"clock_offset_us":-287166351},{"clock_offset_us":-287166351},"CSGHub Docs Agent","Expert documentation assistant for CSGHub platform",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAiY3NnaHViLWRvY3MiLCAiY2FwYWJpbGl0aWVzIjogWyJmaWxlLXVwbG9hZCJdfQ=="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[4,0,"system","code","system/superv2-agent","deployed",false,true,{"clock_offset_us":-287187176},{"clock_offset_us":-287187176},"Superv2 Agent","Advanced AI assistant v2 with comprehensive capabilities",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAic3VwZXJ2MiIsICJjYXBhYmlsaXRpZXMiOiBbImZpbGUtdXBsb2FkIl19"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[1,0,"system","code","system/super-agent","deployed",false,true,{"clock_offset_us":-287195793},{"clock_offset_us":-287195793},"Super Agent","Advanced AI assistant with comprehensive capabilities",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAic3VwZXIiLCAiY2FwYWJpbGl0aWVzIjogWyJmaWxlLXVwbG9hZCJdfQ=="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[3,0,"system","code","system/codesouler-agent","deployed",false,true,{"clock_offset_us":-287195793},{"clock_offset_us":-287195793},"CodeSouler Agent","Expert coding assistant for software development tasks",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAiY29kZXNvdWxlciIsICJjYXBhYmlsaXRpZXMiOiBbXX0="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[2,0,"system","code","system/deepsearch-agent","deployed",false,true,{"clock_offset_us":-287195793},{"clock_offset_us":-287195793},"Deep Search Agent","Specialized agent for deep web search and information retrieval",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAiZGVlcHNlYXJjaCIsICJjYXBhYmlsaXRpZXMiOiBbXX0="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]]},
{"columns":["count"],"rows":[[8]],"sql":"SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b28ed842-dd84-5007-b7b9-5b5672710570' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'b28ed842-dd84-5007-b7b9-5b5672710570' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'b28ed842-dd84-5007-b7b9-5b5672710570' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')"},
{"sql":"SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'b28ed842-dd84-5007-b7b9-5b5672710570' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'b28ed842-dd84-5007-b7b9-5b5672710570' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'b28ed842-dd84-5007-b7b9-5b5672710570' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 100","columns_ref":"statementFields_2e05919","rows":[[34,1,"b28ed842-dd84-5007-b7b9-5b5672710570","langflow","curation-a","deployed",false,true,{"clock_offset_us":-19596},{"clock_offset_us":-19596},null,null,false,{"bytes":"bnVsbA=="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[35,1,"b28ed842-dd84-5007-b7b9-5b5672710570","langflow","curation-b","deployed",false,true,{"clock_offset_us":-19596},{"clock_offset_us":-19596},null,null,false,{"bytes":"bnVsbA=="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[6,0,"system","code","system/genius-agent","deployed",false,true,{"clock_offset_us":-287161007},{"clock_offset_us":-287132695},"Genius Agent","General purpose assistant for complex reasoning and coding",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAiZ2VuaXVzIiwgImNhcGFiaWxpdGllcyI6IFsiZmlsZS11cGxvYWQiLCAic2NoZWR1bGVyIl19"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[5,0,"system","code","system/csghub-docs-agent","deployed",false,true,{"clock_offset_us":-287166351},{"clock_offset_us":-287166351},"CSGHub Docs Agent","Expert documentation assistant for CSGHub platform",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAiY3NnaHViLWRvY3MiLCAiY2FwYWJpbGl0aWVzIjogWyJmaWxlLXVwbG9hZCJdfQ=="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[4,0,"system","code","system/superv2-agent","deployed",false,true,{"clock_offset_us":-287187176},{"clock_offset_us":-287187176},"Superv2 Agent","Advanced AI assistant v2 with comprehensive capabilities",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAic3VwZXJ2MiIsICJjYXBhYmlsaXRpZXMiOiBbImZpbGUtdXBsb2FkIl19"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[1,0,"system","code","system/super-agent","deployed",false,true,{"clock_offset_us":-287195793},{"clock_offset_us":-287195793},"Super Agent","Advanced AI assistant with comprehensive capabilities",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAic3VwZXIiLCAiY2FwYWJpbGl0aWVzIjogWyJmaWxlLXVwbG9hZCJdfQ=="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[3,0,"system","code","system/codesouler-agent","deployed",false,true,{"clock_offset_us":-287195793},{"clock_offset_us":-287195793},"CodeSouler Agent","Expert coding assistant for software development tasks",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAiY29kZXNvdWxlciIsICJjYXBhYmlsaXRpZXMiOiBbXX0="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[2,0,"system","code","system/deepsearch-agent","deployed",false,true,{"clock_offset_us":-287195793},{"clock_offset_us":-287195793},"Deep Search Agent","Specialized agent for deep web search and information retrieval",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAiZGVlcHNlYXJjaCIsICJjYXBhYmlsaXRpZXMiOiBbXX0="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]]},
{"columns":["count"],"rows":[[2]],"sql":"SELECT count(*) FROM agent_instances AS ai LEFT JOIN users AS owner_u ON owner_u.uuid = ai.user_uuid LEFT JOIN namespaces AS owner_ns ON owner_ns.user_id = owner_u.id AND owner_ns.namespace_type = 'user' AND owner_ns.deleted_at IS NULL LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.public = TRUE) AND (ai.built_in = FALSE AND ai.source = 'platform')"},
{"columns":["id","template_id","user_uuid","type","content_id","publication_state","draft_public","public","created_at","updated_at","name","description","built_in","metadata","deleted_at","kind","deletion_started_at","effective_mode","storage_policy","blueprint","blueprint_sha256","source","relay_agent_id","namespace_path","curation_weight","recommended","unlisted"],"sql":"SELECT ai.*, COALESCE(owner_ns.path, '') AS namespace_path, COALESCE(cur.weight, 0) AS curation_weight, COALESCE(cur.recommended, false) AS recommended, COALESCE(cur.unlisted, false) AS unlisted FROM agent_instances AS ai LEFT JOIN users AS owner_u ON owner_u.uuid = ai.user_uuid LEFT JOIN namespaces AS owner_ns ON owner_ns.user_id = owner_u.id AND owner_ns.namespace_type = 'user' AND owner_ns.deleted_at IS NULL LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.public = TRUE) AND (ai.built_in = FALSE AND ai.source = 'platform') ORDER BY recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 100","rows":[[34,1,"b28ed842-dd84-5007-b7b9-5b5672710570","langflow","curation-a","deployed",false,true,{"clock_offset_us":-19596},{"clock_offset_us":-19596},null,null,false,{"bytes":"bnVsbA=="},null,"runtime",null,null,null,null,null,"platform",null,"",0,false,true],[35,1,"b28ed842-dd84-5007-b7b9-5b5672710570","langflow","curation-b","deployed",false,true,{"clock_offset_us":-19596},{"clock_offset_us":-19596},null,null,false,{"bytes":"bnVsbA=="},null,"runtime",null,null,null,null,null,"platform",null,"",0,false,false]]},
{"columns":["id","recommended"],"rows":[[35,false]],"sql":"SELECT ai.id, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.public = TRUE) AND (ai.built_in = FALSE AND ai.source = 'platform') AND (COALESCE(cur.unlisted, false) = FALSE) ORDER BY recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC"},
{"columns":["id","weight","unlisted","created_at","updated_at"],"rows":[[9,0,false,{"clock_offset_us":-19596},{"clock_offset_us":-19596}]],"sql":"INSERT INTO \"agent_resource_curations\" AS \"agent_resource_curation\" (\"id\", \"entity_type\", \"entity_id\", \"weight\", \"recommended\", \"unlisted\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'agent_instance', '35', DEFAULT, TRUE, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (entity_type, entity_id) DO UPDATE SET recommended = EXCLUDED.recommended, updated_at = NOW() RETURNING \"id\", \"weight\", \"unlisted\", \"created_at\", \"updated_at\""},
{"columns":["count"],"rows":[[7]],"sql_ref":"selectStatement_e84fb84"},
{"sql_ref":"selectStatement_9692a84","columns_ref":"statementFields_2e05919","rows":[[35,1,"b28ed842-dd84-5007-b7b9-5b5672710570","langflow","curation-b","deployed",false,true,{"clock_offset_us":-19596},{"clock_offset_us":-19596},null,null,false,{"bytes":"bnVsbA=="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,true],[6,0,"system","code","system/genius-agent","deployed",false,true,{"clock_offset_us":-287161007},{"clock_offset_us":-287132695},"Genius Agent","General purpose assistant for complex reasoning and coding",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAiZ2VuaXVzIiwgImNhcGFiaWxpdGllcyI6IFsiZmlsZS11cGxvYWQiLCAic2NoZWR1bGVyIl19"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[5,0,"system","code","system/csghub-docs-agent","deployed",false,true,{"clock_offset_us":-287166351},{"clock_offset_us":-287166351},"CSGHub Docs Agent","Expert documentation assistant for CSGHub platform",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAiY3NnaHViLWRvY3MiLCAiY2FwYWJpbGl0aWVzIjogWyJmaWxlLXVwbG9hZCJdfQ=="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[4,0,"system","code","system/superv2-agent","deployed",false,true,{"clock_offset_us":-287187176},{"clock_offset_us":-287187176},"Superv2 Agent","Advanced AI assistant v2 with comprehensive capabilities",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAic3VwZXJ2MiIsICJjYXBhYmlsaXRpZXMiOiBbImZpbGUtdXBsb2FkIl19"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[1,0,"system","code","system/super-agent","deployed",false,true,{"clock_offset_us":-287195793},{"clock_offset_us":-287195793},"Super Agent","Advanced AI assistant with comprehensive capabilities",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAic3VwZXIiLCAiY2FwYWJpbGl0aWVzIjogWyJmaWxlLXVwbG9hZCJdfQ=="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[3,0,"system","code","system/codesouler-agent","deployed",false,true,{"clock_offset_us":-287195793},{"clock_offset_us":-287195793},"CodeSouler Agent","Expert coding assistant for software development tasks",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAiY29kZXNvdWxlciIsICJjYXBhYmlsaXRpZXMiOiBbXX0="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[2,0,"system","code","system/deepsearch-agent","deployed",false,true,{"clock_offset_us":-287195793},{"clock_offset_us":-287195793},"Deep Search Agent","Specialized agent for deep web search and information retrieval",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAiZGVlcHNlYXJjaCIsICJjYXBhYmlsaXRpZXMiOiBbXX0="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]]},
{"columns":["id","weight","unlisted","created_at","updated_at"],"rows":[[8,0,false,{"clock_offset_us":-19596},{"clock_offset_us":-19596}]],"sql":"INSERT INTO \"agent_resource_curations\" AS \"agent_resource_curation\" (\"id\", \"entity_type\", \"entity_id\", \"weight\", \"recommended\", \"unlisted\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'agent_instance', '34', DEFAULT, TRUE, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (entity_type, entity_id) DO UPDATE SET recommended = EXCLUDED.recommended, unlisted = EXCLUDED.unlisted, updated_at = NOW() RETURNING \"id\", \"weight\", \"unlisted\", \"created_at\", \"updated_at\""},
{"columns":["id","recommended","unlisted","created_at","updated_at"],"alternates":["INSERT INTO \"agent_resource_curations\" AS \"agent_resource_curation\" (\"id\", \"entity_type\", \"entity_id\", \"weight\", \"recommended\", \"unlisted\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'agent_instance', '35', 2, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 'agent_instance', '34', 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (entity_type, entity_id) DO UPDATE SET weight = EXCLUDED.weight, updated_at = NOW() RETURNING \"id\", \"recommended\", \"unlisted\", \"created_at\", \"updated_at\""],"sql":"INSERT INTO \"agent_resource_curations\" AS \"agent_resource_curation\" (\"id\", \"entity_type\", \"entity_id\", \"weight\", \"recommended\", \"unlisted\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'agent_instance', '34', 1, DEFAULT, DEFAULT, DEFAULT, DEFAULT), (DEFAULT, 'agent_instance', '35', 2, DEFAULT, DEFAULT, DEFAULT, DEFAULT) ON CONFLICT (entity_type, entity_id) DO UPDATE SET weight = EXCLUDED.weight, updated_at = NOW() RETURNING \"id\", \"recommended\", \"unlisted\", \"created_at\", \"updated_at\"","rows":[
  [8,true,false,{"clock_offset_us":-19596},{"clock_offset_us":-19596}],
  [9,true,false,{"clock_offset_us":-19596},{"clock_offset_us":-19596}]
]},
{"columns":["count"],"rows":[[8]],"sql_ref":"selectStatement_e84fb84"},
{"sql_ref":"selectStatement_9692a84","columns_ref":"statementFields_2e05919","rows":[[35,1,"b28ed842-dd84-5007-b7b9-5b5672710570","langflow","curation-b","deployed",false,true,{"clock_offset_us":-19596},{"clock_offset_us":-19596},null,null,false,{"bytes":"bnVsbA=="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,true],[34,1,"b28ed842-dd84-5007-b7b9-5b5672710570","langflow","curation-a","deployed",false,true,{"clock_offset_us":-19596},{"clock_offset_us":-19596},null,null,false,{"bytes":"bnVsbA=="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,true],[6,0,"system","code","system/genius-agent","deployed",false,true,{"clock_offset_us":-287161007},{"clock_offset_us":-287132695},"Genius Agent","General purpose assistant for complex reasoning and coding",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAiZ2VuaXVzIiwgImNhcGFiaWxpdGllcyI6IFsiZmlsZS11cGxvYWQiLCAic2NoZWR1bGVyIl19"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[5,0,"system","code","system/csghub-docs-agent","deployed",false,true,{"clock_offset_us":-287166351},{"clock_offset_us":-287166351},"CSGHub Docs Agent","Expert documentation assistant for CSGHub platform",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAiY3NnaHViLWRvY3MiLCAiY2FwYWJpbGl0aWVzIjogWyJmaWxlLXVwbG9hZCJdfQ=="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[4,0,"system","code","system/superv2-agent","deployed",false,true,{"clock_offset_us":-287187176},{"clock_offset_us":-287187176},"Superv2 Agent","Advanced AI assistant v2 with comprehensive capabilities",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAic3VwZXJ2MiIsICJjYXBhYmlsaXRpZXMiOiBbImZpbGUtdXBsb2FkIl19"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[1,0,"system","code","system/super-agent","deployed",false,true,{"clock_offset_us":-287195793},{"clock_offset_us":-287195793},"Super Agent","Advanced AI assistant with comprehensive capabilities",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAic3VwZXIiLCAiY2FwYWJpbGl0aWVzIjogWyJmaWxlLXVwbG9hZCJdfQ=="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[3,0,"system","code","system/codesouler-agent","deployed",false,true,{"clock_offset_us":-287195793},{"clock_offset_us":-287195793},"CodeSouler Agent","Expert coding assistant for software development tasks",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAiY29kZXNvdWxlciIsICJjYXBhYmlsaXRpZXMiOiBbXX0="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[2,0,"system","code","system/deepsearch-agent","deployed",false,true,{"clock_offset_us":-287195793},{"clock_offset_us":-287195793},"Deep Search Agent","Specialized agent for deep web search and information retrieval",true,{"bytes":"eyJtb2RlbCI6ICIiLCAic3lzdGVtX3R5cGUiOiAiZGVlcHNlYXJjaCIsICJjYXBhYmlsaXRpZXMiOiBbXX0="},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]]},
{"tx":"begin"},
{"columns":["id"],"rows":[],"sql":"SELECT \"agent_instance_session\".\"id\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 34) AND \"agent_instance_session\".\"deleted_at\" IS NULL"},
{"affected":0,"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET \"deleted_at\" = '{{timestamp}}' WHERE (instance_id = 34) AND \"agent_instance_session\".\"deleted_at\" IS NULL","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:23.797351+00:00"}]},
{"affected":0,"sql":"UPDATE \"agent_instance_tasks\" AS \"agent_instance_task\" SET \"deleted_at\" = '{{timestamp}}' WHERE (instance_id = 34) AND \"agent_instance_task\".\"deleted_at\" IS NULL","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:23.797608+00:00"}]},
{"affected":1,"sql":"DELETE FROM \"agent_resource_curations\" AS \"agent_resource_curation\" WHERE (entity_type = 'agent_instance') AND (entity_id = '34')"},
{"affected":1,"sql":"UPDATE \"agent_instances\" AS \"agent_instance\" SET \"deleted_at\" = '{{timestamp}}' WHERE (id = 34) AND \"agent_instance\".\"deleted_at\" IS NULL","bindings":[{"kind":"timestamp","value":"2026-11-13 15:40:23.798225+00:00"}]},
{"tx":"commit"},
{"columns":["id","entity_type","entity_id","weight","recommended","unlisted","created_at","updated_at"],"rows":[],"sql":"SELECT \"agent_resource_curation\".\"id\", \"agent_resource_curation\".\"entity_type\", \"agent_resource_curation\".\"entity_id\", \"agent_resource_curation\".\"weight\", \"agent_resource_curation\".\"recommended\", \"agent_resource_curation\".\"unlisted\", \"agent_resource_curation\".\"created_at\", \"agent_resource_curation\".\"updated_at\" FROM \"agent_resource_curations\" AS \"agent_resource_curation\" WHERE (entity_type = 'agent_instance') AND (entity_id = '34')"}
]`,
		},
		"TestAgentInstanceStore_Delete_NonExistent": {
			"default": `[
{"tx":"begin"},
{"sql":"SELECT \"agent_instance_session\".\"id\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 99999) AND \"agent_instance_session\".\"deleted_at\" IS NULL","columns":["id"]},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET \"deleted_at\" = '{{timestamp}}' WHERE (instance_id = 99999) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":0},
{"sql":"UPDATE \"agent_instance_tasks\" AS \"agent_instance_task\" SET \"deleted_at\" = '{{timestamp}}' WHERE (instance_id = 99999) AND \"agent_instance_task\".\"deleted_at\" IS NULL","affected":0},
{"sql":"DELETE FROM \"agent_resource_curations\" AS \"agent_resource_curation\" WHERE (entity_type = 'agent_instance') AND (entity_id = '99999')","affected":0},
{"sql":"UPDATE \"agent_instances\" AS \"agent_instance\" SET \"deleted_at\" = '{{timestamp}}' WHERE (id = 99999) AND \"agent_instance\".\"deleted_at\" IS NULL","affected":0},
{"tx":"rollback"}
]`,
		},
		"TestAgentInstanceStore_Delete_WithCascadingSoftDelete": {
			"default": `[
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, '2beeb6ed-d98c-5b28-a01f-d3dd68f49d68', 'langflow', 'test-instance', DEFAULT, FALSE, FALSE, DEFAULT, DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"name\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[9,"deployed",null,null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:38:12.632962Z"},{"time":"2026-11-04T17:38:12.632962Z"}]],"columns_ref":"agentInstancesFields_45c5bdc_publication"},
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'd501dc96-47e9-541d-bff0-43e7e843250a', 'Session 1', 9, '2beeb6ed-d98c-5b28-a01f-d3dd68f49d68', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[14,null,{"time":"2026-11-04T17:38:12.632962Z"},{"time":"2026-11-04T17:38:12.632962Z"}]]},
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'd50fd6d9-7b18-58db-9920-8175164e1623', 'Session 2', 9, '2beeb6ed-d98c-5b28-a01f-d3dd68f49d68', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[15,null,{"time":"2026-11-04T17:38:12.632962Z"},{"time":"2026-11-04T17:38:12.632962Z"}]]},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[0]],"sql_ref":"selectAgentInstanceSessions_72e84da"},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ca46a5a2-68eb-5b41-97e8-e8be274308a4', 14, TRUE, 1, 'User message 1', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","feedback","feedback_reason","is_rewritten","deleted_at","created_at","updated_at"],"rows":[[33,"none",null,false,null,{"time":"2026-11-04T17:38:12.632962Z"},{"time":"2026-11-04T17:38:12.632962Z"}]]},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET last_turn = 1 WHERE (id = 14) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[1]],"sql_ref":"selectAgentInstanceSessions_72e84da"},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 14) AND (request = FALSE) AND (turn = 1) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[0]]},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 14) AND (request = TRUE) AND (turn = 1) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '1fb1570c-9279-5b7b-8b98-e70ae40cb00f', 14, FALSE, 1, 'Assistant response 1', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","feedback","feedback_reason","is_rewritten","deleted_at","created_at","updated_at"],"rows":[[34,"none",null,false,null,{"time":"2026-11-04T17:38:12.632962Z"},{"time":"2026-11-04T17:38:12.632962Z"}]]},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET updated_at = now() WHERE (id = 14) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"SELECT last_turn FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (id = 15) AND \"agent_instance_session\".\"deleted_at\" IS NULL FOR UPDATE","columns":["last_turn"],"rows":[[0]]},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'b7a52a9c-b339-55d5-976e-d45e1a98fa25', 15, TRUE, 1, 'User message 2', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","feedback","feedback_reason","is_rewritten","deleted_at","created_at","updated_at"],"rows":[[35,"none",null,false,null,{"time":"2026-11-04T17:38:12.632962Z"},{"time":"2026-11-04T17:38:12.632962Z"}]]},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET last_turn = 1 WHERE (id = 15) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"sql":"INSERT INTO \"agent_instance_tasks\" (\"id\", \"instance_id\", \"task_type\", \"task_id\", \"session_uuid\", \"user_uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 9, 'finetuneJob', 'task-1', 'd501dc96-47e9-541d-bff0-43e7e843250a', '2beeb6ed-d98c-5b28-a01f-d3dd68f49d68', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[3,null,{"time":"2026-11-04T17:38:12.632962Z"},{"time":"2026-11-04T17:38:12.632962Z"}]]},
{"sql":"INSERT INTO \"agent_instance_tasks\" (\"id\", \"instance_id\", \"task_type\", \"task_id\", \"session_uuid\", \"user_uuid\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 9, 'inference', 'task-2', 'd50fd6d9-7b18-58db-9920-8175164e1623', '2beeb6ed-d98c-5b28-a01f-d3dd68f49d68', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[4,null,{"time":"2026-11-04T17:38:12.632962Z"},{"time":"2026-11-04T17:38:12.632962Z"}]]},
{"rows":[[9,1,"2beeb6ed-d98c-5b28-a01f-d3dd68f49d68","langflow","test-instance","deployed",false,false,{"time":"2026-11-04T17:38:12.632962Z"},{"time":"2026-11-04T17:38:12.632962Z"},null,null,false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false]],"sql_ref":"selectStatement_eb835ff","columns_ref":"statementFields_1b77d8a"},
{"sql_ref":"selectAgentInstanceSessions_b55d6ec","columns_ref":"agentInstanceSessionsFields_4fc88cc","rows":[
  [14,"d501dc96-47e9-541d-bff0-43e7e843250a","Session 1",9,"2beeb6ed-d98c-5b28-a01f-d3dd68f49d68","langflow",1,null,{"time":"2026-11-04T17:38:12.632962Z"},{"time":"2026-11-04T17:38:12.632962Z"}],
  [15,"d50fd6d9-7b18-58db-9920-8175164e1623","Session 2",9,"2beeb6ed-d98c-5b28-a01f-d3dd68f49d68","langflow",1,null,{"time":"2026-11-04T17:38:12.632962Z"},{"time":"2026-11-04T17:38:12.632962Z"}]
]},
{"sql_ref":"selectAgentInstanceSessionHistories_5f69433","columns_ref":"agentInstanceSessionHistoriesFields_7477dc6","rows":[
  [33,"ca46a5a2-68eb-5b41-97e8-e8be274308a4",14,true,1,"User message 1","none",null,false,null,{"time":"2026-11-04T17:38:12.632962Z"},{"time":"2026-11-04T17:38:12.632962Z"}],
  [34,"1fb1570c-9279-5b7b-8b98-e70ae40cb00f",14,false,1,"Assistant response 1","none",null,false,null,{"time":"2026-11-04T17:38:12.632962Z"},{"time":"2026-11-04T17:38:12.632962Z"}]
]},
{"rows":[[35,"b7a52a9c-b339-55d5-976e-d45e1a98fa25",15,true,1,"User message 2","none",null,false,null,{"time":"2026-11-04T17:38:12.632962Z"},{"time":"2026-11-04T17:38:12.632962Z"}]],"sql_ref":"selectAgentInstanceSessionHistories_d0aee9d","columns_ref":"agentInstanceSessionHistoriesFields_7477dc6"},
{"tx":"begin"},
{"sql":"SELECT \"agent_instance_session\".\"id\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 9) AND \"agent_instance_session\".\"deleted_at\" IS NULL","columns":["id"],"rows":[
  [14],
  [15]
]},
{"sql":"UPDATE \"agent_instance_session_histories\" AS \"agent_instance_session_history\" SET \"deleted_at\" = '{{timestamp}}' WHERE (session_id IN (14, 15)) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","affected":3},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET \"deleted_at\" = '{{timestamp}}' WHERE (instance_id = 9) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":2},
{"sql":"UPDATE \"agent_instance_tasks\" AS \"agent_instance_task\" SET \"deleted_at\" = '{{timestamp}}' WHERE (instance_id = 9) AND \"agent_instance_task\".\"deleted_at\" IS NULL","affected":2},
{"sql":"DELETE FROM \"agent_resource_curations\" AS \"agent_resource_curation\" WHERE (entity_type = 'agent_instance') AND (entity_id = '9')","affected":0},
{"sql":"UPDATE \"agent_instances\" AS \"agent_instance\" SET \"deleted_at\" = '{{timestamp}}' WHERE (id = 9) AND \"agent_instance\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"sql_ref":"selectStatement_eb835ff","columns_ref":"statementFields_1b77d8a"},
{"sql":"SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '2beeb6ed-d98c-5b28-a01f-d3dd68f49d68' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = '2beeb6ed-d98c-5b28-a01f-d3dd68f49d68' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = '2beeb6ed-d98c-5b28-a01f-d3dd68f49d68' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')","columns":["count"],"rows":[[6]]},
{"sql":"SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '2beeb6ed-d98c-5b28-a01f-d3dd68f49d68' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = '2beeb6ed-d98c-5b28-a01f-d3dd68f49d68' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = '2beeb6ed-d98c-5b28-a01f-d3dd68f49d68' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 10","columns_ref":"statementFields_2e05919","rows":[[6,0,"system","code","system/genius-agent","deployed",false,true,{"time":"2026-11-04T17:38:06.78428Z"},{"time":"2026-11-04T17:38:06.812114Z"},"Genius Agent","General purpose assistant for complex reasoning and coding",true,{"text":"{\"model\": \"\", \"system_type\": \"genius\", \"capabilities\": [\"file-upload\", \"scheduler\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[5,0,"system","code","system/csghub-docs-agent","deployed",false,true,{"time":"2026-11-04T17:38:06.778662Z"},{"time":"2026-11-04T17:38:06.778662Z"},"CSGHub Docs Agent","Expert documentation assistant for CSGHub platform",true,{"text":"{\"model\": \"\", \"system_type\": \"csghub-docs\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[4,0,"system","code","system/superv2-agent","deployed",false,true,{"time":"2026-11-04T17:38:06.758176Z"},{"time":"2026-11-04T17:38:06.758176Z"},"Superv2 Agent","Advanced AI assistant v2 with comprehensive capabilities",true,{"text":"{\"model\": \"\", \"system_type\": \"superv2\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[1,0,"system","code","system/super-agent","deployed",false,true,{"time":"2026-11-04T17:38:06.749403Z"},{"time":"2026-11-04T17:38:06.749403Z"},"Super Agent","Advanced AI assistant with comprehensive capabilities",true,{"text":"{\"model\": \"\", \"system_type\": \"super\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[2,0,"system","code","system/deepsearch-agent","deployed",false,true,{"time":"2026-11-04T17:38:06.749403Z"},{"time":"2026-11-04T17:38:06.749403Z"},"Deep Search Agent","Specialized agent for deep web search and information retrieval",true,{"text":"{\"model\": \"\", \"system_type\": \"deepsearch\", \"capabilities\": []}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[3,0,"system","code","system/codesouler-agent","deployed",false,true,{"time":"2026-11-04T17:38:06.749403Z"},{"time":"2026-11-04T17:38:06.749403Z"},"CodeSouler Agent","Expert coding assistant for software development tasks",true,{"text":"{\"model\": \"\", \"system_type\": \"codesouler\", \"capabilities\": []}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]]},
{"sql_ref":"selectAgentInstanceSessions_b55d6ec","columns_ref":"agentInstanceSessionsFields_4fc88cc"},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (id = 14) AND \"agent_instance_session\".\"deleted_at\" IS NULL","columns_ref":"agentInstanceSessionsFields_4fc88cc"},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (id = 15) AND \"agent_instance_session\".\"deleted_at\" IS NULL","columns_ref":"agentInstanceSessionsFields_4fc88cc"},
{"sql_ref":"selectAgentInstanceSessionHistories_5f69433","columns_ref":"agentInstanceSessionHistoriesFields_7477dc6"},
{"sql_ref":"selectAgentInstanceSessionHistories_d0aee9d","columns_ref":"agentInstanceSessionHistoriesFields_7477dc6"},
{"sql":"SELECT ait.id, ait.task_id, aw.task_name AS task_name, 'finetuneJob' AS task_type, CAST(aw.status AS TEXT) AS status, ait.instance_id, ait.session_uuid, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, ait.updated_at, ait.created_at FROM agent_instance_tasks AS ait JOIN argo_workflows AS aw ON ait.task_id = aw.task_id LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '2beeb6ed-d98c-5b28-a01f-d3dd68f49d68' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_task' AND pin_pref.entity_id = CAST(ait.id AS TEXT) WHERE (ait.deleted_at IS NULL) AND (ait.user_uuid = '2beeb6ed-d98c-5b28-a01f-d3dd68f49d68') AND (ait.task_type = 'finetuneJob')","columns_ref":"statementFields_851120d"},
{"sql":"SELECT ait.id, ait.task_id, d.deploy_name AS task_name, 'inference' AS task_type, CAST(d.status AS TEXT) AS status, ait.instance_id, ait.session_uuid, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, ait.updated_at, ait.created_at FROM agent_instance_tasks AS ait JOIN deploys AS d ON ait.task_id = CAST(d.id AS TEXT) LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '2beeb6ed-d98c-5b28-a01f-d3dd68f49d68' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_task' AND pin_pref.entity_id = CAST(ait.id AS TEXT) WHERE (ait.deleted_at IS NULL) AND (ait.user_uuid = '2beeb6ed-d98c-5b28-a01f-d3dd68f49d68') AND (ait.task_type = 'inference') AND (d.status != 27)","columns_ref":"statementFields_851120d"}
]`,
		},
		"TestAgentInstanceStore_Delete_WithNoRelatedRecords": {
			"default": `[
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'fabc19ae-31da-5af8-9c05-71bbbeff4a54', 'langflow', 'isolated-instance', DEFAULT, FALSE, FALSE, DEFAULT, DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"name\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[10,"deployed",null,null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:38:12.681009Z"},{"time":"2026-11-04T17:38:12.681009Z"}]],"columns_ref":"agentInstancesFields_45c5bdc_publication"},
{"tx":"begin"},
{"sql":"SELECT \"agent_instance_session\".\"id\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 10) AND \"agent_instance_session\".\"deleted_at\" IS NULL","columns":["id"]},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET \"deleted_at\" = '{{timestamp}}' WHERE (instance_id = 10) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":0},
{"sql":"UPDATE \"agent_instance_tasks\" AS \"agent_instance_task\" SET \"deleted_at\" = '{{timestamp}}' WHERE (instance_id = 10) AND \"agent_instance_task\".\"deleted_at\" IS NULL","affected":0},
{"sql":"DELETE FROM \"agent_resource_curations\" AS \"agent_resource_curation\" WHERE (entity_type = 'agent_instance') AND (entity_id = '10')","affected":0},
{"sql":"UPDATE \"agent_instances\" AS \"agent_instance\" SET \"deleted_at\" = '{{timestamp}}' WHERE (id = 10) AND \"agent_instance\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"sql":"SELECT ai.*, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared FROM agent_instances AS ai WHERE (ai.deleted_at IS NULL) AND (ai.id = 10)","columns_ref":"statementFields_1b77d8a"}
]`,
		},
		"TestAgentInstanceStore_IsInstanceExistsByContentID_EmptyParameters": {
			"default": `[
]`,
		},
		"TestAgentInstanceStore_CountByUserAndType": {
			"default": `[
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAgentInstances_7564c36"},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'fbe774b7-23da-5063-93ee-60db9347fdcc', 'langflow', 'content-1', DEFAULT, FALSE, FALSE, DEFAULT, DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"name\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[28,"deployed",null,null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.503044Z"},{"time":"2026-11-04T17:18:39.503044Z"}]],"columns_ref":"agentInstancesFields_45c5bdc_publication"},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2, 'fbe774b7-23da-5063-93ee-60db9347fdcc', 'langflow', 'content-2', DEFAULT, FALSE, FALSE, DEFAULT, DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"name\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[29,"deployed",null,null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.503044Z"},{"time":"2026-11-04T17:18:39.503044Z"}]],"columns_ref":"agentInstancesFields_45c5bdc_publication"},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 3, 'fbe774b7-23da-5063-93ee-60db9347fdcc', 'langflow', 'content-3', DEFAULT, FALSE, TRUE, DEFAULT, DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"name\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[30,"deployed",null,null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.503044Z"},{"time":"2026-11-04T17:18:39.503044Z"}]],"columns_ref":"agentInstancesFields_45c5bdc_publication"},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectAgentInstances_7564c36"},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 4, 'fbe774b7-23da-5063-93ee-60db9347fdcc', 'agno', 'content-4', DEFAULT, FALSE, FALSE, DEFAULT, DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"name\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[31,"deployed",null,null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.503044Z"},{"time":"2026-11-04T17:18:39.503044Z"}]],"columns_ref":"agentInstancesFields_45c5bdc_publication"},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectAgentInstances_7564c36"},
{"sql":"SELECT count(*) FROM \"agent_instances\" AS \"agent_instance\" WHERE (user_uuid = 'fbe774b7-23da-5063-93ee-60db9347fdcc' AND type = 'agno' AND kind = 'runtime' AND built_in = FALSE AND source = 'platform') AND (publication_state NOT IN ('undeployed', 'deleting')) AND \"agent_instance\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 5, '11860741-d597-5315-ad3a-65d9be03edac', 'langflow', 'content-5', DEFAULT, FALSE, FALSE, DEFAULT, DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"name\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[32,"deployed",null,null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.503044Z"},{"time":"2026-11-04T17:18:39.503044Z"}]],"columns_ref":"agentInstancesFields_45c5bdc_publication"},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectAgentInstances_7564c36"},
{"sql":"SELECT count(*) FROM \"agent_instances\" AS \"agent_instance\" WHERE (user_uuid = '11860741-d597-5315-ad3a-65d9be03edac' AND type = 'langflow' AND kind = 'runtime' AND built_in = FALSE AND source = 'platform') AND (publication_state NOT IN ('undeployed', 'deleting')) AND \"agent_instance\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"SELECT count(*) FROM \"agent_instances\" AS \"agent_instance\" WHERE (user_uuid = '85011eb0-3953-582a-8c91-cfdfd3de49de' AND type = 'langflow' AND kind = 'runtime' AND built_in = FALSE AND source = 'platform') AND (publication_state NOT IN ('undeployed', 'deleting')) AND \"agent_instance\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[0]]},
{"sql":"SELECT count(*) FROM \"agent_instances\" AS \"agent_instance\" WHERE (user_uuid = 'fbe774b7-23da-5063-93ee-60db9347fdcc' AND type = 'non-existent-type' AND kind = 'runtime' AND built_in = FALSE AND source = 'platform') AND (publication_state NOT IN ('undeployed', 'deleting')) AND \"agent_instance\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[0]]},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 6, 'fbe774b7-23da-5063-93ee-60db9347fdcc', 'langflow', 'content-builtin', DEFAULT, FALSE, FALSE, DEFAULT, DEFAULT, TRUE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"name\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[33,"deployed",null,null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.503044Z"},{"time":"2026-11-04T17:18:39.503044Z"}]],"columns_ref":"agentInstancesFields_45c5bdc_publication"},
{"columns":["count"],"rows":[[3]],"sql_ref":"selectAgentInstances_7564c36"}
]`,
		},
		"TestAgentInstanceStore_IsInstanceExistsByContentID": {
			"default": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAgentInstances_d8f85e9"},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 123, '5782c336-de6d-5e97-a42f-aef48ca6635d', 'langflow', 'test-content-123', DEFAULT, FALSE, FALSE, DEFAULT, DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"name\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[24,"deployed",null,null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.443306Z"},{"time":"2026-11-04T17:18:39.443306Z"}]],"columns_ref":"agentInstancesFields_45c5bdc_publication"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAgentInstances_d8f85e9"},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (type = 'agno' AND content_id = 'test-content-123') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (type = 'langflow' AND content_id = 'different-content-id') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (type = 'agno' AND content_id = 'different-content-id') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]}
]`,
		},
		"TestAgentInstanceStore_IsInstanceExistsByContentID_MultipleInstances": {
			"default": `[
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'e949e2b8-e4a8-550c-9d6c-d277abbfa984', 'langflow', 'content-1', DEFAULT, FALSE, FALSE, DEFAULT, DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"name\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[25,"deployed",null,null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.472794Z"},{"time":"2026-11-04T17:18:39.472794Z"}]],"columns_ref":"agentInstancesFields_45c5bdc_publication"},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2, 'e949e2b8-e4a8-550c-9d6c-d277abbfa984', 'agno', 'content-2', DEFAULT, FALSE, FALSE, DEFAULT, DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"name\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[26,"deployed",null,null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.472794Z"},{"time":"2026-11-04T17:18:39.472794Z"}]],"columns_ref":"agentInstancesFields_45c5bdc_publication"},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 3, 'e949e2b8-e4a8-550c-9d6c-d277abbfa984', 'langflow', 'content-3', DEFAULT, FALSE, FALSE, DEFAULT, DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"name\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[27,"deployed",null,null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.472794Z"},{"time":"2026-11-04T17:18:39.472794Z"}]],"columns_ref":"agentInstancesFields_45c5bdc_publication"},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (type = 'langflow' AND content_id = 'content-1') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (type = 'agno' AND content_id = 'content-2') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (type = 'langflow' AND content_id = 'content-3') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (type = 'langflow' AND content_id = 'non-existent') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (type = 'agno' AND content_id = 'content-1') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (type = 'code' AND content_id = 'content-2') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (type = 'unknown' AND content_id = 'content-3') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]}
]`,
		},
		"TestAgentInstanceStore_IsInstanceNameExists": {
			"default": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAgentInstances_e00d1ed"},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 123, 'df9d855f-66f7-5020-a853-ff88e9ba09ad', 'langflow', 'content-123', DEFAULT, FALSE, FALSE, 'test-instance-name', DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[34,"deployed",null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.532309Z"},{"time":"2026-11-04T17:18:39.532309Z"}]],"columns_ref":"agentInstancesFields_0f65c9f_publication"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAgentInstances_e00d1ed"},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (user_uuid = '4fc95e94-02a7-579f-a88b-2badf6ab047b' AND name = 'test-instance-name') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (user_uuid = 'df9d855f-66f7-5020-a853-ff88e9ba09ad' AND name = 'different-instance-name') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (user_uuid = '4fc95e94-02a7-579f-a88b-2badf6ab047b' AND name = 'different-instance-name') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]}
]`,
		},
		"TestAgentInstanceStore_IsInstanceNameExists_AcrossKinds": {
			"default": `[
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAgentInstances_397f1b6"},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '5bbbeb66-6971-5c30-95d4-bb4b2d5d1ea2', 'langflow', 'content-runtime', DEFAULT, FALSE, FALSE, 'test-cross-kind-name', DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[35,"deployed",null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.559607Z"},{"time":"2026-11-04T17:18:39.559607Z"}]],"columns_ref":"agentInstancesFields_0f65c9f_publication"},
{"columns":["exists"],"rows":[[true]],"sql_ref":"selectAgentInstances_397f1b6"},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '5bbbeb66-6971-5c30-95d4-bb4b2d5d1ea2', 'csgclaw', 'content-logical', DEFAULT, FALSE, FALSE, 'logical-test-cross-kind-name', DEFAULT, FALSE, 'null', DEFAULT, 'logical', DEFAULT, DEFAULT, DEFAULT, 'read_only', 'none', '{\"image_id\":\"image:tag\"}', 'blueprint-hash', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"description\", \"deleted_at\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"sandbox_provider\", \"created_at\", \"updated_at\"","columns":["id","publication_state","description","deleted_at","source","relay_agent_id","deletion_started_at","created_at","updated_at"],"rows":[[36,"deployed",null,null,"platform",null,null,{"time":"2026-11-04T17:18:39.559607Z"},{"time":"2026-11-04T17:18:39.559607Z"}]]},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (user_uuid = '5bbbeb66-6971-5c30-95d4-bb4b2d5d1ea2' AND name = 'logical-test-cross-kind-name') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (user_uuid = 'fbb53cb3-402b-54d3-a379-7287d104bf27' AND name = 'logical-test-cross-kind-name') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]}
]`,
		},
		"TestAgentInstanceStore_IsInstanceNameExists_EmptyParameters": {
			"default": `[
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (user_uuid = '' AND name = 'some-instance-name') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (user_uuid = '1ceeb532-de33-5697-b7c5-441ac04d1117' AND name = '') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (user_uuid = '' AND name = '') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]}
]`,
		},
		"TestAgentInstanceStore_IsInstanceNameExists_MultipleInstances": {
			"default": `[
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, '20587d9b-85b5-52c5-bb5f-3a76ba48d587', 'langflow', 'content-1', DEFAULT, FALSE, FALSE, 'instance-name-1', DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[37,"deployed",null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.586826Z"},{"time":"2026-11-04T17:18:39.586826Z"}]],"columns_ref":"agentInstancesFields_0f65c9f_publication"},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2, '20587d9b-85b5-52c5-bb5f-3a76ba48d587', 'agno', 'content-2', DEFAULT, FALSE, FALSE, 'instance-name-2', DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[38,"deployed",null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.586826Z"},{"time":"2026-11-04T17:18:39.586826Z"}]],"columns_ref":"agentInstancesFields_0f65c9f_publication"},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 3, '20587d9b-85b5-52c5-bb5f-3a76ba48d587', 'langflow', 'content-3', DEFAULT, FALSE, FALSE, 'instance-name-3', DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[39,"deployed",null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.586826Z"},{"time":"2026-11-04T17:18:39.586826Z"}]],"columns_ref":"agentInstancesFields_0f65c9f_publication"},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (user_uuid = '20587d9b-85b5-52c5-bb5f-3a76ba48d587' AND name = 'instance-name-1') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (user_uuid = '20587d9b-85b5-52c5-bb5f-3a76ba48d587' AND name = 'instance-name-2') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (user_uuid = '20587d9b-85b5-52c5-bb5f-3a76ba48d587' AND name = 'instance-name-3') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[true]]},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAgentInstances_6848937"},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (user_uuid = '95eb5c2c-5b83-57b3-ada5-65bcb5137779' AND name = 'instance-name-2') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (user_uuid = '95eb5c2c-5b83-57b3-ada5-65bcb5137779' AND name = 'instance-name-3') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 4, '95eb5c2c-5b83-57b3-ada5-65bcb5137779', 'code', 'content-4', DEFAULT, FALSE, FALSE, 'user2-instance-name', DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[40,"deployed",null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.586826Z"},{"time":"2026-11-04T17:18:39.586826Z"}]],"columns_ref":"agentInstancesFields_0f65c9f_publication"},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (user_uuid = '95eb5c2c-5b83-57b3-ada5-65bcb5137779' AND name = 'user2-instance-name') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (user_uuid = '20587d9b-85b5-52c5-bb5f-3a76ba48d587' AND name = 'user2-instance-name') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (user_uuid = '20587d9b-85b5-52c5-bb5f-3a76ba48d587' AND name = 'non-existent-name') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]},
{"columns":["exists"],"rows":[[false]],"sql_ref":"selectAgentInstances_6848937"},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (user_uuid = '98268c60-1aa6-5755-bab4-0f4808735828' AND name = 'instance-name-1') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (user_uuid = 'dbb9861a-1c7d-56c9-b623-c812c6835569' AND name = 'non-existent-name') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[false]]}
]`,
		},
		"TestAgentInstanceStore_IsInstanceNameExists_SameNameDifferentUsers": {
			"default": `[
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'b7a9148a-928c-56f2-8f76-ba44135ccd83', 'langflow', 'content-1', DEFAULT, FALSE, FALSE, 'shared-instance-name', DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[41,"deployed",null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.646253Z"},{"time":"2026-11-04T17:18:39.646253Z"}]],"columns_ref":"agentInstancesFields_0f65c9f_publication"},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2, 'e182d03e-1dd5-5b4c-966c-ce8b603f290e', 'agno', 'content-2', DEFAULT, FALSE, FALSE, 'shared-instance-name', DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[42,"deployed",null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.646253Z"},{"time":"2026-11-04T17:18:39.646253Z"}]],"columns_ref":"agentInstancesFields_0f65c9f_publication"},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (user_uuid = 'b7a9148a-928c-56f2-8f76-ba44135ccd83' AND name = 'shared-instance-name') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[true]]},
{"sql":"SELECT EXISTS (SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (user_uuid = 'e182d03e-1dd5-5b4c-966c-ce8b603f290e' AND name = 'shared-instance-name') AND \"agent_instance\".\"deleted_at\" IS NULL)","columns":["exists"],"rows":[[true]]}
]`,
		},
		"TestAgentInstanceStore_ListByUserUUID_WithBuiltInFilter": {
			"default": `[
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, '39283550-8b7b-5c23-912e-479c83818325', 'langflow', 'user-owned-instance', DEFAULT, FALSE, FALSE, 'User Owned Instance', 'A user-owned instance', FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[47,"deployed",null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.704173Z"},{"time":"2026-11-04T17:18:39.704173Z"}]],"columns_ref":"agentInstancesFields_d2267ad_publication"},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2, '39283550-8b7b-5c23-912e-479c83818325', 'code', 'user-owned-builtin-instance', DEFAULT, FALSE, FALSE, 'User Owned Built-in Instance', 'A user-owned built-in instance', TRUE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[48,"deployed",null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.704173Z"},{"time":"2026-11-04T17:18:39.704173Z"}]],"columns_ref":"agentInstancesFields_d2267ad_publication"},
{"sql":"SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '39283550-8b7b-5c23-912e-479c83818325' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = '39283550-8b7b-5c23-912e-479c83818325' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = '39283550-8b7b-5c23-912e-479c83818325' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.built_in = TRUE) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')","columns":["count"],"rows":[[7]]},
{"sql":"SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '39283550-8b7b-5c23-912e-479c83818325' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = '39283550-8b7b-5c23-912e-479c83818325' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = '39283550-8b7b-5c23-912e-479c83818325' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.built_in = TRUE) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 10","columns_ref":"statementFields_2e05919","rows":[[48,2,"39283550-8b7b-5c23-912e-479c83818325","code","user-owned-builtin-instance","deployed",false,false,{"time":"2026-11-04T17:18:39.704173Z"},{"time":"2026-11-04T17:18:39.704173Z"},"User Owned Built-in Instance","A user-owned built-in instance",true,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[6,0,"system","code","system/genius-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.825018Z"},{"time":"2026-11-04T17:18:35.854352Z"},"Genius Agent","General purpose assistant for complex reasoning and coding",true,{"text":"{\"model\": \"\", \"system_type\": \"genius\", \"capabilities\": [\"file-upload\", \"scheduler\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[5,0,"system","code","system/csghub-docs-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.819528Z"},{"time":"2026-11-04T17:18:35.819528Z"},"CSGHub Docs Agent","Expert documentation assistant for CSGHub platform",true,{"text":"{\"model\": \"\", \"system_type\": \"csghub-docs\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[4,0,"system","code","system/superv2-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.799426Z"},{"time":"2026-11-04T17:18:35.799426Z"},"Superv2 Agent","Advanced AI assistant v2 with comprehensive capabilities",true,{"text":"{\"model\": \"\", \"system_type\": \"superv2\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[1,0,"system","code","system/super-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"Super Agent","Advanced AI assistant with comprehensive capabilities",true,{"text":"{\"model\": \"\", \"system_type\": \"super\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[3,0,"system","code","system/codesouler-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"CodeSouler Agent","Expert coding assistant for software development tasks",true,{"text":"{\"model\": \"\", \"system_type\": \"codesouler\", \"capabilities\": []}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[2,0,"system","code","system/deepsearch-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"Deep Search Agent","Specialized agent for deep web search and information retrieval",true,{"text":"{\"model\": \"\", \"system_type\": \"deepsearch\", \"capabilities\": []}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]]},
{"sql":"SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '39283550-8b7b-5c23-912e-479c83818325' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = '39283550-8b7b-5c23-912e-479c83818325' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = '39283550-8b7b-5c23-912e-479c83818325' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.built_in = FALSE) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '39283550-8b7b-5c23-912e-479c83818325' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = '39283550-8b7b-5c23-912e-479c83818325' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = '39283550-8b7b-5c23-912e-479c83818325' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.built_in = FALSE) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 10","rows":[[47,1,"39283550-8b7b-5c23-912e-479c83818325","langflow","user-owned-instance","deployed",false,false,{"time":"2026-11-04T17:18:39.704173Z"},{"time":"2026-11-04T17:18:39.704173Z"},"User Owned Instance","A user-owned instance",false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]],"columns_ref":"statementFields_2e05919"},
{"sql":"SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '39283550-8b7b-5c23-912e-479c83818325' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = '39283550-8b7b-5c23-912e-479c83818325' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = '39283550-8b7b-5c23-912e-479c83818325' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.type = 'code') AND (ai.built_in = TRUE) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')","columns":["count"],"rows":[[7]]},
{"sql":"SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '39283550-8b7b-5c23-912e-479c83818325' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = '39283550-8b7b-5c23-912e-479c83818325' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = '39283550-8b7b-5c23-912e-479c83818325' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.type = 'code') AND (ai.built_in = TRUE) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 10","columns_ref":"statementFields_2e05919","rows":[[48,2,"39283550-8b7b-5c23-912e-479c83818325","code","user-owned-builtin-instance","deployed",false,false,{"time":"2026-11-04T17:18:39.704173Z"},{"time":"2026-11-04T17:18:39.704173Z"},"User Owned Built-in Instance","A user-owned built-in instance",true,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[6,0,"system","code","system/genius-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.825018Z"},{"time":"2026-11-04T17:18:35.854352Z"},"Genius Agent","General purpose assistant for complex reasoning and coding",true,{"text":"{\"model\": \"\", \"system_type\": \"genius\", \"capabilities\": [\"file-upload\", \"scheduler\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[5,0,"system","code","system/csghub-docs-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.819528Z"},{"time":"2026-11-04T17:18:35.819528Z"},"CSGHub Docs Agent","Expert documentation assistant for CSGHub platform",true,{"text":"{\"model\": \"\", \"system_type\": \"csghub-docs\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[4,0,"system","code","system/superv2-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.799426Z"},{"time":"2026-11-04T17:18:35.799426Z"},"Superv2 Agent","Advanced AI assistant v2 with comprehensive capabilities",true,{"text":"{\"model\": \"\", \"system_type\": \"superv2\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[1,0,"system","code","system/super-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"Super Agent","Advanced AI assistant with comprehensive capabilities",true,{"text":"{\"model\": \"\", \"system_type\": \"super\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[3,0,"system","code","system/codesouler-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"CodeSouler Agent","Expert coding assistant for software development tasks",true,{"text":"{\"model\": \"\", \"system_type\": \"codesouler\", \"capabilities\": []}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[2,0,"system","code","system/deepsearch-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"Deep Search Agent","Specialized agent for deep web search and information retrieval",true,{"text":"{\"model\": \"\", \"system_type\": \"deepsearch\", \"capabilities\": []}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]]}
]`,
		},
		"TestAgentInstanceStore_ListByUserUUID_WithEditableFilter": {
			"default": `[
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'd5c9a2d7-be5d-59f6-9242-38b47135893b', 'langflow', 'user-owned-instance', DEFAULT, FALSE, FALSE, 'User Owned Instance', 'A user-owned instance', FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[43,"deployed",null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.67322Z"},{"time":"2026-11-04T17:18:39.67322Z"}]],"columns_ref":"agentInstancesFields_d2267ad_publication"},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2, 'd5c9a2d7-be5d-59f6-9242-38b47135893b', 'code', 'user-owned-builtin-instance', DEFAULT, FALSE, FALSE, 'User Owned Built-in Instance', 'A user-owned built-in instance', TRUE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[44,"deployed",null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.67322Z"},{"time":"2026-11-04T17:18:39.67322Z"}]],"columns_ref":"agentInstancesFields_d2267ad_publication"},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 3, '8dc913d7-4a7d-595e-a095-cd45b16ba34f', 'agno', 'other-user-instance', DEFAULT, FALSE, TRUE, 'Other User Instance', 'Another user''s instance', FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[45,"deployed",null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.67322Z"},{"time":"2026-11-04T17:18:39.67322Z"}]],"columns_ref":"agentInstancesFields_d2267ad_publication"},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 4, '8dc913d7-4a7d-595e-a095-cd45b16ba34f', 'code', 'other-user-builtin-instance', DEFAULT, FALSE, TRUE, 'Other User Built-in Instance', 'Another user''s built-in instance', TRUE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[46,"deployed",null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.67322Z"},{"time":"2026-11-04T17:18:39.67322Z"}]],"columns_ref":"agentInstancesFields_d2267ad_publication"},
{"sql":"SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b') AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')","columns":["count"],"rows":[[2]]},
{"sql":"SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b') AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 10","columns_ref":"statementFields_2e05919","rows":[[43,1,"d5c9a2d7-be5d-59f6-9242-38b47135893b","langflow","user-owned-instance","deployed",false,false,{"time":"2026-11-04T17:18:39.67322Z"},{"time":"2026-11-04T17:18:39.67322Z"},"User Owned Instance","A user-owned instance",false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[44,2,"d5c9a2d7-be5d-59f6-9242-38b47135893b","code","user-owned-builtin-instance","deployed",false,false,{"time":"2026-11-04T17:18:39.67322Z"},{"time":"2026-11-04T17:18:39.67322Z"},"User Owned Built-in Instance","A user-owned built-in instance",true,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]]},
{"sql":"SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.user_uuid != 'd5c9a2d7-be5d-59f6-9242-38b47135893b') AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')","columns":["count"],"rows":[[8]]},
{"sql":"SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.user_uuid != 'd5c9a2d7-be5d-59f6-9242-38b47135893b') AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 10","columns_ref":"statementFields_2e05919","rows":[[46,4,"8dc913d7-4a7d-595e-a095-cd45b16ba34f","code","other-user-builtin-instance","deployed",false,true,{"time":"2026-11-04T17:18:39.67322Z"},{"time":"2026-11-04T17:18:39.67322Z"},"Other User Built-in Instance","Another user's built-in instance",true,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[45,3,"8dc913d7-4a7d-595e-a095-cd45b16ba34f","agno","other-user-instance","deployed",false,true,{"time":"2026-11-04T17:18:39.67322Z"},{"time":"2026-11-04T17:18:39.67322Z"},"Other User Instance","Another user's instance",false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[6,0,"system","code","system/genius-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.825018Z"},{"time":"2026-11-04T17:18:35.854352Z"},"Genius Agent","General purpose assistant for complex reasoning and coding",true,{"text":"{\"model\": \"\", \"system_type\": \"genius\", \"capabilities\": [\"file-upload\", \"scheduler\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[5,0,"system","code","system/csghub-docs-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.819528Z"},{"time":"2026-11-04T17:18:35.819528Z"},"CSGHub Docs Agent","Expert documentation assistant for CSGHub platform",true,{"text":"{\"model\": \"\", \"system_type\": \"csghub-docs\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[4,0,"system","code","system/superv2-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.799426Z"},{"time":"2026-11-04T17:18:35.799426Z"},"Superv2 Agent","Advanced AI assistant v2 with comprehensive capabilities",true,{"text":"{\"model\": \"\", \"system_type\": \"superv2\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[1,0,"system","code","system/super-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"Super Agent","Advanced AI assistant with comprehensive capabilities",true,{"text":"{\"model\": \"\", \"system_type\": \"super\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[3,0,"system","code","system/codesouler-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"CodeSouler Agent","Expert coding assistant for software development tasks",true,{"text":"{\"model\": \"\", \"system_type\": \"codesouler\", \"capabilities\": []}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[2,0,"system","code","system/deepsearch-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"Deep Search Agent","Specialized agent for deep web search and information retrieval",true,{"text":"{\"model\": \"\", \"system_type\": \"deepsearch\", \"capabilities\": []}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]]},
{"sql":"SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.type = 'langflow') AND (ai.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b') AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.type = 'langflow') AND (ai.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b') AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 10","rows":[[43,1,"d5c9a2d7-be5d-59f6-9242-38b47135893b","langflow","user-owned-instance","deployed",false,false,{"time":"2026-11-04T17:18:39.67322Z"},{"time":"2026-11-04T17:18:39.67322Z"},"User Owned Instance","A user-owned instance",false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]],"columns_ref":"statementFields_2e05919"},
{"sql":"SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.type = 'code') AND (ai.user_uuid != 'd5c9a2d7-be5d-59f6-9242-38b47135893b') AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')","columns":["count"],"rows":[[7]]},
{"sql":"SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.type = 'code') AND (ai.user_uuid != 'd5c9a2d7-be5d-59f6-9242-38b47135893b') AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 10","columns_ref":"statementFields_2e05919","rows":[[46,4,"8dc913d7-4a7d-595e-a095-cd45b16ba34f","code","other-user-builtin-instance","deployed",false,true,{"time":"2026-11-04T17:18:39.67322Z"},{"time":"2026-11-04T17:18:39.67322Z"},"Other User Built-in Instance","Another user's built-in instance",true,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[6,0,"system","code","system/genius-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.825018Z"},{"time":"2026-11-04T17:18:35.854352Z"},"Genius Agent","General purpose assistant for complex reasoning and coding",true,{"text":"{\"model\": \"\", \"system_type\": \"genius\", \"capabilities\": [\"file-upload\", \"scheduler\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[5,0,"system","code","system/csghub-docs-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.819528Z"},{"time":"2026-11-04T17:18:35.819528Z"},"CSGHub Docs Agent","Expert documentation assistant for CSGHub platform",true,{"text":"{\"model\": \"\", \"system_type\": \"csghub-docs\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[4,0,"system","code","system/superv2-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.799426Z"},{"time":"2026-11-04T17:18:35.799426Z"},"Superv2 Agent","Advanced AI assistant v2 with comprehensive capabilities",true,{"text":"{\"model\": \"\", \"system_type\": \"superv2\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[1,0,"system","code","system/super-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"Super Agent","Advanced AI assistant with comprehensive capabilities",true,{"text":"{\"model\": \"\", \"system_type\": \"super\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[3,0,"system","code","system/codesouler-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"CodeSouler Agent","Expert coding assistant for software development tasks",true,{"text":"{\"model\": \"\", \"system_type\": \"codesouler\", \"capabilities\": []}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[2,0,"system","code","system/deepsearch-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"Deep Search Agent","Specialized agent for deep web search and information retrieval",true,{"text":"{\"model\": \"\", \"system_type\": \"deepsearch\", \"capabilities\": []}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]]},
{"sql":"SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (LOWER(ai.name) LIKE LOWER('%User Owned%') OR LOWER(ai.description) LIKE LOWER('%User Owned%')) AND (ai.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b') AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')","columns":["count"],"rows":[[2]]},
{"sql":"SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (LOWER(ai.name) LIKE LOWER('%User Owned%') OR LOWER(ai.description) LIKE LOWER('%User Owned%')) AND (ai.user_uuid = 'd5c9a2d7-be5d-59f6-9242-38b47135893b') AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 10","columns_ref":"statementFields_2e05919","rows":[[43,1,"d5c9a2d7-be5d-59f6-9242-38b47135893b","langflow","user-owned-instance","deployed",false,false,{"time":"2026-11-04T17:18:39.67322Z"},{"time":"2026-11-04T17:18:39.67322Z"},"User Owned Instance","A user-owned instance",false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[44,2,"d5c9a2d7-be5d-59f6-9242-38b47135893b","code","user-owned-builtin-instance","deployed",false,false,{"time":"2026-11-04T17:18:39.67322Z"},{"time":"2026-11-04T17:18:39.67322Z"},"User Owned Built-in Instance","A user-owned built-in instance",true,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]]}
]`,
		},
		"TestAgentInstanceStore_ListByUserUUID_WithFilters": {
			"default": `[
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'af6db5ee-539d-52f3-a817-9c7c0de2db19', 'langflow', 'langflow-instance', DEFAULT, FALSE, FALSE, 'Langflow Agent', 'A langflow agent for automation', FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[16,"deployed",null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.33762Z"},{"time":"2026-11-04T17:18:39.33762Z"}]],"columns_ref":"agentInstancesFields_d2267ad_publication"},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2, 'af6db5ee-539d-52f3-a817-9c7c0de2db19', 'agno', 'agno-instance', DEFAULT, FALSE, FALSE, 'Agno Assistant', 'An agno assistant for help', FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[17,"deployed",null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.33762Z"},{"time":"2026-11-04T17:18:39.33762Z"}]],"columns_ref":"agentInstancesFields_d2267ad_publication"},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 3, 'af6db5ee-539d-52f3-a817-9c7c0de2db19', 'langflow', 'another-langflow', DEFAULT, FALSE, FALSE, 'Another Langflow', 'Another langflow instance', FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[18,"deployed",null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.33762Z"},{"time":"2026-11-04T17:18:39.33762Z"}]],"columns_ref":"agentInstancesFields_d2267ad_publication"},
{"sql":"SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (LOWER(ai.name) LIKE LOWER('%langflow%') OR LOWER(ai.description) LIKE LOWER('%langflow%')) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')","columns":["count"],"rows":[[2]]},
{"sql":"SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (LOWER(ai.name) LIKE LOWER('%langflow%') OR LOWER(ai.description) LIKE LOWER('%langflow%')) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 10","columns_ref":"statementFields_2e05919","rows":[[16,1,"af6db5ee-539d-52f3-a817-9c7c0de2db19","langflow","langflow-instance","deployed",false,false,{"time":"2026-11-04T17:18:39.33762Z"},{"time":"2026-11-04T17:18:39.33762Z"},"Langflow Agent","A langflow agent for automation",false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[18,3,"af6db5ee-539d-52f3-a817-9c7c0de2db19","langflow","another-langflow","deployed",false,false,{"time":"2026-11-04T17:18:39.33762Z"},{"time":"2026-11-04T17:18:39.33762Z"},"Another Langflow","Another langflow instance",false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]]},
{"sql":"SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.type = 'agno') AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.type = 'agno') AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 10","rows":[[17,2,"af6db5ee-539d-52f3-a817-9c7c0de2db19","agno","agno-instance","deployed",false,false,{"time":"2026-11-04T17:18:39.33762Z"},{"time":"2026-11-04T17:18:39.33762Z"},"Agno Assistant","An agno assistant for help",false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]],"columns_ref":"statementFields_2e05919"},
{"sql":"SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (LOWER(ai.name) LIKE LOWER('%another%') OR LOWER(ai.description) LIKE LOWER('%another%')) AND (ai.type = 'langflow') AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (LOWER(ai.name) LIKE LOWER('%another%') OR LOWER(ai.description) LIKE LOWER('%another%')) AND (ai.type = 'langflow') AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 10","rows":[[18,3,"af6db5ee-539d-52f3-a817-9c7c0de2db19","langflow","another-langflow","deployed",false,false,{"time":"2026-11-04T17:18:39.33762Z"},{"time":"2026-11-04T17:18:39.33762Z"},"Another Langflow","Another langflow instance",false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]],"columns_ref":"statementFields_2e05919"},
{"columns":["count"],"rows":[[9]],"sql_ref":"selectStatement_94ba24f"},
{"sql":"SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 2","columns_ref":"statementFields_2e05919","rows":[[16,1,"af6db5ee-539d-52f3-a817-9c7c0de2db19","langflow","langflow-instance","deployed",false,false,{"time":"2026-11-04T17:18:39.33762Z"},{"time":"2026-11-04T17:18:39.33762Z"},"Langflow Agent","A langflow agent for automation",false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[17,2,"af6db5ee-539d-52f3-a817-9c7c0de2db19","agno","agno-instance","deployed",false,false,{"time":"2026-11-04T17:18:39.33762Z"},{"time":"2026-11-04T17:18:39.33762Z"},"Agno Assistant","An agno assistant for help",false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]]},
{"columns":["count"],"rows":[[9]],"sql_ref":"selectStatement_94ba24f"},
{"sql":"SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'af6db5ee-539d-52f3-a817-9c7c0de2db19' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 2 OFFSET 2","columns_ref":"statementFields_2e05919","rows":[[16,1,"af6db5ee-539d-52f3-a817-9c7c0de2db19","langflow","langflow-instance","deployed",false,false,{"time":"2026-11-04T17:18:39.33762Z"},{"time":"2026-11-04T17:18:39.33762Z"},"Langflow Agent","A langflow agent for automation",false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[6,0,"system","code","system/genius-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.825018Z"},{"time":"2026-11-04T17:18:35.854352Z"},"Genius Agent","General purpose assistant for complex reasoning and coding",true,{"text":"{\"model\": \"\", \"system_type\": \"genius\", \"capabilities\": [\"file-upload\", \"scheduler\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]]}
]`,
		},
		"TestAgentInstanceStore_ListByUserUUID_WithPublicFilter": {
			"default": `[
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, 'acd0a991-ea43-528e-bfa0-8e959e82a342', 'langflow', 'public-instance', DEFAULT, FALSE, TRUE, 'Public Instance', 'A public instance', FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[22,"deployed",null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.405409Z"},{"time":"2026-11-04T17:18:39.405409Z"}]],"columns_ref":"agentInstancesFields_d2267ad_publication"},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2, 'acd0a991-ea43-528e-bfa0-8e959e82a342', 'agno', 'private-instance', DEFAULT, FALSE, FALSE, 'Private Instance', 'A private instance', FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[23,"deployed",null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.405409Z"},{"time":"2026-11-04T17:18:39.405409Z"}]],"columns_ref":"agentInstancesFields_d2267ad_publication"},
{"sql":"SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'acd0a991-ea43-528e-bfa0-8e959e82a342' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'acd0a991-ea43-528e-bfa0-8e959e82a342' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'acd0a991-ea43-528e-bfa0-8e959e82a342' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.public = TRUE) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')","columns":["count"],"rows":[[7]]},
{"sql":"SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'acd0a991-ea43-528e-bfa0-8e959e82a342' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'acd0a991-ea43-528e-bfa0-8e959e82a342' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'acd0a991-ea43-528e-bfa0-8e959e82a342' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.public = TRUE) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 10","columns_ref":"statementFields_2e05919","rows":[[22,1,"acd0a991-ea43-528e-bfa0-8e959e82a342","langflow","public-instance","deployed",false,true,{"time":"2026-11-04T17:18:39.405409Z"},{"time":"2026-11-04T17:18:39.405409Z"},"Public Instance","A public instance",false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[6,0,"system","code","system/genius-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.825018Z"},{"time":"2026-11-04T17:18:35.854352Z"},"Genius Agent","General purpose assistant for complex reasoning and coding",true,{"text":"{\"model\": \"\", \"system_type\": \"genius\", \"capabilities\": [\"file-upload\", \"scheduler\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[5,0,"system","code","system/csghub-docs-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.819528Z"},{"time":"2026-11-04T17:18:35.819528Z"},"CSGHub Docs Agent","Expert documentation assistant for CSGHub platform",true,{"text":"{\"model\": \"\", \"system_type\": \"csghub-docs\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[4,0,"system","code","system/superv2-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.799426Z"},{"time":"2026-11-04T17:18:35.799426Z"},"Superv2 Agent","Advanced AI assistant v2 with comprehensive capabilities",true,{"text":"{\"model\": \"\", \"system_type\": \"superv2\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[1,0,"system","code","system/super-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"Super Agent","Advanced AI assistant with comprehensive capabilities",true,{"text":"{\"model\": \"\", \"system_type\": \"super\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[3,0,"system","code","system/codesouler-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"CodeSouler Agent","Expert coding assistant for software development tasks",true,{"text":"{\"model\": \"\", \"system_type\": \"codesouler\", \"capabilities\": []}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[2,0,"system","code","system/deepsearch-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"Deep Search Agent","Specialized agent for deep web search and information retrieval",true,{"text":"{\"model\": \"\", \"system_type\": \"deepsearch\", \"capabilities\": []}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]]},
{"sql":"SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'acd0a991-ea43-528e-bfa0-8e959e82a342' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'acd0a991-ea43-528e-bfa0-8e959e82a342' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'acd0a991-ea43-528e-bfa0-8e959e82a342' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.public = FALSE) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'acd0a991-ea43-528e-bfa0-8e959e82a342' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'acd0a991-ea43-528e-bfa0-8e959e82a342' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'acd0a991-ea43-528e-bfa0-8e959e82a342' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.public = FALSE) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 10","rows":[[23,2,"acd0a991-ea43-528e-bfa0-8e959e82a342","agno","private-instance","deployed",false,false,{"time":"2026-11-04T17:18:39.405409Z"},{"time":"2026-11-04T17:18:39.405409Z"},"Private Instance","A private instance",false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]],"columns_ref":"statementFields_2e05919"},
{"sql":"SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'acd0a991-ea43-528e-bfa0-8e959e82a342' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'acd0a991-ea43-528e-bfa0-8e959e82a342' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'acd0a991-ea43-528e-bfa0-8e959e82a342' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.type = 'langflow') AND (ai.public = TRUE) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'acd0a991-ea43-528e-bfa0-8e959e82a342' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'acd0a991-ea43-528e-bfa0-8e959e82a342' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'acd0a991-ea43-528e-bfa0-8e959e82a342' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.type = 'langflow') AND (ai.public = TRUE) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 10","rows":[[22,1,"acd0a991-ea43-528e-bfa0-8e959e82a342","langflow","public-instance","deployed",false,true,{"time":"2026-11-04T17:18:39.405409Z"},{"time":"2026-11-04T17:18:39.405409Z"},"Public Instance","A public instance",false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]],"columns_ref":"statementFields_2e05919"}
]`,
		},
		"TestAgentInstanceStore_ListByUserUUID_WithPublicInstances": {
			"default": `[
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, '8d2079bd-e76c-5084-a417-1784cf479c61', 'langflow', 'private-instance', DEFAULT, FALSE, FALSE, DEFAULT, DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"name\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[11,"deployed",null,null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.18594Z"},{"time":"2026-11-04T17:18:39.18594Z"}]],"columns_ref":"agentInstancesFields_45c5bdc_publication"},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2, '8d2079bd-e76c-5084-a417-1784cf479c61', 'agno', 'public-instance', DEFAULT, FALSE, TRUE, DEFAULT, DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"name\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[12,"deployed",null,null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.18594Z"},{"time":"2026-11-04T17:18:39.18594Z"}]],"columns_ref":"agentInstancesFields_45c5bdc_publication"},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 3, '2f122602-ec88-5ad8-8b95-efd1bbee7006', 'code', 'user2-instance', DEFAULT, FALSE, FALSE, DEFAULT, DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"name\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[13,"deployed",null,null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.18594Z"},{"time":"2026-11-04T17:18:39.18594Z"}]],"columns_ref":"agentInstancesFields_45c5bdc_publication"},
{"sql":"SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '8d2079bd-e76c-5084-a417-1784cf479c61' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = '8d2079bd-e76c-5084-a417-1784cf479c61' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = '8d2079bd-e76c-5084-a417-1784cf479c61' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')","columns":["count"],"rows":[[8]]},
{"sql":"SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '8d2079bd-e76c-5084-a417-1784cf479c61' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = '8d2079bd-e76c-5084-a417-1784cf479c61' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = '8d2079bd-e76c-5084-a417-1784cf479c61' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 10","columns_ref":"statementFields_2e05919","rows":[[12,2,"8d2079bd-e76c-5084-a417-1784cf479c61","agno","public-instance","deployed",false,true,{"time":"2026-11-04T17:18:39.18594Z"},{"time":"2026-11-04T17:18:39.18594Z"},null,null,false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[11,1,"8d2079bd-e76c-5084-a417-1784cf479c61","langflow","private-instance","deployed",false,false,{"time":"2026-11-04T17:18:39.18594Z"},{"time":"2026-11-04T17:18:39.18594Z"},null,null,false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[6,0,"system","code","system/genius-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.825018Z"},{"time":"2026-11-04T17:18:35.854352Z"},"Genius Agent","General purpose assistant for complex reasoning and coding",true,{"text":"{\"model\": \"\", \"system_type\": \"genius\", \"capabilities\": [\"file-upload\", \"scheduler\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[5,0,"system","code","system/csghub-docs-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.819528Z"},{"time":"2026-11-04T17:18:35.819528Z"},"CSGHub Docs Agent","Expert documentation assistant for CSGHub platform",true,{"text":"{\"model\": \"\", \"system_type\": \"csghub-docs\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[4,0,"system","code","system/superv2-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.799426Z"},{"time":"2026-11-04T17:18:35.799426Z"},"Superv2 Agent","Advanced AI assistant v2 with comprehensive capabilities",true,{"text":"{\"model\": \"\", \"system_type\": \"superv2\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[1,0,"system","code","system/super-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"Super Agent","Advanced AI assistant with comprehensive capabilities",true,{"text":"{\"model\": \"\", \"system_type\": \"super\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[3,0,"system","code","system/codesouler-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"CodeSouler Agent","Expert coding assistant for software development tasks",true,{"text":"{\"model\": \"\", \"system_type\": \"codesouler\", \"capabilities\": []}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[2,0,"system","code","system/deepsearch-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"Deep Search Agent","Specialized agent for deep web search and information retrieval",true,{"text":"{\"model\": \"\", \"system_type\": \"deepsearch\", \"capabilities\": []}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]]},
{"sql":"SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '2f122602-ec88-5ad8-8b95-efd1bbee7006' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = '2f122602-ec88-5ad8-8b95-efd1bbee7006' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = '2f122602-ec88-5ad8-8b95-efd1bbee7006' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')","columns":["count"],"rows":[[8]]},
{"sql":"SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '2f122602-ec88-5ad8-8b95-efd1bbee7006' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = '2f122602-ec88-5ad8-8b95-efd1bbee7006' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = '2f122602-ec88-5ad8-8b95-efd1bbee7006' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 10","columns_ref":"statementFields_2e05919","rows":[[13,3,"2f122602-ec88-5ad8-8b95-efd1bbee7006","code","user2-instance","deployed",false,false,{"time":"2026-11-04T17:18:39.18594Z"},{"time":"2026-11-04T17:18:39.18594Z"},null,null,false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[12,2,"8d2079bd-e76c-5084-a417-1784cf479c61","agno","public-instance","deployed",false,true,{"time":"2026-11-04T17:18:39.18594Z"},{"time":"2026-11-04T17:18:39.18594Z"},null,null,false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[6,0,"system","code","system/genius-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.825018Z"},{"time":"2026-11-04T17:18:35.854352Z"},"Genius Agent","General purpose assistant for complex reasoning and coding",true,{"text":"{\"model\": \"\", \"system_type\": \"genius\", \"capabilities\": [\"file-upload\", \"scheduler\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[5,0,"system","code","system/csghub-docs-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.819528Z"},{"time":"2026-11-04T17:18:35.819528Z"},"CSGHub Docs Agent","Expert documentation assistant for CSGHub platform",true,{"text":"{\"model\": \"\", \"system_type\": \"csghub-docs\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[4,0,"system","code","system/superv2-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.799426Z"},{"time":"2026-11-04T17:18:35.799426Z"},"Superv2 Agent","Advanced AI assistant v2 with comprehensive capabilities",true,{"text":"{\"model\": \"\", \"system_type\": \"superv2\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[1,0,"system","code","system/super-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"Super Agent","Advanced AI assistant with comprehensive capabilities",true,{"text":"{\"model\": \"\", \"system_type\": \"super\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[3,0,"system","code","system/codesouler-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"CodeSouler Agent","Expert coding assistant for software development tasks",true,{"text":"{\"model\": \"\", \"system_type\": \"codesouler\", \"capabilities\": []}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[2,0,"system","code","system/deepsearch-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"Deep Search Agent","Specialized agent for deep web search and information retrieval",true,{"text":"{\"model\": \"\", \"system_type\": \"deepsearch\", \"capabilities\": []}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]]}
]`,
		},
		"TestAgentInstanceStore_ListByUserUUID_WithTemplateFilter": {
			"default": `[
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, '2870e656-1c74-50ab-9ed5-0a5a1847ba51', 'langflow', 'langflow-instance-1', DEFAULT, FALSE, FALSE, 'Langflow Agent 1', 'A langflow agent for automation', FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[19,"deployed",null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.373829Z"},{"time":"2026-11-04T17:18:39.373829Z"}]],"columns_ref":"agentInstancesFields_d2267ad_publication"},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 2, '2870e656-1c74-50ab-9ed5-0a5a1847ba51', 'agno', 'agno-instance-1', DEFAULT, FALSE, FALSE, 'Agno Assistant 1', 'An agno assistant for help', FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[20,"deployed",null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.373829Z"},{"time":"2026-11-04T17:18:39.373829Z"}]],"columns_ref":"agentInstancesFields_d2267ad_publication"},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 1, '2870e656-1c74-50ab-9ed5-0a5a1847ba51', 'langflow', 'langflow-instance-2', DEFAULT, FALSE, FALSE, 'Langflow Agent 2', 'Another langflow agent', FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[21,"deployed",null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.373829Z"},{"time":"2026-11-04T17:18:39.373829Z"}]],"columns_ref":"agentInstancesFields_d2267ad_publication"},
{"sql":"SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '2870e656-1c74-50ab-9ed5-0a5a1847ba51' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = '2870e656-1c74-50ab-9ed5-0a5a1847ba51' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = '2870e656-1c74-50ab-9ed5-0a5a1847ba51' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.template_id = 1) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')","columns":["count"],"rows":[[2]]},
{"sql":"SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '2870e656-1c74-50ab-9ed5-0a5a1847ba51' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = '2870e656-1c74-50ab-9ed5-0a5a1847ba51' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = '2870e656-1c74-50ab-9ed5-0a5a1847ba51' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.template_id = 1) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 10","columns_ref":"statementFields_2e05919","rows":[[19,1,"2870e656-1c74-50ab-9ed5-0a5a1847ba51","langflow","langflow-instance-1","deployed",false,false,{"time":"2026-11-04T17:18:39.373829Z"},{"time":"2026-11-04T17:18:39.373829Z"},"Langflow Agent 1","A langflow agent for automation",false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[21,1,"2870e656-1c74-50ab-9ed5-0a5a1847ba51","langflow","langflow-instance-2","deployed",false,false,{"time":"2026-11-04T17:18:39.373829Z"},{"time":"2026-11-04T17:18:39.373829Z"},"Langflow Agent 2","Another langflow agent",false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]]},
{"sql":"SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '2870e656-1c74-50ab-9ed5-0a5a1847ba51' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = '2870e656-1c74-50ab-9ed5-0a5a1847ba51' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = '2870e656-1c74-50ab-9ed5-0a5a1847ba51' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.template_id = 2) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '2870e656-1c74-50ab-9ed5-0a5a1847ba51' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = '2870e656-1c74-50ab-9ed5-0a5a1847ba51' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = '2870e656-1c74-50ab-9ed5-0a5a1847ba51' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.template_id = 2) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 10","rows":[[20,2,"2870e656-1c74-50ab-9ed5-0a5a1847ba51","agno","agno-instance-1","deployed",false,false,{"time":"2026-11-04T17:18:39.373829Z"},{"time":"2026-11-04T17:18:39.373829Z"},"Agno Assistant 1","An agno assistant for help",false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]],"columns_ref":"statementFields_2e05919"},
{"sql":"SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '2870e656-1c74-50ab-9ed5-0a5a1847ba51' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = '2870e656-1c74-50ab-9ed5-0a5a1847ba51' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = '2870e656-1c74-50ab-9ed5-0a5a1847ba51' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.type = 'langflow') AND (ai.template_id = 1) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')","columns":["count"],"rows":[[2]]},
{"sql":"SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '2870e656-1c74-50ab-9ed5-0a5a1847ba51' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = '2870e656-1c74-50ab-9ed5-0a5a1847ba51' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = '2870e656-1c74-50ab-9ed5-0a5a1847ba51' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.type = 'langflow') AND (ai.template_id = 1) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 10","columns_ref":"statementFields_2e05919","rows":[[19,1,"2870e656-1c74-50ab-9ed5-0a5a1847ba51","langflow","langflow-instance-1","deployed",false,false,{"time":"2026-11-04T17:18:39.373829Z"},{"time":"2026-11-04T17:18:39.373829Z"},"Langflow Agent 1","A langflow agent for automation",false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[21,1,"2870e656-1c74-50ab-9ed5-0a5a1847ba51","langflow","langflow-instance-2","deployed",false,false,{"time":"2026-11-04T17:18:39.373829Z"},{"time":"2026-11-04T17:18:39.373829Z"},"Langflow Agent 2","Another langflow agent",false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]]},
{"sql":"SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '2870e656-1c74-50ab-9ed5-0a5a1847ba51' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = '2870e656-1c74-50ab-9ed5-0a5a1847ba51' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = '2870e656-1c74-50ab-9ed5-0a5a1847ba51' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (LOWER(ai.name) LIKE LOWER('%Agent 1%') OR LOWER(ai.description) LIKE LOWER('%Agent 1%')) AND (ai.template_id = 1) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')","columns":["count"],"rows":[[1]]},
{"sql":"SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '2870e656-1c74-50ab-9ed5-0a5a1847ba51' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = '2870e656-1c74-50ab-9ed5-0a5a1847ba51' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = '2870e656-1c74-50ab-9ed5-0a5a1847ba51' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (LOWER(ai.name) LIKE LOWER('%Agent 1%') OR LOWER(ai.description) LIKE LOWER('%Agent 1%')) AND (ai.template_id = 1) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 10","rows":[[19,1,"2870e656-1c74-50ab-9ed5-0a5a1847ba51","langflow","langflow-instance-1","deployed",false,false,{"time":"2026-11-04T17:18:39.373829Z"},{"time":"2026-11-04T17:18:39.373829Z"},"Langflow Agent 1","A langflow agent for automation",false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]],"columns_ref":"statementFields_2e05919"}
]`,
		},
		"TestAgentInstanceStore_MultipleInstancesFromSameTemplate": {
			"default": `[
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 200, '53e5887c-e18a-5a6e-8941-74dbbb172f42', 'langflow', 'instance-1', DEFAULT, FALSE, FALSE, DEFAULT, DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"name\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[14,"deployed",null,null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.301233Z"},{"time":"2026-11-04T17:18:39.301233Z"}]],"columns_ref":"agentInstancesFields_45c5bdc_publication"},
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 200, '53e5887c-e18a-5a6e-8941-74dbbb172f42', 'langflow', 'instance-2', DEFAULT, FALSE, TRUE, DEFAULT, DEFAULT, FALSE, 'null', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"name\", \"description\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[15,"deployed",null,null,null,"runtime","platform",null,null,null,null,null,null,{"time":"2026-11-04T17:18:39.301233Z"},{"time":"2026-11-04T17:18:39.301233Z"}]],"columns_ref":"agentInstancesFields_45c5bdc_publication"},
{"sql":"SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '53e5887c-e18a-5a6e-8941-74dbbb172f42' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = '53e5887c-e18a-5a6e-8941-74dbbb172f42' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = '53e5887c-e18a-5a6e-8941-74dbbb172f42' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')","columns":["count"],"rows":[[8]]},
{"sql":"SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = '53e5887c-e18a-5a6e-8941-74dbbb172f42' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = '53e5887c-e18a-5a6e-8941-74dbbb172f42' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = '53e5887c-e18a-5a6e-8941-74dbbb172f42' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 10","columns_ref":"statementFields_2e05919","rows":[[15,200,"53e5887c-e18a-5a6e-8941-74dbbb172f42","langflow","instance-2","deployed",false,true,{"time":"2026-11-04T17:18:39.301233Z"},{"time":"2026-11-04T17:18:39.301233Z"},null,null,false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[14,200,"53e5887c-e18a-5a6e-8941-74dbbb172f42","langflow","instance-1","deployed",false,false,{"time":"2026-11-04T17:18:39.301233Z"},{"time":"2026-11-04T17:18:39.301233Z"},null,null,false,{"text":"null"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[6,0,"system","code","system/genius-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.825018Z"},{"time":"2026-11-04T17:18:35.854352Z"},"Genius Agent","General purpose assistant for complex reasoning and coding",true,{"text":"{\"model\": \"\", \"system_type\": \"genius\", \"capabilities\": [\"file-upload\", \"scheduler\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[5,0,"system","code","system/csghub-docs-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.819528Z"},{"time":"2026-11-04T17:18:35.819528Z"},"CSGHub Docs Agent","Expert documentation assistant for CSGHub platform",true,{"text":"{\"model\": \"\", \"system_type\": \"csghub-docs\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[4,0,"system","code","system/superv2-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.799426Z"},{"time":"2026-11-04T17:18:35.799426Z"},"Superv2 Agent","Advanced AI assistant v2 with comprehensive capabilities",true,{"text":"{\"model\": \"\", \"system_type\": \"superv2\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[1,0,"system","code","system/super-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"Super Agent","Advanced AI assistant with comprehensive capabilities",true,{"text":"{\"model\": \"\", \"system_type\": \"super\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[3,0,"system","code","system/codesouler-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"CodeSouler Agent","Expert coding assistant for software development tasks",true,{"text":"{\"model\": \"\", \"system_type\": \"codesouler\", \"capabilities\": []}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[2,0,"system","code","system/deepsearch-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"Deep Search Agent","Specialized agent for deep web search and information retrieval",true,{"text":"{\"model\": \"\", \"system_type\": \"deepsearch\", \"capabilities\": []}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]]}
]`,
		},
		"TestAgentInstanceStore_NotFound": {
			"default": `[
{"sql":"SELECT ai.*, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared FROM agent_instances AS ai WHERE (ai.deleted_at IS NULL) AND (ai.id = 99999)","columns_ref":"statementFields_1b77d8a"},
{"sql":"SELECT count(*) FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'non-existent-user' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'non-existent-user' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'non-existent-user' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed')","columns":["count"],"rows":[[6]]},
{"sql":"SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'non-existent-user' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'non-existent-user' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'non-existent-user' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (ai.source = 'platform') AND (ai.publication_state = 'deployed') ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 10","columns_ref":"statementFields_2e05919","rows":[[6,0,"system","code","system/genius-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.825018Z"},{"time":"2026-11-04T17:18:35.854352Z"},"Genius Agent","General purpose assistant for complex reasoning and coding",true,{"text":"{\"model\": \"\", \"system_type\": \"genius\", \"capabilities\": [\"file-upload\", \"scheduler\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[5,0,"system","code","system/csghub-docs-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.819528Z"},{"time":"2026-11-04T17:18:35.819528Z"},"CSGHub Docs Agent","Expert documentation assistant for CSGHub platform",true,{"text":"{\"model\": \"\", \"system_type\": \"csghub-docs\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[4,0,"system","code","system/superv2-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.799426Z"},{"time":"2026-11-04T17:18:35.799426Z"},"Superv2 Agent","Advanced AI assistant v2 with comprehensive capabilities",true,{"text":"{\"model\": \"\", \"system_type\": \"superv2\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[1,0,"system","code","system/super-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"Super Agent","Advanced AI assistant with comprehensive capabilities",true,{"text":"{\"model\": \"\", \"system_type\": \"super\", \"capabilities\": [\"file-upload\"]}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[2,0,"system","code","system/deepsearch-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"Deep Search Agent","Specialized agent for deep web search and information retrieval",true,{"text":"{\"model\": \"\", \"system_type\": \"deepsearch\", \"capabilities\": []}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false],[3,0,"system","code","system/codesouler-agent","deployed",false,true,{"time":"2026-11-04T17:18:35.78711Z"},{"time":"2026-11-04T17:18:35.78711Z"},"CodeSouler Agent","Expert coding assistant for software development tasks",true,{"text":"{\"model\": \"\", \"system_type\": \"codesouler\", \"capabilities\": []}"},null,"runtime",null,null,null,null,null,"platform",null,false,null,null,false,false]]}
]`,
		},
		"TestAgentInstanceStore_Update_NonExistent": {
			"default": `[
{"sql":"UPDATE \"agent_instances\" AS \"agent_instance\" SET \"template_id\" = 123, \"user_uuid\" = '81bfd704-54d3-50e4-921c-d91ee832405d', \"type\" = 'langflow', \"content_id\" = 'test-content', \"draft_public\" = FALSE, \"public\" = FALSE, \"name\" = NULL, \"description\" = NULL, \"built_in\" = FALSE, \"metadata\" = 'null', \"deleted_at\" = NULL, \"kind\" = '', \"source\" = '', \"relay_agent_id\" = NULL, \"effective_mode\" = NULL, \"storage_policy\" = NULL, \"blueprint\" = NULL, \"blueprint_sha256\" = NULL, \"sandbox_provider\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE (id = 99999 AND publication_state = 'deployed') AND \"agent_instance\".\"deleted_at\" IS NULL","affected":0}
]`,
		},
	},
})
