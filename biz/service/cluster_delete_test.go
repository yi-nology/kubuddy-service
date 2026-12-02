package service

// ISSUE-054 缺陷 2 单测：删除集群必须是**物理删除**。
//
// 原版依据：ClusterService.deleteClusterById（ClusterService.java:333-357）
// 最后一步 clusterMapper.deleteById(uid) 是物理 DELETE —— ClusterEntity 上
// 没有 @TableLogic，deleted 只是普通列。复刻侧 TableCluster.Deleted 带
// gorm:"softDelete"，普通 Delete 会被 GORM 改写成 UPDATE deleted=1；
// 而 kb_cluster.name 上有唯一键 ⇒ 已删行仍占名字 ⇒ 同名再导入撞唯一键 500
// （原版同名再导入 200 新 uid）。
//
// 本文件钉四件事：
//  1. 删除后 kb_cluster 行**物理消失**（Unscoped 也查不到，不是 deleted=1）；
//  2. 同名再落库（导入的 Create 步骤）成功 —— 唯一键被释放；
//  3. 既有依赖清理语义不变（同步日志 / 同步任务 / 缓存数据 / 集群作用域角色绑定）；
//  4. 集群不存在 ⇒ **200 + data=0**（原版 v4.3.7.1 有 null 守卫，见下）。

// ⚠️ 2026-12-02 订正第 4 条：此前钉的是「集群不存在 ⇒ 500 白标 NPE」。
// 上游 v4.3.7.1 的 deleteClusterById（cn/kuboard/cluster/ClusterService.java:482-506）
// 在 evict 名字缓存前有 null 守卫：
//
//	ClusterEntity clusterEntity = (ClusterEntity)this.clusterMapper.selectById(uid);
//	if (clusterEntity != null) {
//	    this.clusterNameCache.evictClusterName2IdCache(clusterEntity.getName());
//	}
//	this.clusterNameCache.evictClusterId2NameCache(uid);
//	Integer deleted = this.clusterMapper.deleteById(uid);
//
// ⇒ 集群不存在 ⇒ 跳过驱逐 ⇒ deleteById 影响 0 行 ⇒ **200，信封 data=0**
// （实测原版 DELETE ?uid=nonexistent-uid → HTTP 200 / data=0）。

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/model/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// clusterDeleteDBSeq 给每个用例一份独立的内存库。
var clusterDeleteDBSeq atomic.Int64

// newClusterDeleteServices 起内存库并建 deleteClusterById 触及的全部表。
func newClusterDeleteServices(t *testing.T) *Services {
	t.Helper()
	dsn := fmt.Sprintf("file:clusterdel_%d?mode=memory&cache=shared", clusterDeleteDBSeq.Add(1))
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	if err := d.AutoMigrate(
		&db.TableCluster{}, &db.TableClusterSyncTask{}, &db.TableClusterSyncTaskLog{},
		&db.TableClusterSyncData{}, &db.TableGroupRole{},
	); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	return &Services{DB: d, Cfg: &config.Config{}}
}

// newClusterDeleteCtx 造可直接喂给 handler 的 Hertz 上下文。
func newClusterDeleteCtx() *app.RequestContext {
	c := app.NewContext(0)
	c.Request.SetMethod("DELETE")
	c.Request.SetRequestURI("/api/cluster.kuboard.cn/v4/cluster")
	return c
}

// seedClusterWithDeps 造一行集群 + 它的四类依赖数据（同步任务/日志/缓存数据/角色绑定）。
func seedClusterWithDeps(t *testing.T, s *Services, uid, name string) {
	t.Helper()
	if err := s.DB.Create(&db.TableCluster{
		ID:               uid,
		Name:             name,
		ImportType:       "token",
		ImportSecretInfo: "tok",
		APIServerURL:     "https://10.0.0.1:6443",
	}).Error; err != nil {
		t.Fatalf("造集群行失败: %v", err)
	}
	if err := s.DB.Create(&db.TableClusterSyncTask{
		ID: uid + "-task", ClusterID: uid,
		K8sAPIGroup: "apps", K8sAPIVersion: "v1", K8sKind: "Deployment",
		K8sResourceName: "d1", FullSyncStatus: "success",
	}).Error; err != nil {
		t.Fatalf("造同步任务失败: %v", err)
	}
	if err := s.DB.Create(&db.TableClusterSyncTaskLog{
		ID: uid + "-log", ClusterSyncTaskID: uid + "-task", SyncType: "FULL_SYNC",
	}).Error; err != nil {
		t.Fatalf("造同步日志失败: %v", err)
	}
	if err := s.DB.Create(&db.TableClusterSyncData{
		ID: uid + "-data", ClusterID: uid, ClusterSyncTaskID: uid + "-task",
		K8sUID: "k8s-uid-1", K8sAPIGroup: "apps", K8sAPIVersion: "v1",
		K8sKind: "Deployment", K8sResourceName: "d1",
		ClusterIDAndK8sNamespace: uid + "|default", K8sName: "d1",
	}).Error; err != nil {
		t.Fatalf("造缓存数据失败: %v", err)
	}
	if err := s.DB.Create(&db.TableGroupRole{
		ID: uid + "-gr", KBGroupID: "g1", KBRoleID: "r1", ScopeCluster: uid,
	}).Error; err != nil {
		t.Fatalf("造角色绑定失败: %v", err)
	}
}

// countRows 数一张表的全部行（含软删行）。
func countRows(t *testing.T, s *Services, table string) int64 {
	t.Helper()
	var n int64
	if err := s.DB.Table(table).Count(&n).Error; err != nil {
		t.Fatalf("count %s 失败: %v", table, err)
	}
	return n
}

// TestDeleteClusterPhysicallyRemovesRow 钉住物理删除 + 同名可再导入 + 依赖清理不变。
func TestDeleteClusterPhysicallyRemovesRow(t *testing.T) {
	s := newClusterDeleteServices(t)
	const uid = "w054-uid"
	seedClusterWithDeps(t, s, uid, "k3s-rpi5")

	c := newClusterDeleteCtx()
	s.deleteClusterById(context.Background(), c, &cluster.ClusterControllerDeleteClusterByIdReq{UID: uid})

	if got := c.Response.StatusCode(); got != 200 {
		t.Fatalf("DELETE 状态码 = %d, want 200 (body=%s)", got, c.Response.Body())
	}

	// 1) 物理删除：整表无行 ⇒ 既不是「行还在 deleted=0」，也不是「行还在 deleted=1」。
	if n := countRows(t, s, "kb_cluster"); n != 0 {
		t.Fatalf("kb_cluster 剩余 %d 行, want 0（必须物理删除，而非软删 deleted=1）", n)
	}
	var alive int64
	if err := s.DB.Unscoped().Model(&db.TableCluster{}).Where("id = ?", uid).Count(&alive).Error; err != nil {
		t.Fatalf("Unscoped 查询失败: %v", err)
	}
	if alive != 0 {
		t.Fatalf("Unscoped 仍查到 %d 行, want 0（行必须真正消失）", alive)
	}

	// 2) 核心回归：同名再落库（模拟同名集群再导入的 Create 步骤）必须成功。
	if err := s.DB.Create(&db.TableCluster{
		ID: "w054-uid-2", Name: "k3s-rpi5",
		ImportType: "token", ImportSecretInfo: "tok2",
		APIServerURL: "https://10.0.0.2:6443",
	}).Error; err != nil {
		t.Fatalf("同名再导入落库失败（唯一键未释放，修复前形态）: %v", err)
	}

	// 3) 依赖清理语义保持不变。
	if n := countRows(t, s, "kb_cluster_sync_task"); n != 0 {
		t.Fatalf("同步任务剩余 %d 行, want 0", n)
	}
	if n := countRows(t, s, "kb_cluster_sync_task_log"); n != 0 {
		t.Fatalf("同步日志剩余 %d 行, want 0", n)
	}
	if n := countRows(t, s, "kb_cluster_sync_data"); n != 0 {
		t.Fatalf("缓存数据剩余 %d 行, want 0", n)
	}
	// 角色绑定的清理是**软删**（既有语义，本修复不动它）：按模型口径数
	// 「仍活跃的绑定」必须为 0（GORM 自动带 deleted=0），行本身可留 deleted=1。
	var aliveBindings int64
	if err := s.DB.Model(&db.TableGroupRole{}).Where("scope_cluster = ?", uid).Count(&aliveBindings).Error; err != nil {
		t.Fatalf("统计活跃角色绑定失败: %v", err)
	}
	if aliveBindings != 0 {
		t.Fatalf("集群作用域活跃角色绑定剩余 %d 行, want 0", aliveBindings)
	}
}

// TestDeleteClusterMissingRowReturns200WithZero 钉住 v4.3.7.1 的语义：
// 集群不存在 ⇒ 原版 null 守卫（ClusterService.java:500-503）⇒ 不报错 ⇒
// 200 + 信封 data=0（deleteById 影响 0 行）。
func TestDeleteClusterMissingRowReturns200WithZero(t *testing.T) {
	s := newClusterDeleteServices(t)

	c := newClusterDeleteCtx()
	s.deleteClusterById(context.Background(), c, &cluster.ClusterControllerDeleteClusterByIdReq{UID: "no-such-cluster"})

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
	if env.Data != 0 {
		t.Fatalf("信封 data = %d, want 0（集群不存在 ⇒ 删除影响 0 行）", env.Data)
	}
}
