package service

// /cluster-cache/search 的组/命中元数据与组顺序对齐原版（2026-12-19 43 双侧 API 对拍）。

import "testing"

func TestSearchTypeListMetadata(t *testing.T) {
	s := &Services{}
	list := s.searchTypeList(nil, nil)
	if len(list) != len(cachedResourceList) {
		t.Fatalf("searchTypeList len = %d, want %d", len(list), len(cachedResourceList))
	}
	byKey := map[string]searchableType{}
	for _, it := range list {
		byKey[it.apiGroup+"/"+it.resource] = it
	}
	cases := []struct {
		key        string
		kind       string
		apiVersion string
		namespaced bool
	}{
		{"/pods", "Pod", "v1", true},
		{"/namespaces", "Namespace", "v1", false},
		{"/nodes", "Node", "v1", false},
		{"/events", "Event", "v1", true},
		{"apps/deployments", "Deployment", "apps/v1", true},
		{"apps/statefulsets", "StatefulSet", "apps/v1", true},
		{"batch/cronjobs", "CronJob", "batch/v1", true},
		{"autoscaling/horizontalpodautoscalers", "HorizontalPodAutoscaler", "autoscaling/v2", true},
		{"apiextensions.k8s.io/customresourcedefinitions", "CustomResourceDefinition", "apiextensions.k8s.io/v1", false},
		{"networking.k8s.io/ingresses", "Ingress", "networking.k8s.io/v1", true},
		{"admissionregistration.k8s.io/mutatingwebhookconfigurations", "MutatingWebhookConfiguration", "admissionregistration.k8s.io/v1", false},
		{"node.k8s.io/runtimeclasses", "RuntimeClass", "node.k8s.io/v1", false},
	}
	for _, tc := range cases {
		got, ok := byKey[tc.key]
		if !ok {
			t.Fatalf("%s missing from searchTypeList", tc.key)
		}
		if got.kind != tc.kind || got.apiVersion != tc.apiVersion || got.namespaced != tc.namespaced {
			t.Errorf("%s = {kind:%q apiVersion:%q namespaced:%v}, want {%q %q %v}",
				tc.key, got.kind, got.apiVersion, got.namespaced, tc.kind, tc.apiVersion, tc.namespaced)
		}
		if _, ok := searchResourceMetaByType[tc.key]; !ok {
			t.Errorf("searchResourceMetaByType missing %s", tc.key)
		}
	}
}

func TestSearchTypeListResourceFilterKey(t *testing.T) {
	s := &Services{}
	if got := s.searchTypeList(nil, []string{"/pods"}); len(got) != 1 || got[0].resource != "pods" {
		t.Fatalf("resources=/pods => %+v, want only pods", got)
	}
	if got := s.searchTypeList(nil, []string{"pods"}); len(got) != 0 {
		t.Fatalf("resources=pods => %+v, want none (原版只认带前导斜杠的规范键)", got)
	}
	if got := s.searchTypeList(nil, []string{"apps/deployments"}); len(got) != 1 || got[0].resource != "deployments" {
		t.Fatalf("resources=apps/deployments => %+v, want only deployments", got)
	}
	if got := s.searchTypeList(nil, []string{"deployments"}); len(got) != 0 {
		t.Fatalf("resources=deployments => %+v, want none", got)
	}
}

func TestSearchTypeListOrder(t *testing.T) {
	s := &Services{}
	list := s.searchTypeList(nil, nil)
	wantPrefix := []string{"/pods", "apps/deployments", "apps/statefulsets", "apps/daemonsets", "batch/jobs", "batch/cronjobs", "/services"}
	for i, want := range wantPrefix {
		got := list[i].apiGroup + "/" + list[i].resource
		if got != want {
			t.Fatalf("searchTypeList[%d] = %q, want %q", i, got, want)
		}
	}
	// 组顺序需按 typeRank 单调不降
	lastRank := -1
	for i, it := range list {
		rank := cacheSearchTypeRank(it.apiGroup, it.resource)
		if rank < lastRank {
			t.Fatalf("rank decreases at %d (%s: %d < %d)", i, it.resource, rank, lastRank)
		}
		lastRank = rank
	}
}
