package database

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/types"
)

// TestGatewayWhitelistJoin covers the join/predicate shapes of the model
// access whitelist. Since issue 3929 a personal identity matches its own
// namespace grants only; an organization selected by the caller is validated
// by the component first and then arrives as a plain namespace-uuid equality,
// exactly like an api key.
func TestGatewayWhitelistJoin(t *testing.T) {
	t.Run("nil caller has no join and fails closed", func(t *testing.T) {
		join, args := gatewayWhitelistJoin(nil)
		require.Empty(t, join)
		require.Nil(t, args)
		require.Equal(t, "access_policy <> 'whitelist'", gatewayWhitelistPredicate(nil))
	})

	t.Run("platform bypass skips filtering entirely", func(t *testing.T) {
		caller := &types.GatewayWhitelistCaller{NsUUID: "platform-ns", Bypass: true}
		join, args := gatewayWhitelistJoin(caller)
		require.Empty(t, join)
		require.Nil(t, args)
		require.Empty(t, gatewayWhitelistPredicate(caller))
	})

	t.Run("api key identity matches its namespace uuid by equality", func(t *testing.T) {
		caller := &types.GatewayWhitelistCaller{NsUUID: "ns-uuid", NamespaceUUID: "ns-uuid"}
		join, args := gatewayWhitelistJoin(caller)
		require.Contains(t, join, "g.namespace_uuid = ?")
		require.NotContains(t, join, "namespaces ns")
		require.Equal(t, []any{"ns-uuid"}, args)
		require.Equal(t, "(access_policy <> 'whitelist' OR gw.id IS NOT NULL)", gatewayWhitelistPredicate(caller))
	})

	t.Run("validated organization selection matches by equality like an api key", func(t *testing.T) {
		// The component validates membership before setting NamespaceUUID, so
		// the store stays a single-row equality probe (no correlated subquery).
		caller := &types.GatewayWhitelistCaller{NsUUID: "user-uuid", UserUUID: "user-uuid", NamespaceUUID: "org-ns-uuid"}
		join, args := gatewayWhitelistJoin(caller)
		require.Contains(t, join, "g.namespace_uuid = ?")
		require.NotContains(t, join, "namespaces ns")
		require.Equal(t, []any{"org-ns-uuid"}, args)
		require.Equal(t, "(access_policy <> 'whitelist' OR gw.id IS NOT NULL)", gatewayWhitelistPredicate(caller))
	})

	t.Run("personal identity without selection matches own namespace only", func(t *testing.T) {
		caller := &types.GatewayWhitelistCaller{NsUUID: "user-uuid", UserUUID: "user-uuid"}
		join, args := gatewayWhitelistJoin(caller)
		require.Contains(t, join, "ns.namespace_type = 'user'")
		require.Contains(t, join, "ns.user_id = (SELECT u.id FROM users u WHERE u.uuid = ?)")
		require.NotContains(t, strings.ToUpper(join), "UNION")
		require.NotContains(t, join, "members m")
		require.Equal(t, []any{"user-uuid"}, args)
		require.Equal(t, "(access_policy <> 'whitelist' OR gw.id IS NOT NULL)", gatewayWhitelistPredicate(caller))
	})

	t.Run("anonymous caller fails closed", func(t *testing.T) {
		caller := &types.GatewayWhitelistCaller{}
		join, args := gatewayWhitelistJoin(caller)
		require.Empty(t, join)
		require.Nil(t, args)
		require.Equal(t, "access_policy <> 'whitelist'", gatewayWhitelistPredicate(caller))
	})
}
