package middleware

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/gitlfs"
	"opencsg.com/csghub-server/common/types"
)

// authenticateLFS rejects use after key removal, account reassignment or repository replacement.
func (s gitJWTStores) authenticateLFS(c *gin.Context, cfg *config.Config, token string) (gitJWTClaimsIdentity, *database.User, error) {
	claims, err := gitlfs.Parse(cfg, token)
	if err != nil {
		return gitJWTClaimsIdentity{}, nil, errorx.ErrInvalidAuthHeader
	}
	kind := types.RepositoryType(c.GetString("repo_type"))
	namespace, name := c.GetString("namespace"), c.GetString("name")
	path := gitlfs.RepositoryPath(kind, namespace, name)
	if path != claims.Repository || !allowsLFSOperation(c, claims.Operation) {
		return gitJWTClaimsIdentity{}, nil, errorx.ErrForbidden
	}
	ctx := c.Request.Context()
	key, err := s.keys.FindByID(ctx, claims.KeyID)
	if err != nil || key == nil || key.ID != claims.KeyID || key.User == nil ||
		key.User.UUID != claims.Subject || key.User.Username == "" {
		return gitJWTClaimsIdentity{}, nil, errorx.ErrInvalidAuthHeader
	}
	repo, err := s.repos.FindByPath(ctx, kind, namespace, name)
	if err != nil || repo == nil || repo.ID != claims.RepositoryID {
		return gitJWTClaimsIdentity{}, nil, errorx.ErrForbidden
	}
	return gitJWTClaimsIdentity{userUUID: claims.Subject, repository: claims.Repository, issuedAt: issuedAtUnix(claims.IssuedAt)}, key.User, nil
}

// Match the registered LFS routes, never a path prefix shared with other Git operations.
func allowsLFSOperation(c *gin.Context, op types.LFSBatchOperation) bool {
	route, ok := strings.CutPrefix(c.FullPath(), "/:repo_type/:namespace/:name/info/lfs")
	if !ok {
		return false
	}
	switch c.Request.Method {
	case http.MethodGet:
		return route == "/locks" || (route == "/:oid" && op == types.LFSBatchDownload)
	case http.MethodPut:
		return route == "/objects/:oid/:size" && op == types.LFSBatchUpload
	case http.MethodPost:
		switch route {
		case "/objects/batch":
			return matchesLFSBatchOperation(c, string(op))
		case "/verify", "/locks", "/locks/verify", "/locks/:lid/unlock":
			return op == types.LFSBatchUpload
		}
	}
	return false
}
