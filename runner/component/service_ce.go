//go:build !ee && !saas

package component

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	v1 "knative.dev/serving/pkg/apis/serving/v1"
	"opencsg.com/csghub-server/builder/deploy/cluster"
	"opencsg.com/csghub-server/common/types"
)

func (s *serviceComponentImpl) runServiceMultiHost(ctx context.Context, req types.SVCRequest) error {
	return fmt.Errorf("multi-host inference is not supported")
}

func (s *serviceComponentImpl) RemoveWorkset(ctx context.Context, cluster cluster.Cluster, ksvc *v1.Service) error {
	return nil
}

// applyModelCache is a no-op in CE builds: the shared model cache is an
// enterprise feature, so the image keeps downloading into the user's volume.
func (s *serviceComponentImpl) applyModelCache(_ context.Context, _ *cluster.Cluster, _ types.SVCRequest, _ *v1.Service) {
}

// detachModelCache is a no-op in CE builds: services never use the cache.
func (s *serviceComponentImpl) detachModelCache(_ context.Context, _ *v1.Service) {
}

// runModelCacheGC is a no-op in CE builds: there is no shared model cache to clean.
func (s *serviceComponentImpl) runModelCacheGC(_ <-chan struct{}, _ *cluster.Cluster) {
}

// runPVCExpander is a no-op in CE builds: volume auto-expansion is an
// enterprise feature.
func (s *serviceComponentImpl) runPVCExpander(_ <-chan struct{}, _ *cluster.Cluster) {
}

// userPVCStorageSize keeps the legacy size in CE builds.
func (s *serviceComponentImpl) userPVCStorageSize(_ context.Context, _ *cluster.Cluster, legacySize string) string {
	return legacySize
}

// adoptUserPVC is a no-op in CE builds: nothing expands existing volumes.
func (s *serviceComponentImpl) adoptUserPVC(_ context.Context, _ *cluster.Cluster, _ *corev1.PersistentVolumeClaim) {
}
