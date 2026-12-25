package component

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"

	"opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

func maskNodeName(nodeName string) string {
	if len(nodeName) <= 5 {
		return "*****"
	}
	return nodeName[:1] + "***" + nodeName[len(nodeName)-3:]
}

type SpaceResourceComponent interface {
	Index(ctx context.Context, req *types.SpaceResourceIndexReq) ([]types.SpaceResource, int, error)
	Update(ctx context.Context, req *types.UpdateSpaceResourceReq) (*types.SpaceResource, error)
	Create(ctx context.Context, req *types.CreateSpaceResourceReq) (*types.SpaceResource, error)
	Delete(ctx context.Context, id int64) error
	ListHardwareTypes(ctx context.Context, clusterId string) ([]string, error)
	ListAll(ctx context.Context) ([]types.SpaceResource, error)
	// ListScenarios returns every known deploy/workflow scenario with its code
	// (bit position, passed as deploy_type to Index), name and display name, read
	// from the space_resource_scenario_constraints table. Lets callers discover
	// scenario codes dynamically instead of hardcoding them.
	ListScenarios(ctx context.Context) ([]types.ScenarioInfo, error)
	// UpdateScenarioConstraint updates the RequiredHardware, ExcludeHardware and
	// MaxReplica fields of a scenario constraint by ID.
	UpdateScenarioConstraint(ctx context.Context, req *types.UpdateScenarioConstraintReq) (*types.ScenarioInfo, error)
}

// validateResources checks that the Resources string is non-empty and valid
// JSON that can be unmarshalled into a HardWare struct.
func validateResources(resources string) error {
	if strings.TrimSpace(resources) == "" {
		return errorx.BadRequest(errors.New("resources is empty"), errorx.Ctx().Set("field", "resources"))
	}
	var hw types.HardWare
	if err := json.Unmarshal([]byte(resources), &hw); err != nil {
		return errorx.BadRequest(err, errorx.Ctx().Set("field", "resources"))
	}
	if (hw.WorkerPool == nil && len(strings.TrimSpace(hw.Cpu.Type)) < 1) ||
		len(strings.TrimSpace(hw.Cpu.Num)) < 1 ||
		len(strings.TrimSpace(hw.Memory)) < 1 {
		return errorx.BadRequest(errors.New("cpu resource is required"), errorx.Ctx().Set("field", "resources"))
	}
	return nil
}

func sanitizeScenarios(scenarios []string) []string {
	if scenarios == nil {
		return []string{}
	}
	seen := make(map[string]bool)
	result := make([]string, 0, len(scenarios))
	for _, s := range scenarios {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		result = append(result, s)
	}
	return result
}

func (c *spaceResourceComponentImpl) Index(ctx context.Context, req *types.SpaceResourceIndexReq) ([]types.SpaceResource, int, error) {
	var result []types.SpaceResource
	var total int
	// req.DeployType is a scenario code (bit position): 0-7 deploy scenarios,
	// 32-39 workflow scenarios (see space_resource_scenario_constraints table).
	// scenarioMask is used to filter resources by their scenarios bitmask (a
	// resource is included only if it supports the requested scenario). A zero
	// scenarioMask means the caller did not pass a known scenario code, so no
	// scenario filtering is applied.
	// FindByCode resolves the code into the scenario row in one query: the row
	// carries both the scenario name (for the bitmask) and the constraint
	// (required_hardware / max_replica) that drives the filtering below. A nil
	// row means the code is not a known scenario => no scenario filtering and no
	// constraint (replaces the previously hardcoded deployAvailable / replica
	// checks).
	scenarioRow, err := c.scenarioConstraintStore.FindByCode(ctx, req.DeployType)
	if err != nil {
		slog.ErrorContext(ctx, "failed to load scenario by code",
			slog.Int("code", req.DeployType), slog.Any("error", err))
		return nil, 0, fmt.Errorf("load scenario by code failed: %w", err)
	}
	if req.DeployType == types.SubstrateActorType && (scenarioRow == nil || scenarioRow.Scenario != types.ScenarioNameSubstrateActor) {
		return []types.SpaceResource{}, 0, nil
	}
	var scenarioMask int64
	var constraint *database.ScenarioConstraint
	if scenarioRow != nil {
		scenarioMask = int64(1) << uint(scenarioRow.Code)
		constraint = scenarioRow
	}
	// Load the full scenario catalog once so the per-resource mask<->name
	// conversion below stays in memory instead of hitting the DB per resource.
	catalog, err := c.scenarioConstraintStore.FindAllOrdered(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "failed to load scenario catalog", slog.Any("error", err))
		return nil, 0, fmt.Errorf("load scenario catalog failed: %w", err)
	}
	for _, clusterID := range req.ClusterIDs {
		var singleClusterResult []types.SpaceResource
		dbReq := types.SpaceResourceFilter{
			ClusterID:    clusterID,
			HardwareType: req.HardwareType,
			ResourceType: req.ResourceType,
		}
		databaseSpaceResources, _, err := c.spaceResourceStore.Index(ctx, dbReq, math.MaxInt, 1)
		if err != nil {
			slog.ErrorContext(ctx, "failed to index space resource", slog.String("clusterID", clusterID), slog.Any("error", err))
			continue
		}

		var nodeCheck, actorCheck capacityCheck
		var nodeRegion, actorRegion string

		if req.DeployType != types.SubstrateActorType {
			nodeRegion, nodeCheck = c.nodeCapacity(ctx, clusterID)
		}
		for _, r := range databaseSpaceResources {
			actor := types.IsExclusiveActorScenario(r.Scenarios)
			if scenarioMask != 0 && (actor != (req.DeployType == types.SubstrateActorType) || r.Scenarios&scenarioMask == 0) {
				continue
			}
			var hardware types.HardWare
			if err := json.Unmarshal([]byte(r.Resources), &hardware); err != nil {
				slog.WarnContext(ctx, "skipping invalid resource", "resource_id", r.ID, "error", err)
				continue
			}
			if !constraint.Satisfies(hardware) {
				continue
			}
			var check capacityCheck
			var region string
			if actor {
				if actorCheck == nil {
					actorRegion, actorCheck = c.actorCapacity(ctx, clusterID)
				}
				region, check = actorRegion, actorCheck
			} else {
				region, check = nodeRegion, nodeCheck
			}
			if check == nil {
				continue
			}
			isAvailable, availableStatusList := check(hardware)
			resourceType := common.ResourceType(hardware)
			scenarios := maskToScenarioNames(catalog, r.Scenarios)
			singleClusterResult = append(singleClusterResult, types.SpaceResource{
				ID:                  r.ID,
				ClusterID:           r.ClusterID,
				ClusterRegion:       region,
				Name:                r.Name,
				Resources:           r.Resources,
				IsAvailable:         isAvailable,
				Type:                resourceType,
				Scenarios:           scenarios,
				AvailableStatusList: availableStatusList,
				HardwareModel:       c.getHardwareModel(hardware),
			})
		}

		err = c.updatePriceInfo(req, singleClusterResult)
		if err != nil {
			slog.ErrorContext(ctx, "failed to update space resource price info", slog.String("clusterID", clusterID), slog.Any("error", err))
			return nil, 0, err
		}

		// Filter by IsAvailable AFTER updatePriceInfo, because updatePriceInfo
		// may change IsAvailable (e.g. marking resources without price as
		// unavailable). Filtering before updatePriceInfo would pass resources
		// that later become unavailable, or miss resources that are
		// unavailable due to price but pass the cluster resource check.
		for i := range singleClusterResult {
			if req.IsAvailable != nil && *req.IsAvailable != singleClusterResult[i].IsAvailable {
				continue
			}
			result = append(result, singleClusterResult[i])
		}
	}
	total = len(result)
	return result, total, nil
}

func (c *spaceResourceComponentImpl) getHardwareModel(hardware types.HardWare) types.HardwareModel {
	// Determine the XPU processor (first non-empty Num field), same order as
	// common.ResourceType / types.GetResXPUMode.
	var xpuProc *types.Processor
	switch {
	case strings.TrimSpace(hardware.Gpu.Num) != "":
		xpuProc = &hardware.Gpu
	case strings.TrimSpace(hardware.Npu.Num) != "":
		xpuProc = &hardware.Npu
	case strings.TrimSpace(hardware.Gcu.Num) != "":
		xpuProc = &hardware.Gcu
	case strings.TrimSpace(hardware.Mlu.Num) != "":
		xpuProc = &hardware.Mlu
	case strings.TrimSpace(hardware.Dcu.Num) != "":
		xpuProc = &hardware.Dcu
	case strings.TrimSpace(hardware.GPGpu.Num) != "":
		xpuProc = &hardware.GPGpu
	case strings.TrimSpace(hardware.Tpu.Num) != "":
		xpuProc = &hardware.Tpu
	}

	// No XPU configured → pure CPU.
	if xpuProc == nil {
		return types.HardwareModelCPU
	}

	// VXPU: virtual XPU has a ResourceMemName (e.g. volcano.sh/vgpu-memory).
	if len(strings.TrimSpace(xpuProc.ResourceMemName)) > 0 {
		return types.HardwareModelVXPU
	}

	// MIG: resource name starts with nvidia.com/mig- prefix.
	if strings.HasPrefix(xpuProc.ResourceName, common.MIGResourcePrefix) {
		return types.HardwareModelMIG
	}

	// Any other physical XPU.
	return types.HardwareModelXPU
}

func (c *spaceResourceComponentImpl) Update(ctx context.Context, req *types.UpdateSpaceResourceReq) (*types.SpaceResource, error) {
	if err := validateResources(req.Resources); err != nil {
		return nil, err
	}
	sr, err := c.spaceResourceStore.FindByID(ctx, req.ID)
	if err != nil {
		return nil, resourceWriteError(err)
	}
	sr.Name = req.Name
	oldActor := types.IsExclusiveActorScenario(sr.Scenarios)

	// Determine the scenarios that will be in effect after this update:
	//   - req.Scenarios != nil: the caller is setting a new scenario list.
	//   - req.Scenarios == nil: keep the existing DB scenarios (but the hardware
	//     may have changed via req.Resources, so we still must validate the
	//     existing scenarios against the new hardware — otherwise a resource
	//     tagged "sandbox" (excludes accelerators) could be silently turned
	//     into an inconsistent GPU+sandbox state by a Resources-only update).
	catalog, err := c.scenarioConstraintStore.FindAllOrdered(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "failed to load scenario catalog", slog.Any("error", err))
		return nil, fmt.Errorf("load scenario catalog failed: %w", err)
	}
	var effectiveScenarios []string
	if req.Scenarios != nil {
		effectiveScenarios = sanitizeScenarios(req.Scenarios)
	} else {
		effectiveScenarios = maskToScenarioNames(catalog, sr.Scenarios)
	}
	// Parse the (possibly updated) Resources so the check reflects the hardware
	// being saved, not the old one.
	var hardware types.HardWare
	if err := json.Unmarshal([]byte(req.Resources), &hardware); err != nil {
		return nil, errorx.BadRequest(err, errorx.Ctx().Set("field", "resources"))
	}
	// Reject if any in-effect scenario's hardware/replica constraints are not
	// satisfied by the new hardware (server-side enforcement of the frontend
	// grey-out rule, covering both "new scenarios" and "kept scenarios" cases).
	if err := validateScenariosAgainstHardware(catalog, effectiveScenarios, hardware); err != nil {
		return nil, err
	}
	if req.Scenarios != nil {
		mask, err := scenarioNamesToMask(catalog, effectiveScenarios)
		if err != nil {
			return nil, err
		}
		sr.Scenarios = mask
	}

	if types.IsExclusiveActorScenario(sr.Scenarios) != (hardware.WorkerPool != nil) || oldActor != (hardware.WorkerPool != nil) {
		return nil, errorx.BadRequest(errors.New("cannot change resource mode"), errorx.Ctx().Set("field", "scenarios").Set("resource_id", sr.ID))
	}
	sr.Resources, err = c.prepareUpdate(ctx, sr, effectiveScenarios, hardware, req.Resources)
	if err != nil {
		return nil, err
	}
	sr, err = c.spaceResourceStore.Update(ctx, *sr)
	if err != nil {
		return nil, resourceWriteError(err)
	}

	scenarios := maskToScenarioNames(catalog, sr.Scenarios)
	result := &types.SpaceResource{
		ID:        sr.ID,
		Name:      sr.Name,
		Resources: sr.Resources,
		Scenarios: scenarios,
	}

	return result, nil
}

func (c *spaceResourceComponentImpl) Create(ctx context.Context, req *types.CreateSpaceResourceReq) (*types.SpaceResource, error) {
	if err := validateResources(req.Resources); err != nil {
		return nil, err
	}
	var hardware types.HardWare
	if err := json.Unmarshal([]byte(req.Resources), &hardware); err != nil {
		return nil, errorx.BadRequest(err, errorx.Ctx().Set("field", "resources"))
	}
	catalog, err := c.scenarioConstraintStore.FindAllOrdered(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "failed to load scenario catalog", slog.Any("error", err))
		return nil, fmt.Errorf("load scenario catalog failed: %w", err)
	}
	scenarios := sanitizeScenarios(req.Scenarios)
	// Reject scenarios whose hardware/replica constraints the resource does not
	// satisfy (server-side enforcement of the frontend grey-out rule).
	if err := validateScenariosAgainstHardware(catalog, scenarios, hardware); err != nil {
		return nil, err
	}
	sr := database.SpaceResource{
		Name:      req.Name,
		Resources: req.Resources,
		ClusterID: req.ClusterID,
	}
	mask, err := scenarioNamesToMask(catalog, scenarios)
	if err != nil {
		return nil, err
	}
	sr.Scenarios = mask
	sr.Resources, err = c.prepareResource(ctx, sr.ClusterID, scenarios, hardware, req.Resources)
	if err != nil {
		return nil, err
	}
	res, err := c.spaceResourceStore.Create(ctx, sr)
	if err != nil {
		slog.Error("error creating space resource", slog.Any("error", err))
		return nil, err
	}

	scenariosResult := maskToScenarioNames(catalog, res.Scenarios)
	result := &types.SpaceResource{
		ID:        res.ID,
		Name:      res.Name,
		Resources: res.Resources,
		Scenarios: scenariosResult,
	}

	return result, nil
}

func (c *spaceResourceComponentImpl) Delete(ctx context.Context, id int64) error {
	sr, err := c.spaceResourceStore.FindByID(ctx, id)
	if err != nil {
		return resourceWriteError(err)
	}

	err = c.spaceResourceStore.Delete(ctx, *sr)
	if err != nil {
		return resourceWriteError(err)
	}

	// Off-line the corresponding price info
	delReq := types.AcctPriceOffLineReq{
		SkuType:    types.SKUCSGHub,
		ResourceID: strconv.FormatInt(id, 10),
	}
	_, err = c.accountComponent.OffLinePrice(ctx, delReq)
	if err != nil {
		slog.WarnContext(ctx, "off-line price failed for delete space resource",
			slog.Any("err", err), slog.Any("spaceResource", sr), slog.Any("delReq", delReq))
	}

	return nil
}

func (c *spaceResourceComponentImpl) ListHardwareTypes(ctx context.Context, clusterId string) ([]string, error) {
	types, err := c.spaceResourceStore.FindAllResourceTypes(ctx, clusterId)
	if err != nil {
		slog.Error("error listing hardware types", slog.Any("error", err))
		return nil, err
	}
	return types, nil
}

func (c *spaceResourceComponentImpl) ListAll(ctx context.Context) ([]types.SpaceResource, error) {
	dbResources, err := c.spaceResourceStore.FindAll(ctx)
	if err != nil {
		slog.Error("error listing all space resources", slog.Any("error", err))
		return nil, err
	}

	catalog, err := c.scenarioConstraintStore.FindAllOrdered(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "failed to load scenario catalog", slog.Any("error", err))
		return nil, fmt.Errorf("load scenario catalog failed: %w", err)
	}

	result := make([]types.SpaceResource, 0, len(dbResources))
	for _, r := range dbResources {
		scenarios := maskToScenarioNames(catalog, r.Scenarios)
		result = append(result, types.SpaceResource{
			ID:        r.ID,
			Name:      r.Name,
			ClusterID: r.ClusterID,
			Resources: r.Resources,
			Scenarios: scenarios,
		})
	}

	return result, nil
}

// ListScenarios returns every known scenario (deploy + workflow) with its code
// (bit position), name and display name, read from the
// space_resource_scenario_constraints table ordered by code.
func (c *spaceResourceComponentImpl) ListScenarios(ctx context.Context) ([]types.ScenarioInfo, error) {
	rows, err := c.scenarioConstraintStore.FindAllOrdered(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "failed to load scenario catalog", slog.Any("error", err))
		return nil, fmt.Errorf("load scenario catalog failed: %w", err)
	}
	result := make([]types.ScenarioInfo, 0, len(rows))
	for _, r := range rows {
		result = append(result, types.ScenarioInfo{
			ID:               r.ID,
			Code:             r.Code,
			Name:             r.Scenario,
			I18nKey:          r.I18nKey,
			Category:         types.ScenarioCategory(r.Category),
			RequiredHardware: r.RequiredHardware,
			ExcludeHardware:  r.ExcludeHardware,
			MaxReplica:       r.MaxReplica,
		})
	}
	return result, nil
}

func (c *spaceResourceComponentImpl) UpdateScenarioConstraint(ctx context.Context, req *types.UpdateScenarioConstraintReq) (*types.ScenarioInfo, error) {
	existing, err := c.scenarioConstraintStore.FindByID(ctx, req.ID)
	if err != nil {
		return nil, fmt.Errorf("find scenario constraint failed: %w", err)
	}
	if existing == nil {
		return nil, errorx.ErrNotFound
	}

	if req.RequiredHardware != nil {
		existing.RequiredHardware = *req.RequiredHardware
	}
	if req.ExcludeHardware != nil {
		existing.ExcludeHardware = *req.ExcludeHardware
	}
	if req.MaxReplica != nil {
		existing.MaxReplica = *req.MaxReplica
	}
	updated, err := c.scenarioConstraintStore.Update(ctx, *existing)
	if err != nil {
		return nil, fmt.Errorf("update scenario constraint failed: %w", err)
	}
	result := &types.ScenarioInfo{
		ID:               updated.ID,
		Code:             updated.Code,
		Name:             updated.Scenario,
		I18nKey:          updated.I18nKey,
		Category:         types.ScenarioCategory(updated.Category),
		RequiredHardware: updated.RequiredHardware,
		ExcludeHardware:  updated.ExcludeHardware,
		MaxReplica:       updated.MaxReplica,
	}
	return result, nil
}

// maskToScenarioNames converts a scenarios bitmask into a list of scenario names
// using the in-memory catalog (loaded once via FindAllOrdered). A mask of -1
// (all bits set) returns every known scenario name. Unknown set bits are
// skipped. A zero mask returns an empty (non-nil) slice.
func maskToScenarioNames(catalog []database.ScenarioConstraint, mask int64) []string {
	if mask == int64(types.ScenarioAll) {
		result := make([]string, 0, len(catalog))
		for _, s := range catalog {
			if s.Scenario != types.ScenarioNameSubstrateActor {
				result = append(result, s.Scenario)
			}
		}
		return result
	}
	result := make([]string, 0, len(catalog))
	for _, s := range catalog {
		if mask&(int64(1)<<uint(s.Code)) != 0 {
			result = append(result, s.Scenario)
		}
	}
	return result
}

// scenarioNamesToMask converts a list of scenario names into a bitmask using the
// in-memory catalog (loaded once via FindAllOrdered). Every requested name must
// exist in the catalog; any unknown name (stale caller, typo, or a scenario not
// yet present in the DB) returns a BadRequest error so the request is rejected
// instead of silently storing 0 (which would make the resource vanish from all
// scenario-filtered queries). An empty list yields 0 (supports nothing) and is
// allowed — it means the caller explicitly bound no scenarios.
func scenarioNamesToMask(catalog []database.ScenarioConstraint, scenarios []string) (int64, error) {
	known := make(map[string]int, len(catalog))
	for _, s := range catalog {
		known[s.Scenario] = s.Code
	}
	var mask int64
	for _, name := range scenarios {
		code, ok := known[name]
		if !ok {
			return 0, errorx.BadRequest(fmt.Errorf("unknown scenario name %q", name), errorx.Ctx().Set("field", "scenarios").Set("scenario", name))
		}
		mask |= int64(1) << uint(code)
	}
	return mask, nil
}

// validateScenariosAgainstHardware checks that every selected scenario's
// hardware/replica constraints are satisfied by the resource's hardware spec.
// This is the server-side enforcement of the same rule the frontend greys out
// (so a caller that bypasses the UI is still rejected). A scenario failing its
// required_hardware / exclude_hardware / max_replica returns a BadRequest naming
// the offending scenario. Uses the shared HardwareSatisfiesConstraint /
// ReplicaSatisfiesConstraint so the rule stays identical to the Index query.
//
// `scenarios` is the list of scenario machine names the caller wants to bind;
// `catalog` is the full scenario catalog (loaded once via FindAllOrdered).
func validateScenariosAgainstHardware(catalog []database.ScenarioConstraint, scenarios []string, hardware types.HardWare) error {
	byName := make(map[string]*database.ScenarioConstraint, len(catalog))
	for i := range catalog {
		byName[catalog[i].Scenario] = &catalog[i]
	}
	for _, name := range scenarios {
		c, ok := byName[name]
		if !ok {
			// unknown names are reported by scenarioNamesToMask; skip here to
			// avoid a duplicate, less-specific error.
			continue
		}
		if !types.HardwareSatisfiesConstraint(c.RequiredHardware, c.ExcludeHardware, hardware) {
			return errorx.BadRequest(fmt.Errorf("scenario %q is not compatible with the resource hardware", name), errorx.Ctx().Set("field", "scenarios").Set("scenario", name))
		}
		if !types.ReplicaSatisfiesConstraint(c.MaxReplica, hardware.Replicas) {
			return errorx.BadRequest(fmt.Errorf("scenario %q exceeds max_replica (%d) with replicas %d", name, c.MaxReplica, hardware.Replicas), errorx.Ctx().Set("field", "scenarios").Set("scenario", name))
		}
	}
	return nil
}

func resourceWriteError(err error) error {
	switch {
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, errorx.ErrDatabaseNoRows):
		return errorx.ErrResourceNotFound
	case errors.Is(err, database.ErrActorResourceReferenced):
		return errorx.BadRequest(err, nil)
	default:
		return err
	}
}

// Explicit Kubernetes lookups must enforce the same runtime boundary as the picker.
// Preserve each caller's existing handling of lookup failures.
func lookupKubernetesResource(ctx context.Context, store database.SpaceResourceStore, id int64) (*database.SpaceResource, error) {
	r, err := store.FindByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, errorx.ErrResourceNotFound
	}
	if err := types.ValidateKubernetesResource(r.ID, r.Scenarios); err != nil {
		return nil, err
	}
	return r, nil
}
