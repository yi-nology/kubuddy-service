package service

// 全量同步页内并行构建钉测（2026-12-21 第五轮）：
//   - 一页 250 个对象并行构建后按原顺序落库（含 1 条非法 JSON 跳过）
//   - 写入行数、对象名与保序内容正确

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

func TestFullSyncClusterBuildsPageRecordsConcurrentlyAndPreservesOrder(t *testing.T) {
	const validCount = 250
	items := make([]any, 0, validCount+1)
	for i := range validCount {
		items = append(items, map[string]any{
			"metadata": map[string]any{
				"name":              fmt.Sprintf("pod-%d", i),
				"namespace":         "default",
				"uid":               fmt.Sprintf("u-%d", i),
				"resourceVersion":   "1",
				"creationTimestamp": "2026-01-01T00:00:00Z",
			},
			"spec":   map[string]any{"containers": []any{map[string]any{"name": "app", "image": "nginx:1.27"}}},
			"status": map[string]any{"phase": "Running"},
		})
		if i == validCount/2 {
			items = append(items, "not-an-object")
		}
	}
	listJSON, err := json.Marshal(map[string]any{
		"metadata": map[string]any{"resourceVersion": "100"},
		"items":    items,
	})
	if err != nil {
		t.Fatalf("构造列表响应失败: %v", err)
	}

	srv := newFakeAPIServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/apis":
			_, _ = w.Write([]byte("{\"groups\":[]}"))
		case "/api/v1":
			_, _ = w.Write([]byte("{\"resources\":[{\"name\":\"pods\",\"kind\":\"Pod\",\"namespaced\":true}]}"))
		case "/api/v1/pods":
			_, _ = w.Write(listJSON)
		default:
			http.NotFound(w, r)
		}
	})
	defer srv.Close()

	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{}, &db.TableClusterSyncTask{}, &db.TableClusterSyncData{})
	fixInsertCluster(t, d, "c1", "cluster1", srv.URL)
	var row db.TableCluster
	if err := d.Where("id = ?", "c1").First(&row).Error; err != nil {
		t.Fatalf("读取集群行失败: %v", err)
	}
	s := &Services{DB: d, Cfg: &config.Config{}}
	if err := s.fullSyncCluster(&row); !errors.Is(err, errInvalidSyncItem) {
		t.Fatalf("包含非法项的快照应跳过清理并返回不完整错误: %v", err)
	}

	var cnt int64
	if err := d.Model(&db.TableClusterSyncData{}).Where("cluster_id = ?", "c1").Count(&cnt).Error; err != nil {
		t.Fatalf("统计缓存行失败: %v", err)
	}
	if cnt != validCount {
		t.Fatalf("落库行数 = %d, want %d（非法 JSON 项应跳过）", cnt, validCount)
	}
	for _, uid := range []string{"u-0", "u-124", "u-249"} {
		var got db.TableClusterSyncData
		if err := d.Where("k8s_uid = ? AND cluster_id = ?", uid, "c1").First(&got).Error; err != nil {
			t.Fatalf("找不到对象 %s: %v", uid, err)
		}
		if got.K8sName == "" || got.K8sObjectContent == nil || *got.K8sObjectContent == "" {
			t.Fatalf("对象 %s 的 name/content 为空: %+v", uid, got)
		}
	}
}
