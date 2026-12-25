//go:build !ee && !saas

package component

import (
	"context"

	v1 "knative.dev/serving/pkg/apis/serving/v1"
	"opencsg.com/csghub-server/builder/deploy/cluster"
	"opencsg.com/csghub-server/common/types"
)

const spaceAdmissionEnabled = false

func prepareSpaceRun(*types.SVCRequest) error { return nil }

func checkModelUpdate(*v1.Service) error { return nil }

func (s *serviceComponentImpl) publishService(ctx context.Context, cluster *cluster.Cluster, service *v1.Service) (bool, error) {
	return s.replaceService(ctx, cluster, service)
}

func ServingSpace(context.Context, cluster.Pool, string, types.StatusRequest) (*types.ServingSpaceRelease, error) {
	return nil, nil
}
