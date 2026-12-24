package service

// Helm 并行读性能钉测（2026-12-20 第二轮）：
//   - 受管资源实时状态并发拉取且输出顺序不变（失败项仍为「查询失败」）
//   - release 关联 Pods/Deployments 两次查询并行发出，输出顺序 Pods → Deployments

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

func TestFetchHelmManagedResourcesParallelPreservesOrder(t *testing.T) {
	refs := make([]helmManifestObject, 0, 10)
	for i := range 10 {
		refs = append(refs, helmManifestObject{
			kind: "ConfigMap", name: fmt.Sprintf("cm-%d", i), namespace: "ns",
			apiGroupVersion: "v1", resource: "configmaps", namespaced: true,
		})
	}
	var inFlight, maxInFlight int32
	get := func(url string) (string, error) {
		cur := atomic.AddInt32(&inFlight, 1)
		for {
			prev := atomic.LoadInt32(&maxInFlight)
			if cur <= prev || atomic.CompareAndSwapInt32(&maxInFlight, prev, cur) {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
		atomic.AddInt32(&inFlight, -1)
		if strings.Contains(url, "cm-3") {
			return "", errors.New("boom")
		}
		return "{\"metadata\":{\"creationTimestamp\":\"2026-01-01T00:00:00Z\"}}", nil
	}
	out := fetchHelmManagedResources(refs, get)
	if len(out) != len(refs) {
		t.Fatalf("输出条数 = %d, want %d", len(out), len(refs))
	}
	for i := range refs {
		if out[i].Name != refs[i].name || out[i].Kind != refs[i].kind {
			t.Fatalf("第 %d 项顺序不符: %+v (want %s)", i, out[i], refs[i].name)
		}
	}
	if out[3].Status != "查询失败" {
		t.Fatalf("失败项状态 = %q, want 查询失败", out[3].Status)
	}
	if out[0].Status != "Ready" {
		t.Fatalf("成功项状态 = %q, want Ready", out[0].Status)
	}
	maxSeen := atomic.LoadInt32(&maxInFlight)
	if maxSeen < 2 {
		t.Fatalf("受管资源拉取未并发（maxInFlight=%d）", maxSeen)
	}
	if maxSeen > helmManagedResourceFetchConcurrency {
		t.Fatalf("并发超过上限 %d: maxInFlight=%d", helmManagedResourceFetchConcurrency, maxSeen)
	}
}

func TestHelmPollResourceStatusFetchesPodsAndDeploymentsConcurrently(t *testing.T) {
	var mu sync.Mutex
	inFlight, maxInFlight := 0, 0
	arrived := make(chan struct{})
	var once sync.Once
	srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		inFlight++
		if inFlight > maxInFlight {
			maxInFlight = inFlight
		}
		if inFlight >= 2 {
			once.Do(func() { close(arrived) })
		}
		mu.Unlock()
		select {
		case <-arrived:
		case <-time.After(600 * time.Millisecond):
		}
		mu.Lock()
		inFlight--
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/pods") {
			_, _ = w.Write([]byte("{\"items\":[{\"metadata\":{\"name\":\"pod-a\"},\"status\":{\"phase\":\"Running\"}}]}"))
			return
		}
		_, _ = w.Write([]byte("{\"items\":[{\"metadata\":{\"name\":\"dep-a\"},\"status\":{\"replicas\":1,\"readyReplicas\":1}}]}"))
	})
	defer srv.Close()

	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{})
	fixInsertCluster(t, d, "c1", "cluster1", srv.URL)
	s := &Services{DB: d, Cfg: &config.Config{}}

	statuses := s.helmPollResourceStatus(context.Background(), "c1", "ns", "rel")
	mu.Lock()
	maxSeen := maxInFlight
	mu.Unlock()
	if maxSeen < 2 {
		t.Fatalf("Pods/Deployments 查询未并行（maxInFlight=%d）", maxSeen)
	}
	if len(statuses) != 2 {
		t.Fatalf("状态条数 = %d, want 2 (%+v)", len(statuses), statuses)
	}
	if statuses[0].Kind != "Pod" || statuses[0].Name != "pod-a" || statuses[0].Status != "Running" {
		t.Fatalf("第 1 项应为 Pod pod-a Running: %+v", statuses[0])
	}
	if statuses[1].Kind != "Deployment" || statuses[1].Name != "dep-a" || statuses[1].Status != "Ready" {
		t.Fatalf("第 2 项应为 Deployment dep-a Ready: %+v", statuses[1])
	}
}
