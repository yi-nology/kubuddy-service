package service

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yi-nology/kubuddy-service/idl"
)

// Swagger/OpenAPI 生成器的契约 —— 对齐原版 springdoc 的三个端点（见 swagger.go 顶部注释）。
//
// 关键不变式：
//   - 元数据里每条路由都要进文档（不静默丢接口）；
//   - 路径必须转成 OpenAPI 形态（:id ⇒ {id}），否则 Swagger UI 渲染成畸形路径；
//   - 分组文档只含本组路径（下拉切换才有意义）；
//   - 分组顺序稳定（否则每次重启 swagger-config 的 urls 顺序都在变）。

func decodeMeta(t *testing.T) swaggerMeta {
	t.Helper()
	var m swaggerMeta
	if err := json.Unmarshal(idl.RoutesMeta, &m); err != nil {
		t.Fatalf("内置路由元数据不可解析: %v", err)
	}
	return m
}

func TestBuildSwaggerDocsCoversEveryRoute(t *testing.T) {
	meta := decodeMeta(t)
	all, byGroup, groups, err := BuildSwaggerDocs(idl.RoutesMeta)
	if err != nil {
		t.Fatalf("生成失败: %v", err)
	}

	paths, _ := all["paths"].(map[string]any)
	ops := 0
	for _, item := range paths {
		ops += len(item.(map[string]any))
	}
	// 同一路径可能有多方法；至少要覆盖到「路由数 - 被合并掉的重复」条操作。
	if ops < len(meta.Routes) {
		t.Fatalf("操作数 %d 少于路由数 %d（有接口被静默丢弃）", ops, len(meta.Routes))
	}
	if len(groups) == 0 || len(byGroup) != len(groups) {
		t.Fatalf("分组数不一致: groups=%d byGroup=%d", len(groups), len(byGroup))
	}
}

func TestBuildSwaggerPathsUseOpenAPIStyle(t *testing.T) {
	all, _, _, err := BuildSwaggerDocs(idl.RoutesMeta)
	if err != nil {
		t.Fatal(err)
	}
	paths := all["paths"].(map[string]any)
	for p := range paths {
		if strings.Contains(p, ":") {
			t.Fatalf("路径未转换（仍是 hertz 的 :param 形态）: %s", p)
		}
		if !strings.HasPrefix(p, "/") {
			t.Fatalf("路径必须以 / 开头: %s", p)
		}
	}
}

func TestBuildSwaggerGroupDocsAreFiltered(t *testing.T) {
	_, byGroup, groups, err := BuildSwaggerDocs(idl.RoutesMeta)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range groups {
		doc := byGroup[g.Key]
		paths := doc["paths"].(map[string]any)
		for p, item := range paths {
			for _, opAny := range item.(map[string]any) {
				op := opAny.(map[string]any)
				tags := op["tags"].([]string)
				if len(tags) != 1 || tags[0] != g.Key {
					t.Fatalf("分组 %s 的文档里混入了别组操作: %s %v", g.Key, p, tags)
				}
			}
		}
	}
}

func TestBuildSwaggerGroupsAreSortedAndNamed(t *testing.T) {
	_, _, groups, err := BuildSwaggerDocs(idl.RoutesMeta)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	var keys []string
	for _, g := range groups {
		if g.Key == "" || g.Name == "" {
			t.Fatalf("分组缺少 key/name: %+v", g)
		}
		seen[g.Key] = true
		keys = append(keys, g.Key)
	}
	for i := 1; i < len(keys); i++ {
		if keys[i-1] > keys[i] {
			t.Fatalf("分组未按 key 排序: %v", keys)
		}
	}
	// 原版 swagger-config 里存在的 5 组，复刻至少要覆盖其中 4 组（cd 组可能没有路由）
	for _, want := range []string{"auth", "cluster", "config", "login"} {
		if !seen[want] {
			t.Fatalf("缺少分组 %s（现有 %v）", want, keys)
		}
	}
	if got := groupNameOf("cluster"); got != "集群管理接口" {
		t.Fatalf("分组显示名未对齐原版: %q", got)
	}
}

func TestBuildSwaggerRejectsBadMeta(t *testing.T) {
	if _, _, _, err := BuildSwaggerDocs([]byte("not-json")); err == nil {
		t.Fatal("非法元数据应当报错，否则会返回空文档假装成功")
	}
}

func TestOpenAPIPathAndGroupOf(t *testing.T) {
	cases := map[string]string{
		"/api/cluster.kuboard.cn/v4/cluster/:clusterId": "/api/cluster.kuboard.cn/v4/cluster/{clusterId}",
		"/api/login.kuboard.cn/v4/login":                "/api/login.kuboard.cn/v4/login",
	}
	for in, want := range cases {
		if got := openAPIPath(in); got != want {
			t.Fatalf("openAPIPath(%q) = %q, 期望 %q", in, got, want)
		}
	}
	if got := groupOf("/api/cluster.kuboard.cn/v4/cluster"); got != "cluster" {
		t.Fatalf("groupOf 解析错误: %q", got)
	}
	if got := groupOf("/ping"); got != "misc" {
		t.Fatalf("非 /api/ 路径应归 misc: %q", got)
	}
}
