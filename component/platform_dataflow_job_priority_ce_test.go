//go:build !ee && !saas

package component

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/errorx"
)

func TestPlatformDataflowComponent_ResolveJobPriorityCE(t *testing.T) {
	ctx := context.TODO()
	c := &platformDataflowComponentImpl{}

	priority, err := resolveJobPriority(ctx, c.priorityStore, "cluster-1", 0)
	require.NoError(t, err)
	require.Zero(t, priority)

	priority, err = resolveJobPriority(ctx, c.priorityStore, "cluster-1", 3)
	require.ErrorIs(t, err, errorx.ErrInvalidJobPriority)
	require.Zero(t, priority)
}
