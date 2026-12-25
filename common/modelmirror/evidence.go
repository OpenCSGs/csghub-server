package modelmirror

import (
	"iter"
	"strings"

	"opencsg.com/csghub-server/common/types"
)

// README is one root README at the requested commit. Unavailable covers entries
// that cannot be represented as bounded plain text (including links and LFS pointers).
type README struct {
	Text        string
	Unavailable bool
}

type AdmitCommit func(commit string, files iter.Seq2[README, error]) error

// PublicationEvidence describes a model selected for pending visibility publication.
type PublicationEvidence struct {
	RepositoryID                 int64
	TaskStatus                   types.MirrorTaskStatus
	SensitiveCheck               types.SensitiveCheckStatus
	SourceURL, Path, Description string
	Commit, Receipt              string
}

func IsREADME(name string) bool {
	switch strings.ToLower(name) {
	case "readme", "readme.md", "readme.markdown", "readme.rst", "readme.txt":
		return true
	default:
		return false
	}
}
