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

func TestAgentInstanceSessionStore_CRUD(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentInstanceSession)

	ctx := context.TODO()

	store := database.NewAgentInstanceSessionStoreWithDB(db)

	// Test data
	sessionUUID := phase4UUID().String()
	userUUID := phase4UUID().String()
	instanceID := int64(12345)

	// Test Create
	session := &database.AgentInstanceSession{
		UUID:       sessionUUID,
		Name:       "Test Session",
		InstanceID: instanceID,
		UserUUID:   userUUID,
		Type:       "langflow",
	}

	createdSession, err := store.Create(ctx, session)
	require.NoError(t, err)
	require.NotNil(t, createdSession)
	require.NotZero(t, createdSession.ID)
	require.Equal(t, sessionUUID, createdSession.UUID)
	require.Equal(t, "Test Session", createdSession.Name)
	require.Equal(t, instanceID, createdSession.InstanceID)
	require.Equal(t, userUUID, createdSession.UserUUID)
	require.Equal(t, "langflow", createdSession.Type)
	require.False(t, createdSession.CreatedAt.IsZero())
	require.False(t, createdSession.UpdatedAt.IsZero())

	// Test FindByID
	foundSession, err := store.FindByID(ctx, createdSession.ID)
	require.NoError(t, err)
	require.NotNil(t, foundSession)
	require.Equal(t, createdSession.ID, foundSession.ID)
	require.Equal(t, sessionUUID, foundSession.UUID)
	require.Equal(t, "Test Session", foundSession.Name)
	require.Equal(t, instanceID, foundSession.InstanceID)
	require.Equal(t, userUUID, foundSession.UserUUID)
	require.Equal(t, "langflow", foundSession.Type)

	// Test FindByUUID
	foundByUUID, err := store.FindByUUID(ctx, sessionUUID)
	require.NoError(t, err)
	require.NotNil(t, foundByUUID)
	require.Equal(t, createdSession.ID, foundByUUID.ID)
	require.Equal(t, sessionUUID, foundByUUID.UUID)

	// Test ListByInstanceID
	sessions, count, err := store.ListByInstanceID(ctx, instanceID)
	require.NoError(t, err)
	require.Equal(t, 1, count)
	require.Len(t, sessions, 1)
	require.Equal(t, createdSession.ID, sessions[0].ID)
	require.Equal(t, sessionUUID, sessions[0].UUID)

	// Test Update
	createdSession.Name = "Updated Session Name"
	createdSession.Type = "agno"
	err = store.Update(ctx, createdSession)
	require.NoError(t, err)

	// Verify update
	updatedSession, err := store.FindByID(ctx, createdSession.ID)
	require.NoError(t, err)
	require.Equal(t, "Updated Session Name", updatedSession.Name)
	require.Equal(t, "agno", updatedSession.Type)
	// Note: UpdatedAt might not change if the update doesn't trigger the BeforeAppendModel hook
	// This is expected behavior based on the times struct implementation

	// Create a share record and ensure it's deleted with session
	shareStore := database.NewAgentInstanceSessionShareStoreWithDB(db)
	shareUUID := phase4UUID().String()
	_, err = shareStore.Create(ctx, &database.AgentInstanceSessionShare{
		ShareUUID:   shareUUID,
		UserUUID:    userUUID,
		InstanceID:  instanceID,
		SessionUUID: sessionUUID,
		MaxTurn:     0,
		ExpiresAt:   time.Now().Add(2 * time.Hour).Unix(),
	})
	require.NoError(t, err)

	// Test Delete
	err = store.Delete(ctx, createdSession.ID)
	require.NoError(t, err)

	// Verify deletion
	_, err = store.FindByID(ctx, createdSession.ID)
	require.Error(t, err)

	// Verify share deleted
	_, err = shareStore.FindByShareUUID(ctx, shareUUID)
	require.Error(t, err)
}

func TestAgentInstanceSessionStoreListIncludesAnotherInstance(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstanceSession)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.Background()
	store := database.NewAgentInstanceSessionStoreWithDB(db)
	user := fixtureUUID().String()
	primary, related := int64(135791), int64(135792)
	var ids []int64
	for _, item := range []struct {
		instance    int64
		owner, name string
	}{
		{primary, user, "matching first"}, {related, user, "matching second"},
		{related, user, "other"}, {related, fixtureUUID().String(), "matching private"},
	} {
		session, err := store.Create(ctx, &database.AgentInstanceSession{UUID: fixtureUUID().String(), Name: item.name, InstanceID: item.instance, UserUUID: item.owner, Type: "code"})
		require.NoError(t, err)
		ids = append(ids, session.ID)
	}
	_, err := db.Core.NewUpdate().Model((*database.AgentInstanceSession)(nil)).Set("updated_at = ?", time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)).Where("user_uuid = ?", user).Exec(ctx)
	require.NoError(t, err)
	filter := types.AgentInstanceSessionFilter{InstanceID: &primary, IncludeInstanceID: &related, Search: "matching"}
	first, total, err := store.List(ctx, user, filter, 1, 1)
	require.NoError(t, err)
	require.Equal(t, 2, total)
	require.Len(t, first, 1)
	require.Equal(t, ids[1], first[0].ID)
	second, total, err := store.List(ctx, user, filter, 1, 2)
	require.NoError(t, err)
	require.Equal(t, 2, total)
	require.Len(t, second, 1)
	require.Equal(t, ids[0], second[0].ID)
}

func TestAgentInstanceSessionStore_ListByInstanceID_MultipleSessions(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstanceSession)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentInstanceSessionStoreWithDB(db)
	instanceID := int64(99999)

	// Create multiple sessions for the same instance
	sessions := []*database.AgentInstanceSession{
		{
			UUID:       fixtureUUID().String(),
			Name:       "Session 1",
			InstanceID: instanceID,
			UserUUID:   fixtureUUID().String(),
			Type:       "langflow",
		},
		{
			UUID:       fixtureUUID().String(),
			Name:       "Session 2",
			InstanceID: instanceID,
			UserUUID:   fixtureUUID().String(),
			Type:       "agno",
		},
		{
			UUID:       fixtureUUID().String(),
			Name:       "Session 3",
			InstanceID: instanceID,
			UserUUID:   fixtureUUID().String(),
			Type:       "code",
		},
	}

	// Create all sessions
	for _, session := range sessions {
		_, err := store.Create(ctx, session)
		require.NoError(t, err)
		// Add small delay to ensure different timestamps
		time.Sleep(1 * time.Millisecond)
	}

	// Test ListByInstanceID
	foundSessions, count, err := store.ListByInstanceID(ctx, instanceID)
	require.NoError(t, err)
	require.Equal(t, 3, count)
	require.Len(t, foundSessions, 3)

	// Verify sessions are ordered by updated_at DESC (most recent first)
	// Note: Since we're creating sessions quickly, the timestamps might be very close
	// We'll just verify the ordering exists (>= instead of >)
	require.True(t, foundSessions[0].UpdatedAt.After(foundSessions[1].UpdatedAt) ||
		foundSessions[0].UpdatedAt.Equal(foundSessions[1].UpdatedAt))
	require.True(t, foundSessions[1].UpdatedAt.After(foundSessions[2].UpdatedAt) ||
		foundSessions[1].UpdatedAt.Equal(foundSessions[2].UpdatedAt))

	// Test with non-existent instance
	emptySessions, count, err := store.ListByInstanceID(ctx, 999999)
	require.NoError(t, err)
	require.Equal(t, 0, count)
	require.Len(t, emptySessions, 0)
}

func TestAgentInstanceSessionStore_ErrorCases(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentInstanceSession)

	ctx := context.TODO()

	store := database.NewAgentInstanceSessionStoreWithDB(db)

	// Test FindByID with non-existent ID
	_, err := store.FindByID(ctx, 999999)
	require.Error(t, err)

	// Test FindByUUID with non-existent UUID
	_, err = store.FindByUUID(ctx, "non-existent-uuid")
	require.Error(t, err)

	// Test Update with non-existent session
	nonExistentSession := &database.AgentInstanceSession{
		ID:         999999,
		UUID:       phase4UUID().String(),
		Name:       "Non-existent",
		InstanceID: 12345,
		UserUUID:   phase4UUID().String(),
		Type:       "langflow",
	}
	err = store.Update(ctx, nonExistentSession)
	require.Error(t, err)

	// Test Delete with non-existent ID
	err = store.Delete(ctx, 999999)
	require.Error(t, err)
}

func TestAgentInstanceSessionHistoryStore_CRUD(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentInstanceSession)

	ctx := context.TODO()

	sessionStore := database.NewAgentInstanceSessionStoreWithDB(db)
	historyStore := database.NewAgentInstanceSessionHistoryStoreWithDB(db)

	// First create a session
	session := &database.AgentInstanceSession{
		UUID:       phase4UUID().String(),
		Name:       "Test Session",
		InstanceID: 12345,
		UserUUID:   phase4UUID().String(),
		Type:       "langflow",
	}

	createdSession, err := sessionStore.Create(ctx, session)
	require.NoError(t, err)

	// Test Create history
	history := &database.AgentInstanceSessionHistory{
		UUID:      phase4UUID().String(),
		SessionID: createdSession.ID,
		Request:   true,
		Content:   "Hello, this is a test request",
	}

	err = historyStore.Create(ctx, history)
	require.NoError(t, err)
	require.NotZero(t, history.ID)

	// Test FindByID
	foundHistory, err := historyStore.FindByID(ctx, history.ID)
	require.NoError(t, err)
	require.NotNil(t, foundHistory)
	require.Equal(t, createdSession.ID, foundHistory.SessionID)
	require.True(t, foundHistory.Request)
	require.Equal(t, "Hello, this is a test request", foundHistory.Content)

	// Test ListBySessionID
	histories, err := historyStore.ListBySessionID(ctx, createdSession.ID, nil)
	require.NoError(t, err)
	require.Len(t, histories, 1)
	require.Equal(t, history.ID, histories[0].ID)
	require.Equal(t, "Hello, this is a test request", histories[0].Content)

	// Test Update
	history.Content = "Updated content"
	err = historyStore.Update(ctx, history)
	require.NoError(t, err)

	// Verify update
	updatedHistory, err := historyStore.FindByID(ctx, history.ID)
	require.NoError(t, err)
	require.Equal(t, "Updated content", updatedHistory.Content)

	// Test Delete
	err = historyStore.Delete(ctx, history.ID)
	require.NoError(t, err)

	// Verify deletion
	_, err = historyStore.FindByID(ctx, history.ID)
	require.Error(t, err)
}

func TestAgentInstanceSessionHistoryStore_MultipleHistories(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentInstanceSession)

	ctx := context.TODO()

	sessionStore := database.NewAgentInstanceSessionStoreWithDB(db)
	historyStore := database.NewAgentInstanceSessionHistoryStoreWithDB(db)

	// Create a session
	session := &database.AgentInstanceSession{
		UUID:       phase4UUID().String(),
		Name:       "Test Session",
		InstanceID: 12345,
		UserUUID:   phase4UUID().String(),
		Type:       "langflow",
	}

	createdSession, err := sessionStore.Create(ctx, session)
	require.NoError(t, err)

	// Create multiple history entries
	histories := []*database.AgentInstanceSessionHistory{
		{
			UUID:      phase4UUID().String(),
			SessionID: createdSession.ID,
			Request:   true,
			Content:   "User request 1",
		},
		{
			UUID:      phase4UUID().String(),
			SessionID: createdSession.ID,
			Request:   false,
			Content:   "Agent response 1",
		},
		{
			UUID:      phase4UUID().String(),
			SessionID: createdSession.ID,
			Request:   true,
			Content:   "User request 2",
		},
		{
			UUID:      phase4UUID().String(),
			SessionID: createdSession.ID,
			Request:   false,
			Content:   "Agent response 2",
		},
	}

	// Create all histories
	for _, history := range histories {
		err = historyStore.Create(ctx, history)
		require.NoError(t, err)
		// Add small delay to ensure different timestamps
		time.Sleep(1 * time.Millisecond)
	}

	// Test ListBySessionID
	foundHistories, err := historyStore.ListBySessionID(ctx, createdSession.ID, nil)
	require.NoError(t, err)
	require.Len(t, foundHistories, 4)

	// Verify histories are ordered by created_at ASC (oldest first)
	// Note: Since we're creating histories quickly, the timestamps might be very close
	// We'll just verify the ordering exists (<= instead of <)
	require.True(t, foundHistories[0].CreatedAt.Before(foundHistories[1].CreatedAt) ||
		foundHistories[0].CreatedAt.Equal(foundHistories[1].CreatedAt))
	require.True(t, foundHistories[1].CreatedAt.Before(foundHistories[2].CreatedAt) ||
		foundHistories[1].CreatedAt.Equal(foundHistories[2].CreatedAt))
	require.True(t, foundHistories[2].CreatedAt.Before(foundHistories[3].CreatedAt) ||
		foundHistories[2].CreatedAt.Equal(foundHistories[3].CreatedAt))

	// Verify content
	require.Equal(t, "User request 1", foundHistories[0].Content)
	require.True(t, foundHistories[0].Request)
	require.Equal(t, "Agent response 1", foundHistories[1].Content)
	require.False(t, foundHistories[1].Request)
	require.Equal(t, "User request 2", foundHistories[2].Content)
	require.True(t, foundHistories[2].Request)
	require.Equal(t, "Agent response 2", foundHistories[3].Content)
	require.False(t, foundHistories[3].Request)
}

func TestAgentInstanceSessionHistoryStore_IsFirstAssistantReplyByInstanceID(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentInstanceSession)

	ctx := context.TODO()

	sessionStore := database.NewAgentInstanceSessionStoreWithDB(db)
	historyStore := database.NewAgentInstanceSessionHistoryStoreWithDB(db)
	instanceID := int64(54321)
	userUUID := phase4UUID().String()

	firstSession, err := sessionStore.Create(ctx, &database.AgentInstanceSession{
		UUID:       phase4UUID().String(),
		Name:       "First Session",
		InstanceID: instanceID,
		UserUUID:   userUUID,
		Type:       "langflow",
	})
	require.NoError(t, err)
	secondSession, err := sessionStore.Create(ctx, &database.AgentInstanceSession{
		UUID:       phase4UUID().String(),
		Name:       "Second Session",
		InstanceID: instanceID,
		UserUUID:   userUUID,
		Type:       "langflow",
	})
	require.NoError(t, err)

	histories := []*database.AgentInstanceSessionHistory{
		{
			UUID:      phase4UUID().String(),
			SessionID: firstSession.ID,
			Request:   true,
			Content:   "User request",
		},
		{
			UUID:      phase4UUID().String(),
			SessionID: firstSession.ID,
			Request:   false,
			Content:   "First valid assistant response",
		},
		{
			UUID:      phase4UUID().String(),
			SessionID: secondSession.ID,
			Request:   true,
			Content:   "Later user request",
		},
		{
			UUID:      phase4UUID().String(),
			SessionID: secondSession.ID,
			Request:   false,
			Content:   "Later assistant response",
		},
	}
	for _, history := range histories {
		require.NoError(t, historyStore.Create(ctx, history))
	}

	isFirst, err := historyStore.IsFirstAssistantReplyByInstanceID(ctx, instanceID, histories[1].UUID)
	require.NoError(t, err)
	require.True(t, isFirst)

	isFirst, err = historyStore.IsFirstAssistantReplyByInstanceID(ctx, instanceID, histories[3].UUID)
	require.NoError(t, err)
	require.False(t, isFirst)
}

func TestAgentInstanceSessionHistoryStore_ListBySessionID_WithMaxTurn(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentInstanceSession)

	ctx := context.TODO()

	sessionStore := database.NewAgentInstanceSessionStoreWithDB(db)
	historyStore := database.NewAgentInstanceSessionHistoryStoreWithDB(db)

	session := &database.AgentInstanceSession{
		UUID:       phase4UUID().String(),
		Name:       "Turn Session",
		InstanceID: 12345,
		UserUUID:   phase4UUID().String(),
		Type:       "langflow",
	}

	createdSession, err := sessionStore.Create(ctx, session)
	require.NoError(t, err)

	histories := []*database.AgentInstanceSessionHistory{
		{
			UUID:      phase4UUID().String(),
			SessionID: createdSession.ID,
			Request:   true,
			Content:   "User request 1",
		},
		{
			UUID:      phase4UUID().String(),
			SessionID: createdSession.ID,
			Request:   false,
			Content:   "Agent response 1",
		},
		{
			UUID:      phase4UUID().String(),
			SessionID: createdSession.ID,
			Request:   true,
			Content:   "User request 2",
		},
		{
			UUID:      phase4UUID().String(),
			SessionID: createdSession.ID,
			Request:   false,
			Content:   "Agent response 2",
		},
	}

	for _, history := range histories {
		err = historyStore.Create(ctx, history)
		require.NoError(t, err)
	}

	maxTurn := int64(1)
	limitedHistories, err := historyStore.ListBySessionID(ctx, createdSession.ID, &maxTurn)
	require.NoError(t, err)
	require.Len(t, limitedHistories, 2)
	require.Equal(t, "User request 1", limitedHistories[0].Content)
	require.Equal(t, "Agent response 1", limitedHistories[1].Content)
}

func TestAgentInstanceSessionHistoryStore_ErrorCases(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstanceSession)
	ctx := context.TODO()

	historyStore := database.NewAgentInstanceSessionHistoryStoreWithDB(db)

	// Test FindByID with non-existent ID
	_, err := historyStore.FindByID(ctx, 999999)
	require.Error(t, err)

	// Test ListBySessionID with non-existent session ID
	histories, err := historyStore.ListBySessionID(ctx, 999999, nil)
	require.NoError(t, err)
	require.Len(t, histories, 0)

	// Test Update with non-existent history
	nonExistentHistory := &database.AgentInstanceSessionHistory{
		ID:        999999,
		SessionID: 12345,
		Request:   true,
		Content:   "Non-existent",
	}
	err = historyStore.Update(ctx, nonExistentHistory)
	require.Error(t, err)

	// Test Delete with non-existent ID
	err = historyStore.Delete(ctx, 999999)
	require.Error(t, err)
}

func TestAgentInstanceSessionStore_DeleteWithHistory(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentInstanceSession)

	ctx := context.TODO()

	sessionStore := database.NewAgentInstanceSessionStoreWithDB(db)
	historyStore := database.NewAgentInstanceSessionHistoryStoreWithDB(db)

	// Create a session
	session := &database.AgentInstanceSession{
		UUID:       phase4UUID().String(),
		Name:       "Test Session",
		InstanceID: 12345,
		UserUUID:   phase4UUID().String(),
		Type:       "langflow",
	}

	createdSession, err := sessionStore.Create(ctx, session)
	require.NoError(t, err)

	// Create multiple history entries
	histories := []*database.AgentInstanceSessionHistory{
		{
			UUID:      phase4UUID().String(),
			SessionID: createdSession.ID,
			Request:   true,
			Content:   "User request 1",
		},
		{
			UUID:      phase4UUID().String(),
			SessionID: createdSession.ID,
			Request:   false,
			Content:   "Agent response 1",
		},
		{
			UUID:      phase4UUID().String(),
			SessionID: createdSession.ID,
			Request:   true,
			Content:   "User request 2",
		},
	}

	// Create all histories
	for _, history := range histories {
		err = historyStore.Create(ctx, history)
		require.NoError(t, err)
	}

	// Verify histories exist
	foundHistories, err := historyStore.ListBySessionID(ctx, createdSession.ID, nil)
	require.NoError(t, err)
	require.Len(t, foundHistories, 3)

	// Delete the session (should cascade delete histories)
	err = sessionStore.Delete(ctx, createdSession.ID)
	require.NoError(t, err)

	// Verify session is deleted
	_, err = sessionStore.FindByID(ctx, createdSession.ID)
	require.Error(t, err)

	// Verify all histories are also deleted
	foundHistories, err = historyStore.ListBySessionID(ctx, createdSession.ID, nil)
	require.NoError(t, err)
	require.Len(t, foundHistories, 0)
}

// TestAgentInstanceSessionStore_ConcurrentOperations checks independent insert and list contracts.
func TestAgentInstanceSessionStore_ConcurrentOperations(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstanceSession)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentInstanceSessionStoreWithDB(db)
	instanceID := int64(88888)

	// Keep independent inserts deterministic; database concurrency is covered separately.
	var expectedUUIDs []string
	for i := 0; i < 10; i++ {
		session := &database.AgentInstanceSession{
			UUID: fixtureUUID().String(), Name: fmt.Sprintf("Session %d", i),
			InstanceID: instanceID, UserUUID: fixtureUUID().String(), Type: "langflow",
		}
		created, err := store.Create(ctx, session)
		require.NoError(t, err)
		require.Positive(t, created.ID)
		require.Equal(t, session.UUID, created.UUID)
		expectedUUIDs = append(expectedUUIDs, session.UUID)
	}

	// Verify all sessions were created
	sessions, count, err := store.ListByInstanceID(ctx, instanceID)
	require.NoError(t, err)
	require.Equal(t, 10, count)
	require.Len(t, sessions, 10)
	var actualUUIDs []string
	for _, session := range sessions {
		require.Equal(t, instanceID, session.InstanceID)
		actualUUIDs = append(actualUUIDs, session.UUID)
	}
	require.ElementsMatch(t, expectedUUIDs, actualUUIDs)
}

func TestAgentInstanceSessionStore_EmptyFields(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstanceSession)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentInstanceSessionStoreWithDB(db)

	// Test with minimal required fields
	session := &database.AgentInstanceSession{
		UUID:       fixtureUUID().String(),
		InstanceID: 12345,
		UserUUID:   fixtureUUID().String(),
		Type:       "langflow",
		// Name is intentionally empty (nullzero)
	}

	createdSession, err := store.Create(ctx, session)
	require.NoError(t, err)
	require.NotNil(t, createdSession)
	require.Equal(t, "", createdSession.Name) // Should be empty string

	// Test with empty string name
	session2 := &database.AgentInstanceSession{
		UUID:       fixtureUUID().String(),
		Name:       "",
		InstanceID: 12346,
		UserUUID:   fixtureUUID().String(),
		Type:       "agno",
	}
	createdSession2, err := store.Create(ctx, session2)
	require.NoError(t, err)
	require.Equal(t, "", createdSession2.Name)
}

func TestAgentInstanceSessionStore_List_WithPagination(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstanceSession)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentInstanceSessionStoreWithDB(db)
	instanceID := int64(77777)

	// Create multiple sessions for the same instance
	sessions := []*database.AgentInstanceSession{
		{
			UUID:       fixtureUUID().String(),
			Name:       "Session 1",
			InstanceID: instanceID,
			UserUUID:   fixtureUUID().String(),
			Type:       "langflow",
		},
		{
			UUID:       fixtureUUID().String(),
			Name:       "Session 2",
			InstanceID: instanceID,
			UserUUID:   fixtureUUID().String(),
			Type:       "agno",
		},
		{
			UUID:       fixtureUUID().String(),
			Name:       "Session 3",
			InstanceID: instanceID,
			UserUUID:   fixtureUUID().String(),
			Type:       "code",
		},
		{
			UUID:       fixtureUUID().String(),
			Name:       "Session 4",
			InstanceID: instanceID,
			UserUUID:   fixtureUUID().String(),
			Type:       "langflow",
		},
		{
			UUID:       fixtureUUID().String(),
			Name:       "Session 5",
			InstanceID: instanceID,
			UserUUID:   fixtureUUID().String(),
			Type:       "agno",
		},
	}

	// Create all sessions
	for _, session := range sessions {
		_, err := store.Create(ctx, session)
		require.NoError(t, err)
		// Add small delay to ensure different timestamps
		time.Sleep(1 * time.Millisecond)
	}

	// Test List with pagination - first page
	filter := types.AgentInstanceSessionFilter{InstanceID: &instanceID}
	foundSessions, total, err := store.List(ctx, "", filter, 2, 1)
	require.NoError(t, err)
	require.Equal(t, 5, total)       // Total should be 5
	require.Len(t, foundSessions, 2) // Should return only 2 sessions due to limit

	// Test List with pagination - second page
	foundSessions, total, err = store.List(ctx, "", filter, 2, 2)
	require.NoError(t, err)
	require.Equal(t, 5, total)       // Total should still be 5
	require.Len(t, foundSessions, 2) // Should return 2 sessions

	// Test List with pagination - third page
	foundSessions, total, err = store.List(ctx, "", filter, 2, 3)
	require.NoError(t, err)
	require.Equal(t, 5, total)       // Total should still be 5
	require.Len(t, foundSessions, 1) // Should return 1 session (last one)

	// Test List with pagination - page beyond available data
	foundSessions, total, err = store.List(ctx, "", filter, 2, 4)
	require.NoError(t, err)
	require.Equal(t, 5, total)       // Total should still be 5
	require.Len(t, foundSessions, 0) // Should return 0 sessions

	// Test List with larger page size
	foundSessions, total, err = store.List(ctx, "", filter, 10, 1)
	require.NoError(t, err)
	require.Equal(t, 5, total)       // Total should be 5
	require.Len(t, foundSessions, 5) // Should return all 5 sessions

	// Test List with no filter (should return all sessions)
	foundSessions, total, err = store.List(ctx, "", types.AgentInstanceSessionFilter{}, 10, 1)
	require.NoError(t, err)
	require.Equal(t, 5, total)       // Total should be 5
	require.Len(t, foundSessions, 5) // Should return all 5 sessions
}

func TestAgentInstanceSessionStore_List_WithSearch(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstanceSession)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentInstanceSessionStoreWithDB(db)
	instanceID := int64(44444)

	// Create multiple sessions with different names
	sessions := []*database.AgentInstanceSession{
		{
			UUID:       fixtureUUID().String(),
			Name:       "Test Session",
			InstanceID: instanceID,
			UserUUID:   fixtureUUID().String(),
			Type:       "langflow",
		},
		{
			UUID:       fixtureUUID().String(),
			Name:       "Another Test",
			InstanceID: instanceID,
			UserUUID:   fixtureUUID().String(),
			Type:       "agno",
		},
		{
			UUID:       fixtureUUID().String(),
			Name:       "Production Session",
			InstanceID: instanceID,
			UserUUID:   fixtureUUID().String(),
			Type:       "code",
		},
		{
			UUID:       fixtureUUID().String(),
			Name:       "Testing Environment",
			InstanceID: instanceID,
			UserUUID:   fixtureUUID().String(),
			Type:       "langflow",
		},
	}

	// Create all sessions
	for _, session := range sessions {
		_, err := store.Create(ctx, session)
		require.NoError(t, err)
		time.Sleep(1 * time.Millisecond)
	}

	// Test List with search filter - should find sessions containing "Test"
	filter := types.AgentInstanceSessionFilter{
		InstanceID: &instanceID,
		Search:     "Test",
	}
	foundSessions, total, err := store.List(ctx, "", filter, 10, 1)
	require.NoError(t, err)
	require.Equal(t, 3, total) // Should find 3 sessions: "Test Session", "Another Test", "Testing Environment"
	require.Len(t, foundSessions, 3)

	// Verify all found sessions contain "Test" in their name (case-insensitive)
	for _, session := range foundSessions {
		require.Contains(t, session.Name, "Test")
	}

	// Test List with search filter - case-insensitive search
	filter.Search = "test"
	foundSessions, total, err = store.List(ctx, "", filter, 10, 1)
	require.NoError(t, err)
	require.Equal(t, 3, total) // Should still find 3 sessions (case-insensitive)
	require.Len(t, foundSessions, 3)

	// Test List with search filter - partial match
	filter.Search = "Production"
	foundSessions, total, err = store.List(ctx, "", filter, 10, 1)
	require.NoError(t, err)
	require.Equal(t, 1, total) // Should find 1 session: "Production Session"
	require.Len(t, foundSessions, 1)
	require.Equal(t, "Production Session", foundSessions[0].Name)

	// Test List with search filter - no matches
	filter.Search = "NonExistent"
	foundSessions, total, err = store.List(ctx, "", filter, 10, 1)
	require.NoError(t, err)
	require.Equal(t, 0, total) // Should find 0 sessions
	require.Len(t, foundSessions, 0)

	// Test List with empty search filter - should return all sessions
	filter.Search = ""
	foundSessions, total, err = store.List(ctx, "", filter, 10, 1)
	require.NoError(t, err)
	require.Equal(t, 4, total) // Should return all 4 sessions
	require.Len(t, foundSessions, 4)
}

func TestAgentInstanceSessionStore_List_WithDifferentInstances(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstanceSession)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentInstanceSessionStoreWithDB(db)
	instanceID1 := int64(11111)
	instanceID2 := int64(22222)

	// Create sessions for different instances
	sessions := []*database.AgentInstanceSession{
		{
			UUID:       fixtureUUID().String(),
			Name:       "Session 1",
			InstanceID: instanceID1,
			UserUUID:   fixtureUUID().String(),
			Type:       "langflow",
		},
		{
			UUID:       fixtureUUID().String(),
			Name:       "Session 2",
			InstanceID: instanceID1,
			UserUUID:   fixtureUUID().String(),
			Type:       "agno",
		},
		{
			UUID:       fixtureUUID().String(),
			Name:       "Session 3",
			InstanceID: instanceID2,
			UserUUID:   fixtureUUID().String(),
			Type:       "code",
		},
	}

	// Create all sessions
	for _, session := range sessions {
		_, err := store.Create(ctx, session)
		require.NoError(t, err)
	}

	// Test List with instanceID1 filter
	filter1 := types.AgentInstanceSessionFilter{InstanceID: &instanceID1}
	foundSessions, total, err := store.List(ctx, "", filter1, 10, 1)
	require.NoError(t, err)
	require.Equal(t, 2, total) // Should find 2 sessions for instanceID1
	require.Len(t, foundSessions, 2)

	// Test List with instanceID2 filter
	filter2 := types.AgentInstanceSessionFilter{InstanceID: &instanceID2}
	foundSessions, total, err = store.List(ctx, "", filter2, 10, 1)
	require.NoError(t, err)
	require.Equal(t, 1, total) // Should find 1 session for instanceID2
	require.Len(t, foundSessions, 1)

	// Test List with non-existent instance ID
	nonExistentID := int64(99999)
	filter3 := types.AgentInstanceSessionFilter{InstanceID: &nonExistentID}
	foundSessions, total, err = store.List(ctx, "", filter3, 10, 1)
	require.NoError(t, err)
	require.Equal(t, 0, total) // Should find 0 sessions
	require.Len(t, foundSessions, 0)
}

func TestAgentInstanceSessionStore_List_Ordering(t *testing.T) {
	t.Parallel()
	db := newFixtureStoreDB(t, sqlFixturesAgentInstanceSession)
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	ctx := context.TODO()

	store := database.NewAgentInstanceSessionStoreWithDB(db)
	instanceID := int64(33333)

	// Create sessions with different timestamps
	sessions := []*database.AgentInstanceSession{
		{
			UUID:       fixtureUUID().String(),
			Name:       "Session 1",
			InstanceID: instanceID,
			UserUUID:   fixtureUUID().String(),
			Type:       "langflow",
		},
		{
			UUID:       fixtureUUID().String(),
			Name:       "Session 2",
			InstanceID: instanceID,
			UserUUID:   fixtureUUID().String(),
			Type:       "agno",
		},
		{
			UUID:       fixtureUUID().String(),
			Name:       "Session 3",
			InstanceID: instanceID,
			UserUUID:   fixtureUUID().String(),
			Type:       "code",
		},
	}

	// Create sessions with delays to ensure different timestamps
	for i, session := range sessions {
		_, err := store.Create(ctx, session)
		require.NoError(t, err)
		if i < len(sessions)-1 {
			time.Sleep(50 * time.Millisecond) // Ensure different timestamps
		}
	}

	// Test List ordering (should be ordered by updated_at DESC)
	filter := types.AgentInstanceSessionFilter{InstanceID: &instanceID}
	foundSessions, total, err := store.List(ctx, "", filter, 10, 1)
	require.NoError(t, err)
	require.Equal(t, 3, total)
	require.Len(t, foundSessions, 3)

	// Verify sessions are ordered by updated_at DESC (most recent first)
	// We'll verify the ordering exists without making assumptions about exact names
	require.True(t, foundSessions[0].UpdatedAt.After(foundSessions[1].UpdatedAt) ||
		foundSessions[0].UpdatedAt.Equal(foundSessions[1].UpdatedAt))
	require.True(t, foundSessions[1].UpdatedAt.After(foundSessions[2].UpdatedAt) ||
		foundSessions[1].UpdatedAt.Equal(foundSessions[2].UpdatedAt))

	// Verify all expected sessions are present
	sessionNames := make(map[string]bool)
	for _, session := range foundSessions {
		sessionNames[session.Name] = true
	}
	require.True(t, sessionNames["Session 1"])
	require.True(t, sessionNames["Session 2"])
	require.True(t, sessionNames["Session 3"])
}

func TestAgentInstanceSessionHistoryStore_Rewrite(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentInstanceSession)

	ctx := context.TODO()

	sessionStore := database.NewAgentInstanceSessionStoreWithDB(db)
	historyStore := database.NewAgentInstanceSessionHistoryStoreWithDB(db)

	// Create a session
	session := &database.AgentInstanceSession{
		UUID:       phase4UUID().String(),
		Name:       "Test Session",
		InstanceID: 12345,
		UserUUID:   phase4UUID().String(),
		Type:       "langflow",
	}

	createdSession, err := sessionStore.Create(ctx, session)
	require.NoError(t, err)

	// Create a request history (Request = true)
	requestHistory := &database.AgentInstanceSessionHistory{
		UUID:      phase4UUID().String(),
		SessionID: createdSession.ID,
		Request:   true,
		Content:   "User request",
	}

	err = historyStore.Create(ctx, requestHistory)
	require.NoError(t, err)
	require.NotZero(t, requestHistory.ID)
	require.NotZero(t, requestHistory.Turn)

	// Create a response history (Request = false) - this is the one we'll rewrite
	originalResponseHistory := &database.AgentInstanceSessionHistory{
		UUID:      phase4UUID().String(),
		SessionID: createdSession.ID,
		Request:   false,
		Content:   "Original agent response",
	}

	err = historyStore.Create(ctx, originalResponseHistory)
	require.NoError(t, err)
	require.NotZero(t, originalResponseHistory.ID)
	require.Equal(t, requestHistory.Turn, originalResponseHistory.Turn) // Should have same turn as request
	require.False(t, originalResponseHistory.IsRewritten)

	// Create a new history to replace the original response
	newHistory := &database.AgentInstanceSessionHistory{
		UUID:      phase4UUID().String(),
		SessionID: createdSession.ID,
		Request:   false,
		Content:   "Rewritten agent response",
	}

	// Call Rewrite
	err = historyStore.Rewrite(ctx, originalResponseHistory.UUID, newHistory)
	require.NoError(t, err)
	require.NotZero(t, newHistory.ID)

	// Verify the original response history is marked as rewritten
	foundOriginal, err := historyStore.FindByID(ctx, originalResponseHistory.ID)
	require.NoError(t, err)
	require.NotNil(t, foundOriginal)
	require.True(t, foundOriginal.IsRewritten)
	require.Equal(t, "Original agent response", foundOriginal.Content)

	// Verify the new history is inserted with the same Turn
	foundNew, err := historyStore.FindByID(ctx, newHistory.ID)
	require.NoError(t, err)
	require.NotNil(t, foundNew)
	require.Equal(t, originalResponseHistory.Turn, foundNew.Turn)
	require.Equal(t, "Rewritten agent response", foundNew.Content)
	require.Equal(t, createdSession.ID, foundNew.SessionID)
	require.False(t, foundNew.Request)     // Should still be a response
	require.False(t, foundNew.IsRewritten) // New history is not rewritten

	// Verify both histories exist and can be found by UUID
	foundByOriginalUUID, err := historyStore.FindByUUID(ctx, originalResponseHistory.UUID)
	require.NoError(t, err)
	require.True(t, foundByOriginalUUID.IsRewritten)

	foundByNewUUID, err := historyStore.FindByUUID(ctx, newHistory.UUID)
	require.NoError(t, err)
	require.Equal(t, newHistory.ID, foundByNewUUID.ID)
	require.Equal(t, "Rewritten agent response", foundByNewUUID.Content)

	// Verify ListBySessionID excludes rewritten histories
	histories, err := historyStore.ListBySessionID(ctx, createdSession.ID, nil)
	require.NoError(t, err)
	// Should only return non-rewritten histories: request + new response
	require.Len(t, histories, 2)
	require.Equal(t, requestHistory.ID, histories[0].ID)
	require.Equal(t, newHistory.ID, histories[1].ID)
}

func TestAgentInstanceSessionHistoryStore_Rewrite_ErrorCases(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentInstanceSession)

	ctx := context.TODO()

	sessionStore := database.NewAgentInstanceSessionStoreWithDB(db)
	historyStore := database.NewAgentInstanceSessionHistoryStoreWithDB(db)

	// Create a session
	session := &database.AgentInstanceSession{
		UUID:       phase4UUID().String(),
		Name:       "Test Session",
		InstanceID: 12345,
		UserUUID:   phase4UUID().String(),
		Type:       "langflow",
	}

	createdSession, err := sessionStore.Create(ctx, session)
	require.NoError(t, err)

	// Create a request history (Request = true)
	requestHistory := &database.AgentInstanceSessionHistory{
		UUID:      phase4UUID().String(),
		SessionID: createdSession.ID,
		Request:   true,
		Content:   "User request",
	}

	err = historyStore.Create(ctx, requestHistory)
	require.NoError(t, err)

	// Test Rewrite with non-existent UUID
	nonExistentHistory := &database.AgentInstanceSessionHistory{
		UUID:      phase4UUID().String(),
		SessionID: createdSession.ID,
		Request:   false,
		Content:   "New response",
	}

	err = historyStore.Rewrite(ctx, "non-existent-uuid", nonExistentHistory)
	require.Error(t, err)

	// Test Rewrite with UUID that has Request = true (should fail because Rewrite only works with Request = false)
	newHistory := &database.AgentInstanceSessionHistory{
		UUID:      phase4UUID().String(),
		SessionID: createdSession.ID,
		Request:   false,
		Content:   "New response",
	}

	err = historyStore.Rewrite(ctx, requestHistory.UUID, newHistory)
	require.Error(t, err) // Should fail because requestHistory has Request = true

	// Test Rewrite with already rewritten history
	// First create and rewrite a response
	responseHistory := &database.AgentInstanceSessionHistory{
		UUID:      phase4UUID().String(),
		SessionID: createdSession.ID,
		Request:   false,
		Content:   "Agent response",
	}

	err = historyStore.Create(ctx, responseHistory)
	require.NoError(t, err)

	// Rewrite it once
	firstRewrite := &database.AgentInstanceSessionHistory{
		UUID:      phase4UUID().String(),
		SessionID: createdSession.ID,
		Request:   false,
		Content:   "First rewrite",
	}

	err = historyStore.Rewrite(ctx, responseHistory.UUID, firstRewrite)
	require.NoError(t, err)

	// Try to rewrite the already rewritten history (should fail)
	secondRewrite := &database.AgentInstanceSessionHistory{
		UUID:      phase4UUID().String(),
		SessionID: createdSession.ID,
		Request:   false,
		Content:   "Second rewrite",
	}

	err = historyStore.Rewrite(ctx, responseHistory.UUID, secondRewrite)
	require.Error(t, err) // Should fail because original is already rewritten

	// Verify the original history is still marked as rewritten
	foundResponse, err := historyStore.FindByID(ctx, responseHistory.ID)
	require.NoError(t, err)
	require.True(t, foundResponse.IsRewritten)

	// Verify the second rewrite was NOT inserted (since the operation failed)
	_, err = historyStore.FindByID(ctx, secondRewrite.ID)
	require.Error(t, err) // Should not exist
}

func TestAgentInstanceSessionHistoryStore_Create_ResponseBeforeRequest_EmptySession(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentInstanceSession)

	ctx := context.TODO()

	sessionStore := database.NewAgentInstanceSessionStoreWithDB(db)
	historyStore := database.NewAgentInstanceSessionHistoryStoreWithDB(db)

	// Create a session
	session := &database.AgentInstanceSession{
		UUID:       phase4UUID().String(),
		Name:       "Test Session",
		InstanceID: 12345,
		UserUUID:   phase4UUID().String(),
		Type:       "langflow",
	}

	createdSession, err := sessionStore.Create(ctx, session)
	require.NoError(t, err)

	// Try to create a response before any request (empty session, lastTurn = 0)
	responseHistory := &database.AgentInstanceSessionHistory{
		UUID:      phase4UUID().String(),
		SessionID: createdSession.ID,
		Request:   false,
		Content:   "Agent response",
	}

	err = historyStore.Create(ctx, responseHistory)
	require.Error(t, err)
	require.Contains(t, err.Error(), "response arrived before corresponding request")
}

func TestAgentInstanceSessionHistoryStore_Create_ResponseBeforeRequest_NonEmptySession(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentInstanceSession)

	ctx := context.TODO()

	sessionStore := database.NewAgentInstanceSessionStoreWithDB(db)
	historyStore := database.NewAgentInstanceSessionHistoryStoreWithDB(db)

	// Create a session
	session := &database.AgentInstanceSession{
		UUID:       phase4UUID().String(),
		Name:       "Test Session",
		InstanceID: 12345,
		UserUUID:   phase4UUID().String(),
		Type:       "langflow",
	}

	createdSession, err := sessionStore.Create(ctx, session)
	require.NoError(t, err)

	// Create a request (turn 1)
	requestHistory := &database.AgentInstanceSessionHistory{
		UUID:      phase4UUID().String(),
		SessionID: createdSession.ID,
		Request:   true,
		Content:   "User request 1",
	}

	err = historyStore.Create(ctx, requestHistory)
	require.NoError(t, err)
	require.Equal(t, int64(1), requestHistory.Turn)

	// Create response for turn 1
	responseHistory1 := &database.AgentInstanceSessionHistory{
		UUID:      phase4UUID().String(),
		SessionID: createdSession.ID,
		Request:   false,
		Content:   "Agent response 1",
	}

	err = historyStore.Create(ctx, responseHistory1)
	require.NoError(t, err)
	require.Equal(t, int64(1), responseHistory1.Turn)

	// Try to create another response for turn 1 (should fail - turn already has response)
	responseHistory2 := &database.AgentInstanceSessionHistory{
		UUID:      phase4UUID().String(),
		SessionID: createdSession.ID,
		Request:   false,
		Content:   "Agent response 2",
	}

	err = historyStore.Create(ctx, responseHistory2)
	require.Error(t, err)
	require.Contains(t, err.Error(), "response for turn 1 already exists")
}

func TestAgentInstanceSessionHistoryStore_Create_ResponseBeforeRequest_NextTurn(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentInstanceSession)

	ctx := context.TODO()

	sessionStore := database.NewAgentInstanceSessionStoreWithDB(db)
	historyStore := database.NewAgentInstanceSessionHistoryStoreWithDB(db)

	// Create a session
	session := &database.AgentInstanceSession{
		UUID:       phase4UUID().String(),
		Name:       "Test Session",
		InstanceID: 12345,
		UserUUID:   phase4UUID().String(),
		Type:       "langflow",
	}

	createdSession, err := sessionStore.Create(ctx, session)
	require.NoError(t, err)

	// Create a request (turn 1)
	requestHistory1 := &database.AgentInstanceSessionHistory{
		UUID:      phase4UUID().String(),
		SessionID: createdSession.ID,
		Request:   true,
		Content:   "User request 1",
	}

	err = historyStore.Create(ctx, requestHistory1)
	require.NoError(t, err)
	require.Equal(t, int64(1), requestHistory1.Turn)

	// Create response for turn 1
	responseHistory1 := &database.AgentInstanceSessionHistory{
		UUID:      phase4UUID().String(),
		SessionID: createdSession.ID,
		Request:   false,
		Content:   "Agent response 1",
	}

	err = historyStore.Create(ctx, responseHistory1)
	require.NoError(t, err)
	require.Equal(t, int64(1), responseHistory1.Turn)

	// Try to create a response for turn 2 before request for turn 2 exists
	// (lastTurn is still 1, so response tries to use turn 1, but turn 1 already has a response)
	responseHistory2 := &database.AgentInstanceSessionHistory{
		UUID:      phase4UUID().String(),
		SessionID: createdSession.ID,
		Request:   false,
		Content:   "Agent response 2",
	}

	err = historyStore.Create(ctx, responseHistory2)
	require.Error(t, err)
	require.Contains(t, err.Error(), "response for turn 1 already exists")

	// Now create request for turn 2
	requestHistory2 := &database.AgentInstanceSessionHistory{
		UUID:      phase4UUID().String(),
		SessionID: createdSession.ID,
		Request:   true,
		Content:   "User request 2",
	}

	err = historyStore.Create(ctx, requestHistory2)
	require.NoError(t, err)
	require.Equal(t, int64(2), requestHistory2.Turn)

	// Now create response for turn 2 (should succeed)
	err = historyStore.Create(ctx, responseHistory2)
	require.NoError(t, err)
	require.Equal(t, int64(2), responseHistory2.Turn)
}

func TestAgentInstanceSessionHistoryStore_Create_RequestResponseFlow(t *testing.T) {
	t.Parallel()
	phase4UUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentInstanceSession)

	ctx := context.TODO()

	sessionStore := database.NewAgentInstanceSessionStoreWithDB(db)
	historyStore := database.NewAgentInstanceSessionHistoryStoreWithDB(db)

	// Create a session
	session := &database.AgentInstanceSession{
		UUID:       phase4UUID().String(),
		Name:       "Test Session",
		InstanceID: 12345,
		UserUUID:   phase4UUID().String(),
		Type:       "langflow",
	}

	createdSession, err := sessionStore.Create(ctx, session)
	require.NoError(t, err)

	// Test normal flow: request -> response -> request -> response
	// Turn 1
	request1 := &database.AgentInstanceSessionHistory{
		UUID:      phase4UUID().String(),
		SessionID: createdSession.ID,
		Request:   true,
		Content:   "User request 1",
	}
	err = historyStore.Create(ctx, request1)
	require.NoError(t, err)
	require.Equal(t, int64(1), request1.Turn)

	response1 := &database.AgentInstanceSessionHistory{
		UUID:      phase4UUID().String(),
		SessionID: createdSession.ID,
		Request:   false,
		Content:   "Agent response 1",
	}
	err = historyStore.Create(ctx, response1)
	require.NoError(t, err)
	require.Equal(t, int64(1), response1.Turn)

	// Turn 2
	request2 := &database.AgentInstanceSessionHistory{
		UUID:      phase4UUID().String(),
		SessionID: createdSession.ID,
		Request:   true,
		Content:   "User request 2",
	}
	err = historyStore.Create(ctx, request2)
	require.NoError(t, err)
	require.Equal(t, int64(2), request2.Turn)

	response2 := &database.AgentInstanceSessionHistory{
		UUID:      phase4UUID().String(),
		SessionID: createdSession.ID,
		Request:   false,
		Content:   "Agent response 2",
	}
	err = historyStore.Create(ctx, response2)
	require.NoError(t, err)
	require.Equal(t, int64(2), response2.Turn)

	// Verify all histories
	histories, err := historyStore.ListBySessionID(ctx, createdSession.ID, nil)
	require.NoError(t, err)
	require.Len(t, histories, 4)

	// Verify turns are correct
	require.Equal(t, int64(1), histories[0].Turn)
	require.True(t, histories[0].Request)
	require.Equal(t, int64(1), histories[1].Turn)
	require.False(t, histories[1].Request)
	require.Equal(t, int64(2), histories[2].Turn)
	require.True(t, histories[2].Request)
	require.Equal(t, int64(2), histories[3].Turn)
	require.False(t, histories[3].Request)

	// Verify session's last_turn is updated
	updatedSession, err := sessionStore.FindByID(ctx, createdSession.ID)
	require.NoError(t, err)
	require.Equal(t, int64(2), updatedSession.LastTurn)
}

// sqlFixturesAgentInstanceSession shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAgentInstanceSession = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectAgentInstanceSessionHistories_124d875": `SELECT "agent_instance_session_history"."id", "agent_instance_session_history"."uuid", "agent_instance_session_history"."session_id", "agent_instance_session_history"."request", "agent_instance_session_history"."turn", "agent_instance_session_history"."content", "agent_instance_session_history"."feedback", "agent_instance_session_history"."feedback_reason", "agent_instance_session_history"."is_rewritten", "agent_instance_session_history"."deleted_at", "agent_instance_session_history"."created_at", "agent_instance_session_history"."updated_at" FROM "agent_instance_session_histories" AS "agent_instance_session_history" WHERE (id = 1) AND "agent_instance_session_history"."deleted_at" IS NULL`,
		"selectAgentInstanceSessions_0e963eb":         `SELECT last_turn FROM "agent_instance_sessions" AS "agent_instance_session" WHERE (id = 13) AND "agent_instance_session"."deleted_at" IS NULL FOR UPDATE`,
		"updateAgentInstanceSessions_8cc976e":         `UPDATE "agent_instance_sessions" AS "agent_instance_session" SET updated_at = now() WHERE (id = 13) AND "agent_instance_session"."deleted_at" IS NULL`,
		"selectAgentInstanceSessions_702ba5d":         `SELECT last_turn FROM "agent_instance_sessions" AS "agent_instance_session" WHERE (id = 12) AND "agent_instance_session"."deleted_at" IS NULL FOR UPDATE`,
		"selectAgentInstanceSessionHistories_312668f": `SELECT count(*) FROM "agent_instance_session_histories" AS "agent_instance_session_history" WHERE (session_id = 12) AND (request = FALSE) AND (turn = 1) AND "agent_instance_session_history"."deleted_at" IS NULL`,
		"updateAgentInstanceSessions_fead719":         `UPDATE "agent_instance_sessions" AS "agent_instance_session" SET updated_at = now() WHERE (id = 12) AND "agent_instance_session"."deleted_at" IS NULL`,
		"selectAgentInstanceSessions_474499a":         `SELECT last_turn FROM "agent_instance_sessions" AS "agent_instance_session" WHERE (id = 11) AND "agent_instance_session"."deleted_at" IS NULL FOR UPDATE`,
		"selectAgentInstanceSessionHistories_cc758aa": `SELECT count(*) FROM "agent_instance_session_histories" AS "agent_instance_session_history" WHERE (session_id = 11) AND (request = FALSE) AND (turn = 1) AND "agent_instance_session_history"."deleted_at" IS NULL`,
		"selectAgentInstanceSessions_cd912f8":         `SELECT last_turn FROM "agent_instance_sessions" AS "agent_instance_session" WHERE (id = 4) AND "agent_instance_session"."deleted_at" IS NULL FOR UPDATE`,
		"selectAgentInstanceSessions_79407d3":         `SELECT last_turn FROM "agent_instance_sessions" AS "agent_instance_session" WHERE (id = 5) AND "agent_instance_session"."deleted_at" IS NULL FOR UPDATE`,
		"selectStatement_b418f3e":                     `SELECT history.uuid FROM agent_instance_session_histories AS history JOIN agent_instance_sessions AS session ON session.id = history.session_id WHERE (session.instance_id = 54321) AND (history.request = FALSE) AND (history.is_rewritten = FALSE) AND (history.deleted_at IS NULL) AND (session.deleted_at IS NULL) ORDER BY history.id ASC LIMIT 1`,
		"selectAgentInstanceSessions_229d8eb":         `SELECT last_turn FROM "agent_instance_sessions" AS "agent_instance_session" WHERE (id = 6) AND "agent_instance_session"."deleted_at" IS NULL FOR UPDATE`,
		"updateAgentInstanceSessions_692d365":         `UPDATE "agent_instance_sessions" AS "agent_instance_session" SET updated_at = now() WHERE (id = 6) AND "agent_instance_session"."deleted_at" IS NULL`,
		"selectAgentInstanceSessions_ca9685d":         `SELECT last_turn FROM "agent_instance_sessions" AS "agent_instance_session" WHERE (id = 3) AND "agent_instance_session"."deleted_at" IS NULL FOR UPDATE`,
		"updateAgentInstanceSessions_0cad3a2":         `UPDATE "agent_instance_sessions" AS "agent_instance_session" SET updated_at = now() WHERE (id = 3) AND "agent_instance_session"."deleted_at" IS NULL`,
		"selectAgentInstanceSessions_e8c21d9":         `SELECT last_turn FROM "agent_instance_sessions" AS "agent_instance_session" WHERE (id = 8) AND "agent_instance_session"."deleted_at" IS NULL FOR UPDATE`,
		"selectAgentInstanceSessions_956ae3c":         `SELECT last_turn FROM "agent_instance_sessions" AS "agent_instance_session" WHERE (id = 9) AND "agent_instance_session"."deleted_at" IS NULL FOR UPDATE`,
		"selectAgentInstanceSessionHistories_fe42055": `SELECT "agent_instance_session_history"."id", "agent_instance_session_history"."uuid", "agent_instance_session_history"."session_id", "agent_instance_session_history"."request", "agent_instance_session_history"."turn", "agent_instance_session_history"."content", "agent_instance_session_history"."feedback", "agent_instance_session_history"."feedback_reason", "agent_instance_session_history"."is_rewritten", "agent_instance_session_history"."deleted_at", "agent_instance_session_history"."created_at", "agent_instance_session_history"."updated_at" FROM "agent_instance_session_histories" AS "agent_instance_session_history" WHERE (uuid = 'dfafd424-dc9f-57a0-9c14-554625f4ee0a') AND (request = FALSE) AND (is_rewritten = FALSE) AND "agent_instance_session_history"."deleted_at" IS NULL FOR UPDATE`,
		"selectAgentInstanceSessions_266280e":         `SELECT "agent_instance_session"."id", "agent_instance_session"."uuid", "agent_instance_session"."name", "agent_instance_session"."instance_id", "agent_instance_session"."user_uuid", "agent_instance_session"."type", "agent_instance_session"."last_turn", "agent_instance_session"."deleted_at", "agent_instance_session"."created_at", "agent_instance_session"."updated_at" FROM "agent_instance_sessions" AS "agent_instance_session" WHERE (id = 1) AND "agent_instance_session"."deleted_at" IS NULL`,
		"selectAgentInstanceSessions_7c4a8f3":         `SELECT last_turn FROM "agent_instance_sessions" AS "agent_instance_session" WHERE (id = 7) AND "agent_instance_session"."deleted_at" IS NULL FOR UPDATE`,
		"selectAgentInstanceSessionHistories_499d485": `SELECT "agent_instance_session_history"."id", "agent_instance_session_history"."uuid", "agent_instance_session_history"."session_id", "agent_instance_session_history"."request", "agent_instance_session_history"."turn", "agent_instance_session_history"."content", "agent_instance_session_history"."feedback", "agent_instance_session_history"."feedback_reason", "agent_instance_session_history"."is_rewritten", "agent_instance_session_history"."deleted_at", "agent_instance_session_history"."created_at", "agent_instance_session_history"."updated_at" FROM "agent_instance_session_histories" AS "agent_instance_session_history" WHERE (session_id = 7) AND (is_rewritten = FALSE) AND "agent_instance_session_history"."deleted_at" IS NULL ORDER BY "turn" ASC, "request" DESC`,
		"selectAgentInstanceSessions_dfa14ea":         `SELECT count(*) FROM "agent_instance_sessions" AS "agent_instance_session" WHERE (instance_id IN (135791, 135792)) AND (user_uuid = '7ec16d95-15bd-550b-be22-80992fb9f7ce') AND (LOWER(name) LIKE LOWER('%matching%')) AND "agent_instance_session"."deleted_at" IS NULL`,
		"selectAgentInstanceSessions_52a0596":         `SELECT count(*) FROM "agent_instance_sessions" AS "agent_instance_session" WHERE (instance_id = 77777) AND "agent_instance_session"."deleted_at" IS NULL`,
	},
	Columns: map[string][]string{
		"agentInstanceSessionHistoriesFields_6c29212": {"id", "feedback", "feedback_reason", "is_rewritten", "deleted_at", "created_at", "updated_at"},
		"agentInstanceSessionHistoriesFields_7477dc6": {"id", "uuid", "session_id", "request", "turn", "content", "feedback", "feedback_reason", "is_rewritten", "deleted_at", "created_at", "updated_at"},
		"agentInstanceSessionsFields_4fc88cc":         {"id", "uuid", "name", "instance_id", "user_uuid", "type", "last_turn", "deleted_at", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestAgentInstanceSessionHistoryStore_CRUD": {
			"default": `[
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '4f76ceea-2765-5143-8fe4-06e527913e66', 'Test Session', 12345, 'a189a066-dad0-541b-9d56-fe5e9a9f7cfc', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[2,null,{"time":"2026-11-04T17:38:12.027031Z"},{"time":"2026-11-04T17:38:12.027031Z"}]]},
{"tx":"begin"},
{"sql":"SELECT last_turn FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (id = 2) AND \"agent_instance_session\".\"deleted_at\" IS NULL FOR UPDATE","columns":["last_turn"],"rows":[[0]]},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '796be182-274a-5373-8020-4367b39d5b0d', 2, TRUE, 1, 'Hello, this is a test request', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[1,"none",null,false,null,{"time":"2026-11-04T17:38:12.027031Z"},{"time":"2026-11-04T17:38:12.027031Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET last_turn = 1 WHERE (id = 2) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"rows":[[1,"796be182-274a-5373-8020-4367b39d5b0d",2,true,1,"Hello, this is a test request","none",null,false,null,{"time":"2026-11-04T17:38:12.027031Z"},{"time":"2026-11-04T17:38:12.027031Z"}]],"sql_ref":"selectAgentInstanceSessionHistories_124d875","columns_ref":"agentInstanceSessionHistoriesFields_7477dc6"},
{"sql":"SELECT \"agent_instance_session_history\".\"id\", \"agent_instance_session_history\".\"uuid\", \"agent_instance_session_history\".\"session_id\", \"agent_instance_session_history\".\"request\", \"agent_instance_session_history\".\"turn\", \"agent_instance_session_history\".\"content\", \"agent_instance_session_history\".\"feedback\", \"agent_instance_session_history\".\"feedback_reason\", \"agent_instance_session_history\".\"is_rewritten\", \"agent_instance_session_history\".\"deleted_at\", \"agent_instance_session_history\".\"created_at\", \"agent_instance_session_history\".\"updated_at\" FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 2) AND (is_rewritten = FALSE) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL ORDER BY \"turn\" ASC, \"request\" DESC","rows":[[1,"796be182-274a-5373-8020-4367b39d5b0d",2,true,1,"Hello, this is a test request","none",null,false,null,{"time":"2026-11-04T17:38:12.027031Z"},{"time":"2026-11-04T17:38:12.027031Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_7477dc6"},
{"sql":"UPDATE \"agent_instance_session_histories\" AS \"agent_instance_session_history\" SET \"uuid\" = '796be182-274a-5373-8020-4367b39d5b0d', \"session_id\" = 2, \"request\" = TRUE, \"turn\" = 1, \"content\" = 'Updated content', \"feedback\" = 'none', \"feedback_reason\" = NULL, \"is_rewritten\" = FALSE, \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE (id = 1) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","affected":1},
{"rows":[[1,"796be182-274a-5373-8020-4367b39d5b0d",2,true,1,"Updated content","none",null,false,null,{"time":"2026-11-04T17:38:12.027031Z"},{"time":"2026-11-04T17:38:12.030712Z"}]],"sql_ref":"selectAgentInstanceSessionHistories_124d875","columns_ref":"agentInstanceSessionHistoriesFields_7477dc6"},
{"sql":"UPDATE \"agent_instance_session_histories\" AS \"agent_instance_session_history\" SET \"deleted_at\" = '{{timestamp}}' WHERE (id = 1) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","affected":1},
{"sql_ref":"selectAgentInstanceSessionHistories_124d875","columns_ref":"agentInstanceSessionHistoriesFields_7477dc6"}
]`,
		},
		"TestAgentInstanceSessionHistoryStore_Create_RequestResponseFlow": {
			"default": `[
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'e940151d-1de9-55f9-a95f-d9f2b9a8da52', 'Test Session', 12345, '57750fef-9938-57d0-af6d-eb2676209270', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[13,null,{"time":"2026-11-04T17:38:12.406886Z"},{"time":"2026-11-04T17:38:12.406886Z"}]]},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[0]],"sql_ref":"selectAgentInstanceSessions_0e963eb"},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '4186c773-58a1-5443-a2a3-b81e762e0bb7', 13, TRUE, 1, 'User request 1', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[29,"none",null,false,null,{"time":"2026-11-04T17:38:12.406886Z"},{"time":"2026-11-04T17:38:12.406886Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET last_turn = 1 WHERE (id = 13) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[1]],"sql_ref":"selectAgentInstanceSessions_0e963eb"},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 13) AND (request = FALSE) AND (turn = 1) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[0]]},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 13) AND (request = TRUE) AND (turn = 1) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '8462cfd5-575f-5f6b-9c00-b4a7308f34cc', 13, FALSE, 1, 'Agent response 1', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[30,"none",null,false,null,{"time":"2026-11-04T17:38:12.406886Z"},{"time":"2026-11-04T17:38:12.406886Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"affected":1,"sql_ref":"updateAgentInstanceSessions_8cc976e"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[1]],"sql_ref":"selectAgentInstanceSessions_0e963eb"},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '30eec97b-4319-5ca2-a4cc-eea5a7463e1d', 13, TRUE, 2, 'User request 2', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[31,"none",null,false,null,{"time":"2026-11-04T17:38:12.406886Z"},{"time":"2026-11-04T17:38:12.406886Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET last_turn = 2 WHERE (id = 13) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[2]],"sql_ref":"selectAgentInstanceSessions_0e963eb"},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 13) AND (request = FALSE) AND (turn = 2) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[0]]},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 13) AND (request = TRUE) AND (turn = 2) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'b0aa52a9-cef1-543e-9580-41b09cd3a882', 13, FALSE, 2, 'Agent response 2', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[32,"none",null,false,null,{"time":"2026-11-04T17:38:12.406886Z"},{"time":"2026-11-04T17:38:12.406886Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"affected":1,"sql_ref":"updateAgentInstanceSessions_8cc976e"},
{"tx":"commit"},
{"sql":"SELECT \"agent_instance_session_history\".\"id\", \"agent_instance_session_history\".\"uuid\", \"agent_instance_session_history\".\"session_id\", \"agent_instance_session_history\".\"request\", \"agent_instance_session_history\".\"turn\", \"agent_instance_session_history\".\"content\", \"agent_instance_session_history\".\"feedback\", \"agent_instance_session_history\".\"feedback_reason\", \"agent_instance_session_history\".\"is_rewritten\", \"agent_instance_session_history\".\"deleted_at\", \"agent_instance_session_history\".\"created_at\", \"agent_instance_session_history\".\"updated_at\" FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 13) AND (is_rewritten = FALSE) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL ORDER BY \"turn\" ASC, \"request\" DESC","columns_ref":"agentInstanceSessionHistoriesFields_7477dc6","rows":[
  [29,"4186c773-58a1-5443-a2a3-b81e762e0bb7",13,true,1,"User request 1","none",null,false,null,{"time":"2026-11-04T17:38:12.406886Z"},{"time":"2026-11-04T17:38:12.406886Z"}],
  [30,"8462cfd5-575f-5f6b-9c00-b4a7308f34cc",13,false,1,"Agent response 1","none",null,false,null,{"time":"2026-11-04T17:38:12.406886Z"},{"time":"2026-11-04T17:38:12.406886Z"}],
  [31,"30eec97b-4319-5ca2-a4cc-eea5a7463e1d",13,true,2,"User request 2","none",null,false,null,{"time":"2026-11-04T17:38:12.406886Z"},{"time":"2026-11-04T17:38:12.406886Z"}],
  [32,"b0aa52a9-cef1-543e-9580-41b09cd3a882",13,false,2,"Agent response 2","none",null,false,null,{"time":"2026-11-04T17:38:12.406886Z"},{"time":"2026-11-04T17:38:12.406886Z"}]
]},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (id = 13) AND \"agent_instance_session\".\"deleted_at\" IS NULL","rows":[[13,"e940151d-1de9-55f9-a95f-d9f2b9a8da52","Test Session",12345,"57750fef-9938-57d0-af6d-eb2676209270","langflow",2,null,{"time":"2026-11-04T17:38:12.406886Z"},{"time":"2026-11-04T17:38:12.406886Z"}]],"columns_ref":"agentInstanceSessionsFields_4fc88cc"}
]`,
		},
		"TestAgentInstanceSessionHistoryStore_Create_ResponseBeforeRequest_EmptySession": {
			"default": `[
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '70e679c7-9121-5cd1-9c5f-2a470482483f', 'Test Session', 12345, '46cac78b-c326-5545-94e6-c92a3dfc40b2', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[10,null,{"time":"2026-11-04T17:38:12.300614Z"},{"time":"2026-11-04T17:38:12.300614Z"}]]},
{"tx":"begin"},
{"sql":"SELECT last_turn FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (id = 10) AND \"agent_instance_session\".\"deleted_at\" IS NULL FOR UPDATE","columns":["last_turn"],"rows":[[0]]},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 10) AND (request = FALSE) AND (turn = 0) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[0]]},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 10) AND (request = TRUE) AND (turn = 0) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[0]]},
{"tx":"rollback"}
]`,
		},
		"TestAgentInstanceSessionHistoryStore_Create_ResponseBeforeRequest_NextTurn": {
			"default": `[
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '029a9d44-095b-5f3f-a905-4865a4c6d10f', 'Test Session', 12345, '8f723f18-0931-5e06-96f3-149307817259', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[12,null,{"time":"2026-11-04T17:38:12.371382Z"},{"time":"2026-11-04T17:38:12.371382Z"}]]},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[0]],"sql_ref":"selectAgentInstanceSessions_702ba5d"},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'c9ac77a2-90d4-5613-bf43-2c7e91d06674', 12, TRUE, 1, 'User request 1', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[25,"none",null,false,null,{"time":"2026-11-04T17:38:12.371382Z"},{"time":"2026-11-04T17:38:12.371382Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET last_turn = 1 WHERE (id = 12) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[1]],"sql_ref":"selectAgentInstanceSessions_702ba5d"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAgentInstanceSessionHistories_312668f"},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 12) AND (request = TRUE) AND (turn = 1) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '454687bf-3a1a-57e1-afaa-1963cd742dd1', 12, FALSE, 1, 'Agent response 1', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[26,"none",null,false,null,{"time":"2026-11-04T17:38:12.371382Z"},{"time":"2026-11-04T17:38:12.371382Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"affected":1,"sql_ref":"updateAgentInstanceSessions_fead719"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[1]],"sql_ref":"selectAgentInstanceSessions_702ba5d"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectAgentInstanceSessionHistories_312668f"},
{"tx":"rollback"},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[1]],"sql_ref":"selectAgentInstanceSessions_702ba5d"},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'c163372b-807f-5129-963b-21993e72fac1', 12, TRUE, 2, 'User request 2', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[27,"none",null,false,null,{"time":"2026-11-04T17:38:12.371382Z"},{"time":"2026-11-04T17:38:12.371382Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET last_turn = 2 WHERE (id = 12) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[2]],"sql_ref":"selectAgentInstanceSessions_702ba5d"},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 12) AND (request = FALSE) AND (turn = 2) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[0]]},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 12) AND (request = TRUE) AND (turn = 2) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'fb5d8c55-e622-5ef2-ae8d-a1a5788cf681', 12, FALSE, 2, 'Agent response 2', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[28,"none",null,false,null,{"time":"2026-11-04T17:38:12.371382Z"},{"time":"2026-11-04T17:38:12.371382Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"affected":1,"sql_ref":"updateAgentInstanceSessions_fead719"},
{"tx":"commit"}
]`,
		},
		"TestAgentInstanceSessionHistoryStore_Create_ResponseBeforeRequest_NonEmptySession": {
			"default": `[
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '0df5b44d-fb9c-5e53-bcef-411d82195bc3', 'Test Session', 12345, '8de849d0-c0cd-5adb-b2a6-9fad37643946', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[11,null,{"time":"2026-11-04T17:38:12.336415Z"},{"time":"2026-11-04T17:38:12.336415Z"}]]},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[0]],"sql_ref":"selectAgentInstanceSessions_474499a"},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'cbf3b5a0-4b09-5a9d-badb-908e0a64b3d9', 11, TRUE, 1, 'User request 1', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[23,"none",null,false,null,{"time":"2026-11-04T17:38:12.336415Z"},{"time":"2026-11-04T17:38:12.336415Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET last_turn = 1 WHERE (id = 11) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[1]],"sql_ref":"selectAgentInstanceSessions_474499a"},
{"columns":["count"],"rows":[[0]],"sql_ref":"selectAgentInstanceSessionHistories_cc758aa"},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 11) AND (request = TRUE) AND (turn = 1) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '31b4b4d9-c616-5c5f-9d56-80d726826454', 11, FALSE, 1, 'Agent response 1', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[24,"none",null,false,null,{"time":"2026-11-04T17:38:12.336415Z"},{"time":"2026-11-04T17:38:12.336415Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET updated_at = now() WHERE (id = 11) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[1]],"sql_ref":"selectAgentInstanceSessions_474499a"},
{"columns":["count"],"rows":[[1]],"sql_ref":"selectAgentInstanceSessionHistories_cc758aa"},
{"tx":"rollback"}
]`,
		},
		"TestAgentInstanceSessionHistoryStore_IsFirstAssistantReplyByInstanceID": {
			"default": `[
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '37f82c58-3b01-5e82-b28b-c0e6c7b1ffac', 'First Session', 54321, '7e204a86-5b05-5028-b2f0-db114d9ce698', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[4,null,{"time":"2026-11-04T17:38:12.108748Z"},{"time":"2026-11-04T17:38:12.108748Z"}]]},
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'ec2607f5-df6f-5cc1-a3d6-e3fea6ee2d79', 'Second Session', 54321, '7e204a86-5b05-5028-b2f0-db114d9ce698', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[5,null,{"time":"2026-11-04T17:38:12.108748Z"},{"time":"2026-11-04T17:38:12.108748Z"}]]},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[0]],"sql_ref":"selectAgentInstanceSessions_cd912f8"},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'fff766de-6b25-5c2b-adff-dea96814f4f1', 4, TRUE, 1, 'User request', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[6,"none",null,false,null,{"time":"2026-11-04T17:38:12.108748Z"},{"time":"2026-11-04T17:38:12.108748Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET last_turn = 1 WHERE (id = 4) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[1]],"sql_ref":"selectAgentInstanceSessions_cd912f8"},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 4) AND (request = FALSE) AND (turn = 1) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[0]]},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 4) AND (request = TRUE) AND (turn = 1) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'aa02c6c3-7394-5d96-9d9c-6091be6b2f8f', 4, FALSE, 1, 'First valid assistant response', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[7,"none",null,false,null,{"time":"2026-11-04T17:38:12.108748Z"},{"time":"2026-11-04T17:38:12.108748Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET updated_at = now() WHERE (id = 4) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[0]],"sql_ref":"selectAgentInstanceSessions_79407d3"},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'a0238d3f-3614-5cc0-9791-41e12b31b58c', 5, TRUE, 1, 'Later user request', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[8,"none",null,false,null,{"time":"2026-11-04T17:38:12.108748Z"},{"time":"2026-11-04T17:38:12.108748Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET last_turn = 1 WHERE (id = 5) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[1]],"sql_ref":"selectAgentInstanceSessions_79407d3"},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 5) AND (request = FALSE) AND (turn = 1) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[0]]},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 5) AND (request = TRUE) AND (turn = 1) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '87225f05-6bc7-5f9a-ada6-a3f22f5de1df', 5, FALSE, 1, 'Later assistant response', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[9,"none",null,false,null,{"time":"2026-11-04T17:38:12.108748Z"},{"time":"2026-11-04T17:38:12.108748Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET updated_at = now() WHERE (id = 5) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"columns":["uuid"],"rows":[["aa02c6c3-7394-5d96-9d9c-6091be6b2f8f"]],"sql_ref":"selectStatement_b418f3e"},
{"columns":["uuid"],"rows":[["aa02c6c3-7394-5d96-9d9c-6091be6b2f8f"]],"sql_ref":"selectStatement_b418f3e"}
]`,
		},
		"TestAgentInstanceSessionHistoryStore_ListBySessionID_WithMaxTurn": {
			"default": `[
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '92f4a51b-aadf-5ed6-9faa-5f615210ba88', 'Turn Session', 12345, 'a0f870ef-97f5-5beb-a8b4-1d8569a10bf2', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[6,null,{"time":"2026-11-04T17:38:12.143373Z"},{"time":"2026-11-04T17:38:12.143373Z"}]]},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[0]],"sql_ref":"selectAgentInstanceSessions_229d8eb"},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '75f51db0-cd90-5847-954d-ef640e5954a9', 6, TRUE, 1, 'User request 1', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[10,"none",null,false,null,{"time":"2026-11-04T17:38:12.143373Z"},{"time":"2026-11-04T17:38:12.143373Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET last_turn = 1 WHERE (id = 6) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[1]],"sql_ref":"selectAgentInstanceSessions_229d8eb"},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 6) AND (request = FALSE) AND (turn = 1) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[0]]},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 6) AND (request = TRUE) AND (turn = 1) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '530d9c9a-a879-5ff6-b9dc-d61679a8aa29', 6, FALSE, 1, 'Agent response 1', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[11,"none",null,false,null,{"time":"2026-11-04T17:38:12.143373Z"},{"time":"2026-11-04T17:38:12.143373Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"affected":1,"sql_ref":"updateAgentInstanceSessions_692d365"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[1]],"sql_ref":"selectAgentInstanceSessions_229d8eb"},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'a454d6fb-4a1f-5b90-9b56-6247a9a13202', 6, TRUE, 2, 'User request 2', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[12,"none",null,false,null,{"time":"2026-11-04T17:38:12.143373Z"},{"time":"2026-11-04T17:38:12.143373Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET last_turn = 2 WHERE (id = 6) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[2]],"sql_ref":"selectAgentInstanceSessions_229d8eb"},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 6) AND (request = FALSE) AND (turn = 2) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[0]]},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 6) AND (request = TRUE) AND (turn = 2) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'd00f8c02-7e02-54c2-a5cb-435961d0b99c', 6, FALSE, 2, 'Agent response 2', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[13,"none",null,false,null,{"time":"2026-11-04T17:38:12.143373Z"},{"time":"2026-11-04T17:38:12.143373Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"affected":1,"sql_ref":"updateAgentInstanceSessions_692d365"},
{"tx":"commit"},
{"sql":"SELECT \"agent_instance_session_history\".\"id\", \"agent_instance_session_history\".\"uuid\", \"agent_instance_session_history\".\"session_id\", \"agent_instance_session_history\".\"request\", \"agent_instance_session_history\".\"turn\", \"agent_instance_session_history\".\"content\", \"agent_instance_session_history\".\"feedback\", \"agent_instance_session_history\".\"feedback_reason\", \"agent_instance_session_history\".\"is_rewritten\", \"agent_instance_session_history\".\"deleted_at\", \"agent_instance_session_history\".\"created_at\", \"agent_instance_session_history\".\"updated_at\" FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 6) AND (is_rewritten = FALSE) AND (turn <= 1) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL ORDER BY \"turn\" ASC, \"request\" DESC","columns_ref":"agentInstanceSessionHistoriesFields_7477dc6","rows":[
  [10,"75f51db0-cd90-5847-954d-ef640e5954a9",6,true,1,"User request 1","none",null,false,null,{"time":"2026-11-04T17:38:12.143373Z"},{"time":"2026-11-04T17:38:12.143373Z"}],
  [11,"530d9c9a-a879-5ff6-b9dc-d61679a8aa29",6,false,1,"Agent response 1","none",null,false,null,{"time":"2026-11-04T17:38:12.143373Z"},{"time":"2026-11-04T17:38:12.143373Z"}]
]}
]`,
		},
		"TestAgentInstanceSessionHistoryStore_MultipleHistories": {
			"default": `[
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '6b2b5f28-d6da-5389-b918-145ff30b20e0', 'Test Session', 12345, 'd0331d67-de45-57a7-8505-6e6ceea3dc05', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[3,null,{"time":"2026-11-04T17:38:12.064261Z"},{"time":"2026-11-04T17:38:12.064261Z"}]]},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[0]],"sql_ref":"selectAgentInstanceSessions_ca9685d"},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '43a39424-2217-5ab8-b94c-f51f2a3b6fba', 3, TRUE, 1, 'User request 1', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[2,"none",null,false,null,{"time":"2026-11-04T17:38:12.064261Z"},{"time":"2026-11-04T17:38:12.064261Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET last_turn = 1 WHERE (id = 3) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[1]],"sql_ref":"selectAgentInstanceSessions_ca9685d"},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 3) AND (request = FALSE) AND (turn = 1) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[0]]},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 3) AND (request = TRUE) AND (turn = 1) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '80091d81-14e0-54a5-bf39-9f03eb0bd6f2', 3, FALSE, 1, 'Agent response 1', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[3,"none",null,false,null,{"time":"2026-11-04T17:38:12.064261Z"},{"time":"2026-11-04T17:38:12.064261Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"affected":1,"sql_ref":"updateAgentInstanceSessions_0cad3a2"},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[1]],"sql_ref":"selectAgentInstanceSessions_ca9685d"},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '335dd140-f371-5a80-8eb4-243b2c4f51cb', 3, TRUE, 2, 'User request 2', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[4,"none",null,false,null,{"time":"2026-11-04T17:38:12.064261Z"},{"time":"2026-11-04T17:38:12.064261Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET last_turn = 2 WHERE (id = 3) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[2]],"sql_ref":"selectAgentInstanceSessions_ca9685d"},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 3) AND (request = FALSE) AND (turn = 2) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[0]]},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 3) AND (request = TRUE) AND (turn = 2) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2e05d958-0d8e-551f-bf04-4c5d81ba19cf', 3, FALSE, 2, 'Agent response 2', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[5,"none",null,false,null,{"time":"2026-11-04T17:38:12.064261Z"},{"time":"2026-11-04T17:38:12.064261Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"affected":1,"sql_ref":"updateAgentInstanceSessions_0cad3a2"},
{"tx":"commit"},
{"sql":"SELECT \"agent_instance_session_history\".\"id\", \"agent_instance_session_history\".\"uuid\", \"agent_instance_session_history\".\"session_id\", \"agent_instance_session_history\".\"request\", \"agent_instance_session_history\".\"turn\", \"agent_instance_session_history\".\"content\", \"agent_instance_session_history\".\"feedback\", \"agent_instance_session_history\".\"feedback_reason\", \"agent_instance_session_history\".\"is_rewritten\", \"agent_instance_session_history\".\"deleted_at\", \"agent_instance_session_history\".\"created_at\", \"agent_instance_session_history\".\"updated_at\" FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 3) AND (is_rewritten = FALSE) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL ORDER BY \"turn\" ASC, \"request\" DESC","columns_ref":"agentInstanceSessionHistoriesFields_7477dc6","rows":[
  [2,"43a39424-2217-5ab8-b94c-f51f2a3b6fba",3,true,1,"User request 1","none",null,false,null,{"time":"2026-11-04T17:38:12.064261Z"},{"time":"2026-11-04T17:38:12.064261Z"}],
  [3,"80091d81-14e0-54a5-bf39-9f03eb0bd6f2",3,false,1,"Agent response 1","none",null,false,null,{"time":"2026-11-04T17:38:12.064261Z"},{"time":"2026-11-04T17:38:12.064261Z"}],
  [4,"335dd140-f371-5a80-8eb4-243b2c4f51cb",3,true,2,"User request 2","none",null,false,null,{"time":"2026-11-04T17:38:12.064261Z"},{"time":"2026-11-04T17:38:12.064261Z"}],
  [5,"2e05d958-0d8e-551f-bf04-4c5d81ba19cf",3,false,2,"Agent response 2","none",null,false,null,{"time":"2026-11-04T17:38:12.064261Z"},{"time":"2026-11-04T17:38:12.064261Z"}]
]}
]`,
		},
		"TestAgentInstanceSessionHistoryStore_Rewrite": {
			"default": `[
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '200631fc-7383-5f5b-89b4-60686226d9c3', 'Test Session', 12345, '5b494ddb-2664-5778-850e-ecb2111f6d64', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[8,null,{"time":"2026-11-04T17:38:12.217321Z"},{"time":"2026-11-04T17:38:12.217321Z"}]]},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[0]],"sql_ref":"selectAgentInstanceSessions_e8c21d9"},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '75ea1d07-8423-5e80-ba6c-93919ae328ed', 8, TRUE, 1, 'User request', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[17,"none",null,false,null,{"time":"2026-11-04T17:38:12.217321Z"},{"time":"2026-11-04T17:38:12.217321Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET last_turn = 1 WHERE (id = 8) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[1]],"sql_ref":"selectAgentInstanceSessions_e8c21d9"},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 8) AND (request = FALSE) AND (turn = 1) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[0]]},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 8) AND (request = TRUE) AND (turn = 1) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '55237500-9015-5430-a860-e41e57adb2b6', 8, FALSE, 1, 'Original agent response', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[18,"none",null,false,null,{"time":"2026-11-04T17:38:12.217321Z"},{"time":"2026-11-04T17:38:12.217321Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET updated_at = now() WHERE (id = 8) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"SELECT \"agent_instance_session_history\".\"id\", \"agent_instance_session_history\".\"uuid\", \"agent_instance_session_history\".\"session_id\", \"agent_instance_session_history\".\"request\", \"agent_instance_session_history\".\"turn\", \"agent_instance_session_history\".\"content\", \"agent_instance_session_history\".\"feedback\", \"agent_instance_session_history\".\"feedback_reason\", \"agent_instance_session_history\".\"is_rewritten\", \"agent_instance_session_history\".\"deleted_at\", \"agent_instance_session_history\".\"created_at\", \"agent_instance_session_history\".\"updated_at\" FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (uuid = '55237500-9015-5430-a860-e41e57adb2b6') AND (request = FALSE) AND (is_rewritten = FALSE) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL FOR UPDATE","rows":[[18,"55237500-9015-5430-a860-e41e57adb2b6",8,false,1,"Original agent response","none",null,false,null,{"time":"2026-11-04T17:38:12.217321Z"},{"time":"2026-11-04T17:38:12.217321Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_7477dc6"},
{"sql":"UPDATE \"agent_instance_session_histories\" AS \"agent_instance_session_history\" SET \"uuid\" = '55237500-9015-5430-a860-e41e57adb2b6', \"session_id\" = 8, \"request\" = FALSE, \"turn\" = 1, \"content\" = 'Original agent response', \"feedback\" = 'none', \"feedback_reason\" = NULL, \"is_rewritten\" = TRUE, \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE (id = 18) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","affected":1},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'acc9cc7f-a253-547d-b2f5-721830b57f89', 8, FALSE, 1, 'Rewritten agent response', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[19,"none",null,false,null,{"time":"2026-11-04T17:38:12.217321Z"},{"time":"2026-11-04T17:38:12.217321Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"tx":"commit"},
{"sql":"SELECT \"agent_instance_session_history\".\"id\", \"agent_instance_session_history\".\"uuid\", \"agent_instance_session_history\".\"session_id\", \"agent_instance_session_history\".\"request\", \"agent_instance_session_history\".\"turn\", \"agent_instance_session_history\".\"content\", \"agent_instance_session_history\".\"feedback\", \"agent_instance_session_history\".\"feedback_reason\", \"agent_instance_session_history\".\"is_rewritten\", \"agent_instance_session_history\".\"deleted_at\", \"agent_instance_session_history\".\"created_at\", \"agent_instance_session_history\".\"updated_at\" FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (id = 18) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","rows":[[18,"55237500-9015-5430-a860-e41e57adb2b6",8,false,1,"Original agent response","none",null,true,null,{"time":"2026-11-04T17:38:12.217321Z"},{"time":"2026-11-04T17:38:12.222174Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_7477dc6"},
{"sql":"SELECT \"agent_instance_session_history\".\"id\", \"agent_instance_session_history\".\"uuid\", \"agent_instance_session_history\".\"session_id\", \"agent_instance_session_history\".\"request\", \"agent_instance_session_history\".\"turn\", \"agent_instance_session_history\".\"content\", \"agent_instance_session_history\".\"feedback\", \"agent_instance_session_history\".\"feedback_reason\", \"agent_instance_session_history\".\"is_rewritten\", \"agent_instance_session_history\".\"deleted_at\", \"agent_instance_session_history\".\"created_at\", \"agent_instance_session_history\".\"updated_at\" FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (id = 19) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","rows":[[19,"acc9cc7f-a253-547d-b2f5-721830b57f89",8,false,1,"Rewritten agent response","none",null,false,null,{"time":"2026-11-04T17:38:12.217321Z"},{"time":"2026-11-04T17:38:12.217321Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_7477dc6"},
{"sql":"SELECT \"agent_instance_session_history\".\"id\", \"agent_instance_session_history\".\"uuid\", \"agent_instance_session_history\".\"session_id\", \"agent_instance_session_history\".\"request\", \"agent_instance_session_history\".\"turn\", \"agent_instance_session_history\".\"content\", \"agent_instance_session_history\".\"feedback\", \"agent_instance_session_history\".\"feedback_reason\", \"agent_instance_session_history\".\"is_rewritten\", \"agent_instance_session_history\".\"deleted_at\", \"agent_instance_session_history\".\"created_at\", \"agent_instance_session_history\".\"updated_at\" FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (uuid = '55237500-9015-5430-a860-e41e57adb2b6') AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","rows":[[18,"55237500-9015-5430-a860-e41e57adb2b6",8,false,1,"Original agent response","none",null,true,null,{"time":"2026-11-04T17:38:12.217321Z"},{"time":"2026-11-04T17:38:12.222174Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_7477dc6"},
{"sql":"SELECT \"agent_instance_session_history\".\"id\", \"agent_instance_session_history\".\"uuid\", \"agent_instance_session_history\".\"session_id\", \"agent_instance_session_history\".\"request\", \"agent_instance_session_history\".\"turn\", \"agent_instance_session_history\".\"content\", \"agent_instance_session_history\".\"feedback\", \"agent_instance_session_history\".\"feedback_reason\", \"agent_instance_session_history\".\"is_rewritten\", \"agent_instance_session_history\".\"deleted_at\", \"agent_instance_session_history\".\"created_at\", \"agent_instance_session_history\".\"updated_at\" FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (uuid = 'acc9cc7f-a253-547d-b2f5-721830b57f89') AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","rows":[[19,"acc9cc7f-a253-547d-b2f5-721830b57f89",8,false,1,"Rewritten agent response","none",null,false,null,{"time":"2026-11-04T17:38:12.217321Z"},{"time":"2026-11-04T17:38:12.217321Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_7477dc6"},
{"sql":"SELECT \"agent_instance_session_history\".\"id\", \"agent_instance_session_history\".\"uuid\", \"agent_instance_session_history\".\"session_id\", \"agent_instance_session_history\".\"request\", \"agent_instance_session_history\".\"turn\", \"agent_instance_session_history\".\"content\", \"agent_instance_session_history\".\"feedback\", \"agent_instance_session_history\".\"feedback_reason\", \"agent_instance_session_history\".\"is_rewritten\", \"agent_instance_session_history\".\"deleted_at\", \"agent_instance_session_history\".\"created_at\", \"agent_instance_session_history\".\"updated_at\" FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 8) AND (is_rewritten = FALSE) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL ORDER BY \"turn\" ASC, \"request\" DESC","columns_ref":"agentInstanceSessionHistoriesFields_7477dc6","rows":[
  [17,"75ea1d07-8423-5e80-ba6c-93919ae328ed",8,true,1,"User request","none",null,false,null,{"time":"2026-11-04T17:38:12.217321Z"},{"time":"2026-11-04T17:38:12.217321Z"}],
  [19,"acc9cc7f-a253-547d-b2f5-721830b57f89",8,false,1,"Rewritten agent response","none",null,false,null,{"time":"2026-11-04T17:38:12.217321Z"},{"time":"2026-11-04T17:38:12.217321Z"}]
]}
]`,
		},
		"TestAgentInstanceSessionHistoryStore_Rewrite_ErrorCases": {
			"default": `[
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '5bb6b413-886b-58e4-981e-c64e51e19063', 'Test Session', 12345, '8174af82-712e-53d6-be7c-e95e1a1a0070', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[9,null,{"time":"2026-11-04T17:38:12.255738Z"},{"time":"2026-11-04T17:38:12.255738Z"}]]},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[0]],"sql_ref":"selectAgentInstanceSessions_956ae3c"},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '56d79e71-5720-58e7-ba60-9432dd48de95', 9, TRUE, 1, 'User request', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[20,"none",null,false,null,{"time":"2026-11-04T17:38:12.255738Z"},{"time":"2026-11-04T17:38:12.255738Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET last_turn = 1 WHERE (id = 9) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"sql":"SELECT \"agent_instance_session_history\".\"id\", \"agent_instance_session_history\".\"uuid\", \"agent_instance_session_history\".\"session_id\", \"agent_instance_session_history\".\"request\", \"agent_instance_session_history\".\"turn\", \"agent_instance_session_history\".\"content\", \"agent_instance_session_history\".\"feedback\", \"agent_instance_session_history\".\"feedback_reason\", \"agent_instance_session_history\".\"is_rewritten\", \"agent_instance_session_history\".\"deleted_at\", \"agent_instance_session_history\".\"created_at\", \"agent_instance_session_history\".\"updated_at\" FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (uuid = 'non-existent-uuid') AND (request = FALSE) AND (is_rewritten = FALSE) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL FOR UPDATE","columns_ref":"agentInstanceSessionHistoriesFields_7477dc6"},
{"tx":"rollback"},
{"tx":"begin"},
{"sql":"SELECT \"agent_instance_session_history\".\"id\", \"agent_instance_session_history\".\"uuid\", \"agent_instance_session_history\".\"session_id\", \"agent_instance_session_history\".\"request\", \"agent_instance_session_history\".\"turn\", \"agent_instance_session_history\".\"content\", \"agent_instance_session_history\".\"feedback\", \"agent_instance_session_history\".\"feedback_reason\", \"agent_instance_session_history\".\"is_rewritten\", \"agent_instance_session_history\".\"deleted_at\", \"agent_instance_session_history\".\"created_at\", \"agent_instance_session_history\".\"updated_at\" FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (uuid = '56d79e71-5720-58e7-ba60-9432dd48de95') AND (request = FALSE) AND (is_rewritten = FALSE) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL FOR UPDATE","columns_ref":"agentInstanceSessionHistoriesFields_7477dc6"},
{"tx":"rollback"},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[1]],"sql_ref":"selectAgentInstanceSessions_956ae3c"},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 9) AND (request = FALSE) AND (turn = 1) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[0]]},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 9) AND (request = TRUE) AND (turn = 1) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'dfafd424-dc9f-57a0-9c14-554625f4ee0a', 9, FALSE, 1, 'Agent response', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[21,"none",null,false,null,{"time":"2026-11-04T17:38:12.255738Z"},{"time":"2026-11-04T17:38:12.255738Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET updated_at = now() WHERE (id = 9) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[21,"dfafd424-dc9f-57a0-9c14-554625f4ee0a",9,false,1,"Agent response","none",null,false,null,{"time":"2026-11-04T17:38:12.255738Z"},{"time":"2026-11-04T17:38:12.255738Z"}]],"sql_ref":"selectAgentInstanceSessionHistories_fe42055","columns_ref":"agentInstanceSessionHistoriesFields_7477dc6"},
{"sql":"UPDATE \"agent_instance_session_histories\" AS \"agent_instance_session_history\" SET \"uuid\" = 'dfafd424-dc9f-57a0-9c14-554625f4ee0a', \"session_id\" = 9, \"request\" = FALSE, \"turn\" = 1, \"content\" = 'Agent response', \"feedback\" = 'none', \"feedback_reason\" = NULL, \"is_rewritten\" = TRUE, \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE (id = 21) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","affected":1},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '1573d9cd-72d8-55be-9833-6e79ec484cad', 9, FALSE, 1, 'First rewrite', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[22,"none",null,false,null,{"time":"2026-11-04T17:38:12.255738Z"},{"time":"2026-11-04T17:38:12.255738Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"tx":"commit"},
{"tx":"begin"},
{"sql_ref":"selectAgentInstanceSessionHistories_fe42055","columns_ref":"agentInstanceSessionHistoriesFields_7477dc6"},
{"tx":"rollback"},
{"sql":"SELECT \"agent_instance_session_history\".\"id\", \"agent_instance_session_history\".\"uuid\", \"agent_instance_session_history\".\"session_id\", \"agent_instance_session_history\".\"request\", \"agent_instance_session_history\".\"turn\", \"agent_instance_session_history\".\"content\", \"agent_instance_session_history\".\"feedback\", \"agent_instance_session_history\".\"feedback_reason\", \"agent_instance_session_history\".\"is_rewritten\", \"agent_instance_session_history\".\"deleted_at\", \"agent_instance_session_history\".\"created_at\", \"agent_instance_session_history\".\"updated_at\" FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (id = 21) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","rows":[[21,"dfafd424-dc9f-57a0-9c14-554625f4ee0a",9,false,1,"Agent response","none",null,true,null,{"time":"2026-11-04T17:38:12.255738Z"},{"time":"2026-11-04T17:38:12.261603Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_7477dc6"},
{"sql":"SELECT \"agent_instance_session_history\".\"id\", \"agent_instance_session_history\".\"uuid\", \"agent_instance_session_history\".\"session_id\", \"agent_instance_session_history\".\"request\", \"agent_instance_session_history\".\"turn\", \"agent_instance_session_history\".\"content\", \"agent_instance_session_history\".\"feedback\", \"agent_instance_session_history\".\"feedback_reason\", \"agent_instance_session_history\".\"is_rewritten\", \"agent_instance_session_history\".\"deleted_at\", \"agent_instance_session_history\".\"created_at\", \"agent_instance_session_history\".\"updated_at\" FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (id = 0) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns_ref":"agentInstanceSessionHistoriesFields_7477dc6"}
]`,
		},
		"TestAgentInstanceSessionStore_CRUD": {
			"default": `[
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '08794dca-04a1-5a9e-b9b6-dfb6d23f890d', 'Test Session', 12345, '1f0823d7-8672-5082-b2ca-5ce401bbe9be', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[1,null,{"time":"2026-11-04T17:38:11.956357Z"},{"time":"2026-11-04T17:38:11.956357Z"}]]},
{"rows":[[1,"08794dca-04a1-5a9e-b9b6-dfb6d23f890d","Test Session",12345,"1f0823d7-8672-5082-b2ca-5ce401bbe9be","langflow",0,null,{"time":"2026-11-04T17:38:11.956357Z"},{"time":"2026-11-04T17:38:11.956357Z"}]],"sql_ref":"selectAgentInstanceSessions_266280e","columns_ref":"agentInstanceSessionsFields_4fc88cc"},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (uuid = '08794dca-04a1-5a9e-b9b6-dfb6d23f890d') AND \"agent_instance_session\".\"deleted_at\" IS NULL","rows":[[1,"08794dca-04a1-5a9e-b9b6-dfb6d23f890d","Test Session",12345,"1f0823d7-8672-5082-b2ca-5ce401bbe9be","langflow",0,null,{"time":"2026-11-04T17:38:11.956357Z"},{"time":"2026-11-04T17:38:11.956357Z"}]],"columns_ref":"agentInstanceSessionsFields_4fc88cc"},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 12345) AND \"agent_instance_session\".\"deleted_at\" IS NULL ORDER BY \"updated_at\" DESC","rows":[[1,"08794dca-04a1-5a9e-b9b6-dfb6d23f890d","Test Session",12345,"1f0823d7-8672-5082-b2ca-5ce401bbe9be","langflow",0,null,{"time":"2026-11-04T17:38:11.956357Z"},{"time":"2026-11-04T17:38:11.956357Z"}]],"columns_ref":"agentInstanceSessionsFields_4fc88cc"},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET \"uuid\" = '08794dca-04a1-5a9e-b9b6-dfb6d23f890d', \"name\" = 'Updated Session Name', \"instance_id\" = 12345, \"user_uuid\" = '1f0823d7-8672-5082-b2ca-5ce401bbe9be', \"type\" = 'agno', \"last_turn\" = 0, \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE (id = 1) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"rows":[[1,"08794dca-04a1-5a9e-b9b6-dfb6d23f890d","Updated Session Name",12345,"1f0823d7-8672-5082-b2ca-5ce401bbe9be","agno",0,null,{"time":"2026-11-04T17:38:11.956357Z"},{"time":"2026-11-04T17:38:11.958975Z"}]],"sql_ref":"selectAgentInstanceSessions_266280e","columns_ref":"agentInstanceSessionsFields_4fc88cc"},
{"sql":"INSERT INTO \"agent_instance_session_shares\" (\"id\", \"share_uuid\", \"user_uuid\", \"instance_id\", \"session_uuid\", \"max_turn\", \"expires_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2b734462-b012-53f8-aa90-cfdaab1c296d', '1f0823d7-8672-5082-b2ca-5ce401bbe9be', 12345, '08794dca-04a1-5a9e-b9b6-dfb6d23f890d', 0, {{unix}}, DEFAULT, DEFAULT) RETURNING \"id\", \"created_at\", \"updated_at\"","columns":["id","created_at","updated_at"],"rows":[[1,{"time":"2026-11-04T17:38:11.956357Z"},{"time":"2026-11-04T17:38:11.956357Z"}]]},
{"tx":"begin"},
{"sql":"SELECT uuid FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (id = 1) AND \"agent_instance_session\".\"deleted_at\" IS NULL","columns":["uuid"],"rows":[["08794dca-04a1-5a9e-b9b6-dfb6d23f890d"]]},
{"sql":"DELETE FROM \"agent_instance_session_shares\" AS \"agent_instance_session_share\" WHERE (session_uuid = '08794dca-04a1-5a9e-b9b6-dfb6d23f890d')","affected":1},
{"sql":"UPDATE \"agent_instance_session_histories\" AS \"agent_instance_session_history\" SET \"deleted_at\" = '{{timestamp}}' WHERE (session_id = 1) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","affected":0},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET \"deleted_at\" = '{{timestamp}}' WHERE (id = 1) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"sql_ref":"selectAgentInstanceSessions_266280e","columns_ref":"agentInstanceSessionsFields_4fc88cc"},
{"sql":"SELECT \"agent_instance_session_share\".\"id\", \"agent_instance_session_share\".\"share_uuid\", \"agent_instance_session_share\".\"user_uuid\", \"agent_instance_session_share\".\"instance_id\", \"agent_instance_session_share\".\"session_uuid\", \"agent_instance_session_share\".\"max_turn\", \"agent_instance_session_share\".\"expires_at\", \"agent_instance_session_share\".\"created_at\", \"agent_instance_session_share\".\"updated_at\" FROM \"agent_instance_session_shares\" AS \"agent_instance_session_share\" WHERE (share_uuid = '2b734462-b012-53f8-aa90-cfdaab1c296d')","columns":["id","share_uuid","user_uuid","instance_id","session_uuid","max_turn","expires_at","created_at","updated_at"]}
]`,
		},
		"TestAgentInstanceSessionStore_DeleteWithHistory": {
			"default": `[
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '72818f3b-0165-5f67-88d0-256b2e7bbcc4', 'Test Session', 12345, '6d901239-4b63-5077-b716-bd82124e346e', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[7,null,{"time":"2026-11-04T17:38:12.180575Z"},{"time":"2026-11-04T17:38:12.180575Z"}]]},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[0]],"sql_ref":"selectAgentInstanceSessions_7c4a8f3"},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'c8c25669-a590-5f66-929e-81482c24a412', 7, TRUE, 1, 'User request 1', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[14,"none",null,false,null,{"time":"2026-11-04T17:38:12.180575Z"},{"time":"2026-11-04T17:38:12.180575Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET last_turn = 1 WHERE (id = 7) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[1]],"sql_ref":"selectAgentInstanceSessions_7c4a8f3"},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 7) AND (request = FALSE) AND (turn = 1) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[0]]},
{"sql":"SELECT count(*) FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 7) AND (request = TRUE) AND (turn = 1) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '8ac7b5ed-85d1-5ef2-b27c-2f5883b8a736', 7, FALSE, 1, 'Agent response 1', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[15,"none",null,false,null,{"time":"2026-11-04T17:38:12.180575Z"},{"time":"2026-11-04T17:38:12.180575Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET updated_at = now() WHERE (id = 7) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"tx":"begin"},
{"columns":["last_turn"],"rows":[[1]],"sql_ref":"selectAgentInstanceSessions_7c4a8f3"},
{"sql":"INSERT INTO \"agent_instance_session_histories\" (\"id\", \"uuid\", \"session_id\", \"request\", \"turn\", \"content\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '77c9aa50-e3c0-5ba6-9b9f-3f11cfda5eb9', 7, TRUE, 2, 'User request 2', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"feedback\", \"feedback_reason\", \"is_rewritten\", \"deleted_at\", \"created_at\", \"updated_at\"","rows":[[16,"none",null,false,null,{"time":"2026-11-04T17:38:12.180575Z"},{"time":"2026-11-04T17:38:12.180575Z"}]],"columns_ref":"agentInstanceSessionHistoriesFields_6c29212"},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET last_turn = 2 WHERE (id = 7) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"sql_ref":"selectAgentInstanceSessionHistories_499d485","columns_ref":"agentInstanceSessionHistoriesFields_7477dc6","rows":[
  [14,"c8c25669-a590-5f66-929e-81482c24a412",7,true,1,"User request 1","none",null,false,null,{"time":"2026-11-04T17:38:12.180575Z"},{"time":"2026-11-04T17:38:12.180575Z"}],
  [15,"8ac7b5ed-85d1-5ef2-b27c-2f5883b8a736",7,false,1,"Agent response 1","none",null,false,null,{"time":"2026-11-04T17:38:12.180575Z"},{"time":"2026-11-04T17:38:12.180575Z"}],
  [16,"77c9aa50-e3c0-5ba6-9b9f-3f11cfda5eb9",7,true,2,"User request 2","none",null,false,null,{"time":"2026-11-04T17:38:12.180575Z"},{"time":"2026-11-04T17:38:12.180575Z"}]
]},
{"tx":"begin"},
{"sql":"SELECT uuid FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (id = 7) AND \"agent_instance_session\".\"deleted_at\" IS NULL","columns":["uuid"],"rows":[["72818f3b-0165-5f67-88d0-256b2e7bbcc4"]]},
{"sql":"DELETE FROM \"agent_instance_session_shares\" AS \"agent_instance_session_share\" WHERE (session_uuid = '72818f3b-0165-5f67-88d0-256b2e7bbcc4')","affected":0},
{"sql":"UPDATE \"agent_instance_session_histories\" AS \"agent_instance_session_history\" SET \"deleted_at\" = '{{timestamp}}' WHERE (session_id = 7) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","affected":3},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET \"deleted_at\" = '{{timestamp}}' WHERE (id = 7) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":1},
{"tx":"commit"},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (id = 7) AND \"agent_instance_session\".\"deleted_at\" IS NULL","columns_ref":"agentInstanceSessionsFields_4fc88cc"},
{"sql_ref":"selectAgentInstanceSessionHistories_499d485","columns_ref":"agentInstanceSessionHistoriesFields_7477dc6"}
]`,
		},
		"TestAgentInstanceSessionStore_ErrorCases": {
			"default": `[
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (id = 999999) AND \"agent_instance_session\".\"deleted_at\" IS NULL","columns_ref":"agentInstanceSessionsFields_4fc88cc"},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (uuid = 'non-existent-uuid') AND \"agent_instance_session\".\"deleted_at\" IS NULL","columns_ref":"agentInstanceSessionsFields_4fc88cc"},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET \"uuid\" = '08b9bd68-4ae4-507c-a353-9b898404c8c0', \"name\" = 'Non-existent', \"instance_id\" = 12345, \"user_uuid\" = '71f037db-707b-517f-86b1-ef9ee19fb379', \"type\" = 'langflow', \"last_turn\" = 0, \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE (id = 999999) AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":0},
{"tx":"begin"},
{"sql":"SELECT uuid FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (id = 999999) AND \"agent_instance_session\".\"deleted_at\" IS NULL","columns":["uuid"]},
{"tx":"rollback"}
]`,
		},
		"TestAgentInstanceSessionHistoryStore_ErrorCases": {
			"default": `[
{"sql":"SELECT \"agent_instance_session_history\".\"id\", \"agent_instance_session_history\".\"uuid\", \"agent_instance_session_history\".\"session_id\", \"agent_instance_session_history\".\"request\", \"agent_instance_session_history\".\"turn\", \"agent_instance_session_history\".\"content\", \"agent_instance_session_history\".\"feedback\", \"agent_instance_session_history\".\"feedback_reason\", \"agent_instance_session_history\".\"is_rewritten\", \"agent_instance_session_history\".\"deleted_at\", \"agent_instance_session_history\".\"created_at\", \"agent_instance_session_history\".\"updated_at\" FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (id = 999999) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","columns_ref":"agentInstanceSessionHistoriesFields_7477dc6"},
{"sql":"SELECT \"agent_instance_session_history\".\"id\", \"agent_instance_session_history\".\"uuid\", \"agent_instance_session_history\".\"session_id\", \"agent_instance_session_history\".\"request\", \"agent_instance_session_history\".\"turn\", \"agent_instance_session_history\".\"content\", \"agent_instance_session_history\".\"feedback\", \"agent_instance_session_history\".\"feedback_reason\", \"agent_instance_session_history\".\"is_rewritten\", \"agent_instance_session_history\".\"deleted_at\", \"agent_instance_session_history\".\"created_at\", \"agent_instance_session_history\".\"updated_at\" FROM \"agent_instance_session_histories\" AS \"agent_instance_session_history\" WHERE (session_id = 999999) AND (is_rewritten = FALSE) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL ORDER BY \"turn\" ASC, \"request\" DESC","columns_ref":"agentInstanceSessionHistoriesFields_7477dc6"},
{"sql":"UPDATE \"agent_instance_session_histories\" AS \"agent_instance_session_history\" SET \"uuid\" = '', \"session_id\" = 12345, \"request\" = TRUE, \"turn\" = 0, \"content\" = 'Non-existent', \"feedback\" = '', \"feedback_reason\" = NULL, \"is_rewritten\" = FALSE, \"deleted_at\" = NULL, \"updated_at\" = '{{timestamp}}' WHERE (id = 999999) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","affected":0},
{"sql":"UPDATE \"agent_instance_session_histories\" AS \"agent_instance_session_history\" SET \"deleted_at\" = '{{timestamp}}' WHERE (id = 999999) AND \"agent_instance_session_history\".\"deleted_at\" IS NULL","affected":0}
]`,
		},
		"TestAgentInstanceSessionStoreListIncludesAnotherInstance": {
			"default": `[
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'a7177b78-2867-594d-bd6d-fb697f5a0525', 'matching first', 135791, '7ec16d95-15bd-550b-be22-80992fb9f7ce', 'code', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[1,null,{"time":"2026-11-04T17:18:38.703473Z"},{"time":"2026-11-04T17:18:38.703473Z"}]]},
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'b9dcbca3-bba1-58b5-aac0-89107e260232', 'matching second', 135792, '7ec16d95-15bd-550b-be22-80992fb9f7ce', 'code', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[2,null,{"time":"2026-11-04T17:18:38.703473Z"},{"time":"2026-11-04T17:18:38.703473Z"}]]},
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'c79904b7-3d1b-5b66-a848-1abe7d7513e5', 'other', 135792, '7ec16d95-15bd-550b-be22-80992fb9f7ce', 'code', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[3,null,{"time":"2026-11-04T17:18:38.703473Z"},{"time":"2026-11-04T17:18:38.703473Z"}]]},
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '4405b2cb-7213-5bc5-9ca5-eec6d8ce0e1d', 'matching private', 135792, '862acab7-5165-5864-a905-0cea40dea89e', 'code', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[4,null,{"time":"2026-11-04T17:18:38.703473Z"},{"time":"2026-11-04T17:18:38.703473Z"}]]},
{"sql":"UPDATE \"agent_instance_sessions\" AS \"agent_instance_session\" SET updated_at = '2025-01-01 00:00:00+00:00' WHERE (user_uuid = '7ec16d95-15bd-550b-be22-80992fb9f7ce') AND \"agent_instance_session\".\"deleted_at\" IS NULL","affected":3},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectAgentInstanceSessions_dfa14ea"},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id IN (135791, 135792)) AND (user_uuid = '7ec16d95-15bd-550b-be22-80992fb9f7ce') AND (LOWER(name) LIKE LOWER('%matching%')) AND \"agent_instance_session\".\"deleted_at\" IS NULL ORDER BY \"updated_at\" DESC, \"id\" DESC LIMIT 1","rows":[[2,"b9dcbca3-bba1-58b5-aac0-89107e260232","matching second",135792,"7ec16d95-15bd-550b-be22-80992fb9f7ce","code",0,null,{"time":"2026-11-04T17:18:38.703473Z"},{"time":"2025-01-01T00:00:00Z"}]],"columns_ref":"agentInstanceSessionsFields_4fc88cc"},
{"columns":["count"],"rows":[[2]],"sql_ref":"selectAgentInstanceSessions_dfa14ea"},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id IN (135791, 135792)) AND (user_uuid = '7ec16d95-15bd-550b-be22-80992fb9f7ce') AND (LOWER(name) LIKE LOWER('%matching%')) AND \"agent_instance_session\".\"deleted_at\" IS NULL ORDER BY \"updated_at\" DESC, \"id\" DESC LIMIT 1 OFFSET 1","rows":[[1,"a7177b78-2867-594d-bd6d-fb697f5a0525","matching first",135791,"7ec16d95-15bd-550b-be22-80992fb9f7ce","code",0,null,{"time":"2026-11-04T17:18:38.703473Z"},{"time":"2025-01-01T00:00:00Z"}]],"columns_ref":"agentInstanceSessionsFields_4fc88cc"}
]`,
		},
		"TestAgentInstanceSessionStore_EmptyFields": {
			"default": `[
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '1b24e1dc-fb08-52e4-8895-411eea75c3f3', DEFAULT, 12345, '82220adc-091a-549d-815e-5887dd53d8f9', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"name\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","name","deleted_at","created_at","updated_at"],"rows":[[8,null,null,{"time":"2026-11-04T17:18:38.80996Z"},{"time":"2026-11-04T17:18:38.80996Z"}]]},
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '7a5e8931-6459-5c58-bbad-0a70d44407f1', DEFAULT, 12346, '333573d7-03d2-5815-848d-2e0afc6962ad', 'agno', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"name\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","name","deleted_at","created_at","updated_at"],"rows":[[9,null,null,{"time":"2026-11-04T17:18:38.80996Z"},{"time":"2026-11-04T17:18:38.80996Z"}]]}
]`,
		},
		"TestAgentInstanceSessionStore_ListByInstanceID_MultipleSessions": {
			"default": `[
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '3c32f355-8228-5adb-baf8-a81e0a9a8ef2', 'Session 1', 99999, 'fe534802-5ca8-5e62-8f1b-f1c2f660eed4', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[5,null,{"time":"2026-11-04T17:18:38.74297Z"},{"time":"2026-11-04T17:18:38.74297Z"}]]},
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '5300035b-751e-5bd4-ba32-a94ce1ee90aa', 'Session 2', 99999, 'c0ab6ed7-6c44-5da4-9a2e-84c5c39467ed', 'agno', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[6,null,{"time":"2026-11-04T17:18:38.74297Z"},{"time":"2026-11-04T17:18:38.74297Z"}]]},
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2f5319a0-3348-533e-afe4-3cfc9567d58e', 'Session 3', 99999, 'ed14a767-7c58-5504-8a92-83e41d55a91d', 'code', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[7,null,{"time":"2026-11-04T17:18:38.74297Z"},{"time":"2026-11-04T17:18:38.74297Z"}]]},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 99999) AND \"agent_instance_session\".\"deleted_at\" IS NULL ORDER BY \"updated_at\" DESC","columns_ref":"agentInstanceSessionsFields_4fc88cc","rows":[
  [5,"3c32f355-8228-5adb-baf8-a81e0a9a8ef2","Session 1",99999,"fe534802-5ca8-5e62-8f1b-f1c2f660eed4","langflow",0,null,{"time":"2026-11-04T17:18:38.74297Z"},{"time":"2026-11-04T17:18:38.74297Z"}],
  [6,"5300035b-751e-5bd4-ba32-a94ce1ee90aa","Session 2",99999,"c0ab6ed7-6c44-5da4-9a2e-84c5c39467ed","agno",0,null,{"time":"2026-11-04T17:18:38.74297Z"},{"time":"2026-11-04T17:18:38.74297Z"}],
  [7,"2f5319a0-3348-533e-afe4-3cfc9567d58e","Session 3",99999,"ed14a767-7c58-5504-8a92-83e41d55a91d","code",0,null,{"time":"2026-11-04T17:18:38.74297Z"},{"time":"2026-11-04T17:18:38.74297Z"}]
]},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 999999) AND \"agent_instance_session\".\"deleted_at\" IS NULL ORDER BY \"updated_at\" DESC","columns_ref":"agentInstanceSessionsFields_4fc88cc"}
]`,
		},
		"TestAgentInstanceSessionStore_List_Ordering": {
			"default": `[
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '9b103951-ccdd-5001-9ec1-cf69d9047c4d', 'Session 1', 33333, 'a7737090-73b3-5c42-8279-132b26da080d', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[22,null,{"time":"2026-11-04T17:18:38.965354Z"},{"time":"2026-11-04T17:18:38.965354Z"}]]},
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'b7377fcc-1e3f-5175-a330-f2bfeaef131f', 'Session 2', 33333, '2d4e759b-0c49-56af-955d-5b722e69b809', 'agno', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[23,null,{"time":"2026-11-04T17:18:38.965354Z"},{"time":"2026-11-04T17:18:38.965354Z"}]]},
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '5ffc8baf-3474-5d50-8eb2-900988cb7495', 'Session 3', 33333, 'd51b6f08-d5e8-5c85-a88a-9d57470ff3ca', 'code', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[24,null,{"time":"2026-11-04T17:18:38.965354Z"},{"time":"2026-11-04T17:18:38.965354Z"}]]},
{"sql":"SELECT count(*) FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 33333) AND \"agent_instance_session\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[3]]},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 33333) AND \"agent_instance_session\".\"deleted_at\" IS NULL ORDER BY \"updated_at\" DESC, \"id\" DESC LIMIT 10","columns_ref":"agentInstanceSessionsFields_4fc88cc","rows":[
  [24,"5ffc8baf-3474-5d50-8eb2-900988cb7495","Session 3",33333,"d51b6f08-d5e8-5c85-a88a-9d57470ff3ca","code",0,null,{"time":"2026-11-04T17:18:38.965354Z"},{"time":"2026-11-04T17:18:38.965354Z"}],
  [23,"b7377fcc-1e3f-5175-a330-f2bfeaef131f","Session 2",33333,"2d4e759b-0c49-56af-955d-5b722e69b809","agno",0,null,{"time":"2026-11-04T17:18:38.965354Z"},{"time":"2026-11-04T17:18:38.965354Z"}],
  [22,"9b103951-ccdd-5001-9ec1-cf69d9047c4d","Session 1",33333,"a7737090-73b3-5c42-8279-132b26da080d","langflow",0,null,{"time":"2026-11-04T17:18:38.965354Z"},{"time":"2026-11-04T17:18:38.965354Z"}]
]}
]`,
		},
		"TestAgentInstanceSessionStore_List_WithDifferentInstances": {
			"default": `[
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'c89c7f28-6974-5f34-8ddc-ebbd309afcd2', 'Session 1', 11111, '65a11e17-17dc-5a65-a0c5-14818cf9b571', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[19,null,{"time":"2026-11-04T17:18:38.930376Z"},{"time":"2026-11-04T17:18:38.930376Z"}]]},
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '6ba1865a-fb29-5a38-84b2-abf0d3225f97', 'Session 2', 11111, '8c7c80d4-63ce-54bb-843d-82287ad241d3', 'agno', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[20,null,{"time":"2026-11-04T17:18:38.930376Z"},{"time":"2026-11-04T17:18:38.930376Z"}]]},
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'a4840ce0-3845-5198-b5d6-b65d7c709e15', 'Session 3', 22222, 'c4af2f87-675e-5aae-ac73-010945e3c971', 'code', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[21,null,{"time":"2026-11-04T17:18:38.930376Z"},{"time":"2026-11-04T17:18:38.930376Z"}]]},
{"sql":"SELECT count(*) FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 11111) AND \"agent_instance_session\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[2]]},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 11111) AND \"agent_instance_session\".\"deleted_at\" IS NULL ORDER BY \"updated_at\" DESC, \"id\" DESC LIMIT 10","columns_ref":"agentInstanceSessionsFields_4fc88cc","rows":[
  [20,"6ba1865a-fb29-5a38-84b2-abf0d3225f97","Session 2",11111,"8c7c80d4-63ce-54bb-843d-82287ad241d3","agno",0,null,{"time":"2026-11-04T17:18:38.930376Z"},{"time":"2026-11-04T17:18:38.930376Z"}],
  [19,"c89c7f28-6974-5f34-8ddc-ebbd309afcd2","Session 1",11111,"65a11e17-17dc-5a65-a0c5-14818cf9b571","langflow",0,null,{"time":"2026-11-04T17:18:38.930376Z"},{"time":"2026-11-04T17:18:38.930376Z"}]
]},
{"sql":"SELECT count(*) FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 22222) AND \"agent_instance_session\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 22222) AND \"agent_instance_session\".\"deleted_at\" IS NULL ORDER BY \"updated_at\" DESC, \"id\" DESC LIMIT 10","rows":[[21,"a4840ce0-3845-5198-b5d6-b65d7c709e15","Session 3",22222,"c4af2f87-675e-5aae-ac73-010945e3c971","code",0,null,{"time":"2026-11-04T17:18:38.930376Z"},{"time":"2026-11-04T17:18:38.930376Z"}]],"columns_ref":"agentInstanceSessionsFields_4fc88cc"},
{"sql":"SELECT count(*) FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 99999) AND \"agent_instance_session\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[0]]},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 99999) AND \"agent_instance_session\".\"deleted_at\" IS NULL ORDER BY \"updated_at\" DESC, \"id\" DESC LIMIT 10","columns_ref":"agentInstanceSessionsFields_4fc88cc"}
]`,
		},
		"TestAgentInstanceSessionStore_List_WithPagination": {
			"default": `[
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '457c70d0-c608-594c-83f8-34270c2a425b', 'Session 1', 77777, 'f5accd9d-05da-5505-8796-fc51b3a79b2d', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[10,null,{"time":"2026-11-04T17:18:38.845614Z"},{"time":"2026-11-04T17:18:38.845614Z"}]]},
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '9d2ca9b7-b946-5b5c-9e0b-84b6c80d6b61', 'Session 2', 77777, '83760746-677f-5cbe-9ff2-9fa266bd3684', 'agno', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[11,null,{"time":"2026-11-04T17:18:38.845614Z"},{"time":"2026-11-04T17:18:38.845614Z"}]]},
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '7f42a059-c286-5dda-988d-c932da7fa7a9', 'Session 3', 77777, '40327392-16b7-5bcc-9e13-c6e2a8e8d429', 'code', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[12,null,{"time":"2026-11-04T17:18:38.845614Z"},{"time":"2026-11-04T17:18:38.845614Z"}]]},
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '723dcc9e-2007-5212-9a7a-a72715c579ea', 'Session 4', 77777, '72251178-34c3-51f7-b491-17d8e07d4020', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[13,null,{"time":"2026-11-04T17:18:38.845614Z"},{"time":"2026-11-04T17:18:38.845614Z"}]]},
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '2eef5787-eb98-5274-a51c-913a745ac0b1', 'Session 5', 77777, 'c4ea4833-d063-589e-bf64-7fa5a8cdb1ee', 'agno', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[14,null,{"time":"2026-11-04T17:18:38.845614Z"},{"time":"2026-11-04T17:18:38.845614Z"}]]},
{"columns":["count"],"rows":[[5]],"sql_ref":"selectAgentInstanceSessions_52a0596"},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 77777) AND \"agent_instance_session\".\"deleted_at\" IS NULL ORDER BY \"updated_at\" DESC, \"id\" DESC LIMIT 2","columns_ref":"agentInstanceSessionsFields_4fc88cc","rows":[
  [14,"2eef5787-eb98-5274-a51c-913a745ac0b1","Session 5",77777,"c4ea4833-d063-589e-bf64-7fa5a8cdb1ee","agno",0,null,{"time":"2026-11-04T17:18:38.845614Z"},{"time":"2026-11-04T17:18:38.845614Z"}],
  [13,"723dcc9e-2007-5212-9a7a-a72715c579ea","Session 4",77777,"72251178-34c3-51f7-b491-17d8e07d4020","langflow",0,null,{"time":"2026-11-04T17:18:38.845614Z"},{"time":"2026-11-04T17:18:38.845614Z"}]
]},
{"columns":["count"],"rows":[[5]],"sql_ref":"selectAgentInstanceSessions_52a0596"},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 77777) AND \"agent_instance_session\".\"deleted_at\" IS NULL ORDER BY \"updated_at\" DESC, \"id\" DESC LIMIT 2 OFFSET 2","columns_ref":"agentInstanceSessionsFields_4fc88cc","rows":[
  [12,"7f42a059-c286-5dda-988d-c932da7fa7a9","Session 3",77777,"40327392-16b7-5bcc-9e13-c6e2a8e8d429","code",0,null,{"time":"2026-11-04T17:18:38.845614Z"},{"time":"2026-11-04T17:18:38.845614Z"}],
  [11,"9d2ca9b7-b946-5b5c-9e0b-84b6c80d6b61","Session 2",77777,"83760746-677f-5cbe-9ff2-9fa266bd3684","agno",0,null,{"time":"2026-11-04T17:18:38.845614Z"},{"time":"2026-11-04T17:18:38.845614Z"}]
]},
{"columns":["count"],"rows":[[5]],"sql_ref":"selectAgentInstanceSessions_52a0596"},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 77777) AND \"agent_instance_session\".\"deleted_at\" IS NULL ORDER BY \"updated_at\" DESC, \"id\" DESC LIMIT 2 OFFSET 4","rows":[[10,"457c70d0-c608-594c-83f8-34270c2a425b","Session 1",77777,"f5accd9d-05da-5505-8796-fc51b3a79b2d","langflow",0,null,{"time":"2026-11-04T17:18:38.845614Z"},{"time":"2026-11-04T17:18:38.845614Z"}]],"columns_ref":"agentInstanceSessionsFields_4fc88cc"},
{"columns":["count"],"rows":[[5]],"sql_ref":"selectAgentInstanceSessions_52a0596"},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 77777) AND \"agent_instance_session\".\"deleted_at\" IS NULL ORDER BY \"updated_at\" DESC, \"id\" DESC LIMIT 2 OFFSET 6","columns_ref":"agentInstanceSessionsFields_4fc88cc"},
{"columns":["count"],"rows":[[5]],"sql_ref":"selectAgentInstanceSessions_52a0596"},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 77777) AND \"agent_instance_session\".\"deleted_at\" IS NULL ORDER BY \"updated_at\" DESC, \"id\" DESC LIMIT 10","columns_ref":"agentInstanceSessionsFields_4fc88cc","rows":[
  [14,"2eef5787-eb98-5274-a51c-913a745ac0b1","Session 5",77777,"c4ea4833-d063-589e-bf64-7fa5a8cdb1ee","agno",0,null,{"time":"2026-11-04T17:18:38.845614Z"},{"time":"2026-11-04T17:18:38.845614Z"}],
  [13,"723dcc9e-2007-5212-9a7a-a72715c579ea","Session 4",77777,"72251178-34c3-51f7-b491-17d8e07d4020","langflow",0,null,{"time":"2026-11-04T17:18:38.845614Z"},{"time":"2026-11-04T17:18:38.845614Z"}],
  [12,"7f42a059-c286-5dda-988d-c932da7fa7a9","Session 3",77777,"40327392-16b7-5bcc-9e13-c6e2a8e8d429","code",0,null,{"time":"2026-11-04T17:18:38.845614Z"},{"time":"2026-11-04T17:18:38.845614Z"}],
  [11,"9d2ca9b7-b946-5b5c-9e0b-84b6c80d6b61","Session 2",77777,"83760746-677f-5cbe-9ff2-9fa266bd3684","agno",0,null,{"time":"2026-11-04T17:18:38.845614Z"},{"time":"2026-11-04T17:18:38.845614Z"}],
  [10,"457c70d0-c608-594c-83f8-34270c2a425b","Session 1",77777,"f5accd9d-05da-5505-8796-fc51b3a79b2d","langflow",0,null,{"time":"2026-11-04T17:18:38.845614Z"},{"time":"2026-11-04T17:18:38.845614Z"}]
]},
{"sql":"SELECT count(*) FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE \"agent_instance_session\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[5]]},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE \"agent_instance_session\".\"deleted_at\" IS NULL ORDER BY \"updated_at\" DESC, \"id\" DESC LIMIT 10","columns_ref":"agentInstanceSessionsFields_4fc88cc","rows":[
  [14,"2eef5787-eb98-5274-a51c-913a745ac0b1","Session 5",77777,"c4ea4833-d063-589e-bf64-7fa5a8cdb1ee","agno",0,null,{"time":"2026-11-04T17:18:38.845614Z"},{"time":"2026-11-04T17:18:38.845614Z"}],
  [13,"723dcc9e-2007-5212-9a7a-a72715c579ea","Session 4",77777,"72251178-34c3-51f7-b491-17d8e07d4020","langflow",0,null,{"time":"2026-11-04T17:18:38.845614Z"},{"time":"2026-11-04T17:18:38.845614Z"}],
  [12,"7f42a059-c286-5dda-988d-c932da7fa7a9","Session 3",77777,"40327392-16b7-5bcc-9e13-c6e2a8e8d429","code",0,null,{"time":"2026-11-04T17:18:38.845614Z"},{"time":"2026-11-04T17:18:38.845614Z"}],
  [11,"9d2ca9b7-b946-5b5c-9e0b-84b6c80d6b61","Session 2",77777,"83760746-677f-5cbe-9ff2-9fa266bd3684","agno",0,null,{"time":"2026-11-04T17:18:38.845614Z"},{"time":"2026-11-04T17:18:38.845614Z"}],
  [10,"457c70d0-c608-594c-83f8-34270c2a425b","Session 1",77777,"f5accd9d-05da-5505-8796-fc51b3a79b2d","langflow",0,null,{"time":"2026-11-04T17:18:38.845614Z"},{"time":"2026-11-04T17:18:38.845614Z"}]
]}
]`,
		},
		"TestAgentInstanceSessionStore_List_WithSearch": {
			"default": `[
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '649d9117-f2ff-562c-bf39-d1202281d0c9', 'Test Session', 44444, '1ed361b4-b03f-5afd-8e34-9f39bec587c1', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[15,null,{"time":"2026-11-04T17:18:38.888343Z"},{"time":"2026-11-04T17:18:38.888343Z"}]]},
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '3789558a-9802-56af-b544-7b71c4a96ae3', 'Another Test', 44444, 'b23f0ba3-53f4-5e4a-99a8-c07ad403d31f', 'agno', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[16,null,{"time":"2026-11-04T17:18:38.888343Z"},{"time":"2026-11-04T17:18:38.888343Z"}]]},
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'd967e2cd-1f37-574d-99cc-b3e3802e74fb', 'Production Session', 44444, '6ad65873-1658-5682-951a-dab3a1d78398', 'code', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[17,null,{"time":"2026-11-04T17:18:38.888343Z"},{"time":"2026-11-04T17:18:38.888343Z"}]]},
{"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'd68aecef-30b4-5c77-80bf-16a599d8076b', 'Testing Environment', 44444, '8ddfac95-0cfa-5d22-952d-9a7173f319c3', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\"","columns":["id","deleted_at","created_at","updated_at"],"rows":[[18,null,{"time":"2026-11-04T17:18:38.888343Z"},{"time":"2026-11-04T17:18:38.888343Z"}]]},
{"sql":"SELECT count(*) FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 44444) AND (LOWER(name) LIKE LOWER('%Test%')) AND \"agent_instance_session\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[3]]},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 44444) AND (LOWER(name) LIKE LOWER('%Test%')) AND \"agent_instance_session\".\"deleted_at\" IS NULL ORDER BY \"updated_at\" DESC, \"id\" DESC LIMIT 10","columns_ref":"agentInstanceSessionsFields_4fc88cc","rows":[
  [18,"d68aecef-30b4-5c77-80bf-16a599d8076b","Testing Environment",44444,"8ddfac95-0cfa-5d22-952d-9a7173f319c3","langflow",0,null,{"time":"2026-11-04T17:18:38.888343Z"},{"time":"2026-11-04T17:18:38.888343Z"}],
  [16,"3789558a-9802-56af-b544-7b71c4a96ae3","Another Test",44444,"b23f0ba3-53f4-5e4a-99a8-c07ad403d31f","agno",0,null,{"time":"2026-11-04T17:18:38.888343Z"},{"time":"2026-11-04T17:18:38.888343Z"}],
  [15,"649d9117-f2ff-562c-bf39-d1202281d0c9","Test Session",44444,"1ed361b4-b03f-5afd-8e34-9f39bec587c1","langflow",0,null,{"time":"2026-11-04T17:18:38.888343Z"},{"time":"2026-11-04T17:18:38.888343Z"}]
]},
{"sql":"SELECT count(*) FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 44444) AND (LOWER(name) LIKE LOWER('%test%')) AND \"agent_instance_session\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[3]]},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 44444) AND (LOWER(name) LIKE LOWER('%test%')) AND \"agent_instance_session\".\"deleted_at\" IS NULL ORDER BY \"updated_at\" DESC, \"id\" DESC LIMIT 10","columns_ref":"agentInstanceSessionsFields_4fc88cc","rows":[
  [18,"d68aecef-30b4-5c77-80bf-16a599d8076b","Testing Environment",44444,"8ddfac95-0cfa-5d22-952d-9a7173f319c3","langflow",0,null,{"time":"2026-11-04T17:18:38.888343Z"},{"time":"2026-11-04T17:18:38.888343Z"}],
  [16,"3789558a-9802-56af-b544-7b71c4a96ae3","Another Test",44444,"b23f0ba3-53f4-5e4a-99a8-c07ad403d31f","agno",0,null,{"time":"2026-11-04T17:18:38.888343Z"},{"time":"2026-11-04T17:18:38.888343Z"}],
  [15,"649d9117-f2ff-562c-bf39-d1202281d0c9","Test Session",44444,"1ed361b4-b03f-5afd-8e34-9f39bec587c1","langflow",0,null,{"time":"2026-11-04T17:18:38.888343Z"},{"time":"2026-11-04T17:18:38.888343Z"}]
]},
{"sql":"SELECT count(*) FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 44444) AND (LOWER(name) LIKE LOWER('%Production%')) AND \"agent_instance_session\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[1]]},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 44444) AND (LOWER(name) LIKE LOWER('%Production%')) AND \"agent_instance_session\".\"deleted_at\" IS NULL ORDER BY \"updated_at\" DESC, \"id\" DESC LIMIT 10","rows":[[17,"d967e2cd-1f37-574d-99cc-b3e3802e74fb","Production Session",44444,"6ad65873-1658-5682-951a-dab3a1d78398","code",0,null,{"time":"2026-11-04T17:18:38.888343Z"},{"time":"2026-11-04T17:18:38.888343Z"}]],"columns_ref":"agentInstanceSessionsFields_4fc88cc"},
{"sql":"SELECT count(*) FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 44444) AND (LOWER(name) LIKE LOWER('%NonExistent%')) AND \"agent_instance_session\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[0]]},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 44444) AND (LOWER(name) LIKE LOWER('%NonExistent%')) AND \"agent_instance_session\".\"deleted_at\" IS NULL ORDER BY \"updated_at\" DESC, \"id\" DESC LIMIT 10","columns_ref":"agentInstanceSessionsFields_4fc88cc"},
{"sql":"SELECT count(*) FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 44444) AND \"agent_instance_session\".\"deleted_at\" IS NULL","columns":["count"],"rows":[[4]]},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 44444) AND \"agent_instance_session\".\"deleted_at\" IS NULL ORDER BY \"updated_at\" DESC, \"id\" DESC LIMIT 10","columns_ref":"agentInstanceSessionsFields_4fc88cc","rows":[
  [18,"d68aecef-30b4-5c77-80bf-16a599d8076b","Testing Environment",44444,"8ddfac95-0cfa-5d22-952d-9a7173f319c3","langflow",0,null,{"time":"2026-11-04T17:18:38.888343Z"},{"time":"2026-11-04T17:18:38.888343Z"}],
  [17,"d967e2cd-1f37-574d-99cc-b3e3802e74fb","Production Session",44444,"6ad65873-1658-5682-951a-dab3a1d78398","code",0,null,{"time":"2026-11-04T17:18:38.888343Z"},{"time":"2026-11-04T17:18:38.888343Z"}],
  [16,"3789558a-9802-56af-b544-7b71c4a96ae3","Another Test",44444,"b23f0ba3-53f4-5e4a-99a8-c07ad403d31f","agno",0,null,{"time":"2026-11-04T17:18:38.888343Z"},{"time":"2026-11-04T17:18:38.888343Z"}],
  [15,"649d9117-f2ff-562c-bf39-d1202281d0c9","Test Session",44444,"1ed361b4-b03f-5afd-8e34-9f39bec587c1","langflow",0,null,{"time":"2026-11-04T17:18:38.888343Z"},{"time":"2026-11-04T17:18:38.888343Z"}]
]}
]`,
		},
		"TestAgentInstanceSessionStore_ConcurrentOperations": {
			"default": `[
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[11,null,{"clock_offset_us":39123},{"clock_offset_us":39123}]],"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '1b76d3a1-cf70-5842-ab87-9a829fd53068', 'Session 0', 88888, '95f876c1-7908-5df3-8dc3-e241f526e66c', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[12,null,{"clock_offset_us":39123},{"clock_offset_us":39123}]],"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '8e860aed-cab1-5494-bf68-1c0397d988da', 'Session 1', 88888, '1d675379-9820-5957-8f1d-f6987beaa4d8', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[13,null,{"clock_offset_us":39123},{"clock_offset_us":39123}]],"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '4a3b6d44-bff3-5aff-bfe7-5ff702c3ccc0', 'Session 2', 88888, '3d43e403-5463-5217-825d-5e21fd2802e5', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[14,null,{"clock_offset_us":39123},{"clock_offset_us":39123}]],"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'cb4fc0a6-ec65-5948-adf2-249d8d0f28d6', 'Session 3', 88888, '18c3967b-0e9f-50e8-bc8a-8a9953b73a10', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[15,null,{"clock_offset_us":39123},{"clock_offset_us":39123}]],"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '764119bc-ea1a-5064-ae2d-a170fe4673fe', 'Session 4', 88888, '82d39667-df3f-5646-8b91-99cc0c255b34', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[16,null,{"clock_offset_us":39123},{"clock_offset_us":39123}]],"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '1d870cfb-8531-581d-a781-d433e4e4a1c8', 'Session 5', 88888, '24319b58-9edf-5868-b7c4-a8ce49ee7ed8', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[17,null,{"clock_offset_us":39123},{"clock_offset_us":39123}]],"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'cdb54652-3479-596a-b5f8-ea1a9fc0cc79', 'Session 6', 88888, '6af7dd6e-3ffa-5055-a3c2-5ec389087337', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[18,null,{"clock_offset_us":39123},{"clock_offset_us":39123}]],"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'b104c04f-263f-5898-8fb7-13aa254ae381', 'Session 7', 88888, 'bc470c20-ae10-5480-aa07-cde188787f94', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[19,null,{"clock_offset_us":39123},{"clock_offset_us":39123}]],"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 'fe8de4d2-46bb-5322-9e7e-fe5c2bb4f69f', 'Session 8', 88888, 'd1809159-9a40-5803-9bdc-7a64b4ffe4b5', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"columns":["id","deleted_at","created_at","updated_at"],"rows":[[20,null,{"clock_offset_us":39123},{"clock_offset_us":39123}]],"sql":"INSERT INTO \"agent_instance_sessions\" (\"id\", \"uuid\", \"name\", \"instance_id\", \"user_uuid\", \"type\", \"last_turn\", \"deleted_at\", \"created_at\", \"updated_at\") VALUES (DEFAULT, '857897fb-58f8-54b7-bdd1-7fba6a5a2821', 'Session 9', 88888, '9cdf2d7d-5701-5521-8f76-82b328a03cd3', 'langflow', 0, DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"deleted_at\", \"created_at\", \"updated_at\""},
{"sql":"SELECT \"agent_instance_session\".\"id\", \"agent_instance_session\".\"uuid\", \"agent_instance_session\".\"name\", \"agent_instance_session\".\"instance_id\", \"agent_instance_session\".\"user_uuid\", \"agent_instance_session\".\"type\", \"agent_instance_session\".\"last_turn\", \"agent_instance_session\".\"deleted_at\", \"agent_instance_session\".\"created_at\", \"agent_instance_session\".\"updated_at\" FROM \"agent_instance_sessions\" AS \"agent_instance_session\" WHERE (instance_id = 88888) AND \"agent_instance_session\".\"deleted_at\" IS NULL ORDER BY \"updated_at\" DESC","columns_ref":"agentInstanceSessionsFields_4fc88cc","rows":[
  [11,"1b76d3a1-cf70-5842-ab87-9a829fd53068","Session 0",88888,"95f876c1-7908-5df3-8dc3-e241f526e66c","langflow",0,null,{"clock_offset_us":39123},{"clock_offset_us":39123}],
  [12,"8e860aed-cab1-5494-bf68-1c0397d988da","Session 1",88888,"1d675379-9820-5957-8f1d-f6987beaa4d8","langflow",0,null,{"clock_offset_us":39123},{"clock_offset_us":39123}],
  [13,"4a3b6d44-bff3-5aff-bfe7-5ff702c3ccc0","Session 2",88888,"3d43e403-5463-5217-825d-5e21fd2802e5","langflow",0,null,{"clock_offset_us":39123},{"clock_offset_us":39123}],
  [14,"cb4fc0a6-ec65-5948-adf2-249d8d0f28d6","Session 3",88888,"18c3967b-0e9f-50e8-bc8a-8a9953b73a10","langflow",0,null,{"clock_offset_us":39123},{"clock_offset_us":39123}],
  [15,"764119bc-ea1a-5064-ae2d-a170fe4673fe","Session 4",88888,"82d39667-df3f-5646-8b91-99cc0c255b34","langflow",0,null,{"clock_offset_us":39123},{"clock_offset_us":39123}],
  [16,"1d870cfb-8531-581d-a781-d433e4e4a1c8","Session 5",88888,"24319b58-9edf-5868-b7c4-a8ce49ee7ed8","langflow",0,null,{"clock_offset_us":39123},{"clock_offset_us":39123}],
  [17,"cdb54652-3479-596a-b5f8-ea1a9fc0cc79","Session 6",88888,"6af7dd6e-3ffa-5055-a3c2-5ec389087337","langflow",0,null,{"clock_offset_us":39123},{"clock_offset_us":39123}],
  [18,"b104c04f-263f-5898-8fb7-13aa254ae381","Session 7",88888,"bc470c20-ae10-5480-aa07-cde188787f94","langflow",0,null,{"clock_offset_us":39123},{"clock_offset_us":39123}],
  [19,"fe8de4d2-46bb-5322-9e7e-fe5c2bb4f69f","Session 8",88888,"d1809159-9a40-5803-9bdc-7a64b4ffe4b5","langflow",0,null,{"clock_offset_us":39123},{"clock_offset_us":39123}],
  [20,"857897fb-58f8-54b7-bdd1-7fba6a5a2821","Session 9",88888,"9cdf2d7d-5701-5521-8f76-82b328a03cd3","langflow",0,null,{"clock_offset_us":39123},{"clock_offset_us":39123}]
]}
]`,
		},
	},
})
