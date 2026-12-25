package database

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cespare/xxhash/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"
	"github.com/uptrace/bun/dialect/pgdialect"
	"opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/modelmirror"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/types/enum"
)

const HashedRepoPathPrefix = "@hashed_repos"

var RepositorySourceAndPrefixMapping = map[types.RepositorySource]string{
	types.HuggingfaceSource: types.HuggingfacePrefix,
	types.OpenCSGSource:     types.OpenCSGPrefix,
	types.LocalSource:       "",
}

type XnetMigrationIntent string

const (
	XnetMigrationInactive XnetMigrationIntent = "inactive"
	XnetMigrationActive   XnetMigrationIntent = "active"
	XnetMigrationPaused   XnetMigrationIntent = "paused"
)

var (
	redisClient cache.RedisClient
	redisOnce   sync.Once
)

func escapeLikePattern(value string) string {
	var builder strings.Builder
	for _, r := range value {
		if r == '\\' || r == '%' || r == '_' {
			builder.WriteRune('\\')
		}
		builder.WriteRune(r)
	}
	return builder.String()
}

type repoStoreImpl struct {
	// rebacTupleJobClient records permission changes on this Store's business transaction.
	rebacTupleJobClient         RebacTupleJobClient
	config                      *config.Config
	db                          *DB
	DbDriver                    string
	SearchConfiguration         string
	cache                       cache.RedisClient
	repositoryDeletionJobClient RepositoryDeletionJobClient
}

type RepoStore interface {
	ReserveUploadPush(ctx context.Context, write types.UploadReviewWrite, oldOID string) error
	UploadPushes(ctx context.Context, repoID int64) ([]types.UploadPush, error)
	ResolveUploadPush(ctx context.Context, push types.UploadPush, head string) error
	PendingUploadChecks(ctx context.Context) ([]Repository, error)
	UpdateCheckedUploadStatus(ctx context.Context, review types.UploadReview, status types.SensitiveCheckStatus) error
	ListPendingModelUploads(ctx context.Context, page types.UploadReviewPage) ([]types.UploadReviewItem, int, error)
	GetUploadReview(ctx context.Context, repoID int64) (*types.UploadReview, error)
	SetUploadReview(ctx context.Context, write types.UploadReviewWrite) error
	// CreateRepoTx(ctx context.Context, tx bun.Tx, input Repository) (*Repository, error)
	CreateRepo(ctx context.Context, input Repository) (*Repository, error)
	// UpdateRepo preserves model visibility unless explicitly set and rechecks any requested public-setting guard under the row lock.
	UpdateRepo(ctx context.Context, input Repository, options ...types.RepositoryUpdateOptions) (*Repository, error)
	// VerifyModelXnetUpdateReady rechecks model-wide LFS migration under the repository row lock before XNet is enabled.
	VerifyModelXnetUpdateReady(ctx context.Context, repoID int64) error
	DeleteRepo(ctx context.Context, input Repository) error
	Find(ctx context.Context, owner, repoType, repoName string) (*Repository, error)
	FindById(ctx context.Context, id int64) (*Repository, error)
	FindByIds(ctx context.Context, ids []int64, opts ...SelectOption) ([]*Repository, error)
	FindByPath(ctx context.Context, repoType types.RepositoryType, namespace, name string) (*Repository, error)
	// FindByNamespacePath returns non-deleted repositories directly under namespace, case-insensitively.
	FindByNamespacePath(ctx context.Context, namespace string) ([]*Repository, error)
	FindByGitPath(ctx context.Context, path string) (*Repository, error)
	FindByGitPaths(ctx context.Context, paths []string, opts ...SelectOption) ([]*Repository, error)
	Exists(ctx context.Context, repoType types.RepositoryType, namespace string, name string) (bool, error)
	All(ctx context.Context) ([]*Repository, error)
	UpdateRepoFileDownloads(ctx context.Context, repo *Repository, date time.Time, clickDownloadCount int64) (err error)
	UpdateRepoCloneDownloads(ctx context.Context, repo *Repository, date time.Time, cloneCount int64) (err error)
	UpdateDownloads(ctx context.Context, repo *Repository) error
	Tags(ctx context.Context, repoID int64) (tags []Tag, err error)
	TagsWithCategory(ctx context.Context, repoID int64, category string) (tags []Tag, err error)
	// TagIDs get tag ids by repo id, if category is not empty, return only tags of the category
	TagIDs(ctx context.Context, repoID int64, category string) (tagIDs []int64, err error)
	SetUpdateTimeByPath(ctx context.Context, repoType types.RepositoryType, namespace, name string, update time.Time) error
	// PublicToUserWithAccess applies the ReBAC repository scope to a list query.
	PublicToUserWithAccess(ctx context.Context, repoType types.RepositoryType, scope RepositoryAccessScope, filter *types.RepoFilter, per, page int) (repos []*Repository, meta *types.RepoPageMeta, err error)
	// PublicToUserV2WithAccess is the tag-light variant of PublicToUserWithAccess.
	PublicToUserV2WithAccess(ctx context.Context, repoType types.RepositoryType, scope RepositoryAccessScope, filter *types.RepoFilter, per, page int) (repos []*Repository, count int, err error)
	// ListLocalModelFilterCandidates returns the repositories that the three-state
	// local-model-filter predicate left in the candidate set, with the reason
	// carried on each item.
	ListLocalModelFilterCandidates(ctx context.Context, repoType types.RepositoryType, scope *RepositoryAccessScope, filter *types.RepoFilter, excludePaths []string) (*types.LocalModelFilterCandidateResult, error)
	IsMirrorRepo(ctx context.Context, repoType types.RepositoryType, namespace, name string) (bool, error)
	ListRepoByDeployType(ctx context.Context, repoType types.RepositoryType, userID int64, search, sort string, deployType, per, page int) (repos []*Repository, count int, err error)
	WithMirror(ctx context.Context, per, page int) (repos []Repository, count int, err error)
	CleanRelationsByRepoID(ctx context.Context, repoId int64) error
	BatchCreateRepoTags(ctx context.Context, repoTags []RepositoryTag) error
	DeleteAllFiles(ctx context.Context, repoID int64) error
	DeleteAllTags(ctx context.Context, repoID int64) error
	UpdateOrCreateRepo(ctx context.Context, input Repository) (*Repository, error)
	UpdateLicenseByTag(ctx context.Context, repoID int64) error
	UpdateLicenseCompliance(ctx context.Context, repoID int64, license *string, status types.ComplianceStatus, permission types.CommercialPermission) error
	CountByRepoType(ctx context.Context, repoType types.RepositoryType) (int, error)
	GetRepoWithoutRuntimeByID(ctx context.Context, rfID int64, paths []string, batchSize, batch int) ([]Repository, error)
	GetRepoWithRuntimeByID(ctx context.Context, rfID int64, paths []string) ([]Repository, error)
	BatchGet(ctx context.Context, lastRepoID int64, batch int, filter *types.BatchGetFilter) ([]Repository, error)
	FindWithBatch(ctx context.Context, batchSize, batch int, repoTypes ...types.RepositoryType) ([]Repository, error)
	ByUser(ctx context.Context, userID int64, batchSize, batch int) ([]Repository, error)
	FindByRepoSourceWithBatch(ctx context.Context, repoSource types.RepositorySource, batchSize, batch int) ([]Repository, error)
	FindMirrorReposByUserAndSource(ctx context.Context, userID int64, source string, batchSize, batch int) ([]Repository, error)
	UpdateSourcePath(ctx context.Context, repoID int64, sourcePath, sourceType string) error
	FindMirrorReposWithBatch(ctx context.Context, batchSize, batch int) ([]Repository, error)
	BulkUpdateSourcePath(ctx context.Context, repos []*Repository) error
	FindByMirrorSourceURL(ctx context.Context, sourceURL string) (*Repository, error)
	FindWithMirror(ctx context.Context, repoType types.RepositoryType, owner, repoName string) (*Repository, error)
	RefreshLFSObjectsSize(ctx context.Context, id int64) error
	FindMirrorFinishedPrivateModelRepo(ctx context.Context) ([]*Repository, error)
	// PublishPendingModelRepo checks current ownership and private publication intent under row locks.
	// The predicate must validate task completion, sensitive-check status and edition-specific admission.
	PublishPendingModelRepo(ctx context.Context, repoID int64, eligible func(modelmirror.PublicationEvidence) bool) error
	BatchUpdate(ctx context.Context, repos []*Repository) error
	FindByRepoTypeAndPaths(ctx context.Context, repoType types.RepositoryType, path []string) ([]Repository, error)
	FindUnhashedRepos(ctx context.Context, batchSize int, lastID int64) ([]Repository, error)
	UpdateRepoSensitiveCheckStatus(ctx context.Context, repoID int64, status types.SensitiveCheckStatus) error
	GetReposBySearch(ctx context.Context, search string, repoType types.RepositoryType, page, pageSize int) ([]*Repository, int, error)
	// GetRepositoriesWithoutStatistics returns repositories without associated RepositoryStatistics
	GetRepositoriesWithoutStatistics(ctx context.Context, limit, offset int) ([]*Repository, error)
}

// RepoDescriptionStore exposes the conditional write used by asynchronous
// description generators without widening RepoStore for unrelated consumers.
type RepoDescriptionStore interface {
	UpdateDescriptionIfEmpty(ctx context.Context, repoID int64, description string) (bool, error)
}

var _ RepoDescriptionStore = (*repoStoreImpl)(nil)

// UpdateRepoSensitiveCheckStatus hides failed repositories without changing their publication intent.
func (s *repoStoreImpl) UpdateRepoSensitiveCheckStatus(ctx context.Context, repoID int64, status types.SensitiveCheckStatus) error {
	if status == types.SensitiveCheckSkip {
		return NewRepoModerationStore(s.db).skip(ctx, repoID)
	}
	update := s.db.Operator.Core.NewUpdate().
		Model(&Repository{}).
		Set("sensitive_check_status = ?", status)
	if status == types.SensitiveCheckFail {
		update.Set("private = ?", true)
	}
	_, err := update.Where("id = ?", repoID).Exec(ctx)
	if err != nil {
		return err
	}
	return nil
}

func newRepoStoreInstance(db *DB) RepoStore {
	cfg, _ := config.LoadConfig()

	redisOnce.Do(func() {
		var err error
		redisClient, err = cache.NewCache(context.Background(), cache.RedisConfig{
			Addr:     cfg.Redis.Endpoint,
			Username: cfg.Redis.User,
			Password: cfg.Redis.Password,
		})
		if err != nil {
			slog.Error("failed to init redis client", "error", err)
		}
	})

	return &repoStoreImpl{
		config:              cfg,
		db:                  db,
		DbDriver:            cfg.Database.Driver,
		SearchConfiguration: cfg.Database.SearchConfiguration,
		cache:               redisClient,
	}
}

func NewRepoStore() RepoStore {
	return newRepoStoreInstance(defaultDB)
}

// for testing with mock db
func NewRepoStoreWithDB(db *DB) RepoStore {
	return newRepoStoreInstance(db)
}

// NewRepoStoreWithDBAndDeletionJobClient creates a repository Store with
// transactional repository deletion jobs.
func NewRepoStoreWithDBAndDeletionJobClient(db *DB, jobClient RepositoryDeletionJobClient) RepoStore {
	return NewRepoStoreWithDBAndJobClients(db, jobClient, nil)
}

// NewRepoStoreWithDBAndJobClients injects repository deletion and permission job producers.
func NewRepoStoreWithDBAndJobClients(db *DB, deletionJobs RepositoryDeletionJobClient, tupleJobs RebacTupleJobClient) RepoStore {
	return newRepoStoreWithJobClients(db, deletionJobs, tupleJobs)
}

func newRepoStoreWithJobClients(db *DB, deletionJobs RepositoryDeletionJobClient, tupleJobs RebacTupleJobClient) *repoStoreImpl {
	store := newRepoStoreInstance(db).(*repoStoreImpl)
	store.repositoryDeletionJobClient = deletionJobs
	store.rebacTupleJobClient = tupleJobs
	return store
}

// for testing with mock cache
func NewRepoStoreWithCache(config *config.Config, db *DB, cache cache.RedisClient) RepoStore {
	return &repoStoreImpl{
		config:              config,
		db:                  db,
		DbDriver:            config.Database.Driver,
		SearchConfiguration: config.Database.SearchConfiguration,
		cache:               cache,
	}
}

// NewRepoStoreWithCacheAndRebacTupleJobClient injects cache and transactional permission dependencies.
func NewRepoStoreWithCacheAndRebacTupleJobClient(cfg *config.Config, db *DB, cache cache.RedisClient, tupleJobs RebacTupleJobClient) RepoStore {
	store := NewRepoStoreWithCache(cfg, db, cache).(*repoStoreImpl)
	store.rebacTupleJobClient = tupleJobs
	return store
}

type Repository struct {
	UploadCheck     *types.UploadReview `bun:"-" json:"upload_check,omitempty"`
	NewUploadReview *types.UploadReview `bun:"-" json:"-"`
	// TupleNamespacePath supplies the real owner during creation and explicitly
	// requests transactional tuple synchronization on ownership/inheritance updates.
	TupleNamespacePath string `bun:"-" json:"-"`
	ID                 int64  `bun:",pk,autoincrement" json:"id"`
	UserID             int64  `bun:",notnull" json:"user_id"`
	User               User   `bun:"rel:belongs-to,join:user_id=id" json:"user"`
	Path               string `bun:",notnull" json:"path"`
	GitPath            string `bun:",notnull" json:"git_path"`
	Name               string `bun:",notnull" json:"name"`
	Nickname           string `bun:",notnull" json:"nickname"`
	Description        string `bun:",nullzero" json:"description"`
	Private            bool   `bun:",notnull" json:"private"`
	// PendingPublish records the model's persisted pending-publication state.
	PendingPublish bool `bun:",notnull,default:false" json:"pending_publish"`
	// Depreated
	Labels               string                     `bun:",nullzero" json:"labels"`
	License              string                     `bun:",nullzero" json:"license"`
	ComplianceStatus     types.ComplianceStatus     `bun:",nullzero,notnull,default:'pending_review'" json:"compliance_status"`
	CommercialPermission types.CommercialPermission `bun:",nullzero,notnull,default:'custom_terms'" json:"commercial_permission"`
	// Depreated
	Readme               string                     `bun:",nullzero" json:"readme"`
	DefaultBranch        string                     `bun:",notnull" json:"default_branch"`
	LfsFiles             []LfsFile                  `bun:"rel:has-many,join:id=repository_id" json:"-"`
	Likes                int64                      `bun:",nullzero" json:"likes"`
	DownloadCount        int64                      `bun:",nullzero" json:"download_count"`
	Downloads            []RepositoryDownload       `bun:"rel:has-many,join:id=repository_id" json:"downloads"`
	Tags                 []Tag                      `bun:"m2m:repository_tags,join:Repository=Tag" json:"tags"`
	Metadata             Metadata                   `bun:"rel:has-one,join:id=repository_id" json:"metadata"`
	Mirror               Mirror                     `bun:"rel:has-one,join:id=repository_id" json:"mirror"`
	Statistics           []RepositoryStatistics     `bun:"rel:has-many,join:id=repository_id" json:"statistics"`
	RepositoryType       types.RepositoryType       `bun:",notnull" json:"repository_type"`
	HTTPCloneURL         string                     `bun:",nullzero" json:"http_clone_url"`
	SSHCloneURL          string                     `bun:",nullzero" json:"ssh_clone_url"`
	Source               types.RepositorySource     `bun:",nullzero,default:'local'" json:"source"`
	SyncStatus           types.RepositorySyncStatus `bun:",nullzero" json:"sync_status"` // Only used for multi-source sync status
	SensitiveCheckStatus types.SensitiveCheckStatus `bun:",default:0" json:"sensitive_check_status"`
	MSPath               string                     `bun:",nullzero" json:"ms_path"`
	CSGPath              string                     `bun:",nullzero" json:"csg_path"`
	HFPath               string                     `bun:",nullzero" json:"hf_path"`
	GithubPath           string                     `bun:",nullzero" json:"github_path"`
	LFSObjectsSize       int64                      `bun:",nullzero" json:"lfs_objects_size"`
	StarCount            int                        `bun:",nullzero" json:"star_count"`
	DeletedAt            time.Time                  `bun:",soft_delete,nullzero"`
	Migrated             bool                       `bun:"," json:"migrated"`
	Hashed               bool                       `bun:"," json:"hashed"`
	// OrgInheritBlocked disables inherited permissions from the repository organization.
	OrgInheritBlocked          bool                `bun:",notnull,default:false" json:"org_inherit_blocked"`
	XnetEnabled                bool                `bun:"," json:"xnet_enabled"`
	CurrentXnetMigrationTaskID int64               `bun:"," json:"current_xnet_migration_task_id"`
	CurrentXnetMigrationTask   *XnetMigrationTask  `bun:"rel:has-one,join:current_xnet_migration_task_id=id" json:"current_xnet_migration_task"`
	XnetMigrationIntent        XnetMigrationIntent `bun:",notnull,default:'inactive',skipupdate" json:"-"`

	// updated_at timestamp will be updated only if files changed
	times
}

// DeletedRepository contains the repository metadata needed for cleanup that
// must happen after the database transaction commits.
type DeletedRepository struct {
	ID             int64
	RepositoryType types.RepositoryType
	Path           string
	GitalyPath     string
}

func findRepositoryIDsByNamespaces(ctx context.Context, db bun.IDB, namespaces []string) ([]int64, error) {
	if len(namespaces) == 0 {
		return nil, nil
	}

	var repositoryIDs []int64
	query := db.NewSelect().Model((*Repository)(nil)).Column("id")
	query.WhereGroup(" AND ", func(query *bun.SelectQuery) *bun.SelectQuery {
		for _, namespace := range namespaces {
			query.WhereOr("path LIKE ? ESCAPE '\\'", escapeLikePattern(namespace)+"/%")
		}
		return query
	})
	if err := query.Scan(ctx, &repositoryIDs); err != nil {
		return nil, fmt.Errorf("find repository IDs by namespaces: %w", err)
	}
	return repositoryIDs, nil
}

// deleteRepositoriesByIDs snapshots permission removals without taking sequence locks.
func deleteRepositoriesByIDs(ctx context.Context, tx bun.Tx, repositoryIDs []int64, jobClient RepositoryDeletionJobClient, events *[]types.RebacTuple) ([]DeletedRepository, error) {
	if len(repositoryIDs) == 0 {
		return nil, nil
	}
	if jobClient == nil {
		return nil, errors.New("repository deletion job client is required")
	}

	var repositories []Repository
	repositoryQuery := tx.NewSelect().Model(&repositories).Where("id IN (?)", bun.In(repositoryIDs)).Order("id ASC")
	if tx.Dialect().Name() == dialect.PG {
		repositoryQuery.For("UPDATE")
	}
	if err := repositoryQuery.Scan(ctx); err != nil {
		return nil, fmt.Errorf("load repositories before deletion: %w", err)
	}
	if len(repositories) == 0 {
		return nil, nil
	}

	namespacePaths := make([]repositoryNamespacePath, 0, len(repositories))
	for _, repository := range repositories {
		separator := strings.LastIndex(repository.Path, "/")
		if separator <= 0 {
			return nil, fmt.Errorf("repository %d has invalid path %q", repository.ID, repository.Path)
		}
		namespacePaths = append(namespacePaths, repositoryNamespacePath{Path: repository.Path[:separator]})
	}
	ownersByPath, err := loadRepositoryOwnersByNamespacePath(ctx, tx, namespacePaths)
	if err != nil {
		return nil, err
	}

	event, err := repositoryDeletionTupleTx(ctx, tx, repositories, ownersByPath)
	if err != nil {
		return nil, err
	}
	*events = append(*events, event)

	selectedIDs := make([]int64, 0, len(repositories))
	deleted := make([]DeletedRepository, 0, len(repositories))
	for _, repository := range repositories {
		selectedIDs = append(selectedIDs, repository.ID)
		gitalyPath := repository.GitalyPath()
		deleted = append(deleted, DeletedRepository{
			ID:             repository.ID,
			RepositoryType: repository.RepositoryType,
			Path:           repository.Path,
			GitalyPath:     gitalyPath,
		})
	}

	result, err := tx.NewDelete().Model((*Repository)(nil)).Where("id IN (?)", bun.In(selectedIDs)).Exec(ctx)
	if err != nil {
		return nil, fmt.Errorf("soft-delete repositories: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("count soft-deleted repositories: %w", err)
	}
	if affected != int64(len(repositories)) {
		return nil, fmt.Errorf("soft-delete repositories: expected %d affected rows, got %d", len(repositories), affected)
	}
	for _, repository := range repositories {
		separator := strings.LastIndex(repository.Path, "/")
		owner, ok := ownersByPath[repository.Path[:separator]]
		if !ok {
			return nil, fmt.Errorf("load repository namespace %q: %w", repository.Path[:separator], sql.ErrNoRows)
		}
		_, err := jobClient.InsertRepositoryDeletionJobTx(ctx, tx.Tx, RepositoryDeletionJobInput{
			RepositoryID: repository.ID, RepositoryType: repository.RepositoryType,
			Path: repository.Path, GitalyPath: repository.GitalyPath(), Migrated: repository.Migrated,
			OwnerType: owner.Type, OwnerUUID: owner.UUID,
		})
		if err != nil {
			return nil, fmt.Errorf("enqueue repository %d deletion: %w", repository.ID, err)
		}
	}
	return deleted, nil
}

// repositoryDeletionTupleTx captures owner and direct grants under repository locks.
// Authorization rows retain their original cleanup lifecycle in the deletion worker.
func repositoryDeletionTupleTx(ctx context.Context, tx bun.Tx, repositories []Repository, owners map[string]repositoryOwner) (types.RebacTuple, error) {
	var ids []int64
	var relationships []rebac.Relationship
	for _, repository := range repositories {
		// Deletion already resolves nested namespace paths using the last separator.
		path := repository.Path[:strings.LastIndex(repository.Path, "/")]
		owner, ok := owners[path]
		if !ok {
			return types.RebacTuple{}, fmt.Errorf("load repository namespace %q: %w", path, sql.ErrNoRows)
		}
		r := rebac.Relationship{Object: rebac.RepositoryObject(repository.ID)}
		switch owner.Type {
		case UserNamespace:
			r.Subject = rebac.UserSubject(owner.UUID)
			r.Relation = rebac.RelationOwner
		case OrgNamespace:
			r.Subject = rebac.NewSubject(rebac.ObjectTypeOrganization, owner.UUID)
			r.Relation = rebac.RelationOrganization
		default:
			return types.RebacTuple{}, fmt.Errorf("unsupported repository owner type %q", owner.Type)
		}
		relationships = append(relationships, repositoryOwnerDeletes(r)...)
		ids = append(ids, repository.ID)
	}
	var grants []RepositoryAuthorization
	if err := tx.NewSelect().Model(&grants).Where("repository_id IN (?)", bun.In(ids)).Order("id ASC").Scan(ctx); err != nil {
		return types.RebacTuple{}, err
	}
	for _, grant := range grants {
		r, err := authorizationTuple(grant)
		if err != nil {
			return types.RebacTuple{}, err
		}
		relationships = append(relationships, r)
	}
	return types.NewRebacTuple("repository.delete", types.TupleOperation{Delete: true, Relationships: relationships}), nil
}

type repositoryNamespacePath struct{ Path string }

type repositoryOwner struct {
	Type NamespaceType
	UUID string
}

// An exact namespace wins. Historical case variants are safe only if there is no competing namespace.
const namespaceMatchesPath = `lower(namespace.path) = lower(?0) AND
 (namespace.path = ?0 OR NOT EXISTS (SELECT 1 FROM namespaces AS other
 WHERE lower(other.path) = lower(namespace.path) AND other.id <> namespace.id))`

// loadRepositoryOwnersByNamespacePath resolves authorization owners through
// the namespace's entity relationship. Namespace.UUID is not the stable user
// or organization UUID used by Repository ReBAC.
func loadRepositoryOwnersByNamespacePath(ctx context.Context, tx bun.Tx, namespacePaths []repositoryNamespacePath) (map[string]repositoryOwner, error) {
	var namespaces []struct {
		Namespace     `bun:",embed"`
		RequestedPath string
	}
	if err := tx.NewSelect().Model((*Namespace)(nil)).WhereAllWithDeleted().
		With("requested", tx.NewValues(&namespacePaths)).Distinct().
		ColumnExpr("namespace.*, requested.path AS requested_path").
		Join("CROSS JOIN requested").
		Where(namespaceMatchesPath, bun.Safe("requested.path")).Order("namespace.id ASC").Scan(ctx, &namespaces); err != nil {
		return nil, fmt.Errorf("load repository namespaces before deletion: %w", err)
	}

	userIDs := make([]int64, 0, len(namespaces))
	organizationNamespaceIDs := make([]int64, 0, len(namespaces))
	for _, namespace := range namespaces {
		switch namespace.NamespaceType {
		case UserNamespace:
			userIDs = append(userIDs, namespace.UserID)
		case OrgNamespace:
			organizationNamespaceIDs = append(organizationNamespaceIDs, namespace.ID)
		}
	}

	usersByID := make(map[int64]User)
	if len(userIDs) > 0 {
		var users []User
		if err := tx.NewSelect().Model(&users).WhereAllWithDeleted().
			Where("id IN (?)", bun.In(userIDs)).Scan(ctx); err != nil {
			return nil, fmt.Errorf("load repository namespace users: %w", err)
		}
		for _, user := range users {
			usersByID[user.ID] = user
		}
	}
	organizationsByNamespaceID := make(map[int64]Organization)
	if len(organizationNamespaceIDs) > 0 {
		var organizations []Organization
		if err := tx.NewSelect().Model(&organizations).
			Where("namespace_id IN (?)", bun.In(organizationNamespaceIDs)).Scan(ctx); err != nil {
			return nil, fmt.Errorf("load repository namespace organizations: %w", err)
		}
		for _, organization := range organizations {
			organizationsByNamespaceID[organization.NamespaceID] = organization
		}
	}

	ownersByPath := make(map[string]repositoryOwner, len(namespacePaths))
	for _, namespace := range namespaces {
		var owner repositoryOwner
		switch namespace.NamespaceType {
		case UserNamespace:
			user, ok := usersByID[namespace.UserID]
			if !ok {
				continue
			}
			owner = repositoryOwner{Type: UserNamespace, UUID: user.UUID}
		case OrgNamespace:
			organization, ok := organizationsByNamespaceID[namespace.ID]
			if !ok {
				continue
			}
			owner = repositoryOwner{Type: OrgNamespace, UUID: organization.UUID.String()}
		default:
			continue
		}
		if _, exists := ownersByPath[namespace.RequestedPath]; exists {
			return nil, fmt.Errorf("load repository namespace %q: multiple active owners", namespace.Path)
		}
		ownersByPath[namespace.RequestedPath] = owner
	}
	return ownersByPath, nil
}

// NamespaceAndName returns namespace and name by parsing repository path
func (r Repository) NamespaceAndName() (namespace string, name string) {
	fields := strings.Split(r.Path, "/")
	if len(fields) == 1 {
		return r.Path, ""
	}
	return fields[0], fields[1]
}

func (r Repository) OriginName() string {
	oriName := r.Name
	if r.HFPath != "" {
		oriName = strings.Split(r.HFPath, "/")[1]
	} else if r.MSPath != "" {
		oriName = strings.Split(r.MSPath, "/")[1]
	} else if r.CSGPath != "" {
		oriName = strings.Split(r.CSGPath, "/")[1]
	}
	return oriName
}

func (r Repository) OriginPath() string {
	oriPath := r.Path
	if r.HFPath != "" {
		oriPath = r.HFPath
	} else if r.MSPath != "" {
		oriPath = r.MSPath
	}
	return oriPath
}

func (r Repository) OriginNamespaceAndName() (string, string) {
	originPath := r.Path
	if r.HFPath != "" {
		originPath = r.HFPath
	} else if r.MSPath != "" {
		originPath = r.MSPath
	}
	fields := strings.Split(originPath, "/")
	return fields[0], fields[1]
}

func (r Repository) Archs() (archs []string) {
	if r.Metadata.Architecture != "" {
		archs = append(archs, r.Metadata.Architecture)
	}
	if r.Metadata.ClassName != "" {
		archs = append(archs, r.Metadata.ClassName)
	}
	if r.Metadata.ModelType != "" {
		archs = append(archs, r.Metadata.ModelType)
	}
	return archs
}
func (r Repository) Format() string {
	// get safetensors first
	for _, tag := range r.Tags {
		if tag.Category == "framework" && tag.Name == "safetensors" {
			return tag.Name
		}
	}
	for _, tag := range r.Tags {
		if tag.Category == "framework" {
			// Paddle inference weights are served in the paddle_static format
			// declared by the paddleocr runtime framework config.
			if tag.Name == "paddlepaddle" {
				return string(types.PaddleStatic)
			}
			return tag.Name
		}
	}
	//handle some old repo has no gguf tag
	if strings.Contains(strings.ToLower(r.Name), "gguf") {
		return "gguf"
	}
	return string(types.Unknown)
}

func (r Repository) Task() string {
	for _, tag := range r.Tags {
		if tag.Category == "task" {
			return tag.Name
		}
	}
	return string(types.Unknown)
}

func (r *Repository) UpdateSourceBySourceTypeAndSourcePath(sourceType, sourcePath string) {
	switch sourceType {
	case enum.HFSource:
		r.HFPath = sourcePath
	case enum.MSSource:
		r.MSPath = sourcePath
	case enum.CSGSource:
		r.CSGPath = sourcePath
	}
}

func (r *Repository) SetSyncStatus(syncStatus types.RepositorySyncStatus) {
	r.SyncStatus = syncStatus
}

type RepositoryTag struct {
	ID           int64           `bun:",pk,autoincrement" json:"id"`
	RepositoryID int64           `bun:",notnull" json:"repository_id"`
	TagID        int64           `bun:",notnull" json:"tag_id"`
	Source       types.TagSource `bun:",notnull,default:'auto'" json:"source"`
	Repository   *Repository     `bun:"rel:belongs-to,join:repository_id=id"`
	Tag          *Tag            `bun:"rel:belongs-to,join:tag_id=id"`
	/*
		for meta tags parsed from README.md file, count is alway 1

		for Library tags, count means how many a kind of library file (e.g. *.ONNX file) exists in the repository
	*/
	Count int32 `bun:",default:1" json:"count"`
}

func (r Repository) PathWithOutPrefix() string {
	return strings.TrimPrefix(r.Path, RepositorySourceAndPrefixMapping[r.Source])

}

func (r Repository) IsOpenCSGRepo() bool {
	return r.Source == types.OpenCSGSource
}

func (r Repository) GitalyPath() string {
	if r.Hashed {
		sha256Path := SHA256(strconv.FormatInt(r.ID, 10))
		return fmt.Sprintf("%s/%s/%s/%s.git", HashedRepoPathPrefix, sha256Path[0:2], sha256Path[2:4], sha256Path)
	}
	splitPath := strings.Split(r.Path, "/")
	return strings.ToLower(fmt.Sprintf("%ss", r.RepositoryType)+"_"+splitPath[0]+"/"+splitPath[1]) + ".git"
}

func SHA256(s string) string {
	hash := sha256.New()
	hash.Write([]byte(s))
	hashBytes := hash.Sum(nil)
	return hex.EncodeToString(hashBytes)
}

// func (s *repoStoreImpl) CreateRepoTx(ctx context.Context, tx bun.Tx, input Repository) (*Repository, error) {
// 	res, err := tx.NewInsert().Model(&input).Exec(ctx)
// 	if err := assertAffectedOneRow(res, err); err != nil {
// 		return nil, fmt.Errorf("create repository in tx failed,error:%w", err)
// 	}

// 	return &input, nil
// }

func (s *repoStoreImpl) CreateRepo(ctx context.Context, input Repository) (*Repository, error) {
	input.Migrated = true
	input.Hashed = true
	if types.SupportsLicenseCompliance(input.RepositoryType) &&
		(!input.ComplianceStatus.IsValid() || !input.CommercialPermission.IsValid()) {
		input.ComplianceStatus, input.CommercialPermission = types.ClassifyRepositoryLicense(input.License)
	}
	err := s.withLockedRepositoryNamespace(ctx, input, func(ctx context.Context, tx bun.Tx) error {
		res, err := tx.NewInsert().Model(&input).Exec(ctx, &input)
		if err := assertAffectedOneRow(res, err); err != nil {
			return fmt.Errorf("insert repository: %w", err)
		}
		if review := input.NewUploadReview; review != nil {
			review.RepositoryID = input.ID
			if err := savePendingUpload(ctx, tx, *review); err != nil {
				return err
			}
		}
		return enqueueRepositoryTupleTx(ctx, tx, s.rebacTupleJobClient, nil, &input)
	})
	if err != nil {
		err = errorx.HandleDBError(err, errorx.Ctx().Set("path", input.Path))
		return nil, fmt.Errorf("create repository in tx failed,error:%w", err)
	}

	return &input, nil
}

// withLockedRepositoryNamespace holds the namespace lock through the repository write and tuple enqueue.
func (s *repoStoreImpl) withLockedRepositoryNamespace(
	ctx context.Context,
	repository Repository,
	write func(context.Context, bun.Tx) error,
) error {
	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		lockTarget := repository
		if repository.TupleNamespacePath != "" {
			lockTarget.Path = repository.TupleNamespacePath + "/" + repository.Name
		}
		if err := lockRepositoryNamespaceForWrite(ctx, tx, lockTarget); err != nil {
			return err
		}
		return write(ctx, tx)
	})
}

// lockRepositoryNamespaceForWrite serializes repository insertion and upsert with namespace deletion.
// Missing namespaces remain accepted for legacy internal import paths, while a soft-deleted
// namespace is rejected after a concurrent deleter releases its conflicting row lock.
func lockRepositoryNamespaceForWrite(ctx context.Context, tx bun.Tx, repository Repository) error {
	namespacePath, _ := repository.NamespaceAndName()
	if namespacePath == "" {
		return nil
	}

	var namespace Namespace
	query := tx.NewSelect().Model(&namespace).
		WhereAllWithDeleted().
		Where("LOWER(path) = LOWER(?)", namespacePath).
		OrderExpr("deleted_at IS NULL DESC").
		OrderExpr("(path = ?) DESC", namespacePath).
		OrderExpr("id ASC").
		Limit(1)
	if tx.Dialect().Name() == dialect.PG {
		query.For("KEY SHARE")
	}
	if err := query.Scan(ctx); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("lock repository namespace %q: %w", namespacePath, err)
	}
	if !namespace.DeletedAt.IsZero() {
		return fmt.Errorf("repository namespace %q is deleted", namespacePath)
	}
	return nil
}

// A permission edit may race with moderation. Only the locked row supplies
// repository metadata and visibility for the result and the tuple update.
func (s *repoStoreImpl) updateInheritanceTx(ctx context.Context, tx bun.Tx, locked, request Repository) (Repository, error) {
	if request.TupleNamespacePath == "" || locked.Path != request.Path || locked.UserID != request.UserID || locked.RepositoryType != request.RepositoryType {
		return locked, errorx.ErrForbiddenMsg("repository identity changed before inheritance update")
	}
	if locked.OrgInheritBlocked == request.OrgInheritBlocked {
		return locked, nil
	}
	updated := locked
	updated.TupleNamespacePath = request.TupleNamespacePath
	updated.OrgInheritBlocked = request.OrgInheritBlocked
	result, err := tx.NewUpdate().Model(&updated).Set("org_inherit_blocked = ?", updated.OrgInheritBlocked).WherePK().Exec(ctx)
	if err := assertAffectedOneRow(result, err); err != nil {
		return locked, err
	}
	return updated, enqueueRepositoryTupleTx(ctx, tx, s.rebacTupleJobClient, &locked, &updated)
}

// UpdateRepo serializes settings changes and preserves publication intent across unrelated edits.
// An explicit private setting cancels publication even when the repository is already private.
// Options carry desired visibility, deferred request intent, and any required sensitive-check guard;
// input.Private may still hide an incomplete model. Permission changes enqueue
// their tuple events in the same transaction; unchanged inheritance alone is a no-op.
func (s *repoStoreImpl) UpdateRepo(ctx context.Context, input Repository, options ...types.RepositoryUpdateOptions) (*Repository, error) {
	if len(options) > 1 {
		return nil, errors.New("only one repository update options value is allowed")
	}
	var settings types.RepositoryUpdateOptions
	if len(options) == 1 {
		settings = options[0]
	}
	if settings.RequireSensitiveCheckPass && (settings.Private == nil || *settings.Private) {
		return nil, errors.New("sensitive-check guard requires an explicit public setting")
	}
	if settings.DeferPublication && (settings.Private == nil || *settings.Private) {
		return nil, errors.New("deferred publication requires an explicit public setting")
	}
	err := s.db.RunInTx(ctx, func(ctx context.Context, tx Operator) error {
		// Read the current path before taking locks so namespace locks can be acquired
		// before the repository row lock, matching organization deletion's lock order.
		var existing Repository
		err := tx.Core.NewSelect().Model(&existing).Where("id = ?", input.ID).Scan(ctx)
		if err != nil {
			return fmt.Errorf("failed to find existing repo: %w", err)
		}
		bunTx, ok := tx.Core.(bun.Tx)
		if !ok {
			return fmt.Errorf("lock repository namespaces: transaction has unexpected type %T", tx.Core)
		}
		if err := lockRepositoryNamespacesForUpdate(ctx, bunTx, existing, input); err != nil {
			return err
		}
		var locked Repository
		if err := tx.Core.NewSelect().Model(&locked).Where("id = ?", input.ID).For("UPDATE").Scan(ctx); err != nil {
			return fmt.Errorf("failed to lock existing repo: %w", err)
		}
		if locked.Path != existing.Path {
			return fmt.Errorf("repository path changed concurrently from %q to %q", existing.Path, locked.Path)
		}
		existing = locked
		if settings.InheritanceOnly {
			updated, err := s.updateInheritanceTx(ctx, bunTx, existing, input)
			input = updated
			return err
		}
		// Serialize manual public validation with moderation's status/private update.
		if settings.RequireSensitiveCheckPass && !sensitiveCheckSatisfied(existing.SensitiveCheckStatus, settings.ApprovedUpload) {
			return errorx.SensitiveCheckNotPassed(
				fmt.Errorf("sensitive check status: %s", existing.SensitiveCheckStatus),
				errorx.Ctx().Set("repo_path", existing.Path).Set("sensitive_check_status", existing.SensitiveCheckStatus.String()),
			)
		}
		if enable := settings.ModelXnetEnable; enable != nil {
			if existing.Path != input.Path || existing.DefaultBranch != enable.ExpectedDefaultBranch ||
				(existing.XnetEnabled && existing.DefaultBranch != input.DefaultBranch) {
				return errorx.ErrXnetMigrationRequired
			}
		}
		if err := checkModelXnetUpdateReady(ctx, tx.Core, &existing, &input, settings.ModelXnetEnable); err != nil {
			return err
		}
		if err := applyModelVisibilityUpdate(ctx, tx.Core, &input, existing, settings); err != nil {
			return err
		}
		if err := applyUploadReview(ctx, bunTx, &input, existing, settings); err != nil {
			return err
		}
		// A switch must not retain the previous branch's license if the worker
		// has to finish it after an interrupted request.
		switchingUpload := settings.ResetUploadReview != nil && existing.DefaultBranch != input.DefaultBranch
		if switchingUpload {
			input.License = ""
			input.ComplianceStatus = types.ComplianceStatusPendingReview
			input.CommercialPermission = types.CommercialPermissionCustomTerms
		}
		// Inheritance requests keep the path and owner unchanged; path changes and
		// transfers still run below. Explicit visibility requests must not be skipped.
		// Compare the locked state rather than the caller's snapshot.
		inheritanceUnchanged := input.TupleNamespacePath != "" && input.Path == existing.Path &&
			input.UserID == existing.UserID && input.OrgInheritBlocked == existing.OrgInheritBlocked
		if settings.Private == nil && settings.ResetUploadReview == nil && inheritanceUnchanged {
			input = existing
			return nil
		}

		// If path changed and new path is not empty, migrate sync version records
		if existing.Path != input.Path && input.Path != "" {
			if err := s.migrateSyncVersion(ctx, tx, existing.Path, input); err != nil {
				return err
			}
		}

		// Compliance fields are managed by dedicated, column-scoped updates so
		// unrelated repository edits cannot overwrite a concurrent review. The
		// same applies to the model/dataset license value because it is updated
		// atomically with the classification derived from it.
		updateQuery := tx.Core.NewUpdate().
			Model(&input).
			ExcludeColumn("xnet_migration_intent")
		if !switchingUpload {
			updateQuery.ExcludeColumn("compliance_status", "commercial_permission")
		}
		if input.TupleNamespacePath == "" {
			// Only explicit permission updates may write the inheritance setting.
			updateQuery.ExcludeColumn("org_inherit_blocked")
			input.OrgInheritBlocked = existing.OrgInheritBlocked
		}
		if !switchingUpload && types.SupportsLicenseCompliance(input.RepositoryType) {
			updateQuery.ExcludeColumn("license")
		}
		_, err = updateQuery.WherePK().Exec(ctx)
		if err != nil {
			return fmt.Errorf("failed to update repo: %w", err)
		}
		if !switchingUpload {
			input.ComplianceStatus = existing.ComplianceStatus
			input.CommercialPermission = existing.CommercialPermission
			if types.SupportsLicenseCompliance(input.RepositoryType) {
				input.License = existing.License
			}
		}
		if input.TupleNamespacePath != "" && !inheritanceUnchanged {
			if err := enqueueRepositoryTupleTx(ctx, bunTx, s.rebacTupleJobClient, &existing, &input); err != nil {
				return err
			}
		}
		// Run the only external write last. No readiness conflict can follow it.
		if enable := settings.ModelXnetEnable; enable != nil && enable.SetDefaultBranch != nil {
			if err := enable.SetDefaultBranch(ctx, existing.GitalyPath()); err != nil {
				return fmt.Errorf("set default branch before enabling xnet: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errorx.ErrSensitiveCheckNotPassed) || errors.Is(err, errorx.ErrXnetMigrationRequired) || errors.Is(err, errorx.ErrForbidden) {
			return nil, err
		}
		return nil, errorx.HandleDBError(err, errorx.Ctx().Set("path", input.Path))
	}
	return &input, nil
}

func lockRepositoryNamespacesForUpdate(ctx context.Context, tx bun.Tx, repositories ...Repository) error {
	byNamespace := make(map[string]Repository, len(repositories))
	for _, repository := range repositories {
		namespacePath, _ := repository.NamespaceAndName()
		if namespacePath == "" {
			continue
		}
		key := strings.ToLower(namespacePath)
		if _, exists := byNamespace[key]; !exists {
			byNamespace[key] = repository
		}
	}

	paths := make([]string, 0, len(byNamespace))
	for _, repository := range byNamespace {
		namespacePath, _ := repository.NamespaceAndName()
		paths = append(paths, namespacePath)
	}
	for _, path := range canonicalNamespaceLockOrder(paths) {
		if err := lockRepositoryNamespaceForWrite(ctx, tx, byNamespace[strings.ToLower(path)]); err != nil {
			return err
		}
	}
	return nil
}

// migrateSyncVersion copies the latest sync_version record from oldPath to newPath
// within an existing transaction.
func (s *repoStoreImpl) migrateSyncVersion(ctx context.Context, tx Operator, oldPath string, input Repository) error {
	var latest SyncVersion
	err := tx.Core.NewSelect().
		Model(&latest).
		Where("repo_path = ? AND repo_type = ?", oldPath, input.RepositoryType).
		Order("version DESC").
		Limit(1).
		Scan(ctx)
	if err != nil && err != sql.ErrNoRows {
		return fmt.Errorf("failed to find sync_version for old path: %w", err)
	}

	if err != sql.ErrNoRows {
		newSyncVersion := SyncVersion{
			SourceID:       latest.SourceID,
			RepoPath:       input.Path,
			RepoType:       input.RepositoryType,
			LastModifiedAt: latest.LastModifiedAt,
			ChangeLog:      latest.ChangeLog,
			Completed:      latest.Completed,
		}
		_, err = tx.Core.NewInsert().Model(&newSyncVersion).Exec(ctx)
		if err != nil {
			return fmt.Errorf("failed to insert sync_version for new path: %w", err)
		}
	}
	return nil
}

func (s *repoStoreImpl) DeleteRepo(ctx context.Context, input Repository) error {
	err := s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var events []types.RebacTuple
		_, err := deleteRepositoriesByIDs(ctx, tx, []int64{input.ID}, s.repositoryDeletionJobClient, &events)
		if err != nil {
			return err
		}
		return enqueueRebacTuple(ctx, tx, s.rebacTupleJobClient, events...)
	})
	return errorx.HandleDBError(err, errorx.Ctx().Set("path", input.Path))
}

func (s *repoStoreImpl) Find(ctx context.Context, owner, repoType, repoName string) (*Repository, error) {
	var err error
	repo := &Repository{}
	err = s.db.Operator.Core.
		NewSelect().
		Model(repo).
		Where("repository_type = ? AND LOWER(path) = LOWER(?)", repoType, fmt.Sprintf("%s/%s", owner, repoName)).
		Limit(1).
		Scan(ctx)
	err = errorx.HandleDBError(err, errorx.Ctx().
		Set("repo_type", repoType).
		Set("path", fmt.Sprintf("%s/%s", owner, repoName)))
	return repo, err
}

func (s *repoStoreImpl) FindWithMirror(ctx context.Context, repoType types.RepositoryType, owner, repoName string) (*Repository, error) {
	var err error
	repo := &Repository{}
	err = s.db.Operator.Core.
		NewSelect().
		Model(repo).
		Relation("Mirror").
		Where("repository.repository_type = ? AND LOWER(repository.path) = LOWER(?)", repoType, fmt.Sprintf("%s/%s", owner, repoName)).
		Limit(1).
		Scan(ctx)
	err = errorx.HandleDBError(err,
		errorx.Ctx().
			Set("repo_type", repoType).
			Set("path", fmt.Sprintf("%s/%s", owner, repoName)),
	)
	return repo, err
}

func (s *repoStoreImpl) FindById(ctx context.Context, id int64) (*Repository, error) {
	resRepo := new(Repository)
	err := s.db.Operator.Core.
		NewSelect().
		Model(resRepo).
		Where("id =?", id).
		Scan(ctx)
	err = errorx.HandleDBError(err, errorx.Ctx().Set("repo_id", id))
	return resRepo, err
}

func (s *repoStoreImpl) FindByIds(ctx context.Context, ids []int64, opts ...SelectOption) ([]*Repository, error) {
	repos := make([]*Repository, 0)
	q := s.db.Operator.Core.
		NewSelect()
	for _, opt := range opts {
		opt.Appply(q)
	}
	err := q.
		Model(&repos).
		Where("id in (?)", bun.In(ids)).
		Scan(ctx)
	err = errorx.HandleDBError(err, nil)
	return repos, err
}

func (s *repoStoreImpl) FindByPath(ctx context.Context, repoType types.RepositoryType, namespace, name string) (*Repository, error) {
	resRepo := new(Repository)
	err := s.db.Operator.Core.
		NewSelect().
		Model(resRepo).
		Relation("Tags").
		Relation("Metadata").
		Where("repository_type = ? AND LOWER(path) = LOWER(?)", repoType, fmt.Sprintf("%s/%s", namespace, name)).
		Limit(1).
		Scan(ctx)
	err = errorx.HandleDBError(err,
		errorx.Ctx().
			Set("repo_type", repoType).
			Set("path", fmt.Sprintf("%s/%s", namespace, name)),
	)
	if err != nil {
		return nil, err
	}
	return resRepo, err
}

// FindByNamespacePath returns non-deleted repositories directly under namespace, case-insensitively.
func (s *repoStoreImpl) FindByNamespacePath(ctx context.Context, namespace string) ([]*Repository, error) {
	repos := make([]*Repository, 0)
	namespace = strings.ToLower(strings.Trim(strings.TrimSpace(namespace), "/"))
	if namespace == "" {
		return repos, nil
	}
	directPattern := escapeLikePattern(namespace) + "/%"
	nestedPattern := escapeLikePattern(namespace) + "/%/%"
	err := s.db.Operator.Core.NewSelect().
		Model(&repos).
		Where("LOWER(path) LIKE ? ESCAPE '\\'", directPattern).
		Where("LOWER(path) NOT LIKE ? ESCAPE '\\'", nestedPattern).
		Order("id ASC").
		Scan(ctx)
	err = errorx.HandleDBError(err, errorx.Ctx().Set("namespace", namespace))
	return repos, err
}

func (s *repoStoreImpl) FindByGitPath(ctx context.Context, path string) (*Repository, error) {
	resRepo := new(Repository)
	err := s.db.Operator.Core.
		NewSelect().
		Model(resRepo).
		Where("LOWER(git_path) = LOWER(?)", path).
		Scan(ctx)
	err = errorx.HandleDBError(err,
		errorx.Ctx().
			Set("git_path", path),
	)
	return resRepo, err
}

func (s *repoStoreImpl) FindByGitPaths(ctx context.Context, paths []string, opts ...SelectOption) ([]*Repository, error) {
	for i := range paths {
		paths[i] = strings.ToLower(paths[i])
	}
	repos := make([]*Repository, 0)
	q := s.db.Operator.Core.
		NewSelect()
	for _, opt := range opts {
		opt.Appply(q)
	}
	err := q.Model(&repos).
		Where("LOWER(git_path) in (?)", bun.In(paths)).
		Scan(ctx)
	err = errorx.HandleDBError(err, nil)
	return repos, err
}

func (s *repoStoreImpl) Exists(ctx context.Context, repoType types.RepositoryType, namespace string, name string) (bool, error) {
	isExist, err := s.db.Operator.Core.NewSelect().Model((*Repository)(nil)).
		Where("repository_type = ? AND LOWER(path) = LOWER(?)", repoType, fmt.Sprintf("%s/%s", namespace, name)).
		Exists(ctx)
	return isExist, errorx.HandleDBError(err, errorx.Ctx().
		Set("repo_type", repoType).
		Set("path", fmt.Sprintf("%s/%s", namespace, name)),
	)
}

func (s *repoStoreImpl) All(ctx context.Context) ([]*Repository, error) {
	repos := make([]*Repository, 0)
	err := s.db.Operator.Core.
		NewSelect().
		Model(&repos).
		Scan(ctx)
	err = errorx.HandleDBError(err, nil)
	return repos, err
}

func (s *repoStoreImpl) UpdateRepoFileDownloads(ctx context.Context, repo *Repository, date time.Time, clickDownloadCount int64) (err error) {
	rd := new(RepositoryDownload)
	err = s.db.Operator.Core.NewSelect().
		Model(rd).
		Where("date = ? AND repository_id = ?", date.Format("2006-01-02"), repo.ID).
		Scan(ctx)
	err = errorx.HandleDBError(err, errorx.Ctx().
		Set("path", repo.Path).
		Set("date", date),
	)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return
	} else if errors.Is(err, sql.ErrNoRows) {
		rd.ClickDownloadCount = clickDownloadCount
		rd.Date = date
		rd.RepositoryID = repo.ID
		err = s.db.Operator.Core.NewInsert().
			Model(rd).
			Scan(ctx)
		if err != nil {
			return
		}
	} else {
		rd.ClickDownloadCount = rd.ClickDownloadCount + clickDownloadCount
		query := s.db.Operator.Core.NewUpdate().
			Model(rd).
			WherePK()
		slog.Debug(query.String())

		_, err = query.Exec(ctx)
		if err != nil {
			return
		}
	}
	err = s.UpdateDownloads(ctx, repo)
	err = errorx.HandleDBError(err, errorx.Ctx().
		Set("path", repo.Path),
	)
	return
}

func (s *repoStoreImpl) UpdateRepoCloneDownloads(ctx context.Context, repo *Repository, date time.Time, cloneCount int64) (err error) {
	rd := new(RepositoryDownload)
	err = s.db.Operator.Core.NewSelect().
		Model(rd).
		Where("date = ? AND repository_id = ?", date.Format("2006-01-02"), repo.ID).
		Scan(ctx)
	err = errorx.HandleDBError(err, errorx.Ctx().
		Set("path", repo.Path).
		Set("date", date),
	)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return
	} else if errors.Is(err, sql.ErrNoRows) {
		rd.CloneCount = cloneCount
		rd.Date = date
		rd.RepositoryID = repo.ID
		err = s.db.Operator.Core.NewInsert().
			Model(rd).
			Scan(ctx)
		if err != nil {
			return
		}
	} else {
		rd.CloneCount = cloneCount
		query := s.db.Operator.Core.NewUpdate().
			Model(rd).
			WherePK()
		slog.Debug(query.String())

		_, err = query.Exec(ctx)
		if err != nil {
			return
		}
	}
	err = s.UpdateDownloads(ctx, repo)
	err = errorx.HandleDBError(err, errorx.Ctx().
		Set("path", repo.Path),
	)
	return
}

// UpdateDownloads refreshes only the aggregate count so a stale download snapshot
// cannot overwrite visibility or restore a cancelled publication request.
func (s *repoStoreImpl) UpdateDownloads(ctx context.Context, repo *Repository) error {
	var downloadCount int64
	err := s.db.Operator.Core.NewSelect().
		ColumnExpr("(SUM(clone_count)+SUM(click_download_count)) AS total_count").
		Model(&RepositoryDownload{}).
		Where("repository_id=?", repo.ID).
		Scan(ctx, &downloadCount)
	err = errorx.HandleDBError(err, errorx.Ctx().
		Set("path", repo.Path),
	)
	if err != nil {
		return err
	}
	repo.DownloadCount = downloadCount
	_, err = s.db.Operator.Core.NewUpdate().
		Model(repo).
		Column("download_count").
		WherePK().
		Exec(ctx)
	return errorx.HandleDBError(err, errorx.Ctx().
		Set("path", repo.Path),
	)
}

func (s *repoStoreImpl) Tags(ctx context.Context, repoID int64) (tags []Tag, err error) {
	query := s.db.Operator.Core.NewSelect().
		ColumnExpr("tags.*").
		Model(&RepositoryTag{}).
		Join("JOIN tags ON repository_tag.tag_id = tags.id").
		Where("repository_tag.repository_id = ?", repoID).
		Where("repository_tag.count > 0")
	err = query.Scan(ctx, &tags)
	err = errorx.HandleDBError(err, errorx.Ctx().
		Set("id", repoID),
	)
	return
}
func (s *repoStoreImpl) TagsWithCategory(ctx context.Context, repoID int64, category string) (tags []Tag, err error) {
	query := s.db.Operator.Core.NewSelect().
		ColumnExpr("tags.*").
		Model(&RepositoryTag{}).
		Join("JOIN tags ON repository_tag.tag_id = tags.id").
		Where("repository_tag.repository_id = ?", repoID).
		Where("repository_tag.count > 0").
		Where("tags.category = ?", category)
	err = query.Scan(ctx, &tags)
	err = errorx.HandleDBError(err, errorx.Ctx().
		Set("id", repoID),
	)
	return
}

// TagIDs get tag ids by repo id, if category is not empty, return only tags of the category
func (s *repoStoreImpl) TagIDs(ctx context.Context, repoID int64, category string) (tagIDs []int64, err error) {
	query := s.db.Operator.Core.NewSelect().
		Model(&RepositoryTag{}).
		Join("JOIN tags ON repository_tag.tag_id = tags.id").
		Where("repository_id = ?", repoID)
	if len(category) > 0 {
		query.Where("tags.category = ?", category)
	}
	query.ColumnExpr("repository_tag.tag_id")
	err = query.Scan(ctx, &tagIDs)
	err = errorx.HandleDBError(err, errorx.Ctx().
		Set("id", repoID),
	)
	return tagIDs, err
}

func (s *repoStoreImpl) SetUpdateTimeByPath(ctx context.Context, repoType types.RepositoryType, namespace, name string, update time.Time) error {
	repo := new(Repository)
	repo.UpdatedAt = update
	_, err := s.db.Operator.Core.NewUpdate().Model(repo).
		Column("updated_at").
		Where("repository_type = ? AND LOWER(path) = LOWER(?)", repoType, fmt.Sprintf("%s/%s", namespace, name)).
		Exec(ctx)
	err = errorx.HandleDBError(err, errorx.Ctx().
		Set("repo_type", repoType).
		Set("path", fmt.Sprintf("%s/%s", namespace, name)),
	)
	return err
}

// PublicToUserWithAccess applies the ReBAC repository scope to a list query.
func (s *repoStoreImpl) PublicToUserWithAccess(ctx context.Context, repoType types.RepositoryType, scope RepositoryAccessScope, filter *types.RepoFilter, per, page int) (repos []*Repository, meta *types.RepoPageMeta, err error) {
	return s.publicToUser(ctx, repoType, filter, per, page, &scope)
}

func (s *repoStoreImpl) publicToUser(ctx context.Context, repoType types.RepositoryType, filter *types.RepoFilter, per, page int, scope *RepositoryAccessScope) (repos []*Repository, meta *types.RepoPageMeta, err error) {
	if err = s.ensureLocalModelFilterTagIDs(ctx, filter.LocalModelFilter); err != nil {
		return
	}
	if filter.Sort == "trending" && strings.TrimSpace(filter.Search) == "" {
		return s.publicToUserTrending(ctx, repoType, filter, per, page, scope)
	}

	q := s.db.Operator.Core.
		NewSelect().
		Column("repository.*").
		Model(&repos).
		Relation("Tags")

	q.Where("repository.repository_type = ?", repoType)
	if filter.Owner != "" {
		q.Where("repository.path LIKE ? ESCAPE '\\'", fmt.Sprintf("%s/%%", escapeLikePattern(filter.Owner)))
	}
	switch repoType {
	case types.ModelRepo:
		q.Join("INNER JOIN models ON models.repository_id = repository.id")
	case types.DatasetRepo:
		q.Join("INNER JOIN datasets ON datasets.repository_id = repository.id")
	case types.CodeRepo:
		q.Join("INNER JOIN codes ON codes.repository_id = repository.id")
	case types.SpaceRepo:
		q.Join("INNER JOIN spaces ON spaces.repository_id = repository.id")
	case types.PromptRepo:
		q.Join("INNER JOIN prompts ON prompts.repository_id = repository.id")
	case types.MCPServerRepo:
		q.Join("INNER JOIN mcp_servers ON mcp_servers.repository_id = repository.id")
	case types.SkillRepo:
		q.Join("INNER JOIN skills ON skills.repository_id = repository.id")
	}

	if scope != nil {
		applyRepositoryAccessFilter(q, "repository", *scope)
	} else {
		q.Where("repository.private = ?", false)
	}

	needDistinct := false
	if filter.Source != "" {
		if filter.Source == "local" {
			q.Where(`(
				repository.source = 'local'
				OR EXISTS (
					SELECT 1 FROM mirrors m
					JOIN mirror_tasks mt ON mt.mirror_id = m.id
					WHERE m.repository_id = repository.id
					  AND mt.status = ?
				)
			)`, types.MirrorLfsSyncFinished)
		} else {
			q.Where("repository.source = ?", filter.Source)
		}
	}

	if filter.XnetMigrationStatus != nil {
		q.Join("LEFT JOIN xnet_migration_tasks ON xnet_migration_tasks.id = repository.current_xnet_migration_task_id").
			Where("xnet_migration_tasks.status = ?", *filter.XnetMigrationStatus)
		needDistinct = true
	}
	applyRepoComplianceFilter(q, "repository", filter)

	if filter.Tree != nil {
		q.Where("repository.id IN (SELECT target_repo_id FROM model_trees WHERE source_repo_id = ? and relation = ?)", filter.Tree.RepoId, filter.Tree.Relation)
	}

	if filter.ListServerless {
		q.Where("repository.id IN (SELECT repo_id FROM deploys WHERE type = ? and status = ?)", types.ServerlessType, common.Running)
	}

	if len(filter.SpaceSDK) > 0 {
		q.Where("EXISTS (SELECT 1 FROM spaces s WHERE s.repository_id = repository.id AND s.sdk = ?)", filter.SpaceSDK)
	}

	// Filter by dataset type for dataset repo
	if repoType == types.DatasetRepo && filter.DatasetType != "" {
		q.Where("datasets.dataset_type = ?", filter.DatasetType)
	}
	applyRepoRangeFilters(q, repoType, "repository", filter)

	// Filter by user purchased datasets
	if repoType == types.DatasetRepo && filter.UserPurchased && filter.Username != "" {
		// First get all dataset IDs that the user has purchased
		var purchasedDatasetIDs []int64
		userUUIDQuery := s.db.Operator.Core.NewSelect().
			Column("uuid").
			Model(&User{}).
			Where("username = ?", filter.Username)

		err := s.db.Operator.Core.NewSelect().
			ColumnExpr("CAST(resource_id AS bigint) as dataset_id").
			Model(&AccountStatement{}).
			Where("scene = ?", types.SceneDatasetPurchase).
			Where("user_uuid = (?)", userUUIDQuery).
			Where("value < 0"). // Negative value indicates purchase
			Scan(ctx, &purchasedDatasetIDs)

		if err == nil && len(purchasedDatasetIDs) > 0 {
			// Filter datasets where related_dataset_id is in the purchased dataset IDs
			q.Where("datasets.related_dataset_id IN (?)", bun.In(purchasedDatasetIDs))
		} else {
			// If no purchased datasets, return empty result
			return []*Repository{}, &types.RepoPageMeta{Total: 0, TotalExact: true}, nil
		}
	}

	if len(filter.Tags) > 0 {
		if filter.LocalModelFilter != nil {
			// EXISTS keeps the row count stable so boost can add an ORDER BY
			// expression without PostgreSQL rejecting SELECT DISTINCT.
			applyLocalModelFilterTags(q, "repository", filter)
		} else {
			for i, tag := range filter.Tags {
				var asRepoTag = fmt.Sprintf("%s%d", "rt", i)
				var asTag = fmt.Sprintf("%s%d", "ts", i)
				q.Join(fmt.Sprintf("JOIN repository_tags AS %s ON repository.id = %s.repository_id", asRepoTag, asRepoTag)).
					Join(fmt.Sprintf("JOIN tags AS %s ON %s.tag_id = %s.id", asTag, asRepoTag, asTag))
				if tag.Category != "" {
					q.Where(fmt.Sprintf("%s.category = ?", asTag), tag.Category)
				}
				if tag.Name != "" {
					q.Where(fmt.Sprintf("%s.name = ?", asTag), tag.Name)
				}
				if tag.Group != "" {
					q.Where(fmt.Sprintf("%s.group = ?", asTag), tag.Group)
				}
			}
			needDistinct = true
		}
	}

	if needDistinct {
		q.Distinct()
	}

	filter.Search = strings.TrimSpace(filter.Search)
	if filter.Search != "" {
		filter.Search = strings.ToLower(filter.Search)
		var total int
		if !filter.UserPurchased && scope != nil && (scope.Mode == RepositoryAccessReadable && len(scope.ReadableRepositoryIDs) == 0 || scope.Mode == RepositoryAccessPublic) {
			repos, total, err = s.SearchRepoWithCache(ctx, q, repoType, filter, per, page)
		} else {
			repos, total, err = s.searchRepoWithoutCache(ctx, q, filter, per, page)
		}
		if err == nil && s.DbDriver == "pg" {
			err = s.loadSearchResultTags(ctx, repos)
		}
		err = errorx.HandleDBError(err, errorx.Ctx().
			Set("repo_type", repoType).
			Set("filter", filter),
		)
		if err == nil {
			meta = &types.RepoPageMeta{
				Total:      total,
				TotalExact: true,
				HasMore:    (page-1)*per+len(repos) < total,
			}
		}
		return
	}

	// SELECT DISTINCT rejects an ORDER BY expression that is not in the select
	// list, so a filter that needs DISTINCT keeps the plain sort.
	if !needDistinct {
		applyLocalModelFilterBoost(q, "repository", filter)
	}
	applyRepositorySort(q, filter.Sort)

	return scanRepoPage(ctx, q, repoType, filter, per, page, func() ([]*Repository, error) {
		err := q.Scan(ctx)
		return repos, err
	})
}

func (s *repoStoreImpl) publicToUserTrending(ctx context.Context, repoType types.RepositoryType, filter *types.RepoFilter, per, page int, scope *RepositoryAccessScope) (repos []*Repository, meta *types.RepoPageMeta, err error) {
	repoTypeTable := map[types.RepositoryType]string{
		types.ModelRepo:     "models",
		types.DatasetRepo:   "datasets",
		types.CodeRepo:      "codes",
		types.SpaceRepo:     "spaces",
		types.PromptRepo:    "prompts",
		types.MCPServerRepo: "mcp_servers",
		types.SkillRepo:     "skills",
	}
	bizTable, ok := repoTypeTable[repoType]
	if !ok {
		return
	}
	if err = s.ensureLocalModelFilterTagIDs(ctx, filter.LocalModelFilter); err != nil {
		return
	}

	q := s.db.Operator.Core.
		NewSelect().
		ColumnExpr("r.*, rrs.score AS popularity").
		TableExpr("recom_repo_scores AS rrs").
		Join("JOIN repositories AS r ON r.id = rrs.repository_id").
		Where("rrs.weight_name = ?", RecomWeightTotal).
		Where("r.repository_type = ?", repoType)
	if filter.Owner != "" {
		q.Where("r.path LIKE ? ESCAPE '\\'", fmt.Sprintf("%s/%%", escapeLikePattern(filter.Owner)))
	}
	// Join with business table
	q.Join(fmt.Sprintf("INNER JOIN %s ON %s.repository_id = r.id", bizTable, bizTable))

	// Filter by dataset type for dataset repo
	if repoType == types.DatasetRepo && filter.DatasetType != "" {
		q.Where("datasets.dataset_type = ?", filter.DatasetType)
	}
	applyRepoRangeFilters(q, repoType, "r", filter)

	// Filter by user purchased datasets
	if repoType == types.DatasetRepo && filter.UserPurchased && filter.Username != "" {
		// First get all dataset IDs that the user has purchased
		var purchasedDatasetIDs []int64
		userUUIDQuery := s.db.Operator.Core.NewSelect().
			Column("uuid").
			Model(&User{}).
			Where("username = ?", filter.Username)

		err := s.db.Operator.Core.NewSelect().
			ColumnExpr("CAST(resource_id AS bigint) as dataset_id").
			Model(&AccountStatement{}).
			Where("scene = ?", types.SceneDatasetPurchase).
			Where("user_uuid = (?)", userUUIDQuery).
			Where("value < 0"). // Negative value indicates purchase
			Scan(ctx, &purchasedDatasetIDs)

		if err == nil && len(purchasedDatasetIDs) > 0 {
			// Filter datasets where related_dataset_id is in the purchased dataset IDs
			q.Where("datasets.related_dataset_id IN (?)", bun.In(purchasedDatasetIDs))
		} else {
			// If no purchased datasets, return empty result
			return []*Repository{}, &types.RepoPageMeta{Total: 0, TotalExact: true}, nil
		}
	}

	q.Where("r.deleted_at IS NULL").
		Where(fmt.Sprintf("EXISTS (SELECT 1 FROM %s m WHERE m.repository_id = r.id)", bizTable))

	if scope != nil {
		applyRepositoryAccessFilter(q, "r", *scope)
	} else {
		q.Where("r.private = ?", false)
	}

	if filter.Source != "" {
		if filter.Source == "local" {
			q.Where(`(
				r.source = 'local'
				OR EXISTS (
					SELECT 1 FROM mirrors m
					JOIN mirror_tasks mt ON mt.mirror_id = m.id
					WHERE m.repository_id = r.id
					  AND mt.status = ?
				)
			)`, types.MirrorLfsSyncFinished)
		} else {
			q.Where("r.source = ?", filter.Source)
		}
	}

	if filter.XnetMigrationStatus != nil {
		q.Where(`EXISTS (
			SELECT 1 FROM xnet_migration_tasks xmt
			WHERE xmt.id = r.current_xnet_migration_task_id
			  AND xmt.status = ?
		)`, *filter.XnetMigrationStatus)
	}
	applyRepoComplianceFilter(q, "r", filter)

	if filter.Tree != nil {
		q.Where("r.id IN (SELECT target_repo_id FROM model_trees WHERE source_repo_id = ? AND relation = ?)", filter.Tree.RepoId, filter.Tree.Relation)
	}

	if filter.ListServerless {
		q.Where("r.id IN (SELECT repo_id FROM deploys WHERE type = ? AND status = ?)", types.ServerlessType, common.Running)
	}

	if len(filter.SpaceSDK) > 0 {
		q.Where("EXISTS (SELECT 1 FROM spaces s WHERE s.repository_id = r.id AND s.sdk = ?)", filter.SpaceSDK)
	}

	if len(filter.Tags) > 0 {
		if filter.LocalModelFilter != nil {
			// EXISTS keeps the row count stable so boost can add an ORDER BY
			// expression without PostgreSQL rejecting SELECT DISTINCT.
			applyLocalModelFilterTags(q, "r", filter)
		} else {
			for i, tag := range filter.Tags {
				asRepoTag := fmt.Sprintf("rt%d", i)
				asTag := fmt.Sprintf("ts%d", i)
				q.Join(fmt.Sprintf("JOIN repository_tags AS %s ON r.id = %s.repository_id", asRepoTag, asRepoTag)).
					Join(fmt.Sprintf("JOIN tags AS %s ON %s.tag_id = %s.id", asTag, asRepoTag, asTag))
				if tag.Category != "" {
					q.Where(fmt.Sprintf("%s.category = ?", asTag), tag.Category)
				}
				if tag.Name != "" {
					q.Where(fmt.Sprintf("%s.name = ?", asTag), tag.Name)
				}
				if tag.Group != "" {
					q.Where(fmt.Sprintf("%s.group = ?", asTag), tag.Group)
				}
			}
			q.Distinct()
		}
	}

	applyLocalModelFilterBoost(q, "r", filter)
	q.OrderExpr("rrs.score DESC NULLS LAST, r.id DESC")
	repos, meta, err = scanRepoPage(ctx, q, repoType, filter, per, page, func() ([]*Repository, error) {
		var rows []*Repository
		err := q.Scan(ctx, &rows)
		return rows, err
	})
	if err != nil {
		return nil, nil, err
	}

	if len(repos) > 0 {
		repoIDs := make([]int64, len(repos))
		for i, r := range repos {
			repoIDs[i] = r.ID
		}
		var repoTags []RepositoryTag
		err = s.db.Operator.Core.
			NewSelect().
			Model(&repoTags).
			Relation("Tag").
			Where("repository_tag.repository_id IN (?)", bun.In(repoIDs)).
			Scan(ctx)
		err = errorx.HandleDBError(err, errorx.Ctx().Set("repo_type", repoType))
		if err != nil {
			return
		}
		tagMap := make(map[int64][]Tag, len(repos))
		for i := range repoTags {
			rt := &repoTags[i]
			if rt.Tag != nil {
				tagMap[rt.RepositoryID] = append(tagMap[rt.RepositoryID], *rt.Tag)
			}
		}
		for i := range repos {
			repos[i].Tags = tagMap[repos[i].ID]
		}
	}

	return
}

// PublicToUserV2WithAccess is the tag-light variant of PublicToUserWithAccess.
func (s *repoStoreImpl) PublicToUserV2WithAccess(ctx context.Context, repoType types.RepositoryType, scope RepositoryAccessScope, filter *types.RepoFilter, per, page int) (repos []*Repository, count int, err error) {
	// Monitor large repository ID lists for performance analysis
	idCount := len(scope.ReadableRepositoryIDs)
	if idCount > 500 {
		slog.Warn("Large repository ID list in search query",
			slog.Any("count", idCount),
			slog.Any("repo_type", repoType),
			slog.Any("mode", scope.Mode),
			slog.Any("has_owner_filter", filter.Owner != ""),
			slog.Any("has_source_filter", filter.Source != ""),
		)
	}

	return s.publicToUserV2(ctx, repoType, filter, per, page, &scope)
}

func (s *repoStoreImpl) publicToUserV2(ctx context.Context, repoType types.RepositoryType, filter *types.RepoFilter, per, page int, scope *RepositoryAccessScope) (repos []*Repository, count int, err error) {
	if err = s.ensureLocalModelFilterTagIDs(ctx, filter.LocalModelFilter); err != nil {
		return
	}
	if filter.Sort == "trending" && strings.TrimSpace(filter.Search) == "" {
		return s.publicToUserTrendingV2(ctx, repoType, filter, per, page, scope)
	}

	q := s.db.Operator.Core.
		NewSelect().
		Column("repository.*").
		Model(&repos)
	// V2: skip Relation("Tags") - tags are fetched via enrichment API

	q.Where("repository.repository_type = ?", repoType)
	if filter.Owner != "" {
		q.Where("repository.path LIKE ? ESCAPE '\\'", fmt.Sprintf("%s/%%", escapeLikePattern(filter.Owner)))
	}
	switch repoType {
	case types.ModelRepo:
		q.Join("INNER JOIN models ON models.repository_id = repository.id")
	case types.DatasetRepo:
		q.Join("INNER JOIN datasets ON datasets.repository_id = repository.id")
	case types.CodeRepo:
		q.Join("INNER JOIN codes ON codes.repository_id = repository.id")
	case types.SpaceRepo:
		q.Join("INNER JOIN spaces ON spaces.repository_id = repository.id")
	case types.PromptRepo:
		q.Join("INNER JOIN prompts ON prompts.repository_id = repository.id")
	case types.MCPServerRepo:
		q.Join("INNER JOIN mcp_servers ON mcp_servers.repository_id = repository.id")
	case types.SkillRepo:
		q.Join("INNER JOIN skills ON skills.repository_id = repository.id")
	}

	if scope != nil {
		applyRepositoryAccessFilter(q, "repository", *scope)
	} else {
		q.Where("repository.private = ?", false)
	}

	needDistinct := false
	if filter.Source != "" {
		if filter.Source == "local" {
			q.Where(`(
				repository.source = 'local'
				OR EXISTS (
					SELECT 1 FROM mirrors m
					JOIN mirror_tasks mt ON mt.mirror_id = m.id
					WHERE m.repository_id = repository.id
					  AND mt.status = ?
				)
			)`, types.MirrorLfsSyncFinished)
		} else {
			q.Where("repository.source = ?", filter.Source)
		}
	}

	if filter.XnetMigrationStatus != nil {
		q.Join("LEFT JOIN xnet_migration_tasks ON xnet_migration_tasks.id = repository.current_xnet_migration_task_id").
			Where("xnet_migration_tasks.status = ?", *filter.XnetMigrationStatus)
		needDistinct = true
	}
	applyRepoComplianceFilter(q, "repository", filter)

	if filter.Tree != nil {
		q.Where("repository.id IN (SELECT target_repo_id FROM model_trees WHERE source_repo_id = ? and relation = ?)", filter.Tree.RepoId, filter.Tree.Relation)
	}

	if filter.ListServerless {
		q.Where("repository.id IN (SELECT repo_id FROM deploys WHERE type = ? and status = ?)", types.ServerlessType, common.Running)
	}

	if len(filter.SpaceSDK) > 0 {
		q.Where("EXISTS (SELECT 1 FROM spaces s WHERE s.repository_id = repository.id AND s.sdk = ?)", filter.SpaceSDK)
	}

	if repoType == types.DatasetRepo && filter.DatasetType != "" {
		q.Where("datasets.dataset_type = ?", filter.DatasetType)
	}
	applyRepoRangeFilters(q, repoType, "repository", filter)

	if repoType == types.DatasetRepo && filter.UserPurchased && filter.Username != "" {
		var purchasedDatasetIDs []int64
		userUUIDQuery := s.db.Operator.Core.NewSelect().
			Column("uuid").
			Model(&User{}).
			Where("username = ?", filter.Username)

		err := s.db.Operator.Core.NewSelect().
			ColumnExpr("CAST(resource_id AS bigint) as dataset_id").
			Model(&AccountStatement{}).
			Where("scene = ?", types.SceneDatasetPurchase).
			Where("user_uuid = (?)", userUUIDQuery).
			Where("value < 0").
			Scan(ctx, &purchasedDatasetIDs)

		if err == nil && len(purchasedDatasetIDs) > 0 {
			q.Where("datasets.related_dataset_id IN (?)", bun.In(purchasedDatasetIDs))
		} else {
			return []*Repository{}, 0, nil
		}
	}

	if len(filter.Tags) > 0 {
		if filter.LocalModelFilter != nil {
			// EXISTS keeps the row count stable so boost can add an ORDER BY
			// expression without PostgreSQL rejecting SELECT DISTINCT.
			applyLocalModelFilterTags(q, "repository", filter)
		} else {
			for i, tag := range filter.Tags {
				var asRepoTag = fmt.Sprintf("%s%d", "rt", i)
				var asTag = fmt.Sprintf("%s%d", "ts", i)
				q.Join(fmt.Sprintf("JOIN repository_tags AS %s ON repository.id = %s.repository_id", asRepoTag, asRepoTag)).
					Join(fmt.Sprintf("JOIN tags AS %s ON %s.tag_id = %s.id", asTag, asRepoTag, asTag))
				if tag.Category != "" {
					q.Where(fmt.Sprintf("%s.category = ?", asTag), tag.Category)
				}
				if tag.Name != "" {
					q.Where(fmt.Sprintf("%s.name = ?", asTag), tag.Name)
				}
				if tag.Group != "" {
					q.Where(fmt.Sprintf("%s.group = ?", asTag), tag.Group)
				}
			}
			needDistinct = true
		}
	}

	if needDistinct {
		q.Distinct()
	}

	filter.Search = strings.TrimSpace(filter.Search)
	if filter.Search != "" {
		filter.Search = strings.ToLower(filter.Search)
		if !filter.UserPurchased && scope != nil && (scope.Mode == RepositoryAccessReadable && len(scope.ReadableRepositoryIDs) == 0 || scope.Mode == RepositoryAccessPublic) {
			repos, count, err = s.SearchRepoWithCache(ctx, q, repoType, filter, per, page)
		} else {
			repos, count, err = s.searchRepoWithoutCache(ctx, q, filter, per, page)
		}
		err = errorx.HandleDBError(err, errorx.Ctx().
			Set("repo_type", repoType).
			Set("filter", filter),
		)
		return
	}

	// SELECT DISTINCT rejects an ORDER BY expression that is not in the select
	// list, so a filter that needs DISTINCT keeps the plain sort.
	if !needDistinct {
		applyLocalModelFilterBoost(q, "repository", filter)
	}
	applyRepositorySort(q, filter.Sort)

	count, err = q.Count(ctx)
	err = errorx.HandleDBError(err, errorx.Ctx().
		Set("repo_type", repoType).
		Set("filter", filter),
	)
	if err != nil {
		return
	}

	err = q.Limit(per).Offset((page - 1) * per).Scan(ctx)

	return
}

// applyLocalModelFilterBoost sorts repositories from the requested namespaces
// first. It only changes ordering: filters and COUNT stay untouched.
func applyLocalModelFilterBoost(q *bun.SelectQuery, alias string, filter *types.RepoFilter) {
	if filter.LocalModelFilter == nil || len(filter.LocalModelFilter.BoostOrgs) == 0 {
		return
	}
	placeholders := make([]string, len(filter.LocalModelFilter.BoostOrgs))
	args := make([]any, len(filter.LocalModelFilter.BoostOrgs))
	for i, org := range filter.LocalModelFilter.BoostOrgs {
		placeholders[i] = "?"
		args[i] = org
	}
	q.OrderExpr(fmt.Sprintf("CASE WHEN split_part(%s.path, '/', 1) IN (%s) THEN 0 ELSE 1 END", alias, strings.Join(placeholders, ", ")), args...)
}

// scanRepoPage runs the shared paging contract for repository list queries.
// The caller supplies a fully filtered and ordered query and a scan function
// that reads the page from it. Without SkipCount the helper returns the exact
// COUNT total and at most per rows. With SkipCount it fetches per+1 rows,
// reports HasMore from the extra row, and derives a lower-bound total from the
// requested page; an empty page past the offset falls back to an exact COUNT on
// the same query. The extra row is left in place for the caller to trim before
// doing further work with the page.
func scanRepoPage(ctx context.Context, q *bun.SelectQuery, repoType types.RepositoryType, filter *types.RepoFilter, per, page int, scan func() ([]*Repository, error)) (repos []*Repository, meta *types.RepoPageMeta, err error) {
	handleErr := func(err error) error {
		return errorx.HandleDBError(err, errorx.Ctx().
			Set("repo_type", repoType).
			Set("filter", filter),
		)
	}

	meta = &types.RepoPageMeta{}
	if !filter.SkipCount {
		meta.Total, err = q.Count(ctx)
		if err != nil {
			return nil, nil, handleErr(err)
		}
		meta.TotalExact = true
	}

	limit, offset := pageLimitOffset(per, page, filter.SkipCount)
	q.Limit(limit).Offset(offset)
	repos, err = scan()
	if err != nil {
		return nil, nil, handleErr(err)
	}

	if !filter.SkipCount {
		meta.HasMore = offset+len(repos) < meta.Total
		return repos, meta, nil
	}

	meta.HasMore = len(repos) > per
	pageLen := len(repos)
	if pageLen > per {
		pageLen = per
	}
	meta.Total = offset + pageLen
	if len(repos) == 0 && offset > 0 {
		// An empty page past the end makes offset larger than the real total,
		// so it is not a lower bound. Reuse this query and deadline to return
		// the exact count; count mode ignores ORDER/LIMIT/OFFSET.
		meta.Total, err = q.Count(ctx)
		if err != nil {
			return nil, nil, handleErr(err)
		}
		meta.TotalExact = true
	}
	return repos, meta, nil
}

// pageLimitOffset returns the SQL LIMIT/OFFSET for a repository list page.
// SkipCount fetches one extra row so the caller can derive has_more without a
// COUNT while the offset still advances by the requested page size.
func pageLimitOffset(per, page int, skipCount bool) (limit, offset int) {
	limit = per
	if skipCount {
		limit = per + 1
	}
	return limit, (page - 1) * per
}

// applyRepositorySort applies stable, repository-qualified ordering to list queries.
func applyRepositorySort(q *bun.SelectQuery, sort string) {
	switch sort {
	case "recently_update":
		q.OrderExpr("repository.updated_at DESC NULLS LAST, repository.id DESC")
	case "most_download":
		q.OrderExpr("repository.download_count DESC NULLS LAST, repository.id DESC")
	case "most_favorite":
		q.OrderExpr("repository.likes DESC NULLS LAST, repository.id DESC")
	case "most_star":
		q.OrderExpr("repository.star_count DESC NULLS LAST, repository.id DESC")
	}
}

// publicToUserTrendingV2 is like publicToUserTrending but skips post-hoc tag batch loading.
func (s *repoStoreImpl) publicToUserTrendingV2(ctx context.Context, repoType types.RepositoryType, filter *types.RepoFilter, per, page int, scope *RepositoryAccessScope) (repos []*Repository, count int, err error) {
	repoTypeTable := map[types.RepositoryType]string{
		types.ModelRepo:     "models",
		types.DatasetRepo:   "datasets",
		types.CodeRepo:      "codes",
		types.SpaceRepo:     "spaces",
		types.PromptRepo:    "prompts",
		types.MCPServerRepo: "mcp_servers",
		types.SkillRepo:     "skills",
	}
	bizTable, ok := repoTypeTable[repoType]
	if !ok {
		return
	}
	if err = s.ensureLocalModelFilterTagIDs(ctx, filter.LocalModelFilter); err != nil {
		return
	}

	q := s.db.Operator.Core.
		NewSelect().
		ColumnExpr("r.*, rrs.score AS popularity").
		TableExpr("recom_repo_scores AS rrs").
		Join("JOIN repositories AS r ON r.id = rrs.repository_id").
		Where("rrs.weight_name = ?", RecomWeightTotal).
		Where("r.repository_type = ?", repoType)
	if filter.Owner != "" {
		q.Where("r.path LIKE ? ESCAPE '\\'", fmt.Sprintf("%s/%%", escapeLikePattern(filter.Owner)))
	}
	q.Join(fmt.Sprintf("INNER JOIN %s ON %s.repository_id = r.id", bizTable, bizTable))

	if repoType == types.DatasetRepo && filter.DatasetType != "" {
		q.Where("datasets.dataset_type = ?", filter.DatasetType)
	}
	applyRepoRangeFilters(q, repoType, "r", filter)

	if repoType == types.DatasetRepo && filter.UserPurchased && filter.Username != "" {
		var purchasedDatasetIDs []int64
		userUUIDQuery := s.db.Operator.Core.NewSelect().
			Column("uuid").
			Model(&User{}).
			Where("username = ?", filter.Username)

		err := s.db.Operator.Core.NewSelect().
			ColumnExpr("CAST(resource_id AS bigint) as dataset_id").
			Model(&AccountStatement{}).
			Where("scene = ?", types.SceneDatasetPurchase).
			Where("user_uuid = (?)", userUUIDQuery).
			Where("value < 0").
			Scan(ctx, &purchasedDatasetIDs)

		if err == nil && len(purchasedDatasetIDs) > 0 {
			q.Where("datasets.related_dataset_id IN (?)", bun.In(purchasedDatasetIDs))
		} else {
			return []*Repository{}, 0, nil
		}
	}

	q.Where("r.deleted_at IS NULL").
		Where(fmt.Sprintf("EXISTS (SELECT 1 FROM %s m WHERE m.repository_id = r.id)", bizTable))

	if scope != nil {
		applyRepositoryAccessFilter(q, "r", *scope)
	} else {
		q.Where("r.private = ?", false)
	}

	if filter.Source != "" {
		if filter.Source == "local" {
			q.Where(`(
				r.source = 'local'
				OR EXISTS (
					SELECT 1 FROM mirrors m
					JOIN mirror_tasks mt ON mt.mirror_id = m.id
					WHERE m.repository_id = r.id
					  AND mt.status = ?
				)
			)`, types.MirrorLfsSyncFinished)
		} else {
			q.Where("r.source = ?", filter.Source)
		}
	}

	if filter.XnetMigrationStatus != nil {
		q.Where(`EXISTS (
			SELECT 1 FROM xnet_migration_tasks xmt
			WHERE xmt.id = r.current_xnet_migration_task_id
			  AND xmt.status = ?
		)`, *filter.XnetMigrationStatus)
	}
	applyRepoComplianceFilter(q, "r", filter)

	if filter.Tree != nil {
		q.Where("r.id IN (SELECT target_repo_id FROM model_trees WHERE source_repo_id = ? AND relation = ?)", filter.Tree.RepoId, filter.Tree.Relation)
	}

	if filter.ListServerless {
		q.Where("r.id IN (SELECT repo_id FROM deploys WHERE type = ? AND status = ?)", types.ServerlessType, common.Running)
	}

	if len(filter.SpaceSDK) > 0 {
		q.Where("EXISTS (SELECT 1 FROM spaces s WHERE s.repository_id = r.id AND s.sdk = ?)", filter.SpaceSDK)
	}

	if len(filter.Tags) > 0 {
		if filter.LocalModelFilter != nil {
			// EXISTS keeps the row count stable so boost can add an ORDER BY
			// expression without PostgreSQL rejecting SELECT DISTINCT.
			applyLocalModelFilterTags(q, "r", filter)
		} else {
			for i, tag := range filter.Tags {
				asRepoTag := fmt.Sprintf("rt%d", i)
				asTag := fmt.Sprintf("ts%d", i)
				q.Join(fmt.Sprintf("JOIN repository_tags AS %s ON r.id = %s.repository_id", asRepoTag, asRepoTag)).
					Join(fmt.Sprintf("JOIN tags AS %s ON %s.tag_id = %s.id", asTag, asRepoTag, asTag))
				if tag.Category != "" {
					q.Where(fmt.Sprintf("%s.category = ?", asTag), tag.Category)
				}
				if tag.Name != "" {
					q.Where(fmt.Sprintf("%s.name = ?", asTag), tag.Name)
				}
				if tag.Group != "" {
					q.Where(fmt.Sprintf("%s.group = ?", asTag), tag.Group)
				}
			}
			q.Distinct()
		}
	}

	count, err = q.Count(ctx)
	err = errorx.HandleDBError(err, errorx.Ctx().
		Set("repo_type", repoType).
		Set("filter", filter),
	)
	if err != nil {
		return
	}

	applyLocalModelFilterBoost(q, "r", filter)
	err = q.OrderExpr("rrs.score DESC NULLS LAST, r.id DESC").
		Limit(per).
		Offset((page-1)*per).
		Scan(ctx, &repos)
	err = errorx.HandleDBError(err, errorx.Ctx().
		Set("repo_type", repoType).
		Set("filter", filter),
	)
	// V2: skip post-hoc tag batch loading - tags are fetched via enrichment API

	return
}

// applyRepositoryAccessFilter applies the effective public-or-authorized-private predicate.
func applyRepositoryAccessFilter(q *bun.SelectQuery, table string, scope RepositoryAccessScope) {
	if scope.Mode == RepositoryAccessAdmin {
		return
	}

	q.WhereGroup(" AND ", func(q *bun.SelectQuery) *bun.SelectQuery {
		q = q.Where(fmt.Sprintf("%s.private = ?", table), false)
		if len(scope.ReadableRepositoryIDs) > 0 {
			q.WhereOr(fmt.Sprintf("%s.id = ANY(?::bigint[])", table), pgdialect.Array(scope.ReadableRepositoryIDs))
		}
		return q
	})
}

// loadSearchResultTags fills missing legacy search tags in one query for the current page.
// Cache hits already load Tags through the original query; V2 never calls this helper.
func (s *repoStoreImpl) loadSearchResultTags(ctx context.Context, repos []*Repository) error {
	missing := make(map[int64]*Repository, len(repos))
	ids := make([]int64, 0, len(repos))
	for _, repo := range repos {
		if repo.Tags == nil {
			missing[repo.ID] = repo
			ids = append(ids, repo.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var links []RepositoryTag
	if err := s.db.Operator.Core.NewSelect().Model(&links).Relation("Tag").
		Where("repository_tag.repository_id IN (?)", bun.In(ids)).Scan(ctx); err != nil {
		return err
	}
	for _, link := range links {
		if link.Tag != nil {
			missing[link.RepositoryID].Tags = append(missing[link.RepositoryID].Tags, *link.Tag)
		}
	}
	return nil
}

// searchRepoWithoutCache executes a ranked search without storing user-specific results.
func (s *repoStoreImpl) searchRepoWithoutCache(ctx context.Context, q *bun.SelectQuery, filter *types.RepoFilter, per, page int) ([]*Repository, int, error) {
	rows := make([]*Repository, 0)
	var err error
	if s.DbDriver == "pg" {
		q = buildVectorSearchQuery(q, filter, s.db.BunDB, s.SearchConfiguration, s.config.Search.RepoSearchLimit)
		err = q.Scan(ctx, &rows)
	} else {
		buildLikeQuery(q, filter, s.config.Search.RepoSearchLimit)
		err = q.Model(&rows).Scan(ctx)
	}
	if err != nil {
		return nil, 0, errorx.HandleDBError(err, errorx.Ctx().Set("filter", filter))
	}
	return paginateRows(rows, per, page), len(rows), nil
}

func (s *repoStoreImpl) getCacheKey(q *bun.SelectQuery, repoType types.RepositoryType, filter *types.RepoFilter) (string, error) {
	h := xxhash.New()
	_, err := h.Write([]byte(q.String()))
	if err != nil {
		slog.Error("failed to write query to hash", "error", err)
		return "", err
	}
	// Username is deliberately excluded: this cache is only used for the
	// public scope, where it must be shared by users with different identities.
	// UserPurchased searches are routed around this cache by publicToUser.
	treeRepoID := int64(0)
	treeRelation := types.ModelRelation("")
	if filter.Tree != nil {
		treeRepoID = filter.Tree.RepoId
		treeRelation = filter.Tree.Relation
	}
	publicFilter := struct {
		Tags                []types.TagReq
		Search              string
		Source              string
		Owner               string
		TreeRepoID          int64
		TreeRelation        types.ModelRelation
		ListServerless      bool
		SpaceSDK            string
		XnetMigrationStatus *types.XnetMigrationTaskStatus
		ComplianceStatus    *types.ComplianceStatus
		Status              string
		DatasetType         string
		ModelParamsMin      *float64
		ModelParamsMax      *float64
		RepoSizeMin         *int64
		RepoSizeMax         *int64
	}{
		Tags:                filter.Tags,
		Search:              filter.Search,
		Source:              filter.Source,
		Owner:               filter.Owner,
		TreeRepoID:          treeRepoID,
		TreeRelation:        treeRelation,
		ListServerless:      filter.ListServerless,
		SpaceSDK:            filter.SpaceSDK,
		XnetMigrationStatus: filter.XnetMigrationStatus,
		ComplianceStatus:    filter.ComplianceStatus,
		Status:              filter.Status,
		DatasetType:         filter.DatasetType,
		ModelParamsMin:      filter.ModelParamsMin,
		ModelParamsMax:      filter.ModelParamsMax,
		RepoSizeMin:         filter.RepoSizeMin,
		RepoSizeMax:         filter.RepoSizeMax,
	}
	serializedFilter, err := json.Marshal(publicFilter)
	if err != nil {
		return "", err
	}
	_, err = h.Write(serializedFilter)
	if err != nil {
		slog.Error("failed to write filter to hash", "error", err)
		return "", err
	}
	return fmt.Sprintf("repo:search:public:v2:%s:%x", repoType, h.Sum64()), nil
}

func paginateRows(rows []*Repository, per, page int) []*Repository {
	begin := (page - 1) * per
	if begin >= len(rows) {
		return []*Repository{}
	}
	end := min(begin+per, len(rows))
	return rows[begin:end]
}

func (s *repoStoreImpl) SearchRepoWithCache(ctx context.Context, q *bun.SelectQuery, repoType types.RepositoryType, filter *types.RepoFilter, per, page int) ([]*Repository, int, error) {
	cacheKey, err := s.getCacheKey(q, repoType, filter)
	if err != nil {
		slog.Error("failed to get cache key", "error", err)
		return nil, 0, err
	}
	cacheExist, err := s.cache.Exists(ctx, cacheKey)
	if err != nil {
		slog.Warn("failed to check cache exist", "error", err)
		return s.searchRepoWithoutCache(ctx, q, filter, per, page)
	}

	if cacheExist == 0 {
		var err error
		rows := []*Repository{}
		if s.DbDriver == "pg" {
			q = buildVectorSearchQuery(q, filter, s.db.BunDB, s.SearchConfiguration, s.config.Search.RepoSearchLimit)
			err = q.Scan(ctx, &rows)
		} else {
			buildLikeQuery(q, filter, s.config.Search.RepoSearchLimit)
			err = q.Model(&rows).Scan(ctx)
		}

		if err != nil {
			slog.Error("failed to scan search result", "error", err)
			err = errorx.HandleDBError(err, errorx.Ctx().
				Set("repo_type", repoType).
				Set("filter", filter),
			)
			return nil, 0, err
		}
		if len(rows) > 0 {
			members := make([]redis.Z, 0, len(rows))
			for i, row := range rows {
				// Use negative index to maintain DESC order (highest rank first).
				members = append(members, redis.Z{Score: float64(-i), Member: strconv.FormatInt(row.ID, 10)})
			}
			_, err = s.cache.Pipelined(ctx, func(pipe redis.Pipeliner) error {
				pipe.Del(ctx, cacheKey)
				pipe.ZAdd(ctx, cacheKey, members...)
				pipe.Expire(ctx, cacheKey, time.Duration(s.config.Search.RepoSearchCacheTTL)*time.Second)
				return nil
			})
			if err != nil {
				slog.Warn("failed to publish search result cache", "error", err)
				return paginateRows(rows, per, page), len(rows), nil
			}
		}
		// Return the database result directly on a miss. This avoids an
		// unnecessary Redis round trip and keeps the ranked query intact.
		return paginateRows(rows, per, page), len(rows), nil
	}

	total, err := s.cache.ZCard(ctx, cacheKey)
	if err != nil {
		slog.Error("failed to get cache card", "error", err)
		return s.searchRepoWithoutCache(ctx, q, filter, per, page)
	}
	count := int(total)
	if count == 0 {
		return nil, 0, nil
	}

	start := int64((page - 1) * per)
	end := start + int64(per) - 1
	idStrs, err := s.cache.ZRevRange(ctx, cacheKey, start, end)
	if err != nil {
		slog.Error("failed to get cache range", "error", err)
		return s.searchRepoWithoutCache(ctx, q, filter, per, page)
	}

	ids := make([]int64, 0, len(idStrs))
	for _, idStr := range idStrs {
		id, err := strconv.ParseInt(idStr, 10, 64)
		if err != nil {
			slog.Error("failed to parse id", "error", err)
			_ = s.cache.Del(ctx, cacheKey)
			return s.searchRepoWithoutCache(ctx, q, filter, per, page)
		}
		ids = append(ids, id)
	}

	repos := make([]*Repository, 0, len(ids))

	// Reuse the original query so the cache hit is still constrained by the
	// public visibility predicate and every business filter used to build it.
	err = q.Clone().Where("repository.id IN (?)", bun.In(ids)).Model(&repos).Scan(ctx)
	if err != nil {
		slog.Error("failed to find repos", "error", err)
		err = errorx.HandleDBError(err, errorx.Ctx().Set("ids", ids))
		return nil, 0, err
	}

	if len(repos) != len(ids) {
		// A cached ID can be deleted, made private, or otherwise stop matching
		// the current public query. Discard the snapshot and execute a fresh DB
		// search rather than returning a short or unauthorized page.
		_ = s.cache.Del(ctx, cacheKey)
		return s.searchRepoWithoutCache(ctx, q, filter, per, page)
	}

	repoMap := make(map[int64]*Repository, len(repos))
	for _, repo := range repos {
		repoMap[repo.ID] = repo
	}

	orderedRepos := make([]*Repository, 0, len(ids))
	for _, id := range ids {
		if repo, exists := repoMap[id]; exists {
			orderedRepos = append(orderedRepos, repo)
		}
	}

	return orderedRepos, count, nil
}

func applyRepoComplianceFilter(q *bun.SelectQuery, repoAlias string, filter *types.RepoFilter) {
	if filter.ComplianceStatus != nil {
		q.Where(repoAlias+".compliance_status = ?", *filter.ComplianceStatus)
	}
}

func applyRepoRangeFilters(q *bun.SelectQuery, repoType types.RepositoryType, repoAlias string, filter *types.RepoFilter) {
	if repoType == types.ModelRepo && filter.LocalModelFilter != nil {
		applyLocalModelFilterFilter(q, repoAlias, filter.LocalModelFilter)
	}

	applyExplicitModelParamsFilter(q, repoType, repoAlias, filter)

	if repoType == types.DatasetRepo && (filter.RepoSizeMin != nil || filter.RepoSizeMax != nil) {
		q.Join(fmt.Sprintf(
			"INNER JOIN repository_statistics AS range_repository_statistics ON range_repository_statistics.repository_id = %s.id AND range_repository_statistics.branch = %s.default_branch",
			repoAlias,
			repoAlias,
		))
		if filter.RepoSizeMin != nil {
			q.Where("range_repository_statistics.total_size >= ?", *filter.RepoSizeMin)
		}
		if filter.RepoSizeMax != nil {
			q.Where("range_repository_statistics.total_size <= ?", *filter.RepoSizeMax)
		}
	}
}

// applyExplicitModelParamsFilter applies the user-supplied parameter range as a
// hard filter. Both the list query and the candidate query use it so a row that
// the explicit range excludes cannot come back through local_check.
func applyExplicitModelParamsFilter(q *bun.SelectQuery, repoType types.RepositoryType, repoAlias string, filter *types.RepoFilter) {
	if repoType != types.ModelRepo || (filter.ModelParamsMin == nil && filter.ModelParamsMax == nil) {
		return
	}
	q.Join(fmt.Sprintf("INNER JOIN metadata AS range_metadata ON range_metadata.repository_id = %s.id", repoAlias))
	q.Where("range_metadata.model_params_valid = TRUE")
	if filter.ModelParamsMin != nil {
		q.Where("range_metadata.model_params >= ?", *filter.ModelParamsMin)
	}
	if filter.ModelParamsMax != nil {
		q.Where("range_metadata.model_params <= ?", *filter.ModelParamsMax)
	}
}

func buildLikeQuery(q *bun.SelectQuery, filter *types.RepoFilter, limit int) {
	applyLikeSearchPredicate(q, filter.Search)
	q.Limit(limit)
}

// applyLikeSearchPredicate is the non-PostgreSQL search predicate. The
// candidate query reuses it so data and local_check see the same rows.
func applyLikeSearchPredicate(q *bun.SelectQuery, search string) {
	like := "%" + search + "%"
	q.Where(
		`LOWER(repository.path) LIKE ? 
		 OR LOWER(repository.hf_path) LIKE ?
		 OR LOWER(repository.ms_path) LIKE ?
		 OR LOWER(repository.description) LIKE ? 
		 OR LOWER(repository.nickname) LIKE ?`,
		like,
		like,
		like,
		like,
		like,
	)
}

const vectorSearchTsQuery = `
	(
		SELECT array_to_string(
			ARRAY(
				SELECT (trim(item) || ':*')
				FROM unnest(
					string_to_array(
						plainto_tsquery(?, regexp_replace(?, '[-/]+', ' ', 'g'))::text,
						'&'
					)
				) AS item
			),
			'&'
		)::tsquery
	)
`

// applyVectorSearchPredicate is the PostgreSQL full-text search predicate. The
// candidate query reuses it (without the rank ordering) so a search that the
// list applies cannot return different rows from local_check.
func applyVectorSearchPredicate(q *bun.SelectQuery, search, searchConfiguration string) {
	q.Where(`repository.search_vector @@ `+vectorSearchTsQuery, searchConfiguration, search)
}

// buildSearchRepoQuery constructs a repository query statement, automatically selecting full-text search or LIKE query based on the database environment.
func buildVectorSearchQuery(
	q *bun.SelectQuery,
	filter *types.RepoFilter,
	db *bun.DB,
	searchConfiguration string,
	limit int,
) *bun.SelectQuery {
	input := filter.Search

	applyVectorSearchPredicate(q, input, searchConfiguration)
	q.Limit(limit)

	oq := db.NewSelect().
		TableExpr("(?) AS r", q).
		Column("r.*").
		ColumnExpr(`
			ts_rank_cd(
				r.search_vector,
				`+vectorSearchTsQuery+`,
				32
			) AS rank
		`, searchConfiguration, input)
	oq.OrderExpr("rank DESC")

	return oq
}

func (s *repoStoreImpl) IsMirrorRepo(ctx context.Context, repoType types.RepositoryType, namespace, name string) (bool, error) {
	var result struct {
		Exists bool `bun:"exists"`
	}

	err := s.db.Operator.Core.NewSelect().
		ColumnExpr("EXISTS(SELECT 1 FROM mirrors WHERE mirrors.repository_id = repositories.id) AS exists").
		Table("repositories").
		Where("repositories.repository_type = ? AND LOWER(repositories.path) = LOWER(?)", repoType, fmt.Sprintf("%s/%s", namespace, name)).
		Limit(1).
		Scan(ctx, &result)
	if err != nil {
		return false, err
	}

	return result.Exists, nil
}

func (s *repoStoreImpl) ListRepoByDeployType(ctx context.Context, repoType types.RepositoryType, userID int64, search, sort string, deployType, per, page int) (repos []*Repository, count int, err error) {
	queryArchs := "SELECT architecture_name FROM runtime_architectures WHERE runtime_framework_id IN (SELECT id FROM runtime_frameworks WHERE type=?)"
	var architectureNames []string
	err = s.db.BunDB.NewRaw(queryArchs, deployType).
		Scan(ctx, &architectureNames)
	if err != nil {
		return
	}

	q := s.db.Operator.Core.
		NewSelect().
		Column("repository.*").
		Model(&repos).
		Relation("Tags").
		Relation("Metadata")

	q.Where("metadata.architecture IN (?) or metadata.model_type IN (?) or metadata.class_name IN (?)", bun.In(architectureNames), bun.In(architectureNames), bun.In(architectureNames))

	q.Where("repository.repository_type = ?", repoType)
	q.Where("repository.private = ? or repository.user_id = ?", false, userID)
	if search != "" {
		search = strings.ToLower(search)
		q.Where(
			"LOWER(repository.path) like ? or LOWER(repository.description) like ? or LOWER(repository.nickname) like ?",
			fmt.Sprintf("%%%s%%", search),
			fmt.Sprintf("%%%s%%", search),
			fmt.Sprintf("%%%s%%", search),
		)
	}
	count, err = q.Count(ctx)
	if err != nil {
		return
	}

	orderBy := "path"

	if sort != "" {
		if sort == "trending" {
			subQuery := s.db.Operator.Core.NewSelect().
				Model((*RecomRepoScore)(nil)).
				Column("score", "repository_id").
				Where("weight_name = ?", RecomWeightTotal)
			q.Join("LEFT JOIN (" + subQuery.String() + ") AS recom_repo_scores ON repository.id = recom_repo_scores.repository_id")
			q.ColumnExpr(`COALESCE(recom_repo_scores.score, 0) AS popularity`)
		}
		sortByStr, exits := sortBy[sort]
		if exits {
			orderBy = sortByStr
		}
	}

	err = q.Order(orderBy).
		Limit(per).Offset((page - 1) * per).
		Scan(ctx)

	return
}

func (s *repoStoreImpl) WithMirror(ctx context.Context, per, page int) (repos []Repository, count int, err error) {
	q := s.db.Operator.Core.NewSelect().
		Model(&repos).
		Relation("Mirror").
		Where("mirror.id is not null")
	count, err = q.Count(ctx)
	if err != nil {
		return
	}
	err = q.Limit(per).
		Offset((page - 1) * per).
		Scan(ctx)

	if err != nil {
		return
	}

	return
}

func (s *repoStoreImpl) CleanRelationsByRepoID(ctx context.Context, repoId int64) error {
	err := s.db.Operator.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.Exec("delete from repositories_runtime_frameworks where repo_id=?", repoId); err != nil {
			return err
		}

		if _, err := tx.Exec("delete from user_likes where repo_id=?", repoId); err != nil {
			return err
		}

		if _, err := tx.Exec("delete from lfs_meta_objects where repository_id=?", repoId); err != nil {
			return err
		}

		// delete mirrors
		var mirrorIDs []int64
		if err := tx.NewSelect().Model(&Mirror{}).Column("id").Where("repository_id=?", repoId).Scan(ctx, &mirrorIDs); err != nil {
			return err
		}

		if len(mirrorIDs) > 0 {
			if _, err := tx.Exec("delete from mirrors where repository_id=?", repoId); err != nil {
				return err
			}

			if _, err := tx.Exec("delete from mirror_tasks where mirror_id in (?)", bun.In(mirrorIDs)); err != nil {
				return err
			}
		}
		return nil
	})
	return err
}

func (s *repoStoreImpl) BatchCreateRepoTags(ctx context.Context, repoTags []RepositoryTag) error {
	for i := range repoTags {
		if repoTags[i].Source == "" {
			repoTags[i].Source = types.TagSourceManual
		}
	}
	result, err := s.db.Operator.Core.NewInsert().
		Model(&repoTags).
		Exec(ctx)
	if err != nil {
		return err
	}

	return assertAffectedXRows(int64(len(repoTags)), result, err)
}

func (s *repoStoreImpl) DeleteAllFiles(ctx context.Context, repoID int64) error {
	_, err := s.db.Operator.Core.NewDelete().
		Model(&File{}).
		Where("repository_id = ?", repoID).
		Exec(ctx)
	if err != nil {
		return err
	}

	return nil
}

func (s *repoStoreImpl) DeleteAllTags(ctx context.Context, repoID int64) error {
	_, err := s.db.Operator.Core.NewDelete().
		Model(&RepositoryTag{}).
		Where("repository_id = ?", repoID).
		Exec(ctx)
	if err != nil {
		return err
	}

	return nil
}

// UpdateOrCreateRepo refreshes upstream metadata by case-insensitive path while
// preserving visibility on every existing repository. New repositories retain
// the incoming visibility; models also preserve local synchronization and review state.
func (s *repoStoreImpl) UpdateOrCreateRepo(ctx context.Context, input Repository) (*Repository, error) {
	input.UpdatedAt = time.Now()
	err := s.withLockedRepositoryNamespace(ctx, input, func(ctx context.Context, tx bun.Tx) error {
		if err := prepareRepositoryComplianceForUpsert(ctx, tx, &input); err != nil {
			return err
		}
		// Upstream metadata cannot change local visibility or publication intent.
		update := tx.NewUpdate().Model(&input).ExcludeColumn("private", "pending_publish")
		if input.RepositoryType == types.ModelRepo {
			update.ExcludeColumn("sync_status", "sensitive_check_status")
		}
		_, err := update.
			Where("LOWER(path) = LOWER(?) and repository_type = ?", input.Path, input.RepositoryType).
			Returning("*").
			Exec(ctx, &input)
		if err == nil {
			return enqueueRepositoryTupleTx(ctx, tx, s.rebacTupleJobClient, nil, &input)
		}

		res, err := tx.NewInsert().Model(&input).Exec(ctx, &input)
		if err := assertAffectedOneRow(res, err); err != nil {
			return fmt.Errorf("insert repository: %w", err)
		}
		return enqueueRepositoryTupleTx(ctx, tx, s.rebacTupleJobClient, nil, &input)
	})
	if err != nil {
		return nil, fmt.Errorf("update or create repository in tx failed,error:%w", err)
	}

	return &input, nil
}

func prepareRepositoryComplianceForUpsert(ctx context.Context, tx bun.Tx, input *Repository) error {
	var existing Repository
	query := tx.NewSelect().
		Model(&existing).
		Column("license", "compliance_status", "commercial_permission").
		Where("LOWER(path) = LOWER(?) and repository_type = ?", input.Path, input.RepositoryType)
	if tx.Dialect().Name() == dialect.PG {
		query.For("UPDATE")
	}
	err := query.Scan(ctx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("get existing repository compliance: %w", err)
	}
	licenseUnchanged := types.NormalizeRepositoryLicense(existing.License) == types.NormalizeRepositoryLicense(input.License)
	if err == nil && (!types.SupportsLicenseCompliance(input.RepositoryType) || licenseUnchanged) &&
		existing.ComplianceStatus.IsValid() && existing.CommercialPermission.IsValid() {
		input.ComplianceStatus = existing.ComplianceStatus
		input.CommercialPermission = existing.CommercialPermission
		return nil
	}

	input.ComplianceStatus, input.CommercialPermission = types.ClassifyRepositoryLicenseForType(input.RepositoryType, input.License)
	return nil
}

// UpdateLicenseByTag refreshes the license without writing stale repository settings.
// Models and datasets also update their license compliance classification.
func (s *repoStoreImpl) UpdateLicenseByTag(ctx context.Context, repoID int64) error {
	repo, err := s.FindById(ctx, repoID)
	if err != nil {
		return err
	}

	var tag Tag
	err = s.db.Core.NewSelect().
		Model(&tag).
		Join("join repository_tags on tag.id = repository_tags.tag_id").
		Where("repository_tags.repository_id = ? and tag.category = ?", repoID, "license").
		Scan(ctx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	license := tag.Name
	if !types.SupportsLicenseCompliance(repo.RepositoryType) {
		if license == "" {
			return nil
		}
		_, err = s.db.Core.NewUpdate().
			Model((*Repository)(nil)).
			Set("license = ?", license).
			Where("id = ?", repoID).
			Exec(ctx)
		return err
	}
	if types.NormalizeRepositoryLicense(repo.License) == types.NormalizeRepositoryLicense(license) {
		return nil
	}
	status, permission := types.ClassifyRepositoryLicense(license)
	return s.UpdateLicenseCompliance(ctx, repoID, &license, status, permission)
}

func (s *repoStoreImpl) UpdateLicenseCompliance(
	ctx context.Context,
	repoID int64,
	license *string,
	status types.ComplianceStatus,
	permission types.CommercialPermission,
) error {
	if !status.IsValid() || !permission.IsValid() {
		return fmt.Errorf("invalid repository license compliance values: status=%q permission=%q", status, permission)
	}
	query := s.db.Operator.Core.NewUpdate().Model((*Repository)(nil)).
		Set("compliance_status = ?", status).
		Set("commercial_permission = ?", permission).
		Where("id = ?", repoID)
	if license != nil {
		query.Set("license = ?", *license)
	}
	result, err := query.Exec(ctx)
	if err == nil {
		err = assertAffectedOneRow(result, nil)
	}
	return errorx.HandleDBError(err, errorx.Ctx().Set("id", repoID))
}

func (s *repoStoreImpl) CountByRepoType(ctx context.Context, repoType types.RepositoryType) (int, error) {
	return s.db.Core.NewSelect().Model(&Repository{}).Where("repository_type = ?", repoType).Count(ctx)
}

func (s *repoStoreImpl) GetRepoWithoutRuntimeByID(ctx context.Context, rfID int64, paths []string, batchSize, batch int) ([]Repository, error) {
	var res []Repository
	q := s.db.Operator.Core.NewSelect().Model(&res).Relation("Tags")
	if len(paths) > 0 {
		q.Where("path in (?)", bun.In(paths))
	}
	q.Where("repository_type = ?", types.ModelRepo).
		Where("id not in (select repo_id from repositories_runtime_frameworks where runtime_framework_id = ?)", rfID)
	err := q.Order("id desc").
		Limit(batchSize).
		Offset(batchSize * batch).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("select repos without runtime failed, %w", err)
	}
	return res, nil
}

func (s *repoStoreImpl) GetRepoWithRuntimeByID(ctx context.Context, rfID int64, paths []string) ([]Repository, error) {
	var res []Repository
	q := s.db.Operator.Core.NewSelect().Model(&res).Relation("Tags")
	if len(paths) > 0 {
		q.Where("path in (?)", bun.In(paths))
	}
	err := q.Where("repository_type = ?", types.ModelRepo).
		Where("id in (select repo_id from repositories_runtime_frameworks where runtime_framework_id = ?)", rfID).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("select repos with runtime failed, %w", err)
	}
	return res, nil
}

func (s *repoStoreImpl) BatchGet(ctx context.Context, lastRepoID int64, batch int, filter *types.BatchGetFilter) ([]Repository, error) {
	var res []Repository
	q := s.db.Operator.Core.NewSelect().Model(&res)
	orderByID := "id ASC"
	if filter != nil && filter.OrderByIDDesc {
		orderByID = "id DESC"
		if lastRepoID > 0 {
			q.Where("id < ?", lastRepoID)
		}
	} else if lastRepoID > 0 {
		q.Where("id > ?", lastRepoID)
	}

	// Apply filters only if filter is provided and fields have meaningful values
	if filter != nil {
		// Apply repository type filter only if specified
		if filter.RepoType != "" {
			q.Where("repository_type = ?", filter.RepoType)
		}

		// Apply sensitive check status filter only if specified (pointer is not nil)
		if filter.SensitiveCheckStatus != nil {
			q.Where("sensitive_check_status = ?", *filter.SensitiveCheckStatus)
		}
	}

	err := q.Order(orderByID).
		Limit(batch).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("select repos failed, last_repo_id: %d, batch: %d, %w", lastRepoID, batch, err)
	}
	return res, nil
}

// UpdateDescriptionIfEmpty stores a generated description only while the
// repository still has no description. This prevents a delayed generator from
// overwriting a value written concurrently by a user or another job.
func (s *repoStoreImpl) UpdateDescriptionIfEmpty(ctx context.Context, repoID int64, description string) (bool, error) {
	result, err := s.db.Operator.Core.NewUpdate().
		Model((*Repository)(nil)).
		Set("description = ?", description).
		Where("id = ?", repoID).
		Where("COALESCE(description, '') = ''").
		Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("update empty repository description for id %d: %w", repoID, err)
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("get updated repository description row count for id %d: %w", repoID, err)
	}
	return rowsAffected == 1, nil
}

func (s *repoStoreImpl) FindWithBatch(ctx context.Context, batchSize, batch int, repoTypes ...types.RepositoryType) ([]Repository, error) {
	var res []Repository
	q := s.db.Operator.Core.NewSelect().
		Model(&res).
		Relation("Tags")
	if len(repoTypes) > 0 {
		q.Where("repository_type in (?)", bun.In(repoTypes))
	}
	err := q.Order("id desc").
		Limit(batchSize).
		Offset(batchSize * batch).
		Scan(ctx)
	return res, err
}

func (s *repoStoreImpl) ByUser(ctx context.Context, userID int64, batchSize, batch int) ([]Repository, error) {
	var repos []Repository
	err := s.db.Operator.Core.NewSelect().
		Model(&repos).
		Where("user_id = ?", userID).
		Order("id desc").
		Limit(batchSize).
		Offset(batch * batchSize).
		Scan(ctx)
	return repos, err
}

func (s *repoStoreImpl) FindByRepoSourceWithBatch(ctx context.Context, repoSource types.RepositorySource, batchSize, batch int) ([]Repository, error) {
	var res []Repository
	err := s.db.Operator.Core.NewSelect().
		Model(&res).
		Where("source = ?", repoSource).
		Order("id desc").
		Limit(batchSize).
		Offset(batchSize * batch).
		Scan(ctx)
	return res, err
}

func (s *repoStoreImpl) FindMirrorReposByUserAndSource(ctx context.Context, userID int64, source string, batchSize, batch int) ([]Repository, error) {
	var res []Repository
	err := s.db.Operator.Core.NewSelect().
		Model(&res).
		Column("repository.*").
		Relation("Mirror").
		Relation("Mirror.MirrorSource").
		Relation("Mirror.CurrentTask", func(q *bun.SelectQuery) *bun.SelectQuery { return q.Column("id", "status", "error_message") }).
		ColumnExpr("EXISTS (?) AS mirror__current_task__has_live_job", liveMirrorJobsForTask(s.db.Core, "mirror__current_task")).
		Where("mirror__mirror_source.source_name = ? and repository.user_id = ?", source, userID).
		Order("id desc").
		Limit(batchSize).
		Offset(batchSize * (batch - 1)).
		Scan(ctx)
	return res, err
}

func (s *repoStoreImpl) FindMirrorReposWithBatch(ctx context.Context, batchSize, batch int) ([]Repository, error) {
	var res []Repository
	err := s.db.Operator.Core.NewSelect().
		Model(&res).
		Relation("Mirror").
		Where("mirror.id is not null").
		Order("id desc").
		Limit(batchSize).
		Offset(batchSize * (batch - 1)).
		Scan(ctx)
	return res, err
}

func (s *repoStoreImpl) UpdateSourcePath(ctx context.Context, repoID int64, sourcePath, sourceType string) error {
	var field string
	switch sourceType {
	case enum.CSGSource:
		field = "csg_path"
	case enum.HFSource:
		field = "hf_path"
	case enum.MSSource:
		field = "ms_path"
	case enum.GitHubSource:
		field = "github_path"
	default:
		return fmt.Errorf("unknown source type: %s", sourceType)
	}

	_, err := s.db.Operator.Core.NewUpdate().
		Model(&Repository{}).
		Set(field+" = ?", sourcePath).
		Where("id = ?", repoID).
		Exec(ctx)
	if err != nil {
		return err
	}
	return nil
}

func (s *repoStoreImpl) BulkUpdateSourcePath(ctx context.Context, repos []*Repository) error {
	_, err := s.db.Operator.Core.NewUpdate().
		Model(&repos).
		Column("csg_path", "hf_path", "ms_path").
		Bulk().
		Exec(ctx)
	return err
}
func (s *repoStoreImpl) FindByMirrorSourceURL(ctx context.Context, sourceURL string) (*Repository, error) {
	var res Repository
	err := s.db.Operator.Core.NewSelect().
		Model(&res).
		Relation("Mirror").
		Where("mirror.source_url = ?", sourceURL).
		Scan(ctx)
	if err != nil {
		return nil, err
	}
	return &res, nil
}

func (s *repoStoreImpl) RefreshLFSObjectsSize(ctx context.Context, repoID int64) error {
	var totalSize int64
	err := s.db.Operator.Core.NewSelect().
		Model(&LfsMetaObject{}).
		ColumnExpr("COALESCE(SUM(size), 0)").
		Where("repository_id = ?", repoID).
		Scan(ctx, &totalSize)

	if err != nil {
		return err
	}
	_, err = s.db.Operator.Core.NewUpdate().
		Model(&Repository{}).
		Set("lfs_objects_size = ?", totalSize).
		Where("id = ?", repoID).
		Exec(ctx)
	return err
}

// FindMirrorFinishedPrivateModelRepo lists pending publications for the current successful task.
// PublishPendingModelRepo must recheck each candidate under locks before changing visibility.
func (s *repoStoreImpl) FindMirrorFinishedPrivateModelRepo(ctx context.Context) ([]*Repository, error) {
	var res []*Repository
	err := s.db.Operator.Core.NewSelect().
		Model(&res).
		Join("JOIN mirrors ON mirrors.repository_id = repository.id").
		Join("JOIN mirror_tasks ON mirror_tasks.id = mirrors.current_task_id AND mirror_tasks.mirror_id = mirrors.id").
		Where("repository.pending_publish = ?", true).
		Where(
			"repository.repository_type = ? and mirror_tasks.status = ? and repository.sensitive_check_status in (?) and repository.private = true",
			types.ModelRepo, types.MirrorLfsSyncFinished, bun.In([]types.SensitiveCheckStatus{types.SensitiveCheckPass, types.SensitiveCheckSkip})).
		Scan(ctx)
	return res, err
}

func (s *repoStoreImpl) BatchUpdate(ctx context.Context, repos []*Repository) error {
	_, err := s.db.Operator.Core.NewUpdate().
		Model(&repos).
		Bulk().
		Exec(ctx)
	return err
}

func (s *repoStoreImpl) FindByRepoTypeAndPaths(ctx context.Context, repoType types.RepositoryType, paths []string) ([]Repository, error) {
	var res []Repository
	err := s.db.Operator.Core.NewSelect().
		Model(&res).
		Relation("Mirror").
		Where("repository.repository_type = ? and repository.path in (?)", repoType, bun.In(paths)).
		Order("created_at DESC").
		Scan(ctx)
	return res, err
}

func (s *repoStoreImpl) FindUnhashedRepos(ctx context.Context, batchSize int, lastID int64) ([]Repository, error) {
	var res []Repository
	err := s.db.Operator.Core.NewSelect().
		Model(&res).
		Where("hashed = ? and id > ?", false, lastID).
		Limit(batchSize).
		Order("id ASC").
		Scan(ctx)
	return res, err
}

func (s *repoStoreImpl) GetReposBySearch(ctx context.Context, search string, repoType types.RepositoryType, page, pageSize int) ([]*Repository, int, error) {
	var (
		res   []*Repository
		count int
		err   error
	)
	count, err = s.db.Operator.Core.NewSelect().
		Model(&res).
		Where("path like ? and repository_type = ?", fmt.Sprintf("%%%s%%", search), repoType).
		Offset((page - 1) * pageSize).
		Limit(pageSize).
		ScanAndCount(ctx)
	return res, count, err
}

// GetRepositoriesWithoutStatistics returns repositories without associated RepositoryStatistics
func (s *repoStoreImpl) GetRepositoriesWithoutStatistics(ctx context.Context, limit, offset int) ([]*Repository, error) {
	var repos []*Repository

	// Query repositories that don't have a corresponding RepositoryStatistics record
	query := s.db.Operator.Core.NewSelect().
		Model(&repos).
		Where("NOT EXISTS (SELECT 1 FROM repository_statistics WHERE repository_statistics.repository_id = repository.id)").
		Order("repository.id ASC").
		Limit(limit).
		Offset(offset)

	err := query.Scan(ctx)
	if err != nil {
		return nil, err
	}

	return repos, nil
}

// applyModelVisibilityUpdate preserves current visibility for metadata-only writes.
// Explicit settings use the locked row and separate request intent from persisted state.
func applyModelVisibilityUpdate(ctx context.Context, db bun.IDB, input *Repository, existing Repository, settings types.RepositoryUpdateOptions) error {
	// Preserve a caller's deferred public request if synchronization finishes while it waits for the lock.
	deferredRequest := settings.DeferPublication
	private := settings.Private
	input.PendingPublish = existing.PendingPublish
	if existing.RepositoryType != types.ModelRepo {
		return nil
	}
	input.Private = existing.Private
	input.SyncStatus = existing.SyncStatus
	input.SensitiveCheckStatus = existing.SensitiveCheckStatus
	if private == nil {
		return nil
	}
	input.Private = *private
	input.PendingPublish = false
	if *private {
		return nil
	}
	// Recheck detachment under the repository lock before accepting normal public settings.
	// Pending first-time internal mirrors still remain hidden before their initial binding.
	if existing.SyncStatus == types.SyncStatusCanceled || existing.SyncStatus == types.SyncStatusFailed {
		bound, err := db.NewSelect().Model((*Mirror)(nil)).Where("repository_id = ?", existing.ID).Exists(ctx)
		if err != nil {
			return fmt.Errorf("check terminated model mirror binding: %w", err)
		}
		if !bound {
			// A previously deferred request has not passed the normal public-setting checks.
			// Retry through the component after detachment instead of silently bypassing them.
			if deferredRequest {
				return errors.New("model mirror was removed while publication was deferred; retry repository settings")
			}
			return nil
		}
	}
	unfinished, err := hasUnfinishedModelMirror(ctx, db, existing.ID)
	if err != nil {
		return fmt.Errorf("check current model synchronization: %w", err)
	}
	// Internal mirrors may create the repository before binding their first task.
	unfinished = unfinished || deferredRequest || (existing.SyncStatus != "" && existing.SyncStatus != types.SyncStatusCompleted)
	input.Private = unfinished
	input.PendingPublish = unfinished
	return nil
}

// hasUnfinishedModelMirror checks the current task rather than historical successes.
// Missing current tasks remain hidden until synchronization can finish successfully.
func hasUnfinishedModelMirror(ctx context.Context, db bun.IDB, repoID int64) (bool, error) {
	return db.NewSelect().Model((*Mirror)(nil)).
		Join("LEFT JOIN mirror_tasks AS task ON task.id = mirror.current_task_id AND task.mirror_id = mirror.id").
		Where("mirror.repository_id = ?", repoID).
		Where("task.id IS NULL OR task.status != ?", types.MirrorLfsSyncFinished).
		Exists(ctx)
}

// PublishPendingModelRepo publishes only the current successful synchronization.
// Mirror, repository, and task locks match synchronization's lock order. A user
// setting private while this activity waits cancels publication before it writes.
func (s *repoStoreImpl) PublishPendingModelRepo(ctx context.Context, repoID int64, eligible func(modelmirror.PublicationEvidence) bool) error {
	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var mirror Mirror
		err := tx.NewSelect().Model(&mirror).Where("repository_id = ?", repoID).Scan(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("find publication mirror: %w", err)
		}
		if mirror.CurrentTaskID == 0 {
			return nil
		}
		task, err := lockMirrorTaskAggregateTx(ctx, tx, mirror.CurrentTaskID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("lock publication mirror: %w", err)
		}
		repo := task.Mirror.Repository
		if repo.ID != repoID || !repo.DeletedAt.IsZero() || repo.RepositoryType != types.ModelRepo ||
			!repo.PendingPublish || !repo.Private || task.Mirror.CurrentTaskID != task.ID {
			return nil
		}
		if !eligible(modelmirror.PublicationEvidence{
			RepositoryID: repo.ID,
			TaskStatus:   task.Status, SensitiveCheck: repo.SensitiveCheckStatus,
			SourceURL: task.Mirror.SourceUrl, Path: repo.Path, Description: repo.Description,
			Commit: task.AfterLastCommitID, Receipt: task.Payload,
		}) {
			return nil
		}
		if config.Edition == "saas" && repo.Source == types.LocalSource {
			if err := applyUploadReview(ctx, tx, repo, *repo, types.RepositoryUpdateOptions{Private: new(false)}); err != nil {
				return err
			}
		}
		_, err = tx.NewUpdate().Model(repo).
			Set("private = ?", false).
			Set("pending_publish = ?", false).
			WherePK().Exec(ctx)
		return err
	})
}

// repositoryOwnerTx resolves tuple identity on the same connection as the mutation.
func repositoryOwnerTx(ctx context.Context, tx bun.Tx, repo Repository) (rebac.Relationship, error) {
	path, _ := repo.NamespaceAndName()
	if repo.TupleNamespacePath != "" {
		path = repo.TupleNamespacePath
	}
	var namespace Namespace
	if err := tx.NewSelect().Model(&namespace).Relation("User").
		Where("LOWER(namespace.path) = LOWER(?)", path).
		OrderExpr("(namespace.path = ?) DESC", path).OrderExpr("namespace.id ASC").Limit(1).Scan(ctx); err != nil {
		return rebac.Relationship{}, err
	}
	switch namespace.NamespaceType {
	case UserNamespace:
		return rebac.RepositoryOwnerForUser(repo.ID, namespace.User.UUID), nil
	case OrgNamespace:
		var org Organization
		if err := tx.NewSelect().Model(&org).Where("namespace_id = ?", namespace.ID).Scan(ctx); err != nil {
			return rebac.Relationship{}, err
		}
		return rebac.RepositoryOwnerForOrganization(repo.ID, org.UUID.String(), repo.OrgInheritBlocked), nil
	default:
		return rebac.Relationship{}, fmt.Errorf("unsupported repository namespace type %q", namespace.NamespaceType)
	}
}

// repositoryOwnerDeletes includes both organization inheritance variants.
func repositoryOwnerDeletes(r rebac.Relationship) []rebac.Relationship {
	if r.Relation != rebac.RelationOrganization && r.Relation != rebac.RelationOrganizationDirect {
		return []rebac.Relationship{r}
	}
	r.Relation = rebac.RelationOrganization
	direct := r
	direct.Relation = rebac.RelationOrganizationDirect
	return []rebac.Relationship{r, direct}
}

// enqueueRepositoryTupleTx saves a creation, transfer, inheritance change, or deletion.
// A missing previous namespace is accepted for the temporary path used at creation.
func enqueueRepositoryTupleTx(ctx context.Context, tx bun.Tx, tupleJobs RebacTupleJobClient, previous, next *Repository) error {
	var ops []types.TupleOperation
	if previous != nil {
		r, err := repositoryOwnerTx(ctx, tx, *previous)
		_, temporaryPathErr := uuid.Parse(strings.Replace(previous.Path, "/", "-", 1))
		if err != nil && !(next != nil && temporaryPathErr == nil && errors.Is(err, sql.ErrNoRows)) {
			return err
		}
		if err == nil {
			ops = append(ops, types.TupleOperation{Delete: true, Relationships: repositoryOwnerDeletes(r)})
		}
	}
	if next != nil {
		r, err := repositoryOwnerTx(ctx, tx, *next)
		if err != nil {
			return err
		}
		ops = append(ops, types.TupleOperation{Relationships: []rebac.Relationship{r}})
	}
	return enqueueRebacTuple(ctx, tx, tupleJobs, types.NewRebacTuple("repository.namespace", ops...))
}
