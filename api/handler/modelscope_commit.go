package handler

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"path"
	"strings"

	"opencsg.com/csghub-server/common/types"
)

type modelScopeCommitRequest struct {
	Message string                   `json:"commit_message"`
	Actions []modelScopeCommitAction `json:"actions"`
}
type modelScopeCommitAction struct {
	Action   string `json:"action"`
	Path     string `json:"path"`
	Type     string `json:"type"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
	Content  string `json:"content"`
	Encoding string `json:"encoding"`
}

func convertModelScopeCommit(req modelScopeCommitRequest) (types.CommitFilesReq, error) {
	result := types.CommitFilesReq{Message: req.Message}
	if len(req.Actions) == 0 {
		return result, fmt.Errorf("no actions")
	}
	seen := make(map[string]struct{}, len(req.Actions))
	for _, a := range req.Actions {
		if a.Path == "" || strings.Contains(a.Path, "\\") || strings.HasPrefix(a.Path, "/") || path.Clean(a.Path) != a.Path || a.Path == ".." || strings.HasPrefix(a.Path, "../") || a.Path == "." {
			return result, fmt.Errorf("invalid path")
		}
		for _, part := range strings.Split(a.Path, "/") {
			if strings.EqualFold(part, ".git") {
				return result, fmt.Errorf("invalid path")
			}
		}
		if _, ok := seen[a.Path]; ok {
			return result, fmt.Errorf("duplicate path")
		}
		seen[a.Path] = struct{}{}
		if a.Action != "create" && a.Action != "update" && a.Action != "delete" {
			return result, fmt.Errorf("invalid action")
		}
		f := types.CommitFileReq{Path: a.Path, Action: types.CommitAction(a.Action)}
		if a.Action != "delete" {
			switch a.Type {
			case "normal":
				if a.Encoding != "base64" {
					return result, fmt.Errorf("invalid encoding")
				}
				b, e := base64.StdEncoding.DecodeString(a.Content)
				if e != nil || int64(len(b)) != a.Size {
					return result, fmt.Errorf("invalid content")
				}
				f.Content = a.Content
			case "lfs":
				hash, e := hex.DecodeString(a.SHA256)
				if e != nil || len(hash) != 32 || a.SHA256 != strings.ToLower(a.SHA256) || a.Size < 0 {
					return result, fmt.Errorf("invalid lfs pointer")
				}
				pointer := fmt.Sprintf("version https://git-lfs.github.com/spec/v1\noid sha256:%s\nsize %d\n", a.SHA256, a.Size)
				f.Content = base64.StdEncoding.EncodeToString([]byte(pointer))
			default:
				return result, fmt.Errorf("invalid file type")
			}
		}
		result.Files = append(result.Files, f)
	}
	return result, nil
}
