//go:build !ee && !saas

package component

import (
	"context"

	commontypes "opencsg.com/csghub-server/common/types"
)

func (m *openaiComponentImpl) hasSharedEndpointAccess(
	_ context.Context,
	_ *commontypes.InternalModelInfo,
	_ string,
) bool {
	return false
}
