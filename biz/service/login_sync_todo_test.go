package service

// 同步待办端点单测（上游 v4.3.7.1 新增的三个 login 端点）：
//
//	· 静音截止时间计算：syncFailed 默认 1 天、degraded 默认 7 天（ConfigClusterSync）
//	· 幂等：重复静音**不叠加**（每次都按「当前时间 + 天数」重算）
//	· status 的 todoVisible = enabled && !muted && failingResourceCount > 0
//	· 未登录 ⇒ 403「此接口仅用于登录用户查看或修改其个人的信息」
//
// 测试不依赖外部数据库：sqlite 内存库（照抄仓内既有 sqlite 做法）。

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/model/login"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// newSyncTodoServices 起一套内存库服务集合（sqlite）。
func newSyncTodoServices(t *testing.T) *Services {
	t.Helper()
	dsn := fmt.Sprintf("file:synctodo_%d?mode=memory&cache=shared", time.Now().UnixNano())
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	models := []any{
		&db.TableUser{}, &db.TableSystemConfig{}, &db.TableClusterSyncTask{},
		&db.TableGroup{}, &db.TableRole{}, &db.TableGroupRole{}, &db.TableUserGroup{},
		&db.TableCluster{},
	}
	if err := d.AutoMigrate(models...); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	store := sysconf.New(d)
	s := &Services{
		DB:   d,
		Cfg:  &config.Config{DBDriver: "sqlite"},
		Conf: store,
		Keys: auth.NewKeyManager(store),
	}
	old := Current()
	SetGlobal(s)
	t.Cleanup(func() { SetGlobal(old) })
	return s
}

// syncTodoCtx 造一个登录用户的请求上下文。
func syncTodoCtx(userID string) context.Context {
	if userID == "" {
		return context.Background()
	}
	return auth.WithUser(context.Background(), &auth.User{ID: userID, Username: userID, Source: "dao"})
}

// syncTodoUser 造一个用户行。
func syncTodoUser(t *testing.T, s *Services, id string) {
	t.Helper()
	name := id
	if err := s.DB.Create(&db.TableUser{ID: id, Username: &name, Source: "dao", Status: "active"}).Error; err != nil {
		t.Fatalf("造用户 %s 失败: %v", id, err)
	}
}

// syncTodoEnvelope 解析 KuboardResponse 信封。
func syncTodoEnvelope(t *testing.T, c *app.RequestContext) map[string]any {
	t.Helper()
	body := c.Response.Body()
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("解析响应体失败: %v (body=%s)", err, string(body))
	}
	return m
}

// syncTodoData 取信封里的 data（对象或字符串）。
func syncTodoData(t *testing.T, c *app.RequestContext) any {
	t.Helper()
	env := syncTodoEnvelope(t, c)
	return env["data"]
}

// syncTodoDataMap 取信封里的 data 对象。
func syncTodoDataMap(t *testing.T, c *app.RequestContext) map[string]any {
	t.Helper()
	data, ok := syncTodoData(t, c).(map[string]any)
	if !ok {
		t.Fatalf("data 不是对象: %+v", syncTodoData(t, c))
	}
	return data
}

// syncTodoParseTime 解析响应里的静音截止时间（Kuboard 时间格式）。
func syncTodoParseTime(t *testing.T, raw string) time.Time {
	t.Helper()
	ts, err := time.ParseInLocation("2006-01-02T15:04:05.000Z07:00", raw, time.FixedZone("CST", 8*3600))
	if err != nil {
		t.Fatalf("解析时间 %q 失败: %v", raw, err)
	}
	return ts
}

// TestSyncTodoUnauthenticated 未登录 ⇒ 403 + 原版文案。
func TestSyncTodoUnauthenticated(t *testing.T) {
	s := newSyncTodoServices(t)
	ctx := syncTodoCtx("")

	c1 := app.NewContext(0)
	s.getSyncFailedTodoStatus(ctx, c1, &login.LoginControllerGetSyncFailedTodoStatusReq{})
	if c1.Response.StatusCode() != 403 {
		t.Fatalf("status 端点未登录状态码 = %d, want 403", c1.Response.StatusCode())
	}
	env1 := syncTodoEnvelope(t, c1)
	if env1["message"] != "此接口仅用于登录用户查看或修改其个人的信息" {
		t.Errorf("status 端点 message = %v", env1["message"])
	}

	c2 := app.NewContext(0)
	s.muteSyncFailedTodo(ctx, c2, &login.LoginControllerMuteSyncFailedTodoReq{})
	if c2.Response.StatusCode() != 403 {
		t.Fatalf("mute(failed) 未登录状态码 = %d, want 403", c2.Response.StatusCode())
	}
	if got := syncTodoEnvelope(t, c2)["message"]; got != "此接口仅用于登录用户查看或修改其个人的信息" {
		t.Errorf("mute(failed) message = %v", got)
	}

	c3 := app.NewContext(0)
	s.muteSyncDegradedTodo(ctx, c3, &login.LoginControllerMuteSyncDegradedTodoReq{})
	if c3.Response.StatusCode() != 403 {
		t.Fatalf("mute(degraded) 未登录状态码 = %d, want 403", c3.Response.StatusCode())
	}
	if got := syncTodoEnvelope(t, c3)["message"]; got != "此接口仅用于登录用户查看或修改其个人的信息" {
		t.Errorf("mute(degraded) message = %v", got)
	}
}

// TestSyncTodoMuteSyncFailedTodo 静音截止时间计算与幂等。
func TestSyncTodoMuteSyncFailedTodo(t *testing.T) {
	s := newSyncTodoServices(t)
	syncTodoUser(t, s, "u1")
	ctx := syncTodoCtx("u1")

	// 默认：ConfigClusterSync 缺失 ⇒ syncFailedTodoMuteDays 默认 1 天。
	before := time.Now()
	c1 := app.NewContext(0)
	s.muteSyncFailedTodo(ctx, c1, &login.LoginControllerMuteSyncFailedTodoReq{})
	if c1.Response.StatusCode() != 200 {
		t.Fatalf("状态码 = %d, want 200 (body=%s)", c1.Response.StatusCode(), string(c1.Response.Body()))
	}
	raw, ok := syncTodoData(t, c1).(string)
	if !ok {
		t.Fatalf("data 不是字符串: %+v", syncTodoData(t, c1))
	}
	got := syncTodoParseTime(t, raw)
	want := before.Add(24 * time.Hour)
	if d := got.Sub(want); d > 2*time.Minute || d < -2*time.Minute {
		t.Fatalf("静音截止 = %s, want ≈ %s", got, want)
	}

	// 幂等：再静音一次仍是「当前时间 + 1 天」，**不叠加**成 2 天。
	before2 := time.Now()
	c2 := app.NewContext(0)
	s.muteSyncFailedTodo(ctx, c2, &login.LoginControllerMuteSyncFailedTodoReq{})
	raw2, _ := syncTodoData(t, c2).(string)
	got2 := syncTodoParseTime(t, raw2)
	want2 := before2.Add(24 * time.Hour)
	if d := got2.Sub(want2); d > 2*time.Minute || d < -2*time.Minute {
		t.Fatalf("二次静音截止 = %s, want ≈ %s（幂等：不得叠加成 48h）", got2, want2)
	}

	// 落库：sync_failed_todo_muted_until 写进去了。
	var user db.TableUser
	if err := s.DB.Where("id = ?", "u1").First(&user).Error; err != nil {
		t.Fatalf("读用户失败: %v", err)
	}
	if user.SyncFailedTodoMutedUntil == nil {
		t.Fatal("sync_failed_todo_muted_until 未落库")
	}
	if d := user.SyncFailedTodoMutedUntil.Sub(got2); d > time.Minute || d < -time.Minute {
		t.Errorf("落库截止 = %s, want ≈ %s", user.SyncFailedTodoMutedUntil, got2)
	}
}

// TestSyncTodoMuteSyncFailedTodoConfiguredDays 配置了静音天数时按配置算。
func TestSyncTodoMuteSyncFailedTodoConfiguredDays(t *testing.T) {
	s := newSyncTodoServices(t)
	syncTodoUser(t, s, "u1")
	ctx := syncTodoCtx("u1")
	if err := s.Conf.Set("ConfigClusterSync", "cn.kuboard.systemconfig.config.ConfigClusterSync", "kuboard-server",
		map[string]any{"syncFailedTodoMuteDays": 3, "syncFailedTodoEnabled": true}); err != nil {
		t.Fatalf("写 ConfigClusterSync 失败: %v", err)
	}

	before := time.Now()
	c := app.NewContext(0)
	s.muteSyncFailedTodo(ctx, c, &login.LoginControllerMuteSyncFailedTodoReq{})
	if c.Response.StatusCode() != 200 {
		t.Fatalf("状态码 = %d, want 200", c.Response.StatusCode())
	}
	raw, _ := syncTodoData(t, c).(string)
	got := syncTodoParseTime(t, raw)
	want := before.Add(3 * 24 * time.Hour)
	if d := got.Sub(want); d > 2*time.Minute || d < -2*time.Minute {
		t.Fatalf("静音截止 = %s, want ≈ %s（配置 3 天）", got, want)
	}
}

// TestSyncTodoMuteSyncDegradedTodo 受限同步静音：默认 7 天。
func TestSyncTodoMuteSyncDegradedTodo(t *testing.T) {
	s := newSyncTodoServices(t)
	syncTodoUser(t, s, "u1")
	ctx := syncTodoCtx("u1")

	before := time.Now()
	c := app.NewContext(0)
	s.muteSyncDegradedTodo(ctx, c, &login.LoginControllerMuteSyncDegradedTodoReq{})
	if c.Response.StatusCode() != 200 {
		t.Fatalf("状态码 = %d, want 200", c.Response.StatusCode())
	}
	raw, _ := syncTodoData(t, c).(string)
	got := syncTodoParseTime(t, raw)
	want := before.Add(7 * 24 * time.Hour)
	if d := got.Sub(want); d > 2*time.Minute || d < -2*time.Minute {
		t.Fatalf("静音截止 = %s, want ≈ %s（默认 7 天）", got, want)
	}

	var user db.TableUser
	if err := s.DB.Where("id = ?", "u1").First(&user).Error; err != nil {
		t.Fatalf("读用户失败: %v", err)
	}
	if user.SyncDegradedTodoMutedUntil == nil {
		t.Fatal("sync_degraded_todo_muted_until 未落库")
	}
	if user.SyncFailedTodoMutedUntil != nil {
		t.Fatal("受限同步静音不得写 sync_failed_todo_muted_until（两列独立）")
	}
}

// TestSyncTodoStatusTodoVisible status 的 todoVisible 判定。
func TestSyncTodoStatusTodoVisible(t *testing.T) {
	s := newSyncTodoServices(t)
	syncTodoUser(t, s, "u1")
	// 给用户授「集群列表」权限（cluster 范围，scope_cluster=c1）。
	fixGrantScope(t, s.DB, "u1", "cluster", "c1", "",
		`{"rules":[{"apiGroup":"cluster.kuboard.cn","resource":"cluster","verbs":["list"]}]}`)
	ctx := syncTodoCtx("u1")

	// ① 没有失败任务 ⇒ count=0、todoVisible=false。
	c := app.NewContext(0)
	s.getSyncFailedTodoStatus(ctx, c, &login.LoginControllerGetSyncFailedTodoStatusReq{})
	if c.Response.StatusCode() != 200 {
		t.Fatalf("状态码 = %d, want 200", c.Response.StatusCode())
	}
	data := syncTodoDataMap(t, c)
	if data["enabled"] != true {
		t.Errorf("enabled = %v, want true", data["enabled"])
	}
	if data["muted"] != false {
		t.Errorf("muted = %v, want false", data["muted"])
	}
	if data["failingResourceCount"] != float64(0) {
		t.Errorf("failingResourceCount = %v, want 0", data["failingResourceCount"])
	}
	if data["todoVisible"] != false {
		t.Errorf("todoVisible = %v, want false", data["todoVisible"])
	}
	if _, ok := data["mutedUntil"]; ok {
		t.Error("mutedUntil 未静音时不应出现（Jackson NON_NULL）")
	}

	// ② 造一条「失败超过阈值」的同步任务 ⇒ count=1、todoVisible=true。
	ended := time.Now().Add(-10 * time.Minute)
	if err := s.DB.Create(&db.TableClusterSyncTask{
		ID: "t1", ClusterID: "c1", K8sAPIGroup: "apps", K8sAPIVersion: "v1",
		K8sKind: "Deployment", K8sResourceName: "deployments",
		FullSyncStatus: "failed", FullSyncEndTime: &ended,
	}).Error; err != nil {
		t.Fatalf("造同步任务失败: %v", err)
	}
	c2 := app.NewContext(0)
	s.getSyncFailedTodoStatus(ctx, c2, &login.LoginControllerGetSyncFailedTodoStatusReq{})
	data2 := syncTodoDataMap(t, c2)
	if data2["failingResourceCount"] != float64(1) {
		t.Fatalf("failingResourceCount = %v, want 1", data2["failingResourceCount"])
	}
	if data2["todoVisible"] != true {
		t.Fatalf("todoVisible = %v, want true", data2["todoVisible"])
	}

	// ③ 静音后 ⇒ muted=true、todoVisible=false、mutedUntil 出现。
	c3 := app.NewContext(0)
	s.muteSyncFailedTodo(ctx, c3, &login.LoginControllerMuteSyncFailedTodoReq{})
	c4 := app.NewContext(0)
	s.getSyncFailedTodoStatus(ctx, c4, &login.LoginControllerGetSyncFailedTodoStatusReq{})
	data4 := syncTodoDataMap(t, c4)
	if data4["muted"] != true {
		t.Fatalf("muted = %v, want true", data4["muted"])
	}
	if data4["todoVisible"] != false {
		t.Fatalf("静音后 todoVisible = %v, want false", data4["todoVisible"])
	}
	if _, ok := data4["mutedUntil"]; !ok {
		t.Error("静音后 mutedUntil 应出现")
	}
}

// TestSyncTodoStatusDisabledByConfig 配置关闭同步失败待办 ⇒ enabled=false、todoVisible=false。
func TestSyncTodoStatusDisabledByConfig(t *testing.T) {
	s := newSyncTodoServices(t)
	syncTodoUser(t, s, "u1")
	fixGrantScope(t, s.DB, "u1", "cluster", "c1", "",
		`{"rules":[{"apiGroup":"cluster.kuboard.cn","resource":"cluster","verbs":["list"]}]}`)
	if err := s.Conf.Set("ConfigClusterSync", "cn.kuboard.systemconfig.config.ConfigClusterSync", "kuboard-server",
		map[string]any{"syncFailedTodoEnabled": false}); err != nil {
		t.Fatalf("写 ConfigClusterSync 失败: %v", err)
	}
	ended := time.Now().Add(-10 * time.Minute)
	if err := s.DB.Create(&db.TableClusterSyncTask{
		ID: "t1", ClusterID: "c1", K8sAPIGroup: "apps", K8sAPIVersion: "v1",
		K8sKind: "Deployment", K8sResourceName: "deployments",
		FullSyncStatus: "failed", FullSyncEndTime: &ended,
	}).Error; err != nil {
		t.Fatalf("造同步任务失败: %v", err)
	}

	c := app.NewContext(0)
	s.getSyncFailedTodoStatus(syncTodoCtx("u1"), c, &login.LoginControllerGetSyncFailedTodoStatusReq{})
	data := syncTodoDataMap(t, c)
	if data["enabled"] != false {
		t.Errorf("enabled = %v, want false", data["enabled"])
	}
	if data["todoVisible"] != false {
		t.Errorf("todoVisible = %v, want false（enabled=false）", data["todoVisible"])
	}
	// 计数仍照常算（上游 enabled 只参与 todoVisible，不参与计数）。
	if data["failingResourceCount"] != float64(1) {
		t.Errorf("failingResourceCount = %v, want 1", data["failingResourceCount"])
	}
}

// TestSyncTodoStatusUserMissing 用户不存在 ⇒ mutedUntil 缺省、计数 0。
func TestSyncTodoStatusUserMissing(t *testing.T) {
	s := newSyncTodoServices(t)
	c := app.NewContext(0)
	s.getSyncFailedTodoStatus(syncTodoCtx("nobody"), c, &login.LoginControllerGetSyncFailedTodoStatusReq{})
	if c.Response.StatusCode() != 200 {
		t.Fatalf("状态码 = %d, want 200", c.Response.StatusCode())
	}
	data := syncTodoDataMap(t, c)
	if _, ok := data["mutedUntil"]; ok {
		t.Error("用户不存在时 mutedUntil 不应出现")
	}
	if data["failingResourceCount"] != float64(0) {
		t.Errorf("failingResourceCount = %v, want 0", data["failingResourceCount"])
	}
	if data["todoVisible"] != false {
		t.Errorf("todoVisible = %v, want false", data["todoVisible"])
	}
}
