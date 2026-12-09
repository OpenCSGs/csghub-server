package authz

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	mockrebac "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rebac"
	mockrpc "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// TestCheckNamespaceReadAccessOwnerWithDifferentUUIDs locks issue #4369: a
// personal namespace UUID may differ from the user UUID, so ownership must be
// decided by the owner user id.
func TestCheckNamespaceReadAccessOwnerWithDifferentUUIDs(t *testing.T) {
	ctx := context.Background()
	users := mockrpc.NewMockUserSvcClient(t)
	users.EXPECT().GetUserByName(ctx, "alice").Return(&types.User{
		ID: 7, UUID: "sso-user-uuid", Username: "alice",
	}, nil).Once()
	users.EXPECT().GetNameSpaceInfoByUUID(ctx, "personal-namespace-uuid").Return(&rpc.Namespace{
		UUID: "personal-namespace-uuid", Path: "alice", NSType: types.UserNamespaceType,
		User: rpc.User{ID: 7, Username: "alice"},
	}, nil).Once()

	ns, err := CheckNamespaceReadAccess(ctx, users, nil, "alice", "personal-namespace-uuid")

	require.NoError(t, err)
	require.NotNil(t, ns)
	require.Equal(t, "personal-namespace-uuid", ns.UUID)
}

func TestCheckNamespaceReadAccessAdminAuthorization(t *testing.T) {
	ctx := types.WithAdminAuthorization(context.Background())
	users := mockrpc.NewMockUserSvcClient(t)
	users.EXPECT().GetUserByName(ctx, "operator").Return(&types.User{
		ID: 1, UUID: "operator-uuid", Username: "operator",
	}, nil).Once()
	users.EXPECT().GetNameSpaceInfoByUUID(ctx, "target-uuid").Return(&rpc.Namespace{
		UUID: "target-uuid", Path: "target", NSType: types.UserNamespaceType,
	}, nil).Once()

	ns, err := CheckNamespaceReadAccess(ctx, users, nil, "operator", "target-uuid")

	require.NoError(t, err)
	require.NotNil(t, ns)
}

func TestCheckNamespaceReadAccessDenied(t *testing.T) {
	for _, tc := range []struct {
		name       string
		namespace  *rpc.Namespace
		authorizer func(t *testing.T, ctx context.Context) rebac.Authorizer
	}{
		{
			name: "other user's personal namespace",
			namespace: &rpc.Namespace{
				UUID: "other-uuid", Path: "other", NSType: types.UserNamespaceType,
				User: rpc.User{ID: 9, Username: "other"},
			},
		},
		{
			name: "personal namespace without owner id",
			namespace: &rpc.Namespace{
				UUID: "legacy-uuid", Path: "legacy", NSType: types.UserNamespaceType,
			},
		},
		{
			name: "organization non-member",
			namespace: &rpc.Namespace{
				UUID: "org-uuid", Path: "acme", NSType: types.OrganizationNamespaceType,
			},
			authorizer: func(t *testing.T, ctx context.Context) rebac.Authorizer {
				t.Helper()
				authorizer := mockrebac.NewMockAuthorizer(t)
				authorizer.EXPECT().Check(ctx, rebac.CheckRequest{
					Subject:     rebac.UserSubject("member-uuid"),
					Relation:    rebac.NamespaceCanRead,
					Object:      rebac.NamespaceObject("org-uuid"),
					Consistency: rebac.ConsistencyHigher,
				}).Return(rebac.Decision{Allowed: false}, nil).Once()
				return authorizer
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			users := mockrpc.NewMockUserSvcClient(t)
			users.EXPECT().GetUserByName(ctx, "member").Return(&types.User{
				ID: 3, UUID: "member-uuid", Username: "member",
			}, nil).Once()
			users.EXPECT().GetNameSpaceInfoByUUID(ctx, tc.namespace.UUID).Return(tc.namespace, nil).Once()
			var authorizer rebac.Authorizer
			if tc.authorizer != nil {
				authorizer = tc.authorizer(t, ctx)
			}

			ns, err := CheckNamespaceReadAccess(ctx, users, authorizer, "member", tc.namespace.UUID)

			require.True(t, errors.Is(err, errorx.ErrForbidden), "expected forbidden, got %v", err)
			require.Equal(t, tc.namespace, ns)
		})
	}
}

func TestCheckNamespaceReadAccessOrganizationMember(t *testing.T) {
	ctx := context.Background()
	users := mockrpc.NewMockUserSvcClient(t)
	users.EXPECT().GetUserByName(ctx, "member").Return(&types.User{
		ID: 3, UUID: "member-uuid", Username: "member",
	}, nil).Once()
	users.EXPECT().GetNameSpaceInfoByUUID(ctx, "org-uuid").Return(&rpc.Namespace{
		UUID: "org-uuid", Path: "acme", NSType: types.OrganizationNamespaceType,
	}, nil).Once()
	authorizer := mockrebac.NewMockAuthorizer(t)
	authorizer.EXPECT().Check(ctx, rebac.CheckRequest{
		Subject:     rebac.UserSubject("member-uuid"),
		Relation:    rebac.NamespaceCanRead,
		Object:      rebac.NamespaceObject("org-uuid"),
		Consistency: rebac.ConsistencyHigher,
	}).Return(rebac.Decision{Allowed: true}, nil).Once()

	ns, err := CheckNamespaceReadAccess(ctx, users, authorizer, "member", "org-uuid")

	require.NoError(t, err)
	require.NotNil(t, ns)
}

// TestCheckNamespaceReadAccessInfrastructureErrors preserves the 5xx side of
// the error contract: only permission denials are forbidden.
func TestCheckNamespaceReadAccessInfrastructureErrors(t *testing.T) {
	t.Run("user service client is missing", func(t *testing.T) {
		ns, err := CheckNamespaceReadAccess(context.Background(), nil, nil, "alice", "target-uuid")

		require.ErrorContains(t, err, "user service client is required")
		require.NotErrorIs(t, err, errorx.ErrForbidden)
		require.Nil(t, ns)
	})

	t.Run("current user lookup fails", func(t *testing.T) {
		ctx := context.Background()
		users := mockrpc.NewMockUserSvcClient(t)
		users.EXPECT().GetUserByName(ctx, "missing").Return(nil, errors.New("unavailable")).Once()

		ns, err := CheckNamespaceReadAccess(ctx, users, nil, "missing", "target-uuid")

		require.ErrorContains(t, err, "current user not found")
		require.NotErrorIs(t, err, errorx.ErrForbidden)
		require.Nil(t, ns)
	})

	t.Run("current user lookup returns nil user", func(t *testing.T) {
		ctx := context.Background()
		users := mockrpc.NewMockUserSvcClient(t)
		users.EXPECT().GetUserByName(ctx, "missing").Return(nil, nil).Once()

		ns, err := CheckNamespaceReadAccess(ctx, users, nil, "missing", "target-uuid")

		require.ErrorContains(t, err, "current user not found")
		require.NotErrorIs(t, err, errorx.ErrForbidden)
		require.Nil(t, ns)
	})

	t.Run("namespace lookup fails", func(t *testing.T) {
		ctx := context.Background()
		users := mockrpc.NewMockUserSvcClient(t)
		users.EXPECT().GetUserByName(ctx, "member").Return(&types.User{
			ID: 3, UUID: "member-uuid", Username: "member",
		}, nil).Once()
		users.EXPECT().GetNameSpaceInfoByUUID(ctx, "target-uuid").Return(nil, errors.New("unavailable")).Once()

		ns, err := CheckNamespaceReadAccess(ctx, users, nil, "member", "target-uuid")

		require.ErrorContains(t, err, "target namespace not found")
		require.NotErrorIs(t, err, errorx.ErrForbidden)
		require.Nil(t, ns)
	})

	t.Run("namespace lookup returns nil namespace", func(t *testing.T) {
		ctx := context.Background()
		users := mockrpc.NewMockUserSvcClient(t)
		users.EXPECT().GetUserByName(ctx, "member").Return(&types.User{
			ID: 3, UUID: "member-uuid", Username: "member",
		}, nil).Once()
		users.EXPECT().GetNameSpaceInfoByUUID(ctx, "missing-uuid").Return(nil, nil).Once()

		ns, err := CheckNamespaceReadAccess(ctx, users, nil, "member", "missing-uuid")

		require.ErrorContains(t, err, "target namespace not found")
		require.NotErrorIs(t, err, errorx.ErrForbidden)
		require.Nil(t, ns)
	})

	t.Run("authorizer is missing for organization namespace", func(t *testing.T) {
		ctx := context.Background()
		users := mockrpc.NewMockUserSvcClient(t)
		users.EXPECT().GetUserByName(ctx, "member").Return(&types.User{
			ID: 3, UUID: "member-uuid", Username: "member",
		}, nil).Once()
		users.EXPECT().GetNameSpaceInfoByUUID(ctx, "org-uuid").Return(&rpc.Namespace{
			UUID: "org-uuid", Path: "acme", NSType: types.OrganizationNamespaceType,
		}, nil).Once()

		ns, err := CheckNamespaceReadAccess(ctx, users, nil, "member", "org-uuid")

		require.ErrorContains(t, err, "authorizer is required")
		require.NotErrorIs(t, err, errorx.ErrForbidden)
		require.NotNil(t, ns)
	})

	t.Run("authorizer check fails", func(t *testing.T) {
		ctx := context.Background()
		users := mockrpc.NewMockUserSvcClient(t)
		users.EXPECT().GetUserByName(ctx, "member").Return(&types.User{
			ID: 3, UUID: "member-uuid", Username: "member",
		}, nil).Once()
		users.EXPECT().GetNameSpaceInfoByUUID(ctx, "org-uuid").Return(&rpc.Namespace{
			UUID: "org-uuid", Path: "acme", NSType: types.OrganizationNamespaceType,
		}, nil).Once()
		authorizer := mockrebac.NewMockAuthorizer(t)
		authorizer.EXPECT().Check(ctx, rebac.CheckRequest{
			Subject:     rebac.UserSubject("member-uuid"),
			Relation:    rebac.NamespaceCanRead,
			Object:      rebac.NamespaceObject("org-uuid"),
			Consistency: rebac.ConsistencyHigher,
		}).Return(rebac.Decision{}, errors.New("openfga unavailable")).Once()

		ns, err := CheckNamespaceReadAccess(ctx, users, authorizer, "member", "org-uuid")

		require.ErrorContains(t, err, "check namespace read permission")
		require.NotErrorIs(t, err, errorx.ErrForbidden)
		require.NotNil(t, ns)
	})
}

// TestResolveBillingTargetPrefersReadableOrganization locks the P0 fix: when an
// explicit target names an organization the caller can read, it must be used
// as-is even if its UUID happens to equal the caller's user UUID. Rewriting it
// to the personal namespace would silently bill the wrong tenant.
func TestResolveBillingTargetPrefersReadableOrganization(t *testing.T) {
	ctx := context.Background()
	users := mockrpc.NewMockUserSvcClient(t)
	users.EXPECT().GetUserByName(ctx, "alice").Return(&types.User{
		ID: 7, UUID: "org-owned-uuid", Username: "alice",
	}, nil).Once()
	users.EXPECT().GetNameSpaceInfoByUUID(ctx, "org-owned-uuid").Return(&rpc.Namespace{
		UUID: "org-owned-uuid", Path: "acme", NSType: types.OrganizationNamespaceType,
	}, nil).Once()
	authorizer := mockrebac.NewMockAuthorizer(t)
	authorizer.EXPECT().Check(ctx, rebac.CheckRequest{
		Subject:     rebac.UserSubject("org-owned-uuid"),
		Relation:    rebac.NamespaceCanRead,
		Object:      rebac.NamespaceObject("org-owned-uuid"),
		Consistency: rebac.ConsistencyHigher,
	}).Return(rebac.Decision{Allowed: true}, nil).Once()

	target, err := ResolveBillingTarget(ctx, users, authorizer, "alice", "org-owned-uuid")

	require.NoError(t, err)
	require.Equal(t, "org-owned-uuid", target)
}

// TestResolveBillingTargetLegacySelfUserUUID falls back to the personal
// namespace only for the caller's own user UUID, which older clients send for
// self-service billing and which may not be a namespace UUID at all.
func TestResolveBillingTargetLegacySelfUserUUID(t *testing.T) {
	ctx := context.Background()
	users := mockrpc.NewMockUserSvcClient(t)
	users.EXPECT().GetUserByName(ctx, "alice").Return(&types.User{
		ID: 7, UUID: "sso-user-uuid", Username: "alice",
	}, nil).Once()
	users.EXPECT().GetNameSpaceInfoByUUID(ctx, "sso-user-uuid").Return(nil, errors.New("not found")).Once()
	users.EXPECT().GetNameSpaceInfo(ctx, "alice").Return(&rpc.Namespace{
		UUID: "personal-namespace-uuid", Path: "alice", NSType: types.UserNamespaceType,
		User: rpc.User{ID: 7, Username: "alice"},
	}, nil).Once()

	target, err := ResolveBillingTarget(ctx, users, nil, "alice", "sso-user-uuid")

	require.NoError(t, err)
	require.Equal(t, "personal-namespace-uuid", target)
}

// TestResolveBillingTargetRejectsOtherTargets keeps a non-self target that is
// not readable as a permission denial and never rewrites it to the caller.
func TestResolveBillingTargetRejectsOtherTargets(t *testing.T) {
	ctx := context.Background()
	users := mockrpc.NewMockUserSvcClient(t)
	users.EXPECT().GetUserByName(ctx, "alice").Return(&types.User{
		ID: 7, UUID: "alice-uuid", Username: "alice",
	}, nil).Once()
	users.EXPECT().GetNameSpaceInfoByUUID(ctx, "other-uuid").Return(&rpc.Namespace{
		UUID: "other-uuid", Path: "other", NSType: types.UserNamespaceType,
		User: rpc.User{ID: 9, Username: "other"},
	}, nil).Once()

	target, err := ResolveBillingTarget(ctx, users, nil, "alice", "other-uuid")

	require.Empty(t, target)
	require.ErrorIs(t, err, errorx.ErrForbidden)
}

func TestResolveBillingTargetMissingNonSelfTargetIsNotForbidden(t *testing.T) {
	ctx := context.Background()
	users := mockrpc.NewMockUserSvcClient(t)
	users.EXPECT().GetUserByName(ctx, "alice").Return(&types.User{
		ID: 7, UUID: "alice-uuid", Username: "alice",
	}, nil).Once()
	users.EXPECT().GetNameSpaceInfoByUUID(ctx, "missing-uuid").Return(nil, errors.New("not found")).Once()

	target, err := ResolveBillingTarget(ctx, users, nil, "alice", "missing-uuid")

	require.Empty(t, target)
	require.ErrorContains(t, err, "target namespace not found")
	require.NotErrorIs(t, err, errorx.ErrForbidden)
}

func TestResolveBillingTargetEmptyTargetUsesPersonalNamespace(t *testing.T) {
	ctx := context.Background()
	users := mockrpc.NewMockUserSvcClient(t)
	users.EXPECT().GetUserByName(ctx, "alice").Return(&types.User{
		ID: 7, UUID: "sso-user-uuid", Username: "alice",
	}, nil).Once()
	users.EXPECT().GetNameSpaceInfo(ctx, "alice").Return(&rpc.Namespace{
		UUID: "personal-namespace-uuid", Path: "alice", NSType: types.UserNamespaceType,
		User: rpc.User{ID: 7, Username: "alice"},
	}, nil).Once()

	target, err := ResolveBillingTarget(ctx, users, nil, "alice", "")

	require.NoError(t, err)
	require.Equal(t, "personal-namespace-uuid", target)
}

func TestResolveBillingTargetAdminKeepsExplicitTarget(t *testing.T) {
	ctx := types.WithAdminAuthorization(context.Background())
	users := mockrpc.NewMockUserSvcClient(t)

	target, err := ResolveBillingTarget(ctx, users, nil, "operator", "org-uuid")

	require.NoError(t, err)
	require.Equal(t, "org-uuid", target)
}

// TestResolvePersonalNamespaceWithDifferentUUIDs covers user.UUID != ns.UUID and
// a user UUID occupied by another organization namespace: self resolution must
// return the personal namespace, never the namespace that owns the user UUID.
func TestResolvePersonalNamespaceWithDifferentUUIDs(t *testing.T) {
	ctx := context.Background()
	users := mockrpc.NewMockUserSvcClient(t)
	users.EXPECT().GetUserByName(ctx, "alice").Return(&types.User{
		ID: 7, UUID: "org-owned-uuid", Username: "alice",
	}, nil).Once()
	users.EXPECT().GetNameSpaceInfo(ctx, "alice").Return(&rpc.Namespace{
		UUID: "personal-namespace-uuid", Path: "alice", NSType: types.UserNamespaceType,
		User: rpc.User{ID: 7, Username: "alice"},
	}, nil).Once()

	ns, err := ResolvePersonalNamespace(ctx, users, "alice")

	require.NoError(t, err)
	require.Equal(t, "personal-namespace-uuid", ns.UUID)
}

func TestResolvePersonalNamespaceFailures(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		setup func(users *mockrpc.MockUserSvcClient)
	}{
		{
			name: "user service client missing",
		},
		{
			name: "user not found",
			setup: func(users *mockrpc.MockUserSvcClient) {
				users.EXPECT().GetUserByName(ctx, "alice").Return(nil, errors.New("not found")).Once()
			},
		},
		{
			name: "user lookup returns nil",
			setup: func(users *mockrpc.MockUserSvcClient) {
				users.EXPECT().GetUserByName(ctx, "alice").Return(nil, nil).Once()
			},
		},
		{
			name: "namespace lookup fails",
			setup: func(users *mockrpc.MockUserSvcClient) {
				users.EXPECT().GetUserByName(ctx, "alice").Return(&types.User{ID: 7, Username: "alice"}, nil).Once()
				users.EXPECT().GetNameSpaceInfo(ctx, "alice").Return(nil, errors.New("rpc down")).Once()
			},
		},
		{
			name: "namespace lookup returns nil",
			setup: func(users *mockrpc.MockUserSvcClient) {
				users.EXPECT().GetUserByName(ctx, "alice").Return(&types.User{ID: 7, Username: "alice"}, nil).Once()
				users.EXPECT().GetNameSpaceInfo(ctx, "alice").Return(nil, nil).Once()
			},
		},
		{
			name: "namespace is an organization",
			setup: func(users *mockrpc.MockUserSvcClient) {
				users.EXPECT().GetUserByName(ctx, "alice").Return(&types.User{ID: 7, Username: "alice"}, nil).Once()
				users.EXPECT().GetNameSpaceInfo(ctx, "alice").Return(&rpc.Namespace{
					UUID: "org-uuid", Path: "alice", NSType: types.OrganizationNamespaceType,
					User: rpc.User{ID: 7},
				}, nil).Once()
			},
		},
		{
			name: "namespace owned by another user",
			setup: func(users *mockrpc.MockUserSvcClient) {
				users.EXPECT().GetUserByName(ctx, "alice").Return(&types.User{ID: 7, Username: "alice"}, nil).Once()
				users.EXPECT().GetNameSpaceInfo(ctx, "alice").Return(&rpc.Namespace{
					UUID: "bob-uuid", Path: "alice", NSType: types.UserNamespaceType,
					User: rpc.User{ID: 9, Username: "bob"},
				}, nil).Once()
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var users rpc.UserSvcClient
			if tc.setup != nil {
				client := mockrpc.NewMockUserSvcClient(t)
				tc.setup(client)
				users = client
			}
			ns, err := ResolvePersonalNamespace(ctx, users, "alice")
			require.Error(t, err)
			require.Nil(t, ns)
			require.False(t, errors.Is(err, errorx.ErrForbidden), "resolution failures are not permission denials")
		})
	}
}
