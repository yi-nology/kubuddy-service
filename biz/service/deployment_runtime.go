package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/cluster"
)

type observerOwner struct {
	UID        string `json:"uid"`
	Name       string `json:"name"`
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Controller bool   `json:"controller"`
}

type runtimeItem struct {
	Metadata struct {
		Namespace         string            `json:"namespace"`
		Name              string            `json:"name"`
		UID               string            `json:"uid"`
		Labels            map[string]string `json:"labels"`
		CreationTimestamp *time.Time        `json:"creationTimestamp"`
		DeletionTimestamp *time.Time        `json:"deletionTimestamp"`
		OwnerReferences   []observerOwner   `json:"ownerReferences"`
	} `json:"metadata"`
	Spec struct {
		NodeName   string              `json:"nodeName"`
		Containers []observerContainer `json:"containers"`
	} `json:"spec"`
	Status struct {
		Phase      string                          `json:"phase"`
		Conditions []struct{ Type, Status string } `json:"conditions"`
		Containers []struct {
			Name         string `json:"name"`
			Ready        bool   `json:"ready"`
			ImageID      string `json:"imageID"`
			RestartCount int32  `json:"restartCount"`
		} `json:"containerStatuses"`
	} `json:"status"`
}

func controllerOf(refs []observerOwner, kind string) *observerOwner {
	var found *observerOwner
	for i := range refs {
		ref := &refs[i]
		if !ref.Controller {
			continue
		}
		if found != nil || ref.Kind != kind || ref.APIVersion != "apps/v1" || ref.UID == "" || ref.Name == "" {
			return nil
		}
		found = ref
	}
	return found
}

func (item *runtimeItem) controller(kind string) *observerOwner {
	return controllerOf(item.Metadata.OwnerReferences, kind)
}

func (item *runtimeItem) pod(container string) observedPod {
	pod := observedPod{Name: item.Metadata.Name, Terminating: item.Metadata.DeletionTimestamp != nil}
	matches := 0
	for _, c := range item.Spec.Containers {
		if c.Name == container {
			pod.Image = c.Image
			matches++
		}
	}
	if matches != 1 {
		return pod
	}
	ready := false
	for _, condition := range item.Status.Conditions {
		if condition.Type == "Ready" {
			ready = condition.Status == "True"
		}
	}
	statuses := 0
	for _, c := range item.Status.Containers {
		if c.Name == container {
			statuses++
			pod.Ready = ready && c.Ready && item.Status.Phase == "Running" && !pod.Terminating
			pod.ImageID = c.ImageID
			pod.Restarts = c.RestartCount
		}
	}
	if statuses != 1 {
		pod.Ready = false
	}
	return pod
}

// Join controllers by UID and name, never by application label or name prefix.
// An old or terminating owned Pod remains visible until it has actually gone.
func observeRuntime(ctx context.Context, cli *cluster.Client, ns string, owners map[string]*DeploymentObservation) error {
	type replicaSet struct {
		name       string
		deleting   bool
		deployment *DeploymentObservation
	}
	sets := map[string]replicaSet{}
	err := walkRuntime(ctx, cli, ns, true, func(item *runtimeItem) error {
		parent := item.controller("Deployment")
		if parent == nil {
			return nil
		}
		view := owners[parent.UID]
		if view != nil && view.Data.Metadata.Name == parent.Name {
			sets[item.Metadata.UID] = replicaSet{item.Metadata.Name, item.Metadata.DeletionTimestamp != nil, view}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return walkRuntime(ctx, cli, ns, false, func(item *runtimeItem) error {
		ref := item.controller("ReplicaSet")
		if ref == nil {
			return nil
		}
		rs, ok := sets[ref.UID]
		if !ok || ref.Name != rs.name {
			return nil
		}
		rollout := &rs.deployment.Rollout
		if len(rollout.Pods) >= MaxObserverPodsPerDeployment {
			return errObservation
		}
		pod := item.pod(rollout.Container)
		if rs.deleting {
			pod.Terminating = true
			pod.Ready = false
		}
		rollout.Pods = append(rollout.Pods, pod)
		return nil
	})
}

type runtimePage struct {
	Kind     string `json:"kind"`
	Metadata struct {
		ResourceVersion string `json:"resourceVersion"`
		Continue        string `json:"continue"`
	} `json:"metadata"`
	Items []runtimeItem `json:"items"`
}

func walkRuntime(ctx context.Context, cli *cluster.Client, ns string, replicaSets bool, visit func(*runtimeItem) error) error {
	path, kind := "/api/v1/namespaces/"+ns+"/pods", "PodList"
	accept := "application/json"
	if replicaSets {
		path, kind = "/apis/apps/v1/namespaces/"+ns+"/replicasets", "PartialObjectMetadataList"
		accept = "application/json;as=PartialObjectMetadataList;g=meta.k8s.io;v=v1"
	}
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
		page, err := readRuntimePage(&client, req)
		if err != nil || page.Kind != kind || page.Items == nil || page.Metadata.ResourceVersion == "" ||
			(version != "" && page.Metadata.ResourceVersion != version) {
			return errObservation
		}
		version = page.Metadata.ResourceVersion
		for i := range page.Items {
			item := &page.Items[i]
			m := item.Metadata
			if m.Namespace != ns || m.Name == "" || m.UID == "" || seen[m.UID] {
				return errObservation
			}
			seen[m.UID] = true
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

func readRuntimePage(client *http.Client, req *http.Request) (*runtimePage, error) {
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
	var page runtimePage
	if err != nil || len(body) > maxBytes || json.Unmarshal(body, &page) != nil {
		return nil, errObservation
	}
	return &page, nil
}
