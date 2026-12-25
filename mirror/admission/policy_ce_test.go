//go:build !saas

package admission

import (
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/types"
)

func TestModelMirrorPolicyDisabled(t *testing.T) {
	require.False(t, Enabled)
	_, err := CheckMetadata(t.Context(), nil, types.ModelRepo, types.ModelSafetyRequest{Path: "org/Heretic"})
	require.NoError(t, err)
}
