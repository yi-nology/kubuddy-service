package service

// 议题 1 的表驱动单测：DELETE /api/cluster.kuboard.cn/v4/cluster 的**存在性语义**。
//
// 上游真相源：cn/kuboard/cluster/ClusterService.java:482-506（deleteClusterById）
//
//	ClusterEntity clusterEntity = (ClusterEntity)this.clusterMapper.selectById(uid);
//	if (clusterEntity != null) {
//	    this.clusterNameCache.evictClusterName2IdCache(clusterEntity.getName());
//	}
//	this.clusterNameCache.evictClusterId2NameCache(uid);
//	Integer deleted = this.clusterMapper.deleteById(uid);
//	...
//	return deleted;
//
// ⇒ **集群不存在时有 null 守卫** ⇒ 跳过名字驱逐 ⇒ deleteById 影响 0 行 ⇒
// 200 + 信封 data=0（**不是 500**）。
// （实测原版：DELETE ?uid=nonexistent-uid → HTTP 200 / data=0。）

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/yi-nology/kubuddy-service/model/cluster"
)

// TestDeleteClusterExistenceSemantics 表驱动钉住「存在 ⇒ data=1 / 不存在 ⇒ data=0，
// 两者都是 200」。
func TestDeleteClusterExistenceSemantics(t *testing.T) {
	cases := []struct {
		name     string
		seed     bool
		wantData int
	}{
		{name: "集群存在 ⇒ 删掉 1 行", seed: true, wantData: 1},
		{name: "集群不存在 ⇒ 删掉 0 行（null 守卫，不报错）", seed: false, wantData: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newClusterDeleteServices(t)
			const uid = "q1-uid"
			if tc.seed {
				seedClusterWithDeps(t, s, uid, "q1-cluster")
			}

			c := newClusterDeleteCtx()
			s.deleteClusterById(context.Background(), c, &cluster.ClusterControllerDeleteClusterByIdReq{UID: uid})

			if got := c.Response.StatusCode(); got != 200 {
				t.Fatalf("状态码 = %d, want 200 (body=%s)", got, c.Response.Body())
			}
			var env struct {
				Code int `json:"code"`
				Data int `json:"data"`
			}
			if err := json.Unmarshal(c.Response.Body(), &env); err != nil {
				t.Fatalf("解析信封失败: %v (body=%s)", err, c.Response.Body())
			}
			if env.Code != 200 {
				t.Fatalf("信封 code = %d, want 200", env.Code)
			}
			if env.Data != tc.wantData {
				t.Fatalf("信封 data = %d, want %d", env.Data, tc.wantData)
			}
			// 两种情形都不应留下集群行
			if n := countRows(t, s, "kb_cluster"); n != 0 {
				t.Fatalf("kb_cluster 剩余 %d 行, want 0", n)
			}
		})
	}
}
