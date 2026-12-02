package service

// cluster-cache/searchable-types 的排序口径单测。
//
// 上游真相源：
//   - cn/kuboard/cluster/cache/ClusterCacheSearchService.java:59-105
//     （TYPE_PRIORITY 权重表，共 46 条）；
//   - 同文件 :106（UNKNOWN_TYPE_RANK = 1100）；
//   - 同文件 :157-160（typeRank：命中取权重，未命中一律 1100 —— 不是 0，
//     也不是「排到最后」）；
//   - 同文件 :451-455（listSearchableTypes 末尾排序：typeRank 升序 →
//     apiGroup 升序 → resource 升序）。
//
// 上游 typeKey（同文件 :498-500）= apiGroup + "/" + resource，core 组 apiGroup
// 为空 ⇒ "/pods"。

import (
	"testing"

	model_cluster "github.com/yi-nology/kubuddy-service/model/cluster"
)

// TestCacheSearchTypeRank 钉住「命中取权重 / 未命中 1100」。
func TestCacheSearchTypeRank(t *testing.T) {
	cases := []struct {
		apiGroup string
		resource string
		want     int
	}{
		{apiGroup: "", resource: "pods", want: 100},
		{apiGroup: "apps", resource: "deployments", want: 200},
		{apiGroup: "apps", resource: "statefulsets", want: 210},
		{apiGroup: "batch", resource: "cronjobs", want: 310},
		{apiGroup: "networking.k8s.io", resource: "ingresses", want: 410},
		{apiGroup: "rbac.authorization.k8s.io", resource: "clusterrolebindings", want: 1040},
		{apiGroup: "coordination.k8s.io", resource: "leases", want: 1470},
		// 未命中 ⇒ 1100
		{apiGroup: "example.com", resource: "widgets", want: 1100},
		{apiGroup: "", resource: "notexists", want: 1100},
	}
	for _, tc := range cases {
		if got := cacheSearchTypeRank(tc.apiGroup, tc.resource); got != tc.want {
			t.Fatalf("cacheSearchTypeRank(%q, %q) = %d, want %d",
				tc.apiGroup, tc.resource, got, tc.want)
		}
	}
}

// TestCacheSearchTypePriorityTable 钉住权重表本身（防逐条漂移）。
func TestCacheSearchTypePriorityTable(t *testing.T) {
	want := map[string]int{
		"/pods":                                          100,
		"apps/deployments":                               200,
		"apps/statefulsets":                              210,
		"apps/daemonsets":                                220,
		"batch/jobs":                                     300,
		"batch/cronjobs":                                 310,
		"/services":                                      400,
		"networking.k8s.io/ingresses":                    410,
		"/configmaps":                                    500,
		"/secrets":                                       510,
		"/persistentvolumeclaims":                        600,
		"/persistentvolumes":                             610,
		"storage.k8s.io/storageclasses":                  620,
		"/namespaces":                                    700,
		"/nodes":                                         710,
		"autoscaling/horizontalpodautoscalers":           800,
		"policy/poddisruptionbudgets":                    810,
		"/limitranges":                                   820,
		"/resourcequotas":                                830,
		"scheduling.k8s.io/priorityclasses":              840,
		"networking.k8s.io/networkpolicies":              900,
		"/serviceaccounts":                               1000,
		"rbac.authorization.k8s.io/roles":                1010,
		"rbac.authorization.k8s.io/rolebindings":         1020,
		"rbac.authorization.k8s.io/clusterroles":         1030,
		"rbac.authorization.k8s.io/clusterrolebindings":  1040,
		"/events":                                        1200,
		"/endpoints":                                     1300,
		"discovery.k8s.io/endpointslices":                1310,
		"apiextensions.k8s.io/customresourcedefinitions": 1400,
		"admissionregistration.k8s.io/mutatingwebhookconfigurations":     1410,
		"admissionregistration.k8s.io/validatingwebhookconfigurations":   1410,
		"admissionregistration.k8s.io/validatingadmissionpolicies":       1410,
		"admissionregistration.k8s.io/validatingadmissionpolicybindings": 1410,
		"flowcontrol.apiserver.k8s.io/flowschemas":                       1420,
		"flowcontrol.apiserver.k8s.io/prioritylevelconfigurations":       1420,
		"node.k8s.io/runtimeclasses":                                     1430,
		"resource.k8s.io/resourceclaims":                                 1440,
		"resource.k8s.io/resourceclaimtemplates":                         1440,
		"resource.k8s.io/resourceslices":                                 1440,
		"apiregistration.k8s.io/apiservices":                             1460,
		"storage.k8s.io/volumeattachments":                               1460,
		"storage.k8s.io/csidrivers":                                      1460,
		"storage.k8s.io/csinodes":                                        1460,
		"storage.k8s.io/csistoragecapacities":                            1460,
		"coordination.k8s.io/leases":                                     1470,
	}
	if len(cacheSearchTypePriority) != len(want) {
		t.Fatalf("TYPE_PRIORITY 条目数 = %d, want %d", len(cacheSearchTypePriority), len(want))
	}
	for k, v := range want {
		got, ok := cacheSearchTypePriority[k]
		if !ok {
			t.Fatalf("TYPE_PRIORITY 缺 %q", k)
		}
		if got != v {
			t.Fatalf("TYPE_PRIORITY[%q] = %d, want %d", k, got, v)
		}
	}
}

// TestSortSearchableTypes 钉住排序：typeRank → apiGroup → resource。
func TestSortSearchableTypes(t *testing.T) {
	item := func(apiGroup, resource string) *model_cluster.SearchableTypeItem {
		return &model_cluster.SearchableTypeItem{ApiGroup: apiGroup, Resource: resource}
	}
	out := []*model_cluster.SearchableTypeItem{
		item("", "events"),             // 1200
		item("apps", "deployments"),    // 200
		item("", "pods"),               // 100
		item("example.com", "widgets"), // 1100（未命中）
		item("", "configmaps"),         // 500
		item("apps", "daemonsets"),     // 220
		item("admissionregistration.k8s.io", "validatingwebhookconfigurations"), // 1410
		item("admissionregistration.k8s.io", "mutatingwebhookconfigurations"),   // 1410
		item("storage.k8s.io", "volumeattachments"),                             // 1460
		item("apiregistration.k8s.io", "apiservices"),                           // 1460
	}
	sortSearchableTypes(out)

	want := []string{
		"/pods",               // 100
		"apps/deployments",    // 200
		"apps/daemonsets",     // 220
		"/configmaps",         // 500
		"example.com/widgets", // 1100（未命中）
		"/events",             // 1200
		"admissionregistration.k8s.io/mutatingwebhookconfigurations",   // 1410
		"admissionregistration.k8s.io/validatingwebhookconfigurations", // 1410
		"apiregistration.k8s.io/apiservices",                           // 1460
		"storage.k8s.io/volumeattachments",                             // 1460
	}
	if len(out) != len(want) {
		t.Fatalf("排序后条数 = %d, want %d", len(out), len(want))
	}
	for i, w := range want {
		got := out[i].ApiGroup + "/" + out[i].Resource
		if got != w {
			t.Fatalf("第 %d 项 = %q, want %q（实际顺序 %v）", i, got, w, out)
		}
	}
}
