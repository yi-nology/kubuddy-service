package service

import (
	"reflect"
	"testing"
)

// TestClusterCacheOrderClauses 钉住 ISSUE-138 的服务端排序口径。
//
// 原版 43 活体实测：点「创建时间」表头发
// `orderBy=creationTime&sortOrder=asc`；点第二次发 sortOrder=desc。
func TestClusterCacheOrderClauses(t *testing.T) {
	cases := []struct {
		name      string
		orderBy   string
		sortOrder string
		want      []string
	}{
		{"默认（orderBy 空）⇒ 创建时间降序", "", "", []string{"d.k8s_creation_timestamp DESC"}},
		{"name ⇒ 集群/名称空间/对象名升序", "name", "", []string{"c.name ASC", "d.k8s_namespace ASC", "d.k8s_name ASC"}},
		{"creationTime + asc", "creationTime", "asc", []string{"d.k8s_creation_timestamp ASC"}},
		{"creationTime + ASC（大小写不敏感）", "creationTime", " ASC ", []string{"d.k8s_creation_timestamp ASC"}},
		{"creationTime + desc", "creationTime", "desc", []string{"d.k8s_creation_timestamp DESC"}},
		{"creationTime + 非法值 ⇒ 降序", "creationTime", "sideways", []string{"d.k8s_creation_timestamp DESC"}},
		{"未知 orderBy ⇒ 创建时间降序（不能变成 name）", "creationTime,asc", "", []string{"d.k8s_creation_timestamp DESC"}},
	}
	for _, tc := range cases {
		got := clusterCacheOrderClauses(tc.orderBy, tc.sortOrder)
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}
