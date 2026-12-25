package middleware

import (
	"compress/gzip"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

const gitSuffix = ".git"

func GitHTTPParamMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		name := c.Param("name")
		namespace := c.Param("namespace")
		repo_type := strings.TrimSuffix(c.Param("repo_type"), "s")

		if namespace == "" {
			httpbase.BadRequest(c, "invalid repository namespace")
			return
		}

		if repo_type == "" {
			httpbase.BadRequest(c, "invalid repository repository type")
			return
		}

		if name == "" || strings.TrimSuffix(name, gitSuffix) == "" {
			httpbase.BadRequest(c, "invalid repository name")
			return
		}

		if strings.HasSuffix(name, gitSuffix) {
			c.Set("name", strings.TrimSuffix(name, gitSuffix))
		} else {
			c.Set("name", name)
		}
		c.Set("namespace", namespace)
		c.Set("repo_type", repo_type)

		c.Next()
	}
}

func ContentEncoding() gin.HandlerFunc {
	return func(c *gin.Context) {
		var (
			body io.ReadCloser
			err  error
		)

		contentEncoding := c.Request.Header.Get("Content-Encoding")
		switch contentEncoding {
		case "":
			body = c.Request.Body
		case "gzip":
			body, err = gzip.NewReader(c.Request.Body)
		default:
			err = fmt.Errorf("unsupported content encoding: %s", contentEncoding)
		}

		if err != nil {
			httpbase.BadRequest(c, err.Error())
			c.Abort()
			return
		}
		defer body.Close()

		c.Request.Body = body
		c.Request.Header.Del("Content-Encoding")

		c.Next()
	}
}

// GetCurrentUserFromHeader authenticates Git credentials before checking their owner account.
func GetCurrentUserFromHeader() gin.HandlerFunc {
	return gitAccountAuthenticator(database.NewUserStore())
}

// gitAccountAuthenticator identifies Git users and enforces account restrictions where enabled.
func gitAccountAuthenticator(store database.UserStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		if httpbase.GetAuthType(c) == httpbase.AuthTypeJwt {
			c.Next()
			return
		}
		header := c.GetHeader(types.HeaderAuthorization)
		var token, username string
		switch {
		case strings.HasPrefix(header, types.HeaderBasicPrefix):
			raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(header, types.HeaderBasicPrefix))
			if err != nil {
				c.Next()
				return
			}
			var ok bool
			username, token, ok = strings.Cut(string(raw), ":")
			if !ok || username == "" || token == "" {
				c.Next()
				return
			}
		case strings.HasPrefix(header, types.HeaderBearerPrefix):
			token = strings.TrimPrefix(header, types.HeaderBearerPrefix)
		default:
			c.Next()
			return
		}
		user, err := store.FindByGitAccessToken(c.Request.Context(), token)
		if errors.Is(err, errorx.ErrDatabaseNoRows) {
			c.Next()
			return
		}
		if err != nil {
			abortAuthentication(c, err)
			return
		}
		if user == nil || user.LoginFrozen || user.CheckAccountStatus() != nil || (username != "" && username != user.Username) {
			abortAuthentication(c, errorx.ErrInvalidAuthHeader)
			return
		}
		httpbase.SetCurrentUser(c, user.Username)
		httpbase.SetCurrentUserUUID(c, user.UUID)
		httpbase.SetAuthType(c, httpbase.AuthTypeGitAccessToken)
		httpbase.SetCurrentTokenPermission(c, user.MatchedTokenPermission)
		c.Next()
	}
}

// GitJWTAuthenticator accepts server JWTs in Bearer or HTTP Basic password fields.
// Ordinary Git tokens continue through the existing Git-token authentication path.
// Redis initialization errors must prevent the API router from starting.
func GitJWTAuthenticator(cfg *config.Config) (gin.HandlerFunc, error) {
	rc, err := cache.NewCache(context.Background(), cache.RedisConfig{Addr: cfg.Redis.Endpoint, Username: cfg.Redis.User, Password: cfg.Redis.Password})
	if err != nil {
		return nil, fmt.Errorf("initialize Git JWT revocation store: %w", err)
	}
	return gitJWTAuthenticator(cfg, database.NewUserStore(), rc), nil
}

type gitJWTClaimsIdentity struct {
	userUUID   string
	issuedAt   int64
	sessionID  string
	repository string
}

// gitJWTAuthenticator revalidates the immutable user identity on every Git/LFS request.
func gitJWTAuthenticator(cfg *config.Config, users database.UserStore, rc cache.RedisClient) gin.HandlerFunc {
	return gitJWTStores{users: users, keys: database.NewSSHKeyStore(), repos: database.NewRepoStore()}.authenticator(cfg, rc)
}

type gitJWTStores struct {
	users database.UserStore
	keys  database.SSHKeyStore
	repos database.RepoStore
}

func (s gitJWTStores) authenticator(cfg *config.Config, rc cache.RedisClient) gin.HandlerFunc {
	return func(c *gin.Context) {
		header := c.GetHeader(types.HeaderAuthorization)
		token := strings.TrimPrefix(header, types.HeaderBearerPrefix)
		username, password, basic := c.Request.BasicAuth()
		if basic {
			token = password
		}
		if (!basic && !strings.HasPrefix(header, types.HeaderBearerPrefix)) || !strings.Contains(token, ".") {
			c.Next()
			return
		}
		if err := checkJWTBlacklist(c.Request.Context(), rc, nil, token); err != nil {
			abortAuthentication(c, err)
			return
		}
		identity, user, err := s.authenticate(c, cfg, token)
		if err != nil {
			abortAuthentication(c, err)
			return
		}
		if user == nil || user.LoginFrozen || user.CheckAccountStatus() != nil || (basic && (username == "" || username != user.Username)) {
			abortAuthentication(c, errorx.ErrInvalidAuthHeader)
			return
		}
		if err := s.users.CheckTokenIdentity(c.Request.Context(), identity.userUUID, identity.issuedAt); err != nil {
			abortAuthentication(c, err)
			return
		}
		if identity.repository == "" {
			if err := checkGitAdminSessionIdle(c.Request.Context(), cfg, rc, user, identity.sessionID); err != nil {
				abortAuthentication(c, err)
				return
			}
		}
		httpbase.SetCurrentUser(c, user.Username)
		httpbase.SetCurrentUserUUID(c, user.UUID)
		if identity.sessionID != "" {
			httpbase.SetCurrentJWTSessionID(c, identity.sessionID)
		}
		httpbase.SetAuthType(c, httpbase.AuthTypeJwt)
		c.Next()
	}
}

// authenticate resolves the account only after validating each credential's scope.
func (s gitJWTStores) authenticate(c *gin.Context, cfg *config.Config, token string) (gitJWTClaimsIdentity, *database.User, error) {
	if cfg == nil {
		return gitJWTClaimsIdentity{}, nil, errorx.ErrInvalidAuthHeader
	}
	identity, err := gitJWTIdentity(cfg.JWT.SigningKey, token)
	if err != nil {
		return s.authenticateLFS(c, cfg, token)
	}
	if identity.repository != "" {
		if err := authorizeGitReadRequest(c, identity.repository); err != nil {
			return identity, nil, err
		}
	}
	user, err := s.users.FindByUUID(c.Request.Context(), identity.userUUID, gitJWTUserQueryOptions(identity.repository == "")...)
	return identity, user, err
}

// gitJWTIdentity accepts login JWTs and the separately scoped Git read JWT format.
func gitJWTIdentity(key, token string) (gitJWTClaimsIdentity, error) {
	if claims, err := parseGitReadJWT(key, token); err == nil {
		return gitJWTClaimsIdentity{
			userUUID:   claims.Subject,
			issuedAt:   issuedAtUnix(claims.IssuedAt),
			repository: claims.Repository,
		}, nil
	}
	claims := new(types.JWTClaims)
	_, err := jwt.ParseWithClaims(token, claims, func(*jwt.Token) (interface{}, error) { return []byte(key), nil }, jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer("OpenCSG"), jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithStrictDecoding())
	if err != nil || claims.UUID == "" || len(claims.Audience) != 0 {
		return gitJWTClaimsIdentity{}, errorx.ErrInvalidAuthHeader
	}
	return gitJWTClaimsIdentity{
		userUUID:  claims.UUID,
		issuedAt:  claims.IssuedAtUnix(),
		sessionID: claims.ID,
	}, nil
}

// authorizeGitReadRequest limits Git read JWTs to upload-pack and LFS downloads for one repo.
// The bounded LFS body is restored so the handler performs its normal validation.
func authorizeGitReadRequest(c *gin.Context, repository string) error {
	expected := "/" + c.Param("repo_type") + "/" + c.Param("namespace") + "/" + strings.TrimSuffix(c.Param("name"), ".git") + ".git"
	if expected != repository {
		return errorx.ErrForbidden
	}
	suffix := strings.TrimPrefix(c.Request.URL.Path, "/"+c.Param("repo_type")+"/"+c.Param("namespace")+"/"+c.Param("name"))
	if c.Request.Method == "GET" && suffix == "/info/refs" && c.Query("service") == "git-upload-pack" {
		return nil
	}
	if c.Request.Method == "POST" && suffix == "/git-upload-pack" {
		return nil
	}
	if c.Request.Method == "POST" && suffix == "/info/lfs/objects/batch" {
		if isReadOnlyLFSBatchBody(c) {
			return nil
		}
	}
	// LFS direct downloads are GET /info/lfs/:oid, never upload/lock routes.
	if c.Request.Method == "GET" && strings.HasPrefix(suffix, "/info/lfs/") {
		oid := strings.TrimPrefix(suffix, "/info/lfs/")
		if len(oid) == 64 && !strings.Contains(oid, "/") {
			return nil
		}
	}
	return errorx.ErrForbidden
}
