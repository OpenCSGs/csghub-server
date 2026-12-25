//go:build !ee && !saas

package component

import (
	"context"
	"errors"
	"opencsg.com/csghub-server/common/types"
)

func (*spaceResourceComponentImpl) resolveActorPool(context.Context, string, types.HardWare) (types.WorkerPoolRef, error) {
	return types.WorkerPoolRef{}, errors.New("unsupported scenario")
}
func (*spaceResourceComponentImpl) actorCapacity(context.Context, string) (string, capacityCheck) {
	return "", unavailableActor
}
