//go:build !ee && !saas

package component

import (
	"context"
	"fmt"
	"time"

	"github.com/argoproj/argo-workflows/v3/pkg/apis/workflow/v1alpha1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"opencsg.com/csghub-server/builder/deploy/cluster"
	"opencsg.com/csghub-server/common/types"
)

func validateSpaceBuild(types.ImageBuilderRequest) error { return nil }

func configureSpaceBuild(*v1alpha1.Template) {}

func setSpaceBuildResult(event *types.ImageBuilderEvent, wf *v1alpha1.Workflow, _ *buildIdentity) {
	event.Message = wf.Status.Message
}

// Preserve replacement of an existing workflow in CE.
func (ibc *imagebuilderComponentImpl) submitBuild(ctx context.Context, cluster *cluster.Cluster, wf *v1alpha1.Workflow) error {
	workflows := cluster.ArgoClient.ArgoprojV1alpha1().Workflows(ibc.config.Cluster.SpaceNamespace)
	_, err := workflows.Get(ctx, wf.Name, metav1.GetOptions{})
	if err == nil {
		if err := workflows.Delete(ctx, wf.Name, metav1.DeleteOptions{}); err != nil {
			return fmt.Errorf("delete previous image build: %w", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	} else if !k8serrors.IsNotFound(err) {
		return fmt.Errorf("check previous image build: %w", err)
	}
	_, err = workflows.Create(ctx, wf, metav1.CreateOptions{})
	return err
}
