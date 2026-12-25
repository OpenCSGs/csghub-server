package database_test

import (
	"database/sql"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/testutil"
)

var agentSubstrateActorColumns = []string{"id", "cluster_id", "atespace", "actor_name", "actor_uid", "template_ref", "create_id", "owner", "credential_owner", "resource_id", "deleted_at", "created_at", "updated_at"}

func newAgentSubstrateActorStoreMock(t *testing.T) (database.AgentSubstrateActorStore, sqlmock.Sqlmock) {
	t.Helper()
	core, mock := testutil.NewMockBunDB(t, sqlmock.QueryMatcherRegexp)
	db := &database.DB{Operator: database.Operator{Core: core}, BunDB: core}
	return database.NewAgentSubstrateActorStoreWithDB(db), mock
}

func TestAgentSubstrateActorStore_CreateRequiresIdentity(t *testing.T) {
	t.Parallel()
	store, _ := newAgentSubstrateActorStoreMock(t)
	err := store.Create(t.Context(), &database.AgentSubstrateActor{ClusterID: "c1", ActorName: "s-1", Owner: "u1"})
	require.Error(t, err)
}

func TestAgentSubstrateActorStore_CreateReturnsID(t *testing.T) {
	t.Parallel()
	store, mock := newAgentSubstrateActorStoreMock(t)
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO "agent_substrate_actors"`)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
	actor := &database.AgentSubstrateActor{ClusterID: "c1", Atespace: "csghub-sandbox", ActorName: "s-1", ActorUID: "uid-1", TemplateRef: "tpl", Owner: "u1"}
	require.NoError(t, store.Create(t.Context(), actor))
	require.EqualValues(t, 7, actor.ID)
}

func TestAgentSubstrateActorStore_FindLiveByNameSkipsDeleted(t *testing.T) {
	t.Parallel()
	store, mock := newAgentSubstrateActorStoreMock(t)
	mock.ExpectQuery(regexp.QuoteMeta(`WHERE (actor_name = 's-1') AND (deleted_at IS NULL) LIMIT 1`)).
		WillReturnRows(sqlmock.NewRows(agentSubstrateActorColumns).AddRow(3, "c1", "", "s-1", "uid-1", "tpl", "", "u1", "u1", nil, nil, nil, nil))
	actor, err := store.FindLiveByName(t.Context(), "s-1")
	require.NoError(t, err)
	require.Equal(t, "uid-1", actor.ActorUID)
	require.Equal(t, "u1", actor.CredentialOwner)

	mock.ExpectQuery(regexp.QuoteMeta(`WHERE (actor_name = 's-2') AND (deleted_at IS NULL)`)).
		WillReturnRows(sqlmock.NewRows(agentSubstrateActorColumns))
	_, err = store.FindLiveByName(t.Context(), "s-2")
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestAgentSubstrateActorStore_FindLiveByAtespaceAndName(t *testing.T) {
	t.Parallel()
	store, mock := newAgentSubstrateActorStoreMock(t)
	_, err := store.FindLiveByAtespaceAndName(t.Context(), "csghub-sandbox", "")
	require.ErrorIs(t, err, sql.ErrNoRows)

	mock.ExpectQuery(regexp.QuoteMeta(`WHERE (actor_name = 's-1') AND (deleted_at IS NULL) AND ((atespace = 'csghub-sandbox' OR atespace = '')) ORDER BY (atespace = 'csghub-sandbox') DESC LIMIT 1`)).
		WillReturnRows(sqlmock.NewRows(agentSubstrateActorColumns).AddRow(3, "c1", "csghub-sandbox", "s-1", "uid-1", "tpl", "", "consumer", "publisher", nil, nil, nil, nil))
	actor, err := store.FindLiveByAtespaceAndName(t.Context(), "csghub-sandbox", "s-1")
	require.NoError(t, err)
	require.Equal(t, "publisher", actor.CredentialOwner)
	require.Equal(t, "consumer", actor.Owner)

	mock.ExpectQuery(regexp.QuoteMeta(`WHERE (actor_name = 's-legacy') AND (deleted_at IS NULL) AND ((atespace = 'csghub-sandbox' OR atespace = '')) ORDER BY (atespace = 'csghub-sandbox') DESC LIMIT 1`)).
		WillReturnRows(sqlmock.NewRows(agentSubstrateActorColumns).AddRow(4, "c1", "", "s-legacy", "uid-2", "tpl", "", "u1", "", nil, nil, nil, nil))
	mock.ExpectQuery(`FROM agent_allocations AS alloc JOIN agent_instances AS li`).
		WillReturnRows(sqlmock.NewRows([]string{"user_uuid"}))
	legacy, err := store.FindLiveByAtespaceAndName(t.Context(), "csghub-sandbox", "s-legacy")
	require.NoError(t, err)
	require.Empty(t, legacy.Atespace)
	require.Equal(t, "u1", legacy.Owner)
	require.Empty(t, legacy.CredentialOwner)
}

func TestAgentSubstrateActorStore_FindLiveByAtespaceAndName_RepairsEmptyPublisherCredentialOwner(t *testing.T) {
	t.Parallel()
	store, mock := newAgentSubstrateActorStoreMock(t)

	// Old writer inserted a publisher-mode logical allocation row after migration
	// with credential_owner='' and owner='consumer'.
	mock.ExpectQuery(regexp.QuoteMeta(`WHERE (actor_name = 'alloc-7') AND (deleted_at IS NULL)`)).
		WillReturnRows(sqlmock.NewRows(agentSubstrateActorColumns).AddRow(9, "c1", "csghub-sandbox", "alloc-7", "uid-7", "tpl", "", "consumer", "", nil, nil, nil, nil))
	mock.ExpectQuery(`FROM agent_allocations AS alloc JOIN agent_instances AS li`).
		WillReturnRows(sqlmock.NewRows([]string{"user_uuid"}).AddRow("publisher-uuid"))
	mock.ExpectExec(regexp.QuoteMeta(`SET credential_owner = 'publisher-uuid', updated_at = CURRENT_TIMESTAMP WHERE (id = 9) AND (deleted_at IS NULL) AND (credential_owner = '')`)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	actor, err := store.FindLiveByAtespaceAndName(t.Context(), "csghub-sandbox", "alloc-7")
	require.NoError(t, err)
	require.Equal(t, "publisher-uuid", actor.CredentialOwner)
	require.Equal(t, "consumer", actor.Owner)
	require.NoError(t, mock.ExpectationsWereMet())

	// Non-ErrNoRows DB failure during publisher resolution must propagate so
	// CredentialProvider does not cache consumer as owner.
	mock.ExpectQuery(regexp.QuoteMeta(`WHERE (actor_name = 'alloc-err') AND (deleted_at IS NULL)`)).
		WillReturnRows(sqlmock.NewRows(agentSubstrateActorColumns).AddRow(10, "c1", "csghub-sandbox", "alloc-err", "uid-10", "tpl", "", "consumer", "", nil, nil, nil, nil))
	mock.ExpectQuery(`FROM agent_allocations AS alloc JOIN agent_instances AS li`).
		WillReturnError(sql.ErrConnDone)

	_, err = store.FindLiveByAtespaceAndName(t.Context(), "csghub-sandbox", "alloc-err")
	require.ErrorIs(t, err, sql.ErrConnDone)
}

func TestAgentSubstrateActorStore_FindByUIDIncludesDeleted(t *testing.T) {
	t.Parallel()
	store, mock := newAgentSubstrateActorStoreMock(t)
	_, err := store.FindByUID(t.Context(), "")
	require.ErrorIs(t, err, sql.ErrNoRows)

	mock.ExpectQuery(regexp.QuoteMeta(`WHERE (actor_uid = 'uid-1') LIMIT 1`)).
		WillReturnRows(sqlmock.NewRows(agentSubstrateActorColumns).AddRow(3, "c1", "", "s-1", "uid-1", "tpl", "", "u1", "u1", nil, "2026-12-07 00:00:00", nil, nil))
	actor, err := store.FindByUID(t.Context(), "uid-1")
	require.NoError(t, err)
	require.NotNil(t, actor.DeletedAt)
}

func TestAgentSubstrateActorStore_UpdateTemplateFailsOnDeletedRow(t *testing.T) {
	t.Parallel()
	store, mock := newAgentSubstrateActorStoreMock(t)
	resourceID := int64(9)
	mock.ExpectExec(regexp.QuoteMeta(`SET template_ref = 'tpl-2', resource_id = 9, updated_at = CURRENT_TIMESTAMP WHERE (id = 3) AND (deleted_at IS NULL)`)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, store.UpdateTemplate(t.Context(), 3, "tpl-2", &resourceID))

	mock.ExpectExec(regexp.QuoteMeta(`WHERE (id = 4) AND (deleted_at IS NULL)`)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	require.ErrorIs(t, store.UpdateTemplate(t.Context(), 4, "tpl-2", nil), sql.ErrNoRows)
}

func TestAgentSubstrateActorStore_UpdateCredentialOwnerFailsOnDeletedRow(t *testing.T) {
	t.Parallel()
	store, mock := newAgentSubstrateActorStoreMock(t)
	mock.ExpectExec(regexp.QuoteMeta(`SET credential_owner = 'pub-1', updated_at = CURRENT_TIMESTAMP WHERE (id = 3) AND (deleted_at IS NULL)`)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, store.UpdateCredentialOwner(t.Context(), 3, "pub-1"))

	mock.ExpectExec(regexp.QuoteMeta(`WHERE (id = 4) AND (deleted_at IS NULL)`)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	require.ErrorIs(t, store.UpdateCredentialOwner(t.Context(), 4, "pub-1"), sql.ErrNoRows)
}

func TestAgentSubstrateActorStore_MarkDeletedIsIdempotent(t *testing.T) {
	t.Parallel()
	store, mock := newAgentSubstrateActorStoreMock(t)
	mock.ExpectExec(regexp.QuoteMeta(`SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE (id = 3) AND (deleted_at IS NULL)`)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	require.NoError(t, store.MarkDeleted(t.Context(), 3))
}

func TestAgentSubstrateActorStore_ListLive(t *testing.T) {
	t.Parallel()
	store, mock := newAgentSubstrateActorStoreMock(t)
	mock.ExpectQuery(regexp.QuoteMeta(`WHERE (cluster_id = 'c1') AND (actor_uid <> '') AND (deleted_at IS NULL) ORDER BY id ASC`)).
		WillReturnRows(sqlmock.NewRows(agentSubstrateActorColumns).
			AddRow(1, "c1", "", "s-1", "uid-1", "tpl", "", "u1", "u1", nil, nil, nil, nil).
			AddRow(2, "c1", "", "s-2", "uid-2", "tpl", "", "u2", "u2", nil, nil, nil, nil))
	actors, err := store.ListLive(t.Context(), "c1")
	require.NoError(t, err)
	require.Len(t, actors, 2)

	mock.ExpectQuery(regexp.QuoteMeta(`WHERE (owner = 'u2') AND (actor_uid <> '') AND (deleted_at IS NULL) ORDER BY id ASC`)).
		WillReturnRows(sqlmock.NewRows(agentSubstrateActorColumns).AddRow(2, "c1", "", "s-2", "uid-2", "tpl", "", "u2", "u2", nil, nil, nil, nil))
	actors, err = store.ListLiveByOwner(t.Context(), "u2")
	require.NoError(t, err)
	require.Len(t, actors, 1)
	require.Equal(t, "s-2", actors[0].ActorName)
}

func TestAgentSubstrateActorStore_PendingCreateLifecycle(t *testing.T) {
	t.Parallel()
	store, mock := newAgentSubstrateActorStoreMock(t)

	// Validation: CreatePending requires create_id and empty actor_uid.
	require.Error(t, store.CreatePending(t.Context(), &database.AgentSubstrateActor{
		ClusterID: "c1", ActorName: "a1", Owner: "u1",
	}))
	require.Error(t, store.CreatePending(t.Context(), &database.AgentSubstrateActor{
		ClusterID: "c1", ActorName: "a1", ActorUID: "uid-1", CreateID: "cid-1", Owner: "u1",
	}))

	// CreatePending inserts a row with empty actor_uid and returns its ID.
	mock.ExpectQuery(`INSERT INTO "agent_substrate_actors".*RETURNING \*`).
		WillReturnRows(sqlmock.NewRows(agentSubstrateActorColumns).
			AddRow(11, "c1", "", "a1", "", "tpl", "cid-1", "u1", "u1", nil, nil, nil, nil))
	pending := &database.AgentSubstrateActor{
		ClusterID: "c1", ActorName: "a1", TemplateRef: "tpl", CreateID: "cid-1", Owner: "u1",
	}
	require.NoError(t, store.CreatePending(t.Context(), pending))
	require.Equal(t, int64(11), pending.ID)
	require.Empty(t, pending.ActorUID)

	// FinalizePending sets atespace and actor_uid on the pending row unless cleanup claimed it.
	mock.ExpectExec(regexp.QuoteMeta(`SET atespace = 'default', actor_uid = 'uid-11', updated_at = CURRENT_TIMESTAMP WHERE (id = 11) AND (actor_uid = '') AND (deleted_at IS NULL) AND (cleanup_claimed_at IS NULL)`)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, store.FinalizePending(t.Context(), 11, "default", "uid-11"))

	// BeginPendingCreateAttempt refreshes updated_at unless cleanup claimed the row.
	mock.ExpectExec(regexp.QuoteMeta(`SET updated_at = CURRENT_TIMESTAMP WHERE (id = 11) AND (actor_uid = '') AND (deleted_at IS NULL) AND (cleanup_claimed_at IS NULL)`)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, store.BeginPendingCreateAttempt(t.Context(), 11))
	mock.ExpectExec(regexp.QuoteMeta(`SET updated_at = CURRENT_TIMESTAMP WHERE (id = 11) AND (actor_uid = '') AND (deleted_at IS NULL) AND (cleanup_claimed_at IS NULL)`)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	require.ErrorIs(t, store.BeginPendingCreateAttempt(t.Context(), 11), sql.ErrNoRows)

	// ListPendingCreatesBefore queries unfinalized pending rows whose last attempt
	// is older than the cutoff.
	cutoff := time.Now()
	mock.ExpectQuery(regexp.QuoteMeta(`WHERE (actor_uid = '') AND (deleted_at IS NULL) AND (create_id <> '') AND (updated_at <=`)).
		WillReturnRows(sqlmock.NewRows(agentSubstrateActorColumns).
			AddRow(12, "c1", "", "a2", "", "tpl", "cid-2", "u1", "u1", nil, nil, nil, nil))
	stale, err := store.ListPendingCreatesBefore(t.Context(), cutoff, 10)
	require.NoError(t, err)
	require.Len(t, stale, 1)
	require.Equal(t, "cid-2", stale[0].CreateID)

	// ClaimPendingCleanup atomically claims only a stale unclaimed row.
	mock.ExpectExec(`SET cleanup_claimed_at = CURRENT_TIMESTAMP WHERE \(id = 12\) AND \(actor_uid = ''\) AND \(deleted_at IS NULL\) AND \(updated_at <= .*\) AND \(cleanup_claimed_at IS NULL OR cleanup_claimed_at <= .*\)`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	claimed, err := store.ClaimPendingCleanup(t.Context(), 12, cutoff)
	require.NoError(t, err)
	require.True(t, claimed)
	mock.ExpectExec(`SET cleanup_claimed_at = CURRENT_TIMESTAMP WHERE \(id = 12\) AND .*`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	claimed, err = store.ClaimPendingCleanup(t.Context(), 12, cutoff)
	require.NoError(t, err)
	require.False(t, claimed)

	// A failed cleanup releases the claim so a later sweep can retry immediately.
	mock.ExpectExec(regexp.QuoteMeta(`SET cleanup_claimed_at = NULL WHERE (id = 12) AND (actor_uid = '') AND (deleted_at IS NULL)`)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, store.ReleasePendingCleanupClaim(t.Context(), 12))
}

func TestAgentSubstrateActorStore_RequestKey(t *testing.T) {
	store, m := newAgentSubstrateActorStoreMock(t)
	m.ExpectQuery(regexp.QuoteMeta("WHERE (owner = 'alice') AND (caller_service = 'svc') AND (request_key_hash = 'digest') LIMIT 1")).WillReturnRows(sqlmock.NewRows([]string{"owner", "request_key_hash", "request_fingerprint"}).AddRow("alice", "digest", "body"))
	row, err := store.FindByRequestKey(t.Context(), "alice", "svc", "digest")
	require.NoError(t, err)
	require.Equal(t, "body", row.RequestFingerprint)
	_, err = store.FindByRequestKey(t.Context(), "", "svc", "digest")
	require.ErrorIs(t, err, sql.ErrNoRows)
	require.NoError(t, m.ExpectationsWereMet())
}
