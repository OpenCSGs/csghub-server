package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"github.com/uptrace/bun"
)

type runtimeFrameworksStoreImpl struct {
	db *DB
}

type RuntimeFrameworksStore interface {
	List(ctx context.Context, deployType int) ([]RuntimeFramework, error)
	ListByArchsNameAndType(ctx context.Context, name, format string, archs []string, deployType int) ([]RuntimeFramework, error)
	FindByID(ctx context.Context, id int64) (*RuntimeFramework, error)
	Add(ctx context.Context, frame RuntimeFramework) (*RuntimeFramework, error)
	Update(ctx context.Context, frame RuntimeFramework) (*RuntimeFramework, error)
	Delete(ctx context.Context, frame RuntimeFramework) error
	RemoveRuntimeFrameworkAndArch(ctx context.Context, id int64) error
	FindEnabledByID(ctx context.Context, id int64) (*RuntimeFramework, error)
	FindEnabledByName(ctx context.Context, name string) (*RuntimeFramework, error)
	FindByFrameName(ctx context.Context, name string) ([]RuntimeFramework, error)
	FindByFrameImageAndComputeType(ctx context.Context, frameImage, ComputeType string) (*RuntimeFramework, error)
	FindByImageID(ctx context.Context, imageID string) (*RuntimeFramework, error)
	ListAll(ctx context.Context) ([]RuntimeFramework, error)
	ListByIDs(ctx context.Context, ids []int64) ([]RuntimeFramework, error)
	FindByFrameNameAndDriverVersion(ctx context.Context, name, version, driverVersion string) (*RuntimeFramework, error)
	FindSpaceLatestVersion(ctx context.Context, name, driverVersion string) (*RuntimeFramework, error)
	FindSpaceSupportedCUDAVersions(ctx context.Context, computeType string) ([]RuntimeFramework, error)
}

func NewRuntimeFrameworksStore() RuntimeFrameworksStore {
	return &runtimeFrameworksStoreImpl{
		db: defaultDB,
	}
}

func NewRuntimeFrameworksStoreWithDB(db *DB) RuntimeFrameworksStore {
	return &runtimeFrameworksStoreImpl{
		db: db,
	}
}

type RuntimeFramework struct {
	ID              int64  `bun:",pk,autoincrement" json:"id"`
	FrameName       string `bun:",notnull" json:"frame_name"`
	FrameVersion    string `bun:",notnull" json:"frame_version"`
	FrameImage      string `bun:",notnull" json:"frame_image"`
	ComputeType     string `bun:",notnull" json:"compute_type"` // cpu, gpu,npu,mlu
	DriverVersion   string `bun:"," json:"driver_version"`      //12.1
	Description     string `bun:"," json:"description"`
	Enabled         int64  `bun:",notnull" json:"enabled"`
	ContainerPort   int    `bun:",notnull" json:"container_port"`
	Type            int    `bun:",notnull" json:"type"` // 0-space, 1-inference, 2-finetune
	EngineArgs      string `bun:",nullzero" json:"engine_args"`
	ModelFormat     string `bun:",nullzero" json:"model_format"`      // safetensors, gguf, or onnx
	ToolCallParsers string `bun:",nullzero" json:"tool_call_parsers"` // JSON string mapping architecture to parser
	times
}

func (rf *runtimeFrameworksStoreImpl) List(ctx context.Context, deployType int) ([]RuntimeFramework, error) {
	var result []RuntimeFramework
	_, err := rf.db.Operator.Core.NewSelect().Model(&result).Where("type = ?", deployType).Exec(ctx, &result)
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (rf *runtimeFrameworksStoreImpl) ListByRepoID(ctx context.Context, repoID int64, deployType int) ([]RepositoriesRuntimeFramework, error) {
	var result []RepositoriesRuntimeFramework
	err := rf.db.Operator.Core.NewSelect().Model(&RepositoriesRuntimeFramework{}).Relation("RuntimeFramework").Where("repositories_runtime_framework.type = ? and repositories_runtime_framework.repo_id = ?", deployType, repoID).Scan(ctx, &result)
	if err != nil {
		return nil, err
	}
	return result, err
}

func (rf *runtimeFrameworksStoreImpl) FindByID(ctx context.Context, id int64) (*RuntimeFramework, error) {
	var res RuntimeFramework
	res.ID = id
	_, err := rf.db.Core.NewSelect().Model(&res).WherePK().Exec(ctx, &res)
	return &res, err
}

func (rf *runtimeFrameworksStoreImpl) Add(ctx context.Context, frame RuntimeFramework) (*RuntimeFramework, error) {
	res, err := rf.db.Core.NewInsert().Model(&frame).Exec(ctx, &frame)
	if err := assertAffectedOneRow(res, err); err != nil {
		slog.Error("create runtime framework in db failed", slog.String("error", err.Error()))
		return nil, fmt.Errorf("create runtime framework in db failed,error:%w", err)
	}
	return &frame, nil
}

func (rf *runtimeFrameworksStoreImpl) Update(ctx context.Context, frame RuntimeFramework) (*RuntimeFramework, error) {
	_, err := rf.db.Core.NewUpdate().Model(&frame).WherePK().Exec(ctx)
	return &frame, err
}

func (rf *runtimeFrameworksStoreImpl) Delete(ctx context.Context, frame RuntimeFramework) error {
	_, err := rf.db.Core.NewDelete().Model(&frame).WherePK().Exec(ctx)
	return err
}

func (rf *runtimeFrameworksStoreImpl) FindEnabledByID(ctx context.Context, id int64) (*RuntimeFramework, error) {
	var res RuntimeFramework
	res.ID = id
	_, err := rf.db.Core.NewSelect().Model(&res).WherePK().Where("enabled = 1").Exec(ctx, &res)
	return &res, err
}

// FindEnabledByName returns the first enabled row for the engine name. Several
// images share one name, so a caller that must choose a version has to use
// FindByFrameName instead.
func (rf *runtimeFrameworksStoreImpl) FindEnabledByName(ctx context.Context, name string) (*RuntimeFramework, error) {
	var res RuntimeFramework
	_, err := rf.db.Core.NewSelect().Model(&res).Where("LOWER(frame_name) = LOWER(?)", name).Where("enabled = 1").Exec(ctx, &res)
	return &res, err
}

func (rf *runtimeFrameworksStoreImpl) FindByImageID(ctx context.Context, imageID string) (*RuntimeFramework, error) {
	var res RuntimeFramework
	_, err := rf.db.Core.NewSelect().Model(&res).Where("frame_image = ?", imageID).Exec(ctx, &res)
	return &res, err
}

func (rf *runtimeFrameworksStoreImpl) ListAll(ctx context.Context) ([]RuntimeFramework, error) {
	var result []RuntimeFramework
	_, err := rf.db.Operator.Core.NewSelect().Model(&result).Exec(ctx, &result)
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (rf *runtimeFrameworksStoreImpl) ListByIDs(ctx context.Context, ids []int64) ([]RuntimeFramework, error) {
	var result []RuntimeFramework
	_, err := rf.db.Operator.Core.NewSelect().Model(&result).Where("id in (?)", bun.In(ids)).Exec(ctx, &result)
	if err != nil {
		return nil, fmt.Errorf("query runtimes failed, %w", err)
	}
	return result, nil
}

// ListByArchsNameAndType
func (rf *runtimeFrameworksStoreImpl) ListByArchsNameAndType(ctx context.Context, name, format string, archs []string, deployType int) ([]RuntimeFramework, error) {
	var result []RuntimeFramework
	var ras []RuntimeArchitecture
	_, err := rf.db.Operator.Core.
		NewSelect().Model(&ras).
		Relation("RuntimeFramework", func(q *bun.SelectQuery) *bun.SelectQuery {
			return q.Where("model_format = ?", format).Where("type = ?", deployType)
		}).
		Where("architecture_name in (?) or model_name=?", bun.In(archs), name).
		DistinctOn("runtime_framework.id").
		OrderExpr("runtime_framework.id DESC").
		Exec(ctx, &result)

	if err != nil {
		return nil, fmt.Errorf("error happened while getting runtime architecture, %w", err)
	}
	for _, ra := range ras {
		result = append(result, *ra.RuntimeFramework)
	}
	// Deduplicate by ID. The OR condition (architecture_name IN ... OR model_name = ...)
	// can match multiple RuntimeArchitecture rows per RuntimeFramework when a framework
	// declares both supported_archs and supported_models, producing duplicate
	// RuntimeFramework entries. Keep the first occurrence (highest ID, since results
	// are ordered by runtime_framework.id DESC).
	seen := make(map[int64]bool, len(result))
	unique := make([]RuntimeFramework, 0, len(result))
	for _, f := range result {
		if seen[f.ID] {
			continue
		}
		seen[f.ID] = true
		unique = append(unique, f)
	}
	return unique, nil
}

// FindByNameAndComputeType
func (rf *runtimeFrameworksStoreImpl) FindByFrameImageAndComputeType(ctx context.Context, frameImage, computeType string) (*RuntimeFramework, error) {
	var res RuntimeFramework
	_, err := rf.db.Core.NewSelect().Model(&res).Where("compute_type = ?", computeType).Where("frame_image = ?", frameImage).Exec(ctx, &res)
	return &res, err
}

func (rf *runtimeFrameworksStoreImpl) RemoveRuntimeFrameworkAndArch(ctx context.Context, rfId int64) error {
	return rf.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		// First, delete runtime architectures associated with the framework
		_, err := tx.NewDelete().Model(&RuntimeArchitecture{}).Where("runtime_framework_id = ?", rfId).Exec(ctx)
		if err != nil {
			return fmt.Errorf("error happened while removing runtime architecture, %w", err)
		}

		// Then, delete the runtime framework itself
		_, err = tx.NewDelete().Model(&RuntimeFramework{}).Where("id = ?", rfId).Exec(ctx)
		if err != nil {
			return fmt.Errorf("error happened while removing runtime framework, %w", err)
		}

		return nil
	})
}

// FindByFrameName looks a frame up by engine name. It returns every variant of
// the engine so callers can pick by compute type and version.
func (rf *runtimeFrameworksStoreImpl) FindByFrameName(ctx context.Context, name string) ([]RuntimeFramework, error) {
	var result []RuntimeFramework
	_, err := rf.db.Core.NewSelect().Model(&result).Where("frame_name = ?", name).Exec(ctx, &result)
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (rf *runtimeFrameworksStoreImpl) FindByFrameNameAndDriverVersion(ctx context.Context, name, version, driverVersion string) (*RuntimeFramework, error) {
	var result RuntimeFramework
	err := rf.db.Core.NewSelect().
		Model(&result).
		Where("frame_name = ?", name).
		Where("frame_version = ?", version).
		Where("driver_version = ?", driverVersion).
		Order("created_at DESC").
		Limit(1).
		Scan(ctx, &result)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &result, nil
}

// Sort by version to obtain the largest version
func (rf *runtimeFrameworksStoreImpl) FindSpaceLatestVersion(ctx context.Context, name, driverVersion string) (*RuntimeFramework, error) {
	var result RuntimeFramework
	err := rf.db.Core.NewSelect().
		Model(&result).
		Where("frame_name = ?", name).
		Where("driver_version = ?", driverVersion).
		OrderExpr("(string_to_array(frame_version, '.')::int[]) DESC").
		Limit(1).
		Scan(ctx, &result)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &result, nil
}

// FindSpaceLatestCUDAVersions returns the supported CUDA versions for the space latest runtime framework
func (rf *runtimeFrameworksStoreImpl) FindSpaceSupportedCUDAVersions(ctx context.Context, computeType string) ([]RuntimeFramework, error) {
	var latest RuntimeFramework
	err := rf.db.Core.NewSelect().
		Model(&latest).
		Where("frame_name = ?", "space").
		Where("compute_type = ?", computeType).
		OrderExpr("(string_to_array(frame_version, '.')::int[]) DESC").
		Limit(1).
		Scan(ctx)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			slog.WarnContext(ctx, "no space framework found for compute type", "compute_type", computeType)
			return []RuntimeFramework{}, nil
		}
		slog.ErrorContext(ctx, "error happened while getting space latest version", "compute_type", computeType, "err", err)
		return nil, err
	}

	var result []RuntimeFramework
	_, err = rf.db.Core.NewSelect().
		Model(&result).
		Where("frame_name = ?", "space").
		Where("frame_version = ?", latest.FrameVersion).
		Where("compute_type = ?", computeType).
		Exec(ctx, &result)
	if err != nil {
		slog.ErrorContext(ctx, "error happened while getting space supported cuda versions", "compute_type", computeType, "err", err)
		return nil, err
	}
	return result, nil
}
