package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"sort"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// DeploymentScope is provisioned by the operator. Request values never select
// a Kubernetes endpoint, a namespace, a workload or a container.
type DeploymentScope struct {
	ClusterID string            `json:"clusterId"`
	APIServer string            `json:"apiServer"`
	Namespace string            `json:"namespace"`
	Targets   map[string]string `json:"targets"` // Deployment name -> container name
	// Resources 可选地把只读范围扩展到目标 Deployment 名下的 ReplicaSet、Pod
	// 与 Event。缺省（空）保持 v0.5 行为：只允许 deployments。
	Resources []string `json:"resources,omitempty"`
}

const MaxObserverTargets = 32

// MaxObserverPodsPerDeployment 与 Deployment 核对视图的容量一致：单个目标
// 超过 100 个 Pod 即整次查询失败，不静默截断。
const MaxObserverPodsPerDeployment = 100

// observerRelatedResources 是 resources 字段允许的附加资源。deployments 本身
// 恒可用，写进列表只是兼容显式声明。events 的 Name 过滤按 involvedObject.name。
// services 只按 Pod 选择器归属，见 workload_observer.go 的说明。
var observerRelatedResources = map[string]bool{"replicasets": true, "pods": true, "events": true, "services": true}

func (scope DeploymentScope) Valid() bool {
	u, err := url.Parse(scope.APIServer)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" ||
		u.Fragment != "" || u.ForceQuery || len(scope.ClusterID) > 36 || len(validation.IsDNS1123Label(scope.ClusterID)) != 0 ||
		len(validation.IsDNS1123Label(scope.Namespace)) != 0 || len(scope.Targets) == 0 || len(scope.Targets) > MaxObserverTargets {
		return false
	}
	for name, container := range scope.Targets {
		if len(validation.IsDNS1123Subdomain(name)) != 0 || len(validation.IsDNS1123Label(container)) != 0 {
			return false
		}
	}
	if len(scope.Resources) > 1+len(observerRelatedResources) {
		return false
	}
	seen := make(map[string]bool, len(scope.Resources))
	for _, resource := range scope.Resources {
		if seen[resource] || (resource != "deployments" && !observerRelatedResources[resource]) {
			return false
		}
		seen[resource] = true
	}
	return true
}

// AllowsResource 判定观察凭据能否查询该资源。deployments 恒放行，其余资源
// 必须在策略里显式登记。
func (scope DeploymentScope) AllowsResource(resource string) bool {
	if resource == "deployments" {
		return true
	}
	return slices.Contains(scope.Resources, resource)
}

// Only these fields can cross the RPC boundary. In particular, never forward
// raw objects, pod specs, annotations, environment variables or secret refs.
type observedDeployment struct {
	Kind       string `json:"kind"`
	APIVersion string `json:"apiVersion"`
	Metadata   struct {
		Name              string     `json:"name"`
		Namespace         string     `json:"namespace"`
		UID               string     `json:"uid"`
		ResourceVersion   string     `json:"resourceVersion"`
		Generation        int64      `json:"generation"`
		DeletionTimestamp *time.Time `json:"deletionTimestamp,omitempty"`
	} `json:"metadata"`
	Spec struct {
		Replicas *int32 `json:"replicas"`
		Paused   bool   `json:"paused"`
		Template struct {
			Spec struct {
				Containers []observerContainer `json:"containers"`
			} `json:"spec"`
		} `json:"template"`
	} `json:"spec"`
	Status struct {
		ObservedGeneration  int64 `json:"observedGeneration"`
		Replicas            int32 `json:"replicas"`
		ReadyReplicas       int32 `json:"readyReplicas"`
		AvailableReplicas   int32 `json:"availableReplicas"`
		UpdatedReplicas     int32 `json:"updatedReplicas"`
		UnavailableReplicas int32 `json:"unavailableReplicas"`
	} `json:"status"`
}

type observerContainer struct {
	Name  string `json:"name"`
	Image string `json:"image"`
}

type observedPod struct {
	Name        string `json:"name"`
	Ready       bool   `json:"ready"`
	Terminating bool   `json:"terminating"`
	ImageID     string `json:"imageID"`
	Image       string `json:"image"`
	Restarts    int32  `json:"restarts"`
}

// DeploymentObservation is a redacted ClusterCacheItem with a versioned
// runtime observation. The API server and cache are independent observations.
type DeploymentObservation struct {
	ID          string             `json:"id"`
	ClusterID   string             `json:"clusterId"`
	ClusterName string             `json:"clusterName"`
	HealthValue int32              `json:"healthValue"`
	Data        observedDeployment `json:"data"`
	Rollout     struct {
		Schema     int           `json:"schema"`
		SyncedAt   int64         `json:"syncedAt"`
		ObservedAt int64         `json:"observedAt"`
		Container  string        `json:"container"`
		Pods       []observedPod `json:"pods"`
	} `json:"rollout"`
}

var errObservation = errors.New("incomplete deployment observation")

// ObserveDeployments reads only the requested cache partition. A deleted or
// absent Deployment stays absent. Callers must check the complete target set.
func (s *Services) ObserveDeployments(ctx context.Context, scope DeploymentScope) ([]*DeploymentObservation, error) {
	if !scope.Valid() {
		return nil, errObservation
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	database := s.DB.WithContext(ctx)
	var row db.TableCluster
	if err := database.Where("id = ?", scope.ClusterID).First(&row).Error; err != nil ||
		row.ID != scope.ClusterID || row.APIServerURL != scope.APIServer || row.APIServerSkipVerifyHostname ||
		row.ImportType != cluster.ImportTypeKubeconfig || derefStr(row.ImportStatus) != "success" || derefStr(row.CacheHealthStatus) != "ready" {
		return nil, errObservation
	}
	var task db.TableClusterSyncTask
	if err := database.Where("cluster_id = ? AND k8s_api_group = ? AND k8s_api_version = ? AND k8s_resource_name = ?",
		row.ID, "apps", "apps/v1", "deployments").First(&task).Error; err != nil || task.FullSyncStatus != "success" ||
		syncTaskIsFailed(&task) || task.SyncDegraded != 0 {
		return nil, errObservation
	}
	synced := syncLastSuccessEndTime(&task)
	if derefStr(task.IncrementalSyncStatus) == "processing" && task.IncrementalSyncCycleCount > 0 {
		synced = syncLater(synced, syncValidTime(task.IncrementalSyncEndTime))
	}
	if synced == nil {
		return nil, errObservation
	}

	names := make([]string, 0, len(scope.Targets))
	for name := range scope.Targets {
		names = append(names, name)
	}
	var cache []db.TableClusterSyncData
	err := database.Where("cluster_id = ? AND cluster_sync_task_id = ? AND k8s_namespace = ? AND k8s_api_group = ? AND k8s_resource_name = ? AND k8s_name IN ? AND delete_time IS NULL", row.ID, task.ID, scope.Namespace, "apps", "deployments", names).
		Order("k8s_name ASC").Limit(len(names) + 1).Find(&cache).Error
	if err != nil || len(cache) > len(names) {
		return nil, errObservation
	}
	views := make([]*DeploymentObservation, 0, len(cache))
	owners := make(map[string]*DeploymentObservation, len(cache))
	seen := make(map[string]bool, len(cache))
	for i := range cache {
		item := &cache[i]
		view := &DeploymentObservation{ID: item.ID, ClusterID: row.ID, ClusterName: row.Name}
		if item.HealthValue != nil {
			view.HealthValue = int32(*item.HealthValue)
		}
		if item.K8sObjectContent == nil || len(*item.K8sObjectContent) > 3<<20 || json.Unmarshal([]byte(*item.K8sObjectContent), &view.Data) != nil {
			return nil, errObservation
		}
		meta := view.Data.Metadata
		container, ok := scope.Targets[meta.Name]
		if !ok || item.ClusterID != row.ID || item.K8sName != meta.Name || meta.Namespace != scope.Namespace || meta.UID == "" ||
			item.K8sUID != meta.UID || seen[meta.Name] || owners[meta.UID] != nil || meta.ResourceVersion == "" ||
			meta.ResourceVersion != derefStr(item.K8sResourceVersion) || view.Data.APIVersion != "apps/v1" || view.Data.Kind != "Deployment" {
			return nil, errObservation
		}
		filtered := make([]observerContainer, 0, 1)
		for _, c := range view.Data.Spec.Template.Spec.Containers {
			if c.Name == container {
				filtered = append(filtered, c)
			}
		}
		view.Data.Spec.Template.Spec.Containers = filtered
		view.Rollout.Schema = 1
		view.Rollout.Container = container
		view.Rollout.SyncedAt = synced.Unix()
		view.Rollout.Pods = []observedPod{}
		views = append(views, view)
		owners[meta.UID] = view
		seen[meta.Name] = true
	}
	if len(views) == 0 {
		return views, nil
	}
	client, err := cluster.BuildClient(&row)
	if err != nil || client.TLSConfig == nil || client.TLSConfig.InsecureSkipVerify {
		return nil, errObservation
	}
	if err := observeRuntime(ctx, client, scope.Namespace, owners); err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	for _, view := range views {
		view.Rollout.ObservedAt = now
		sort.Slice(view.Rollout.Pods, func(i, j int) bool { return view.Rollout.Pods[i].Name < view.Rollout.Pods[j].Name })
	}
	return views, nil
}
