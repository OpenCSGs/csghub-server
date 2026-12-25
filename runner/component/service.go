package component

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	nodeutils "opencsg.com/csghub-server/runner/utils"

	"opencsg.com/csghub-server/component/reporter"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/tools/cache"
	v1 "knative.dev/serving/pkg/apis/serving/v1"
	"knative.dev/serving/pkg/client/informers/externalversions"
	listerv1 "knative.dev/serving/pkg/client/listers/serving/v1"
	"opencsg.com/csghub-server/builder/deploy/cluster"
	"opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
	utils "opencsg.com/csghub-server/common/utils/common"
	rcommon "opencsg.com/csghub-server/runner/common"
	sched "opencsg.com/csghub-server/runner/component/kube_scheduler"
	rtypes "opencsg.com/csghub-server/runner/types"
)

const (
	ReasonContainerCreating = "ContainerCreating"
	ReasonPodInitializing   = "PodInitializing"
)

var (
	KeyDeployID           string = "deploy_id"
	KeyTaskID             string = "task_id"
	KeyDeployType         string = "deploy_type"
	KeyUserID             string = "user_id"
	KeyDeploySKU          string = "deploy_sku"
	KeyOrderDetailID      string = "order-detail-id"
	KeyMinScale           string = "autoscaling.knative.dev/min-scale"
	KeyMaxScale           string = "autoscaling.knative.dev/max-scale"
	KeyServiceLabel       string = "serving.knative.dev/service"
	KeyRunModeLabel       string = "run-mode"
	ValueMultiHost        string = "multi-host"
	ValuePDDisaggregation string = "pd-disaggregation"
	// CommitId         string = "serving.knative.dev/commit_id"
	CommitId            = types.StreamKeyDeployCommitID
	RevisionName string = "serving.knative.dev/revision"
)

type serviceComponentImpl struct {
	k8sNameSpace            string
	env                     *config.Config
	spaceDockerRegBase      string
	modelDockerRegBase      string
	publicDockerRegBase     string
	imagePullSecret         string
	informerSyncPeriodInMin int
	serviceStore            database.KnativeServiceStore
	clusterPool             cluster.Pool
	deployLogStore          database.DeployLogStore
	logReporter             reporter.LogCollector
	revisionStore           database.KnativeServiceRevisionStore
	resourceReporter        ClusterResourceReporter
}

type ServiceComponent interface {
	RunService(ctx context.Context, req types.SVCRequest) error
	StopService(ctx context.Context, req types.StopRequest) (*types.StopResponse, error)
	PurgeService(ctx context.Context, req types.PurgeRequest) (*types.PurgeResponse, error)
	UpdateService(ctx context.Context, req types.ModelUpdateRequest) (*types.ModelUpdateResponse, error)
	GetServicePods(ctx context.Context, cluster *cluster.Cluster, svcName string, namespace string, limit int64) ([]string, error)
	GetServiceByName(ctx context.Context, svcName, clusterId string) (*types.StatusResponse, error)
	GetServiceInfo(ctx context.Context, req types.ServiceRequest) (*types.ServiceInfoResponse, error)
	PodExist(ctx context.Context, cluster *cluster.Cluster, podName string) (bool, error)
	GetPodLogsFromDB(ctx context.Context, cluster *cluster.Cluster, podName, svcName string) (string, error)
	SetVersionsTraffic(ctx context.Context, clusterId string, svcName string, req []types.TrafficReq) error
	CreateRevisions(ctx context.Context, req types.CreateRevisionReq) error
	ListVersions(ctx context.Context, clusterId string, svcName string) ([]types.KsvcRevisionInfo, error)
	DeleteKsvcVersion(ctx context.Context, clusterId string, svcName string, commitID string) error
}

func NewServiceComponent(config *config.Config, clusterPool cluster.Pool, logReporter reporter.LogCollector, resourceReporter ClusterResourceReporter) ServiceComponent {
	sc := &serviceComponentImpl{
		k8sNameSpace:            config.Cluster.SpaceNamespace,
		env:                     config,
		spaceDockerRegBase:      config.Space.DockerRegBase,
		modelDockerRegBase:      config.Model.DockerRegBase,
		publicDockerRegBase:     config.Runner.PublicDockerRegBase,
		imagePullSecret:         config.Space.ImagePullSecret,
		informerSyncPeriodInMin: config.Space.InformerSyncPeriodInMin,
		serviceStore:            database.NewKnativeServiceStore(),
		clusterPool:             clusterPool,
		deployLogStore:          database.NewDeployLogStore(),
		logReporter:             logReporter,
		revisionStore:           database.NewKnativeServiceRevisionStore(),
		resourceReporter:        resourceReporter,
	}
	go sc.runInformer()
	return sc
}

// reportFreedResource triggers an immediate cluster resource snapshot push so
// released capacity becomes visible to deploy pre-checks without waiting for
// the next periodic heartbeat (up to HearBeatIntervalInSec away). Best effort
// only: failures are logged and the periodic heartbeat remains the backstop.
func (s *serviceComponentImpl) reportFreedResource(clusterId, svcName, reason string) {
	if s.resourceReporter == nil {
		slog.Warn("resource reporter not configured, skip fast resource report",
			slog.String("cluster_id", clusterId),
			slog.String("svc_name", svcName),
			slog.String("reason", reason))
		return
	}
	slog.Info("k8s resources removed, trigger fast resource report",
		slog.String("cluster_id", clusterId),
		slog.String("svc_name", svcName),
		slog.String("reason", reason))
	s.resourceReporter.TriggerReport(clusterId, reason)
}

func (s *serviceComponentImpl) generateService(ctx context.Context, cluster *cluster.Cluster, request types.SVCRequest) (*v1.Service, error) {
	annotations := request.Annotation

	environments := []corev1.EnvVar{}
	if s.env.Space.PYPIIndexURL != "" {
		environments = append(environments, corev1.EnvVar{Name: "PIP_INDEX_URL", Value: s.env.Space.PYPIIndexURL})
	}
	appPort := 0
	hardware := request.Hardware
	genRes, err := rcommon.GenerateResources(rtypes.ResourceGeneratorParams{
		Hardware:  hardware,
		Nodes:     request.Nodes,
		DeployExt: request.DeployExtend,
		Config:    s.env,
	})
	if err != nil {
		return nil, err
	}
	resReq, nodeSelector, nodeAffinity := genRes.ResourceRequirements, genRes.NodeSelector, genRes.NodeAffinity
	var revision string
	if request.Env != nil {
		// generate env
		for key, value := range request.Env {
			if spaceAdmissionEnabled && request.RepoType == string(types.SpaceRepo) && strings.EqualFold(key, "PIP_INDEX_URL") {
				continue
			}
			environments = append(environments, corev1.EnvVar{Name: key, Value: value})
			if key == "REVISION" {
				revision = value
			}
		}

		// get app expose port from env with key=port
		val, ok := request.Env["port"]
		if !ok {
			return nil, fmt.Errorf("failed to find port from env")
		}

		appPort, err = strconv.Atoi(val)
		if err != nil {
			return nil, fmt.Errorf("port is not valid number, error: %w", err)
		}
	}

	// SHA-256 revisions exceed the 63-byte Kubernetes label limit. The full
	// commit remains in REVISION and the Space release annotation.
	if request.RepoType == string(types.SpaceRepo) && len(revision) > 63 {
		revision = revision[:63]
	}

	// fix no gpu request case
	if hardware.Gpu.ResourceName == "" || hardware.Gpu.Num == "" {
		environments = append(environments, corev1.EnvVar{Name: "NVIDIA_VISIBLE_DEVICES", Value: "none"})
	}
	if hardware.Npu.ResourceName == "" || hardware.Npu.Num == "" {
		environments = append(environments, corev1.EnvVar{Name: "ASCEND_VISIBLE_DEVICES", Value: "void"})
	}

	if hardware.Gcu.ResourceName == "" || hardware.Gcu.Num == "" {
		environments = append(environments, corev1.EnvVar{Name: "ENFLAME_VISIBLE_DEVICES", Value: "none"})
		environments = append(environments, corev1.EnvVar{Name: "TOPS_VISIBLE_DEVICES", Value: "none"})
	}

	// ROCR is used by both AMD GPU and DCU; only set to none when neither has value
	if (hardware.Dcu.ResourceName == "" && hardware.Dcu.Num == "") && (hardware.Gpu.ResourceName == "" && hardware.Gpu.Num == "") {
		environments = append(environments, corev1.EnvVar{Name: "ROCR_VISIBLE_DEVICES", Value: "none"})
	}

	if appPort == 0 {
		return nil, fmt.Errorf("app export port is not defined")
	}

	// knative service spec container port
	exposePorts := []corev1.ContainerPort{{
		ContainerPort: int32(appPort),
	}}
	// knative service spec resource requirement
	resources := corev1.ResourceRequirements{
		Limits:   resReq,
		Requests: resReq,
	}

	annotations[KeyDeployID] = strconv.FormatInt(request.DeployID, 10)
	annotations[KeyTaskID] = strconv.FormatInt(request.TaskId, 10)
	annotations[KeyDeployType] = strconv.Itoa(request.DeployType)
	annotations[KeyUserID] = request.UserID
	annotations[KeyDeploySKU] = request.Sku
	annotations[KeyOrderDetailID] = strconv.FormatInt(request.OrderDetailID, 10)
	containerImg := request.ImageID
	if request.RepoType == string(types.ModelRepo) || request.DeployType == types.NotebookType {
		// choose registry
		// add prefix if image is not full path
		if strings.Count(containerImg, "/") == 1 {
			containerImg = path.Join(s.modelDockerRegBase, request.ImageID)
		}
	} else if request.RepoType == string(types.SpaceRepo) {
		// use space docker reg base if sdk is docker
		if request.Env != nil && request.Env["SDK"] == types.DOCKER.Name {
			containerImg = path.Join(s.spaceDockerRegBase, request.ImageID)
		} else {
			// add public prefix if image is not full path
			containerImg = path.Join(s.publicDockerRegBase, request.ImageID)
		}
	}

	templateAnnotations := make(map[string]string)
	if request.RepoType == string(types.ModelRepo) {
		// auto scaling
		templateAnnotations["autoscaling.knative.dev/class"] = "kpa.autoscaling.knative.dev"
		templateAnnotations["enable-scale-to-zero"] = "false"
		templateAnnotations["autoscaling.knative.dev/metric"] = "concurrency"
		templateAnnotations["autoscaling.knative.dev/target"] = "5"
		templateAnnotations["autoscaling.knative.dev/target-utilization-percentage"] = "90"
		templateAnnotations["autoscaling.knative.dev/min-scale"] = strconv.Itoa(request.MinReplica)
		templateAnnotations["autoscaling.knative.dev/max-scale"] = strconv.Itoa(request.MaxReplica)
		templateAnnotations["serving.knative.dev/progress-deadline"] = fmt.Sprintf("%dm", s.env.Model.DeployTimeoutInMin)
	} else if request.RepoType == string(types.SpaceRepo) || request.RepoType == "" {
		// auto scaling for spaces (including MCP services)
		//min replica can not be greather than 1 for spaces
		if request.MinReplica > 1 {
			slog.Warn("min replica can not be greather than 1 for spaces, reset to 1")
			request.MinReplica = 1
		}
		templateAnnotations["autoscaling.knative.dev/min-scale"] = strconv.Itoa(request.MinReplica)
		templateAnnotations["autoscaling.knative.dev/max-scale"] = strconv.Itoa(1)
	}
	initialDelaySeconds := 10
	periodSeconds := 10
	failureThreshold := 3
	if request.DeployType == types.InferenceType {
		initialDelaySeconds = s.env.Space.ReadinessDelaySeconds
		periodSeconds = s.env.Space.ReadinessPeriodSeconds
		failureThreshold = s.env.Space.ReadinessFailureThreshold
	}

	imagePullSecrets := []corev1.LocalObjectReference{
		{
			Name: s.imagePullSecret,
		},
	}

	// handle nim engine
	if strings.Contains(containerImg, "nvcr.io/nim/") {
		imagePullSecrets = append(imagePullSecrets, corev1.LocalObjectReference{
			Name: s.env.Model.NimDockerSecretName,
		})
		ngc_api_key, err := s.getNimSecret(ctx, cluster)
		if err != nil {
			return nil, fmt.Errorf("can not find secret %s in %s namespace , error: %w", s.env.Model.NimNGCSecretName, s.k8sNameSpace, err)
		}
		environments = append(environments, corev1.EnvVar{Name: "NGC_API_KEY", Value: ngc_api_key})
		environments = append(environments, corev1.EnvVar{Name: "NIM_CACHE_PATH", Value: "/workspace"})
	}

	service := &v1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:        request.SvcName,
			Namespace:   s.k8sNameSpace,
			Annotations: annotations,
		},
		Spec: v1.ServiceSpec{
			ConfigurationSpec: v1.ConfigurationSpec{
				Template: v1.RevisionTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{
						Annotations: templateAnnotations,
						Labels: map[string]string{
							types.LogLabelTypeKey:       types.LogLabelDeploy,
							types.LogLabelKeyClusterID:  request.ClusterID,
							types.StreamKeyDeployID:     strconv.FormatInt(request.DeployID, 10),
							types.StreamKeyDeployType:   strconv.Itoa(request.DeployType),
							types.StreamKeyDeployTaskID: strconv.FormatInt(request.TaskId, 10),
							CommitId:                    revision,
						},
					},
					Spec: v1.RevisionSpec{
						PodSpec: corev1.PodSpec{
							NodeSelector: nodeSelector,
							Containers: []corev1.Container{{
								Image:           containerImg,
								ImagePullPolicy: corev1.PullAlways,
								Ports:           exposePorts,
								Resources:       resources,
								Env:             environments,
								ReadinessProbe: &corev1.Probe{
									InitialDelaySeconds: int32(initialDelaySeconds),
									PeriodSeconds:       int32(periodSeconds),
									FailureThreshold:    int32(failureThreshold),
								},
							}},
							ImagePullSecrets: imagePullSecrets,
						},
					},
				},
			},
		},
	}

	timeoutSeconds := s.requestTimeoutSeconds(request)
	service.Spec.Template.Spec.TimeoutSeconds = &timeoutSeconds

	// fill node affinity
	nodeutils.FillAffinity(&service.Spec.ConfigurationSpec.Template.Spec.PodSpec.Affinity, nodeAffinity)

	// fill tolerations
	if len(genRes.Tolerations) > 0 {
		service.Spec.ConfigurationSpec.Template.Spec.PodSpec.Tolerations = genRes.Tolerations
	}

	// Apply scheduler configuration
	applier := sched.NewApplier(request.Scheduler)
	applier.ApplyToKnative(&service.Spec.ConfigurationSpec.Template, request)

	return service, nil
}

// get secret from k8s
// notes: admin should create nim secret "ngc-secret" and "nvidia-nim-secrets" in related namespace before deploy
func (s *serviceComponentImpl) getNimSecret(ctx context.Context, cluster *cluster.Cluster) (string, error) {
	secret, err := cluster.Client.CoreV1().Secrets(s.k8sNameSpace).Get(ctx, s.env.Model.NimNGCSecretName, metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	return string(secret.Data["NGC_API_KEY"]), nil
}

func serviceSelector(svc *v1.Service) string {
	selector := labels.Set{KeyServiceLabel: svc.Name}
	if isSpaceService(svc) {
		selector[types.StreamKeyDeployID] = svc.Annotations[KeyDeployID]
		selector[types.StreamKeyDeployTaskID] = svc.Annotations[KeyTaskID]
	}
	return selector.String()
}

func (s *serviceComponentImpl) getServicePodsWithStatus(ctx context.Context, cluster *cluster.Cluster, svc *v1.Service) (*types.InstanceInfo, []types.Revision, error) {
	labelSelector := serviceSelector(svc)
	svcName, namespace := svc.Name, svc.Namespace
	// Get the list of Pods based on the label selector
	pods, err := cluster.Client.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: labelSelector,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("failed to list pods in getServicePodsWithStatus: %w", err)
	}
	slog.Debug("get pods in getServicePodsWithStatus", slog.Any("svcName", svcName), slog.Any("len(pods.Items)", len(pods.Items)))
	// Extract the Pod names and status
	var podInstances []types.Instance
	var instanceInfo types.InstanceInfo
	readyCount := 0
	var revisions []types.Revision
	for _, pod := range pods.Items {
		if pod.DeletionTimestamp != nil {
			continue
		}
		revisions = append(revisions, types.Revision{
			RevisionName: pod.Labels[RevisionName],
			CommitID:     pod.Labels[CommitId],
		})

		status := pod.Status.Phase
		// Check container statuses for failure reasons
		_, isPodFailed := hasFailedStatus(&pod)
		if isPodFailed {
			status = corev1.PodFailed
		}
		podInstances = append(podInstances,
			types.Instance{
				Name:   pod.Name,
				Status: string(status),
			},
		)
		for _, cs := range pod.Status.ContainerStatuses {
			if cs.Ready {
				readyCount++
			}
		}
		if !instanceInfo.IsCreating {
			instanceInfo.IsCreating = isContainerCreating(&pod)
		}
	}
	instanceInfo.Instances = podInstances
	instanceInfo.ReadyCount = readyCount
	message, reason := getPodError(pods)
	if message != nil {
		instanceInfo.Message = *message
		instanceInfo.Reason = *reason
	}

	return &instanceInfo, revisions, nil
}

func hasFailedStatus(pod *corev1.Pod) (string, bool) {
	if pod == nil {
		return "", false
	}

	// check pod conditions for scheduling failure
	for _, cond := range pod.Status.Conditions {
		if cond.Type == corev1.PodScheduled && cond.Status == corev1.ConditionFalse {
			return cond.Reason, true
		}
	}

	if len(pod.Status.ContainerStatuses) == 0 {
		return "", false
	}

	failureReasons := map[string]struct{}{
		"CrashLoopBackOff": {},
		"ErrImagePull":     {},
		"ImagePullBackOff": {},
		"OOMKilled":        {},
	}

	for _, cs := range pod.Status.ContainerStatuses {
		if cs.Name != rtypes.UserContainerName {
			continue
		}
		if cs.State.Waiting != nil {
			if _, exists := failureReasons[cs.State.Waiting.Reason]; exists {
				return cs.State.Waiting.Reason, true
			}
		}
		if cs.State.Terminated != nil {
			if _, exists := failureReasons[cs.State.Terminated.Reason]; exists {
				return cs.State.Terminated.Reason, true
			}
		}
	}
	return "", false
}

func isProxyReady(pod *corev1.Pod) bool {
	if pod == nil || len(pod.Status.ContainerStatuses) == 0 {
		return false
	}

	for _, cs := range pod.Status.ContainerStatuses {
		if cs.Name != rtypes.QueueProxyName {
			continue
		}
		return cs.Ready
	}
	return false
}

// pod is in ContainerCreating
func isContainerCreating(pod *corev1.Pod) bool {
	if pod == nil || len(pod.Status.ContainerStatuses) == 0 {
		return false
	}
	for _, cs := range pod.Status.ContainerStatuses {
		if cs.Name != rtypes.UserContainerName {
			continue
		}
		if cs.State.Waiting != nil && cs.State.Waiting.Reason == ReasonContainerCreating {
			return true
		}
	}
	return false
}

func getPodError(podList *corev1.PodList) (*string, *string) {
	for _, pod := range podList.Items {
		// check pod conditions
		for _, cond := range pod.Status.Conditions {
			if cond.Type == corev1.PodScheduled && cond.Status == corev1.ConditionFalse {
				return &cond.Message, &cond.Reason
			}
		}

		for _, cs := range pod.Status.ContainerStatuses {
			if cs.Name != rtypes.UserContainerName {
				continue
			}
			if cs.LastTerminationState.Terminated != nil {
				lastState := cs.LastTerminationState.Terminated
				return &lastState.Message, &lastState.Reason
			}

			if cs.State.Waiting != nil && cs.State.Waiting.Reason != ReasonContainerCreating && cs.State.Waiting.Reason != ReasonPodInitializing {
				return &cs.State.Waiting.Message, &cs.State.Waiting.Reason
			}

			if cs.State.Terminated != nil && cs.State.Terminated.ExitCode != 0 {
				return &cs.State.Terminated.Message, &cs.State.Terminated.Reason
			}
		}
	}
	return nil, nil
}

func isContainerStatusChanged(oldPod, newPod *corev1.Pod, containerNames ...string) bool {
	oldStatuses := make(map[string]corev1.ContainerStatus)
	for _, status := range oldPod.Status.ContainerStatuses {
		oldStatuses[status.Name] = status
	}

	newStatuses := make(map[string]corev1.ContainerStatus)
	for _, status := range newPod.Status.ContainerStatuses {
		newStatuses[status.Name] = status
	}

	for _, name := range containerNames {
		oldStatus, oldExists := oldStatuses[name]
		newStatus, newExists := newStatuses[name]

		if oldExists != newExists {
			return true
		}
		if !oldExists {
			continue
		}

		// Compare State
		if !reflect.DeepEqual(oldStatus.State, newStatus.State) {
			return true
		}
	}
	return false
}

const (
	// userPVCRoleLabel marks the per-user volumes the runner creates, so
	// volume auto-expansion only touches volumes the runner owns.
	userPVCRoleLabel = "csghub.opencsg.com/pvc-role"
	userPVCRoleUser  = "user"
)

// NewPersistentVolumeClaim creates a new k8s PVC with some default values set.
func (s *serviceComponentImpl) newPersistentVolumeClaim(name string, ctx context.Context, cluster *cluster.Cluster, hardware types.HardWare) error {
	// Check if it already exists
	existing, err := cluster.Client.CoreV1().PersistentVolumeClaims(s.k8sNameSpace).Get(ctx, name, metav1.GetOptions{})
	if err == nil {
		s.adoptUserPVC(ctx, cluster, existing)
		return nil
	}

	// A size the hardware option asks for is kept; only the built-in default
	// may be replaced by the auto-expansion initial size.
	storageSize := hardware.EphemeralStorage
	if storageSize == "" {
		storageSize = s.userPVCStorageSize(ctx, cluster, "50Gi")
	}

	storage, err := resource.ParseQuantity(storageSize)
	if err != nil {
		return err
	}
	pvc := corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: s.k8sNameSpace,
			Labels:    map[string]string{userPVCRoleLabel: userPVCRoleUser},
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{
				corev1.ReadWriteMany,
			},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceStorage: storage,
				},
			},
			StorageClassName: &cluster.StorageClass,
		},
	}
	_, err = cluster.Client.CoreV1().PersistentVolumeClaims(s.k8sNameSpace).Create(ctx, &pvc, metav1.CreateOptions{})
	return err
}

func (s *serviceComponentImpl) runInformer() {
	var wg sync.WaitGroup
	stopCh := make(chan struct{})
	defer close(stopCh)
	defer runtime.HandleCrash()
	clusters := s.clusterPool.GetAllCluster()
	for _, cls := range clusters {
		_, err := cls.Client.Discovery().ServerVersion()
		if err != nil {
			slog.Error("cluster is unavailable", slog.Any("cluster config", cls.CID), slog.Any("error", err))
			continue
		}

		// Using the wg.Go(func()) function (Go 1.25+) avoids panics caused by mismatched counts of manual wg.Add(n) and wg.Done() calls.
		// In Go 1.22, there is no need to additionally create or pass the cls variable,
		// see https://github.com/golang/go/issues/60078 (@rsc)
		wg.Go(func() {
			s.runServiceInformer(stopCh, cls)
		})
		wg.Go(func() {
			s.runPodInformer(stopCh, cls)
		})
		wg.Go(func() {
			s.runRevisionInformer(stopCh, cls)
		})
	}
	wg.Wait()
}

func isSpaceService(svc *v1.Service) bool {
	return spaceAdmissionEnabled && svc.Annotations[KeyDeployType] == strconv.Itoa(types.SpaceType)
}

func serviceStatusChanged(old, next *v1.Service) bool {
	return getReadyCondition(old) != getReadyCondition(next) || isSpaceService(next) &&
		(old.Annotations[KeyTaskID] != next.Annotations[KeyTaskID] ||
			old.Annotations[KeyDeployID] != next.Annotations[KeyDeployID] ||
			old.Status.ObservedGeneration != next.Status.ObservedGeneration)
}

// Run service informer, main handle the service changes
func (s *serviceComponentImpl) runServiceInformer(stopCh <-chan struct{}, cluster *cluster.Cluster) {
	informerFactory := externalversions.NewSharedInformerFactoryWithOptions(
		cluster.KnativeClient,
		time.Duration(s.informerSyncPeriodInMin)*time.Minute, //sync every 2 minutes, if network unavailable, it will trigger watcher to reconnect
		externalversions.WithNamespace(s.k8sNameSpace),
	)
	informer := informerFactory.Serving().V1().Services().Informer()
	_, err := informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj any) {
			service := obj.(*v1.Service)
			slog.Debug("add knative server by informer", slog.Any("clusterID", cluster.ID), slog.Any("service", service.Name))
			err := s.addServiceInDB(*service, cluster.ID)
			if err != nil {
				slog.Error("failed to add service by informer add callback", slog.Any("service", service.Name), slog.Any("error", err))
			}
		},
		UpdateFunc: func(oldObj, newObj any) {
			new := newObj.(*v1.Service)
			old := oldObj.(*v1.Service)
			if serviceStatusChanged(old, new) {
				err := s.updateServiceInDB(*new, cluster.ID, nil)
				if err != nil {
					slog.Error("failed to update service status by informer update callback", slog.Any("service", new.Name), slog.Any("error", err))
				}
			}
		},
		DeleteFunc: func(obj any) {
			switch service := obj.(type) {
			case *v1.Service:
				slog.Debug("delete knative server by informer", slog.Any("clusterID", cluster.ID), slog.Any("service", service.Name))
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				// get deploy task id from annotation
				taskIDStr := service.Annotations[KeyTaskID]
				taskID, err := strconv.ParseInt(taskIDStr, 10, 64)
				if err != nil {
					slog.WarnContext(ctx, "failed to convert deploy task id in run service informer delete callback",
						slog.Any("service", service.Name),
						slog.Any("deploy_task_id", taskIDStr),
						slog.Any("error", err))
				}
				err = s.deleteKServiceWithEvent(ctx, service.Name, cluster.ID, taskID)
				if err != nil {
					slog.ErrorContext(ctx, "failed to mark service as deleted by informer delete callback",
						slog.Any("service", service.Name), slog.Any("error", err))
				}
			default:
				slog.Error("unknown type", slog.Any("type", obj))
				return
			}
		},
	})
	if err != nil {
		runtime.HandleError(fmt.Errorf("failed to add event handler for knative service informer error: %w", err))
	}
	go s.runServiceSync(informerFactory, cluster)
	go s.runModelCacheGC(stopCh, cluster)
	go s.runPVCExpander(stopCh, cluster)
	informer.Run(stopCh)
	if !cache.WaitForCacheSync(stopCh, informer.HasSynced) {
		runtime.HandleError(fmt.Errorf("timed out waiting for caches to sync for knative service informer"))
	}

}

// run svc sync
func (s *serviceComponentImpl) runServiceSync(informerFactory externalversions.SharedInformerFactory, cluster *cluster.Cluster) {
	lister := informerFactory.Serving().V1().Services().Lister()
	//sync once at start
	s.syncServiceInDB(lister, cluster)
	ticker := time.NewTicker(1 * time.Hour)
	defer ticker.Stop()
	for range ticker.C {
		s.syncServiceInDB(lister, cluster)
	}
}

// compare and remove service list in db
func (s *serviceComponentImpl) syncServiceInDB(lister listerv1.ServiceLister, cluster *cluster.Cluster) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var (
		services []*v1.Service
		err      error
	)

	services, err = lister.Services(s.k8sNameSpace).List(labels.Everything())

	if err != nil {
		slog.Error("failed to list services", slog.Any("error", err))
		return
	}

	if len(services) < 1 {
		slog.Debug("skip sync service for start runner first time")
		return
	}

	localServices, err := s.serviceStore.GetByCluster(ctx, cluster.ID)
	if err != nil {
		slog.Error("failed to list services in db", slog.Any("error", err))
		return
	}

	serviceMap := make(map[string]string)
	for _, service := range services {
		serviceMap[service.Name] = service.Name
	}

	slog.Debug("run sync service to compare with db", slog.Any("local services", len(localServices)), slog.Any("cluster", cluster.ID), slog.Any("services", len(services)))

	for _, localService := range localServices {
		_, found := serviceMap[localService.Name]

		if !found {
			slog.Debug("delete service in sync", slog.Any("service", localService.Name), slog.Any("cluster", cluster.ID))
			err = s.deleteKServiceWithEvent(ctx, localService.Name, cluster.ID, localService.TaskID)
			if err != nil {
				slog.Error("failed to delete service", slog.Any("service", localService.Name), slog.Any("error", err))
			}
		}
	}
}

func (s *serviceComponentImpl) runPodInformer(stopCh <-chan struct{}, cluster *cluster.Cluster) {
	factory := informers.NewSharedInformerFactoryWithOptions(
		cluster.Client,
		1*time.Hour, //sync every 1 hour, if pod unavailable, it will reconnect
		informers.WithNamespace(s.k8sNameSpace),
		informers.WithTweakListOptions(func(options *metav1.ListOptions) {
			options.LabelSelector = KeyServiceLabel
		}),
	)

	// Get pod informer
	podInformer := factory.Core().V1().Pods()

	// Add event handler
	_, err := podInformer.Informer().AddEventHandler(cache.ResourceEventHandlerFuncs{
		UpdateFunc: func(oldObj, newObj any) {
			new := newObj.(*corev1.Pod)
			old := oldObj.(*corev1.Pod)
			serviceName := new.Labels[KeyServiceLabel]
			podStatus, isPodFailed := hasFailedStatus(new)
			if serviceName != "" && (isPodFailed || isProxyReady(new) || isContainerCreating(new) || isContainerStatusChanged(old, new, rtypes.UserContainerName, rtypes.QueueProxyName)) {
				slog.Debug("pod status changed by informer", slog.Any("service", serviceName),
					slog.Any("pod-name", new.Name), slog.Any("namespace", new.Namespace),
					slog.Any("isPodFailed", isPodFailed), slog.Any("pod-status", podStatus))
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				svc, err := cluster.KnativeClient.ServingV1().Services(s.k8sNameSpace).
					Get(ctx, serviceName, metav1.GetOptions{})
				if err != nil {
					slog.Error("failed to get service", slog.Any("service", serviceName), slog.Any("error", err))
					return
				}
				err = s.updateServiceInDB(*svc, cluster.ID, new)
				if err != nil {
					slog.Error("failed to update service status", slog.Any("service", serviceName), slog.Any("error", err))
				}
			}
		},
		DeleteFunc: func(obj any) {
			switch new := obj.(type) {
			case *corev1.Pod:
				serviceName := new.Labels[KeyServiceLabel]
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				svc, err := cluster.KnativeClient.ServingV1().Services(s.k8sNameSpace).
					Get(ctx, serviceName, metav1.GetOptions{})
				if err != nil {
					slog.Error("failed to get service ", slog.Any("service", serviceName), slog.Any("error", err))
					return
				}
				err = s.updateServiceInDB(*svc, cluster.ID, new)
				if err != nil {
					slog.Error("failed to update service status ", slog.Any("service", serviceName), slog.Any("error", err))
				}
			default:
				return
			}
		},
	})

	if err != nil {
		runtime.HandleError(fmt.Errorf("failed to add event handler for pod informer"))
	}

	// Start informer
	factory.Start(stopCh)

	// Wait for cache sync
	if !cache.WaitForCacheSync(stopCh, podInformer.Informer().HasSynced) {
		runtime.HandleError(fmt.Errorf("timed out waiting for caches to sync"))
	}
	<-stopCh
}

func (s *serviceComponentImpl) addServiceInDB(svc v1.Service, clusterID string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	status, err := s.getServiceStatus(ctx, svc, clusterID)
	if err != nil {
		return fmt.Errorf("failed to get svc %s status error in cluster %s error: %w", svc.Name, clusterID, err)
	}
	slog.Debug("get svc status in addServiceInDB", slog.Any("svc", svc.Name), slog.Any("status", status))
	deployIDStr := svc.Annotations[KeyDeployID]
	deployID, err := strconv.ParseInt(deployIDStr, 10, 64)
	if err != nil {
		deployID = 0
		slog.Warn("failed to convert deploy id", slog.Any("service", svc.Name),
			slog.Any("deploy_id", deployIDStr), slog.Any("error", err))
	}
	taskIDStr := svc.Annotations[KeyTaskID]
	taskID, err := strconv.ParseInt(taskIDStr, 10, 64)
	if err != nil {
		taskID = 0
		slog.Warn("failed to convert deploy task id", slog.Any("service", svc.Name),
			slog.Any("deploy_task_id", taskIDStr), slog.Any("error", err))
	}
	deployTypeStr := svc.Annotations[KeyDeployType]
	deployType, err := strconv.Atoi(deployTypeStr)
	if err != nil {
		deployType = 0
	}
	if isSpaceService(&svc) && (deployID <= 0 || taskID <= 0) {
		return errors.New("invalid Space service identity")
	}
	userID := svc.Annotations[KeyUserID]
	deploySku := svc.Annotations[KeyDeploySKU]
	orderDetailIdStr := svc.Annotations[KeyOrderDetailID]
	orderDetailId, err := strconv.ParseInt(orderDetailIdStr, 10, 64)
	if err != nil {
		orderDetailId = 0
	}
	deployment, err := s.getDeploymentByServiceName(ctx, svc, clusterID)
	if err != nil {
		slog.Error("failed to get deployment by svc name", slog.Any("service", svc.Name), slog.Any("error", err))
	}
	service := &database.KnativeService{
		Code:          status.Code,
		Name:          svc.Name,
		ClusterID:     clusterID,
		Status:        getReadyCondition(&svc),
		Endpoint:      svc.Status.URL.String(),
		DeployID:      deployID,
		UserUUID:      userID,
		DeployType:    deployType,
		DeploySKU:     deploySku,
		OrderDetailID: orderDetailId,
		Instances:     status.Instances,
		TaskID:        taskID,
	}
	if deployment != nil {
		desiredReplicas := 1
		if deployment.Spec.Replicas != nil {
			desiredReplicas = int(*deployment.Spec.Replicas)
		}
		service.DesiredReplica = desiredReplicas
		service.ActualReplica = int(deployment.Status.Replicas)
	}
	saved, err := s.storeNewService(ctx, service, false)
	if err != nil {
		return fmt.Errorf("failed to add kservice for informer callback error: %w", err)
	}
	if !saved {
		return nil
	}

	s.reportServiceLog(types.KsvcCreated.String(), service, nil, &status)
	return nil
}

// A late pod event may carry the name of a service already reused by the
// next task. Only the service annotations can advance the stored binding.
func bindServiceTask(svc *v1.Service, pod *corev1.Pod, current *database.KnativeService) (changed, accept bool) {
	if !isSpaceService(svc) {
		return false, !isSpaceTask(current)
	}
	deployID, err := strconv.ParseInt(svc.Annotations[KeyDeployID], 10, 64)
	if err != nil || deployID <= 0 || (current.DeployID != 0 && current.DeployID != deployID) {
		return false, false
	}
	taskID, err := strconv.ParseInt(svc.Annotations[KeyTaskID], 10, 64)
	if err != nil || taskID <= 0 || taskID < current.TaskID {
		return false, false
	}
	if pod != nil && (pod.Labels[types.StreamKeyDeployTaskID] != svc.Annotations[KeyTaskID] ||
		pod.Labels[types.StreamKeyDeployID] != svc.Annotations[KeyDeployID]) {
		return false, false
	}
	changed = current.TaskID != taskID
	if changed {
		current.ClusterNode = ""
	}
	current.DeployID, current.TaskID, current.DeployType = deployID, taskID, types.SpaceType
	return changed, true
}

func (s *serviceComponentImpl) updateServiceInDB(svc v1.Service, clusterID string, pod *corev1.Pod) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	oldService, err := s.serviceStore.Get(ctx, svc.Name, clusterID)
	if errors.Is(err, sql.ErrNoRows) && isSpaceService(&svc) {
		return s.addServiceInDB(svc, clusterID)
	}
	if err != nil {
		return err
	}
	taskChanged, accept := bindServiceTask(&svc, pod, oldService)
	if !accept {
		return nil
	}
	status, err := s.getServiceStatus(ctx, svc, clusterID)
	if err != nil {
		return err
	}
	deployment, err := s.getDeploymentByServiceName(ctx, svc, clusterID)
	if err != nil {
		slog.ErrorContext(ctx, "failed to get deployment ", slog.Any("service", svc.Name), slog.Any("error", err))
	}

	oldService.Endpoint = svc.Status.URL.String()
	oldService.Status = getReadyCondition(&svc)
	oldService.Instances = status.Instances
	if deployment != nil {
		desiredReplicas := 1
		if deployment.Spec.Replicas != nil {
			desiredReplicas = int(*deployment.Spec.Replicas)
		}
		oldService.DesiredReplica = desiredReplicas
		oldService.ActualReplica = int(deployment.Status.Replicas)
	}
	if pod != nil {
		oldService.ClusterNode = pod.Spec.NodeName
	}

	saved, err := s.updateKServiceWithEvent(ctx, oldService, status, taskChanged)
	if err != nil {
		return fmt.Errorf("failed to update kservice for informer callback error: %w", err)
	}
	if !saved {
		return nil
	}

	s.reportServiceLog(types.KsvcUpdated.String(), oldService, pod, &status)
	return nil
}

// Get Revision by Service name
func (s *serviceComponentImpl) getDeploymentByServiceName(ctx context.Context, service v1.Service, clusterID string) (*appsv1.Deployment, error) {

	cluster, err := s.clusterPool.GetClusterByID(ctx, clusterID)
	if err != nil {
		return nil, fmt.Errorf("fail to get cluster, error: %w", err)
	}
	labelSelector := serviceSelector(&service)
	deployments, err := cluster.Client.AppsV1().Deployments(s.k8sNameSpace).List(ctx, metav1.ListOptions{
		LabelSelector: labelSelector,
	})
	if err != nil || len(deployments.Items) == 0 {
		return nil, fmt.Errorf("fail to get deployment list by selector %s, error: %w", labelSelector, err)
	}
	return &deployments.Items[0], nil
}

func (s *serviceComponentImpl) getServiceStatus(ctx context.Context, ks v1.Service, clusterID string) (resp types.StatusResponse, err error) {
	if isSpaceService(&ks) && ks.Status.ObservedGeneration < ks.Generation {
		// The previous generation can still be healthy during the rollout.
		return types.StatusResponse{Code: common.Deploying}, nil
	}
	serviceCondition := ks.Status.GetCondition(v1.ServiceConditionReady)
	cluster, err := s.clusterPool.GetClusterByID(ctx, clusterID)
	serviceMsg, serviceReason := "", ""
	if err != nil {
		slog.ErrorContext(ctx, "fail to get cluster", slog.Any("ksvc_name", ks.Name), slog.Any("error", err))
		return resp, fmt.Errorf("fail to get cluster,error: %v ", err)
	}
	slog.InfoContext(ctx, "get service condition in getServiceStatus",
		slog.Any("ksvc_name", ks.Name), slog.Any("condition", serviceCondition))
	if serviceCondition != nil {
		status := serviceCondition.Status
		if !isSpaceService(&ks) {
			status, _, err = GetServiceExternalStatus(ctx, cluster, &ks, ks.Namespace)
		}
		if err != nil {
			return resp, fmt.Errorf("fail to get service external status, error: %w", err)
		}
		slog.InfoContext(ctx, "get service external status in getServiceStatus",
			slog.Any("ksvc_name", ks.Name), slog.Any("status", status))
		condition := *serviceCondition
		condition.Status = status
		serviceCondition = &condition
		serviceMsg = serviceCondition.Message
		serviceReason = serviceCondition.Reason
	}

	instInfo, revsions, err := s.getServicePodsWithStatus(ctx, cluster, &ks)
	if err != nil {
		return resp, fmt.Errorf("fail to get service pod name list,error: %v ", err)
	}

	isActive, containerStatus := isUserContainerActive(instInfo.Instances)
	switch {
	case serviceCondition == nil, containerStatus == string(corev1.PodPending):
		slog.DebugContext(ctx, "getServiceStatus for corev1.PodPending",
			slog.Any("ksvc_name", ks.Name), slog.Any("instance info", instInfo))
		if instInfo.IsCreating {
			resp.Code = common.Deploying
		} else {
			resp.Code = common.Pending
		}
	case serviceCondition.Status == corev1.ConditionUnknown, serviceCondition.Status == corev1.ConditionFalse:
		resp.Code = common.DeployFailed
		if isActive && containerStatus == string(corev1.PodRunning) {
			resp.Code = common.Deploying
		}
	case serviceCondition.Status == corev1.ConditionTrue:
		slog.DebugContext(ctx, "get instance info in getServiceStatus for corev1.ConditionTrue",
			slog.Any("ksvc_name", ks.Name), slog.Any("instance info", instInfo))
		resp.Code = common.Running
		if len(instInfo.Instances) == 0 {
			resp.Code = common.Sleeping
		} else if instInfo.ReadyCount < 2 {
			//for wakeup case
			resp.Code = common.Deploying
		}
	}
	resp.ServiceMessage = serviceMsg
	resp.ServiceReason = serviceReason
	resp.Instances = instInfo.Instances
	resp.Reason = instInfo.Reason
	resp.Message = instInfo.Message
	resp.Revisions = revsions
	return resp, nil
}

func isUserContainerActive(instList []types.Instance) (bool, string) {
	for _, instance := range instList {
		if instance.Status == string(corev1.PodRunning) || instance.Status == string(corev1.PodPending) {
			return true, instance.Status
		}
	}
	return false, ""
}

func (s *serviceComponentImpl) GetServicePods(ctx context.Context, cluster *cluster.Cluster, svcName string, namespace string, limit int64) ([]string, error) {
	labelSelector := fmt.Sprintf("serving.knative.dev/service=%s", svcName)
	// Get the list of Pods based on the label selector
	opts := metav1.ListOptions{
		LabelSelector: labelSelector,
	}
	if limit > 0 {
		opts = metav1.ListOptions{
			LabelSelector: labelSelector,
			Limit:         limit,
		}
	}
	pods, err := cluster.Client.CoreV1().Pods(namespace).List(ctx, opts)
	if err != nil {
		return nil, err
	}

	// Extract the Pod names
	var podNames []string
	for _, pod := range pods.Items {
		if pod.DeletionTimestamp != nil {
			continue
		}
		podNames = append(podNames, pod.Name)
	}

	return podNames, nil
}

func (s *serviceComponentImpl) getServiceActualStatus(ctx context.Context, cluster *cluster.Cluster,
	svcName string, clusterId string) (*types.StatusResponse, error) {
	// check if the ksvc exists because k8s event is delayed when query deploy status
	svc, err := cluster.KnativeClient.ServingV1().Services(s.k8sNameSpace).Get(ctx, svcName, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("get actual status failed, error: %w", err)
	}
	status, err := s.getServiceStatus(ctx, *svc, clusterId)
	return &status, err
}

// GetServiceStatus
func (s *serviceComponentImpl) GetServiceByName(ctx context.Context, svcName, clusterId string) (*types.StatusResponse, error) {
	var (
		cluster *cluster.Cluster
		err     error
	)

	if clusterId == "" {
		// use default value
		cluster, err = s.clusterPool.GetClusterByID(ctx, "")
		if err != nil {
			return nil, fmt.Errorf("fail to get default cluster, error: %w", err)
		}
		clusterId = cluster.ID
	} else {
		cluster, err = s.clusterPool.GetClusterByID(ctx, clusterId)
		if err != nil {
			return nil, fmt.Errorf("fail to get cluster %s, error: %w", clusterId, err)
		}
	}
	svc, err := s.serviceStore.Get(ctx, svcName, clusterId)
	if err == nil {
		resp := &types.StatusResponse{
			DeployID:      svc.DeployID,
			UserID:        svc.UserUUID,
			DeployType:    svc.DeployType,
			ServiceName:   svc.Name,
			DeploySku:     svc.DeploySKU,
			OrderDetailID: svc.OrderDetailID,
			Endpoint:      svc.Endpoint,
			Code:          svc.Code,
			Instances:     svc.Instances,
			Replica:       len(svc.Instances),
		}
		return resp, nil
	}

	if errors.Is(err, sql.ErrNoRows) {
		// negative case
		status, err1 := s.getServiceActualStatus(ctx, cluster, svcName, clusterId)
		if err1 == nil {
			status.ServiceName = svcName
			return status, nil
		}
	}
	return nil, err
}

func (s *serviceComponentImpl) RunService(ctx context.Context, req types.SVCRequest) error {
	if err := prepareSpaceRun(&req); err != nil {
		return err
	}
	if req.PD != nil && req.PD.Enabled {
		return s.runServicePD(ctx, req)
	}
	if req.Hardware.Replicas > 1 {
		return s.runServiceMultiHost(ctx, req)
	}
	return s.runServiceSingleHost(ctx, req)
}

func (s *serviceComponentImpl) runServiceSingleHost(ctx context.Context, req types.SVCRequest) error {
	cluster, err := s.clusterPool.GetClusterByID(ctx, req.ClusterID)
	if err != nil {
		return fmt.Errorf("fail to get cluster, error %v ", err)
	}
	service, err := s.generateService(ctx, cluster, req)
	if err != nil {
		return fmt.Errorf("fail to generate service, %v ", err)
	}
	if err := s.mountServiceStorage(ctx, cluster, req, service); err != nil {
		return err
	}
	s.applyModelCache(ctx, cluster, req, service)

	created, err := s.publishService(ctx, cluster, service)
	if err != nil {
		return err
	}
	slog.DebugContext(ctx, "published ksvc", "service", service.Name, "task_id", req.TaskId, "changed", created)
	// A retry after Kubernetes accepted the task must still repair a missing
	// or older row. The conditional placeholder cannot regress a live task.
	req.ClusterID = cluster.ID

	newKS := &database.KnativeService{
		Code:       common.Deploying,
		Name:       req.SvcName,
		ClusterID:  req.ClusterID,
		Status:     corev1.ConditionUnknown,
		DeployID:   req.DeployID,
		UserUUID:   req.UserID,
		DeployType: req.DeployType,
		TaskID:     req.TaskId,
	}

	_, err = s.storeNewService(ctx, newKS, true)
	if err != nil {
		return fmt.Errorf("failed to add knative service for run single host error: %w", err)
	}
	return nil
}

func (s *serviceComponentImpl) mountServiceStorage(ctx context.Context, cluster *cluster.Cluster, req types.SVCRequest, service *v1.Service) error {
	volumes := []corev1.Volume{}
	volumeMounts := []corev1.VolumeMount{}
	if req.DeployType != types.SpaceType {
		// dshm volume for multi-gpu share memory
		volumes = append(volumes, corev1.Volume{
			Name: "dshm",
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{
					Medium: corev1.StorageMediumMemory,
				},
			},
		})

		volumeMounts = append(volumeMounts, corev1.VolumeMount{
			Name:      "dshm",
			MountPath: "/dev/shm",
		})
	}
	pvcName := nodeutils.SafeName(req.UserID)
	// add pvc if possible
	// space image was built from user's code, model cache dir is hard to control
	// so no PV cache for space case so far
	slog.Debug("check storageclass for cluster", slog.Any("cluster_id", cluster.ID),
		slog.Any("storageclass", cluster.StorageClass), slog.Any("svc_name", req.SvcName))
	if len(cluster.StorageClass) > 0 {
		slog.Info("using storageclass for cache", slog.Any("cluster_id", cluster.ID), slog.Any("svc_name", req.SvcName))
		err := s.newPersistentVolumeClaim(pvcName, ctx, cluster, req.Hardware)
		if err != nil {
			return fmt.Errorf("failed to create persist volume, %v", err)
		}
		volumes = append(volumes, corev1.Volume{
			Name: "nas-pvc",
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
					ClaimName: pvcName,
				},
			},
		})

		volumeMounts = append(volumeMounts, corev1.VolumeMount{
			Name:      "nas-pvc",
			MountPath: "/workspace",
		})
	}
	service.Spec.Template.Spec.Volumes = volumes
	service.Spec.Template.Spec.Containers[0].VolumeMounts = volumeMounts
	return nil
}

// replaceService preserves the existing delete-and-create path for models and CE.
func (s *serviceComponentImpl) replaceService(ctx context.Context, cluster *cluster.Cluster, service *v1.Service) (bool, error) {
	services := cluster.KnativeClient.ServingV1().Services(s.k8sNameSpace)
	if previous, err := services.Get(ctx, service.Name, metav1.GetOptions{}); err == nil {
		if err = checkModelUpdate(previous); err != nil {
			return false, err
		}
		if err = s.removeServiceForcely(ctx, cluster, service.Name); err != nil {
			slog.ErrorContext(ctx, "fail to remove service", "error", err, "service", service.Name)
		}
	}
	if _, err := services.Create(ctx, service, metav1.CreateOptions{}); err != nil {
		return false, fmt.Errorf("failed to create service: %w", err)
	}
	return true, nil
}

func (s *serviceComponentImpl) removeServiceForcely(ctx context.Context, cluster *cluster.Cluster, svcName string) error {
	err := cluster.KnativeClient.ServingV1().Services(s.k8sNameSpace).Delete(context.Background(), svcName, *metav1.NewDeleteOptions(0))
	if err != nil {
		return err
	}
	podNames, _ := s.GetServicePods(ctx, cluster, svcName, s.k8sNameSpace, -1)
	if podNames == nil {
		return nil
	}
	//before k8s 1.31, kill pod does not kill the process immediately, instead we still need wait for the process to exit. more details see: https://github.com/kubernetes/kubernetes/issues/120449
	gracePeriodSeconds := int64(10)
	deletePolicy := metav1.DeletePropagationForeground
	deleteOptions := metav1.DeleteOptions{
		GracePeriodSeconds: &gracePeriodSeconds,
		PropagationPolicy:  &deletePolicy,
	}

	for _, podName := range podNames {
		errForce := cluster.Client.CoreV1().Pods(s.k8sNameSpace).Delete(ctx, podName, deleteOptions)
		if errForce != nil {
			slog.Error("removeServiceForcely failed to delete pod", slog.String("pod_name", podName), slog.Any("error", errForce))
		}
	}
	return nil
}

// StopService removes the workset before the Knative service so failed cleanup retains its retry metadata.
func (s *serviceComponentImpl) StopService(ctx context.Context, req types.StopRequest) (*types.StopResponse, error) {
	var resp types.StopResponse
	cluster, err := s.clusterPool.GetClusterByID(ctx, req.ClusterID)
	if err != nil {
		return nil, fmt.Errorf("fail to get cluster, error: %v ", err)
	}

	svc, err := cluster.KnativeClient.ServingV1().Services(s.k8sNameSpace).
		Get(ctx, req.SvcName, metav1.GetOptions{})
	if err != nil {
		k8serr := new(k8serrors.StatusError)
		if errors.As(err, &k8serr) {
			if k8serr.Status().Code == http.StatusNotFound {
				// force delete db record for not exist ksvc
				dberr := s.serviceStore.Delete(ctx, cluster.ID, req.SvcName)
				if dberr != nil && !errors.Is(dberr, sql.ErrNoRows) {
					slog.ErrorContext(ctx, "clean db record %s failed, error: %v", req.SvcName, dberr)
				}

				slog.Info("stop service skip,service not exist", slog.String("svc_name", req.SvcName), slog.Any("k8s_err", k8serr))
				resp.Code = 0
				resp.Message = "skip,service not exist"
				return &resp, nil
			}
		}
		resp.Code = -1
		resp.Message = "failed to get service status"
		return &resp, fmt.Errorf("cannot get service info, error: %v", err)
	}

	if svc == nil {
		resp.Code = 0
		resp.Message = "service not exist"
		return &resp, nil
	}
	// get deploy task id from annotation
	taskIDStr := svc.Annotations[KeyTaskID]
	taskID, err := strconv.ParseInt(taskIDStr, 10, 64)
	if err != nil {
		slog.Warn("failed to convert deploy task id in stop service", slog.Any("service", svc.Name),
			slog.Any("deploy_task_id", taskIDStr), slog.Any("error", err))
	}
	// Preserve the service annotations until dependent resources have been cleaned up successfully.
	err = s.RemoveWorkset(ctx, *cluster, svc)
	if err != nil {
		resp.Code = -1
		resp.Message = "failed to remove workset pod"
		return &resp, fmt.Errorf("failed to remove workset pod, error: %v", err)
	}
	err = s.removeServiceForcely(ctx, cluster, req.SvcName)
	if err != nil {
		resp.Code = -1
		resp.Message = "failed to delete service"
		return &resp, fmt.Errorf("cannot delete service,error: %v", err)
	}
	// K8s workloads are removed at this point: report freed capacity now so
	// new deploys can pass the resource pre-check without waiting for the
	// next periodic heartbeat. DB record deletion below must not block it.
	s.reportFreedResource(req.ClusterID, req.SvcName, types.HeartbeatReasonStopService)

	err = s.deleteKServiceWithEvent(ctx, req.SvcName, cluster.ID, taskID)
	if err != nil {
		resp.Code = -1
		resp.Message = "failed to delete service"
		return &resp, fmt.Errorf("cannot delete service info from db, error: %v", err)
	}
	return &resp, nil
}

// UpdateService
func (s *serviceComponentImpl) UpdateService(ctx context.Context, req types.ModelUpdateRequest) (*types.ModelUpdateResponse, error) {
	var resp types.ModelUpdateResponse
	cluster, err := s.clusterPool.GetClusterByID(ctx, req.ClusterID)
	if err != nil {
		return nil, fmt.Errorf("fail to get cluster, error: %v ", err)
	}

	svc, err := cluster.KnativeClient.ServingV1().Services(s.k8sNameSpace).
		Get(ctx, req.SvcName, metav1.GetOptions{})
	if err != nil {
		k8serr := new(k8serrors.StatusError)
		if errors.As(err, &k8serr) {
			if k8serr.Status().Code == http.StatusNotFound {
				resp.Code = 0
				resp.Message = "skipped, service not exist"
				return &resp, nil
			}
		}
		resp.Code = -1
		resp.Message = "failed to get service status"
		return &resp, fmt.Errorf("cannot get service info, error: %v", err)
	}

	if svc == nil {
		resp.Code = 0
		resp.Message = "service not exist"
		return &resp, nil
	}
	if err := checkModelUpdate(svc); err != nil {
		return nil, err
	}
	// Update Image
	containerImg := path.Join(s.modelDockerRegBase, req.ImageID)
	svc.Spec.Template.Spec.Containers[0].Image = containerImg
	// Update env
	environments := []corev1.EnvVar{}
	if req.Env != nil {
		// generate env
		for key, value := range req.Env {
			environments = append(environments, corev1.EnvVar{Name: key, Value: value})
		}
		svc.Spec.Template.Spec.Containers[0].Env = environments
	}
	// Update CPU and Memory requests and limits
	hardware := req.Hardware
	deployExt := types.DeployExtend{
		NodeAffinity: req.NodeAffinity,
		Tolerations:  req.Tolerations,
	}
	genRes, err := rcommon.GenerateResources(rtypes.ResourceGeneratorParams{
		Hardware:  hardware,
		Nodes:     req.Nodes,
		DeployExt: deployExt,
		Config:    s.env,
	})
	if err != nil {
		return nil, err
	}
	resReq, nodeSelector, nodeAffinity := genRes.ResourceRequirements, genRes.NodeSelector, genRes.NodeAffinity
	resources := corev1.ResourceRequirements{
		Limits:   resReq,
		Requests: resReq,
	}
	svc.Spec.Template.Spec.Containers[0].Resources = resources
	svc.Spec.Template.Spec.NodeSelector = nodeSelector
	// merge node affinity
	if nodeAffinity != nil {
		nodeutils.FillAffinity(&svc.Spec.Template.Spec.Affinity, nodeAffinity)
	}

	if len(genRes.Tolerations) > 0 {
		svc.Spec.Template.Spec.Tolerations = genRes.Tolerations
	}
	// Update replica
	svc.Spec.Template.Annotations["autoscaling.knative.dev/min-scale"] = strconv.Itoa(req.MinReplica)
	svc.Spec.Template.Annotations["autoscaling.knative.dev/max-scale"] = strconv.Itoa(req.MaxReplica)

	_, err = cluster.KnativeClient.ServingV1().Services(s.k8sNameSpace).Update(ctx, svc, metav1.UpdateOptions{})
	if err != nil {
		resp.Code = -1
		resp.Message = "failed to update service"
		return &resp, fmt.Errorf("cannot update service, error: %v", err)
	}
	return &resp, nil
}

func (s *serviceComponentImpl) PurgeService(ctx context.Context, req types.PurgeRequest) (*types.PurgeResponse, error) {
	var resp types.PurgeResponse
	cluster, err := s.clusterPool.GetClusterByID(ctx, req.ClusterID)
	if err != nil {
		return nil, fmt.Errorf("fail to get cluster, error: %v ", err)
	}
	ksvc, err := cluster.KnativeClient.ServingV1().Services(s.k8sNameSpace).
		Get(ctx, req.SvcName, metav1.GetOptions{})
	if err != nil {
		if !k8serrors.IsNotFound(err) {
			slog.Error("cannot get service info, abort service purge", slog.String("svc_name", req.SvcName), slog.Any("error", err))
			resp.Code = -1
			resp.Message = "failed to get service status"
			return &resp, fmt.Errorf("cannot get service info, error: %v", err)
		}
		slog.Info("service not exist", slog.String("svc_name", req.SvcName), slog.Any("k8s_err", err))
	} else if ksvc != nil {
		// 1 clean up workset pod before removing the Knative service so retries retain its annotations
		err = s.RemoveWorkset(ctx, *cluster, ksvc)
		if err != nil {
			resp.Code = -1
			resp.Message = "failed to remove workset pod"
			return &resp, fmt.Errorf("failed to remove workset pod, error: %v", err)
		}
		// 2 delete service
		err = s.removeServiceForcely(ctx, cluster, req.SvcName)
		if err != nil {
			resp.Code = -1
			resp.Message = "failed to remove service"
			return &resp, fmt.Errorf("failed to remove service, error: %v", err)
		}
	}
	// 3 clean up pvc
	if cluster.StorageClass != "" && req.DeployType == types.FinetuneType {
		err = cluster.Client.CoreV1().PersistentVolumeClaims(s.k8sNameSpace).Delete(ctx, req.SvcName, metav1.DeleteOptions{})
		if err != nil && !k8serrors.IsNotFound(err) {
			resp.Code = -1
			resp.Message = "failed to remove pvc"
			return &resp, fmt.Errorf("failed to remove pvc, error: %v", err)
		}
	}
	// service, pvc and workset are all removed now: report freed capacity so
	// it becomes visible without waiting for the next periodic heartbeat
	s.reportFreedResource(req.ClusterID, req.SvcName, types.HeartbeatReasonPurgeService)

	return &resp, nil
}

// GetServiceInfo
func (s *serviceComponentImpl) GetServiceInfo(ctx context.Context, req types.ServiceRequest) (*types.ServiceInfoResponse, error) {
	var resp types.ServiceInfoResponse
	svc, err := s.serviceStore.Get(ctx, req.ServiceName, req.ClusterID)
	if err != nil {
		return nil, err
	}
	resp.ServiceName = svc.Name
	for _, v := range svc.Instances {
		resp.PodNames = append(resp.PodNames, v.Name)
	}
	return &resp, nil
}

func isSpaceTask(ksvc *database.KnativeService) bool {
	return spaceAdmissionEnabled && ksvc.DeployType == types.SpaceType && ksvc.TaskID > 0 && ksvc.DeployID > 0
}

// A task-bound Space can be written concurrently by the request, service
// informer and pod informer. Emit events only for accepted writes.
func (s *serviceComponentImpl) storeNewService(ctx context.Context, ksvc *database.KnativeService, placeholder bool) (bool, error) {
	if isSpaceTask(ksvc) {
		saved, err := s.serviceStore.UpsertForTask(ctx, ksvc, placeholder)
		if err != nil || !saved {
			return false, err
		}
	} else if err := s.serviceStore.Add(ctx, ksvc); err != nil {
		return false, err
	}
	createEvent := types.ServiceEvent{
		ServiceName: ksvc.Name,
		Status:      ksvc.Code,
		Endpoint:    ksvc.Endpoint,
		Reason:      "create",
		TaskID:      ksvc.TaskID,
		ClusterNode: ksvc.ClusterNode,
		QueueName:   ksvc.QueueName,
	}
	s.pushEvent(types.RunnerServiceCreate, createEvent, ksvc.ClusterID)
	return true, nil
}

func (s *serviceComponentImpl) updateKServiceWithEvent(ctx context.Context, ksvc *database.KnativeService, status types.StatusResponse, taskChanged bool) (bool, error) {
	notify := taskChanged || ksvc.Code != status.Code || status.Message != ""
	ksvc.Code = status.Code
	if isSpaceTask(ksvc) {
		saved, err := s.serviceStore.UpsertForTask(ctx, ksvc, false)
		if err != nil || !saved {
			return false, err
		}
	} else if err := s.serviceStore.Update(ctx, ksvc); err != nil {
		return false, err
	}
	if notify {
		updateEvent := types.ServiceEvent{
			ServiceName: ksvc.Name,
			Status:      status.Code,
			Endpoint:    ksvc.Endpoint,
			Message:     status.Message,
			Reason:      status.Reason,
			TaskID:      ksvc.TaskID,
			ClusterNode: ksvc.ClusterNode,
			QueueName:   ksvc.QueueName,
			Instances:   ksvc.Instances,
		}
		s.pushEvent(types.RunnerServiceChange, updateEvent, ksvc.ClusterID)
	}

	return true, nil
}

// Delete service, just mark the service as stopped and push event for inside mode
func (s *serviceComponentImpl) deleteKServiceWithEvent(ctx context.Context, ksvcName, clusterID string, taskID int64) error {
	stopEvent := types.ServiceEvent{
		ServiceName: ksvcName,
		Status:      common.Stopped,
		TaskID:      taskID,
	}
	s.pushEvent(types.RunnerServiceStop, stopEvent, clusterID)

	service, _ := s.serviceStore.Get(ctx, ksvcName, clusterID)

	err := s.serviceStore.Delete(ctx, clusterID, ksvcName)
	if err != nil {
		return fmt.Errorf("failed to delete kservice %s error: %w", ksvcName, err)
	}

	if nil != service {
		s.reportServiceLog(types.KsvcDeleted.String(), service, nil, nil)
	}
	return nil
}

func (s *serviceComponentImpl) pushEvent(eventType types.WebHookEventType, svcStatuEvent types.ServiceEvent, clusterID string) {
	event := &types.WebHookSendEvent{
		WebHookHeader: types.WebHookHeader{
			EventType: eventType,
			EventTime: time.Now().Unix(),
			ClusterID: clusterID,
			DataType:  types.WebHookDataTypeObject,
		},
		Data: svcStatuEvent,
	}
	slog.Debug("push deploy event", slog.Any("event", svcStatuEvent))
	go func() {
		err := rcommon.Push(s.env.Runner.WebHookEndpoint, s.env.APIToken, event)
		if err != nil {
			slog.Error("failed to push knative service event",
				slog.Any("eventType", eventType),
				slog.Any("svcStatuEvent", svcStatuEvent),
				slog.Any("error", err))
		}
	}()
}

func (s *serviceComponentImpl) PodExist(ctx context.Context, cluster *cluster.Cluster, podName string) (bool, error) {
	_, err := cluster.Client.CoreV1().Pods(s.k8sNameSpace).Get(ctx, podName, metav1.GetOptions{})
	if err != nil {
		k8serr := new(k8serrors.StatusError)
		if errors.As(err, &k8serr) {
			if k8serr.Status().Code == http.StatusNotFound {
				return false, nil
			}
		}
		return false, fmt.Errorf("get pod %s/%s from cluster, error: %w", s.k8sNameSpace, podName, err)
	}
	return true, nil
}

func (s *serviceComponentImpl) GetPodLogsFromDB(ctx context.Context, cluster *cluster.Cluster, podName, svcName string) (string, error) {
	logReq := database.DeployLog{
		ClusterID: cluster.ID,
		SvcName:   svcName,
		PodName:   podName,
	}
	deployLog, err := s.deployLogStore.GetDeployLogs(ctx, logReq)
	if err != nil {
		return "", fmt.Errorf("failed to get svc %s/%s pod %s/%s log from db, error: %w", s.k8sNameSpace, svcName, s.k8sNameSpace, podName, err)
	}
	return deployLog.UserContainerLog, nil
}

func (s *serviceComponentImpl) reportServiceLog(msg string, ksvc *database.KnativeService, podInfo *corev1.Pod, statusRes *types.StatusResponse) {
	message := fmt.Sprintf("%s ksvc statue: %s", msg, ksvc.Status)
	if statusRes != nil && statusRes.Message != "" && statusRes.Reason != "" {
		message = fmt.Sprintf(
			"%s, deploy status: %d, pod msg: %s, pod reason: %s",
			message,
			statusRes.Code,
			statusRes.Message,
			statusRes.Reason,
		)
	}

	logEntry := types.LogEntry{
		Message:  message,
		Stage:    types.StageDeploy,
		Step:     types.StepDeployRunning,
		DeployID: strconv.FormatInt(ksvc.DeployID, 10),
		Labels: map[string]string{
			types.LogLabelTypeKey:       types.LogLabelDeploy,
			types.LogLabelKeyClusterID:  ksvc.ClusterID,
			types.StreamKeyDeployType:   strconv.Itoa(ksvc.DeployType),
			types.StreamKeyDeployTypeID: strconv.FormatInt(ksvc.ID, 10),
			types.StreamKeyDeployTaskID: strconv.FormatInt(ksvc.TaskID, 10),
		},
		PodInfo: &types.PodInfo{
			ServiceName: ksvc.Name,
		},
	}
	if nil != podInfo {
		logEntry.PodInfo.Namespace = podInfo.Namespace
		logEntry.PodInfo.PodName = podInfo.Name
		logEntry.PodInfo.Phase = podInfo.Status.Phase
		logEntry.PodInfo.PodUID = string(podInfo.UID)
		logEntry.PodInfo.ContainerName = podInfo.Spec.Containers[0].Name
		logEntry.PodInfo.Labels = podInfo.Labels
	}
	s.logReporter.Report(logEntry)
}

func (s *serviceComponentImpl) CreateRevisions(ctx context.Context, req types.CreateRevisionReq) error {
	cluster, err := s.clusterPool.GetClusterByID(ctx, req.ClusterID)
	if err != nil {
		slog.ErrorContext(ctx, "fail to get cluster", slog.String("svcName", req.SvcName), slog.String("clusterID", req.ClusterID), slog.Any("error", err))
		return fmt.Errorf("fail to get cluster, error %v ", err)
	}

	ksvc, err := getServices(ctx, cluster, s.k8sNameSpace, req.SvcName)
	if err != nil {
		slog.ErrorContext(ctx, "fail to get service", slog.String("svcName", req.SvcName), slog.String("clusterID", req.ClusterID), slog.Any("error", err))
		return err
	}

	if err := checkModelUpdate(ksvc); err != nil {
		return err
	}
	maxScale, ok := ksvc.Spec.Template.Annotations[KeyMaxScale]
	if !ok {
		return errorx.ErrRunnerGetMaxScaleFailed
	}
	maxScaleInt, err := strconv.Atoi(maxScale)
	if err != nil {
		slog.ErrorContext(ctx, "fail to parse max scale %s, error %v ", maxScale, err)
		return errorx.ErrRunnerGetMaxScaleFailed
	}

	revisionList, err := getRevisionList(ctx, cluster, s.k8sNameSpace, req.SvcName)
	if err != nil {
		slog.ErrorContext(ctx, "fail to list revisions %s, error %v ", req.SvcName, err)
		return errorx.ErrRunnerGetMaxScaleFailed
	}

	totalReadyRev := 0
	duplicateRev := ""
	for _, rev := range revisionList.Items {
		if rev.IsReady() {
			if isRevisionDeleted(&rev) {
				continue
			}
			totalReadyRev++
		}
		if rev.Labels != nil && rev.Labels[CommitId] == req.Commit {
			duplicateRev = rev.Name
			break
		}
	}

	// check if max revision number exceeds the max replica number
	if totalReadyRev >= maxScaleInt {
		slog.ErrorContext(ctx, "max ready revision number exceeds the max replica number", slog.Any("maxScaleInt", maxScaleInt), slog.Any("totalReadyRev", totalReadyRev))
		return errorx.ErrRunnerMaxRevision
	}

	if duplicateRev != "" {
		slog.InfoContext(ctx, "revision with commit %s already exists (rev: %s), skip deployment", slog.Any("commit", req.Commit), slog.Any("duplicateRev", duplicateRev))
		return errorx.ErrRunnerDuplicateRevision
	}

	s.detachModelCache(ctx, ksvc)
	ksvc.Spec.Template.Spec.GetContainer().Env = append(ksvc.Spec.Template.Spec.GetContainer().Env, corev1.EnvVar{
		Name:  "REVISION",
		Value: req.Commit,
	})
	ksvc.Spec.Template.Labels[CommitId] = req.Commit
	// enable automatic revision cleanup (enabled by default, this line makes it explicit)
	ksvc.Annotations["serving.knative.dev/revisionRetentionPolicy"] = "automatic"
	// keep maxScaleInt revisions
	ksvc.Annotations["serving.knative.dev/maxRetainedRevisions"] = "2"

	traffic := []v1.TrafficTarget{}
	if req.InitialTraffic == 100 {
		traffic = append(traffic, v1.TrafficTarget{
			Percent: utils.Int64Ptr(int64(req.InitialTraffic)),
		})
	} else {
		remainPercent := int64(100 - req.InitialTraffic)
		traffic = append(traffic, v1.TrafficTarget{
			Percent: utils.Int64Ptr(int64(req.InitialTraffic)),
		})

		revisionName := getKsvcMaxPercentRevisionName(ksvc)

		traffic = append(traffic, v1.TrafficTarget{
			LatestRevision: utils.BoolPtr(false),
			Percent:        utils.Int64Ptr(remainPercent),
			RevisionName:   revisionName,
		})
	}
	ksvc.Spec.Traffic = traffic

	_, err = cluster.KnativeClient.ServingV1().Services(s.k8sNameSpace).Update(ctx, ksvc, metav1.UpdateOptions{})

	return err
}

func getKsvcMaxPercentRevisionName(ksvc *v1.Service) string {
	var maxPercent int64 = 0
	revisionName := ""
	for _, t := range ksvc.Status.Traffic {
		if t.Percent != nil && *t.Percent > maxPercent && t.RevisionName != "" {
			maxPercent = *t.Percent
			revisionName = t.RevisionName
		}
	}

	if revisionName != "" {
		return revisionName
	}

	return ksvc.Status.LatestReadyRevisionName
}

func (s *serviceComponentImpl) SetVersionsTraffic(ctx context.Context, clusterId string, svcName string, req []types.TrafficReq) error {
	cluster, err := s.clusterPool.GetClusterByID(ctx, clusterId)
	if err != nil {
		slog.ErrorContext(ctx, "fail to get cluster", slog.String("svcName", svcName), slog.String("clusterID", clusterId), slog.Any("error", err))
		return fmt.Errorf("fail to get cluster, error %v ", err)
	}

	ksvc, err := getServices(ctx, cluster, s.k8sNameSpace, svcName)
	if err != nil {
		slog.ErrorContext(ctx, "fail to get service", slog.String("svcName", svcName), slog.String("clusterID", clusterId), slog.Any("error", err))
		return fmt.Errorf("fail to get service %s, error %v ", svcName, err)
	}

	if err := checkModelUpdate(ksvc); err != nil {
		return err
	}
	revisionList, err := getRevisionList(ctx, cluster, s.k8sNameSpace, svcName)
	if err != nil {
		slog.ErrorContext(ctx, "fail to get revisions", slog.String("svcName", svcName), slog.String("clusterID", clusterId), slog.Any("error", err))
		return fmt.Errorf("fail to get revisions %s, error %v ", svcName, err)
	}

	commitToRevisionMap, err := buildCommitRevisionMap(revisionList)
	if err != nil {
		slog.ErrorContext(ctx, "fail to build commit revision map", slog.String("svcName", svcName), slog.String("clusterID", clusterId), slog.Any("error", err))
		return fmt.Errorf("fail to build commit revision map, error %w", err)
	}

	if err := validateTrafficReqByCommit(ctx, req, commitToRevisionMap); err != nil {
		slog.ErrorContext(ctx, "invalid traffic req", slog.String("svcName", svcName), slog.Any("error", err))
		return err
	}

	trafficTargets, err := buildTrafficTargetsByCommit(ctx, req, commitToRevisionMap)
	if err != nil {
		slog.ErrorContext(ctx, "fail to build traffic targets", slog.String("svcName", svcName), slog.String("clusterID", clusterId), slog.Any("error", err))
		return fmt.Errorf("fail to build traffic targets, error %w", err)
	}
	ksvc.Spec.Traffic = trafficTargets
	_, err = cluster.KnativeClient.ServingV1().Services(s.k8sNameSpace).Update(ctx, ksvc, metav1.UpdateOptions{})
	if err != nil {
		slog.ErrorContext(ctx, "fail to update service", slog.String("svcName", svcName), slog.String("clusterID", clusterId), slog.Any("error", err))
		return fmt.Errorf("fail to update service %s, error %v ", svcName, err)
	}

	return nil
}

func (s *serviceComponentImpl) ListVersions(ctx context.Context, clusterId string, svcName string) ([]types.KsvcRevisionInfo, error) {
	revisionList, err := s.revisionStore.ListRevisions(ctx, svcName)
	if err != nil {
		slog.ErrorContext(ctx, "fail to get revisions", slog.String("svcName", svcName), slog.Any("error", err))
		return nil, fmt.Errorf("fail to get revisions %s, error %v ", svcName, err)
	}

	var result = []types.KsvcRevisionInfo{}
	for _, rev := range revisionList {
		result = append(result, types.KsvcRevisionInfo{
			RevisionName:   rev.RevisionName,
			TrafficPercent: rev.TrafficPercent,
			IsReady:        rev.IsReady,
			Message:        rev.Message,
			Reason:         rev.Reason,
			Commit:         rev.CommitID,
			CreateTime:     rev.CreateTime,
		})
	}
	return result, nil
}

func (s *serviceComponentImpl) DeleteKsvcVersion(ctx context.Context, clusterId string, svcName string, commitID string) error {
	cluster, err := s.clusterPool.GetClusterByID(ctx, clusterId)
	if err != nil {
		slog.ErrorContext(ctx, "fail to get cluster", slog.String("svcName", svcName), slog.String("clusterID", clusterId), slog.Any("error", err))
		return fmt.Errorf("fail to get cluster, error %v ", err)
	}

	rev, err := s.revisionStore.QueryRevision(ctx, svcName, commitID)
	if err != nil {
		slog.ErrorContext(ctx, "fail to get revision", slog.String("svcName", svcName), slog.String("commitID", commitID), slog.Any("error", err))
		return err
	}
	ksvc, err := getServices(ctx, cluster, s.k8sNameSpace, svcName)
	if err != nil {
		slog.ErrorContext(ctx, "fail to get service", slog.String("svcName", svcName), slog.String("clusterID", clusterId), slog.Any("error", err))
		return errorx.ErrDeployNotFoundErr
	}

	if err := checkModelUpdate(ksvc); err != nil {
		return err
	}
	hasOtherRevision := false
	for _, item := range ksvc.Spec.Traffic {
		if item.RevisionName != rev.RevisionName {
			hasOtherRevision = true
			break
		}
	}

	if !hasOtherRevision {
		slog.ErrorContext(ctx, "no other valid revision, can not delete", slog.String("delRevision", rev.RevisionName))
		return errorx.ErrNoOtherValidRevision
	}

	newTraffic, isValid := TrafficFixAlgorithm(ksvc.Spec.Traffic, rev.RevisionName)
	if !isValid {
		slog.ErrorContext(ctx, "traffic fix failed", slog.String("svcName", svcName))
		return fmt.Errorf("traffic fix for %s failed", svcName)
	}
	ksvc.Spec.Traffic = newTraffic
	_, err = cluster.KnativeClient.ServingV1().Services(s.k8sNameSpace).Update(ctx, ksvc, metav1.UpdateOptions{})
	if err != nil {
		slog.ErrorContext(ctx, "fail to update service", slog.String("svcName", svcName), slog.String("clusterID", clusterId), slog.Any("error", err))
		return fmt.Errorf("fail to update service %s, error %v ", svcName, err)
	}

	revision, err := cluster.KnativeClient.
		ServingV1().
		Revisions(s.k8sNameSpace).
		Get(ctx, rev.RevisionName, metav1.GetOptions{})
	if err != nil {
		slog.ErrorContext(ctx, "fail to get revision", slog.String("svcName", svcName), slog.String("clusterID", clusterId), slog.Any("error", err))
		return err
	}

	if revision.Annotations == nil {
		revision.Annotations = map[string]string{}
	}
	revision.Annotations[RevisionState] = "deleted"

	_, err = cluster.KnativeClient.
		ServingV1().
		Revisions(s.k8sNameSpace).
		Update(ctx, revision, metav1.UpdateOptions{})
	if err != nil {
		slog.ErrorContext(ctx, "fail to update revision", slog.String("svcName", svcName), slog.String("clusterID", clusterId), slog.Any("error", err))
		return err
	}
	return nil
}
