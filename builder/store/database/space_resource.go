package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type spaceResourceStoreImpl struct {
	db *DB
}

type SpaceResourceStore interface {
	ReserveActorResource(ctx context.Context, profile types.ActorResourceSnapshot) (context.Context, func(bool), error)
	Index(ctx context.Context, filter types.SpaceResourceFilter, per, page int) ([]SpaceResource, int, error)
	Create(ctx context.Context, input SpaceResource) (*SpaceResource, error)
	Update(ctx context.Context, input SpaceResource) (*SpaceResource, error)
	Delete(ctx context.Context, input SpaceResource) error
	FindByID(ctx context.Context, id int64) (*SpaceResource, error)
	FindByName(ctx context.Context, name string) (*SpaceResource, error)
	FindAll(ctx context.Context) ([]SpaceResource, error)
	FindAllResourceTypes(ctx context.Context, clusterId string) ([]string, error)
	FindByHardwareType(ctx context.Context, hardwareType string) ([]SpaceResource, error)
	FindByScenarios(ctx context.Context, scenarioMask int64) ([]SpaceResource, error)
}

func NewSpaceResourceStore() SpaceResourceStore {
	return &spaceResourceStoreImpl{db: defaultDB}
}

func NewSpaceResourceStoreWithDB(db *DB) SpaceResourceStore {
	return &spaceResourceStoreImpl{db: db}
}

type SpaceResource struct {
	ID        int64  `bun:",pk,autoincrement" json:"id"`
	Name      string `bun:",notnull" json:"name"`
	Resources string `bun:",notnull" json:"resources"`
	ClusterID string `bun:",notnull" json:"cluster_id"`
	Scenarios int64  `bun:",notnull,default:0" json:"scenarios"`
	times
}

func (s *spaceResourceStoreImpl) Index(ctx context.Context, filter types.SpaceResourceFilter, per, page int) ([]SpaceResource, int, error) {
	var result []SpaceResource
	query := s.db.Operator.Core.NewSelect().Model(&result)
	if filter.ClusterID != "" {
		query = query.Where("cluster_id = ?", filter.ClusterID)
	}
	if filter.HardwareType != "" {
		query = query.Where("EXISTS (SELECT 1 FROM jsonb_each(resources::jsonb) WHERE value->>'type' = ?)", filter.HardwareType)
	}
	if filter.ResourceType != "" {
		query = query.Where("EXISTS (SELECT 1 FROM jsonb_each(resources::jsonb) WHERE key = ?)", filter.ResourceType)
	}
	query = query.Order("name asc").
		Limit(per).
		Offset((page - 1) * per)
	err := query.Scan(ctx, &result)
	err = errorx.HandleDBError(err, nil)
	if err != nil {
		return nil, 0, err
	}
	total, err := query.Count(ctx)
	err = errorx.HandleDBError(err, nil)
	return result, total, err
}

func (s *spaceResourceStoreImpl) Create(ctx context.Context, input SpaceResource) (*SpaceResource, error) {
	res, err := s.db.Core.NewInsert().Model(&input).Exec(ctx, &input)
	if err := assertAffectedOneRow(res, err); err != nil {
		err = errorx.HandleDBError(err, errorx.Ctx().
			Set("resource_name", "input.Name"))
		return nil, fmt.Errorf("create space resource in tx failed,error:%w", err)
	}

	return &input, nil
}

// Preserve the resource identity for historical usage as well as live actors.
const unusedActorResource = `NOT EXISTS (SELECT 1 FROM agent_substrate_actors WHERE resource_id = ?)
 AND NOT EXISTS (SELECT 1 FROM account_prices WHERE sku_type = ? AND resource_id = ?)
 AND NOT EXISTS (SELECT 1 FROM actor_resource_reservations WHERE resource_id = ? AND expires_at > CURRENT_TIMESTAMP)
 AND NOT EXISTS (SELECT 1 FROM agent_allocation_operations
 WHERE operation_type = ? AND status IN (?) AND payload->>'resource_id' = ?)`

var ErrActorResourceReferenced = errors.New("actor resource is referenced by an actor or price")

// Lock first, then evaluate references in a separate READ COMMITTED statement.
// A writer waiting behind a reservation must observe its committed row.
func withLockedResource(ctx context.Context, db *DB, id int64, fn func(bun.Tx, SpaceResource) error) error {
	return db.Core.RunInTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(ctx context.Context, tx bun.Tx) error {
		var current SpaceResource
		if err := tx.NewSelect().Model(&current).Where("id = ?", id).For("UPDATE").Scan(ctx); err != nil {
			return err
		}
		return fn(tx, current)
	})
}

// ReserveActorResource pins the checked profile for a bounded Runner operation.
// Release only after the actor binding has committed or creation has failed.
func (s *spaceResourceStoreImpl) ReserveActorResource(ctx context.Context, profile types.ActorResourceSnapshot) (context.Context, func(bool), error) {
	binding, cancel := context.WithTimeout(ctx, 10*time.Minute)
	release, err := s.reserveActorResource(binding, profile)
	if err != nil {
		cancel()
		return ctx, nil, err
	}
	return binding, func(recorded bool) {
		cancel()
		if recorded {
			release()
		}
	}, nil
}

func (s *spaceResourceStoreImpl) reserveActorResource(ctx context.Context, profile types.ActorResourceSnapshot) (func(), error) {
	db := s.db
	token := uuid.NewString()
	err := withLockedResource(ctx, db, profile.ID, func(tx bun.Tx, current SpaceResource) error {
		if current.ClusterID != profile.ClusterID || current.Resources != profile.Resources || current.Scenarios != profile.Scenarios || !types.IsExclusiveActorScenario(current.Scenarios) {
			return errorx.BadRequest(errors.New("actor resource changed during placement"), errorx.Ctx().Set("resource_id", profile.ID))
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM actor_resource_reservations WHERE resource_id = ? AND expires_at <= CURRENT_TIMESTAMP", profile.ID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO actor_resource_reservations (token, resource_id, expires_at) VALUES (?, ?, clock_timestamp() + interval '15 minutes')", token, profile.ID)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errorx.ErrResourceNotFound
	}
	if err != nil {
		return nil, err
	}
	return func() {
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, err := db.Core.ExecContext(releaseCtx, "DELETE FROM actor_resource_reservations WHERE token = ?", token); err != nil {
			slog.ErrorContext(releaseCtx, "failed to release actor resource reservation", "resource_id", profile.ID, "error", err)
		}
	}, nil
}

func (s *spaceResourceStoreImpl) writeActorResource(ctx context.Context, input SpaceResource, remove bool) error {
	return withLockedResource(ctx, s.db, input.ID, func(tx bun.Tx, current SpaceResource) error {
		args := []any{input.ID, types.SKUCSGHub, strconv.FormatInt(input.ID, 10), input.ID, types.AgentAllocationOperationTypeRestart, bun.In(types.AgentAllocationOperationActiveStatuses()), strconv.FormatInt(input.ID, 10)}
		var result sql.Result
		var err error
		if remove {
			result, err = tx.NewDelete().Model(&input).WherePK().Where(unusedActorResource, args...).Exec(ctx)
		} else {
			if current.ClusterID != input.ClusterID || current.Scenarios != input.Scenarios {
				return ErrActorResourceReferenced
			}
			q := tx.NewUpdate().Model(&input).WherePK()
			if current.Resources != input.Resources {
				q.Where(unusedActorResource, args...)
			}
			result, err = q.Exec(ctx)
		}
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err == nil && n == 0 {
			return ErrActorResourceReferenced
		}
		return err
	})
}

func (s *spaceResourceStoreImpl) Update(ctx context.Context, input SpaceResource) (*SpaceResource, error) {
	if types.ContainsActorScenario(input.Scenarios) {
		return &input, s.writeActorResource(ctx, input, false)
	}
	_, err := s.db.Core.NewUpdate().Model(&input).WherePK().Exec(ctx)
	return &input, err
}

func (s *spaceResourceStoreImpl) Delete(ctx context.Context, input SpaceResource) error {
	if types.ContainsActorScenario(input.Scenarios) {
		return s.writeActorResource(ctx, input, true)
	}
	_, err := s.db.Core.NewDelete().Model(&input).WherePK().Exec(ctx)
	return err
}

func (s *spaceResourceStoreImpl) FindByID(ctx context.Context, id int64) (*SpaceResource, error) {
	var res SpaceResource
	res.ID = id
	_, err := s.db.Core.NewSelect().Model(&res).WherePK().Exec(ctx, &res)

	return &res, err
}

func (s *spaceResourceStoreImpl) FindByName(ctx context.Context, name string) (*SpaceResource, error) {
	var res SpaceResource
	err := s.db.Core.NewSelect().Model(&res).Where("name = ?", name).Scan(ctx)

	return &res, err
}

func (s *spaceResourceStoreImpl) FindAll(ctx context.Context) ([]SpaceResource, error) {
	var result []SpaceResource
	_, err := s.db.Operator.Core.NewSelect().Model(&result).Exec(ctx, &result)
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *spaceResourceStoreImpl) FindAllResourceTypes(ctx context.Context, clusterId string) ([]string, error) {
	typeSet := make(map[string]bool)
	var hardWareTypes []string
	filter := types.SpaceResourceFilter{ClusterID: clusterId}
	// Use pagination to query resources
	page := 1
	per := 100 // Set a reasonable page size

	for {
		// Get resources for current page
		resources, _, err := s.Index(ctx, filter, per, page)
		if err != nil {
			return nil, err
		}

		// If no resources returned, we've reached the end
		if len(resources) == 0 {
			break
		}

		// Process each resource
		for _, resource := range resources {
			var hw types.HardWare
			if err := json.Unmarshal([]byte(resource.Resources), &hw); err != nil {
				continue
			}

			// Extract type from each processor and CPU
			processors := []types.Processor{
				hw.Gpu,
				hw.Npu,
				hw.Gcu,
				hw.Mlu,
				hw.Dcu,
				hw.GPGpu,
			}

			for _, p := range processors {
				if p.Type != "" && !typeSet[p.Type] {
					typeSet[p.Type] = true
					hardWareTypes = append(hardWareTypes, p.Type)
				}
			}

			if hw.Cpu.Type != "" && !typeSet[hw.Cpu.Type] {
				typeSet[hw.Cpu.Type] = true
				hardWareTypes = append(hardWareTypes, hw.Cpu.Type)
			}
		}

		// Move to next page
		page++
	}

	return hardWareTypes, nil
}

func (s *spaceResourceStoreImpl) FindByHardwareType(ctx context.Context, hardwareType string) ([]SpaceResource, error) {
	var result []SpaceResource
	err := s.db.Operator.Core.NewSelect().Model(&result).
		Where("EXISTS (SELECT 1 FROM jsonb_each(resources::jsonb) WHERE value->>'type' = ?)", hardwareType).
		Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return result, nil
}

// FindByScenarios returns intersecting masks. Kubernetes placement must exclude actor scenarios.
func (s *spaceResourceStoreImpl) FindByScenarios(ctx context.Context, scenarioMask int64) ([]SpaceResource, error) {
	var result []SpaceResource
	err := s.db.Operator.Core.NewSelect().Model(&result).
		Where("scenarios & ? <> 0", scenarioMask).
		Scan(ctx)
	if err != nil {
		return nil, errorx.HandleDBError(err, nil)
	}
	return result, nil
}
