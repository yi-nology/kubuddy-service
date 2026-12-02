package service

// 议题 4 的表驱动单测：GET /api/cluster.kuboard.cn/v4/cluster-cache/cache-status 的
// data 必须带 staleThresholdMinutes。
//
// 上游真相源：
//   - cn/kuboard/cluster/cache/ClusterCacheService.java:1396-1401
//
//	ConfigClusterSync clusterSyncConfig = this.systemConfig.getSystemConfig(ConfigClusterSync.class);
//	int staleThresholdMinutes = clusterSyncConfig == null ? 60 : clusterSyncConfig.getStaleThresholdMinutes();
//	...
//	result.setStaleThresholdMinutes(staleThresholdMinutes);
//
//   - DTO：cn/kuboard/cluster/cache/model/CacheStatus.java:13（声明序在
//     cachedRowsUpdatedAt 之后 ⇒ 序列化序里是最后一个键）；
//   - 取值源：cn/kuboard/systemconfig/config/ConfigClusterSync.java:74
//     `private int staleThresholdMinutes = 60;`，
//     getter（:194-196）`<= 0 ? 60 : 值`。
//
// 实测原版 data = {"items":[],"type":"watch","pollingIntervalInMinutes":0,"staleThresholdMinutes":60}

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	model_cluster "github.com/yi-nology/kubuddy-service/model/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// TestCacheStatusStaleThresholdMinutes 表驱动钉住 staleThresholdMinutes 的取值口径。
func TestCacheStatusStaleThresholdMinutes(t *testing.T) {
	cases := []struct {
		name string
		// cfg 为 nil ⇒ 不写 ConfigClusterSync 配置行（上游 getSystemConfig 返回 null）
		cfg  map[string]any
		want int
	}{
		{name: "无 ConfigClusterSync 配置行 ⇒ 60（上游 null 兜底）", cfg: nil, want: 60},
		{name: "配置值 15 ⇒ 15", cfg: map[string]any{"staleThresholdMinutes": 15}, want: 15},
		{name: "配置值 0 ⇒ 60（getter 对 <=0 回退）", cfg: map[string]any{"staleThresholdMinutes": 0}, want: 60},
		{name: "配置行缺该键 ⇒ 60（字段初始化值）", cfg: map[string]any{"threadCorePoolSize": 10}, want: 60},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newFixTestDB(t)
			fixMigrate(t, d, &db.TableCluster{}, &db.TableClusterSyncTask{}, &db.TableSystemConfig{})
			store := sysconf.New(d)
			if tc.cfg != nil {
				if err := store.Set("ConfigClusterSync",
					"cn.kuboard.systemconfig.config.ConfigClusterSync", "kuboard-server", tc.cfg); err != nil {
					t.Fatalf("写 ConfigClusterSync 失败: %v", err)
				}
			}
			s := &Services{DB: d, Conf: store}

			c := newFixCtx(http.MethodGet,
				"/api/cluster.kuboard.cn/v4/cluster-cache/cache-status?apiGroup=apps&resource=deployments")
			s.cacheStatus(context.Background(), c,
				&model_cluster.ClusterCacheControllerCacheStatusReq{ApiGroup: "apps", Resource: "deployments"})

			if got := c.Response.StatusCode(); got != http.StatusOK {
				t.Fatalf("状态码 = %d, want 200 (body=%s)", got, c.Response.Body())
			}
			var env struct {
				Data map[string]any `json:"data"`
			}
			if err := json.Unmarshal(c.Response.Body(), &env); err != nil {
				t.Fatalf("解析信封失败: %v (body=%s)", err, c.Response.Body())
			}
			v, ok := env.Data["staleThresholdMinutes"]
			if !ok {
				t.Fatalf("data 必须含 staleThresholdMinutes, body=%s", c.Response.Body())
			}
			got, ok := v.(float64)
			if !ok {
				t.Fatalf("staleThresholdMinutes 类型 = %T, want number", v)
			}
			if int(got) != tc.want {
				t.Fatalf("staleThresholdMinutes = %v, want %d", got, tc.want)
			}
		})
	}
}
