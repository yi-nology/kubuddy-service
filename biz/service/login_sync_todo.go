package service

// 同步待办（同步失败 / 受限同步）的服务层实现。
//
// 上游出处（cn.kuboard.login）：
//
//	LoginController.java:195-221              三个端点（薄封装：取 userId ⇒ 调 LoginServiceTodo）
//	LoginController.java:223-232              getUserId（未登录 ⇒ 403 + 原版文案）
//	LoginServiceTodo.java:273-295            getSyncFailedTodoStatus
//	LoginServiceTodo.java:297-314            muteSyncFailedTodo
//	LoginServiceTodo.java:360-377            muteSyncDegradedTodo
//	LoginServiceTodo.java:198-219            visibleFailedTasks（可见的失败资源）
//	LoginServiceTodo.java:221-244            listFailedTasks
//	LoginServiceTodo.java:250-266            failedReferenceTime
//	LoginServiceTodo.java:268-271            syncFailedThresholdMillis
//	LoginServiceTodo.java:315-340            authorizedClusterIds
//	LoginServiceTodo.java:342-350            hasWildcardClusterMenu
//	login/model/KuboardSyncFailedTodoStatus.java  响应字段（enabled/mutedUntil/muted/failingResourceCount/todoVisible）
//
// 静音天数来自 **ConfigClusterSync**（不是 ConfigLogin）——
// cn.kuboard.systemconfig.config.ConfigClusterSync:66-70：
//
//	degradeTodoEnabled（null ⇒ true）、degradeTodoMuteDays（<=0 ⇒ 7）
//	syncFailedTodoEnabled（null ⇒ true）、syncFailedTodoMuteDays（<=0 ⇒ 1）
//
// ⚠️ 复刻端的 pkg/sysconf **没有** ConfigClusterSync 的 Load* 包装（该配置类只在
// pkg/sysconf/config_system.go 的规范化清单里登记了默认值），因此这里直接走
// Store.Get("ConfigClusterSync")——与上游 SystemConfig.getSystemConfig 按
// target_type 读的是同一行（复刻 sysconf 的行名就是 "ConfigClusterSync"）。
// 行不存在 ⇒ (false, nil) ⇒ 对齐上游 "config == null" 分支（全部走默认值）。

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/model/login"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// init 注册同步待办的三个端点（上游 v4.3.7.1 新增）。
func init() {
	Register("LoginController.getSyncFailedTodoStatus", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().getSyncFailedTodoStatus(ctx, c, req)
	})
	Register("LoginController.muteSyncFailedTodo", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().muteSyncFailedTodo(ctx, c, req)
	})
	Register("LoginController.muteSyncDegradedTodo", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().muteSyncDegradedTodo(ctx, c, req)
	})
}

// syncTodoClusterSyncConfig 是 ConfigClusterSync 中本文件关心的字段子集
// （上游 cn.kuboard.systemconfig.config.ConfigClusterSync）。
type syncTodoClusterSyncConfig struct {
	SyncFailedTodoEnabled                                     *bool `json:"syncFailedTodoEnabled"`
	SyncFailedTodoMuteDays                                    int   `json:"syncFailedTodoMuteDays"`
	DegradeTodoEnabled                                        *bool `json:"degradeTodoEnabled"`
	DegradeTodoMuteDays                                       int   `json:"degradeTodoMuteDays"`
	IsyncRestartFullSyncForFailedIncrementalSyncTaskInMinutes int   `json:"isyncRestartFullSyncForFailedIncrementalSyncTaskInMinutes"`
}

// syncFailedTodoEnabled 对齐原 isSyncFailedTodoEnabled（ConfigClusterSync.java:182-184）：
// 字段为 null（未配置）⇒ 视为开启。
func (c *syncTodoClusterSyncConfig) syncFailedTodoEnabled() bool {
	if c == nil || c.SyncFailedTodoEnabled == nil {
		return true
	}
	return *c.SyncFailedTodoEnabled
}

// syncFailedTodoMuteDays 对齐原 getSyncFailedTodoMuteDays（ConfigClusterSync.java:186-188）：
// 配置缺失 ⇒ 1；<=0 ⇒ 1。
func (c *syncTodoClusterSyncConfig) syncFailedTodoMuteDays() int {
	if c == nil || c.SyncFailedTodoMuteDays <= 0 {
		return 1
	}
	return c.SyncFailedTodoMuteDays
}

// degradeTodoMuteDays 对齐原 getDegradeTodoMuteDays（ConfigClusterSync.java:178-180）：
// 配置缺失 ⇒ 7；<=0 ⇒ 7。
func (c *syncTodoClusterSyncConfig) degradeTodoMuteDays() int {
	if c == nil || c.DegradeTodoMuteDays <= 0 {
		return 7
	}
	return c.DegradeTodoMuteDays
}

// syncFailedThresholdMillis 对齐原 syncFailedThresholdMillis
// （LoginServiceTodo.java:268-271）：isyncRestartFullSyncForFailedIncrementalSyncTaskInMinutes
// > 0 ⇒ 分钟数×60000；否则固定 120000（2 分钟）。
func (c *syncTodoClusterSyncConfig) syncFailedThresholdMillis() int64 {
	if c == nil {
		return 120000
	}
	minutes := c.IsyncRestartFullSyncForFailedIncrementalSyncTaskInMinutes
	if minutes > 0 {
		return int64(minutes) * 60000
	}
	return 120000
}

// loadSyncTodoClusterSyncConfig 读 ConfigClusterSync；行不存在 ⇒ (nil, nil)。
func (s *Services) loadSyncTodoClusterSyncConfig() (*syncTodoClusterSyncConfig, error) {
	var cfg syncTodoClusterSyncConfig
	ok, err := s.Conf.Get("ConfigClusterSync", &cfg)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	return &cfg, nil
}

// syncTodoUnauthenticated 渲染上游 LoginController.getUserId() 的未登录分支
// （LoginController.java:186-196）：403 +「此接口仅用于登录用户查看或修改其个人的信息」。
func syncTodoUnauthenticated(c *app.RequestContext) {
	response.Fail(c, http.StatusForbidden, "此接口仅用于登录用户查看或修改其个人的信息")
}

// getSyncFailedTodoStatus 实现 GET /api/login.kuboard.cn/v4/login-sync-failed/status。
//
// 对齐原 LoginServiceTodo.getSyncFailedTodoStatus（:273-295）：
//
//	enabled = config == null || config.isSyncFailedTodoEnabled()
//	mutedUntil = 当前用户的 sync_failed_todo_muted_until（用户不存在 ⇒ null）
//	muted = mutedUntil != null && mutedUntil > now
//	failingResourceCount = 可见的失败资源数（authorizedClusterIds ∩ 失败任务 ∩ 非受限 ∩ 超过阈值）
//	todoVisible = enabled && !muted && count > 0
func (s *Services) getSyncFailedTodoStatus(ctx context.Context, c *app.RequestContext, req any) {
	if _, ok := req.(*login.LoginControllerGetSyncFailedTodoStatusReq); !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	u := auth.FromContext(ctx)
	if u == nil {
		syncTodoUnauthenticated(c)
		return
	}

	cfg, err := s.loadSyncTodoClusterSyncConfig()
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "读取系统配置失败")
		return
	}
	enabled := cfg.syncFailedTodoEnabled()

	// 上游：userUid == null 或用户不存在 ⇒ userEntity == null ⇒ mutedUntil 为 null，
	// 且 visibleFailedTasks 直接返回空列表（:199-201）。
	var current db.TableUser
	userExists := true
	if err := s.DB.Where("id = ?", u.ID).First(&current).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			response.Fail(c, http.StatusInternalServerError, "查询用户失败")
			return
		}
		userExists = false
	}

	var mutedUntil *time.Time
	if userExists {
		mutedUntil = current.SyncFailedTodoMutedUntil
	}
	muted := mutedUntil != nil && mutedUntil.After(time.Now())

	count := 0
	if userExists {
		authorized, err := s.syncTodoAuthorizedClusterIDs(u.ID, u.Source)
		if err != nil {
			// 上游把这一段包在 try/catch 里（:287-291）⇒ 计数失败按 0 处理，不影响其余字段。
			authorized = nil
		}
		visible, err := s.syncTodoVisibleFailedTasks(&current, cfg, authorized)
		if err != nil {
			visible = nil
		}
		count = len(visible)
	}

	// 字段顺序对齐上游 KuboardSyncFailedTodoStatus 的声明序；
	// mutedUntil 为 null 时按 Jackson NON_NULL 省略该 key（orderedmap.Put 跳过 nil）。
	data := orderedmap.New().Put("enabled", enabled)
	if mutedUntil != nil {
		data.Put("mutedUntil", response.FormatTime(*mutedUntil))
	}
	data.Put("muted", muted).
		Put("failingResourceCount", count).
		Put("todoVisible", enabled && !muted && count > 0)
	response.OK(c, data)
}

// muteSyncFailedTodo 实现 POST /api/login.kuboard.cn/v4/login-sync-failed/mute。
//
// 对齐原 LoginServiceTodo.muteSyncFailedTodo（:297-314）：
//
//	mutedUntil = now + syncFailedTodoMuteDays 天（默认 1 天）
//	用户不存在 ⇒ 只返回截止时间，不落库
//	落库带乐观锁（UserEntity.resourceVersion 是 @Version）
func (s *Services) muteSyncFailedTodo(ctx context.Context, c *app.RequestContext, req any) {
	if _, ok := req.(*login.LoginControllerMuteSyncFailedTodoReq); !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	u := auth.FromContext(ctx)
	if u == nil {
		syncTodoUnauthenticated(c)
		return
	}
	cfg, err := s.loadSyncTodoClusterSyncConfig()
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "读取系统配置失败")
		return
	}
	mutedUntil := time.Now().Add(time.Duration(cfg.syncFailedTodoMuteDays()) * 24 * time.Hour)
	s.muteSyncTodoUntil(c, u, "sync_failed_todo_muted_until", mutedUntil)
}

// muteSyncDegradedTodo 实现 POST /api/login.kuboard.cn/v4/login-sync-degraded/mute。
//
// 对齐原 LoginServiceTodo.muteSyncDegradedTodo（:360-377）：
// mutedUntil = now + degradeTodoMuteDays 天（默认 7 天）。
func (s *Services) muteSyncDegradedTodo(ctx context.Context, c *app.RequestContext, req any) {
	if _, ok := req.(*login.LoginControllerMuteSyncDegradedTodoReq); !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	u := auth.FromContext(ctx)
	if u == nil {
		syncTodoUnauthenticated(c)
		return
	}
	cfg, err := s.loadSyncTodoClusterSyncConfig()
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "读取系统配置失败")
		return
	}
	mutedUntil := time.Now().Add(time.Duration(cfg.degradeTodoMuteDays()) * 24 * time.Hour)
	s.muteSyncTodoUntil(c, u, "sync_degraded_todo_muted_until", mutedUntil)
}

// muteSyncTodoUntil 落库静音截止时间并回写响应。
//
// 写库形态对齐仓内既有的 muteBackupReminder（biz/service/login_extra.go:637-652）：
// 带上 resource_version 乐观锁（上游 UserEntity.resourceVersion 带 @Version），
// 命中 0 行 ⇒ 原版 KbDataAccessUtil.updateById 的 500 文案。
func (s *Services) muteSyncTodoUntil(c *app.RequestContext, u *auth.User, column string, mutedUntil time.Time) {
	var current db.TableUser
	if err := s.DB.Where("id = ?", u.ID).First(&current).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// 原版：用户不存在时直接返回静音时间，不落库（LoginServiceTodo.java:302-304）。
			response.OK(c, response.FormatTime(mutedUntil))
			return
		}
		response.Fail(c, http.StatusInternalServerError, "查询用户失败")
		return
	}
	res := s.DB.Model(&db.TableUser{}).
		Where("id = ? AND resource_version = ?", u.ID, current.ResourceVer).
		Updates(map[string]any{
			column:             mutedUntil,
			"update_time":      time.Now(),
			"resource_version": current.ResourceVer + 1,
		})
	if res.Error != nil {
		response.Fail(c, http.StatusInternalServerError, "静音同步待办失败")
		return
	}
	if res.RowsAffected == 0 {
		response.Fail(c, http.StatusInternalServerError, authMsgUpdateConflict)
		return
	}
	response.OK(c, response.FormatTime(mutedUntil))
}

// syncTodoAuthorizedClusterIDs 对齐原 authorizedClusterIds（LoginServiceTodo.java:315-340）。
//
//	· scopes = getAuthorizedClusterIdNamespace("cluster.kuboard.cn","cluster",false,list)
//	  —— cluster 范围下命中 "cluster.kuboard.cn->cluster" / "cluster.kuboard.cn->*" / "*->*" 三键，
//	    取带 list 动词的 clusterId（上游 :421-426 的 "*" 收敛也在此体现）。
//	· scopes 含 "*" ⇒ 全量。
//	· scopes 为空但有「集群」菜单（evaluateK8sMenu）⇒ 全量（上游 :330-332）。
//	· 其余 ⇒ 非空白的 scopes。
func (s *Services) syncTodoAuthorizedClusterIDs(userID, source string) (map[string]bool, error) {
	rules, err := s.buildAccessRules(userID, source)
	if err != nil {
		return nil, err
	}
	ev := newMenuAuthority(rules)
	scopes := map[string]bool{}
	for _, key := range []string{"cluster.kuboard.cn->cluster", "cluster.kuboard.cn->*", "*->*"} {
		for clusterID, verbs := range ev.clusterAuth[key] {
			if verbs["list"] {
				scopes[clusterID] = true
			}
		}
	}
	if scopes["*"] {
		return map[string]bool{"*": true}, nil
	}
	if len(scopes) == 0 {
		if ev.evaluateK8sMenu("cluster", "cluster.kuboard.cn", "cluster", "list") {
			return map[string]bool{"*": true}, nil
		}
		return map[string]bool{}, nil
	}
	out := map[string]bool{}
	for id := range scopes {
		if strings.TrimSpace(id) != "" {
			out[id] = true
		}
	}
	return out, nil
}

// syncTodoTaskRow 是 kb_cluster_sync_task 的读模型（只取失败判定需要的列）。
type syncTodoTaskRow struct {
	ID                       string     `gorm:"column:id"`
	ClusterID                string     `gorm:"column:cluster_id"`
	K8sAPIGroup              string     `gorm:"column:k8s_api_group"`
	K8sAPIVersion            string     `gorm:"column:k8s_api_version"`
	K8sResourceName          string     `gorm:"column:k8s_resource_name"`
	FullSyncStatus           string     `gorm:"column:full_sync_status"`
	FullSyncStartTime        *time.Time `gorm:"column:full_sync_start_time"`
	FullSyncEndTime          *time.Time `gorm:"column:full_sync_end_time"`
	IncrementalSyncStatus    *string    `gorm:"column:incremental_sync_status"`
	IncrementalSyncStartTime *time.Time `gorm:"column:incremental_sync_start_time"`
	IncrementalSyncEndTime   *time.Time `gorm:"column:incremental_sync_end_time"`
	SyncDegraded             *int       `gorm:"column:sync_degraded"`
}

// 失败判定需要的列（含上游 v4.3.5.0 才加的 sync_degraded）。
var syncTodoTaskColumns = []string{
	"id", "cluster_id", "k8s_api_group", "k8s_api_version", "k8s_resource_name",
	"full_sync_status", "full_sync_start_time", "full_sync_end_time",
	"incremental_sync_status", "incremental_sync_start_time", "incremental_sync_end_time",
	"sync_degraded",
}

// syncTodoTaskColumnsNoDegraded 是旧库（没有 sync_degraded 列）的降级列集。
var syncTodoTaskColumnsNoDegraded = []string{
	"id", "cluster_id", "k8s_api_group", "k8s_api_version", "k8s_resource_name",
	"full_sync_status", "full_sync_start_time", "full_sync_end_time",
	"incremental_sync_status", "incremental_sync_start_time", "incremental_sync_end_time",
}

// syncTodoHasDegradedColumn 探测 kb_cluster_sync_task 有没有 sync_degraded 列
// （上游 v4.3.5.0 的 kb_cluster_sync_task_degraded.sql 才加）。
//
// 用 Migrator 的列清单探（各方言都支持，且**不产生 ERROR 日志**）；
// 探不准时由 syncTodoFailedTaskRows 的查询失败兜底。
func (s *Services) syncTodoHasDegradedColumn() bool {
	return s.DB.Migrator().HasColumn(&db.TableClusterSyncTask{}, "sync_degraded")
}

// syncTodoFailedTaskRows 对齐原 listFailedTasks（LoginServiceTodo.java:221-244）：
//
//	(full_sync_status = 'failed' OR incremental_sync_status = 'failed')
//	AND k8s_api_version <> 'apiSyncTaskManger'
//	AND k8s_resource_name IS NOT NULL AND k8s_resource_name <> ''
//
// ⚠️ 复刻端的 kb_cluster_sync_task **没有** sync_degraded 列 ⇒ 查询时去掉该列，
// 此时「受限同步」标记一律按「非受限」处理（退化语义，不阻断端点）；
// 列存在时（上游 v4.3.5.0 之后的库）则照上游排除受限同步的任务。
func (s *Services) syncTodoFailedTaskRows() ([]syncTodoTaskRow, error) {
	build := func(cols []string) *gorm.DB {
		return s.DB.Table("kb_cluster_sync_task").
			Where("(full_sync_status = ? OR incremental_sync_status = ?)", "failed", "failed").
			Where("k8s_api_version <> ?", "apiSyncTaskManger").
			Where("k8s_resource_name IS NOT NULL AND k8s_resource_name <> ''").
			Select(cols)
	}
	withDegraded := s.syncTodoHasDegradedColumn()
	cols := syncTodoTaskColumnsNoDegraded
	if withDegraded {
		cols = syncTodoTaskColumns
	}
	var rows []syncTodoTaskRow
	if err := build(cols).Scan(&rows).Error; err == nil {
		return rows, nil
	}
	// 探测与实际不一致（列在探测后被删 / 方言差异）⇒ 换另一组列重试。
	alt := syncTodoTaskColumnsNoDegraded
	if withDegraded {
		alt = syncTodoTaskColumns
	}
	rows = nil
	if err := build(alt).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// syncTodoVisibleFailedTasks 对齐原 visibleFailedTasks（LoginServiceTodo.java:198-219）。
//
//	· 用户为空 / 无授权集群 ⇒ 空
//	· 授权：scopes 含 "*" 或含该任务的 cluster_id
//	· 排除受限同步（sync_degraded != 0）
//	· 失败时间超过阈值（默认 2 分钟）
func (s *Services) syncTodoVisibleFailedTasks(user *db.TableUser, cfg *syncTodoClusterSyncConfig, authorized map[string]bool) ([]syncTodoTaskRow, error) {
	if user == nil || len(authorized) == 0 {
		return nil, nil
	}
	rows, err := s.syncTodoFailedTaskRows()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	threshold := cfg.syncFailedThresholdMillis()
	out := make([]syncTodoTaskRow, 0, len(rows))
	for i := range rows {
		row := &rows[i]
		if !authorized["*"] && !authorized[row.ClusterID] {
			continue
		}
		if row.SyncDegraded != nil && *row.SyncDegraded != 0 {
			continue
		}
		failedAt := syncTodoFailedReferenceTime(row)
		if failedAt == nil {
			continue
		}
		if now.Sub(*failedAt).Milliseconds() <= threshold {
			continue
		}
		out = append(out, *row)
	}
	return out, nil
}

// syncTodoFailedReferenceTime 对齐原 failedReferenceTime（LoginServiceTodo.java:250-266）。
//
//	· 增量失败 ⇒ incremental_sync_end_time（空则 incremental_sync_start_time）
//	· 否则 ⇒ full_sync_end_time（空或早于 2000-01-01 ⇒ full_sync_start_time）
//	· 最终时间早于 2000-01-01（946684800000 毫秒哨兵）⇒ nil（视为「没有失败时间」）
func syncTodoFailedReferenceTime(row *syncTodoTaskRow) *time.Time {
	const sentinelMillis = int64(946684800000)
	var candidate *time.Time
	incrementalFailed := row.IncrementalSyncStatus != nil && *row.IncrementalSyncStatus == "failed"
	if incrementalFailed {
		candidate = row.IncrementalSyncEndTime
		if candidate == nil {
			candidate = row.IncrementalSyncStartTime
		}
	} else {
		candidate = row.FullSyncEndTime
		if candidate == nil || candidate.UnixMilli() < sentinelMillis {
			candidate = row.FullSyncStartTime
		}
	}
	if candidate != nil && candidate.UnixMilli() >= sentinelMillis {
		return candidate
	}
	return nil
}
