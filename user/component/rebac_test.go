package component

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockrebac "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rebac"
	mockdatabase "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/workhub"
	"opencsg.com/csghub-server/common/types"
)

// TestEnsureNamespaceRelationshipWritesUserOwner verifies personal namespaces receive an owner tuple.
func TestEnsureNamespaceRelationshipWritesUserOwner(t *testing.T) {
	ctx := context.Background()
	authorizer := mockrebac.NewMockAuthorizer(t)
	relationship := rebac.Relationship{
		Subject:  rebac.UserSubject("user-uuid"),
		Relation: rebac.RelationOwner,
		Object:   rebac.NamespaceObject("namespace-uuid"),
	}
	authorizer.EXPECT().Check(ctx, rebac.CheckRequest{
		Subject: relationship.Subject, Relation: relationship.Relation, Object: relationship.Object,
		Consistency: rebac.ConsistencyHigher,
	}).Return(rebac.Decision{Allowed: false}, nil).Once()
	authorizer.EXPECT().Write(ctx, []rebac.Relationship{relationship}).Return(nil).Once()

	err := ensureNamespaceRelationship(ctx, authorizer, database.Namespace{
		Path: "alice", UUID: "namespace-uuid", NamespaceType: database.UserNamespace,
	}, "user-uuid")
	require.NoError(t, err)
}

// TestEnsureNamespaceRelationshipWritesOrganization verifies organization namespaces receive an organization tuple.
func TestEnsureNamespaceRelationshipWritesOrganization(t *testing.T) {
	ctx := context.Background()
	authorizer := mockrebac.NewMockAuthorizer(t)
	relationship := rebac.Relationship{
		Subject:  rebac.NewSubject(rebac.ObjectTypeOrganization, "organization-uuid"),
		Relation: rebac.RelationOrganization,
		Object:   rebac.NamespaceObject("namespace-uuid"),
	}
	authorizer.EXPECT().Check(ctx, rebac.CheckRequest{
		Subject: relationship.Subject, Relation: relationship.Relation, Object: relationship.Object,
		Consistency: rebac.ConsistencyHigher,
	}).Return(rebac.Decision{Allowed: false}, nil).Once()
	authorizer.EXPECT().Write(ctx, []rebac.Relationship{relationship}).Return(nil).Once()

	err := ensureNamespaceRelationship(ctx, authorizer, database.Namespace{
		Path: "acme", UUID: "namespace-uuid", NamespaceType: database.OrgNamespace,
	}, "organization-uuid")
	require.NoError(t, err)
}

// TestEnsureUserObjectOwnerRelationshipWritesOwner verifies a user object receives its owner tuple.
func TestEnsureUserObjectOwnerRelationshipWritesOwner(t *testing.T) {
	ctx := context.Background()
	authorizer := mockrebac.NewMockAuthorizer(t)
	relationship := rebac.Relationship{
		Subject: rebac.UserSubject("user-uuid"), Relation: rebac.RelationOwner, Object: rebac.UserObject("user-uuid"),
	}
	authorizer.EXPECT().Check(ctx, rebac.CheckRequest{
		Subject: relationship.Subject, Relation: relationship.Relation, Object: relationship.Object,
		Consistency: rebac.ConsistencyHigher,
	}).Return(rebac.Decision{Allowed: false}, nil).Once()
	authorizer.EXPECT().Write(ctx, []rebac.Relationship{relationship}).Return(nil).Once()

	require.NoError(t, ensureUserObjectOwnerRelationship(ctx, authorizer, "user-uuid"))
}

// TestDeleteUserObjectOwnerRelationshipDeletesOwner verifies a user object owner tuple is removed.
func TestDeleteUserObjectOwnerRelationshipDeletesOwner(t *testing.T) {
	ctx := context.Background()
	authorizer := mockrebac.NewMockAuthorizer(t)
	relationship := rebac.Relationship{
		Subject: rebac.UserSubject("user-uuid"), Relation: rebac.RelationOwner, Object: rebac.UserObject("user-uuid"),
	}
	authorizer.EXPECT().Check(ctx, rebac.CheckRequest{
		Subject: relationship.Subject, Relation: relationship.Relation, Object: relationship.Object,
		Consistency: rebac.ConsistencyHigher,
	}).Return(rebac.Decision{Allowed: true}, nil).Once()
	authorizer.EXPECT().Delete(ctx, []rebac.Relationship{relationship}).Return(nil).Once()

	require.NoError(t, deleteUserObjectOwnerRelationship(ctx, authorizer, relationship))
}

// TestLoadUserRepositoryRelationshipsResolvesPersonalAndOrganizationRepositories verifies bulk deletion preserves namespace ownership semantics.
func TestLoadUserRepositoryRelationshipsResolvesPersonalAndOrganizationRepositories(t *testing.T) {
	ctx := context.Background()
	repoStore := mockdatabase.NewMockRepoStore(t)
	namespaceStore := mockdatabase.NewMockNamespaceStore(t)
	organizationStore := mockdatabase.NewMockOrgStore(t)
	user := database.User{ID: 7, Username: "alice", UUID: "alice-uuid"}
	organizationUUID := uuid.MustParse("33333333-3333-3333-3333-333333333333")
	repositories := []database.Repository{
		{ID: 41, Path: "alice/personal"},
		{ID: 42, Path: "acme/shared"},
	}

	repoStore.EXPECT().ByUser(ctx, user.ID, 1000, 0).Return(repositories, nil).Once()
	repoStore.EXPECT().ByUser(ctx, user.ID, 1000, 1).Return([]database.Repository{}, nil).Once()
	namespaceStore.EXPECT().FindByPath(ctx, "alice").Return(database.Namespace{
		Path: "alice", NamespaceType: database.UserNamespace, User: database.User{UUID: user.UUID},
	}, nil).Once()
	namespaceStore.EXPECT().FindByPath(ctx, "acme").Return(database.Namespace{
		Path: "acme", NamespaceType: database.OrgNamespace,
	}, nil).Once()
	organizationStore.EXPECT().FindByPath(ctx, "acme").Return(database.Organization{UUID: organizationUUID}, nil).Once()

	gotRepositories, relationships, err := loadUserRepositoryRelationships(
		ctx, repoStore, namespaceStore, organizationStore, user,
	)
	require.NoError(t, err)
	require.Equal(t, repositories, gotRepositories)
	require.Equal(t, []rebac.Relationship{
		{Subject: rebac.UserSubject(user.UUID), Relation: rebac.RelationOwner, Object: rebac.RepositoryObject(41)},
		{
			Subject:  rebac.NewSubject(rebac.ObjectTypeOrganization, organizationUUID.String()),
			Relation: rebac.RelationOrganization,
			Object:   rebac.RepositoryObject(42),
		},
	}, relationships)
}

// TestLoadUserRepositoryRelationshipsResolvesDeletedPersonalNamespace verifies retained repositories can be cleaned after account soft deletion.
func TestLoadUserRepositoryRelationshipsResolvesDeletedPersonalNamespace(t *testing.T) {
	ctx := context.Background()
	repoStore := mockdatabase.NewMockRepoStore(t)
	namespaceStore := mockdatabase.NewMockNamespaceStore(t)
	user := database.User{ID: 7, Username: "alice", UUID: "alice-uuid"}
	repository := database.Repository{ID: 41, Path: "alice/personal"}

	repoStore.EXPECT().ByUser(ctx, user.ID, 1000, 0).Return([]database.Repository{repository}, nil).Once()
	repoStore.EXPECT().ByUser(ctx, user.ID, 1000, 1).Return([]database.Repository{}, nil).Once()
	namespaceStore.EXPECT().FindByPath(ctx, "alice").Return(database.Namespace{}, errors.New("namespace deleted")).Once()

	_, relationships, err := loadUserRepositoryRelationships(ctx, repoStore, namespaceStore, nil, user)
	require.NoError(t, err)
	require.Equal(t, []rebac.Relationship{{
		Subject: rebac.UserSubject(user.UUID), Relation: rebac.RelationOwner, Object: rebac.RepositoryObject(repository.ID),
	}}, relationships)
}

// TestDeleteRepositoryNamespaceRelationshipsRemovesOrganizationDirect verifies repository cleanup removes both organization relations.
func TestDeleteRepositoryNamespaceRelationshipsRemovesOrganizationDirect(t *testing.T) {
	ctx := context.Background()
	authorizer := mockrebac.NewMockAuthorizer(t)
	organizationRelationship := rebac.Relationship{
		Subject:  rebac.NewSubject(rebac.ObjectTypeOrganization, "organization-uuid"),
		Relation: rebac.RelationOrganization,
		Object:   rebac.RepositoryObject(42),
	}
	directRelationship := organizationRelationship
	directRelationship.Relation = rebac.RelationOrganizationDirect
	authorizer.EXPECT().Delete(ctx, []rebac.Relationship{organizationRelationship, directRelationship}).Return(nil).Once()

	require.NoError(t, deleteRepositoryNamespaceRelationships(ctx, authorizer, []rebac.Relationship{organizationRelationship}))
}

// TestDeleteUserNamespaceRelationshipRemovesOwner verifies user deletion removes the personal namespace owner tuple.
func TestDeleteUserNamespaceRelationshipRemovesOwner(t *testing.T) {
	ctx := context.Background()
	authorizer := mockrebac.NewMockAuthorizer(t)
	relationship := rebac.Relationship{
		Subject:  rebac.UserSubject("user-uuid"),
		Relation: rebac.RelationOwner,
		Object:   rebac.NamespaceObject("namespace-uuid"),
	}
	correlationID := rebac.BatchCheckCorrelationID(0)
	authorizer.EXPECT().BatchCheck(ctx, rebac.BatchCheckRequest{Checks: []rebac.BatchCheckItem{{
		CorrelationID: correlationID,
		Check: rebac.CheckRequest{
			Subject: relationship.Subject, Relation: relationship.Relation, Object: relationship.Object,
			Consistency: rebac.ConsistencyHigher,
		},
	}}}).Return(rebac.BatchCheckResult{Results: map[string]rebac.BatchCheckOutcome{
		correlationID: {Decision: rebac.Decision{Allowed: true}},
	}}, nil).Once()
	authorizer.EXPECT().Delete(ctx, []rebac.Relationship{relationship}).Return(nil).Once()

	err := deleteNamespaceRelationship(ctx, authorizer, relationship)
	require.NoError(t, err)
}

// TestDeleteUserNamespaceRelationshipSkipsMissingTuple verifies repeated user deletion is idempotent.
func TestDeleteUserNamespaceRelationshipSkipsMissingTuple(t *testing.T) {
	ctx := context.Background()
	authorizer := mockrebac.NewMockAuthorizer(t)
	relationship := rebac.Relationship{
		Subject:  rebac.UserSubject("user-uuid"),
		Relation: rebac.RelationOwner,
		Object:   rebac.NamespaceObject("namespace-uuid"),
	}
	correlationID := rebac.BatchCheckCorrelationID(0)
	authorizer.EXPECT().BatchCheck(ctx, rebac.BatchCheckRequest{Checks: []rebac.BatchCheckItem{{
		CorrelationID: correlationID,
		Check: rebac.CheckRequest{
			Subject: relationship.Subject, Relation: relationship.Relation, Object: relationship.Object,
			Consistency: rebac.ConsistencyHigher,
		},
	}}}).Return(rebac.BatchCheckResult{Results: map[string]rebac.BatchCheckOutcome{
		correlationID: {Decision: rebac.Decision{}},
	}}, nil).Once()

	err := deleteNamespaceRelationship(ctx, authorizer, relationship)
	require.NoError(t, err)
}

// expectOrganizationReBACCleanup verifies direct member roles and the namespace tuple are deleted.
func expectOrganizationReBACCleanup(
	t *testing.T,
	authorizer *mockrebac.MockAuthorizer,
	cleanup types.OrganizationReBACCleanup,
) {
	expectOrganizationReBACCleanups(t, authorizer, []types.OrganizationReBACCleanup{cleanup})
}

// expectOrganizationReBACCleanups verifies member cleanup and batched namespace tuple deletion.
func expectOrganizationReBACCleanups(
	t *testing.T,
	authorizer *mockrebac.MockAuthorizer,
	cleanups []types.OrganizationReBACCleanup,
) {
	t.Helper()
	namespaceRelationships := make([]rebac.Relationship, 0, len(cleanups))
	for _, cleanup := range cleanups {
		checks := make([]rebac.BatchCheckItem, 0, len(cleanup.UserUUIDs)*len(organizationMemberRelations))
		results := make(map[string]rebac.BatchCheckOutcome, cap(checks))
		memberRelationships := make([]rebac.Relationship, 0, cap(checks))
		for userIndex, userUUID := range cleanup.UserUUIDs {
			for relationIndex, relation := range organizationMemberRelations {
				correlationID := organizationMemberCorrelationID(userIndex, relationIndex)
				checks = append(checks, rebac.BatchCheckItem{
					CorrelationID: correlationID,
					Check: rebac.CheckRequest{
						Subject: rebac.UserSubject(userUUID), Relation: relation,
						Object: rebac.OrganizationObject(cleanup.OrganizationUUID), Consistency: rebac.ConsistencyHigher,
					},
				})
				results[correlationID] = rebac.BatchCheckOutcome{Decision: rebac.Decision{Allowed: true}}
				memberRelationships = append(memberRelationships, rebac.Relationship{
					Subject: rebac.UserSubject(userUUID), Relation: relation,
					Object: rebac.OrganizationObject(cleanup.OrganizationUUID),
				})
			}
		}
		if len(checks) > 0 {
			authorizer.EXPECT().BatchCheck(mock.Anything, rebac.BatchCheckRequest{Checks: checks}).
				Return(rebac.BatchCheckResult{Results: results}, nil).Once()
			authorizer.EXPECT().Delete(mock.Anything, memberRelationships).Return(nil).Once()
		}
		if cleanup.NamespaceUUID != "" {
			namespaceRelationships = append(namespaceRelationships, rebac.Relationship{
				Subject:  rebac.NewSubject(rebac.ObjectTypeOrganization, cleanup.OrganizationUUID),
				Relation: rebac.RelationOrganization, Object: rebac.NamespaceObject(cleanup.NamespaceUUID),
			})
		}
	}
	if len(namespaceRelationships) == 0 {
		return
	}
	checks := make([]rebac.BatchCheckItem, 0, len(namespaceRelationships))
	results := make(map[string]rebac.BatchCheckOutcome, len(namespaceRelationships))
	for index, relationship := range namespaceRelationships {
		correlationID := rebac.BatchCheckCorrelationID(index)
		checks = append(checks, rebac.BatchCheckItem{
			CorrelationID: correlationID,
			Check: rebac.CheckRequest{
				Subject: relationship.Subject, Relation: relationship.Relation, Object: relationship.Object,
				Consistency: rebac.ConsistencyHigher,
			},
		})
		results[correlationID] = rebac.BatchCheckOutcome{Decision: rebac.Decision{Allowed: true}}
	}
	authorizer.EXPECT().BatchCheck(mock.Anything, rebac.BatchCheckRequest{Checks: checks}).
		Return(rebac.BatchCheckResult{Results: results}, nil).Once()
	authorizer.EXPECT().Delete(mock.Anything, namespaceRelationships).Return(nil).Once()
}

// TestDeleteOrganizationReBACRelationshipsRemovesMembersAndNamespace verifies organization deletion removes all direct tuples.
func TestDeleteOrganizationReBACRelationshipsRemovesMembersAndNamespace(t *testing.T) {
	ctx := context.Background()
	authorizer := mockrebac.NewMockAuthorizer(t)
	cleanup := types.OrganizationReBACCleanup{
		OrganizationUUID: "organization-uuid",
		NamespaceUUID:    "namespace-uuid",
		UserUUIDs:        []string{"user-uuid"},
	}
	expectOrganizationReBACCleanup(t, authorizer, cleanup)

	err := deleteOrganizationReBACRelationships(ctx, authorizer, []types.OrganizationReBACCleanup{cleanup})
	require.NoError(t, err)
}

// TestReconcileOrganizationMemberRelationshipsSplitsLargeBatches verifies OpenFGA's batch limit is respected.
func TestReconcileOrganizationMemberRelationshipsSplitsLargeBatches(t *testing.T) {
	ctx := context.Background()
	authorizer := mockrebac.NewMockAuthorizer(t)
	userUUIDs := make([]string, 17)
	for index := range userUUIDs {
		userUUIDs[index] = fmt.Sprintf("user-%02d", index)
	}
	batchSizes := make([]int, 0, 2)
	authorizer.EXPECT().BatchCheck(ctx, mock.Anything).RunAndReturn(func(_ context.Context, request rebac.BatchCheckRequest) (rebac.BatchCheckResult, error) {
		batchSizes = append(batchSizes, len(request.Checks))
		results := make(map[string]rebac.BatchCheckOutcome, len(request.Checks))
		for _, check := range request.Checks {
			results[check.CorrelationID] = rebac.BatchCheckOutcome{}
		}
		return rebac.BatchCheckResult{Results: results}, nil
	}).Twice()

	err := reconcileOrganizationMemberRelationships(ctx, authorizer, "organization-uuid", userUUIDs, nil)
	require.NoError(t, err)
	require.Equal(t, []int{48, 3}, batchSizes)
}

// TestDeleteNamespaceRelationshipsSplitsLargeBatches verifies the OpenFGA batch limit for namespace cleanup.
func TestDeleteNamespaceRelationshipsSplitsLargeBatches(t *testing.T) {
	ctx := context.Background()
	authorizer := mockrebac.NewMockAuthorizer(t)
	relationships := make([]rebac.Relationship, 51)
	for index := range relationships {
		relationships[index] = rebac.Relationship{
			Subject:  rebac.NewSubject(rebac.ObjectTypeOrganization, fmt.Sprintf("org-%03d", index)),
			Relation: rebac.RelationOrganization,
			Object:   rebac.NamespaceObject(fmt.Sprintf("namespace-%03d", index)),
		}
	}
	batchSizes := make([]int, 0, 2)
	authorizer.EXPECT().BatchCheck(ctx, mock.Anything).RunAndReturn(func(_ context.Context, request rebac.BatchCheckRequest) (rebac.BatchCheckResult, error) {
		batchSizes = append(batchSizes, len(request.Checks))
		results := make(map[string]rebac.BatchCheckOutcome, len(request.Checks))
		for _, check := range request.Checks {
			results[check.CorrelationID] = rebac.BatchCheckOutcome{Decision: rebac.Decision{Allowed: true}}
		}
		return rebac.BatchCheckResult{Results: results}, nil
	}).Twice()
	authorizer.EXPECT().Delete(ctx, mock.MatchedBy(func(batch []rebac.Relationship) bool {
		return len(batch) == 50
	})).Return(nil).Once()
	authorizer.EXPECT().Delete(ctx, mock.MatchedBy(func(batch []rebac.Relationship) bool {
		return len(batch) == 1
	})).Return(nil).Once()

	require.NoError(t, deleteNamespaceRelationships(ctx, authorizer, relationships))
	require.Equal(t, []int{50, 1}, batchSizes)
}

// TestRebacTupleWorkerNextRetry preserves River's fourth-power backoff and jitter.
// Error history determines the delay even when snoozes affect the attempt count.
func TestRebacTupleWorkerNextRetry(t *testing.T) {
	worker := NewRebacTupleWorker(nil)
	for _, errorCount := range []int{0, 1, 2, 5, 10} {
		t.Run(fmt.Sprintf("errors=%d", errorCount), func(t *testing.T) {
			job := &river.Job[workhub.RebacTupleArgs]{JobRow: &rivertype.JobRow{
				Attempt: 42,
				Errors:  make([]rivertype.AttemptError, errorCount),
			}}
			n := time.Duration(errorCount + 1)
			baseDelay := n * n * n * n * time.Second
			before := time.Now()
			next := worker.NextRetry(job)
			after := time.Now()
			require.False(t, next.Before(before.Add(baseDelay-baseDelay/10)))
			require.False(t, next.After(after.Add(baseDelay+baseDelay/10)))
		})
	}
}

// TestRebacTupleWorkerRequiresAuthorizer reports a missing execution dependency.
func TestRebacTupleWorkerRequiresAuthorizer(t *testing.T) {
	event := types.NewRebacTuple("test", types.TupleOperation{Relationships: []rebac.Relationship{{Subject: rebac.UserSubject("u"), Relation: rebac.RelationOwner, Object: rebac.RepositoryObject(1)}}})
	w := NewRebacTupleWorker(nil)
	require.ErrorContains(t, w.Work(context.Background(), &river.Job[workhub.RebacTupleArgs]{Args: workhub.RebacTupleArgs{SubjectKey: workhub.RebacSequenceKey(event.Operations[0].Relationships[0]), RebacTuple: event}}), "tuple authorizer is required")
}

// TestRebacTupleWorkerUsesSingleAuthorizer applies every event through the injected instance.
func TestRebacTupleWorkerUsesSingleAuthorizer(t *testing.T) {
	a := &recordingAuthorizer{}
	w := NewRebacTupleWorker(a)
	for _, model := range []string{types.OpenFgaAuthorizationModelIDVer1_0, types.OpenFgaAuthorizationModelIDVer1_2, "future-model-1.3"} {
		t.Run(model, func(t *testing.T) {
			event := types.NewRebacTuple("test", types.TupleOperation{Relationships: []rebac.Relationship{{Subject: rebac.UserSubject("u"), Relation: rebac.RelationOwner, Object: rebac.RepositoryObject(1)}}})
			event.ModelID = model
			before := len(a.ops)
			require.NoError(t, w.Work(context.Background(), &river.Job[workhub.RebacTupleArgs]{Args: workhub.RebacTupleArgs{SubjectKey: workhub.RebacSequenceKey(event.Operations[0].Relationships[0]), RebacTuple: event}}))
			require.Equal(t, event.Operations, a.ops[before:])
		})
	}
}

// recordingAuthorizer records external effects and injects partial failures.
type recordingAuthorizer struct {
	rebac.Authorizer
	ops       []types.TupleOperation
	failWrite bool
}

// Write records the attempted write, including failed attempts.
func (a *recordingAuthorizer) Write(_ context.Context, relationships []rebac.Relationship) error {
	a.ops = append(a.ops, types.TupleOperation{Relationships: relationships})
	if a.failWrite {
		return errors.New("FGA unavailable")
	}
	return nil
}

// Delete records a successful delete attempt.
func (a *recordingAuthorizer) Delete(_ context.Context, relationships []rebac.Relationship) error {
	a.ops = append(a.ops, types.TupleOperation{Delete: true, Relationships: relationships})
	return nil
}

// TestApplyValidatesEntireEvent prevents partial writes for malformed payloads.
func TestApplyValidatesEntireEvent(t *testing.T) {
	a := &recordingAuthorizer{}
	r := rebac.Relationship{Subject: rebac.UserSubject("u"), Relation: rebac.RelationOwner, Object: rebac.RepositoryObject(1)}
	event := types.NewRebacTuple("test", types.TupleOperation{Relationships: []rebac.Relationship{r}}, types.TupleOperation{})
	require.Error(t, applyRebacTuple(context.Background(), a, event))
	require.Empty(t, a.ops)
}

// TestApplyRetriesPartialMutation verifies delete/write replay preserves order.
func TestApplyRetriesPartialMutation(t *testing.T) {
	a := &recordingAuthorizer{failWrite: true}
	r := rebac.Relationship{Subject: rebac.UserSubject("u"), Relation: rebac.RelationReader, Object: rebac.RepositoryObject(1)}
	w := r
	w.Relation = rebac.RelationWriter
	event := types.NewRebacTuple("test", types.TupleOperation{Delete: true, Relationships: []rebac.Relationship{r}}, types.TupleOperation{Relationships: []rebac.Relationship{w}})
	require.ErrorContains(t, applyRebacTuple(context.Background(), a, event), "FGA unavailable")
	a.failWrite = false
	require.NoError(t, applyRebacTuple(context.Background(), a, event))
	require.Len(t, a.ops, 4)
	require.Equal(t, a.ops[0:2], a.ops[2:4])
}

// TestApplyBoundsOpenFGABatches verifies snapshots larger than one request.
func TestApplyBoundsOpenFGABatches(t *testing.T) {
	a := &recordingAuthorizer{}
	var relationships []rebac.Relationship
	for i := int64(1); i <= int64(rebac.DefaultMaxBatchSize+1); i++ {
		relationships = append(relationships, rebac.Relationship{Subject: rebac.UserSubject("u"), Relation: rebac.RelationOwner, Object: rebac.RepositoryObject(i)})
	}
	require.NoError(t, applyRebacTuple(context.Background(), a, types.NewRebacTuple("test", types.TupleOperation{Relationships: relationships})))
	require.Len(t, a.ops, 2)
	require.Len(t, a.ops[0].Relationships, rebac.DefaultMaxBatchSize)
	require.Len(t, a.ops[1].Relationships, 1)
}

// TestApplyDeduplicatesWithinOperations preserves intentional delete-then-write transitions.
func TestApplyDeduplicatesWithinOperations(t *testing.T) {
	a := &recordingAuthorizer{}
	r := rebac.Relationship{Subject: rebac.UserSubject("u"), Relation: rebac.RelationOwner, Object: rebac.RepositoryObject(1)}
	event := types.NewRebacTuple("test", types.TupleOperation{Delete: true, Relationships: []rebac.Relationship{r, r}}, types.TupleOperation{Relationships: []rebac.Relationship{r, r}})
	require.NoError(t, applyRebacTuple(context.Background(), a, event))
	require.Len(t, a.ops, 2)
	require.True(t, a.ops[0].Delete)
	require.False(t, a.ops[1].Delete)
	require.Equal(t, []rebac.Relationship{r}, a.ops[0].Relationships)
	require.Equal(t, []rebac.Relationship{r}, a.ops[1].Relationships)
	require.Len(t, event.Operations[0].Relationships, 2)
}

// retryTupleAuthorizer simulates a temporary OpenFGA failure without touching business rows.
type retryTupleAuthorizer struct {
	rebac.Authorizer
	attempts atomic.Int32
}

// Write succeeds when the caller retries the first failed attempt.
func (a *retryTupleAuthorizer) Write(context.Context, []rebac.Relationship) error {
	if a.attempts.Add(1) == 1 {
		return errors.New("temporary OpenFGA failure")
	}
	return nil
}

// TestRebacTupleWorkerRetryReplaysCapturedPayload keeps the application retry contract without a River consumer.
func TestRebacTupleWorkerRetryReplaysCapturedPayload(t *testing.T) {
	ctx := context.Background()
	relationship := rebac.Relationship{Subject: rebac.UserSubject("river-tuple-user"), Relation: rebac.RelationOwner, Object: rebac.UserObject("river-tuple-user")}
	event := types.NewRebacTuple("user.create", types.TupleOperation{Relationships: []rebac.Relationship{relationship}})
	original := workhub.RebacTupleArgs{SubjectKey: workhub.RebacSequenceKey(relationship), RebacTuple: event}
	encoded, err := json.Marshal(original)
	require.NoError(t, err)
	var captured workhub.RebacTupleArgs
	require.NoError(t, json.Unmarshal(encoded, &captured))
	authorizer := &retryTupleAuthorizer{}
	worker := NewRebacTupleWorker(authorizer)
	job := &river.Job[workhub.RebacTupleArgs]{Args: captured}
	require.ErrorContains(t, worker.Work(ctx, job), "temporary OpenFGA failure")
	require.Equal(t, int32(1), authorizer.attempts.Load())
	require.Equal(t, original, job.Args)
	require.NoError(t, worker.Work(ctx, job))
	require.Equal(t, int32(2), authorizer.attempts.Load())
	require.Equal(t, original, job.Args)
}

// TestRebacTupleWorkerOrderedOperationsStopOnFailure checks operation order within each captured event.
func TestRebacTupleWorkerOrderedOperationsStopOnFailure(t *testing.T) {
	for _, wildcard := range []bool{false, true} {
		t.Run(fmt.Sprintf("wildcard=%t", wildcard), func(t *testing.T) {
			ctx := context.Background()
			relationship := rebac.Relationship{Subject: rebac.UserSubject("ordered"), Relation: rebac.RelationReader, Object: rebac.RepositoryObject(1)}
			if wildcard {
				relationship = rebac.Relationship{Subject: rebac.PublicUserWildcard(), Relation: rebac.RelationPublic, Object: rebac.KnowledgeBaseObject(1)}
			}
			input := types.NewRebacTuple("ordered.operations", types.TupleOperation{Relationships: []rebac.Relationship{relationship}}, types.TupleOperation{Delete: true, Relationships: []rebac.Relationship{relationship}})
			job := &river.Job[workhub.RebacTupleArgs]{Args: workhub.RebacTupleArgs{SubjectKey: workhub.RebacSequenceKey(relationship), RebacTuple: input}}
			authorizer := mockrebac.NewMockAuthorizer(t)
			failure := errors.New("temporary grant failure")
			first := authorizer.EXPECT().Write(ctx, []rebac.Relationship{relationship}).Return(failure).Once()
			retry := authorizer.EXPECT().Write(ctx, []rebac.Relationship{relationship}).Return(nil).Once().NotBefore(first)
			authorizer.EXPECT().Delete(ctx, []rebac.Relationship{relationship}).Return(nil).Once().NotBefore(retry)
			worker := NewRebacTupleWorker(authorizer)
			require.ErrorIs(t, worker.Work(ctx, job), failure)
			authorizer.AssertNotCalled(t, "Delete", mock.Anything, mock.Anything)
			require.Equal(t, input, job.Args.RebacTuple)
			require.NoError(t, worker.Work(ctx, job))
			require.Equal(t, input, job.Args.RebacTuple)
		})
	}
}

// TestRebacTupleContinuationPolicyAndCleanupReplay checks declared continuation and independent cleanup replay.
func TestRebacTupleContinuationPolicyAndCleanupReplay(t *testing.T) {
	ctx := context.Background()
	relationship := rebac.Relationship{Subject: rebac.UserSubject("terminal"), Relation: rebac.RelationOwner, Object: rebac.RepositoryObject(1)}
	firstArgs := workhub.RebacTupleArgs{SubjectKey: workhub.RebacSequenceKey(relationship), RebacTuple: types.NewRebacTuple("terminal.first", types.TupleOperation{Relationships: []rebac.Relationship{relationship}})}
	policy := firstArgs.SequenceOpts()
	require.True(t, policy.ByArgs)
	require.NotNil(t, policy.ContinueOnCancelled)
	require.NotNil(t, policy.ContinueOnDiscarded)
	require.True(t, *policy.ContinueOnCancelled)
	require.True(t, *policy.ContinueOnDiscarded)
	authorizer := mockrebac.NewMockAuthorizer(t)
	failure := errors.New("permission write failed")
	authorizer.EXPECT().Write(ctx, []rebac.Relationship{relationship}).Return(failure).Once()
	authorizer.EXPECT().Delete(ctx, []rebac.Relationship{relationship}).Return(nil).Twice()
	worker := NewRebacTupleWorker(authorizer)
	require.ErrorIs(t, worker.Work(ctx, &river.Job[workhub.RebacTupleArgs]{Args: firstArgs}), failure)
	cleanup := &river.Job[workhub.RebacTupleArgs]{Args: workhub.RebacTupleArgs{SubjectKey: firstArgs.SubjectKey, RebacTuple: types.NewRebacTuple("terminal.next", types.TupleOperation{Delete: true, Relationships: []rebac.Relationship{relationship}})}}
	require.NoError(t, worker.Work(ctx, cleanup))
	require.NoError(t, worker.Work(ctx, cleanup))
}
