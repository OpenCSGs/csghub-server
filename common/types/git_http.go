package types

import (
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"

	pb "gitlab.com/gitlab-org/gitaly/v16/proto/go/gitalypb"
)

const LfsMediaType = "application/vnd.git-lfs+json"

var (
	oidPattern      = regexp.MustCompile(`^[a-f\d]{64}$`)
	ErrHashMismatch = errors.New("content hash does not match OID")
	ErrSizeMismatch = errors.New("content size does not match")
)

type LFSBatchOperation string

const (
	LFSBatchUpload   LFSBatchOperation = "upload"
	LFSBatchDownload LFSBatchOperation = "download"
)

type InfoRefsReq struct {
	Namespace   string         `json:"namespace"`
	Name        string         `json:"name"`
	RepoType    RepositoryType `json:"repo_type"`
	Rpc         string         `json:"rpc"`
	GitProtocol string         `json:"git_protocol"`
	CurrentUser string         `json:"current_user"`
}

type GitUploadPackReq struct {
	Namespace     string              `json:"namespace"`
	Name          string              `json:"name"`
	RepoType      RepositoryType      `json:"repo_type"`
	GitProtocol   string              `json:"git_protocol"`
	Request       *http.Request       `json:"request"`
	Writer        http.ResponseWriter `json:"writer"`
	CurrentUser   string              `json:"current_user"`
	ContentLength int64               `json:"content-length"`
}

type GitReceivePackReq = GitUploadPackReq

type BatchRequest struct {
	Operation     LFSBatchOperation `json:"operation"`
	Transfers     []string          `json:"transfers,omitempty"`
	Ref           *Reference        `json:"ref,omitempty"`
	Objects       []Pointer         `json:"objects"`
	Authorization string            `json:"authorization"`
	Namespace     string            `json:"namespace"`
	Name          string            `json:"name"`
	RepoType      RepositoryType    `json:"repo_type"`
	CurrentUser   string            `json:"current_user"`
	UploadID      string            `json:"upload_id"`
}

type UploadRequest struct {
	Oid         string         `json:"oid"`
	Size        int64          `json:"size"`
	CurrentUser string         `json:"current_user"`
	Namespace   string         `json:"namespace"`
	Name        string         `json:"name"`
	RepoType    RepositoryType `json:"repo_type"`
}

type DownloadRequest struct {
	Oid         string         `json:"oid"`
	Size        int64          `json:"size"`
	CurrentUser string         `json:"current_user"`
	Namespace   string         `json:"namespace"`
	Name        string         `json:"name"`
	RepoType    RepositoryType `json:"repo_type"`
	SaveAs      string         `json:"save_as"`
}

type VerifyRequest struct {
	CurrentUser string         `json:"current_user"`
	Namespace   string         `json:"namespace"`
	Name        string         `json:"name"`
	RepoType    RepositoryType `json:"repo_type"`
}

type Reference struct {
	Name string `json:"name"`
}

// Pointer identifies an LFS object and carries transient download information when needed.
type Pointer struct {
	Oid             string      `json:"oid"`
	Size            int64       `json:"size"`
	DownloadURL     string      `json:"download_url,omitempty"`
	DownloadHeaders http.Header `json:"-"`
}

// MetaFileIdentifier is the string appearing at the first line of LFS pointer files.
// https://github.com/git-lfs/git-lfs/blob/master/docs/spec.md
const MetaFileIdentifier = "version https://git-lfs.github.com/spec/v1"

// MetaFileOidPrefix appears in LFS pointer files on a line before the sha256 hash.
const MetaFileOidPrefix = "oid sha256:"

// StringContent returns the string representation of the pointer
// https://github.com/git-lfs/git-lfs/blob/main/docs/spec.md#the-pointer
func (p Pointer) StringContent() string {
	return fmt.Sprintf("%s\n%s%s\nsize %d\n", MetaFileIdentifier, MetaFileOidPrefix, p.Oid, p.Size)
}

type BatchResponse struct {
	Transfer string            `json:"transfer,omitempty"`
	Objects  []*ObjectResponse `json:"objects"`
}

type Link struct {
	Href      string         `json:"href"`
	Header    map[string]any `json:"header,omitempty"`
	ExpiresAt *time.Time     `json:"expires_at,omitempty"`
}

type ObjectResponse struct {
	Pointer
	Actions map[string]*Link `json:"actions,omitempty"`
	Error   *ObjectError     `json:"error,omitempty"`
}

type ObjectError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// AuthorizedSSHKey carries an opaque, numeric GitLab Shell handle for the key.
type AuthorizedSSHKey struct {
	ID  int64  `json:"id"`
	Key string `json:"key"`
}

type SSHAllowedReq struct {
	Namespace     string         `json:"namespace"`
	Name          string         `json:"name"`
	RepoType      RepositoryType `json:"repo_type"`
	Action        string         `json:"action"`
	Repo          string         `json:"project"`
	Changes       string         `json:"changes"`
	Protocol      string         `json:"protocol"`
	KeyID         string         `json:"key_id,omitempty"`
	Username      string         `json:"username,omitempty"`
	Krb5Principal string         `json:"krb5principal,omitempty"`
	CheckIP       string         `json:"check_ip,omitempty"`
	NamespacePath string         `json:"namespace_path,omitempty"`
}

type SSHAllowedResp struct {
	Success          bool          `json:"status"`
	Message          string        `json:"message"`
	Repo             string        `json:"gl_repository"`
	UserID           string        `json:"gl_id"`
	KeyType          string        `json:"gl_key_type"`
	KeyID            int64         `json:"gl_key_id"`
	ProjectID        int           `json:"gl_project_id"`
	RootNamespaceID  int           `json:"gl_root_namespace_id"`
	Username         string        `json:"gl_username"`
	GitConfigOptions []string      `json:"git_config_options"`
	Gitaly           Gitaly        `json:"gitaly"`
	GitProtocol      string        `json:"git_protocol"`
	Payload          CustomPayload `json:"payload"`
	ConsoleMessages  []string      `json:"gl_console_messages"`
	Who              string
	StatusCode       int
	// NeedAudit indicates whether git event should be audited to rails.
	NeedAudit bool `json:"need_audit"`
}

type CustomPayload struct {
	Action string            `json:"action"`
	Data   CustomPayloadData `json:"data"`
}

type CustomPayloadData struct {
	APIEndpoints                            []string          `json:"api_endpoints"`
	Username                                string            `json:"gl_username"`
	PrimaryRepo                             string            `json:"primary_repo"`
	UserID                                  string            `json:"gl_id,omitempty"`
	RequestHeaders                          map[string]string `json:"request_headers"`
	GeoProxyDirectToPrimary                 bool              `json:"geo_proxy_direct_to_primary"`
	GeoProxyFetchDirectToPrimary            bool              `json:"geo_proxy_fetch_direct_to_primary"`
	GeoProxyFetchDirectToPrimaryWithOptions bool              `json:"geo_proxy_fetch_direct_to_primary_with_options"`
	GeoProxyFetchSSHDirectToPrimary         bool              `json:"geo_proxy_fetch_ssh_direct_to_primary"`
	GeoProxyPushSSHDirectToPrimary          bool              `json:"geo_proxy_push_ssh_direct_to_primary"`
}

type Gitaly struct {
	Repo     pb.Repository     `json:"repository"`
	Address  string            `json:"address"`
	Token    string            `json:"token"`
	Features map[string]string `json:"features"`
}

type LfsAuthenticateReq struct {
	Namespace string         `json:"namespace"`
	Name      string         `json:"name"`
	RepoType  RepositoryType `json:"repo_type"`
	Operation string         `json:"operation"`
	Repo      string         `json:"project"`
	KeyID     string         `json:"key_id,omitempty"`
	UserID    string         `json:"user_id,omitempty"`
}

type LfsAuthenticateResp struct {
	Username  string `json:"username"`
	LfsToken  string `json:"lfs_token"`
	RepoPath  string `json:"repository_http_path"`
	ExpiresIn int    `json:"expires_in"`
}

type GitalyAllowedReq struct {
	Action       string `json:"action"`
	GlRepository string `json:"gl_repository"`
	Project      string `json:"project"`
	Changes      string `json:"changes"`
	Protocol     string `json:"protocol"`
	Env          string `json:"env"`
	UserID       string `json:"user_id"`
	Username     string `json:"username"`
	KeyID        string `json:"key_id"`
	CheckIP      string `json:"check_ip"`
	PushOptions  string `json:"push_options"`
	RelativePath string `json:"relative_path"`
	GitEnv       GitEnv `json:"git_env"`
}

func (g *GitalyAllowedReq) GetRepoTypeNamespaceAndName() (RepositoryType, string, string) {
	paths := strings.Split(g.GlRepository, "/")
	return RepositoryType(strings.TrimSuffix(paths[0], "s")), paths[1], paths[2]
}

func (g *GitalyAllowedReq) GetRevision() string {
	strs := strings.Split(g.Changes, " ")
	return strs[1]
}

type GitEnv struct {
	GitAlternateObjectDirectoriesRelative []string `json:"GIT_ALTERNATE_OBJECT_DIRECTORIES_RELATIVE"`
	GitObjectDirectoryRelative            string   `json:"GIT_OBJECT_DIRECTORY_RELATIVE"`
}

type CompleteMultipartUploadReq struct {
	ObjectKey string `form:"objectKey"`
	UploadID  string `form:"uploadId"`
	ExpiresAt string `form:"expiresAt"`
	Signature string `form:"signature"`
}

type CompleteMultipartUploadBody struct {
	Oid   string `json:"oid"`
	Parts []Part `json:"parts"`
}

type Part struct {
	PartNumber int    `json:"partNumber"`
	Etag       string `json:"etag"`
}

func (p Pointer) Valid() bool {
	if len(p.Oid) != 64 {
		return false
	}
	if !oidPattern.MatchString(p.Oid) {
		return false
	}
	if p.Size < 0 {
		return false
	}
	return true
}

func (p Pointer) RelativePath() string {
	if len(p.Oid) < 5 {
		return p.Oid
	}

	return path.Join(p.Oid[0:2], p.Oid[2:4], p.Oid[4:])
}
