package authz

import "testing"

// 存储键与查找键必须同口径：空 apiGroup（core 组）统一归一到 "api"。
// 曾经存侧保留空串（"->pods"）、查侧归一（"api->pods"）⇒ core 组授权永不命中。
func TestGroupKeyNormalizesEmptyAPIGroup(t *testing.T) {
	cases := []struct {
		group, resource, want string
	}{
		{"", "pods", "api->pods"},
		{"api", "pods", "api->pods"},
		{"apps", "deployments", "apps->deployments"},
		{"*", "*", "*->*"},
	}
	for _, c := range cases {
		if got := GroupKey(c.group, c.resource); got != c.want {
			t.Fatalf("GroupKey(%q,%q) = %q, want %q", c.group, c.resource, got, c.want)
		}
		// 查找侧（ApiResource.Key）与存储侧必须一致。
		if got := (&ApiResource{Group: c.group, Resource: c.resource}).Key(); got != c.want {
			t.Fatalf("Key(%q,%q) = %q, want %q", c.group, c.resource, got, c.want)
		}
	}
}
