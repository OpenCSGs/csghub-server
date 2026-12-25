package database

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/uptrace/bun"
	"opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/common/types"
)

// ResourceStopRequest carries a captured runtime and its ban record ID (zero for self-closure).
// It is a queue payload, not a database model.
type ResourceStopRequest struct {
	StatusID int64
	Target   types.ResourceStopTarget
}

// IsSelfClosure reports whether this stop request was queued by account self-closure rather than an admin ban.
func (r ResourceStopRequest) IsSelfClosure() bool {
	return r.StatusID == 0 && r.Target.UserUUID != ""
}

// ResourceStopJobClient inserts shutdown work using the caller's SQL transaction.
type ResourceStopJobClient interface {
	InsertResourceStopJobsTx(context.Context, *sql.Tx, []ResourceStopRequest) error
}

// enqueueAccountResourceStops scans only persisted personal resources under the user lock.
func enqueueAccountResourceStops(ctx context.Context, tx bun.Tx, uuid string, statusID int64, jobs ResourceStopJobClient) error {
	linked, controls, err := accountAgentStops(ctx, tx, uuid)
	if err != nil {
		return err
	}
	if err := insertResourceStops(ctx, tx, statusID, controls, jobs); err != nil {
		return err
	}
	// Reused deployments can retain a terminal status until their queued tasks start.
	unfinishedTasks := tx.NewSelect().Model((*DeployTask)(nil)).ColumnExpr("1").
		Where("deploy_task.deploy_id = deploy.id").
		Where("(task_type = ? AND status IN (?)) OR (task_type = ? AND status IN (?))",
			common.TaskTypeBuild, bun.In([]int{common.TaskStatusBuildPending, common.TaskStatusBuildInProgress, common.TaskStatusBuildInQueue}),
			common.TaskTypeDeploy, bun.In([]int{common.TaskStatusDeployPending, common.TaskStatusDeploying, common.TaskStatusDeployStartUp}))
	for cursor := int64(0); ; {
		var rows []Deploy
		err := tx.NewSelect().Model(&rows).Where("user_uuid = ? AND id > ?", uuid, cursor).
			Where("(status NOT IN (?, ?) OR id IN (?) OR EXISTS (?))", common.Stopped, common.Deleted, bun.In(resourceStopDeployIDs(linked)), unfinishedTasks).OrderExpr("id ASC").Limit(200).Scan(ctx)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			break
		}
		targets := make([]types.ResourceStopTarget, 0, len(rows))
		for _, d := range rows {
			target := deploymentStopTarget(d)
			if agent, ok := linked[d.ID]; ok {
				if agent.Kind == "agent" {
					continue // The logical Agent's durable deletion cascade owns this runtime.
				}
				target = *agent
			}
			if target.UserUUID == "" {
				target.UserUUID = uuid
			}

			var tasks []DeployTask
			if err := tx.NewSelect().Model(&tasks).Where("deploy_id = ?", d.ID).OrderExpr("id ASC").Scan(ctx); err != nil {
				return err
			}
			for _, task := range tasks {
				if task.TaskType == 0 {
					target.BuildTaskIDs = append(target.BuildTaskIDs, task.ID)
				}
			}
			targets = append(targets, target)
		}
		if err := insertResourceStops(ctx, tx, statusID, targets, jobs); err != nil {
			return err
		}
		cursor = rows[len(rows)-1].ID
	}
	for cursor := int64(0); ; {
		var rows []ArgoWorkflow
		if err := tx.NewSelect().Model(&rows).WhereAllWithDeleted().Where("user_uuid = ? AND id > ?", uuid, cursor).
			Where("COALESCE(status, '') != 'Succeeded'").OrderExpr("id ASC").Limit(200).Scan(ctx); err != nil {
			return err
		}
		if len(rows) == 0 {
			break
		}
		targets := make([]types.ResourceStopTarget, 0, len(rows))
		for _, wf := range rows {
			targets = append(targets, types.ResourceStopTarget{Kind: "workflow", ResourceID: wf.ID, UserUUID: uuid, ClusterID: wf.ClusterID, Namespace: wf.Namespace, Name: wf.TaskId})
		}
		if err := insertResourceStops(ctx, tx, statusID, targets, jobs); err != nil {
			return err
		}
		cursor = rows[len(rows)-1].ID
	}
	return nil
}

// agentProducerStops groups personal schedules and running executions by logical instance.
func agentProducerStops(ctx context.Context, tx bun.Tx, uuid string) (map[int64]*types.ResourceStopTarget, error) {
	controls := make(map[int64]*types.ResourceStopTarget)
	var schedules []AgentInstanceScheduler
	if err := tx.NewSelect().Model(&schedules).Where("user_uuid = ?", uuid).Scan(ctx); err != nil {
		return nil, err
	}
	for _, scheduler := range schedules {
		target := agentStopControl(controls, scheduler.InstanceID, uuid)
		if scheduler.ScheduleID != "" {
			target.ScheduleIDs = append(target.ScheduleIDs, scheduler.ScheduleID)
		}
	}
	if _, err := tx.NewUpdate().Model((*AgentInstanceScheduler)(nil)).Set("status = ?", types.AgentSchedulerStatusPaused).
		Where("user_uuid = ? AND status = ?", uuid, types.AgentSchedulerStatusActive).Exec(ctx); err != nil {
		return nil, err
	}
	var tasks []AgentInstanceSchedulerTask
	if err := tx.NewSelect().Model(&tasks).Where("user_uuid = ? AND status = ?", uuid, types.AgentSchedulerTaskStatusRunning).Scan(ctx); err != nil {
		return nil, err
	}
	for _, task := range tasks {
		if task.WorkflowID != "" {
			target := agentStopControl(controls, task.InstanceID, uuid)
			target.WorkflowIDs = append(target.WorkflowIDs, task.WorkflowID)
		}
	}
	return controls, nil
}

// agentStopControl returns the producer shutdown payload for one logical Agent.
func agentStopControl(controls map[int64]*types.ResourceStopTarget, id int64, uuid string) *types.ResourceStopTarget {
	if controls[id] == nil {
		controls[id] = &types.ResourceStopTarget{Kind: "agent_control", ResourceID: id, UserUUID: uuid}
	}
	return controls[id]
}

// accountAgentStops attaches producer cancellation to each Agent Sandbox for deletion.
// Owned definitions use the original Agent deletion; consumer allocations retain runtime-only cleanup.
func accountAgentStops(ctx context.Context, tx bun.Tx, uuid string) (map[int64]*types.ResourceStopTarget, []types.ResourceStopTarget, error) {
	controls, err := agentProducerStops(ctx, tx, uuid)
	if err != nil {
		return nil, nil, err
	}
	var owned []AgentInstance
	if err := tx.NewSelect().Model(&owned).Where("user_uuid = ?", uuid).
		Where("kind = 'logical' OR type IN (?)", bun.In([]string{"openclaw", types.AgentTypeCSGClaw.String(), types.AgentTypeCSGClawWorkspace.String()})).Scan(ctx); err != nil {
		return nil, nil, err
	}
	for _, instance := range owned {
		agentStopControl(controls, instance.ID, uuid).Kind = "agent"
	}
	linked := make(map[int64]*types.ResourceStopTarget)
	attached := make(map[int64]bool)
	var allocations []AgentAllocation
	// Lock allocations in ID order before their operations, matching the deletion lifecycle.
	if err := tx.NewSelect().Model(&allocations).Where("COALESCE(billing_owner, runtime_principal) = ?", uuid).
		Where("resource_released_at IS NULL").OrderExpr("id ASC").For("UPDATE").Scan(ctx); err != nil {
		return nil, nil, err
	}
	var standalone []types.ResourceStopTarget
	for _, allocation := range allocations {
		target := agentStopControl(controls, allocation.LogicalInstanceID, uuid)
		if target.Kind != "agent" {
			// Consumer allocations must never delete another user's Agent definition.
			consumer := *target
			consumer.WorkflowIDs = slices.Clone(target.WorkflowIDs)
			consumer.AllocationIDs = []int64{allocation.ID}
			target = &consumer
		}
		operationTypes := []types.AgentAllocationOperationType{
			types.AgentAllocationOperationTypeProvision, types.AgentAllocationOperationTypeRestart, types.AgentAllocationOperationTypeResume,
		}
		var operations []AgentAllocationOperation
		if err := tx.NewSelect().Model(&operations).Where("allocation_id = ? AND status IN (?)", allocation.ID, bun.In(types.AgentAllocationOperationActiveStatuses())).
			Where("operation_type IN (?)", bun.In(operationTypes)).OrderExpr("id ASC").For("UPDATE").Scan(ctx); err != nil {
			return nil, nil, err
		}
		for _, op := range operations {
			if op.WorkflowID != nil {
				target.WorkflowIDs = append(target.WorkflowIDs, *op.WorkflowID)
			}
		}
		// Capture dispatched workflow identities before cancellation; keep existing deletion work intact.
		if err := cancelPendingAllocationOperations(ctx, tx, allocation.ID, operationTypes); err != nil {
			return nil, nil, err
		}
		if target.Kind != "agent" {
			if err := markAllocationReleasing(ctx, tx, &allocation); err != nil {
				return nil, nil, err
			}
		}
		var deployID int64
		if allocation.DeployID != nil {
			deployID = *allocation.DeployID
		}
		deployment, err := findAgentStopDeployment(ctx, tx, uuid, deployID, allocation.ResourceKey)
		if err != nil {
			return nil, nil, err
		}
		if deployment != nil {
			attachAgentStop(linked, *deployment, target)
		} else if target.Kind != "agent" {
			// A runtime with no deploy row (an Agent Substrate actor) is
			// deleted by the runtime ref the allocation accepted. Before its
			// provision completes there is none yet, so the worker looks for
			// an actor row under the allocation's name once the provision
			// workflow is canceled.
			if allocation.RuntimeRef != nil && *allocation.RuntimeRef != "" {
				target.Kind = types.ResourceStopKindAgentSubstrateActor
				target.Name = *allocation.RuntimeRef
			} else {
				target.PendingActorName = allocation.ResourceKey
			}
			standalone = append(standalone, *target)
		}
		attached[allocation.LogicalInstanceID] = true
	}
	if err := attachLegacyAgentStops(ctx, tx, uuid, controls, linked, attached); err != nil {
		return nil, nil, err
	}
	// Keep ordering deterministic without relying on River execution order.
	ids := make([]int64, 0, len(controls))
	for id := range controls {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		target := controls[id]
		if target.Kind == "agent" || (!attached[id] && len(target.ScheduleIDs)+len(target.WorkflowIDs) > 0) {
			standalone = append(standalone, *target)
		}
	}
	return linked, standalone, nil
}

// attachLegacyAgentStops gives legacy runtime cleanup a durable Sandbox job independent of definition deletion.
// A deployment already owned by a logical Agent's deletion cascade must retain that association.
func attachLegacyAgentStops(ctx context.Context, tx bun.Tx, uuid string, controls, linked map[int64]*types.ResourceStopTarget, attached map[int64]bool) error {
	var instances []AgentInstance
	if err := tx.NewSelect().Model(&instances).WhereAllWithDeleted().Where("user_uuid = ? AND kind = 'runtime'", uuid).
		Where("type IN (?)", bun.In([]string{"openclaw", types.AgentTypeCSGClaw.String(), types.AgentTypeCSGClawWorkspace.String()})).Scan(ctx); err != nil {
		return err
	}
	for _, instance := range instances {
		var deployID int64
		if raw, ok := instance.Metadata["deploy_id"]; ok && raw != nil {
			var err error
			deployID, err = strconv.ParseInt(fmt.Sprint(raw), 10, 64)
			if err != nil || deployID <= 0 {
				return fmt.Errorf("invalid Agent %d deployment identity", instance.ID)
			}
		}
		deployment, err := findAgentStopDeployment(ctx, tx, uuid, deployID, instance.ContentID)
		if err != nil {
			return err
		}
		if deployment != nil {
			if target := linked[deployment.ID]; target == nil || target.Kind != "agent" {
				// Keep the original Agent job, but do not let its asynchronous cleanup suppress the Sandbox job.
				control := *agentStopControl(controls, instance.ID, uuid)
				control.Kind = "agent_control"
				attachAgentStop(linked, *deployment, &control)
			}
			attached[instance.ID] = true
		}
	}
	return nil
}

// findAgentStopDeployment resolves persisted IDs first, then the existing name lookup convention.
// Ownership and Sandbox type must match before a personal ban can stop the resource.
func findAgentStopDeployment(ctx context.Context, tx bun.Tx, uuid string, deployID int64, resourceKey string) (*Deploy, error) {
	if deployID == 0 && resourceKey == "" {
		return nil, nil
	}
	deployment := new(Deploy)
	query := tx.NewSelect().Model(deployment)
	if deployID > 0 {
		query = query.Where("id = ?", deployID)
	} else {
		query = query.Where("user_uuid = ? AND (deploy_name = ? OR svc_name = ?)", uuid, resourceKey, resourceKey).
			Where("type IN (?)", bun.In([]int{types.SandboxType, types.SandboxEphemeralType})).OrderExpr("id DESC").Limit(1)
	}
	if err := query.Scan(ctx); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if deployment.UserUUID != uuid || !types.IsSandboxType(deployment.Type) {
		return nil, fmt.Errorf("Agent deployment %d does not belong to the account's Sandboxes", deployment.ID)
	}
	if deployment.Status == common.Stopped || deployment.Status == common.Deleted {
		return nil, nil
	}
	return deployment, nil
}

// deploymentStopTarget captures the identifiers required by the existing stop/delete APIs.
func deploymentStopTarget(d Deploy) types.ResourceStopTarget {
	return types.ResourceStopTarget{Kind: "deploy", ResourceID: d.ID, UserUUID: d.UserUUID, ClusterID: d.ClusterID, Name: d.SvcName, DeployType: d.Type, RuntimeFramework: d.RuntimeFramework, GitPath: d.GitPath, OrderDetailID: d.OrderDetailID}
}

// attachAgentStop merges dependencies when multiple Agent records reference one Sandbox.
func attachAgentStop(linked map[int64]*types.ResourceStopTarget, d Deploy, control *types.ResourceStopTarget) {
	if control.Kind == "agent" {
		workflowID := common.DeploymentWorkflowID(d.Type, d.GitPath, d.ID)
		if !slices.Contains(control.WorkflowIDs, workflowID) {
			control.WorkflowIDs = append(control.WorkflowIDs, workflowID)
		}
		linked[d.ID] = control
		return
	}
	if linked[d.ID] == nil {
		target := deploymentStopTarget(d)
		linked[d.ID] = &target
	}
	target := linked[d.ID]
	for _, id := range control.ScheduleIDs {
		if !slices.Contains(target.ScheduleIDs, id) {
			target.ScheduleIDs = append(target.ScheduleIDs, id)
		}
	}
	for _, id := range control.WorkflowIDs {
		if !slices.Contains(target.WorkflowIDs, id) {
			target.WorkflowIDs = append(target.WorkflowIDs, id)
		}
	}
	for _, id := range control.AllocationIDs {
		if !slices.Contains(target.AllocationIDs, id) {
			target.AllocationIDs = append(target.AllocationIDs, id)
		}
	}
}

// resourceStopDeployIDs identifies captured Agent deployments included in this scan.
func resourceStopDeployIDs(linked map[int64]*types.ResourceStopTarget) []int64 {
	ids := make([]int64, 0, len(linked))
	for id := range linked {
		ids = append(ids, id)
	}
	return ids
}

// insertResourceStops sends bounded batches directly to River in the ban transaction.
func insertResourceStops(ctx context.Context, tx bun.Tx, statusID int64, targets []types.ResourceStopTarget, jobs ResourceStopJobClient) error {
	requests := make([]ResourceStopRequest, 0, len(targets))
	for _, t := range targets {
		requests = append(requests, ResourceStopRequest{StatusID: statusID, Target: t})
	}
	if len(requests) == 0 {
		return nil
	}
	return jobs.InsertResourceStopJobsTx(ctx, tx.Tx, requests)
}

// ResourceStopStore projects successful shutdowns onto existing business records.
type ResourceStopStore struct{ db *DB }

// NewResourceStopStore uses an explicitly supplied database connection.
func NewResourceStopStore(db *DB) *ResourceStopStore { return &ResourceStopStore{db: db} }

// StopOperator attributes self-closure to the user UUID and a ban to the administrator.
// An absent operator falls back to the UUID retained by the status history.
func (s *ResourceStopStore) StopOperator(ctx context.Context, r *ResourceStopRequest) (string, error) {
	if r.IsSelfClosure() {
		return r.Target.UserUUID, nil
	}
	var operator string
	err := s.db.Core.NewSelect().TableExpr("user_status AS status").
		ColumnExpr("COALESCE(NULLIF(operator.username, ''), status.operator_uuid)").
		Join("LEFT JOIN users AS operator ON operator.uuid = status.operator_uuid").
		Where("status.id = ? AND status.user_uuid = ?", r.StatusID, r.Target.UserUUID).Scan(ctx, &operator)
	return operator, err
}

// Complete records a successful stop; admin paths own service state, order bindings and workflow soft deletion.
func (s *ResourceStopStore) Complete(ctx context.Context, r *ResourceStopRequest) error {
	return s.db.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		for _, id := range r.Target.AllocationIDs {
			allocation := &AgentAllocation{ID: id}
			if err := tx.NewSelect().Model(allocation).WherePK().
				Where("COALESCE(billing_owner, runtime_principal) = ?", r.Target.UserUUID).For("UPDATE").Scan(ctx); err != nil {
				return err
			}
			var deployID int64
			if r.Target.Kind == "deploy" {
				deployID = r.Target.ResourceID
			}
			if err := completeAllocationRelease(ctx, tx, allocation, deployID); err != nil {
				return err
			}
		}
		switch r.Target.Kind {
		case "deploy":
			// Existing admin stop paths own deployment state and order bindings.
			if r.Target.UsesAdminStop() {
				break
			}

			if _, err := tx.NewUpdate().Model((*Deploy)(nil)).Set("status = ?", common.Stopped).Set("status_update_at = ?", time.Now()).
				Where("id = ? AND status != ?", r.Target.ResourceID, common.Deleted).Exec(ctx); err != nil {
				return err
			}

			if _, err := tx.NewUpdate().Model((*UserResources)(nil)).Set("deploy_id = 0").Where("user_uid = ? AND order_detail_id = ? AND deploy_id = ?", r.Target.UserUUID, r.Target.OrderDetailID, r.Target.ResourceID).Exec(ctx); err != nil {
				return err
			}

		}
		if len(r.Target.WorkflowIDs) > 0 {
			if _, err := tx.NewUpdate().Model((*AgentInstanceSchedulerTask)(nil)).Set("status = ?", types.AgentSchedulerTaskStatusFailed).
				Set("completed_at = ?", time.Now()).Set("error_message = 'Stopped by administrator'").
				Where("user_uuid = ? AND workflow_id IN (?) AND status = ?", r.Target.UserUUID, bun.In(r.Target.WorkflowIDs), types.AgentSchedulerTaskStatusRunning).Exec(ctx); err != nil {
				return err
			}
		}
		return nil
	})
}
