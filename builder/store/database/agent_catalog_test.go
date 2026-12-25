package database_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/testutil"
	"opencsg.com/csghub-server/common/types"
)

func newLogicalAgentTestInstance(owner, contentID string) *database.AgentInstance {
	mode := database.AgentServingModeReadOnly
	storagePolicy := database.AgentStoragePolicyNone
	return &database.AgentInstance{
		UserUUID: owner, Type: "csgclaw", ContentID: contentID, Name: contentID,
		Kind: database.AgentInstanceKindLogical, Metadata: map[string]any{},
		EffectiveMode: &mode, StoragePolicy: &storagePolicy,
		Blueprint: map[string]any{"image_id": "image:tag"}, BlueprintSHA256: "blueprint-hash",
	}
}

func createPublicLogicalAgent(t *testing.T, ctx context.Context, db *database.DB, owner, contentID string) *database.AgentInstance {
	t.Helper()
	store := database.NewAgentCatalogStoreWithDB(db)
	logical := newLogicalAgentTestInstance(owner, contentID)
	logical.Public = true
	created, err := store.CreateLogicalAgent(ctx, logical)
	require.NoError(t, err)
	return created
}

func TestAgentCatalogStoreCreateLogical(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentCatalog)

	ctx := context.Background()
	store := database.NewAgentCatalogStoreWithDB(db)
	owner := fixtureUUID().String()
	instance := newLogicalAgentTestInstance(owner, "logical-"+fixtureUUID().String())

	created, err := store.CreateLogicalAgent(ctx, instance)
	require.NoError(t, err)
	require.NotZero(t, created.ID)
	require.Equal(t, database.AgentInstanceKindLogical, created.Kind)
	require.Equal(t, database.AgentServingModeReadOnly, *created.EffectiveMode)
	require.Equal(t, database.AgentStoragePolicyNone, *created.StoragePolicy)
	require.Equal(t, "blueprint-hash", created.BlueprintSHA256)
}

// TestAgentDraftPublicationAndConcurrentUpdate verifies publication fencing and draft visibility without executing schema migrations.
func TestAgentDraftPublicationAndConcurrentUpdate(t *testing.T) {
	t.Parallel()
	core, mock := testutil.NewMockBunDB(t, sqlmock.QueryMatcherEqual)
	db := &database.DB{Operator: database.Operator{Core: core}, BunDB: core}
	ctx := context.Background()
	catalog := database.NewAgentCatalogStoreWithDB(db)
	instances := database.NewAgentInstanceStoreWithDB(db)
	revision := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	draft := newLogicalAgentTestInstance("owner", "draft-1")
	draft.PublicationState, draft.DraftPublic = "undeployed", true
	draft.Blueprint, draft.BlueprintSHA256 = nil, ""
	mock.ExpectQuery(`INSERT INTO "agent_instances" ("id", "template_id", "user_uuid", "type", "content_id", "publication_state", "draft_public", "public", "name", "description", "built_in", "metadata", "deleted_at", "kind", "source", "relay_agent_id", "deletion_started_at", "effective_mode", "storage_policy", "blueprint", "blueprint_sha256", "sandbox_provider", "created_at", "updated_at") VALUES (DEFAULT, 0, 'owner', 'csgclaw', 'draft-1', 'undeployed', TRUE, FALSE, 'draft-1', DEFAULT, FALSE, '{}', DEFAULT, 'logical', DEFAULT, DEFAULT, DEFAULT, 'read_only', 'none', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "description", "deleted_at", "source", "relay_agent_id", "deletion_started_at", "blueprint", "blueprint_sha256", "sandbox_provider", "created_at", "updated_at"`).WillReturnRows(sqlmock.NewRows([]string{"id", "source", "created_at", "updated_at"}).AddRow(1, "platform", revision, revision))
	created, err := catalog.CreateLogicalAgent(ctx, draft)
	require.NoError(t, err)
	require.Equal(t, int64(1), created.ID)
	require.Equal(t, types.AgentPublicationStateUndeployed, created.PublicationState)
	require.False(t, created.Public)
	require.True(t, created.DraftPublic)
	// A draft must be rejected before allocation counters or runtime creation are touched.
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT "agent_instance"."id", "agent_instance"."template_id", "agent_instance"."user_uuid", "agent_instance"."type", "agent_instance"."content_id", "agent_instance"."publication_state", "agent_instance"."draft_public", "agent_instance"."public", "agent_instance"."name", "agent_instance"."description", "agent_instance"."built_in", "agent_instance"."metadata", "agent_instance"."deleted_at", "agent_instance"."kind", "agent_instance"."source", "agent_instance"."relay_agent_id", "agent_instance"."deletion_started_at", "agent_instance"."effective_mode", "agent_instance"."storage_policy", "agent_instance"."blueprint", "agent_instance"."blueprint_sha256", "agent_instance"."sandbox_provider", "agent_instance"."created_at", "agent_instance"."updated_at" FROM "agent_instances" AS "agent_instance" WHERE (id = 1) AND "agent_instance"."deleted_at" IS NULL FOR UPDATE`).WillReturnRows(sqlmock.NewRows([]string{"id", "user_uuid", "kind", "publication_state"}).AddRow(1, "owner", "logical", "undeployed"))
	mock.ExpectRollback()
	_, err = database.NewAgentOrchestratorStoreWithDB(db).ReserveAllocation(ctx, database.ReserveAgentAllocationInput{LogicalInstanceID: 1, ActorKind: "user", ActorID: "owner", RuntimePrincipal: "owner", UnboundedRuntimeCapacity: true})
	require.ErrorIs(t, err, errorx.ErrAgentAllocationLifecycleConflict)

	draft.Description = "updated"
	const update = `UPDATE "agent_instances" AS "agent_instance" SET name = 'draft-1', description = 'updated', metadata = '{}', draft_public = TRUE, kind = 'logical', content_id = 'draft-1', effective_mode = 'read_only', storage_policy = 'none', updated_at = CURRENT_TIMESTAMP WHERE (id = 1 AND user_uuid = 'owner' AND publication_state = 'undeployed' AND updated_at = '2026-01-01 00:00:00+00:00' AND deleted_at IS NULL) AND "agent_instance"."deleted_at" IS NULL`
	mock.ExpectExec(update).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, catalog.UpdateDraft(ctx, draft, revision))
	mock.ExpectExec(update).WillReturnResult(sqlmock.NewResult(0, 0))
	require.ErrorIs(t, catalog.UpdateDraft(ctx, draft, revision), errorx.ErrAgentAllocationLifecycleConflict)
	draft.ContentID = "new-domain"
	updatedDomain := strings.Replace(update, "content_id = 'draft-1'", "content_id = 'new-domain'", 1)
	mock.ExpectExec(updatedDomain).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, catalog.UpdateDraft(ctx, draft, revision))
	mock.ExpectExec(updatedDomain).WillReturnError(errors.New("duplicate key value violates unique constraint"))
	require.ErrorIs(t, catalog.UpdateDraft(ctx, draft, revision), errorx.ErrDatabaseDuplicateKey)
	mock.ExpectQuery(`SELECT ai.*, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared FROM agent_instances AS ai WHERE (ai.deleted_at IS NULL) AND (ai.id = 1)`).WillReturnRows(sqlmock.NewRows([]string{"id", "user_uuid", "type", "content_id", "name", "description", "publication_state", "draft_public", "metadata", "effective_mode", "storage_policy", "updated_at"}).AddRow(1, "owner", "csgclaw", "draft-1", "draft-1", "updated", "undeployed", true, `{}`, "read_only", "none", revision.Add(time.Second)))
	draft, err = instances.FindByID(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, "updated", draft.Description)
	require.Equal(t, revision.Add(time.Second), draft.UpdatedAt)

	draft.Blueprint = map[string]any{"image_id": "image:tag"}
	draft.BlueprintSHA256 = "blueprint-hash"
	provider := string(types.AgentSandboxProviderAgentSubstrate)
	draft.SandboxProvider = &provider
	const publish = `UPDATE "agent_instances" AS "agent_instance" SET publication_state = 'deployed', public = TRUE, blueprint = '{"image_id":"image:tag"}', blueprint_sha256 = 'blueprint-hash', effective_mode = 'read_only', storage_policy = 'none', metadata = '{}', sandbox_provider = 'agent_substrate', updated_at = CURRENT_TIMESTAMP WHERE (id = 1 AND user_uuid = 'owner' AND kind = 'logical' AND publication_state = 'undeployed' AND updated_at = '2026-01-01 00:00:01+00:00' AND deleted_at IS NULL) AND "agent_instance"."deleted_at" IS NULL`
	mock.ExpectExec(publish).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, catalog.PublishLogical(ctx, draft, revision.Add(time.Second)))
	mock.ExpectExec(publish).WillReturnResult(sqlmock.NewResult(0, 0))
	require.ErrorIs(t, catalog.PublishLogical(ctx, draft, revision.Add(time.Second)), errorx.ErrAgentAllocationLifecycleConflict)
	mock.ExpectQuery(`SELECT ai.*, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared FROM agent_instances AS ai WHERE (ai.deleted_at IS NULL) AND (ai.id = 1)`).WillReturnRows(sqlmock.NewRows([]string{"id", "publication_state", "public", "blueprint"}).AddRow(1, "deployed", true, `{"image_id":"image:tag"}`))
	result, err := instances.FindByID(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, types.AgentPublicationStateDeployed, result.PublicationState)
	require.True(t, result.Public)
	require.Equal(t, "image:tag", result.Blueprint["image_id"])

	second := newLogicalAgentTestInstance("owner", "draft-2")
	second.PublicationState = "undeployed"
	second.Blueprint, second.BlueprintSHA256 = nil, ""
	mock.ExpectQuery(`INSERT INTO "agent_instances" ("id", "template_id", "user_uuid", "type", "content_id", "publication_state", "draft_public", "public", "name", "description", "built_in", "metadata", "deleted_at", "kind", "source", "relay_agent_id", "deletion_started_at", "effective_mode", "storage_policy", "blueprint", "blueprint_sha256", "sandbox_provider", "created_at", "updated_at") VALUES (DEFAULT, 0, 'owner', 'csgclaw', 'draft-2', 'undeployed', FALSE, FALSE, 'draft-2', DEFAULT, FALSE, '{}', DEFAULT, 'logical', DEFAULT, DEFAULT, DEFAULT, 'read_only', 'none', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "description", "deleted_at", "source", "relay_agent_id", "deletion_started_at", "blueprint", "blueprint_sha256", "sandbox_provider", "created_at", "updated_at"`).WillReturnRows(sqlmock.NewRows([]string{"id", "source", "created_at", "updated_at"}).AddRow(2, "platform", revision, revision))
	_, err = catalog.CreateLogicalAgent(ctx, second)
	require.NoError(t, err)

	const listFrom = ` FROM agent_instances AS ai LEFT JOIN agent_user_preferences pin_pref ON pin_pref.user_uuid = 'owner' AND pin_pref.action = 'pin' AND pin_pref.entity_type = 'agent_instance' AND pin_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_user_preferences config_pref ON config_pref.user_uuid = 'owner' AND config_pref.action = 'config-instance' AND config_pref.entity_type = 'agent_instance' AND config_pref.entity_id = CAST(ai.id AS TEXT) LEFT JOIN agent_resource_curations cur ON cur.entity_type = 'agent_instance' AND cur.entity_id = CAST(ai.id AS TEXT) WHERE (ai.deleted_at IS NULL) AND (ai.user_uuid = 'owner' OR (ai.public = TRUE AND COALESCE(cur.unlisted, false) = FALSE)) AND (LOWER(ai.name) LIKE LOWER('%draft-%') OR LOWER(ai.description) LIKE LOWER('%draft-%')) AND (ai.source = 'platform')`
	for _, include := range []bool{false, true} {
		predicate := ` AND (ai.publication_state = 'deployed')`
		count := 1
		if include {
			predicate = ` AND (ai.publication_state = 'deployed' OR ai.user_uuid = 'owner')`
			count = 2
		}
		mock.ExpectQuery("SELECT count(*)" + listFrom + predicate).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(count))
		rows := sqlmock.NewRows([]string{"id", "publication_state"}).AddRow(1, "deployed")
		if include {
			rows.AddRow(2, "undeployed")
		}
		mock.ExpectQuery(`SELECT ai.*, (pin_pref.id IS NOT NULL) AS is_pinned, pin_pref.created_at AS pinned_at, config_pref.value AS config, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared, COALESCE(cur.recommended, false) AS recommended` + listFrom + predicate + ` ORDER BY pin_pref.created_at DESC NULLS LAST, recommended DESC, cur.weight DESC NULLS LAST, ai.updated_at DESC LIMIT 20`).WillReturnRows(rows)
		results, total, err := instances.ListByUserUUID(ctx, "owner", types.AgentInstanceFilter{Search: "draft-", IncludeUndeployed: include}, 20, 1)
		require.NoError(t, err)
		require.Equal(t, count, total)
		require.Len(t, results, count)
	}
	mock.ExpectExec(`UPDATE "agent_instances" AS "agent_instance" SET publication_state = 'deleting' WHERE (id = 2 AND user_uuid = 'owner' AND kind IN ('logical', 'runtime') AND publication_state IN ('undeployed', 'deleting') AND deleted_at IS NULL) AND "agent_instance"."deleted_at" IS NULL`).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, catalog.BeginDraftDeletion(ctx, 2, "owner"))
	mock.ExpectExec(`UPDATE "agent_instances" AS "agent_instance" SET publication_state = 'deployed', public = FALSE, blueprint = 'null', blueprint_sha256 = '', effective_mode = 'read_only', storage_policy = 'none', metadata = '{}', sandbox_provider = NULL, updated_at = CURRENT_TIMESTAMP WHERE (id = 2 AND user_uuid = 'owner' AND kind = 'logical' AND publication_state = 'undeployed' AND updated_at = '2026-01-01 00:00:00+00:00' AND deleted_at IS NULL) AND "agent_instance"."deleted_at" IS NULL`).WillReturnResult(sqlmock.NewResult(0, 0))
	require.ErrorIs(t, catalog.PublishLogical(ctx, second, revision), errorx.ErrAgentAllocationLifecycleConflict)
}

// TestRuntimeDraftClaimAndUnknownOutcome checks claim conflicts, uncertain outcomes, quota exclusion and successful publication.
func TestRuntimeDraftClaimAndUnknownOutcome(t *testing.T) {
	t.Parallel()
	core, mock := testutil.NewMockBunDB(t, sqlmock.QueryMatcherEqual)
	db := &database.DB{Operator: database.Operator{Core: core}, BunDB: core}
	ctx := context.Background()
	catalog := database.NewAgentCatalogStoreWithDB(db)
	instances := database.NewAgentInstanceStoreWithDB(db)
	revision := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	draft := newLogicalAgentTestInstance("owner", "draft-1")
	draft.Kind, draft.Source, draft.PublicationState = database.AgentInstanceKindRuntime, database.AgentInstanceSourcePlatform, "undeployed"
	draft.Blueprint, draft.BlueprintSHA256 = nil, ""
	const create = `INSERT INTO "agent_instances" ("id", "template_id", "user_uuid", "type", "content_id", "publication_state", "draft_public", "public", "name", "description", "built_in", "metadata", "deleted_at", "kind", "source", "relay_agent_id", "deletion_started_at", "effective_mode", "storage_policy", "blueprint", "blueprint_sha256", "sandbox_provider", "created_at", "updated_at") VALUES (DEFAULT, 0, 'owner', 'csgclaw', 'draft-1', 'undeployed', FALSE, FALSE, 'draft-1', DEFAULT, FALSE, '{}', DEFAULT, 'runtime', 'platform', DEFAULT, DEFAULT, 'read_only', 'none', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "description", "deleted_at", "relay_agent_id", "deletion_started_at", "blueprint", "blueprint_sha256", "sandbox_provider", "created_at", "updated_at"`
	mock.ExpectQuery(create).WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).AddRow(1, revision, revision))
	first, err := catalog.CreateLogicalAgent(ctx, draft)
	require.NoError(t, err)
	require.Equal(t, int64(1), first.ID)
	require.Equal(t, types.AgentPublicationStateUndeployed, first.PublicationState)

	mock.ExpectQuery(`SELECT count(*) FROM "agent_instances" AS "agent_instance" WHERE (user_uuid = 'owner' AND type = 'csgclaw' AND kind = 'runtime' AND built_in = FALSE AND source = 'platform') AND (publication_state NOT IN ('undeployed', 'deleting')) AND "agent_instance"."deleted_at" IS NULL`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	count, err := instances.CountByUserAndType(ctx, "owner", "csgclaw")
	require.NoError(t, err)
	require.Zero(t, count)
	const claim = `UPDATE "agent_instances" AS "agent_instance" SET publication_state = 'deploying' WHERE (id = 1 AND user_uuid = 'owner' AND kind = 'runtime' AND publication_state = 'undeployed' AND updated_at = '2026-01-01 00:00:00+00:00' AND deleted_at IS NULL) AND "agent_instance"."deleted_at" IS NULL`
	mock.ExpectExec(claim).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, catalog.ClaimRuntimeDraft(ctx, 1, "owner", revision))
	mock.ExpectExec(claim).WillReturnResult(sqlmock.NewResult(0, 0))
	require.ErrorIs(t, catalog.ClaimRuntimeDraft(ctx, 1, "owner", revision), errorx.ErrAgentAllocationLifecycleConflict)
	mock.ExpectExec(`UPDATE "agent_instances" AS "agent_instance" SET publication_state = 'needs_reconciliation' WHERE (id = 1 AND user_uuid = 'owner' AND kind = 'runtime' AND publication_state = 'deploying' AND deleted_at IS NULL) AND "agent_instance"."deleted_at" IS NULL`).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, catalog.FailRuntimeDraft(ctx, 1, "owner", true, nil))
	const find = `SELECT ai.*, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared FROM agent_instances AS ai WHERE (ai.deleted_at IS NULL) AND (ai.id = 1)`
	mock.ExpectQuery(find).WillReturnRows(sqlmock.NewRows([]string{"id", "publication_state"}).AddRow(1, "needs_reconciliation"))
	result, err := instances.FindByID(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, types.AgentPublicationStateNeedsReconciliation, result.PublicationState)
	mock.ExpectExec(claim).WillReturnResult(sqlmock.NewResult(0, 0))
	require.ErrorIs(t, catalog.ClaimRuntimeDraft(ctx, 1, "owner", revision), errorx.ErrAgentAllocationLifecycleConflict)
	mock.ExpectExec(`UPDATE "agent_instances" AS "agent_instance" SET publication_state = 'deleting' WHERE (id = 1 AND user_uuid = 'owner' AND kind IN ('logical', 'runtime') AND publication_state IN ('undeployed', 'deleting') AND deleted_at IS NULL) AND "agent_instance"."deleted_at" IS NULL`).WillReturnResult(sqlmock.NewResult(0, 0))
	require.ErrorIs(t, catalog.BeginDraftDeletion(ctx, 1, "owner"), errorx.ErrAgentAllocationLifecycleConflict)
	// A definite failure can be retried; an uncertain one above remains fenced.
	second := newLogicalAgentTestInstance("owner", "draft-2")
	second.Kind, second.Source, second.PublicationState, second.DraftPublic = database.AgentInstanceKindRuntime, database.AgentInstanceSourcePlatform, "undeployed", true
	second.Blueprint, second.BlueprintSHA256 = nil, ""
	mock.ExpectQuery(`INSERT INTO "agent_instances" ("id", "template_id", "user_uuid", "type", "content_id", "publication_state", "draft_public", "public", "name", "description", "built_in", "metadata", "deleted_at", "kind", "source", "relay_agent_id", "deletion_started_at", "effective_mode", "storage_policy", "blueprint", "blueprint_sha256", "sandbox_provider", "created_at", "updated_at") VALUES (DEFAULT, 0, 'owner', 'csgclaw', 'draft-2', 'undeployed', TRUE, FALSE, 'draft-2', DEFAULT, FALSE, '{}', DEFAULT, 'runtime', 'platform', DEFAULT, DEFAULT, 'read_only', 'none', DEFAULT, DEFAULT, DEFAULT, DEFAULT, DEFAULT) RETURNING "id", "description", "deleted_at", "relay_agent_id", "deletion_started_at", "blueprint", "blueprint_sha256", "sandbox_provider", "created_at", "updated_at"`).WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).AddRow(2, revision, revision))
	_, err = catalog.CreateLogicalAgent(ctx, second)
	require.NoError(t, err)
	const secondClaim = `UPDATE "agent_instances" AS "agent_instance" SET publication_state = 'deploying' WHERE (id = 2 AND user_uuid = 'owner' AND kind = 'runtime' AND publication_state = 'undeployed' AND updated_at = '2026-01-01 00:00:00+00:00' AND deleted_at IS NULL) AND "agent_instance"."deleted_at" IS NULL`
	const secondFind = `SELECT ai.*, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared FROM agent_instances AS ai WHERE (ai.deleted_at IS NULL) AND (ai.id = 2)`
	mock.ExpectExec(secondClaim).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, catalog.ClaimRuntimeDraft(ctx, 2, "owner", revision))
	// A definite failure also drops any Substrate reference the run recorded
	// and restores the draft's default provider.
	mock.ExpectExec(`UPDATE "agent_instances" AS "agent_instance" SET publication_state = 'undeployed', metadata = metadata - 'substrate', sandbox_provider = 'agent_sandbox' WHERE (id = 2 AND user_uuid = 'owner' AND kind = 'runtime' AND publication_state = 'deploying' AND deleted_at IS NULL) AND "agent_instance"."deleted_at" IS NULL`).WillReturnResult(sqlmock.NewResult(0, 1))
	draftProvider := string(types.AgentSandboxProviderAgentSandbox)
	require.NoError(t, catalog.FailRuntimeDraft(ctx, 2, "owner", false, &draftProvider))
	mock.ExpectExec(secondClaim).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, catalog.ClaimRuntimeDraft(ctx, 2, "owner", revision))
	mock.ExpectExec(`UPDATE "agent_instances" AS "agent_instance" SET publication_state = 'deployed', public = TRUE, metadata = '{"deploy_id":"22"}', sandbox_provider = 'agent_sandbox', updated_at = CURRENT_TIMESTAMP WHERE (id = 2 AND user_uuid = 'owner' AND kind = 'runtime' AND publication_state = 'deploying' AND deleted_at IS NULL) AND "agent_instance"."deleted_at" IS NULL`).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, catalog.FinishRuntimeDraft(ctx, &database.AgentInstance{ID: 2, UserUUID: "owner", DraftPublic: true, Metadata: map[string]any{"deploy_id": "22"}, SandboxProvider: &draftProvider}))
	mock.ExpectQuery(secondFind).WillReturnRows(sqlmock.NewRows([]string{"id", "publication_state", "public", "metadata"}).AddRow(2, "deployed", true, `{"deploy_id":"22"}`))
	result, err = instances.FindByID(ctx, 2)
	require.NoError(t, err)
	require.Equal(t, types.AgentPublicationStateDeployed, result.PublicationState)
	require.True(t, result.Public)
	require.Equal(t, "22", result.Metadata["deploy_id"])
}

func TestAgentCatalogStoreUpdateLogicalIsLastWriteWins(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentCatalog)

	ctx := context.Background()
	store := database.NewAgentCatalogStoreWithDB(db)
	owner := fixtureUUID().String()
	logical, err := store.CreateLogicalAgent(ctx, newLogicalAgentTestInstance(owner, "logical-"+fixtureUUID().String()))
	require.NoError(t, err)

	public := true
	updated, err := store.UpdateLogical(ctx, database.UpdateLogicalAgentInput{
		LogicalInstanceID: logical.ID, OwnerUUID: owner, Public: &public,
	})
	require.NoError(t, err)
	require.True(t, updated.Public)

	updated, err = store.UpdateLogical(ctx, database.UpdateLogicalAgentInput{
		LogicalInstanceID: logical.ID, OwnerUUID: owner, Public: &public,
	})
	require.NoError(t, err)
	require.True(t, updated.Public)
}

func TestAgentCatalogStoreRejectsUpdateAfterDeletionStarts(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentCatalog)

	ctx := context.Background()
	store := database.NewAgentCatalogStoreWithDB(db)
	owner := fixtureUUID().String()
	logical, err := store.CreateLogicalAgent(ctx, newLogicalAgentTestInstance(owner, "logical-"+fixtureUUID().String()))
	require.NoError(t, err)
	deletionStartedAt := time.Now()
	_, err = db.Core.NewUpdate().Model(logical).Set("deletion_started_at = ?", deletionStartedAt).WherePK().Exec(ctx)
	require.NoError(t, err)

	public := true
	_, err = store.UpdateLogical(ctx, database.UpdateLogicalAgentInput{
		LogicalInstanceID: logical.ID, OwnerUUID: owner, Public: &public,
	})

	require.ErrorIs(t, err, errorx.ErrBadRequest)
}

func TestAgentOrchestratorStoreDeleteLogicalWithoutAllocationsIsIdempotent(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentCatalog)

	ctx := context.Background()
	store := database.NewAgentOrchestratorStoreWithDB(db)
	catalogStore := database.NewAgentCatalogStoreWithDB(db)
	owner := fixtureUUID().String()
	logical, err := catalogStore.CreateLogicalAgent(ctx, newLogicalAgentTestInstance(owner, "logical-"+fixtureUUID().String()))
	require.NoError(t, err)

	result, err := store.BeginLogicalAgentDeletion(ctx, logical.ID, owner)
	require.NoError(t, err)
	require.False(t, result.Pending)
	_, err = store.BeginLogicalAgentDeletion(ctx, logical.ID, owner)
	require.NoError(t, err)
}

func TestAgentOrchestratorStoreDeleteLogicalRepairsMissingTombstone(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentCatalog)

	ctx := context.Background()
	store := database.NewAgentOrchestratorStoreWithDB(db)
	catalogStore := database.NewAgentCatalogStoreWithDB(db)
	owner := fixtureUUID().String()
	logical, err := catalogStore.CreateLogicalAgent(ctx, newLogicalAgentTestInstance(owner, "logical-"+fixtureUUID().String()))
	require.NoError(t, err)

	// Simulate a stuck deletion: fence set, allocations already gone, no tombstone.
	deletionStartedAt := time.Now()
	_, err = db.Core.NewUpdate().Model(logical).
		Set("deletion_started_at = ?", deletionStartedAt).Set("public = FALSE").WherePK().Exec(ctx)
	require.NoError(t, err)

	result, err := store.BeginLogicalAgentDeletion(ctx, logical.ID, owner)
	require.NoError(t, err)
	require.False(t, result.Pending)
	require.False(t, result.Logical.DeletedAt.IsZero())

	instanceStore := database.NewAgentInstanceStoreWithDB(db)
	_, err = instanceStore.FindByID(ctx, logical.ID)
	require.Error(t, err)
}

func TestAgentInstanceStoreFindByIDWithDeletedReturnsTombstonedLogicalAgent(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID(t.Name())
	db := newFixtureStoreDB(t, sqlFixturesAgentCatalog)

	ctx := context.Background()
	instanceStore := database.NewAgentInstanceStoreWithDB(db)
	orchestratorStore := database.NewAgentOrchestratorStoreWithDB(db)
	catalogStore := database.NewAgentCatalogStoreWithDB(db)
	owner := fixtureUUID().String()
	logical, err := catalogStore.CreateLogicalAgent(ctx, newLogicalAgentTestInstance(owner, "logical-"+fixtureUUID().String()))
	require.NoError(t, err)

	_, err = orchestratorStore.BeginLogicalAgentDeletion(ctx, logical.ID, owner)
	require.NoError(t, err)

	_, err = instanceStore.FindByID(ctx, logical.ID)
	require.Error(t, err)
	tombstoned, err := instanceStore.FindByIDWithDeleted(ctx, logical.ID)
	require.NoError(t, err)
	require.Equal(t, logical.ID, tombstoned.ID)
	require.Equal(t, database.AgentInstanceKindLogical, tombstoned.Kind)
	require.False(t, tombstoned.DeletedAt.IsZero())
}

// TestAgentCatalogStoreDuplicateNameErrorMapping verifies business decisions and ordered SQL calls without PostgreSQL.
func TestAgentCatalogStoreDuplicateNameErrorMapping(t *testing.T) {
	t.Parallel()
	fixtureUUID := testutil.NewSQLFixtureUUID("TestAgentCatalogStoreCreateLogicalDuplicateNameIsFriendly")

	db := newFixtureStoreDB(t, sqlFixturesAgentCatalog)
	ctx := context.Background()
	store := database.NewAgentCatalogStoreWithDB(db)
	owner := fixtureUUID().String()
	name := "shared-logical-name"

	first := newLogicalAgentTestInstance(owner, "logical-"+fixtureUUID().String())
	first.Name = name
	_, err := store.CreateLogicalAgent(ctx, first)
	require.NoError(t, err)

	second := newLogicalAgentTestInstance(owner, "logical-"+fixtureUUID().String())
	second.Name = name
	_, err = store.CreateLogicalAgent(ctx, second)
	require.ErrorIs(t, err, errorx.ErrInstanceNameAlreadyExists)

	// A different owner may reuse the name.
	other := newLogicalAgentTestInstance(fixtureUUID().String(), "logical-"+fixtureUUID().String())
	other.Name = name
	_, err = store.CreateLogicalAgent(ctx, other)
	require.NoError(t, err)
}

// sqlFixturesAgentCatalog shares exact SQL and columns and decodes only the selected test.
var sqlFixturesAgentCatalog = testutil.NewSharedSQLFixtures(testutil.SQLFixtureDefinitions{
	Queries: map[string]string{
		"selectAgentInstances_9aaba55":   `SELECT "agent_instance"."id", "agent_instance"."template_id", "agent_instance"."user_uuid", "agent_instance"."type", "agent_instance"."content_id", "agent_instance"."publication_state", "agent_instance"."draft_public", "agent_instance"."public", "agent_instance"."name", "agent_instance"."description", "agent_instance"."built_in", "agent_instance"."metadata", "agent_instance"."deleted_at", "agent_instance"."kind", "agent_instance"."source", "agent_instance"."relay_agent_id", "agent_instance"."deletion_started_at", "agent_instance"."effective_mode", "agent_instance"."storage_policy", "agent_instance"."blueprint", "agent_instance"."blueprint_sha256", "agent_instance"."sandbox_provider", "agent_instance"."created_at", "agent_instance"."updated_at" FROM "agent_instances" AS "agent_instance" WHERE (id = 7) AND "agent_instance"."deleted_at" IS NULL FOR UPDATE`,
		"updateAgentInstances_9fdb864":   `UPDATE "agent_instances" AS "agent_instance" SET public = TRUE WHERE "agent_instance"."deleted_at" IS NULL AND ("agent_instance"."id" = 7) RETURNING *`,
		"selectAgentInstances_4f31ee7":   `SELECT "agent_instance"."id", "agent_instance"."template_id", "agent_instance"."user_uuid", "agent_instance"."type", "agent_instance"."content_id", "agent_instance"."publication_state", "agent_instance"."draft_public", "agent_instance"."public", "agent_instance"."name", "agent_instance"."description", "agent_instance"."built_in", "agent_instance"."metadata", "agent_instance"."deleted_at", "agent_instance"."kind", "agent_instance"."source", "agent_instance"."relay_agent_id", "agent_instance"."deletion_started_at", "agent_instance"."effective_mode", "agent_instance"."storage_policy", "agent_instance"."blueprint", "agent_instance"."blueprint_sha256", "agent_instance"."sandbox_provider", "agent_instance"."created_at", "agent_instance"."updated_at" FROM "agent_instances" AS "agent_instance" WHERE (id = 7) FOR UPDATE`,
		"selectAgentAllocations_834e8fe": `SELECT "agent_allocation"."id", "agent_allocation"."logical_instance_id", "agent_allocation"."actor_kind", "agent_allocation"."actor_id", "agent_allocation"."runtime_principal", "agent_allocation"."billing_owner", "agent_allocation"."resource_key", "agent_allocation"."deploy_id", "agent_allocation"."runtime_ref", "agent_allocation"."runtime_generation", "agent_allocation"."accepted_generation", "agent_allocation"."desired_state", "agent_allocation"."observed_state", "agent_allocation"."operation_sequence", "agent_allocation"."last_error", "agent_allocation"."idle_expires_at", "agent_allocation"."absolute_expires_at", "agent_allocation"."binding_ended_at", "agent_allocation"."resource_released_at", "agent_allocation"."created_at", "agent_allocation"."updated_at" FROM "agent_allocations" AS "agent_allocation" WHERE (logical_instance_id = 7 AND binding_ended_at IS NULL) ORDER BY agent_allocation.id ASC FOR UPDATE OF agent_allocation`,
		"updateAgentInstances_823398d":   `UPDATE "agent_instances" AS "agent_instance" SET public = FALSE, deletion_started_at = '{{timestamp}}', updated_at = '{{timestamp}}', deleted_at = '{{timestamp}}' WHERE "agent_instance"."deleted_at" IS NULL AND ("agent_instance"."id" = 7)`,
		"selectStatement_7827cd6":        `SELECT ai.*, (EXISTS(SELECT 1 FROM agent_shares ash WHERE ash.instance_id = ai.id)) AS is_shared FROM agent_instances AS ai WHERE (ai.deleted_at IS NULL) AND (ai.id = 7)`,
	},
	Columns: map[string][]string{
		"agentInstancesFields_f6737d4":             {"id", "template_id", "user_uuid", "type", "content_id", "publication_state", "draft_public", "public", "name", "description", "built_in", "metadata", "deleted_at", "kind", "source", "relay_agent_id", "deletion_started_at", "effective_mode", "storage_policy", "blueprint", "blueprint_sha256", "created_at", "updated_at"},
		"agentInstancesFields_ea6b174":             {"id", "template_id", "user_uuid", "type", "content_id", "publication_state", "draft_public", "public", "created_at", "updated_at", "name", "description", "built_in", "metadata", "deleted_at", "kind", "deletion_started_at", "effective_mode", "storage_policy", "blueprint", "blueprint_sha256", "source", "relay_agent_id"},
		"agentAllocationsFields_db3de35":           {"id", "logical_instance_id", "actor_kind", "actor_id", "runtime_principal", "billing_owner", "resource_key", "deploy_id", "runtime_generation", "accepted_generation", "desired_state", "observed_state", "operation_sequence", "last_error", "idle_expires_at", "absolute_expires_at", "binding_ended_at", "resource_released_at", "created_at", "updated_at"},
		"statementFields_1b77d8a":                  {"id", "template_id", "user_uuid", "type", "content_id", "publication_state", "draft_public", "public", "created_at", "updated_at", "name", "description", "built_in", "metadata", "deleted_at", "kind", "deletion_started_at", "effective_mode", "storage_policy", "blueprint", "blueprint_sha256", "source", "relay_agent_id", "is_shared"},
		"agentInstancesFields_0fec513_publication": {"id", "publication_state", "description", "deleted_at", "source", "relay_agent_id", "deletion_started_at", "created_at", "updated_at"},
	},
	Tests: map[string]map[string]string{
		"TestAgentCatalogStoreCreateLogical": {
			"default": `[
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'f273d98c-52b8-5f11-afe7-0e38adf953d0', 'csgclaw', 'logical-133fa17d-0d41-5e7c-9983-be6b6c58d77e', DEFAULT, FALSE, FALSE, 'logical-133fa17d-0d41-5e7c-9983-be6b6c58d77e', DEFAULT, FALSE, '{}', DEFAULT, 'logical', DEFAULT, DEFAULT, DEFAULT, 'read_only', 'none', '{\"image_id\":\"image:tag\"}', 'blueprint-hash', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"description\", \"deleted_at\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[7,"deployed",null,null,"platform",null,null,{"time":"2026-11-05T13:58:17.267936Z"},{"time":"2026-11-05T13:58:17.267936Z"}]],"columns_ref":"agentInstancesFields_0fec513_publication"}
]`,
		},
		"TestAgentCatalogStoreRejectsUpdateAfterDeletionStarts": {
			"default": `[
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '370c8b91-9282-52f2-87e8-afaa1cfa85c8', 'csgclaw', 'logical-a55d53aa-e7bf-5d8a-8e0d-083919026d96', DEFAULT, FALSE, FALSE, 'logical-a55d53aa-e7bf-5d8a-8e0d-083919026d96', DEFAULT, FALSE, '{}', DEFAULT, 'logical', DEFAULT, DEFAULT, DEFAULT, 'read_only', 'none', '{\"image_id\":\"image:tag\"}', 'blueprint-hash', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"description\", \"deleted_at\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[7,"deployed",null,null,"platform",null,null,{"time":"2026-11-05T13:58:17.40918Z"},{"time":"2026-11-05T13:58:17.40918Z"}]],"columns_ref":"agentInstancesFields_0fec513_publication"},
{"sql":"UPDATE \"agent_instances\" AS \"agent_instance\" SET deletion_started_at = '{{timestamp}}' WHERE \"agent_instance\".\"deleted_at\" IS NULL AND (\"agent_instance\".\"id\" = 7)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:17.411267+00:00"}],"affected":1},
{"tx":"begin"},
{"rows":[[7,0,"370c8b91-9282-52f2-87e8-afaa1cfa85c8","csgclaw","logical-a55d53aa-e7bf-5d8a-8e0d-083919026d96","deployed",false,false,"logical-a55d53aa-e7bf-5d8a-8e0d-083919026d96",null,false,{"text":"{}"},null,"logical","platform",null,{"time":"2026-11-05T13:58:17.411267Z"},"read_only","none",{"text":"{\"image_id\": \"image:tag\"}"},"blueprint-hash",{"time":"2026-11-05T13:58:17.40918Z"},{"time":"2026-11-05T13:58:17.40918Z"}]],"sql_ref":"selectAgentInstances_9aaba55","columns_ref":"agentInstancesFields_f6737d4"},
{"tx":"rollback"}
]`,
		},
		"TestAgentCatalogStoreUpdateLogicalIsLastWriteWins": {
			"default": `[
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '8c1d678a-4fdc-5b27-b49d-63e73f0eaecf', 'csgclaw', 'logical-ee90ec59-4158-5404-b070-9cff6ec2baed', DEFAULT, FALSE, FALSE, 'logical-ee90ec59-4158-5404-b070-9cff6ec2baed', DEFAULT, FALSE, '{}', DEFAULT, 'logical', DEFAULT, DEFAULT, DEFAULT, 'read_only', 'none', '{\"image_id\":\"image:tag\"}', 'blueprint-hash', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"description\", \"deleted_at\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[7,"deployed",null,null,"platform",null,null,{"time":"2026-11-05T13:58:17.347277Z"},{"time":"2026-11-05T13:58:17.347277Z"}]],"columns_ref":"agentInstancesFields_0fec513_publication"},
{"tx":"begin"},
{"rows":[[7,0,"8c1d678a-4fdc-5b27-b49d-63e73f0eaecf","csgclaw","logical-ee90ec59-4158-5404-b070-9cff6ec2baed","deployed",false,false,"logical-ee90ec59-4158-5404-b070-9cff6ec2baed",null,false,{"text":"{}"},null,"logical","platform",null,null,"read_only","none",{"text":"{\"image_id\": \"image:tag\"}"},"blueprint-hash",{"time":"2026-11-05T13:58:17.347277Z"},{"time":"2026-11-05T13:58:17.347277Z"}]],"sql_ref":"selectAgentInstances_9aaba55","columns_ref":"agentInstancesFields_f6737d4"},
{"rows":[[7,0,"8c1d678a-4fdc-5b27-b49d-63e73f0eaecf","csgclaw","logical-ee90ec59-4158-5404-b070-9cff6ec2baed","deployed",false,true,{"time":"2026-11-05T13:58:17.347277Z"},{"time":"2026-11-05T13:58:17.347277Z"},"logical-ee90ec59-4158-5404-b070-9cff6ec2baed",null,false,{"text":"{}"},null,"logical",null,"read_only","none",{"text":"{\"image_id\": \"image:tag\"}"},"blueprint-hash","platform",null]],"sql_ref":"updateAgentInstances_9fdb864","columns_ref":"agentInstancesFields_ea6b174"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[7,0,"8c1d678a-4fdc-5b27-b49d-63e73f0eaecf","csgclaw","logical-ee90ec59-4158-5404-b070-9cff6ec2baed","deployed",false,true,"logical-ee90ec59-4158-5404-b070-9cff6ec2baed",null,false,{"text":"{}"},null,"logical","platform",null,null,"read_only","none",{"text":"{\"image_id\": \"image:tag\"}"},"blueprint-hash",{"time":"2026-11-05T13:58:17.347277Z"},{"time":"2026-11-05T13:58:17.347277Z"}]],"sql_ref":"selectAgentInstances_9aaba55","columns_ref":"agentInstancesFields_f6737d4"},
{"rows":[[7,0,"8c1d678a-4fdc-5b27-b49d-63e73f0eaecf","csgclaw","logical-ee90ec59-4158-5404-b070-9cff6ec2baed","deployed",false,true,{"time":"2026-11-05T13:58:17.347277Z"},{"time":"2026-11-05T13:58:17.347277Z"},"logical-ee90ec59-4158-5404-b070-9cff6ec2baed",null,false,{"text":"{}"},null,"logical",null,"read_only","none",{"text":"{\"image_id\": \"image:tag\"}"},"blueprint-hash","platform",null]],"sql_ref":"updateAgentInstances_9fdb864","columns_ref":"agentInstancesFields_ea6b174"},
{"tx":"commit"}
]`,
		},
		"TestAgentInstanceStoreFindByIDWithDeletedReturnsTombstonedLogicalAgent": {
			"default": `[
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '6f3842fa-5e6a-58f0-8a97-2cadcb3bfdf5', 'csgclaw', 'logical-06c56bef-7138-58bb-a2af-c9f500c5efae', DEFAULT, FALSE, FALSE, 'logical-06c56bef-7138-58bb-a2af-c9f500c5efae', DEFAULT, FALSE, '{}', DEFAULT, 'logical', DEFAULT, DEFAULT, DEFAULT, 'read_only', 'none', '{\"image_id\":\"image:tag\"}', 'blueprint-hash', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"description\", \"deleted_at\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[7,"deployed",null,null,"platform",null,null,{"time":"2026-11-05T13:58:17.606715Z"},{"time":"2026-11-05T13:58:17.606715Z"}]],"columns_ref":"agentInstancesFields_0fec513_publication"},
{"tx":"begin"},
{"rows":[[7,0,"6f3842fa-5e6a-58f0-8a97-2cadcb3bfdf5","csgclaw","logical-06c56bef-7138-58bb-a2af-c9f500c5efae","deployed",false,false,"logical-06c56bef-7138-58bb-a2af-c9f500c5efae",null,false,{"text":"{}"},null,"logical","platform",null,null,"read_only","none",{"text":"{\"image_id\": \"image:tag\"}"},"blueprint-hash",{"time":"2026-11-05T13:58:17.606715Z"},{"time":"2026-11-05T13:58:17.606715Z"}]],"sql_ref":"selectAgentInstances_4f31ee7","columns_ref":"agentInstancesFields_f6737d4"},
{"sql_ref":"selectAgentAllocations_834e8fe","columns_ref":"agentAllocationsFields_db3de35"},
{"bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:17.610009+00:00"},{"kind":"timestamp","value":"2026-11-05 13:58:17.610009+00:00"},{"kind":"timestamp","value":"2026-11-05 13:58:17.610009+00:00"}],"affected":1,"sql_ref":"updateAgentInstances_823398d"},
{"tx":"commit"},
{"sql_ref":"selectStatement_7827cd6","columns_ref":"statementFields_1b77d8a"},
{"sql":"SELECT \"agent_instance\".\"id\", \"agent_instance\".\"template_id\", \"agent_instance\".\"user_uuid\", \"agent_instance\".\"type\", \"agent_instance\".\"content_id\", \"agent_instance\".\"publication_state\", \"agent_instance\".\"draft_public\", \"agent_instance\".\"public\", \"agent_instance\".\"name\", \"agent_instance\".\"description\", \"agent_instance\".\"built_in\", \"agent_instance\".\"metadata\", \"agent_instance\".\"deleted_at\", \"agent_instance\".\"kind\", \"agent_instance\".\"source\", \"agent_instance\".\"relay_agent_id\", \"agent_instance\".\"deletion_started_at\", \"agent_instance\".\"effective_mode\", \"agent_instance\".\"storage_policy\", \"agent_instance\".\"blueprint\", \"agent_instance\".\"blueprint_sha256\", \"agent_instance\".\"sandbox_provider\", \"agent_instance\".\"created_at\", \"agent_instance\".\"updated_at\" FROM \"agent_instances\" AS \"agent_instance\" WHERE (id = 7)","rows":[[7,0,"6f3842fa-5e6a-58f0-8a97-2cadcb3bfdf5","csgclaw","logical-06c56bef-7138-58bb-a2af-c9f500c5efae","deployed",false,false,"logical-06c56bef-7138-58bb-a2af-c9f500c5efae",null,false,{"text":"{}"},{"time":"2026-11-05T13:58:17.610009Z"},"logical","platform",null,{"time":"2026-11-05T13:58:17.610009Z"},"read_only","none",{"text":"{\"image_id\": \"image:tag\"}"},"blueprint-hash",{"time":"2026-11-05T13:58:17.606715Z"},{"time":"2026-11-05T13:58:17.610009Z"}]],"columns_ref":"agentInstancesFields_f6737d4"}
]`,
		},
		"TestAgentOrchestratorStoreDeleteLogicalRepairsMissingTombstone": {
			"default": `[
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'd64d5ac8-3207-570a-8dbf-0b9d9fa06ddb', 'csgclaw', 'logical-fae0d941-ce4d-52e0-8ed2-d71b87db285b', DEFAULT, FALSE, FALSE, 'logical-fae0d941-ce4d-52e0-8ed2-d71b87db285b', DEFAULT, FALSE, '{}', DEFAULT, 'logical', DEFAULT, DEFAULT, DEFAULT, 'read_only', 'none', '{\"image_id\":\"image:tag\"}', 'blueprint-hash', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"description\", \"deleted_at\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[7,"deployed",null,null,"platform",null,null,{"clock_offset_us":64270},{"clock_offset_us":64270}]],"columns_ref":"agentInstancesFields_0fec513_publication"},
{"sql":"UPDATE \"agent_instances\" AS \"agent_instance\" SET deletion_started_at = '{{timestamp}}', public = FALSE WHERE \"agent_instance\".\"deleted_at\" IS NULL AND (\"agent_instance\".\"id\" = 7)","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:17.539128+00:00"}],"affected":1},
{"tx":"begin"},
{"rows":[[7,0,"d64d5ac8-3207-570a-8dbf-0b9d9fa06ddb","csgclaw","logical-fae0d941-ce4d-52e0-8ed2-d71b87db285b","deployed",false,false,"logical-fae0d941-ce4d-52e0-8ed2-d71b87db285b",null,false,{"text":"{}"},null,"logical","platform",null,{"clock_offset_us":66133},"read_only","none",{"text":"{\"image_id\": \"image:tag\"}"},"blueprint-hash",{"clock_offset_us":64270},{"clock_offset_us":64270}]],"sql_ref":"selectAgentInstances_4f31ee7","columns_ref":"agentInstancesFields_f6737d4"},
{"sql":"SELECT \"agent_allocation_operation\".\"id\", \"agent_allocation_operation\".\"allocation_id\", \"agent_allocation_operation\".\"operation_sequence\", \"agent_allocation_operation\".\"operation_key\", \"agent_allocation_operation\".\"operation_type\", \"agent_allocation_operation\".\"status\", \"agent_allocation_operation\".\"runtime_generation\", \"agent_allocation_operation\".\"payload\", \"agent_allocation_operation\".\"workflow_id\", \"agent_allocation_operation\".\"dispatch_attempts\", \"agent_allocation_operation\".\"dispatch_lease_owner\", \"agent_allocation_operation\".\"dispatch_lease_expires_at\", \"agent_allocation_operation\".\"dispatched_at\", \"agent_allocation_operation\".\"completed_at\", \"agent_allocation_operation\".\"last_error\", \"agent_allocation_operation\".\"created_at\", \"agent_allocation_operation\".\"updated_at\" FROM \"agent_allocation_operations\" AS \"agent_allocation_operation\" JOIN agent_allocations AS allocation ON allocation.id = agent_allocation_operation.allocation_id WHERE (allocation.logical_instance_id = 7 AND allocation.binding_ended_at IS NULL) AND (agent_allocation_operation.operation_type = 'delete')","columns":["id","allocation_id","operation_sequence","operation_key","operation_type","status","runtime_generation","payload","workflow_id","dispatch_attempts","dispatch_lease_owner","dispatch_lease_expires_at","dispatched_at","completed_at","last_error","created_at","updated_at"]},
{"sql":"UPDATE \"agent_instances\" AS \"agent_instance\" SET \"deleted_at\" = '{{timestamp}}' WHERE (id = 7 AND kind = 'logical') AND \"agent_instance\".\"deleted_at\" IS NULL","bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:17.540986+00:00"}],"affected":1},
{"tx":"commit"},
{"sql_ref":"selectStatement_7827cd6","columns_ref":"statementFields_1b77d8a"}
]`,
		},
		"TestAgentOrchestratorStoreDeleteLogicalWithoutAllocationsIsIdempotent": {
			"default": `[
{"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, 'f4988a0e-e75d-5e70-8d69-c315f05c7796', 'csgclaw', 'logical-c33484f1-b1bd-5003-a66b-d4ff3d2cb6ac', DEFAULT, FALSE, FALSE, 'logical-c33484f1-b1bd-5003-a66b-d4ff3d2cb6ac', DEFAULT, FALSE, '{}', DEFAULT, 'logical', DEFAULT, DEFAULT, DEFAULT, 'read_only', 'none', '{\"image_id\":\"image:tag\"}', 'blueprint-hash', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"description\", \"deleted_at\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"sandbox_provider\", \"created_at\", \"updated_at\"","rows":[[7,"deployed",null,null,"platform",null,null,{"clock_offset_us":51188},{"clock_offset_us":51188}]],"columns_ref":"agentInstancesFields_0fec513_publication"},
{"tx":"begin"},
{"rows":[[7,0,"f4988a0e-e75d-5e70-8d69-c315f05c7796","csgclaw","logical-c33484f1-b1bd-5003-a66b-d4ff3d2cb6ac","deployed",false,false,"logical-c33484f1-b1bd-5003-a66b-d4ff3d2cb6ac",null,false,{"text":"{}"},null,"logical","platform",null,null,"read_only","none",{"text":"{\"image_id\": \"image:tag\"}"},"blueprint-hash",{"clock_offset_us":51188},{"clock_offset_us":51188}]],"sql_ref":"selectAgentInstances_4f31ee7","columns_ref":"agentInstancesFields_f6737d4"},
{"sql_ref":"selectAgentAllocations_834e8fe","columns_ref":"agentAllocationsFields_db3de35"},
{"bindings":[{"kind":"timestamp","value":"2026-11-05 13:58:17.468987+00:00"},{"kind":"timestamp","value":"2026-11-05 13:58:17.468987+00:00"},{"kind":"timestamp","value":"2026-11-05 13:58:17.468987+00:00"}],"affected":1,"sql_ref":"updateAgentInstances_823398d"},
{"tx":"commit"},
{"tx":"begin"},
{"rows":[[7,0,"f4988a0e-e75d-5e70-8d69-c315f05c7796","csgclaw","logical-c33484f1-b1bd-5003-a66b-d4ff3d2cb6ac","deployed",false,false,"logical-c33484f1-b1bd-5003-a66b-d4ff3d2cb6ac",null,false,{"text":"{}"},{"clock_offset_us":54064},"logical","platform",null,{"clock_offset_us":54064},"read_only","none",{"text":"{\"image_id\": \"image:tag\"}"},"blueprint-hash",{"clock_offset_us":51188},{"clock_offset_us":54064}]],"sql_ref":"selectAgentInstances_4f31ee7","columns_ref":"agentInstancesFields_f6737d4"},
{"tx":"commit"}
]`,
		},
		"TestAgentCatalogStoreDuplicateNameErrorMapping": {
			"default": `[
{"rows":[[7,"deployed",null,null,"platform",null,null,{"clock_offset_us":44999},{"clock_offset_us":44999}]],"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '92af693a-7eeb-5be5-ac46-88f2a82b994b', 'csgclaw', 'logical-017e4f4b-22f6-5593-8560-0daa50462fc2', DEFAULT, FALSE, FALSE, 'shared-logical-name', DEFAULT, FALSE, '{}', DEFAULT, 'logical', DEFAULT, DEFAULT, DEFAULT, 'read_only', 'none', '{\"image_id\":\"image:tag\"}', 'blueprint-hash', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"description\", \"deleted_at\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"sandbox_provider\", \"created_at\", \"updated_at\"","columns_ref":"agentInstancesFields_0fec513_publication"},
{"columns":["error","publication_state"],"error":"ERROR: duplicate key value violates unique constraint \"agent_instances_live_owner_kind_name\" (SQLSTATE=23505)","sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '92af693a-7eeb-5be5-ac46-88f2a82b994b', 'csgclaw', 'logical-8d1c268a-f7b2-5cde-98e1-0d81baeddb7e', DEFAULT, FALSE, FALSE, 'shared-logical-name', DEFAULT, FALSE, '{}', DEFAULT, 'logical', DEFAULT, DEFAULT, DEFAULT, 'read_only', 'none', '{\"image_id\":\"image:tag\"}', 'blueprint-hash', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"description\", \"deleted_at\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"sandbox_provider\", \"created_at\", \"updated_at\"","pg_error":{"S":"ERROR","C":"23505","M":"duplicate key value violates unique constraint \"agent_instances_live_owner_kind_name\"","t":"agent_instances","n":"agent_instances_live_owner_kind_name"}},
{"rows":[[9,"deployed",null,null,"platform",null,null,{"clock_offset_us":48296},{"clock_offset_us":48296}]],"sql":"INSERT INTO \"agent_instances\" (\"id\", \"template_id\", \"user_uuid\", \"type\", \"content_id\", \"publication_state\", \"draft_public\", \"public\", \"name\", \"description\", \"built_in\", \"metadata\", \"deleted_at\", \"kind\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"effective_mode\", \"storage_policy\", \"blueprint\", \"blueprint_sha256\", \"sandbox_provider\", \"created_at\", \"updated_at\") VALUES (DEFAULT, 0, '32eacf38-5ddb-5484-8d07-ee9c39100132', 'csgclaw', 'logical-83ea18dc-35e5-5c68-9370-3cf576be06cc', DEFAULT, FALSE, FALSE, 'shared-logical-name', DEFAULT, FALSE, '{}', DEFAULT, 'logical', DEFAULT, DEFAULT, DEFAULT, 'read_only', 'none', '{\"image_id\":\"image:tag\"}', 'blueprint-hash', DEFAULT, DEFAULT, DEFAULT) RETURNING \"id\", \"publication_state\", \"description\", \"deleted_at\", \"source\", \"relay_agent_id\", \"deletion_started_at\", \"sandbox_provider\", \"created_at\", \"updated_at\"","columns_ref":"agentInstancesFields_0fec513_publication"}
]`,
		},
	},
})

// TestAgentCatalogStoreUpdateLogicalSwapsBlueprint checks the definition swap is written with the
// metadata only for a deployed agent that has not changed since the definition was resolved.
func TestAgentCatalogStoreUpdateLogicalSwapsBlueprint(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	revision := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	metadata := map[string]any{"template_name": "publisher/private"}
	update := func(expected time.Time) database.UpdateLogicalAgentInput {
		return database.UpdateLogicalAgentInput{
			LogicalInstanceID: 1, OwnerUUID: "owner", Metadata: &metadata,
			Blueprint: &database.LogicalBlueprintUpdate{
				Blueprint: map[string]any{"image_id": "image:new"}, SHA256: "new-sha", StoragePolicy: "none", ExpectedUpdatedAt: expected,
			},
		}
	}
	lockedRow := func(state string, updatedAt time.Time) *sqlmock.Rows {
		return sqlmock.NewRows([]string{"id", "user_uuid", "kind", "publication_state", "updated_at"}).
			AddRow(1, "owner", database.AgentInstanceKindLogical, state, updatedAt)
	}

	t.Run("swaps blueprint and metadata in one write", func(t *testing.T) {
		core, mock := testutil.NewMockBunDB(t, sqlmock.QueryMatcherRegexp)
		store := database.NewAgentCatalogStoreWithDB(&database.DB{Operator: database.Operator{Core: core}, BunDB: core})
		mock.ExpectBegin()
		mock.ExpectQuery(`FOR UPDATE`).WillReturnRows(lockedRow("deployed", revision))
		mock.ExpectQuery(`UPDATE "agent_instances".*blueprint = '\{"image_id":"image:new"\}', blueprint_sha256 = 'new-sha', storage_policy = 'none'.*metadata = `).
			WillReturnRows(sqlmock.NewRows([]string{"id", "blueprint_sha256"}).AddRow(1, "new-sha"))
		mock.ExpectCommit()

		updated, err := store.UpdateLogical(ctx, update(revision))

		require.NoError(t, err)
		require.Equal(t, "new-sha", updated.BlueprintSHA256)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a changed agent conflicts without writing", func(t *testing.T) {
		core, mock := testutil.NewMockBunDB(t, sqlmock.QueryMatcherRegexp)
		store := database.NewAgentCatalogStoreWithDB(&database.DB{Operator: database.Operator{Core: core}, BunDB: core})
		mock.ExpectBegin()
		mock.ExpectQuery(`FOR UPDATE`).WillReturnRows(lockedRow("deployed", revision.Add(time.Second)))
		mock.ExpectRollback()

		_, err := store.UpdateLogical(ctx, update(revision))

		require.ErrorIs(t, err, errorx.ErrAgentAllocationLifecycleConflict)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("an undeployed agent conflicts without writing", func(t *testing.T) {
		core, mock := testutil.NewMockBunDB(t, sqlmock.QueryMatcherRegexp)
		store := database.NewAgentCatalogStoreWithDB(&database.DB{Operator: database.Operator{Core: core}, BunDB: core})
		mock.ExpectBegin()
		mock.ExpectQuery(`FOR UPDATE`).WillReturnRows(lockedRow("undeployed", revision))
		mock.ExpectRollback()

		_, err := store.UpdateLogical(ctx, update(revision))

		require.ErrorIs(t, err, errorx.ErrAgentAllocationLifecycleConflict)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// TestBeginSubstrateRuntimeDeletion checks that only a deployed, or already
// deleting, runtime agent on Agent Substrate of the owner is marked deleting,
// and that it becomes private at once: only a deployed row may be public.
func TestBeginSubstrateRuntimeDeletion(t *testing.T) {
	t.Parallel()
	core, mock := testutil.NewMockBunDB(t, sqlmock.QueryMatcherEqual)
	db := &database.DB{Operator: database.Operator{Core: core}, BunDB: core}
	ctx := context.Background()
	catalog := database.NewAgentCatalogStoreWithDB(db)
	const begin = `UPDATE "agent_instances" AS "agent_instance" SET publication_state = 'deleting', public = FALSE, updated_at = CURRENT_TIMESTAMP WHERE (id = 7 AND user_uuid = 'owner' AND kind = 'runtime' AND sandbox_provider = 'agent_substrate' AND publication_state IN ('deployed', 'deleting') AND deleted_at IS NULL) AND "agent_instance"."deleted_at" IS NULL`
	mock.ExpectExec(begin).WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, catalog.BeginSubstrateRuntimeDeletion(ctx, 7, "owner"))
	mock.ExpectExec(begin).WillReturnResult(sqlmock.NewResult(0, 0))
	require.ErrorIs(t, catalog.BeginSubstrateRuntimeDeletion(ctx, 7, "owner"), errorx.ErrAgentAllocationLifecycleConflict)
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestListStaleSubstrateRuntimeDeletions checks the sweeper's query: deleting
// Agent Substrate runtime rows older than the cutoff with a recorded actor,
// paged by id.
func TestListStaleSubstrateRuntimeDeletions(t *testing.T) {
	t.Parallel()
	core, mock := testutil.NewMockBunDB(t, sqlmock.QueryMatcherEqual)
	db := &database.DB{Operator: database.Operator{Core: core}, BunDB: core}
	ctx := context.Background()
	catalog := database.NewAgentCatalogStoreWithDB(db)
	cutoff := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mock.ExpectQuery(`SELECT "agent_instance"."id", "agent_instance"."template_id", "agent_instance"."user_uuid", "agent_instance"."type", "agent_instance"."content_id", "agent_instance"."publication_state", "agent_instance"."draft_public", "agent_instance"."public", "agent_instance"."name", "agent_instance"."description", "agent_instance"."built_in", "agent_instance"."metadata", "agent_instance"."deleted_at", "agent_instance"."kind", "agent_instance"."source", "agent_instance"."relay_agent_id", "agent_instance"."deletion_started_at", "agent_instance"."effective_mode", "agent_instance"."storage_policy", "agent_instance"."blueprint", "agent_instance"."blueprint_sha256", "agent_instance"."sandbox_provider", "agent_instance"."created_at", "agent_instance"."updated_at" FROM "agent_instances" AS "agent_instance" WHERE (kind = 'runtime' AND sandbox_provider = 'agent_substrate' AND publication_state = 'deleting' AND updated_at < '2026-01-01 00:00:00+00:00') AND (metadata -> 'substrate' IS NOT NULL) AND "agent_instance"."deleted_at" IS NULL ORDER BY "updated_at" ASC, "id" ASC LIMIT 50`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "publication_state"}).AddRow(11, "deleting"))
	rows, err := catalog.ListStaleSubstrateRuntimeDeletions(ctx, cutoff, 50)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, int64(11), rows[0].ID)
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestClaimSubstrateRuntimeDeletion checks that only a deleting row not
// attempted since the cutoff is claimed.
func TestClaimSubstrateRuntimeDeletion(t *testing.T) {
	t.Parallel()
	core, mock := testutil.NewMockBunDB(t, sqlmock.QueryMatcherEqual)
	db := &database.DB{Operator: database.Operator{Core: core}, BunDB: core}
	catalog := database.NewAgentCatalogStoreWithDB(db)
	cutoff := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	const claim = `UPDATE "agent_instances" AS "agent_instance" SET updated_at = '2026-01-01 00:05:00+00:00' WHERE (id = 7 AND kind = 'runtime' AND sandbox_provider = 'agent_substrate' AND publication_state = 'deleting' AND updated_at < '2026-01-01 00:00:00+00:00' AND deleted_at IS NULL) AND "agent_instance"."deleted_at" IS NULL`
	for _, affected := range []int64{1, 0} {
		mock.ExpectExec(claim).WillReturnResult(sqlmock.NewResult(0, affected))
		claimed, err := catalog.ClaimSubstrateRuntimeDeletion(context.Background(), 7, cutoff, cutoff.Add(5*time.Minute))
		require.NoError(t, err)
		require.Equal(t, affected == 1, claimed)
	}
	mock.ExpectExec(claim).WillReturnError(errors.New("database unavailable"))
	_, err := catalog.ClaimSubstrateRuntimeDeletion(context.Background(), 7, cutoff, cutoff.Add(5*time.Minute))
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestAgentInstanceUpdateKeepsThePublicationState checks that a save matches
// only the state the caller read and never writes it, so it cannot undo a
// deletion that started meanwhile. A public save that lost to a delete is a
// conflict: it neither publishes the deleting row nor hits the check that only
// deployed rows are public.
func TestAgentInstanceUpdateKeepsThePublicationState(t *testing.T) {
	t.Parallel()
	for state, where := range map[types.AgentPublicationState]string{
		types.AgentPublicationStateDeployed: "deployed",
		"":                                  "deployed",
	} {
		for _, affected := range []int64{1, 0} {
			core, mock := testutil.NewMockBunDB(t, sqlmock.QueryMatcherFunc(func(expected, actual string) error {
				set, _, _ := strings.Cut(actual, " WHERE ")
				if strings.Contains(set, "publication_state") || !strings.Contains(actual, expected) {
					return errors.New(actual)
				}
				return nil
			}))
			db := &database.DB{Operator: database.Operator{Core: core}, BunDB: core}
			mock.ExpectExec("publication_state = '" + where + "'").WillReturnResult(sqlmock.NewResult(0, affected))
			err := database.NewAgentInstanceStoreWithDB(db).Update(context.Background(), &database.AgentInstance{ID: 7, Name: "n", Public: true, PublicationState: state})
			if affected == 1 {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, errorx.ErrAgentAllocationLifecycleConflict)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		}
	}
}

func TestFinishSubstrateCreate(t *testing.T) {
	t.Parallel()
	const update = `UPDATE "agent_instances" AS "agent_instance" SET name = 'n', description = 'd', public = TRUE, metadata = '{"a":"b"}', template_id = 3, built_in = FALSE, effective_mode = 'read_write', storage_policy = 'rw', publication_state = 'deployed', updated_at = CURRENT_TIMESTAMP WHERE (id = 7 AND user_uuid = 'u1' AND kind = 'runtime' AND sandbox_provider = 'agent_substrate' AND publication_state = 'deploying' AND deleted_at IS NULL) AND "agent_instance"."deleted_at" IS NULL`
	mode, policy := "read_write", "rw"
	row := func() *database.AgentInstance {
		return &database.AgentInstance{ID: 7, UserUUID: "u1", Name: "n", Description: "d", Public: true, Metadata: map[string]any{"a": "b"}, TemplateID: 3, EffectiveMode: &mode, StoragePolicy: &policy}
	}
	for _, tc := range []struct {
		name     string
		affected int64
		check    func(*testing.T, error)
	}{
		{name: "saves the reserved row", affected: 1, check: func(t *testing.T, err error) { require.NoError(t, err) }},
		{name: "an abandoned create conflicts", affected: 0, check: func(t *testing.T, err error) {
			require.True(t, errors.Is(err, errorx.ErrAgentAllocationLifecycleConflict), "err = %v", err)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core, mock := testutil.NewMockBunDB(t, sqlmock.QueryMatcherEqual)
			db := &database.DB{Operator: database.Operator{Core: core}, BunDB: core}
			mock.ExpectExec(update).WillReturnResult(sqlmock.NewResult(0, tc.affected))
			tc.check(t, database.NewAgentCatalogStoreWithDB(db).FinishSubstrateCreate(context.Background(), row()))
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestAbandonSubstrateCreate(t *testing.T) {
	t.Parallel()
	const update = `UPDATE "agent_instances" AS "agent_instance" SET publication_state = 'deleting', name = NULL, updated_at = CURRENT_TIMESTAMP WHERE (id = 7 AND kind = 'runtime' AND sandbox_provider = 'agent_substrate' AND publication_state = 'deploying' AND deleted_at IS NULL) AND (COALESCE(metadata -> 'substrate' ->> 'uid', '') = '' AND COALESCE(metadata -> 'substrate' ->> 'create_id', '') <> '') AND (NOT (COALESCE(metadata -> 'substrate' ->> 'draft_run', '') = 'true')) AND "agent_instance"."deleted_at" IS NULL`
	for _, tc := range []struct {
		name     string
		affected int64
		wantErr  bool
	}{
		{name: "marks the pending create deleting", affected: 1},
		{name: "a finished create conflicts", affected: 0, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core, mock := testutil.NewMockBunDB(t, sqlmock.QueryMatcherEqual)
			db := &database.DB{Operator: database.Operator{Core: core}, BunDB: core}
			mock.ExpectExec(update).WillReturnResult(sqlmock.NewResult(0, tc.affected))
			err := database.NewAgentCatalogStoreWithDB(db).AbandonSubstrateCreate(context.Background(), 7)
			if tc.wantErr {
				require.True(t, errors.Is(err, errorx.ErrAgentAllocationLifecycleConflict), "err = %v", err)
			} else {
				require.NoError(t, err)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestListStaleSubstrateCreates(t *testing.T) {
	t.Parallel()
	core, mock := testutil.NewMockBunDB(t, sqlmock.QueryMatcherEqual)
	db := &database.DB{Operator: database.Operator{Core: core}, BunDB: core}
	cutoff := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mock.ExpectQuery(`SELECT "agent_instance"."id", "agent_instance"."template_id", "agent_instance"."user_uuid", "agent_instance"."type", "agent_instance"."content_id", "agent_instance"."publication_state", "agent_instance"."draft_public", "agent_instance"."public", "agent_instance"."name", "agent_instance"."description", "agent_instance"."built_in", "agent_instance"."metadata", "agent_instance"."deleted_at", "agent_instance"."kind", "agent_instance"."source", "agent_instance"."relay_agent_id", "agent_instance"."deletion_started_at", "agent_instance"."effective_mode", "agent_instance"."storage_policy", "agent_instance"."blueprint", "agent_instance"."blueprint_sha256", "agent_instance"."sandbox_provider", "agent_instance"."created_at", "agent_instance"."updated_at" FROM "agent_instances" AS "agent_instance" WHERE (id > 10 AND kind = 'runtime' AND sandbox_provider = 'agent_substrate' AND publication_state = 'deploying' AND updated_at < '2026-01-01 00:00:00+00:00') AND (COALESCE(metadata -> 'substrate' ->> 'uid', '') = '' AND COALESCE(metadata -> 'substrate' ->> 'create_id', '') <> '') AND "agent_instance"."deleted_at" IS NULL ORDER BY "id" ASC LIMIT 50`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "publication_state"}).AddRow(11, "deploying"))
	rows, err := database.NewAgentCatalogStoreWithDB(db).ListStaleSubstrateCreates(context.Background(), 10, cutoff, 50)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, int64(11), rows[0].ID)
	require.NoError(t, mock.ExpectationsWereMet())
}

// A draft run records its Agent Substrate create on the claimed draft row;
// a draft changed meanwhile conflicts.
func TestRecordSubstrateDraftCreate(t *testing.T) {
	t.Parallel()
	const update = `UPDATE "agent_instances" AS "agent_instance" SET metadata = jsonb_set(COALESCE(metadata, '{}'::jsonb), '{substrate}', '{"actor_name":"box","create_id":"c-1","draft_run":true}'::jsonb), sandbox_provider = 'agent_substrate', updated_at = CURRENT_TIMESTAMP WHERE (id = 7 AND user_uuid = 'u1' AND kind = 'runtime' AND content_id = 'box' AND publication_state = 'deploying' AND deleted_at IS NULL) AND "agent_instance"."deleted_at" IS NULL`
	ref := map[string]any{"actor_name": "box", "create_id": "c-1", "draft_run": true}
	for _, tc := range []struct {
		name     string
		affected int64
		wantErr  bool
	}{
		{name: "records the pending create", affected: 1},
		{name: "a changed draft conflicts", affected: 0, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core, mock := testutil.NewMockBunDB(t, sqlmock.QueryMatcherEqual)
			db := &database.DB{Operator: database.Operator{Core: core}, BunDB: core}
			mock.ExpectExec(update).WillReturnResult(sqlmock.NewResult(0, tc.affected))
			err := database.NewAgentCatalogStoreWithDB(db).RecordSubstrateDraftCreate(context.Background(), 7, "u1", "box", ref)
			if tc.wantErr {
				require.True(t, errors.Is(err, errorx.ErrAgentAllocationLifecycleConflict), "err = %v", err)
			} else {
				require.NoError(t, err)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// A draft run's cleaned up create returns the draft to undeployed with its
// default provider; a run that finished meanwhile conflicts.
func TestReturnSubstrateDraft(t *testing.T) {
	t.Parallel()
	const update = `UPDATE "agent_instances" AS "agent_instance" SET publication_state = 'undeployed', metadata = metadata - 'substrate', sandbox_provider = 'agent_sandbox', updated_at = CURRENT_TIMESTAMP WHERE (id = 7 AND kind = 'runtime' AND sandbox_provider = 'agent_substrate' AND publication_state IN ('deploying', 'needs_reconciliation') AND deleted_at IS NULL) AND (COALESCE(metadata -> 'substrate' ->> 'uid', '') = '' AND COALESCE(metadata -> 'substrate' ->> 'create_id', '') <> '') AND (COALESCE(metadata -> 'substrate' ->> 'draft_run', '') = 'true') AND "agent_instance"."deleted_at" IS NULL`
	provider := string(types.AgentSandboxProviderAgentSandbox)
	for _, tc := range []struct {
		name     string
		affected int64
		wantErr  bool
	}{
		{name: "returns the draft", affected: 1},
		{name: "a finished run conflicts", affected: 0, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core, mock := testutil.NewMockBunDB(t, sqlmock.QueryMatcherEqual)
			db := &database.DB{Operator: database.Operator{Core: core}, BunDB: core}
			mock.ExpectExec(update).WillReturnResult(sqlmock.NewResult(0, tc.affected))
			err := database.NewAgentCatalogStoreWithDB(db).ReturnSubstrateDraft(context.Background(), 7, &provider)
			if tc.wantErr {
				require.True(t, errors.Is(err, errorx.ErrAgentAllocationLifecycleConflict), "err = %v", err)
			} else {
				require.NoError(t, err)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestListSubstrateDraftReconciliations(t *testing.T) {
	t.Parallel()
	core, mock := testutil.NewMockBunDB(t, sqlmock.QueryMatcherEqual)
	db := &database.DB{Operator: database.Operator{Core: core}, BunDB: core}
	cutoff := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mock.ExpectQuery(`SELECT "agent_instance"."id", "agent_instance"."template_id", "agent_instance"."user_uuid", "agent_instance"."type", "agent_instance"."content_id", "agent_instance"."publication_state", "agent_instance"."draft_public", "agent_instance"."public", "agent_instance"."name", "agent_instance"."description", "agent_instance"."built_in", "agent_instance"."metadata", "agent_instance"."deleted_at", "agent_instance"."kind", "agent_instance"."source", "agent_instance"."relay_agent_id", "agent_instance"."deletion_started_at", "agent_instance"."effective_mode", "agent_instance"."storage_policy", "agent_instance"."blueprint", "agent_instance"."blueprint_sha256", "agent_instance"."sandbox_provider", "agent_instance"."created_at", "agent_instance"."updated_at" FROM "agent_instances" AS "agent_instance" WHERE (id > 10 AND kind = 'runtime' AND sandbox_provider = 'agent_substrate' AND publication_state = 'needs_reconciliation' AND updated_at < '2026-01-01 00:00:00+00:00') AND (COALESCE(metadata -> 'substrate' ->> 'uid', '') = '' AND COALESCE(metadata -> 'substrate' ->> 'create_id', '') <> '') AND (COALESCE(metadata -> 'substrate' ->> 'draft_run', '') = 'true') AND "agent_instance"."deleted_at" IS NULL ORDER BY "id" ASC LIMIT 50`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "publication_state"}).AddRow(11, "needs_reconciliation"))
	rows, err := database.NewAgentCatalogStoreWithDB(db).ListSubstrateDraftReconciliations(context.Background(), 10, cutoff, 50)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, int64(11), rows[0].ID)
	require.NoError(t, mock.ExpectationsWereMet())
}
