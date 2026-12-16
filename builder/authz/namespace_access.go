package authz

import (
	"context"
	"fmt"

	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

// CheckNamespaceReadAccess reports whether currentUser may read the namespace
// identified by targetUUID and returns the resolved namespace for callers that
// need it.
//
// Permission denials are reported as errorx.Forbidden. A missing namespace, a
// missing current user, or an authorizer failure is returned as an ordinary
// error so callers answer 5xx instead of telling a valid owner they are
// forbidden.
//
// Ownership is decided by the namespace owner's user id instead of comparing
// the user UUID with the namespace UUID: a personal namespace UUID is
// regenerated when the SSO user UUID already belongs to another namespace, so
// the two values may legitimately differ.
func CheckNamespaceReadAccess(ctx context.Context, userSvcClient rpc.UserSvcClient, authorizer rebac.Authorizer, currentUser, targetUUID string) (*rpc.Namespace, error) {
	user, err := lookupCurrentUser(ctx, userSvcClient, currentUser)
	if err != nil {
		return nil, err
	}
	return checkNamespaceReadAccess(ctx, userSvcClient, user, authorizer, currentUser, targetUUID)
}

func checkNamespaceReadAccess(ctx context.Context, userSvcClient rpc.UserSvcClient, user *types.User, authorizer rebac.Authorizer, currentUser, targetUUID string) (*rpc.Namespace, error) {
	ns, err := userSvcClient.GetNameSpaceInfoByUUID(ctx, targetUUID)
	if err != nil {
		return nil, fmt.Errorf("target namespace not found: %w", err)
	}
	if ns == nil {
		return nil, fmt.Errorf("target namespace not found: user service returned no namespace")
	}

	if types.IsAdminAuthorized(ctx) || isNamespaceOwner(user, ns) {
		return ns, nil
	}

	denyCtx := errorx.Ctx().
		Set("user_name", currentUser).
		Set("ns_uuid", ns.UUID)
	if ns.NSType != types.OrganizationNamespaceType {
		return ns, errorx.Forbidden(nil, denyCtx)
	}
	if authorizer == nil {
		return ns, fmt.Errorf("namespace ReBAC authorizer is required")
	}

	decision, err := authorizer.Check(ctx, rebac.CheckRequest{
		Subject:     rebac.UserSubject(user.UUID),
		Relation:    rebac.NamespaceCanRead,
		Object:      rebac.NamespaceObject(ns.UUID),
		Consistency: rebac.ConsistencyHigher,
	})
	if err != nil {
		return ns, fmt.Errorf("check namespace read permission: %w", err)
	}
	if !decision.Allowed {
		return ns, errorx.Forbidden(nil, denyCtx)
	}

	return ns, nil
}

// ResolveBillingTarget resolves a client-supplied billing target to the namespace
// UUID that owns the billed data.
//
// An empty target means the caller's personal namespace. A non-empty target that
// names a readable namespace is returned unchanged, so an organization the caller
// can read is never rewritten into the caller's personal namespace even when the
// target UUID equals the caller's user UUID. Only when the target is not readable
// and equals the caller's user UUID do we apply the legacy self-service rule and
// resolve the personal namespace, because older clients send the user UUID while
// the billed identity is the personal namespace UUID.
func ResolveBillingTarget(ctx context.Context, userSvcClient rpc.UserSvcClient, authorizer rebac.Authorizer, currentUser, target string) (string, error) {
	if target == "" {
		ns, err := ResolvePersonalNamespace(ctx, userSvcClient, currentUser)
		if err != nil {
			return "", err
		}
		return ns.UUID, nil
	}
	// Internal module operators may address any namespace without a lookup.
	if types.IsAdminAuthorized(ctx) {
		return target, nil
	}

	user, err := lookupCurrentUser(ctx, userSvcClient, currentUser)
	if err != nil {
		return "", err
	}
	ns, accessErr := checkNamespaceReadAccess(ctx, userSvcClient, user, authorizer, currentUser, target)
	if accessErr == nil {
		return ns.UUID, nil
	}
	if user.UUID != target {
		return "", accessErr
	}

	personal, err := resolvePersonalNamespace(ctx, userSvcClient, user, currentUser)
	if err != nil {
		return "", err
	}
	return personal.UUID, nil
}

// ResolvePersonalNamespace returns the personal namespace owned by currentUser.
// Billing identity is the namespace UUID, which can differ from the user UUID,
// so default self-service entry points resolve it here instead of reusing the
// authenticated user UUID.
func ResolvePersonalNamespace(ctx context.Context, userSvcClient rpc.UserSvcClient, currentUser string) (*rpc.Namespace, error) {
	user, err := lookupCurrentUser(ctx, userSvcClient, currentUser)
	if err != nil {
		return nil, err
	}
	return resolvePersonalNamespace(ctx, userSvcClient, user, currentUser)
}

func lookupCurrentUser(ctx context.Context, userSvcClient rpc.UserSvcClient, currentUser string) (*types.User, error) {
	if userSvcClient == nil {
		return nil, fmt.Errorf("user service client is required")
	}

	user, err := userSvcClient.GetUserByName(ctx, currentUser)
	if err != nil {
		return nil, fmt.Errorf("current user not found: %w", err)
	}
	if user == nil {
		return nil, fmt.Errorf("current user not found: user service returned no user")
	}
	return user, nil
}

func resolvePersonalNamespace(ctx context.Context, userSvcClient rpc.UserSvcClient, user *types.User, currentUser string) (*rpc.Namespace, error) {
	ns, err := userSvcClient.GetNameSpaceInfo(ctx, currentUser)
	if err != nil {
		return nil, fmt.Errorf("personal namespace not found: %w", err)
	}
	if ns == nil || ns.UUID == "" {
		return nil, fmt.Errorf("personal namespace not found: user service returned no namespace uuid")
	}
	if !isNamespaceOwner(user, ns) {
		return nil, fmt.Errorf("personal namespace %s does not belong to user %s", ns.UUID, currentUser)
	}
	return ns, nil
}

// isNamespaceOwner reports whether user owns the personal namespace.
func isNamespaceOwner(user *types.User, ns *rpc.Namespace) bool {
	if user == nil || ns == nil {
		return false
	}
	return ns.NSType == types.UserNamespaceType &&
		ns.User.ID != 0 &&
		ns.User.ID == user.ID
}
