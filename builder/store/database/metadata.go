package database

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/common/types"
)

type metadataStoreImpl struct {
	db *DB
}

type MetadataStore interface {
	FindByRepoID(ctx context.Context, repoID int64) (*Metadata, error)
	// FindByRepoIDs loads metadata rows for the given repositories in one query.
	FindByRepoIDs(ctx context.Context, repoIDs []int64) ([]Metadata, error)
	Upsert(ctx context.Context, metadata *Metadata) error
	// UpdatePDRecommendation sets the PD recommendation for a repository's metadata,
	// overwriting any existing value.
	UpdatePDRecommendation(ctx context.Context, repoID int64, rec *types.PDRecommendation) error
	// UpdateModelArchType updates the model architecture type (dense/moe/hybrid)
	// for a repository's metadata.
	UpdateModelArchType(ctx context.Context, repoID int64, archType types.ModelArchType) error
}

func NewMetadataStore() MetadataStore {
	return &metadataStoreImpl{
		db: defaultDB,
	}
}

func NewMetadataStoreWithDB(db *DB) MetadataStore {
	return &metadataStoreImpl{
		db: db,
	}
}

type Metadata struct {
	ID                int64                   `bun:",pk,autoincrement" json:"id"`
	RepositoryID      int64                   `bun:",notnull,unique" json:"repository_id"`
	Repository        *Repository             `bun:"rel:belongs-to,join:repository_id=id" json:"repository"`
	ModelParams       float32                 `bun:"," json:"model_params"`
	ModelParamsValid  bool                    `bun:",notnull,default:false" json:"model_params_valid"`
	TensorType        string                  `bun:"," json:"tensor_type"`
	MiniGPUMemoryGB   float32                 `bun:"," json:"mini_gpu_memory_gb"`
	MiniGPUFinetuneGB float32                 `bun:"," json:"mini_gpu_finetune_gb"`
	Architecture      string                  `bun:"," json:"architecture"`
	ModelType         string                  `bun:"," json:"model_type"`
	ClassName         string                  `bun:"," json:"class_name"`
	Quantizations     types.Quantizations     `bun:"type:jsonb" json:"quantizations,omitempty"`
	ModelArchType     types.ModelArchType     `bun:"," json:"model_arch_type"`
	PDRecommendation  *types.PDRecommendation `bun:"type:jsonb,nullzero" json:"pd_recommendation,omitempty"`
	// Multi-token prediction detection results (see types.HasMTPWeights).
	// NumNextNPredictLayers pins the column explicitly: bun's default
	// underscore rule would derive num_next_n_predict_layers from the field
	// name, but the migration (and the DeepSeek config.json key) spell it
	// num_nextn_predict_layers.
	HasMTPWeights         bool `bun:"," json:"has_mtp_weights"`
	NumNextNPredictLayers int  `bun:"column:num_nextn_predict_layers" json:"num_nextn_predict_layers"`
	times
}

func (m *metadataStoreImpl) FindByRepoID(ctx context.Context, repoID int64) (*Metadata, error) {
	var metadata Metadata
	err := m.db.Operator.Core.NewSelect().
		Model(&metadata).
		Relation("Repository").
		Where("repository_id=?", repoID).
		Scan(ctx)
	if err != nil {
		return nil, err
	}
	return &metadata, nil
}
func (m *metadataStoreImpl) FindByRepoIDs(ctx context.Context, repoIDs []int64) ([]Metadata, error) {
	if len(repoIDs) == 0 {
		return nil, nil
	}
	var rows []Metadata
	err := m.db.Operator.Core.NewSelect().
		Model(&rows).
		Where("repository_id IN (?)", bun.In(repoIDs)).
		Scan(ctx)
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func (m *metadataStoreImpl) Upsert(ctx context.Context, metadata *Metadata) error {
	_, err := m.db.Operator.Core.NewInsert().
		Model(metadata).
		On("CONFLICT (repository_id) DO UPDATE").
		Exec(ctx)
	return err
}

// UpdatePDRecommendation updates the pd_recommendation column, overwriting any
// existing value.
func (m *metadataStoreImpl) UpdatePDRecommendation(ctx context.Context, repoID int64, rec *types.PDRecommendation) error {
	_, err := m.db.Operator.Core.NewUpdate().
		Model((*Metadata)(nil)).
		Set("pd_recommendation = ?", rec).
		Where("repository_id = ?", repoID).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("fail to update pd recommendation, %w", err)
	}
	return nil
}

// UpdateModelArchType updates the model architecture type for a repository's metadata.
func (m *metadataStoreImpl) UpdateModelArchType(ctx context.Context, repoID int64, archType types.ModelArchType) error {
	_, err := m.db.Operator.Core.NewUpdate().
		Model((*Metadata)(nil)).
		Set("model_arch_type = ?", archType).
		Where("repository_id = ?", repoID).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("fail to update model arch type, %w", err)
	}
	return nil
}
