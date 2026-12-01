package types_test

import (
	"testing"

	"github.com/gin-gonic/gin/binding"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/types"
)

// TestInvitationActivityStatusValidateAcceptsListableStatuses keeps the
// validation contract aligned with every status the invitation activity list
// can return.
func TestInvitationActivityStatusValidateAcceptsListableStatuses(t *testing.T) {
	statuses := []types.InvitationActivityStatus{
		types.InvitationActivityStatusPending,
		types.InvitationActivityStatusAwarded,
		types.InvitationActivityStatusFailed,
		types.InvitationActivityStatusExpired,
		types.InvitationActivityStatusLimitReached,
		types.InvitationActivityStatusNoActivity,
	}
	for _, status := range statuses {
		t.Run(string(status), func(t *testing.T) {
			require.NoError(t, status.Validate())
		})
	}
	require.Error(t, types.InvitationActivityStatus("unknown").Validate())
}

// TestInvitationActivityFilterAcceptsListableStatuses proves callers that use
// transport binding can filter by the same statuses the list API returns.
func TestInvitationActivityFilterAcceptsListableStatuses(t *testing.T) {
	statuses := []types.InvitationActivityStatus{
		types.InvitationActivityStatusPending,
		types.InvitationActivityStatusAwarded,
		types.InvitationActivityStatusFailed,
		types.InvitationActivityStatusExpired,
		types.InvitationActivityStatusLimitReached,
		types.InvitationActivityStatusNoActivity,
	}
	for _, status := range statuses {
		t.Run(string(status), func(t *testing.T) {
			filter := types.InvitationActivityFilter{
				InviterStatus: status,
				InviteeStatus: status,
			}
			require.NoError(t, binding.Validator.ValidateStruct(&filter))
		})
	}
	require.Error(t, binding.Validator.ValidateStruct(&types.InvitationActivityFilter{
		InviterStatus: types.InvitationActivityStatus("unknown"),
	}))
}
