package component

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"strconv"
	"strings"

	"opencsg.com/csghub-server/builder/deploy"
	deploycommon "opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/prometheus"
	"opencsg.com/csghub-server/builder/rebac"
	rebacfactory "opencsg.com/csghub-server/builder/rebac/factory"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/common/utils/common"
	rtypes "opencsg.com/csghub-server/runner/types"
)

type MonitorComponent interface {
	CPUUsage(ctx context.Context, req *types.MonitorReq) (*types.MonitorCPUResp, error)
	MemoryUsage(ctx context.Context, req *types.MonitorReq) (*types.MonitorMemoryResp, error)
	RequestCount(ctx context.Context, req *types.MonitorReq) (*types.MonitorRequestCountResp, error)
	RequestLatency(ctx context.Context, req *types.MonitorReq) (*types.MonitorRequestLatencyResp, error)
}

type monitorComponentImpl struct {
	client          prometheus.PrometheusClient
	userSvcClient   rpc.UserSvcClient
	deployTaskStore database.DeployTaskStore
	repoStore       database.RepoStore
	workflowStore   database.ArgoWorkFlowStore
	k8sNameSpace    string
	deployer        deploy.Deployer
	rebac           rebac.Authorizer
	instanceShare   InstanceShareComponent
	metrics         metricNames
}

type metricNames struct {
	cpuUsage       string
	cpuLimit       string
	memoryUsage    string
	requestCount   string
	requestLatency string
	metricKeys     []string
}

func NewMonitorComponent(cfg *config.Config) (MonitorComponent, error) {
	client := prometheus.NewPrometheusClient(cfg)
	usc := rpc.NewUserSvcHttpClient(fmt.Sprintf("%s:%d", cfg.User.Host, cfg.User.Port),
		rpc.AuthWithApiKey(cfg.APIToken))
	authorizer, err := rebacfactory.NewAuthorizer()
	if err != nil {
		return nil, fmt.Errorf("failed to create ReBAC authorizer: %w", err)
	}
	instanceShare, err := NewInstanceShareComponent(cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to create instance share component: %w", err)
	}
	return &monitorComponentImpl{
		k8sNameSpace:    cfg.Cluster.SpaceNamespace,
		client:          client,
		userSvcClient:   usc,
		deployTaskStore: database.NewDeployTaskStore(),
		repoStore:       database.NewRepoStore(),
		workflowStore:   database.NewArgoWorkFlowStore(),
		deployer:        deploy.NewDeployer(),
		rebac:           authorizer,
		instanceShare:   instanceShare,
		metrics: metricNames{
			cpuUsage:       cfg.Prometheus.CPUUsageMetric,
			cpuLimit:       cfg.Prometheus.CPULimitMetric,
			memoryUsage:    cfg.Prometheus.MemoryUsageMetric,
			requestCount:   cfg.Prometheus.RequestCountMetric,
			requestLatency: cfg.Prometheus.RequestLatencyMetric,
			metricKeys:     cfg.Prometheus.MetricKeys,
		},
	}, nil
}

func (m *monitorComponentImpl) CPUUsage(ctx context.Context, req *types.MonitorReq) (*types.MonitorCPUResp, error) {
	access, err, namespace, container := m.hasPermission(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to check user %s permission, error: %w", req.CurrentUser, err)
	}
	if !access {
		return nil, fmt.Errorf("user %s has no permission to access cpu usage: %w", req.CurrentUser, errorx.ErrForbidden)
	}
	query := fmt.Sprintf("avg_over_time(rate(%s{pod='%s',namespace='%s',container='%s'}[1m])[%s:])[%s:%s]",
		m.metrics.cpuUsage, req.Instance, namespace, container, req.LastDuration, req.LastDuration, req.TimeRange)
	slog.InfoContext(ctx, "cpu-usage", slog.Any("query", query),
		slog.Any("metricKeys", m.metrics.metricKeys), slog.Any("len", len(m.metrics.metricKeys)))

	promeResp, err := m.client.SerialData(url.QueryEscape(query), "")
	if err != nil {
		return nil, fmt.Errorf("failed to get cpu usage error: %w", err)
	}
	slog.Debug("get cpu usage", slog.Any("promeResp", promeResp))
	resp := types.MonitorCPUResp{}
	if len(promeResp.Data.Result) < 1 {
		return &resp, nil
	}
	pResult := promeResp.Data.Result[0]
	resp.ResultType = promeResp.Data.ResultType
	rdata := types.MonitorData{}
	rdata.Metric = m.getMetrics(pResult.Metric)

	limit, err := m.CPULimit(ctx, req, namespace)
	if err != nil {
		slog.Warn("failed to get cpu limit", slog.Any("err", err))
	}
	if !usableCPULimit(limit) {
		// no usable limit: avoid dividing by zero (+Inf/NaN)
		limit = 1
	}

	for _, values := range pResult.Values {
		valArray, err := convertToArrayFloat64(values)
		if err != nil {
			slog.Warn("failed to convert cpu values to float array", slog.Any("values", values),
				slog.Any("err", err), slog.Any("req", req))
			continue
		}
		val := math.Min(float64((int64((valArray[1]/limit)*10000))/100), 100)
		// percent val%
		rdata.Values = append(rdata.Values, types.MonitorValue{
			Timestamp: int64(valArray[0]),
			Value:     val,
		})
	}
	resp.Result = append(resp.Result, rdata)
	return &resp, nil
}

func (m *monitorComponentImpl) CPULimit(ctx context.Context, req *types.MonitorReq, namespace string) (float64, error) {
	query := fmt.Sprintf("%s{pod='%s',namespace='%s',resource='cpu'}", m.metrics.cpuLimit, req.Instance, namespace)
	slog.InfoContext(ctx, "cpu-limit", slog.Any("query", query))

	promeResp, err := m.client.SerialData(url.QueryEscape(query), "")
	if err != nil {
		return 0, fmt.Errorf("failed to get cpu limit error: %w", err)
	}
	slog.Debug("get cpu limit", slog.Any("promeResp", promeResp))
	if len(promeResp.Data.Result) < 1 {
		return 0, fmt.Errorf("failed to get cpu limit, no result found")
	}
	pResult := promeResp.Data.Result[0]
	if len(pResult.Value) < 2 {
		return 0, fmt.Errorf("failed to get cpu limit, no value found")
	}
	valueArray := pResult.Value
	v, err := convertToFloat64(valueArray[1])
	if err != nil {
		return 0, fmt.Errorf("failed to convert cpu limit value %v to float64, error: %w", valueArray[1], err)
	}
	if !usableCPULimit(v) {
		return 1, fmt.Errorf("failed to get cpu limit, value %v is not a usable positive number", v)
	}
	return v, nil
}

// usableCPULimit reports whether v can be the denominator of the usage percent
// computation. NaN and the infinities parse out of Prometheus string values but
// poison it: NaN comparisons are all false and +Inf flattens finite usage to 0.
func usableCPULimit(v float64) bool {
	return v > 0 && !math.IsNaN(v) && !math.IsInf(v, 0)
}

func (m *monitorComponentImpl) MemoryUsage(ctx context.Context, req *types.MonitorReq) (*types.MonitorMemoryResp, error) {
	access, err, namespace, container := m.hasPermission(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to check user %s permission, error: %w", req.CurrentUser, err)
	}
	if !access {
		return nil, fmt.Errorf("user %s has no permission to access memory usage: %w", req.CurrentUser, errorx.ErrForbidden)
	}

	query := fmt.Sprintf("avg_over_time(%s{pod='%s',namespace='%s',container='%s'}[%s:])[%s:%s]",
		m.metrics.memoryUsage, req.Instance, namespace, container, req.LastDuration, req.LastDuration, req.TimeRange)
	slog.InfoContext(ctx, "memory-usage", slog.Any("query", query),
		slog.Any("metricKeys", m.metrics.metricKeys), slog.Any("len", len(m.metrics.metricKeys)))

	promeResp, err := m.client.SerialData(url.QueryEscape(query), "")
	if err != nil {
		return nil, fmt.Errorf("fail to get memory usage error: %w", err)
	}
	slog.Debug("get memory usage", slog.Any("promeResp", promeResp))
	resp := types.MonitorMemoryResp{}
	if len(promeResp.Data.Result) < 1 {
		return &resp, nil
	}
	pResult := promeResp.Data.Result[0]
	resp.ResultType = promeResp.Data.ResultType
	rdata := types.MonitorData{}
	rdata.Metric = m.getMetrics(pResult.Metric)

	for _, values := range pResult.Values {
		valArray, err := convertToArrayFloat64(values)
		if err != nil {
			slog.Warn("failed to convert memory values to float array", slog.Any("values", values),
				slog.Any("err", err), slog.Any("req", req))
			continue
		}
		val := float64(int64((valArray[1]/1024/1024/1024)*100)) / 100 // bytes convert to GB
		rdata.Values = append(rdata.Values, types.MonitorValue{
			Timestamp: int64(valArray[0]),
			Value:     val,
		})
	}
	resp.Result = append(resp.Result, rdata)
	return &resp, nil
}

func (m *monitorComponentImpl) RequestCount(ctx context.Context, req *types.MonitorReq) (*types.MonitorRequestCountResp, error) {
	access, err, namespace, _ := m.hasPermission(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to check user %s permission, error: %w", req.CurrentUser, err)
	}
	if !access {
		return nil, fmt.Errorf("user %s has no permission to access request count: %w", req.CurrentUser, errorx.ErrForbidden)
	}

	query := ""
	apiSuffix := ""
	if m.metrics.requestCount == "revision_request_count" {
		// back compatibility
		query = fmt.Sprintf("avg_over_time(%s{pod_name='%s',namespace='%s'}[%s:])[%s:%s]",
			m.metrics.requestCount, req.Instance, namespace, req.LastDuration, req.LastDuration, req.TimeRange)
		query = url.QueryEscape(query)
	} else {
		apiSuffix = "_range"
		query = fmt.Sprintf("%s{pod_name='%s',namespace='%s',le='+Inf'}",
			m.metrics.requestCount, req.Instance, namespace)
		start, end := common.ParseTimeRange(req.LastDuration)
		step := req.TimeRange
		query = fmt.Sprintf("%s&start=%s&end=%s&step=%s", url.QueryEscape(query), start, end, step)
	}

	slog.InfoContext(ctx, "request-count", slog.Any("query", query),
		slog.Any("metricKeys", m.metrics.metricKeys), slog.Any("len", len(m.metrics.metricKeys)))
	promeResp, err := m.client.SerialData(query, apiSuffix)

	if err != nil {
		return nil, fmt.Errorf("failed to get request count error: %w", err)
	}
	slog.Debug("get request count", slog.Any("promeResp", promeResp))
	resp := types.MonitorRequestCountResp{}
	if len(promeResp.Data.Result) < 1 {
		return &resp, nil
	}
	resp.ResultType = promeResp.Data.ResultType

	totalRequestCount := int64(0)
	for _, pResult := range promeResp.Data.Result {
		rdata := types.MonitorData{}
		rdata.Metric = m.getMetrics(pResult.Metric)
		initCountVal := float64(0)
		if len(pResult.Values) > 0 {
			for idx, pValues := range pResult.Values {
				valArray, err := convertToArrayFloat64(pValues)
				if err != nil {
					slog.Warn("failed to convert request count values to float array", slog.Any("values", pValues),
						slog.Any("err", err), slog.Any("req", req))
					continue
				}
				if idx == 0 {
					initCountVal = valArray[1]
				}
				val := float64(int64(math.Max(valArray[1]-initCountVal, 0)))
				rdata.Values = append(rdata.Values, types.MonitorValue{
					Timestamp: int64(valArray[0]),
					Value:     val,
				})
			}
			valuesLen := len(rdata.Values)
			if valuesLen > 0 {
				totalRequestCount += int64(rdata.Values[valuesLen-1].Value - rdata.Values[0].Value)
			}
		}
		resp.Result = append(resp.Result, rdata)
	}
	resp.TotalRequestCount = totalRequestCount
	return &resp, nil
}

func (m *monitorComponentImpl) RequestLatency(ctx context.Context, req *types.MonitorReq) (*types.MonitorRequestLatencyResp, error) {
	access, err, namespace, _ := m.hasPermission(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to check user %s permission, error: %w", req.CurrentUser, err)
	}
	if !access {
		return nil, fmt.Errorf("user %s has no permission to access request latency: %w", req.CurrentUser, errorx.ErrForbidden)
	}

	query := fmt.Sprintf("sum by (le) (increase(%s{pod_name='%s',namespace='%s'}[%s]))",
		m.metrics.requestLatency, req.Instance, namespace, req.LastDuration)
	slog.InfoContext(ctx, "request-latency", slog.Any("query", query),
		slog.Any("metricKeys", m.metrics.metricKeys), slog.Any("len", len(m.metrics.metricKeys)))

	promeResp, err := m.client.SerialData(url.QueryEscape(query), "")
	if err != nil {
		return nil, fmt.Errorf("failed to get request latency error: %w", err)
	}
	slog.Debug("get request latency", slog.Any("promeResp", promeResp))
	resp := types.MonitorRequestLatencyResp{}
	if len(promeResp.Data.Result) < 1 {
		return &resp, nil
	}
	resp.ResultType = promeResp.Data.ResultType

	for _, pResult := range promeResp.Data.Result {
		rdata := types.MonitorData{}
		rdata.Metric = m.getMetrics(pResult.Metric)
		valArray, err := convertToArrayFloat64(pResult.Value)
		if err != nil {
			slog.Warn("failed to convert request latency value to float array", slog.Any("value", pResult.Value),
				slog.Any("err", err), slog.Any("req", req))
			continue
		}
		rdata.Value = types.MonitorValue{
			Timestamp: int64(valArray[0]),
			Value:     float64(int64(valArray[1])),
		}
		resp.Result = append(resp.Result, rdata)
	}

	return &resp, nil
}

func convertToArrayFloat64(values []any) ([]float64, error) {
	var result []float64
	if len(values) < 2 {
		return nil, fmt.Errorf("values %v length is less than 2", values)
	}
	timestamp, err := convertToFloat64(values[0])
	if err != nil {
		return nil, err
	}
	result = append(result, timestamp)
	used, err := convertToFloat64(values[1])
	if err != nil {
		return nil, err
	}
	result = append(result, used)
	return result, nil
}

func convertToFloat64(value any) (float64, error) {
	floatV, ok := value.(float64)
	if ok {
		return floatV, nil
	}

	int64V, ok := value.(int64)
	if ok {
		return float64(int64V), nil
	}

	strV, ok := value.(string)
	if ok {
		floatV, err := strconv.ParseFloat(strV, 64)
		if err != nil {
			return 0, fmt.Errorf("fail to parse string value %s to float, error: %w", strV, err)
		}
		return floatV, nil
	}

	intV, ok := value.(int)
	if ok {
		return float64(intV), nil
	}

	return 0, fmt.Errorf("value %v (type %T) is not int or float or string", value, value)

}

func (m *monitorComponentImpl) getMetrics(metrics map[string]string) map[string]string {
	result := map[string]string{}

	for _, key := range m.metrics.metricKeys {
		v, ok := metrics[key]
		if ok {
			result[key] = v
			if key == "pod" {
				result["instance"] = v
			}
			if key == "http_response_status_code" {
				result["response_code_class"] = v
			}
		}
	}
	return result
}

func (m *monitorComponentImpl) hasPermission(ctx context.Context, req *types.MonitorReq) (bool, error, string, string) {
	if req.DeployType == string(types.TaskTypeEvaluation) {
		return m.hasPermissionForEval(ctx, req)
	} else {
		return m.hasPermissionForDeploy(ctx, req)
	}
}

// hasPermissionForDeploy checks repository, instance, and owner before granting access to deployment metrics.
func (m *monitorComponentImpl) hasPermissionForDeploy(ctx context.Context, req *types.MonitorReq) (bool, error, string, string) {
	namespace := m.k8sNameSpace
	container := rtypes.UserContainerName
	user, err := m.userSvcClient.GetUserInfo(ctx, req.CurrentUser, req.CurrentUser)
	if err != nil {
		return false, fmt.Errorf("failed to get user %s info error: %w", req.CurrentUser, err), "", ""
	}
	if user == nil {
		return false, fmt.Errorf("user %s not found", req.CurrentUser), "", ""
	}
	repo, err := m.repoStore.FindByPath(ctx, req.RepoType, req.Namespace, req.Name)
	if err != nil {
		return false, fmt.Errorf("failed to find repo by path %s/%s/%s, error: %w", req.RepoType, req.Namespace, req.Name, err), "", ""
	}
	deploy, err := m.deployTaskStore.GetDeployByID(ctx, req.DeployID)
	if err != nil {
		return false, fmt.Errorf("failed to get deploy by id %d, error: %w", req.DeployID, err), "", ""
	}

	if repo.ID != deploy.RepoID {
		return false, fmt.Errorf("invalid deploy id %d", req.DeployID), "", ""
	}

	if !strings.HasPrefix(req.Instance, deploy.SvcName) {
		return false, fmt.Errorf("invalid instance %s", req.Instance), "", ""
	}

	if deploy.UserID == user.ID {
		return true, nil, namespace, container
	}
	if deploy.Type == types.FinetuneType && deploy.Status != deploycommon.Deleted && m.instanceShare != nil && req.CurrentUser != "" {
		shareRes, shareErr := m.instanceShare.ResolveAccess(ctx, types.InstanceShareTypeFinetune, deploy.ID, req.CurrentUser)
		if shareErr != nil {
			return false, shareErr, "", ""
		}
		if shareRes.Allowed {
			return true, nil, namespace, container
		}
		if shareRes.ExpiredOrRevoked {
			return false, errorx.ErrInstanceShareExpiredOrRevoked, "", ""
		}
	}
	return false, nil, "", ""
}

func (m *monitorComponentImpl) hasPermissionForEval(ctx context.Context, req *types.MonitorReq) (bool, error, string, string) {
	wf, err := m.workflowStore.FindByID(ctx, req.DeployID)
	if err != nil {
		return false, fmt.Errorf("failed to get argo workflow by id %d, error: %w", req.DeployID, err), "", ""
	}

	_, err = checkOwnerOrOrgMemberPermission(ctx, m.userSvcClient, m.rebac, req.CurrentUser, wf.UserUUID)
	if err != nil {
		return false, errorx.ErrForbidden, "", ""
	}

	// The instance is client-supplied and workflows of different tenants share
	// this namespace, so bind the queried pod to the authorized workflow.
	// Evaluation pods are named after the workflow task id, matching the log
	// path (req.PodName = wf.TaskId).
	if req.Instance != wf.TaskId {
		return false, fmt.Errorf("instance %s does not belong to workflow %d", req.Instance, req.DeployID), "", ""
	}

	return true, nil, wf.Namespace, rtypes.MainContainerName
}
