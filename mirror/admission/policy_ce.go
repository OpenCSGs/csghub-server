//go:build !saas

package admission

import (
	"context"

	"opencsg.com/csghub-server/common/modelmirror"
	"opencsg.com/csghub-server/common/types"
)

func CheckMetadata(context.Context, types.ModelSafetyScan, types.RepositoryType, types.ModelSafetyRequest) (string, error) {
	return "", nil
}
func RequireReviewApproval(string, []string) error { return nil }
func ReviewCommit(context.Context, types.ModelSafetyScan, []string, string) modelmirror.AdmitCommit {
	return nil
}

const Enabled = false

func IsPolicyHold(error) bool { return false }

func MetadataDigest(string, string, string) string { return "" }

func RequireMetadataApproval(string, string, []string) error { return nil }

func PublishPending(ctx context.Context, _ types.ModelSafetyScan, _ []string, id int64, publish func(context.Context, int64, func(modelmirror.PublicationEvidence) bool) error) error {
	return publish(ctx, id, CanPublish)
}
