package service

// 集群非敏感配置更新端点单测（上游 v4.3.7.1 新增的
// PUT /api/cluster.kuboard.cn/v4/cluster/{uid}/config）。
//
// 覆盖上游 cn.kuboard.cluster.ClusterService#updateClusterConfig 的语义：
//
//	· 集群不存在 ⇒ 404「集群 {uid} 不存在」
//	· **部分字段更新语义**：description 缺省 ⇒ 不动；timeZone 缺省 ⇒ 不动；
//	  serviceNodePortRange **总是**被写（缺省/空 ⇒ NULL ⇒ 用 K8s 默认区间）
//	· timeZone 传空串 ⇒ 落默认时区（Asia/Shanghai，对齐上游 defaultTimeZone）
//	· 请求体不可读 ⇒ 400 "Failed to read request"
//	· 成功 ⇒ data = uid（字符串）
//
// 测试不依赖真实 MySQL / K8s：sqlite 内存库（照抄仓内既有 sqlite 做法）。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/oekit/gormx/sqlitedrv"

	"github.com/yi-nology/kubuddy-service/model/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// newClusterConfigServices 起一套内存库服务集合（sqlite）。
func newClusterConfigServices(t *testing.T) *Services {
	t.Helper()
	dsn := fmt.Sprintf("file:clusterconfig_%d?mode=memory&cache=shared", time.Now().UnixNano())
	d, err := sqlitedrv.Open(dsn)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	if err := d.AutoMigrate(&db.TableCluster{}); err != nil {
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

// clusterConfigSeedCluster 造一行集群登记信息。
func clusterConfigSeedCluster(t *testing.T, s *Services, uid, name, desc, tz string) {
	t.Helper()
	row := &db.TableCluster{
		ID:               uid,
		Name:             name,
		ImportType:       "token",
		ImportSecretInfo: "secret",
		APIServerURL:     "https://api.example.com",
	}
	if desc != "" {
		row.Description = &desc
	}
	if tz != "" {
		row.TimeZone = &tz
	}
	if err := s.DB.Create(row).Error; err != nil {
		t.Fatalf("造集群 %s 失败: %v", uid, err)
	}
}

// clusterConfigCall 调一次 updateClusterConfig（body 为原始请求体）。
func clusterConfigCall(s *Services, uid, body string) *app.RequestContext {
	c := app.NewContext(0)
	c.Request.SetRequestURI("/api/cluster.kuboard.cn/v4/cluster/" + uid + "/config")
	if body != "" {
		c.Request.SetBody([]byte(body))
		c.Request.Header.SetContentTypeBytes([]byte("application/json"))
	}
	s.updateClusterConfig(auth.WithUser(context.Background(), &auth.User{ID: "u1", Source: "dao"}), c,
		&cluster.ClusterControllerUpdateClusterConfigReq{UID: uid})
	return c
}

// clusterConfigEnvelope 解析 KuboardResponse 信封。
func clusterConfigEnvelope(t *testing.T, c *app.RequestContext) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(c.Response.Body(), &m); err != nil {
		t.Fatalf("解析响应体失败: %v (body=%s)", err, string(c.Response.Body()))
	}
	return m
}

// TestClusterConfigUpdateNotFound 集群不存在 ⇒ 404 + 原版文案。
//
// 上游 KbAssert.Exists（cn/kuboard/utils/KbAssert.java:9-27）**忽略传入的 message**，
// 改用 "{apiVersion}/{kind}/{name} is not found." ⇒ 逐字同形。
func TestClusterConfigUpdateNotFound(t *testing.T) {
	s := newClusterConfigServices(t)
	c := clusterConfigCall(s, "no-such-cluster", `{"description":"x"}`)
	if c.Response.StatusCode() != http.StatusNotFound {
		t.Fatalf("状态码 = %d, want 404 (body=%s)", c.Response.StatusCode(), string(c.Response.Body()))
	}
	const want = "cluster.kuboard.cn/v4/Cluster/no-such-cluster is not found."
	if got := clusterConfigEnvelope(t, c)["message"]; got != want {
		t.Errorf("message = %v, want %v", got, want)
	}
}

// TestClusterConfigUpdatePartialFields 部分字段更新语义：
//
//	· description 缺省 ⇒ 不动（保留原值）
//	· timeZone 缺省 ⇒ 不动（保留原值）
//	· serviceNodePortRange **总是**被写 ⇒ 缺省 ⇒ 落 NULL（上游语义）
func TestClusterConfigUpdatePartialFields(t *testing.T) {
	s := newClusterConfigServices(t)
	clusterConfigSeedCluster(t, s, "c1", "cluster-one", "原描述", "UTC")

	c := clusterConfigCall(s, "c1", `{"description":"新描述"}`)
	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200 (body=%s)", c.Response.StatusCode(), string(c.Response.Body()))
	}
	if got := clusterConfigEnvelope(t, c)["data"]; got != "c1" {
		t.Errorf("data = %v, want c1", got)
	}

	var row db.TableCluster
	if err := s.DB.Where("id = ?", "c1").First(&row).Error; err != nil {
		t.Fatalf("读集群失败: %v", err)
	}
	if row.Description == nil || *row.Description != "新描述" {
		t.Errorf("description = %v, want 新描述", row.Description)
	}
	if row.TimeZone == nil || *row.TimeZone != "UTC" {
		t.Errorf("timeZone = %v, want UTC（缺省不得改动）", row.TimeZone)
	}
	// 上游：serviceNodePortRange 恒被写 ⇒ 缺省 ⇒ NULL。
	if row.ServiceNodePortRange != nil {
		t.Errorf("serviceNodePortRange = %v, want NULL（上游恒写，缺省 ⇒ NULL）", *row.ServiceNodePortRange)
	}
}

// TestClusterConfigUpdateTimeZoneBlank timeZone 传空串 ⇒ 落默认时区。
func TestClusterConfigUpdateTimeZoneBlank(t *testing.T) {
	s := newClusterConfigServices(t)
	clusterConfigSeedCluster(t, s, "c1", "cluster-one", "", "UTC")

	c := clusterConfigCall(s, "c1", `{"timeZone":""}`)
	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200 (body=%s)", c.Response.StatusCode(), string(c.Response.Body()))
	}
	var row db.TableCluster
	if err := s.DB.Where("id = ?", "c1").First(&row).Error; err != nil {
		t.Fatalf("读集群失败: %v", err)
	}
	if row.TimeZone == nil || *row.TimeZone != defaultClusterTimeZone {
		t.Errorf("timeZone = %v, want %s（空串 ⇒ 默认时区）", row.TimeZone, defaultClusterTimeZone)
	}
}

// TestClusterConfigUpdateServiceNodePortRange serviceNodePortRange 的三种落法。
func TestClusterConfigUpdateServiceNodePortRange(t *testing.T) {
	s := newClusterConfigServices(t)
	clusterConfigSeedCluster(t, s, "c1", "cluster-one", "", "")

	// ① 非空 ⇒ 覆盖
	c := clusterConfigCall(s, "c1", `{"serviceNodePortRange":"30000-32767"}`)
	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200", c.Response.StatusCode())
	}
	var row db.TableCluster
	if err := s.DB.Where("id = ?", "c1").First(&row).Error; err != nil {
		t.Fatalf("读集群失败: %v", err)
	}
	if row.ServiceNodePortRange == nil || *row.ServiceNodePortRange != "30000-32767" {
		t.Errorf("serviceNodePortRange = %v, want 30000-32767", row.ServiceNodePortRange)
	}

	// ② 空串 ⇒ NULL
	c2 := clusterConfigCall(s, "c1", `{"serviceNodePortRange":""}`)
	if c2.Response.StatusCode() != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200", c2.Response.StatusCode())
	}
	if err := s.DB.Where("id = ?", "c1").First(&row).Error; err != nil {
		t.Fatalf("读集群失败: %v", err)
	}
	if row.ServiceNodePortRange != nil {
		t.Errorf("serviceNodePortRange = %v, want NULL（空串 ⇒ NULL）", *row.ServiceNodePortRange)
	}
}

// TestClusterConfigUpdateBadBody 请求体不可读 ⇒ 400。
func TestClusterConfigUpdateBadBody(t *testing.T) {
	s := newClusterConfigServices(t)
	clusterConfigSeedCluster(t, s, "c1", "cluster-one", "", "")

	// 空请求体
	c := clusterConfigCall(s, "c1", "")
	if c.Response.StatusCode() != http.StatusBadRequest {
		t.Fatalf("状态码 = %d, want 400 (body=%s)", c.Response.StatusCode(), string(c.Response.Body()))
	}

	// 非法 JSON
	c2 := clusterConfigCall(s, "c1", "{not-json")
	if c2.Response.StatusCode() != http.StatusBadRequest {
		t.Fatalf("状态码 = %d, want 400 (body=%s)", c2.Response.StatusCode(), string(c2.Response.Body()))
	}
}
