package admission

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"opencsg.com/csghub-server/common/modelmirror"
	"opencsg.com/csghub-server/common/types"
)

var errMetadataChanged = errors.New("mirror metadata changed since admission")

// pendingNoLFSPrefix marks a running repo task that checked for LFS and started publication.
const pendingNoLFSPrefix = "model-mirror-publish-no-lfs:"

func RequireApproval(repoType types.RepositoryType, commit, receipt string) error {
	if Applies(repoType) {
		snapshot, err := modelmirror.ReadSnapshot(commit, receipt)
		if err == nil && snapshot.MetadataDigest == "" {
			return modelmirror.ErrApprovalRequired
		}
		return err
	}
	return nil
}

// CanPublish is the eligibility predicate for a locked, private model with a pending publication request.
func CanPublish(e modelmirror.PublicationEvidence) bool {
	if err := checkPublication(e); err != nil {
		slog.Warn("model mirror publication held", "repo_id", e.RepositoryID, "commit", e.Commit, "reason", err)
		return false
	}
	return true
}

func checkPublication(e modelmirror.PublicationEvidence) error {
	if e.TaskStatus != types.MirrorLfsSyncFinished {
		return fmt.Errorf("mirror task status is %s", e.TaskStatus)
	}
	if e.SensitiveCheck != types.SensitiveCheckPass && e.SensitiveCheck != types.SensitiveCheckSkip {
		return fmt.Errorf("sensitive check status is %v", e.SensitiveCheck)
	}
	if Enabled {
		snapshot, err := modelmirror.ReadSnapshot(e.Commit, e.Receipt)
		if err != nil || snapshot.MetadataDigest == "" {
			return modelmirror.ErrApprovalRequired
		}
		if snapshot.MetadataDigest != MetadataDigest(e.SourceURL, e.Path, e.Description) {
			return errMetadataChanged
		}
	}
	return nil
}

func Applies(repoType types.RepositoryType) bool { return Enabled && repoType == types.ModelRepo }

func ResumeWithoutLFS(repoType types.RepositoryType, payload string) (string, bool) {
	if !Applies(repoType) {
		return "", false
	}
	return strings.CutPrefix(payload, pendingNoLFSPrefix)
}

func NoLFSCheckpoint(receipt string) string { return pendingNoLFSPrefix + receipt }
