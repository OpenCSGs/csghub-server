package cluster

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"math/rand"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	argo "github.com/argoproj/argo-workflows/v3/pkg/client/clientset/versioned"
	units "github.com/dustin/go-humanize"
	authorizationv1 "k8s.io/api/authorization/v1"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/util/homedir"

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes/scheme"
	knative "knative.dev/serving/pkg/client/clientset/versioned"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
	rtypes "opencsg.com/csghub-server/runner/types"
	agentsandboxv1alpha1 "sigs.k8s.io/agent-sandbox/api/v1alpha1"
	sandboxclient "sigs.k8s.io/agent-sandbox/clients/k8s/clientset/versioned"
	extensionsv1alpha1 "sigs.k8s.io/agent-sandbox/extensions/api/v1alpha1"
	lwscli "sigs.k8s.io/lws/client-go/clientset/versioned"
)

// Cluster holds basic information about a Kubernetes cluster

type Cluster struct {
	CID              string                  // config id
	ID               string                  // unique id
	ConfigPath       string                  // Path to the kubeconfig file
	Client           kubernetes.Interface    // Kubernetes client
	SandboxClient    sandboxclient.Interface // Controller client for CRD operations
	KnativeClient    knative.Interface       // Knative client
	LWSClient        lwscli.Interface        // LWS client
	ArgoClient       argo.Interface          // Argo client
	DynamicClient    dynamic.Interface       // Dynamic client for unstructured CRD operations
	StorageClass     string
	NetworkInterface string            // Main network interface, used to rdma, ex: eth0
	ConnectMode      types.ClusterMode // InCluster | kubeconfig
	Region           string
	Nodes            []types.Node
	RestConfig       *rest.Config
}

// Pool is a resource pool of cluster information
type pool struct {
	Clusters     []*Cluster
	ClusterStore database.ClusterInfoStore
	Config       *config.Config // Configuration for the cluster pool
}

type Pool interface {
	GetCluster() (*Cluster, error)
	GetClusterByID(ctx context.Context, id string) (*Cluster, error)
	GetAllCluster() []*Cluster
	Update(ctx context.Context, cluster *database.ClusterInfo) error
}

// NewClusterPool initializes and returns a ClusterPool by auto-detecting whether it's running in a cluster or using local kubeconfig files.
func NewClusterPool(config *config.Config) (Pool, error) {
	pool := &pool{}
	pool.Config = config

	// Try in-cluster config first
	err := tryInClusterConfig(pool, config)
	if err == nil {
		pool.ClusterStore = database.NewClusterInfoStore()
		slog.Info("Successfully initialized cluster pool", slog.Any("mode", pool.Clusters[0].ConnectMode))
		return pool, nil
	}
	slog.Warn("In-cluster config failed, falling back to kubeconfig files", slog.Any("reason", err))
	// Fallback to kubeconfig files
	if err := tryKubeconfigFiles(pool, config); err != nil {
		return nil, fmt.Errorf("failed to initialize cluster pool from $HOME/.kube/ files: %w", err)
	}
	if len(pool.Clusters) == 0 {
		return nil, fmt.Errorf("no clusters found in $HOME/.kube/")
	}
	slog.Info("Successfully initialized cluster pool using $HOME/.kube/", slog.Any("mode", pool.Clusters[0].ConnectMode))
	pool.ClusterStore = database.NewClusterInfoStore()
	return pool, nil
}

func tryInClusterConfig(pool *pool, config *config.Config) error {
	slog.Info("Attempting to connect to Kubernetes using in-cluster config")
	kubeconfig, err := rest.InClusterConfig()
	if err != nil {
		return fmt.Errorf("failed to load in-cluster config: %w", err)
	}

	slog.Info("Successfully loaded in-cluster config, verifying permissions...")
	clientset, err := kubernetes.NewForConfig(kubeconfig)
	if err != nil {
		return fmt.Errorf("failed to create clientset: %w", err)
	}
	if err := verifyPermissions(clientset, config); err != nil {
		return fmt.Errorf("in-cluster permission check failed: %w", err)
	}

	slog.Info("In-cluster permission check successful")
	c, err := buildCluster(kubeconfig, types.DefaultClusterCongfig, 0, types.ConnectModeInCluster, config)
	if err == nil {
		slog.Info("Successfully built cluster from in-cluster config")
		pool.Clusters = append(pool.Clusters, c)
		return nil
	}

	return fmt.Errorf("failed to build cluster from in-cluster config: %w", err)
}

func tryKubeconfigFiles(pool *pool, config *config.Config) error {
	slog.Info("Attempting to connect to Kubernetes using kubeconfig files from home directory")
	home := homedir.HomeDir()
	if home == "" {
		return fmt.Errorf("home directory not found")
	}
	kubeconfigFolderPath := filepath.Join(home, ".kube")
	kubeconfigFiles, err := filepath.Glob(filepath.Join(kubeconfigFolderPath, "config*"))
	if err != nil {
		return fmt.Errorf("error finding kubeconfig files: %w", err)
	}

	if len(kubeconfigFiles) == 0 {
		return fmt.Errorf("no kubeconfig files found in %s", kubeconfigFolderPath)
	}

	slog.Info("Found kubeconfig files", "files", kubeconfigFiles)
	for i, kubeconfigPath := range kubeconfigFiles {
		slog.Info("Loading kubeconfig", "path", kubeconfigPath)
		kubeconfig, err := clientcmd.BuildConfigFromFlags("", kubeconfigPath)
		if err != nil {
			slog.Warn("Failed to build config from kubeconfig file", "path", kubeconfigPath, "error", err)
			continue
		}

		id := filepath.Base(kubeconfigPath)
		if c, err := buildCluster(kubeconfig, id, i, types.ConnectModeKubeConfig, config); err != nil {
			slog.Warn("Failed to build cluster from kubeconfig", "path", kubeconfigPath, "error", err, slog.String("id", id))
		} else {
			if c != nil {
				pool.Clusters = append(pool.Clusters, c)
			}
		}
	}
	return nil
}

// verifyPermissions checks if the provided kubeconfig has enough permissions for runner operations.
func verifyPermissions(clientset kubernetes.Interface, config *config.Config) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Check if the provided kubeconfig has enough permissions for runner operations.
	// Cross namespace access is required ClusterRole
	namespaces := []string{
		config.Cluster.SpaceNamespace,
	}
	for _, ns := range namespaces {
		if len(ns) == 0 {
			return fmt.Errorf("please check your cluster configuration. the specified namespaces cannot be empty")
		}
		// 1. First, check if the namespace exists.
		_, err := clientset.CoreV1().Namespaces().Get(ctx, ns, metav1.GetOptions{})
		if err != nil {
			return fmt.Errorf("failed to get namespace '%s', please check if it exists and you have permissions: %w", ns, err)
		}
	}

	// 2. Then, check for detailed permissions within the namespace using SelfSubjectAccessReview.
	// Define required permissions that will be checked in namespace
	permissions := []authorizationv1.ResourceAttributes{
		{Group: "", Resource: "pods", Verb: "list"},
		{Group: "", Resource: "pods", Verb: "watch"},
		{Group: "", Resource: "pods", Verb: "get"},
		{Group: "", Resource: "pods/log", Verb: "get"},
		{Group: "", Resource: "services", Verb: "list"},
		{Group: "", Resource: "services", Verb: "watch"},
		{Group: "", Resource: "configmaps", Verb: "list"},
		{Group: "", Resource: "configmaps", Verb: "watch"},
	}
	for _, p := range permissions {
		p.Namespace = config.Cluster.SpaceNamespace
		sar := &authorizationv1.SelfSubjectAccessReview{
			Spec: authorizationv1.SelfSubjectAccessReviewSpec{
				ResourceAttributes: &p,
			},
		}
		response, err := clientset.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, sar, metav1.CreateOptions{})
		if err != nil {
			return fmt.Errorf("failed to perform permission check for %s on %s in namespace %s: %w", p.Verb, p.Resource, p.Namespace, err)
		}

		if !response.Status.Allowed {
			reason := response.Status.Reason
			if reason == "" {
				reason = "reason not provided by API server"
			}
			return fmt.Errorf("permission denied to %s %s in namespace %s: %s", p.Verb, p.Resource, p.Namespace, reason)
		}
	}

	slog.Info("All required permissions are verified for relevant namespaces.")
	return nil
}

func buildCluster(kubeconfig *rest.Config, id string, index int, connectMode types.ClusterMode, config *config.Config) (*Cluster, error) {
	var err error
	client, err := kubernetes.NewForConfig(kubeconfig)
	if err != nil {
		return nil, err
	}
	// Check client connection with a timeout
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = client.Discovery().RESTClient().Get().AbsPath("/version").Do(ctx).Raw()
	if err != nil {
		return nil, fmt.Errorf("failed to connect to cluster, %w", err)
	}

	argoClient, err := argo.NewForConfig(kubeconfig)
	if err != nil {
		return nil, err
	}
	knativeClient, err := knative.NewForConfig(kubeconfig)
	if err != nil {
		slog.Error("failed to create knative client", "error", err)
		return nil, fmt.Errorf("failed to create knative client,%w", err)
	}
	lwsclient, err := lwscli.NewForConfig(kubeconfig)
	if err != nil {
		slog.Error("failed to create lws client", "error", err)
		return nil, fmt.Errorf("failed to create lws client,%w", err)
	}

	// Create controller client for CRD operations
	err = agentsandboxv1alpha1.AddToScheme(scheme.Scheme)
	if err != nil {
		slog.Error("failed to add sandbox v1alpha1 to scheme", "error", err)
		return nil, fmt.Errorf("failed to add sandbox v1alpha1 to scheme,%w", err)
	}
	err = extensionsv1alpha1.AddToScheme(scheme.Scheme)
	if err != nil {
		slog.Error("failed to add sandbox v1alpha1 to scheme", "error", err)
		return nil, fmt.Errorf("failed to add sandbox v1alpha1 to scheme,%w", err)
	}
	sandboxClient, err := sandboxclient.NewForConfig(kubeconfig)
	if err != nil {
		slog.Error("failed to create sandbox client", "error", err)
		return nil, fmt.Errorf("failed to create sandbox client,%w", err)
	}

	dynamicClient, err := dynamic.NewForConfig(kubeconfig)
	if err != nil {
		slog.Error("failed to create dynamic client", "error", err)
		return nil, fmt.Errorf("failed to create dynamic client,%w", err)
	}

	ctxTimeout, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if connectMode == types.ConnectModeInCluster {
		if err := database.InitInMemoryDB(); err != nil {
			return nil, fmt.Errorf("failed to init in memory db, %w", err)
		}
	} else {
		dbConfig := database.DBConfig{
			Dialect: database.DatabaseDialect(config.Database.Driver),
			DSN:     config.Database.DSN,
		}
		if err := database.InitDB(dbConfig); err != nil {
			return nil, fmt.Errorf("failed to init db, %w", err)
		}
	}
	clusterStore := database.NewClusterInfoStore()
	region := fmt.Sprintf("region-%d", index)

	// Read StorageClass and NetworkInterface from ConfigMap before AddByClusterID
	storageClass := ""
	networkInterface := ""
	if connectMode == types.ConnectModeInCluster && len(config.Runner.RunnerNamespace) > 0 && len(config.Runner.WatchConfigmapName) > 0 {
		ctxConfigMap, cancelConfigMap := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelConfigMap()
		cm, err := client.CoreV1().ConfigMaps(config.Runner.RunnerNamespace).Get(ctxConfigMap, config.Runner.WatchConfigmapName, metav1.GetOptions{})
		if err == nil && cm != nil {
			if val, ok := cm.Data[rtypes.KeyStorageClass]; ok && len(val) > 0 {
				storageClass = val
				slog.Debug("read storage class from ConfigMap", slog.String("storage_class", storageClass))
			}
			if val, ok := cm.Data[rtypes.KeyNetworkInterface]; ok && len(val) > 0 {
				networkInterface = val
				slog.Debug("read network interface from ConfigMap", slog.String("network_interface", networkInterface))
			}
		} else if err != nil {
			slog.Debug("failed to read ConfigMap during initialization, will use default values", slog.String("namespace", config.Runner.RunnerNamespace), slog.String("configmap", config.Runner.WatchConfigmapName), slog.Any("error", err))
		}
	}

	var cluster *database.ClusterInfo
	if connectMode == types.ConnectModeKubeConfig {
		cluster, err = clusterStore.Add(ctxTimeout, id, region, types.ConnectModeKubeConfig)
	} else {
		region = config.Cluster.Region
		var clusterID string
		clusterID, err = getClusterID(client, config)
		if err != nil {
			return nil, fmt.Errorf("failed to get cluster id,%w", err)
		}
		cluster, err = clusterStore.AddByClusterID(ctxTimeout, clusterID, region)
	}
	if err != nil {
		slog.Error("failed to add cluster info to db", slog.Any("error", err), slog.Any("config id", id))
		return nil, fmt.Errorf("failed to add cluster info to db error: %w", err)
	}
	if !cluster.Enable {
		slog.Info("cluster is disabled, will not be used", slog.String("cluster_id", cluster.ClusterID),
			slog.String("config", cluster.ClusterConfig), slog.String("region", region))
		return nil, nil
	}

	// Update StorageClass and NetworkInterface to database if read from ConfigMap
	if len(storageClass) > 0 || len(networkInterface) > 0 {
		updateEvent := types.ClusterEvent{
			ClusterID:        cluster.ClusterID,
			ClusterConfig:    cluster.ClusterConfig,
			Region:           cluster.Region,
			Zone:             cluster.Zone,
			Provider:         cluster.Provider,
			StorageClass:     cluster.StorageClass,     // Use existing value as default
			NetworkInterface: cluster.NetworkInterface, // Use existing value as default
			Mode:             cluster.Mode,
			Endpoint:         cluster.RunnerEndpoint,
			AppEndpoint:      cluster.AppEndpoint,
		}
		// Override with values from ConfigMap if available
		if len(storageClass) > 0 {
			updateEvent.StorageClass = storageClass
			cluster.StorageClass = storageClass
		}
		if len(networkInterface) > 0 {
			updateEvent.NetworkInterface = networkInterface
			cluster.NetworkInterface = networkInterface
		}
		err = clusterStore.UpdateByClusterID(ctxTimeout, updateEvent)
		if err != nil {
			slog.Warn("failed to update cluster info from ConfigMap", slog.Any("error", err))
		} else {
			slog.Info("updated cluster info from ConfigMap", slog.String("storage_class", updateEvent.StorageClass), slog.String("network_interface", updateEvent.NetworkInterface))
		}
	}

	c := &Cluster{
		CID:              id,
		ID:               cluster.ClusterID,
		Client:           client,
		SandboxClient:    sandboxClient,
		KnativeClient:    knativeClient,
		ArgoClient:       argoClient,
		LWSClient:        lwsclient,
		DynamicClient:    dynamicClient,
		ConnectMode:      connectMode,
		Region:           region,
		StorageClass:     cluster.StorageClass,
		NetworkInterface: cluster.NetworkInterface,
		RestConfig:       kubeconfig,
	}
	return c, nil
}

// GetCluster selects the most appropriate cluster to deploy the service to
func (p *pool) GetCluster() (*Cluster, error) {
	if len(p.Clusters) == 0 {
		return nil, fmt.Errorf("no available clusters")
	}
	// Randomly choose a cluster to deploy the service to
	// to do: The cluster should be selected based on criteria such as availability, performance, load, etc.
	randomIndex := rand.Intn(len(p.Clusters))

	// Select a cluster using the random index
	selectedCluster := p.Clusters[randomIndex]
	return selectedCluster, nil
}

// GetClusterByID retrieves a cluster from the pool given its unique ID
func (p *pool) GetClusterByID(ctx context.Context, id string) (*Cluster, error) {
	cfId := "config"
	storageClass := ""
	networkInterface := "eth0"
	if len(id) != 0 {
		cInfo, _ := p.ClusterStore.ByClusterID(ctx, id)
		cfId = cInfo.ClusterConfig
		storageClass = cInfo.StorageClass
		networkInterface = cInfo.NetworkInterface
	}
	for _, Cluster := range p.Clusters {
		if Cluster.CID == cfId {
			if len(Cluster.StorageClass) < 1 && len(storageClass) > 0 {
				Cluster.StorageClass = storageClass
			}
			Cluster.NetworkInterface = networkInterface
			return Cluster, nil
		}
	}
	return nil, fmt.Errorf("cluster with the given ID does not exist")
}

func (p *pool) GetAllCluster() []*Cluster {
	return p.Clusters
}

func (p *pool) Update(ctx context.Context, clusterInfo *database.ClusterInfo) error {
	return p.ClusterStore.Update(ctx, *clusterInfo)
}

// GetResourcesInCluster retrieves all node cpu and gpu info
func (cluster *Cluster) GetResourcesInCluster(ctx context.Context, config *config.Config) (map[string]types.NodeResourceInfo, error) {
	clientset := cluster.Client
	nodes, err := clientset.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}

	pods, err := clientset.CoreV1().Pods("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}

	nodeResourcesMap := make(map[string]types.NodeResourceInfo)

	cluster.Nodes = []types.Node{}
	for _, node := range nodes.Items {
		nodeName := node.Name
		nodeInfo := collectNodeResource(node, config)
		nodeResourcesMap[nodeName] = nodeInfo
		cluster.Nodes = append(cluster.Nodes, types.Node{
			Name:       nodeName,
			EnableVXPU: nodeInfo.EnableVXPU,
			HasXPU:     nodeInfo.HasXPU(),
		})
	}

	// Terminating pods no longer count against available resources: their
	// requests are released the moment the delete call is issued, instead of
	// after the graceful shutdown finishes. This makes freed capacity visible
	// to deploy pre-checks without waiting for pods to fully exit.
	terminatingPods := 0
	for _, pod := range pods.Items {
		if pod.Spec.NodeName == "" || pod.Status.Phase == v1.PodSucceeded || pod.Status.Phase == v1.PodFailed {
			continue
		}
		if pod.DeletionTimestamp != nil {
			terminatingPods++
			continue
		}

		nodeResource, ok := nodeResourcesMap[pod.Spec.NodeName]
		if !ok {
			continue
		}

		collectNodePodsResource(pod, config, &nodeResource)

		nodeResourcesMap[pod.Spec.NodeName] = nodeResource
	}
	if terminatingPods > 0 {
		slog.Info("skip terminating pods in cluster resource collection",
			slog.Int("terminating_pods", terminatingPods))
	}

	for k, v := range nodeResourcesMap {
		nodeResourcesMap[k] = *calcSingleNodeXPUMem(&v)
	}

	return nodeResourcesMap, nil
}

func collectNodeResource(node v1.Node, config *config.Config) types.NodeResourceInfo {
	ready, status := checkNodeReadiness(node)

	if !ready {
		return types.NodeResourceInfo{
			NodeName:   node.Name,
			NodeStatus: status,
			Labels:     node.Labels,
			Processes:  []types.ProcessInfo{},
		}
	}

	totalMem := node.Status.Capacity.Memory().DeepCopy()
	totalCPU := node.Status.Capacity.Cpu().DeepCopy()
	allocatableMem := node.Status.Allocatable.Memory().DeepCopy()
	allocatableCPU := node.Status.Allocatable.Cpu().DeepCopy()
	totalXPU := resource.Quantity{}
	allocatableXPU := resource.Quantity{}

	xpuLabelRes := getXPULabel(node.Labels, config, node.Name)
	if xpuLabelRes.CapacityLabel != "" {
		totalXPU = node.Status.Capacity[v1.ResourceName(xpuLabelRes.CapacityLabel)]
		allocatableXPU = node.Status.Allocatable[v1.ResourceName(xpuLabelRes.CapacityLabel)]
	}

	bigXPUMem := ""
	if len(xpuLabelRes.MemLabels) > 0 {
		for _, memLabel := range xpuLabelRes.MemLabels {
			val, found := node.Labels[memLabel]
			if !found {
				continue
			}
			// MetaX operator uses GB (decimal) instead of GiB (binary)
			if memLabel == "metax-tech.com/gpu.memory" && strings.HasSuffix(val, "GB") && !strings.HasSuffix(val, "GiB") {
				val = strings.TrimSuffix(val, "GB") + "GiB"
			}
			ulimit, err := units.ParseBigBytes(val + getXPUMemUnit(val, memLabel))
			if err == nil {
				bigXPUMem = units.BigIBytes(ulimit)
				break
			}
		}
	}

	typeLabelValue := node.Labels[xpuLabelRes.TypeLabel]
	// MetaX operator label MXC600-A → MX-C600-A for correct vendor/model splitting
	if xpuLabelRes.TypeLabel == "metax-tech.com/gpu.product" && strings.HasPrefix(typeLabelValue, "MX") {
		typeLabelValue = "MX-" + strings.TrimPrefix(typeLabelValue, "MX")
	}
	gpuModelVendor, gpuModel := getGpuTypeAndVendor(typeLabelValue, xpuLabelRes.CapacityLabel)
	vXPUs := collectNodeVXPU(node, config)
	nodeResourceInfo := types.NodeResourceInfo{
		NodeName:   node.Name,
		NodeStatus: status,
		Labels:     node.Labels,
		NodeHardware: types.NodeHardware{
			TotalCPU:         millicoresToCores(totalCPU.MilliValue()),
			AvailableCPU:     millicoresToCores(allocatableCPU.MilliValue()),
			TotalMem:         getMem(totalMem.Value()),
			AvailableMem:     getMem(allocatableMem.Value()),
			XPUModel:         gpuModel,
			GPUVendor:        gpuModelVendor,
			TotalXPU:         parseQuantityToInt64(totalXPU),
			AvailableXPU:     parseQuantityToInt64(allocatableXPU),
			XPUCapacityLabel: xpuLabelRes.CapacityLabel,
			XPUMem:           bigXPUMem,
			VXPUs:            vXPUs,
			MIGs:             collectMIGResources(node),
			XPUType:          xpuLabelRes.XPUType,
		},
		Processes:  []types.ProcessInfo{},
		EnableVXPU: (len(vXPUs) > 0),
	}

	return nodeResourceInfo
}

func collectNodePodsResource(pod v1.Pod, config *config.Config, nodeResource *types.NodeResourceInfo) {
	for _, container := range pod.Spec.Containers {
		if requestedGPU, hasGPU := container.Resources.Requests[v1.ResourceName(nodeResource.XPUCapacityLabel)]; hasGPU {
			nodeResource.AvailableXPU -= parseQuantityToInt64(requestedGPU)
		}
		if memoryRequest, hasMemory := container.Resources.Requests[v1.ResourceMemory]; hasMemory {
			nodeResource.AvailableMem -= getMem(memoryRequest.Value())
		}
		if cpuRequest, hasCPU := container.Resources.Requests[v1.ResourceCPU]; hasCPU {
			nodeResource.AvailableCPU -= millicoresToCores(cpuRequest.MilliValue())
		}
		calcMIGResource(container.Resources, nodeResource.MIGs)
	}

	if pod.Namespace == config.Cluster.SpaceNamespace {
		nodeResource.Processes = append(nodeResource.Processes, types.ProcessInfo{
			PodName:      pod.Name,
			DeployID:     pod.Labels[types.StreamKeyDeployID],
			SvcName:      pod.Labels[rtypes.KnativeConfigLabelName],
			WorkflowName: pod.Labels[rtypes.WorkflowConfigLabelName],
			ClusterNode:  pod.Spec.NodeName,
			VXPUs:        collectPodVXPU(pod, config),
		})
	}
}

// GetClusterID retrieves the unique ID of the cluster by fetching the UID of the specified namespace.
func getClusterID(clientset kubernetes.Interface, config *config.Config) (string, error) {
	if len(config.Cluster.ClusterID) != 0 {
		return config.Cluster.ClusterID, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ns, err := clientset.CoreV1().Namespaces().Get(ctx, config.Cluster.SpaceNamespace, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("failed to get kube-system namespace: %w", err)
	}
	return string(ns.UID), nil
}

// return the gpu vendor and type
func getGpuTypeAndVendor(vendorType string, label string) (string, string) {
	if strings.Contains(vendorType, "-") {
		gpuModelVendor := strings.SplitN(vendorType, "-", 2)
		return gpuModelVendor[0], gpuModelVendor[1]
	}
	if strings.Contains(label, ".") {
		gpuModelVendor := strings.Split(label, ".")
		return gpuModelVendor[0], vendorType
	}
	return label, vendorType
}

// the first label is the xpu capacity label, the second is the gpu model label
func getXPULabel(labels map[string]string, config *config.Config, nodeName string) types.XPULabelResult {
	//check custom gpu model labels first
	if len(config.Runner.GPUModelLabel) > 0 {
		var gpuLabels []types.GPUModel
		err := json.Unmarshal([]byte(config.Runner.GPUModelLabel), &gpuLabels)
		if err == nil {
			for _, gpuModel := range gpuLabels {
				if _, found := labels[gpuModel.TypeLabel]; found {
					slog.Info("use custom GPUModelLabel", slog.Any("nodeName", nodeName), slog.Any("GPUModelLabel", gpuModel.TypeLabel))
					return types.XPULabelResult{
						CapacityLabel: gpuModel.CapacityLabel,
						TypeLabel:     gpuModel.TypeLabel,
						MemLabels:     []string{gpuModel.MemLabel},
						XPUType:       gpuModel.XPUType,
					}
				}
			}
			slog.Warn("no gpu model label found in custom GPUModelLabel and fallback to default GPUModelLabel",
				slog.Any("nodeName", nodeName), slog.Any("GPUModelLabel", config.Runner.GPUModelLabel))
		} else {
			slog.Warn("failed to parse custom GPUModelLabel from config and fallback to default GPUModelLabel",
				slog.Any("error", err), slog.Any("GPUModelLabel", config.Runner.GPUModelLabel))
		}
	}

	if _, found := labels["aliyun.accelerator/nvidia_name"]; found {
		//for default cluster
		return types.XPULabelResult{
			CapacityLabel: "nvidia.com/gpu",
			TypeLabel:     "aliyun.accelerator/nvidia_name",
			MemLabels:     []string{"aliyun.accelerator/nvidia_mem"},
			XPUType:       "gpu",
		}
	}
	if _, found := labels["machine.cluster.vke.volcengine.com/gpu-name"]; found {
		//for volcano cluster
		return types.XPULabelResult{
			CapacityLabel: "nvidia.com/gpu",
			TypeLabel:     "machine.cluster.vke.volcengine.com/gpu-name",
			MemLabels:     []string{"machine.cluster.vke.volcengine.com/gpu-mem"},
			XPUType:       "gpu",
		}
	}
	if _, found := labels["eks.tke.cloud.tencent.com/gpu-type"]; found {
		//for tencent cluster
		return types.XPULabelResult{
			CapacityLabel: "nvidia.com/gpu",
			TypeLabel:     "eks.tke.cloud.tencent.com/gpu-type",
			MemLabels:     []string{"eks.tke.cloud.tencent.com/gpu-mem"},
			XPUType:       "gpu",
		}
	}
	if _, found := labels["nvidia.com/nvidia_name"]; found {
		//for k3s cluster or A800 cluster
		return types.XPULabelResult{
			CapacityLabel: "nvidia.com/gpu",
			TypeLabel:     "nvidia.com/nvidia_name",
			MemLabels:     []string{"nvidia.com/nvidia_mem", rtypes.Nvida_Com_GPU_Memory},
			XPUType:       "gpu",
		}
	}
	if _, found := labels["nvidia.com/gpu.product"]; found {
		//for nvidia gpu product label
		return types.XPULabelResult{
			CapacityLabel: "nvidia.com/gpu",
			TypeLabel:     "nvidia.com/gpu.product",
			MemLabels:     []string{"nvidia.com/gpu.mem"},
			XPUType:       "gpu",
		}
	}
	if _, found := labels["kubemore_xpu_type"]; found {
		//for huawei npu
		return types.XPULabelResult{
			CapacityLabel: "huawei.com/Ascend910",
			TypeLabel:     "kubemore_xpu_type",
			MemLabels:     []string{"kubemore_xpu_mem"},
			XPUType:       "npu",
		}
	}
	if _, found := labels["huawei.accelerator"]; found {
		//for huawei npu
		return types.XPULabelResult{
			CapacityLabel: "huawei.com/Ascend910",
			TypeLabel:     "huawei.accelerator",
			MemLabels:     []string{"huawei.accelerator.mem"},
			XPUType:       "npu",
		}
	}
	if _, found := labels["accelerator/huawei-npu"]; found {
		//for huawei npu
		return types.XPULabelResult{
			CapacityLabel: "huawei.com/Ascend910",
			TypeLabel:     "accelerator/huawei-npu",
			MemLabels:     []string{"accelerator/huawei-npu.mem"},
			XPUType:       "npu",
		}
	}
	if _, found := labels["hygon.com/dcu.name"]; found {
		//for hy dcu
		return types.XPULabelResult{
			CapacityLabel: "hygon.com/dcu",
			TypeLabel:     "hygon.com/dcu.name",
			MemLabels:     []string{"hygon.com/dcu.mem"},
			XPUType:       "dcu",
		}
	}
	if _, found := labels["enflame.com/gcu"]; found {
		//for enflame gcu
		return types.XPULabelResult{
			CapacityLabel: "enflame.com/gcu",
			TypeLabel:     "enflame.com/gcu.model",
			MemLabels:     []string{"enflame.com/gcu.mem"},
			XPUType:       "gcu",
		}
	}
	if _, found := labels["enflame.com/gcu.count"]; found {
		//for enflame gcu
		return types.XPULabelResult{
			CapacityLabel: "enflame.com/gcu.count",
			TypeLabel:     "enflame.com/gcu.model",
			MemLabels:     []string{"enflame.com/gcu.mem"},
			XPUType:       "gcu",
		}
	}
	if _, found := labels["amd.com/gpu"]; found {
		//for amd gpu
		return types.XPULabelResult{
			CapacityLabel: "amd.com/gpu",
			TypeLabel:     "amd.com/gpu.product-name",
			MemLabels:     []string{"amd.com/gpu.vram"},
			XPUType:       "gpu",
		}
	}
	if _, found := labels["chipltech.com/tpu.product"]; found {
		//for chipltech tpu
		return types.XPULabelResult{
			CapacityLabel: "chipltech.com/dlc-lyp",
			TypeLabel:     "chipltech.com/tpu.product",
			MemLabels:     []string{"chipltech.com/tpu.mem"},
			XPUType:       "tpu",
		}
	}
	if _, found := labels["metax.com/gpu.product"]; found {
		//for metax gpu (manually added labels)
		return types.XPULabelResult{
			CapacityLabel: "metax-tech.com/gpu",
			TypeLabel:     "metax.com/gpu.product",
			MemLabels:     []string{"metax.com/gpu.memory"},
			XPUType:       "gpgpu",
		}
	}
	if _, found := labels["metax-tech.com/gpu.product"]; found {
		//for metax gpu (operator labels)
		return types.XPULabelResult{
			CapacityLabel: "metax-tech.com/gpu",
			TypeLabel:     "metax-tech.com/gpu.product",
			MemLabels:     []string{"metax-tech.com/gpu.memory"},
			XPUType:       "gpgpu",
		}
	}
	return types.XPULabelResult{
		CapacityLabel: "",
		TypeLabel:     "",
		MemLabels:     []string{},
		XPUType:       "",
	}
}

func getXPUMemUnit(val string, label string) string {
	if label == rtypes.Nvida_Com_GPU_Memory && IsAllDigits(val) {
		return " MB"
	}
	return ""
}

func IsAllDigits(s string) bool {
	return regexp.MustCompile(`^\d+$`).MatchString(s)
}

// convert memory in bytes to GB
func getMem(memByte int64) float32 {
	memGB := float32(memByte) / (1024 * 1024 * 1024)
	return memGB
}

// convert millicores to cores, rounded to one decimal place
func millicoresToCores(millicores int64) float64 {
	cores := float64(millicores) / 1000.0
	return math.Round(cores*10) / 10
}

func parseQuantityToInt64(q resource.Quantity) int64 {
	if q.IsZero() {
		return 0
	}
	value, _ := q.AsInt64()
	return value
}

func checkNodeReadiness(node v1.Node) (bool, string) {
	isReady := false
	conditions := []string{}
	for _, cond := range node.Status.Conditions {
		if cond.Status == v1.ConditionTrue {
			if cond.Type == v1.NodeReady {
				isReady = true
			}
			conditions = append(conditions, string(cond.Type))
		}
	}
	return isReady, strings.Join(conditions, ",")
}
