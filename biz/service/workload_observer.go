package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"sort"
	"time"
	"unicode/utf8"

	"github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// MaxObserverRelatedItems 是 ReplicaSet/Pod/Event 单次只读查询的硬上限。
// 超出即整次查询失败（50001），不返回截断的资源树——调用方可用 Name 精确
// 过滤后再取。
const MaxObserverRelatedItems = 1000

const maxObservedEventMessage = 4096

// ReplicaSetObservation 是目标 Deployment 名下一个 ReplicaSet 的脱敏视图。
type ReplicaSetObservation struct {
	Kind              string     `json:"kind"`
	ClusterID         string     `json:"clusterId"`
	ClusterName       string     `json:"clusterName"`
	Name              string     `json:"name"`
	UID               string     `json:"uid"`
	DeploymentName    string     `json:"deploymentName"`
	DeploymentUID     string     `json:"deploymentUID"`
	Replicas          int32      `json:"replicas"`
	ReadyReplicas     int32      `json:"readyReplicas"`
	AvailableReplicas int32      `json:"availableReplicas"`
	CreatedAt         *time.Time `json:"createdAt,omitempty"`
	Deleting          bool       `json:"deleting"`
}

// PodObservation 是目标 Deployment 名下 Pod 的脱敏视图。Image 只含策略里
// 登记的目标容器；sidecar、env、volume、secret 引用一律不外送。
type PodObservation struct {
	Kind           string     `json:"kind"`
	ClusterID      string     `json:"clusterId"`
	ClusterName    string     `json:"clusterName"`
	Name           string     `json:"name"`
	UID            string     `json:"uid"`
	DeploymentName string     `json:"deploymentName"`
	ReplicaSetName string     `json:"replicaSetName"`
	Phase          string     `json:"phase"`
	NodeName       string     `json:"nodeName,omitempty"`
	Image          string     `json:"image"`
	Ready          bool       `json:"ready"`
	Restarts       int32      `json:"restarts"`
	Deleting       bool       `json:"deleting"`
	CreatedAt      *time.Time `json:"createdAt,omitempty"`
}

// EventObservation 是目标对象（Deployment/ReplicaSet/Pod）相关事件的脱敏视图。
type EventObservation struct {
	Kind           string     `json:"kind"`
	ClusterID      string     `json:"clusterId"`
	ClusterName    string     `json:"clusterName"`
	Name           string     `json:"name"`
	UID            string     `json:"uid"`
	Type           string     `json:"type"`
	Reason         string     `json:"reason"`
	Message        string     `json:"message"`
	Count          int32      `json:"count"`
	FirstTimestamp *time.Time `json:"firstTimestamp,omitempty"`
	LastTimestamp  *time.Time `json:"lastTimestamp,omitempty"`
	InvolvedKind   string     `json:"involvedKind"`
	InvolvedName   string     `json:"involvedName"`
	DeploymentName string     `json:"deploymentName,omitempty"`
}

type workloadDeployment struct {
	Metadata struct {
		Namespace string `json:"namespace"`
		Name      string `json:"name"`
		UID       string `json:"uid"`
	} `json:"metadata"`
}

type workloadReplicaSet struct {
	Metadata struct {
		Namespace         string          `json:"namespace"`
		Name              string          `json:"name"`
		UID               string          `json:"uid"`
		CreationTimestamp *time.Time      `json:"creationTimestamp"`
		DeletionTimestamp *time.Time      `json:"deletionTimestamp"`
		OwnerReferences   []observerOwner `json:"ownerReferences"`
	} `json:"metadata"`
	Spec struct {
		Replicas *int32 `json:"replicas"`
	} `json:"spec"`
	Status struct {
		Replicas          int32 `json:"replicas"`
		ReadyReplicas     int32 `json:"readyReplicas"`
		AvailableReplicas int32 `json:"availableReplicas"`
	} `json:"status"`
}

func (item *workloadReplicaSet) controller(kind string) *observerOwner {
	return controllerOf(item.Metadata.OwnerReferences, kind)
}

type workloadEvent struct {
	Metadata struct {
		Namespace         string     `json:"namespace"`
		Name              string     `json:"name"`
		UID               string     `json:"uid"`
		CreationTimestamp *time.Time `json:"creationTimestamp"`
	} `json:"metadata"`
	Type           string     `json:"type"`
	Reason         string     `json:"reason"`
	Message        string     `json:"message"`
	Count          int32      `json:"count"`
	FirstTimestamp *time.Time `json:"firstTimestamp"`
	LastTimestamp  *time.Time `json:"lastTimestamp"`
	EventTime      *time.Time `json:"eventTime"`
	InvolvedObject struct {
		Kind      string `json:"kind"`
		Namespace string `json:"namespace"`
		Name      string `json:"name"`
		UID       string `json:"uid"`
	} `json:"involvedObject"`
}

type eventTarget struct {
	Kind           string
	Name           string
	DeploymentName string
}

// ObserveReplicaSets 返回目标 Deployment 名下（ownerReference 直接指向）的
// ReplicaSet。只读、单页、按名字排序。
func (s *Services) ObserveReplicaSets(ctx context.Context, scope DeploymentScope, name string) ([]*ReplicaSetObservation, error) {
	if !scope.Valid() || !scope.AllowsResource("replicasets") {
		return nil, errObservation
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	row, cli, err := s.observedClient(ctx, scope)
	if err != nil {
		return nil, err
	}
	deployments, err := observedDeployments(ctx, cli, scope.Namespace, scope.Targets)
	if err != nil {
		return nil, err
	}
	sets, _, err := observedReplicaSets(ctx, cli, scope.Namespace, deployments, name)
	if err != nil {
		return nil, err
	}
	out := make([]*ReplicaSetObservation, 0, len(sets))
	for _, set := range sets {
		out = append(out, &ReplicaSetObservation{
			Kind: "ReplicaSet", ClusterID: row.ID, ClusterName: row.Name,
			Name: set.Name, UID: set.UID, DeploymentName: set.DeploymentName, DeploymentUID: set.DeploymentUID,
			Replicas: set.Replicas, ReadyReplicas: set.ReadyReplicas, AvailableReplicas: set.AvailableReplicas,
			CreatedAt: set.CreatedAt, Deleting: set.Deleting,
		})
	}
	return out, nil
}

// ObservePods 返回目标 Deployment 名下（经 ReplicaSet 归属）的 Pod。
func (s *Services) ObservePods(ctx context.Context, scope DeploymentScope, name string) ([]*PodObservation, error) {
	if !scope.Valid() || !scope.AllowsResource("pods") {
		return nil, errObservation
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	row, cli, err := s.observedClient(ctx, scope)
	if err != nil {
		return nil, err
	}
	deployments, err := observedDeployments(ctx, cli, scope.Namespace, scope.Targets)
	if err != nil {
		return nil, err
	}
	_, sets, err := observedReplicaSets(ctx, cli, scope.Namespace, deployments, "")
	if err != nil {
		return nil, err
	}
	pods, err := observedPods(ctx, cli, scope.Namespace, scope.Targets, sets, name)
	if err != nil {
		return nil, err
	}
	out := make([]*PodObservation, 0, len(pods))
	for _, pod := range pods {
		out = append(out, &PodObservation{
			Kind: "Pod", ClusterID: row.ID, ClusterName: row.Name,
			Name: pod.Name, UID: pod.UID, DeploymentName: pod.DeploymentName, ReplicaSetName: pod.ReplicaSetName,
			Phase: pod.Phase, NodeName: pod.NodeName, Image: pod.Image, Ready: pod.Ready, Restarts: pod.Restarts,
			Deleting: pod.Deleting, CreatedAt: pod.CreatedAt,
		})
	}
	return out, nil
}

// ObserveEvents 返回 involvedObject 落在目标 Deployment 归属树内的事件。
// 事件正文按 4 KiB 截断，避免把长日志搬过 RPC 边界。
func (s *Services) ObserveEvents(ctx context.Context, scope DeploymentScope, name string) ([]*EventObservation, error) {
	if !scope.Valid() || !scope.AllowsResource("events") {
		return nil, errObservation
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	row, cli, err := s.observedClient(ctx, scope)
	if err != nil {
		return nil, err
	}
	deployments, err := observedDeployments(ctx, cli, scope.Namespace, scope.Targets)
	if err != nil {
		return nil, err
	}
	_, sets, err := observedReplicaSets(ctx, cli, scope.Namespace, deployments, "")
	if err != nil {
		return nil, err
	}
	pods, err := observedPods(ctx, cli, scope.Namespace, scope.Targets, sets, "")
	if err != nil {
		return nil, err
	}
	targets := make(map[string]eventTarget, len(deployments)+len(sets)+len(pods))
	for uid, name := range deployments {
		targets[uid] = eventTarget{Kind: "Deployment", Name: name, DeploymentName: name}
	}
	for uid, set := range sets {
		targets[uid] = eventTarget{Kind: "ReplicaSet", Name: set.Name, DeploymentName: set.DeploymentName}
	}
	for _, pod := range pods {
		targets[pod.UID] = eventTarget{Kind: "Pod", Name: pod.Name, DeploymentName: pod.DeploymentName}
	}
	events, err := observedEvents(ctx, cli, scope.Namespace, targets, name)
	if err != nil {
		return nil, err
	}
	out := make([]*EventObservation, 0, len(events))
	for _, event := range events {
		out = append(out, &EventObservation{
			Kind: "Event", ClusterID: row.ID, ClusterName: row.Name,
			Name: event.Name, UID: event.UID, Type: event.Type, Reason: event.Reason, Message: event.Message,
			Count: event.Count, FirstTimestamp: event.FirstTimestamp, LastTimestamp: event.LastTimestamp,
			InvolvedKind: event.InvolvedKind, InvolvedName: event.InvolvedName, DeploymentName: event.DeploymentName,
		})
	}
	return out, nil
}

// observedClient 校验策略绑定的集群仍是健康 kubeconfig 导入，并构建与
// ObserveDeployments 同口径的 TLS 客户端。
func (s *Services) observedClient(ctx context.Context, scope DeploymentScope) (*db.TableCluster, *cluster.Client, error) {
	var row db.TableCluster
	if err := s.DB.WithContext(ctx).Where("id = ?", scope.ClusterID).First(&row).Error; err != nil ||
		row.ID != scope.ClusterID || row.APIServerURL != scope.APIServer || row.APIServerSkipVerifyHostname ||
		row.ImportType != cluster.ImportTypeKubeconfig || derefStr(row.ImportStatus) != "success" {
		return nil, nil, errObservation
	}
	client, err := cluster.BuildClient(&row)
	if err != nil || client.TLSConfig == nil || client.TLSConfig.InsecureSkipVerify {
		return nil, nil, errObservation
	}
	return &row, client, nil
}

type objectListPage[T any] struct {
	Kind     string `json:"kind"`
	Metadata struct {
		ResourceVersion string `json:"resourceVersion"`
		Continue        string `json:"continue"`
	} `json:"metadata"`
	Items []T `json:"items"`
}

// walkObjects 是 live 只读列表的单一翻页内核：拒绝重定向、固定 200/页、
// 跨页 resourceVersion 必须一致、UID 去重、最多 12 页。
func walkObjects[T any](ctx context.Context, cli *cluster.Client, path, kind, accept string, uid func(*T) string, visit func(*T) error) error {
	client := *cli.HTTP
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	seen := map[string]bool{}
	cursors := map[string]bool{}
	cursor, version := "", ""
	for range 12 {
		q := url.Values{"limit": {"200"}}
		if cursor != "" {
			q.Set("continue", cursor)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, cli.Host+path+"?"+q.Encode(), nil)
		if err != nil {
			return errObservation
		}
		req.Header.Set("Accept", accept)
		if cli.BearerToken != "" {
			req.Header.Set("Authorization", "Bearer "+cli.BearerToken)
		}
		page, err := readObjectList[T](&client, req)
		if err != nil || page.Kind != kind || page.Items == nil || page.Metadata.ResourceVersion == "" ||
			(version != "" && page.Metadata.ResourceVersion != version) {
			return errObservation
		}
		version = page.Metadata.ResourceVersion
		for i := range page.Items {
			item := &page.Items[i]
			id := uid(item)
			if id == "" || seen[id] {
				return errObservation
			}
			seen[id] = true
			if err := visit(item); err != nil {
				return err
			}
		}
		cursor = page.Metadata.Continue
		if cursor == "" {
			return nil
		}
		if cursors[cursor] || len(cursor) > 8192 {
			return errObservation
		}
		cursors[cursor] = true
	}
	return errObservation
}

func readObjectList[T any](client *http.Client, req *http.Request) (*objectListPage[T], error) {
	resp, err := client.Do(req)
	if err != nil {
		return nil, errObservation
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errObservation
	}
	const maxBytes = 8 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	var page objectListPage[T]
	if err != nil || len(body) > maxBytes || json.Unmarshal(body, &page) != nil {
		return nil, errObservation
	}
	return &page, nil
}

func observedDeployments(ctx context.Context, cli *cluster.Client, ns string, targets map[string]string) (map[string]string, error) {
	byUID := make(map[string]string, len(targets))
	path := "/apis/apps/v1/namespaces/" + url.PathEscape(ns) + "/deployments"
	err := walkObjects[workloadDeployment](ctx, cli, path, "DeploymentList", "application/json",
		func(item *workloadDeployment) string { return item.Metadata.UID },
		func(item *workloadDeployment) error {
			meta := item.Metadata
			if meta.Namespace != ns || meta.Name == "" {
				return errObservation
			}
			if _, ok := targets[meta.Name]; ok {
				byUID[meta.UID] = meta.Name
			}
			return nil
		})
	return byUID, err
}

type observedReplicaSet struct {
	Name              string
	UID               string
	DeploymentName    string
	DeploymentUID     string
	Replicas          int32
	ReadyReplicas     int32
	AvailableReplicas int32
	CreatedAt         *time.Time
	Deleting          bool
}

func observedReplicaSets(ctx context.Context, cli *cluster.Client, ns string, deployments map[string]string, name string) ([]*observedReplicaSet, map[string]*observedReplicaSet, error) {
	out := make([]*observedReplicaSet, 0, len(deployments))
	byUID := make(map[string]*observedReplicaSet, len(deployments))
	path := "/apis/apps/v1/namespaces/" + url.PathEscape(ns) + "/replicasets"
	err := walkObjects[workloadReplicaSet](ctx, cli, path, "ReplicaSetList", "application/json",
		func(item *workloadReplicaSet) string { return item.Metadata.UID },
		func(item *workloadReplicaSet) error {
			meta := item.Metadata
			if meta.Namespace != ns || meta.Name == "" {
				return errObservation
			}
			owner := item.controller("Deployment")
			if owner == nil {
				return nil
			}
			deploymentName, ok := deployments[owner.UID]
			if !ok || owner.Name != deploymentName {
				return nil
			}
			set := &observedReplicaSet{
				Name: meta.Name, UID: meta.UID, DeploymentName: deploymentName, DeploymentUID: owner.UID,
				Replicas: item.Status.Replicas, ReadyReplicas: item.Status.ReadyReplicas,
				AvailableReplicas: item.Status.AvailableReplicas,
				CreatedAt:         meta.CreationTimestamp, Deleting: meta.DeletionTimestamp != nil,
			}
			if name != "" && meta.Name != name {
				return nil
			}
			if item.Spec.Replicas != nil {
				set.Replicas = *item.Spec.Replicas
			}
			byUID[set.UID] = set
			out = append(out, set)
			if len(out) > MaxObserverRelatedItems {
				return errObservation
			}
			return nil
		})
	if err != nil {
		return nil, nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, byUID, nil
}

type observedPodView struct {
	Name           string
	UID            string
	DeploymentName string
	ReplicaSetName string
	Phase          string
	NodeName       string
	Image          string
	Ready          bool
	Restarts       int32
	Deleting       bool
	CreatedAt      *time.Time
}

func observedPods(ctx context.Context, cli *cluster.Client, ns string, targets map[string]string, sets map[string]*observedReplicaSet, name string) ([]*observedPodView, error) {
	out := make([]*observedPodView, 0, len(sets))
	counts := make(map[string]int, len(sets))
	path := "/api/v1/namespaces/" + url.PathEscape(ns) + "/pods"
	err := walkObjects[runtimeItem](ctx, cli, path, "PodList", "application/json",
		func(item *runtimeItem) string { return item.Metadata.UID },
		func(item *runtimeItem) error {
			meta := item.Metadata
			if meta.Namespace != ns || meta.Name == "" {
				return errObservation
			}
			owner := item.controller("ReplicaSet")
			if owner == nil {
				return nil
			}
			set := sets[owner.UID]
			if set == nil || owner.Name != set.Name {
				return nil
			}
			container := targets[set.DeploymentName]
			if name != "" && meta.Name != name {
				return nil
			}
			view := item.pod(container)
			out = append(out, &observedPodView{
				Name: meta.Name, UID: meta.UID, DeploymentName: set.DeploymentName, ReplicaSetName: set.Name,
				Phase: item.Status.Phase, NodeName: item.Spec.NodeName, Image: view.Image, Ready: view.Ready,
				Restarts: view.Restarts, Deleting: view.Terminating, CreatedAt: meta.CreationTimestamp,
			})
			counts[set.DeploymentName]++
			if counts[set.DeploymentName] > MaxObserverPodsPerDeployment {
				return errObservation
			}
			if len(out) > MaxObserverRelatedItems {
				return errObservation
			}
			return nil
		})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].DeploymentName != out[j].DeploymentName {
			return out[i].DeploymentName < out[j].DeploymentName
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

type observedEvent struct {
	Name           string
	UID            string
	Type           string
	Reason         string
	Message        string
	Count          int32
	FirstTimestamp *time.Time
	LastTimestamp  *time.Time
	InvolvedKind   string
	InvolvedName   string
	DeploymentName string
}

func observedEvents(ctx context.Context, cli *cluster.Client, ns string, targets map[string]eventTarget, name string) ([]*observedEvent, error) {
	out := make([]*observedEvent, 0, 16)
	path := "/api/v1/namespaces/" + url.PathEscape(ns) + "/events"
	err := walkObjects[workloadEvent](ctx, cli, path, "EventList", "application/json",
		func(item *workloadEvent) string { return item.Metadata.UID },
		func(item *workloadEvent) error {
			meta := item.Metadata
			involved := item.InvolvedObject
			if meta.Namespace != ns || meta.Name == "" || involved.Namespace != ns {
				return errObservation
			}
			target, ok := targets[involved.UID]
			if !ok || target.Kind != involved.Kind || target.Name != involved.Name {
				return nil
			}
			if name != "" && involved.Name != name {
				return nil
			}
			out = append(out, &observedEvent{
				Name: meta.Name, UID: meta.UID, Type: item.Type, Reason: item.Reason,
				Message: clipObservedText(item.Message, maxObservedEventMessage), Count: item.Count,
				FirstTimestamp: eventTime(item.FirstTimestamp, item.EventTime),
				LastTimestamp:  eventTime(item.LastTimestamp, item.EventTime),
				InvolvedKind:   involved.Kind, InvolvedName: involved.Name, DeploymentName: target.DeploymentName,
			})
			if len(out) > MaxObserverRelatedItems {
				return errObservation
			}
			return nil
		})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		left, right := out[i], out[j]
		if !left.observedAt().Equal(right.observedAt()) {
			return left.observedAt().After(right.observedAt())
		}
		return left.Name < right.Name
	})
	return out, nil
}

func (event *observedEvent) observedAt() time.Time {
	if event.LastTimestamp != nil {
		return *event.LastTimestamp
	}
	if event.FirstTimestamp != nil {
		return *event.FirstTimestamp
	}
	return time.Time{}
}

// eventTime 对齐 events.k8s.io 的 eventTime 与 core/v1 的 first/lastTimestamp。
func eventTime(primary, fallback *time.Time) *time.Time {
	if primary != nil && !primary.IsZero() {
		return primary
	}
	if fallback != nil && !fallback.IsZero() {
		return fallback
	}
	return nil
}

// clipObservedText 按字节上限截断并保持 UTF-8 完整，避免事件正文无界外送。
func clipObservedText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…"
}
