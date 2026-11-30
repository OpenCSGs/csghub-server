//go:build !ee && !saas

package types

import common "opencsg.com/csghub-server/common/types"

func extractRoutingWeights(data []byte) ([]byte, *common.RoutingWeights, error) {
	return data, nil, nil
}
