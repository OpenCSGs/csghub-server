package component

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	sched "opencsg.com/csghub-server/runner/component/kube_scheduler"

	"opencsg.com/csghub-server/component/reporter"

	v1alpha1 "github.com/argoproj/argo-workflows/v3/pkg/apis/workflow/v1alpha1"
	"opencsg.com/csghub-server/builder/deploy/cluster"
	"opencsg.com/csghub-server/common/config"
	ctypes "opencsg.com/csghub-server/common/types"
	embed "opencsg.com/csghub-server/docker/spaces/builder"
	rcommon "opencsg.com/csghub-server/runner/common"
	"opencsg.com/csghub-server/runner/types"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/util/retry"
	"k8s.io/utils/ptr"
)

const (
	WORK_META_DATA = "work_meta_data"
)

var (
	kanikoCachePVC string = "imagebuilder-pvc-kaniko-cache"

	initContainerType  string = "init-repo"
	buildContainerType string = "build"
)

type ImagebuilderComponent interface {
	Build(ctx context.Context, req ctypes.ImageBuilderRequest) error
	Stop(ctx context.Context, req ctypes.ImageBuildStopReq) error
}

type imagebuilderComponentImpl struct {
	config      *config.Config
	clusterPool cluster.Pool
	logReporter reporter.LogCollector
}

func NewImagebuilderComponent(ctx context.Context,
	config *config.Config,
	clusterPool cluster.Pool,
	logReporter reporter.LogCollector) (ImagebuilderComponent, error) {
	ibc := &imagebuilderComponentImpl{
		config:      config,
		clusterPool: clusterPool,
		logReporter: logReporter,
	}

	if clusterPool == nil || config == nil || config.Cluster.SpaceNamespace == "" {
		return ibc, nil
	}
	for _, cl := range clusterPool.GetAllCluster() {
		if cl != nil && cl.Client != nil && cl.ArgoClient != nil {
			go ibc.workInformer(ctx, cl)
		}
	}
	return ibc, nil
}

func (ibc *imagebuilderComponentImpl) buildCluster(ctx context.Context, id string) (*cluster.Cluster, error) {
	cl, err := ibc.clusterPool.GetClusterByID(ctx, id)
	if err != nil || cl == nil || cl.Client == nil || cl.ArgoClient == nil {
		return nil, errors.New("Space build cluster unavailable")
	}
	return cl, nil
}

func (ibc *imagebuilderComponentImpl) Build(ctx context.Context, req ctypes.ImageBuilderRequest) error {
	if err := validateSpaceBuild(req); err != nil {
		return err
	}
	cluster, err := ibc.buildCluster(ctx, req.ClusterID)
	if err != nil {
		return err
	}
	if err := ensureBuildConfigMaps(ctx, cluster.Client, ibc.config.Cluster.SpaceNamespace); err != nil {
		return err
	}
	ibc.pushLog(req.DeployId, strconv.FormatInt(req.TaskId, 10), ctypes.StagePreBuild, ctypes.StepInitializing, "start to build image workflow")

	if len(strings.TrimSpace(cluster.StorageClass)) > 0 {
		err = ibc.newPersistentVolumeClaim(ctx, cluster, kanikoCachePVC)
		if err != nil {
			return fmt.Errorf("failed to create pvc: %w", err)
		}
	}

	// Do not duplicate clone credentials or other request fields in annotations.
	workMeta, err := json.Marshal(buildIdentity{
		DeployID: req.DeployId, TaskID: req.TaskId, RepoID: req.RepoId,
		OrgName: req.OrgName, SpaceName: req.SpaceName, CommitSHA: req.LastCommitID,
	})
	if err != nil {
		return fmt.Errorf("failed to marshal imagebuilder work: %w", err)
	}

	createWorkflowName := ibc.generateWorkName(req.OrgName, req.SpaceName, req.DeployId, fmt.Sprintf("%d", req.TaskId))

	wft, err := wfTemplateForImageBuilder(ibc.config, req, cluster.StorageClass, createWorkflowName)
	if err != nil {
		slog.ErrorContext(ctx, "failed to create imagebuilder workflow template", "err", err)
		return fmt.Errorf("failed to create imagebuilder workflow template: %w", err)
	}

	wft.Annotations = map[string]string{
		WORK_META_DATA: string(workMeta),
	}

	return ibc.submitBuild(ctx, cluster, wft)
}

// buildIdentity also decodes annotations on workflows submitted before upgrade.
type buildIdentity struct {
	DeployID  string `json:"deploy_id"`
	TaskID    int64  `json:"task_id"`
	RepoID    int64  `json:"repo_id"`
	OrgName   string `json:"org_name"`
	SpaceName string `json:"space_name"`
	CommitSHA string `json:"last_commit_id"`
}

// Stop deletes a build workflow; an already removed workflow is an idempotent success.
func (ibc *imagebuilderComponentImpl) Stop(ctx context.Context, req ctypes.ImageBuildStopReq) error {
	cluster, err := ibc.buildCluster(ctx, req.ClusterID)
	if err != nil {
		return err
	}
	wfName := ibc.generateWorkName(req.OrgName, req.SpaceName, req.DeployId, req.TaskId)
	return deleteWorkflowInArgo(ctx, cluster.ArgoClient.ArgoprojV1alpha1().Workflows(ibc.config.Cluster.SpaceNamespace), wfName)
}

// Observer registration is independent of live authorization. Only reconcile
// the templates on the verified cluster selected for this build.
func ensureBuildConfigMaps(ctx context.Context, client kubernetes.Interface, namespace string) error {
	for _, cfg := range types.ConfigMapFiles {
		data, err := embed.ImagebuilderFs.ReadFile(cfg.FileName)
		if err != nil {
			return fmt.Errorf("read build template %s: %w", cfg.FileName, err)
		}
		cm := types.CMConfig{Namespace: namespace, CmName: cfg.ConfigMapName, DataKey: cfg.FileName, FileContent: data}
		if err := createOrUpdateConfigMap(ctx, client, cm); err != nil {
			return fmt.Errorf("prepare build template %s: %w", cfg.FileName, err)
		}
	}
	return nil
}

func (ibc *imagebuilderComponentImpl) workInformer(ctx context.Context, cluster *cluster.Cluster) {
	labelSelector := "workflow-scope=imagebuilder"

	handle := func(obj any) {
		if tombstone, ok := obj.(cache.DeletedFinalStateUnknown); ok {
			obj = tombstone.Obj
		}
		wf, ok := obj.(*v1alpha1.Workflow)
		if !ok || wf == nil {
			return
		}
		workMeta, err := identityFromWorkflow(wf)
		if err != nil {
			slog.ErrorContext(ctx, "invalid imagebuilder workflow metadata", "work_name", wf.Name)
			return
		}
		ibc.addKServiceWithEvent(ctypes.RunnerBuilderChange, buildResult(wf, workMeta))
	}
	eventHandler := cache.ResourceEventHandlerFuncs{
		AddFunc:    handle,
		UpdateFunc: func(_, obj any) { handle(obj) },
		DeleteFunc: handle,
	}

	runBuildInformer(ctx, cluster.ArgoClient, ibc.config.Cluster.SpaceNamespace, labelSelector, eventHandler)
}

func wfTemplateForImageBuilder(cfg *config.Config, params ctypes.ImageBuilderRequest, storeClass, workName string) (*v1alpha1.Workflow, error) {
	labels := map[string]string{
		"workflow-scope":             "imagebuilder",
		ctypes.LogLabelTypeKey:       ctypes.LogLabelImageBuilder,
		ctypes.StreamKeyDeployID:     params.DeployId,
		ctypes.StreamKeyDeployTaskID: strconv.FormatInt(params.TaskId, 10),
	}

	wfTemplate := &v1alpha1.Workflow{
		ObjectMeta: metav1.ObjectMeta{
			GenerateName: "imagebuilder-",
			Name:         workName,
			Labels:       labels,
		},
		Spec: v1alpha1.WorkflowSpec{
			PodMetadata: &v1alpha1.Metadata{
				Labels: labels,
			},
			Entrypoint: "main",
			Templates: []v1alpha1.Template{
				{
					Name: "main",
					Steps: []v1alpha1.ParallelSteps{
						{
							Steps: []v1alpha1.WorkflowStep{
								{
									Name:     "imagebuilder",
									Template: buildContainerType,
								},
							},
						},
					},
				},
				imageBuildStep(cfg, params, storeClass),
			},
		},
	}

	wfTemplate.Spec.TTLStrategy = &v1alpha1.TTLStrategy{
		SecondsAfterSuccess:    ptr.To(int32(cfg.Runner.ImageBuilderJobTTL)),
		SecondsAfterFailure:    ptr.To(int32(cfg.Runner.ImageBuilderJobTTL)),
		SecondsAfterCompletion: ptr.To(int32(cfg.Runner.ImageBuilderJobTTL)),
	}

	wfTemplate.Spec.ImagePullSecrets = []corev1.LocalObjectReference{
		{
			Name: cfg.Space.ImagePullSecret,
		},
	}
	wfTemplate.Spec.ServiceAccountName = cfg.Argo.ServiceAccountName

	// Assignment Scheduler from req params
	applier := sched.NewApplier(params.Scheduler)
	for i := range wfTemplate.Spec.Templates {
		if err := applier.ApplyToArgo(&wfTemplate.Spec.Templates[i]); err != nil {
			return nil, err
		}
	}

	return wfTemplate, nil
}

type imageBuildVolumes struct {
	spec     []corev1.Volume
	checkout []corev1.VolumeMount
	kaniko   []corev1.VolumeMount
}

func buildVolumes(cfg *config.Config, storeClass string) imageBuildVolumes {
	// volumes
	specVolumes := []corev1.Volume{}
	specVolumes = append(specVolumes, corev1.Volume{
		Name: "shared",
		VolumeSource: corev1.VolumeSource{
			EmptyDir: &corev1.EmptyDirVolumeSource{},
		},
	})
	for _, cfg := range types.ConfigMapFiles {
		specVolumes = append(specVolumes, corev1.Volume{
			Name: cfg.VolumeName,
			VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: cfg.ConfigMapName,
					},
				},
			},
		})
	}

	sharedVolumeMount := corev1.VolumeMount{
		Name:      "shared",
		MountPath: "/shared",
	}

	// init container volume mounts
	initContainerVolumeMounts := []corev1.VolumeMount{}
	initContainerVolumeMounts = append(initContainerVolumeMounts, sharedVolumeMount)

	for _, cfg := range types.ConfigMapFiles {
		initContainerVolumeMounts = append(initContainerVolumeMounts, corev1.VolumeMount{
			Name:      cfg.VolumeName,
			MountPath: "/builder/config/" + cfg.FileName,
			SubPath:   cfg.FileName,
			ReadOnly:  cfg.ReadOnly,
		})
	}

	// container volume mounts
	containerVolumeMounts := []corev1.VolumeMount{}
	containerVolumeMounts = append(containerVolumeMounts, sharedVolumeMount, corev1.VolumeMount{
		Name:      "docker-config",
		MountPath: "/kaniko/.docker",
	})

	if storeClass != "" {
		specVolumes = append(specVolumes, corev1.Volume{
			Name: "kaniko-cache",
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
					ClaimName: kanikoCachePVC,
				},
			},
		})

		containerVolumeMounts = append(containerVolumeMounts, corev1.VolumeMount{
			Name:      "kaniko-cache",
			MountPath: "/kaniko-cache",
		})
	}

	specVolumes = append(specVolumes, corev1.Volume{
		Name: "docker-config",
		VolumeSource: corev1.VolumeSource{
			Secret: &corev1.SecretVolumeSource{
				SecretName: cfg.Space.ImagePullSecret,
				Items: []corev1.KeyToPath{
					{
						Key:  ".dockerconfigjson",
						Path: "config.json",
					},
				},
			},
		},
	})

	return imageBuildVolumes{spec: specVolumes, checkout: initContainerVolumeMounts, kaniko: containerVolumeMounts}
}

func imageBuildStep(cfg *config.Config, params ctypes.ImageBuilderRequest, storeClass string) v1alpha1.Template {
	imageName := ctypes.SpaceBuildImageName(params.OrgName, params.SpaceName, params.RepoId, params.LastCommitID)
	imagePath := path.Join(cfg.Space.DockerRegBase, imageName)
	builderArgs := []string{
		"--context=/shared/" + params.SpaceName,
		"--destination=" + imagePath,
		"--build-arg=GIT_IMAGE=" + cfg.Runner.ImageBuilderGitImage,
	}

	if (params.Sdk == ctypes.GRADIO.Name && params.Sdk_version != ctypes.GRADIO.Version) ||
		(params.Sdk == ctypes.STREAMLIT.Name && params.Sdk_version != ctypes.STREAMLIT.Version) {
		// Using old base image 1.0.3 for old spaces, will be removed in the future
		builderArgs = append(builderArgs, "--build-arg=SPACE_BASE_VERSION=1.0.3")
	}

	for _, arg := range cfg.Runner.ImageBuilderKanikoArgs {
		if arg == "" || strings.HasPrefix(arg, "--context") || strings.HasPrefix(arg, "--destination") {
			continue
		}
		builderArgs = append(builderArgs, arg)
	}

	if storeClass != "" {
		builderArgs = append(builderArgs, "--cache=true", "--cache-dir=/kaniko-cache")
	}
	volumes := buildVolumes(cfg, storeClass)
	build := v1alpha1.Template{
		Name:    buildContainerType,
		Volumes: volumes.spec,
		InitContainers: []v1alpha1.UserContainer{
			{
				Container: corev1.Container{
					Name:    initContainerType,
					Image:   cfg.Runner.ImageBuilderGitImage,
					Command: []string{"sh", "-c"},
					Args: []string{
						`sh /builder/config/init.sh "$REPO" "$REPO_NAME" "$USER_NAME" "$SECRET" "$SPACE_URL" "$GIT_REF" "$SDK" "$PYTHON_VERSION" "$HARDWARE" "$DRIVER_VERSION" && cp -r "$REPO/$REPO_NAME/" /shared`,
					},
					SecurityContext: &corev1.SecurityContext{
						RunAsUser: ptr.To(int64(0)),
					},
					Env: []corev1.EnvVar{
						{Name: "REPO", Value: "/builder"},
						{Name: "REPO_NAME", Value: params.SpaceName},
						{Name: "USER_NAME", Value: params.UserId},
						{Name: "SECRET", Value: params.GitAccessToken},
						{Name: "SPACE_URL", Value: params.SpaceURL},
						{Name: "GIT_REF", Value: params.GitRef},
						{Name: "SDK", Value: params.Sdk},
						{Name: "PYTHON_VERSION", Value: params.PythonVersion},
						{Name: "HARDWARE", Value: params.Hardware},
						{Name: "DRIVER_VERSION", Value: params.DriverVersion},
					},
					VolumeMounts: volumes.checkout,
				},
			},
		},
		Container: &corev1.Container{
			Name:         buildContainerType,
			Image:        cfg.Runner.ImageBuilderKanikoImage,
			Command:      []string{"/kaniko/executor"},
			Args:         builderArgs,
			VolumeMounts: volumes.kaniko,
			Env: []corev1.EnvVar{
				{Name: "REPO_NAME", Value: params.SpaceName},
			},
		},
	}
	configureSpaceBuild(&build)
	return build
}

func buildResult(wf *v1alpha1.Workflow, id *buildIdentity) ctypes.ImageBuilderEvent {
	event := ctypes.ImageBuilderEvent{
		DeployId:   id.DeployID,
		TaskId:     id.TaskID,
		Status:     string(wf.Status.Phase),
		ImagetPath: ctypes.SpaceBuildImageName(id.OrgName, id.SpaceName, id.RepoID, id.CommitSHA),
	}
	setSpaceBuildResult(&event, wf, id)
	return event
}

func createOrUpdateConfigMap(ctx context.Context, client kubernetes.Interface, cmc types.CMConfig) error {
	maps := client.CoreV1().ConfigMaps(cmc.Namespace)
	content := string(cmc.FileContent)
	return retry.OnError(retry.DefaultRetry, func(err error) bool {
		return apierrors.IsAlreadyExists(err) || apierrors.IsConflict(err)
	}, func() error {
		cm, err := maps.Get(ctx, cmc.CmName, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			_, err = maps.Create(ctx, &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Name: cmc.CmName},
				Data:       map[string]string{cmc.DataKey: content},
			}, metav1.CreateOptions{})
			return err
		}
		if err != nil || cm.Data[cmc.DataKey] == content {
			return err
		}
		if cm.Data == nil {
			cm.Data = make(map[string]string)
		}
		cm.Data[cmc.DataKey] = content
		_, err = maps.Update(ctx, cm, metav1.UpdateOptions{})
		return err
	})
}

func (ibc *imagebuilderComponentImpl) newPersistentVolumeClaim(ctx context.Context, cluster *cluster.Cluster, pvcName string) error {
	// Check if it already exists
	slog.InfoContext(ctx, "check pvc for imagebuilder", slog.String("pvc", pvcName), slog.String("storageClass", cluster.StorageClass), slog.Any("storage len", len(cluster.StorageClass)))
	_, err := cluster.Client.CoreV1().PersistentVolumeClaims(ibc.config.Cluster.SpaceNamespace).Get(ctx, pvcName, metav1.GetOptions{})
	if err == nil {
		return nil
	}

	slog.InfoContext(ctx, "create pvc for imagebuilder", slog.String("pvc", pvcName), slog.String("storageClass", cluster.StorageClass), slog.Any("storage len", len(cluster.StorageClass)))
	storage, err := resource.ParseQuantity("50Gi")
	if err != nil {
		return err
	}

	pvc := corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      pvcName,
			Namespace: ibc.config.Cluster.SpaceNamespace,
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
	_, err = cluster.Client.CoreV1().PersistentVolumeClaims(ibc.config.Cluster.SpaceNamespace).Create(ctx, &pvc, metav1.CreateOptions{})
	return err
}

func identityFromWorkflow(wf *v1alpha1.Workflow) (*buildIdentity, error) {
	meta := wf.Annotations[WORK_META_DATA]
	var workMeta buildIdentity
	err := json.Unmarshal([]byte(meta), &workMeta)
	if err != nil {
		return nil, err
	}
	return &workMeta, nil
}

func (ibc *imagebuilderComponentImpl) pushLog(deployId string, taskId string, stage ctypes.Stage, step ctypes.Step, log string) {
	entry := ctypes.LogEntry{
		Message:  log,
		Stage:    stage,
		Step:     step,
		DeployID: deployId,
		Labels: map[string]string{
			ctypes.LogLabelTypeKey:       ctypes.LogLabelImageBuilder,
			ctypes.StreamKeyDeployID:     deployId,
			ctypes.StreamKeyDeployTaskID: taskId,
		},
		PodInfo: &ctypes.PodInfo{},
	}
	ibc.logReporter.Report(entry)
}

func (ibc *imagebuilderComponentImpl) addKServiceWithEvent(eventType ctypes.WebHookEventType, data ctypes.ImageBuilderEvent) {
	event := &ctypes.WebHookSendEvent{
		WebHookHeader: ctypes.WebHookHeader{
			EventType: eventType,
			EventTime: time.Now().Unix(),
			DataType:  ctypes.WebHookDataTypeObject,
		},
		Data: data,
	}

	go func() {
		err := rcommon.Push(ibc.config.Runner.WebHookEndpoint, ibc.config.APIToken, event)
		if err != nil {
			slog.Error("failed to push imagebuilder service status event", slog.Any("error", err))
		}
	}()
}

func (ibc *imagebuilderComponentImpl) generateWorkName(orgName, spaceName, deployId, taskID string) string {
	if orgName == "" {
		orgName = "default"
	}
	if spaceName == "" {
		spaceName = "default"
	}

	clean := func(s string) string {
		// Convert to lowercase
		s = strings.ToLower(s)
		// Replace non-allowed characters with hyphens
		re := regexp.MustCompile(`[^a-z0-9-]`)
		s = re.ReplaceAllString(s, "-")
		// Merge consecutive hyphens
		re = regexp.MustCompile(`-+`)
		s = re.ReplaceAllString(s, "-")
		// Remove leading and trailing hyphens
		return strings.Trim(s, "-")
	}

	orgName = clean(orgName)
	spaceName = clean(spaceName)
	if len(orgName) > 8 {
		orgName = orgName[:8]
	}

	if len(spaceName) > 8 {
		spaceName = spaceName[:8]
	}

	baseName := fmt.Sprintf("sib-%s-%s-%s-%s", orgName, spaceName, deployId, taskID)
	if len(baseName) > 63 {
		baseName = baseName[:63]
	}
	return baseName
}
