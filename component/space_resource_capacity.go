package component

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"slices"

	"opencsg.com/csghub-server/builder/deploy"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type capacityCheck func(types.HardWare) (bool, []types.ResourceAvailableStatus)

func actorStatus(reason types.ResourceReasonType) (bool, []types.ResourceAvailableStatus) {
	ok := reason == types.AvailableTypeOK
	return ok, []types.ResourceAvailableStatus{{Available: ok, Reason: reason}}
}
func unavailableActor(types.HardWare) (bool, []types.ResourceAvailableStatus) {
	return actorStatus(types.ActorSubstrateUnavailable)
}

func (c *spaceResourceComponentImpl) nodeCapacity(ctx context.Context, id string) (string, capacityCheck) {
	cluster, err := c.deployer.GetClusterById(ctx, id)
	if err != nil || cluster == nil {
		slog.WarnContext(ctx, "cannot check resource capacity", "cluster_id", id, "error", err)
		return "", nil
	}
	return cluster.Region, func(hw types.HardWare) (bool, []types.ResourceAvailableStatus) {
		ok, list := deploy.CheckResource(cluster, &hw, c.config)
		for i := range list {
			list[i].NodeName = maskNodeName(list[i].NodeName)
		}
		return ok, list
	}
}

func (c *spaceResourceComponentImpl) prepareResource(ctx context.Context, id string, scenarios []string, hw types.HardWare, raw string) (string, error) {
	bad := func(field, msg string) (string, error) {
		return "", errorx.BadRequest(errors.New(msg), errorx.Ctx().Set("field", field))
	}
	if !slices.Contains(scenarios, types.ScenarioNameSubstrateActor) {
		if hw.WorkerPool != nil {
			return bad("worker_pool", "worker_pool requires substrate_actor")
		}
		return raw, nil
	}
	switch {
	case len(scenarios) != 1:
		return bad("scenarios", "substrate_actor must be the only scenario")
	case hw.WorkerPool == nil:
		return bad("worker_pool", "worker_pool is required")
	case hw.Cpu.Type != "":
		return bad("cpu.type", "actor CPU type is determined by the worker pool")
	case len(hw.Cpu.Labels) > 0:
		return bad("cpu.labels", "actor CPU labels are unsupported")
	case hw.EphemeralStorage != "":
		return bad("ephemeral_storage", "actor ephemeral storage is unsupported")
	case hw.Replicas < 0 || hw.Replicas > 1:
		return bad("replicas", "actor replicas must be omitted, zero or one")
	case types.HardwareToMask(hw) != types.HardwareCPU:
		return bad("resources", "actors require CPU-only hardware")
	}
	ref, err := c.resolveActorPool(ctx, id, hw)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if errors.Is(err, errorx.ErrResourceUnavailable) {
			return "", err
		}
		return "", errorx.BadRequest(err, errorx.Ctx().Set("field", "resources"))
	}
	data, err := json.Marshal(struct {
		CPU    types.CPU            `json:"cpu"`
		Memory string               `json:"memory"`
		Pool   *types.WorkerPoolRef `json:"worker_pool"`
	}{hw.Cpu, hw.Memory, &ref})
	return string(data), err
}

// Keep the stored identity for a pool selected by name. Reuse the exact
// stored representation for renames, even while the runner is unavailable.
func (c *spaceResourceComponentImpl) prepareUpdate(ctx context.Context, sr *database.SpaceResource, scenarios []string, hw types.HardWare, raw string) (string, error) {
	if hw.WorkerPool != nil {
		var prev types.HardWare
		if json.Unmarshal([]byte(sr.Resources), &prev) != nil || prev.WorkerPool == nil || prev.WorkerPool.UID == "" {
			return "", errorx.BadRequest(errors.New("missing stored pool identity"), errorx.Ctx().Set("field", "worker_pool.uid").Set("resource_id", sr.ID))
		}
		ref, old := *hw.WorkerPool, prev.WorkerPool
		hw.WorkerPool = &ref
		if ref.Name == old.Name && ref.Namespace == old.Namespace {
			if ref.UID != "" && ref.UID != old.UID {
				return "", errorx.BadRequest(errors.New("worker pool identity changed"), errorx.Ctx().Set("field", "worker_pool.uid").Set("resource_id", sr.ID))
			}
			ref.UID = old.UID
			if reflect.DeepEqual(prev, hw) {
				return sr.Resources, nil
			}
		} else {
			// A round-tripped UID identifies the old pool. Resolve the target by name.
			ref.UID = ""
		}
	}
	return c.prepareResource(ctx, sr.ClusterID, scenarios, hw, raw)
}
