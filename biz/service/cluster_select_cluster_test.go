package service

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	model_cluster "github.com/yi-nology/kubuddy-service/model/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// ---------------------------------------------------------------------------
// GET /api/cluster.kuboard.cn/v4/cluster-cache/select-cluster 的载荷形态。
//
// 上游真相源：
//   - cn/kuboard/cluster/cache/model/SelectClusterItem.java:9-30（字段声明序）
//   - cn/kuboard/cluster/cache/SelectorService.java:88-140（取值口径）
//     · importStatus = import_status 列（枚举，null ⇒ 字段不出现）
//     · healthStatus = cache_health_status，null ⇒ 取 unknown（枚举恒有值 ⇒ 字段必现）
//     · healthStatusReason = cache_health_status_reason（null ⇒ 不出现）
//     · healthStatusLastCheckTime = cache_health_status_last_check_time（null ⇒ 不出现）
//     · includeAllImportStatus=true ⇒ 连同「导入中 / 导入失败」的集群一起返回
// ---------------------------------------------------------------------------

// selectClusterItems 调一次 select-cluster，返回 data 数组与原始 JSON 文本。
func selectClusterItems(t *testing.T, s *Services, uri string, req *model_cluster.ClusterCacheControllerSelectClusterReq) ([]any, string) {
	t.Helper()
	c := app.NewContext(0)
	c.Request.SetMethod(http.MethodGet)
	c.Request.SetRequestURI(uri)
	s.selectCluster(context.Background(), c, req)
	raw := c.Response.Body()
	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("HTTP %d, body=%s", c.Response.StatusCode(), raw)
	}
	var env struct {
		Code int             `json:"code"`
		Data []any           `json:"data"`
		Raw  json.RawMessage `json:"-"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("响应体不是信封 JSON: %v (body=%s)", err, raw)
	}
	text := string(raw)
	// 取出 data 段文本（查键序要用原始文本）。
	start := strings.Index(text, "\"data\":")
	if start < 0 {
		t.Fatalf("响应里没有 data 段: %s", text)
	}
	return env.Data, text[start:]
}

// seedSelectCluster 造集群行。
func seedSelectCluster(t *testing.T, s *Services, id, name, importStatus, health string) {
	t.Helper()
	row := &db.TableCluster{
		ID:                id,
		Name:              name,
		ImportType:        "token",
		ImportSecretInfo:  "tok",
		APIServerURL:      "https://127.0.0.1:6443",
		ImportStatus:      strPtr(importStatus),
		CacheHealthStatus: strPtr(health),
		CacheK8sVersion:   strPtr(`{"gitVersion":"v1.29.0"}`),
	}
	if err := s.DB.Create(row).Error; err != nil {
		t.Fatalf("造集群行失败: %v", err)
	}
}

// seedSelectClusterWithHealth 造集群行并显式带上健康检查原因与检查时间。
func seedSelectClusterWithHealth(t *testing.T, s *Services, id, name, importStatus, health, reason string, lastCheck time.Time) {
	t.Helper()
	row := &db.TableCluster{
		ID:                             id,
		Name:                           name,
		ImportType:                     "token",
		ImportSecretInfo:               "tok",
		APIServerURL:                   "https://127.0.0.1:6443",
		ImportStatus:                   strPtr(importStatus),
		CacheHealthStatus:              strPtr(health),
		CacheHealthStatusReason:        strPtr(reason),
		CacheHealthStatusLastCheckTime: &lastCheck,
		CacheK8sVersion:                strPtr(`{"gitVersion":"v1.29.0"}`),
	}
	if err := s.DB.Create(row).Error; err != nil {
		t.Fatalf("造集群行失败: %v", err)
	}
}

// TestSelectClusterStatusFields 钉住 select-cluster 的状态字段取值与键序。
//
// 上游真相源：
//   - cn/kuboard/cluster/cache/SelectorService.java:129-137（逐字段赋值，无兜底）
//   - cn/kuboard/cluster/cache/model/SelectClusterItem.java:9-29（声明序 + 可空性）
//   - application.yaml:29（default-property-inclusion: NON_NULL）
//     ⇒ 值为 null 的字段**整个键不出现**
//
// 原版实例实测（2026-12-02，19080）：cache_health_status_reason 为 NULL 的行，
// 响应里没有 healthStatusReason 键；cache_health_status_last_check_time 非空的行
// 有该键 ⇒ 可空对象字段是「有值才出现」，不是「恒带」。
func TestSelectClusterStatusFields(t *testing.T) {
	s := newClusterSyncStatusServices(t)
	// #90：DB 读出的是正确瞬间（MySQL loc=Asia/Shanghai：DATETIME 00:00:00
	// 对应 00:00+08:00）。夹具按同一瞬间构造，格式化走响应时区换算。
	lastCheck := time.Date(2026, 12, 2, 0, 0, 0, 0, time.FixedZone("CST", 8*3600))
	seedSelectClusterWithHealth(t, s, "c1", "fake-cluster", "success", "ready", "ok", lastCheck)

	items, text := selectClusterItems(t, s,
		"/api/cluster.kuboard.cn/v4/cluster-cache/select-cluster",
		&model_cluster.ClusterCacheControllerSelectClusterReq{})
	if len(items) != 1 {
		t.Fatalf("items = %d, want 1", len(items))
	}
	item, _ := items[0].(map[string]any)
	for _, key := range []string{"importStatus", "healthStatus", "healthStatusReason", "healthStatusLastCheckTime"} {
		if _, ok := item[key]; !ok {
			t.Errorf("select-cluster 项缺 %s（列有值 ⇒ 键必现）: %v", key, item)
		}
	}
	if item["healthStatus"] != "ready" {
		t.Errorf("healthStatus = %v, want ready", item["healthStatus"])
	}
	if item["importStatus"] != "success" {
		t.Errorf("importStatus = %v, want success", item["importStatus"])
	}
	if item["healthStatusReason"] != "ok" {
		t.Errorf("healthStatusReason = %v, want ok", item["healthStatusReason"])
	}
	// 上游日期形态：yyyy-MM-dd'T'HH:mm:ss.SSSXXX + 时区 Asia/Shanghai（实测 +08:00）。
	//
	// 语义是「瞬间换算」：MySQL DATETIME 00:00:00 经 loc=Asia/Shanghai 读出为
	// 00:00:00+08:00 的瞬间，在默认响应时区 Asia/Shanghai 下渲染回
	// 00:00:00+08:00（#90：不再按字段重贴，server.timezone 非上海时也能正确换算）。
	got, _ := item["healthStatusLastCheckTime"].(string)
	if want := "2026-12-02T00:00:00.000+08:00"; got != want {
		t.Errorf("healthStatusLastCheckTime = %q, want %q（上游 Jackson 日期形态 + 墙钟保留）", got, want)
	}
	// 键序 = 上游声明序：id / name / version / timeZone / importStatus /
	// healthStatus / healthStatusReason / healthStatusLastCheckTime
	//
	// ⚠️ 后两个是可空对象字段 ⇒ 列值为 NULL 时**整个键不出现**
	// ⇒ 校验口径是「出现即有序」，不是「必须出现」。
	order := []string{"id", "name", "version", "timeZone",
		"importStatus", "healthStatus", "healthStatusReason",
		"healthStatusLastCheckTime"}
	prev := -1
	for _, key := range order {
		at := strings.Index(text, strconv.Quote(key))
		if at < 0 {
			// 可空键缺席是合法的；必现键缺席则是缺陷。
			if key == "healthStatusReason" || key == "healthStatusLastCheckTime" {
				continue
			}
			t.Fatalf("响应里缺键 %s: %s", key, text)
		}
		if at < prev {
			t.Errorf("键序不对：%s 出现在前一个键之前: %s", key, text)
		}
		prev = at
	}
}

// TestSelectClusterHealthStatusDefaultUnknown 钉住 healthStatus 的 null ⇒ unknown。
func TestSelectClusterHealthStatusDefaultUnknown(t *testing.T) {
	s := newClusterSyncStatusServices(t)
	row := &db.TableCluster{
		ID: "c1", Name: "no-health", ImportType: "token", ImportSecretInfo: "tok",
		APIServerURL: "https://127.0.0.1:6443", ImportStatus: strPtr("success"),
	}
	if err := s.DB.Create(row).Error; err != nil {
		t.Fatalf("造集群行失败: %v", err)
	}
	items, _ := selectClusterItems(t, s,
		"/api/cluster.kuboard.cn/v4/cluster-cache/select-cluster",
		&model_cluster.ClusterCacheControllerSelectClusterReq{})
	if len(items) != 1 {
		t.Fatalf("items = %d, want 1", len(items))
	}
	item, _ := items[0].(map[string]any)
	if item["healthStatus"] != "unknown" {
		t.Errorf("healthStatus = %v, want unknown（上游 cache_health_status 为 null ⇒ unknown）", item["healthStatus"])
	}
}

// TestSelectClusterIncludeAllImportStatus 钉住 includeAllImportStatus 的过滤语义。
func TestSelectClusterIncludeAllImportStatus(t *testing.T) {
	s := newClusterSyncStatusServices(t)
	seedSelectCluster(t, s, "c1", "ok-cluster", "success", "ready")
	seedSelectCluster(t, s, "c2", "importing-cluster", "importing", "unknown")

	items, _ := selectClusterItems(t, s,
		"/api/cluster.kuboard.cn/v4/cluster-cache/select-cluster",
		&model_cluster.ClusterCacheControllerSelectClusterReq{})
	if len(items) != 1 {
		t.Fatalf("默认（includeAllImportStatus=false）items = %d, want 1（只返回 import_status=success）", len(items))
	}

	items2, _ := selectClusterItems(t, s,
		"/api/cluster.kuboard.cn/v4/cluster-cache/select-cluster?includeAllImportStatus=true",
		&model_cluster.ClusterCacheControllerSelectClusterReq{IncludeAllImportStatus: true})
	if len(items2) != 2 {
		t.Fatalf("includeAllImportStatus=true ⇒ items = %d, want 2", len(items2))
	}
}

// TestSelectClusterNullableFieldsAbsent 钉住上游可空对象字段的 NON_NULL 语义：
// cache_health_status_reason / cache_health_status_last_check_time 为 NULL 时
// select-cluster 项里**不出现**这两个键（实测 2026-12-02）。
func TestSelectClusterNullableFieldsAbsent(t *testing.T) {
	s := newClusterSyncStatusServices(t)
	seedSelectCluster(t, s, "c1", "fake-cluster", "success", "ready")

	items, _ := selectClusterItems(t, s,
		"/api/cluster.kuboard.cn/v4/cluster-cache/select-cluster",
		&model_cluster.ClusterCacheControllerSelectClusterReq{})
	if len(items) != 1 {
		t.Fatalf("items = %d, want 1", len(items))
	}
	item, _ := items[0].(map[string]any)
	// 枚举字段恒在（健康状态 null ⇒ unknown；导入状态有值）。
	if item["healthStatus"] != "ready" {
		t.Errorf("healthStatus = %v, want ready（枚举字段恒在）", item["healthStatus"])
	}
	if item["importStatus"] != "success" {
		t.Errorf("importStatus = %v, want success（枚举字段恒在）", item["importStatus"])
	}
	for _, key := range []string{"healthStatusReason", "healthStatusLastCheckTime"} {
		if _, ok := item[key]; ok {
			t.Errorf("select-cluster 项不该有 %s（上游可空字段 null ⇒ NON_NULL 丢弃）: %v", key, item)
		}
	}
}
