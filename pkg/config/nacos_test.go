package config

import (
	"testing"
)

// TestNacosBootstrapDisabledByDefault 断言**未配置 NACOS_ADDR ⇒ 不启用注册**。
//
// 这是 issue #15 的第一条纪律：本地开发与无 Nacos 环境**零副作用**
// （不连 Nacos、不注册、不反注册）⇒ 挂 WithNNS 的前提是 ok=true。
func TestNacosBootstrapDisabledByDefault(t *testing.T) {
	c := &Config{}
	if _, ok := c.NacosBootstrap(); ok {
		t.Fatal("未配置 NACOS_ADDR 时 NacosBootstrap 应返回 ok=false（调用方据此不挂 WithNNS）")
	}
}

// TestNacosBootstrapFieldMapping 断言启用注册时字段**逐项**映射到
// registry/nacos 的 Bootstrap（漏映射 ⇒ 注册到错的 namespace / 服务名）。
func TestNacosBootstrapFieldMapping(t *testing.T) {
	c := &Config{
		NacosAddr:        "nacos.svc:8848",
		NacosContextPath: "/nacos",
		NacosNamespaceID: "prod",
		NacosGroup:       "DEFAULT_GROUP",
		NacosServiceName: "kubuddy-service",
		NacosGrpcPort:    9848,
		NacosUsername:    "svc-user",
		NacosPassword:    "svc-pass",
	}
	b, ok := c.NacosBootstrap()
	if !ok {
		t.Fatal("配置了 NACOS_ADDR 时 NacosBootstrap 应返回 ok=true")
	}
	cases := []struct {
		name string
		got  any
		want any
	}{
		{"Addr", b.Addr, "nacos.svc:8848"},
		{"ContextPath", b.ContextPath, "/nacos"},
		{"NamespaceId", b.NamespaceId, "prod"},
		{"Group", b.Group, "DEFAULT_GROUP"},
		{"ServiceName", b.ServiceName, "kubuddy-service"},
		{"GrpcPort", b.GrpcPort, uint64(9848)},
		{"Username", b.Username, "svc-user"},
		{"Password", b.Password, "svc-pass"},
		{"DataId 必须为空（配置中心面是 #16 的范围）", b.DataId, ""},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("%s = %v，期望 %v", tc.name, tc.got, tc.want)
		}
	}
}

// TestNacosDefaultsAndEnvOverlay 断言默认值与 env 覆盖（仓内三级优先级：
// 环境变量 > 配置文件 > 默认值）。
func TestNacosDefaultsAndEnvOverlay(t *testing.T) {
	// 默认态：未配置 NACOS_ADDR ⇒ 不启用；标识字段有默认兜底。
	c, err := Load("")
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	if _, ok := c.NacosBootstrap(); ok {
		t.Fatal("默认态不应启用 Nacos 注册")
	}
	if c.NacosNamespaceID != "dev" {
		t.Errorf("默认 namespace = %q，期望 dev", c.NacosNamespaceID)
	}
	if c.NacosServiceName != "kubuddy-service" {
		t.Errorf("默认 service name = %q，期望 kubuddy-service", c.NacosServiceName)
	}
	if c.NacosGroup != "DEFAULT_GROUP" {
		t.Errorf("默认 group = %q，期望 DEFAULT_GROUP", c.NacosGroup)
	}

	// env 覆盖：NACOS_ADDR 命中 ⇒ 启用；namespace 随环境切。
	t.Setenv("NACOS_ADDR", "nacos.env:8848")
	t.Setenv("NACOS_NAMESPACE_ID", "prod")
	t.Setenv("NACOS_SERVICE_NAME", "kubuddy-prod")
	c2, err := Load("")
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	b, ok := c2.NacosBootstrap()
	if !ok {
		t.Fatal("NACOS_ADDR 命中后应启用注册")
	}
	if b.Addr != "nacos.env:8848" {
		t.Errorf("Addr = %q，期望 nacos.env:8848", b.Addr)
	}
	if b.NamespaceId != "prod" {
		t.Errorf("NamespaceId = %q，期望 prod（namespace 按环境隔离）", b.NamespaceId)
	}
	if b.ServiceName != "kubuddy-prod" {
		t.Errorf("ServiceName = %q，期望 kubuddy-prod", b.ServiceName)
	}
}

// TestNacosNormalizeFallsBackOnEmptyIdentifiers 断言**显式传空串**时
// 标识字段回落默认（env 命中即覆盖、含空值 ⇒ 会把注册面打成空服务名）。
func TestNacosNormalizeFallsBackOnEmptyIdentifiers(t *testing.T) {
	t.Setenv("NACOS_ADDR", "nacos.env:8848")
	t.Setenv("NACOS_SERVICE_NAME", "")
	t.Setenv("NACOS_NAMESPACE_ID", "")
	t.Setenv("NACOS_GROUP", "")
	c, err := Load("")
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	if c.NacosServiceName != "kubuddy-service" {
		t.Errorf("空服务名应回落为 kubuddy-service，实际 %q", c.NacosServiceName)
	}
	if c.NacosNamespaceID != "dev" {
		t.Errorf("空 namespace 应回落为 dev，实际 %q", c.NacosNamespaceID)
	}
	if c.NacosGroup != "DEFAULT_GROUP" {
		t.Errorf("空 group 应回落为 DEFAULT_GROUP，实际 %q", c.NacosGroup)
	}
}
