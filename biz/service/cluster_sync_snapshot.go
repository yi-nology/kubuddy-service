package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	pkgcluster "github.com/yi-nology/kubuddy-service/pkg/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

var errInvalidSyncItem = errors.New("快照包含缺失 UID 或无法解析的对象")
var errLeaseLost = errors.New("同步实例已失去调度租约")

// #96：重启全量同步 / 重启集群时取消在途轮次的哨兵错误。
var (
	errSyncRestarted    = errors.New("集群同步已被重启请求取消")
	errSyncRunCancelled = errors.New("全量同步轮次已被取消")
)

// clusterSyncEpoch 是每个集群的「同步代次」：restart-full-sync?scope=all /
// restartSync 等重启动作会推进代次 ⇒ 启动时捕获旧代次的全量同步 ctx 与增量
// 循环在下一个 checkSync/拍点发现代次变化后自行退出（不再重建已删除任务、
// 不再把 import_status 提前写回 success）。
var clusterSyncEpoch = struct {
	mu sync.Mutex
	n  map[string]uint64
}{}

func clusterSyncEpochOf(clusterID string) uint64 {
	clusterSyncEpoch.mu.Lock()
	defer clusterSyncEpoch.mu.Unlock()
	return clusterSyncEpoch.n[clusterID]
}

func bumpClusterSyncEpoch(clusterID string) {
	if clusterID == "" {
		return
	}
	clusterSyncEpoch.mu.Lock()
	if clusterSyncEpoch.n == nil {
		clusterSyncEpoch.n = map[string]uint64{}
	}
	clusterSyncEpoch.n[clusterID]++
	clusterSyncEpoch.mu.Unlock()
}

type clusterSyncEpochKey struct{}

type clusterSyncGuard struct {
	clusterID string
	epoch     uint64
}

// withClusterSyncEpoch 把集群当前代次绑定到 ctx：checkSync 据此判断是否已被重启取消。
func withClusterSyncEpoch(ctx context.Context, clusterID string) context.Context {
	if clusterID == "" {
		return ctx
	}
	return context.WithValue(ctx, clusterSyncEpochKey{}, clusterSyncGuard{
		clusterID: clusterID,
		epoch:     clusterSyncEpochOf(clusterID),
	})
}

// fullSyncRunCtxKey 把当前资源的全量轮次（*fullSyncRun）绑定到 ctx：checkSync
// 据此在分页/写库/归档清理的每个检查点感知 run.isCancelled()。
type fullSyncRunCtxKey struct{}

func withFullSyncRun(ctx context.Context, run *fullSyncRun) context.Context {
	if run == nil {
		return ctx
	}
	return context.WithValue(ctx, fullSyncRunCtxKey{}, run)
}

func (s *Services) checkSync(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !s.isLeader() {
		return errLeaseLost
	}
	if g, ok := ctx.Value(clusterSyncEpochKey{}).(clusterSyncGuard); ok &&
		clusterSyncEpochOf(g.clusterID) != g.epoch {
		return errSyncRestarted
	}
	if run, ok := ctx.Value(fullSyncRunCtxKey{}).(*fullSyncRun); ok && run.isCancelled() {
		return errSyncRunCancelled
	}
	return nil
}

// 同一资源的全量、周期增量和临时同步不能交错写入或互相清理。
func (s *Services) lockSync(ctx context.Context, clusterID, group, resource string) (func(), error) {
	key := clusterID + "/" + group + "/" + resource
	for {
		done := make(chan struct{})
		previous, busy := s.syncLocks.LoadOrStore(key, done)
		if !busy {
			return func() { s.syncLocks.Delete(key); close(done) }, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-previous.(chan struct{}):
		}
	}
}

type syncListPage struct {
	Metadata struct {
		Continue        string `json:"continue"`
		ResourceVersion string `json:"resourceVersion"`
	} `json:"metadata"`
	Items []json.RawMessage `json:"items"`
}

// 只有明确读到最后一页才允许做差集。失败后下一轮从第一页重建 seen，
// 不使用已过期的游标。分页期间不持有数据库事务或整份集群对象。
func (s *Services) walkSyncPages(ctx context.Context, cli *pkgcluster.Client, path string, visit func([]json.RawMessage) error) (string, error) {
	var cont, rv string
	for range clusterSyncMaxPages {
		if err := s.checkSync(ctx); err != nil {
			return "", err
		}
		query := fmt.Sprintf("?limit=%d", clusterSyncPageLimit)
		if cont != "" {
			query += "&continue=" + url.QueryEscape(cont)
		}
		raw, err := mcpClusterGet(ctx, cli, path+query)
		if err != nil {
			return "", err
		}
		if err := s.checkSync(ctx); err != nil {
			return "", err
		}
		var list syncListPage
		if err := json.Unmarshal(raw, &list); err != nil {
			return "", fmt.Errorf("解析列表失败: %w", err)
		}
		if list.Items == nil {
			return "", errors.New("同步响应缺少 items 数组")
		}
		if v := list.Metadata.ResourceVersion; v != "" {
			if rv != "" && rv != v {
				return "", errors.New("分页期间快照版本改变")
			}
			rv = v
		}
		if err := visit(list.Items); err != nil {
			return "", err
		}
		if list.Metadata.Continue == "" {
			return rv, s.checkSync(ctx)
		}
		if cont == list.Metadata.Continue {
			return "", errors.New("同步游标未前进")
		}
		cont = list.Metadata.Continue
	}
	return "", fmt.Errorf("同步达到 %d 页上限，快照不完整", clusterSyncMaxPages)
}

// 活表和归档表的物理列顺序可能随升级路径不同。显式映射并在数据库内复制大字段。
const archiveSyncColumns = `id, cluster_id, cluster_sync_task_id, full_sync_batch_id, k8s_uid,
 k8s_api_group, k8s_api_version, k8s_kind, k8s_resource_name, k8s_namespace,
 cluster_id_and_k8s_namespace, k8s_name, k8s_resource_version,
 k8s_owner_uid_1, k8s_owner_uid_2, k8s_owner_uid_3, k8s_object_content,
 k8s_creation_timestamp, column_1, column_2, column_3, create_time, health_value,
 request_cpu_milli, request_memory_byte, k8s_resource_version_num`

// archiveSyncRows 删除已消失的缓存行；仅 events 资源写入归档表 kb_cluster_sync_data_deleted。
//
// #93：对齐上游口径（SyncTaskIncrementalSyncResource.java:916-955 /
// SyncTaskFullSyncResource.java:1752-1779）：只有 group=="" 且 resource=="events"
// 的历史行进入归档表（供事件历史查询 aliveType=dead&resource=events）；其它资源
// 直接物理删除，不再把 pods/secrets/configmaps 等全量写入归档表（避免语义偏差、
// 存储膨胀与敏感对象内容被额外保留）。
//
// 增量路径（clusterName != ""）仍会在事务内读取消失对象的最后内容，提交后用于
// MCP DELETED 广播——但不会把非 events 资源写进归档表。
func (s *Services) archiveSyncRows(ctx context.Context, ids []string, clusterName, apiGroup, resource string) error {
	archive := apiGroup == "" && resource == "events"
	for start := 0; start < len(ids); start += syncDataDeleteChunkSize {
		if err := s.checkSync(ctx); err != nil {
			return err
		}
		chunk := ids[start:min(start+syncDataDeleteChunkSize, len(ids))]
		var removed []db.TableClusterSyncData
		err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			cols := "id"
			if clusterName != "" {
				cols += ", k8s_namespace, k8s_kind, k8s_name, k8s_object_content"
			}
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select(cols).Where("id IN ?", chunk).Find(&removed).Error; err != nil {
				return err
			}
			if len(removed) == 0 {
				return nil
			}
			current := make([]string, 0, len(removed))
			for i := range removed {
				current = append(current, removed[i].ID)
			}
			if archive {
				// 历史表按对象 UID 唯一。重复观察到同一 UID 时保留最后一次确认的内容。
				if err := tx.Exec("DELETE FROM kb_cluster_sync_data_deleted WHERE id IN ?", current).Error; err != nil {
					return err
				}
				const copySQL = "INSERT INTO kb_cluster_sync_data_deleted (" + archiveSyncColumns + ", delete_time) SELECT " + archiveSyncColumns + ", ? FROM kb_cluster_sync_data WHERE id IN ?"
				if err := tx.Exec(copySQL, time.Now(), current).Error; err != nil {
					return err
				}
			}
			if err := tx.Where("id IN ?", current).Delete(&db.TableClusterSyncData{}).Error; err != nil {
				return err
			}
			return s.checkSync(ctx)
		})
		if err != nil {
			return fmt.Errorf("归档已删除资源失败: %w", err)
		}
		if clusterName == "" {
			continue
		}
		for i := range removed {
			r := &removed[i]
			ns := ""
			if r.K8sNamespace != nil {
				ns = *r.K8sNamespace
			}
			var content json.RawMessage
			if r.K8sObjectContent != nil {
				content = json.RawMessage(*r.K8sObjectContent)
			}
			McpBroadcastResourceChange("k8s://"+clusterName+"/"+ns+"/"+r.K8sKind+"/"+r.K8sName, "DELETED", content)
		}
	}
	return nil
}
