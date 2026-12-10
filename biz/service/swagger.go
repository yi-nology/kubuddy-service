package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/idl"
)

// Swagger / OpenAPI —— 对齐原版（Java springdoc）暴露的三个端点：
//
//	GET /swagger-ui/index.html    静态页（随前端 public 打包，见 apps/web-ele/public/swagger-ui）
//	GET /v3/api-docs              合并后的 OpenAPI 3.1 文档
//	GET /v3/api-docs/swagger-config  分组配置（urls 指向各分组文档）
//
// 原版由 springdoc 反射注解生成；复刻没有注解体系，改由 **IDL 路由元数据**生成
// （idl/routes.meta.json，185 条，tools/gen_thrift_idl.py 产出）——两者都覆盖「全部
// 公开接口 + 方法 + 路径 + 查询参数」，对 Swagger UI 的可用性等价。
//
// ⚠️ 路径口径差异（记档，不臆造）：原版的 Swagger UI 在 /swagger-ui/index.html，
// **/swagger/index.html 在原版同样是 404**（2026-12-10 实测两侧一致）。

type swaggerField struct {
	Name string `json:"name"`
}

type swaggerRoute struct {
	Controller string         `json:"controller"`
	JavaMethod string         `json:"java_method"`
	HTTPMethod string         `json:"http_method"`
	HertzPath  string         `json:"hertz_path"`
	Fields     []swaggerField `json:"fields"`
}

type swaggerMeta struct {
	Routes []swaggerRoute `json:"routes"`
}

// swaggerGroup 是 swagger-config 里的一项（分组文档）。
type swaggerGroup struct {
	// Key 是分组标识（域名首段，如 cluster）——出现在 /v3/api-docs/{key}。
	Key string
	// Name 是 Swagger UI 下拉里显示的名字（对齐原版「中文名 + 接口」的写法）。
	Name string
}

// swaggerGroupNames 分组显示名。原版只暴露 5 组（cd/auth/login/config/cluster），
// 复刻的路由面更大 ⇒ 按域名首段分组，名字沿用「…接口」的写法，风格一致。
var swaggerGroupNames = map[string]string{
	"anonymous":    "匿名接口",
	"audit":        "审计接口",
	"auth":         "权限管理接口",
	"backup":       "备份接口",
	"cd":           "持续交付接口",
	"cluster":      "集群管理接口",
	"config":       "系统配置接口",
	"diagnostics":  "平台诊断接口",
	"helm":         "Helm 接口",
	"k8s":          "K8s 接口",
	"license":      "授权文件接口",
	"login":        "登录接口",
	"mcp":          "MCP 接口",
	"systemconfig": "系统设置接口",
}

var (
	swaggerOnce   sync.Once
	swaggerAllDoc map[string]any
	swaggerByGrp  map[string]map[string]any
	swaggerGroups []swaggerGroup
	swaggerErr    error
)

// groupOf 从 hertz 路径里取分组键：/api/<domain>/v4/... ⇒ <domain 首段>。
func groupOf(path string) string {
	rest := strings.TrimPrefix(path, "/api/")
	if rest == path { // 非 /api/ 前缀（/ping、/k8s-api/…）⇒ 归入 misc
		return "misc"
	}
	domain, _, found := strings.Cut(rest, "/")
	if !found || domain == "" {
		return "misc"
	}
	head, _, _ := strings.Cut(domain, ".")
	if head == "" {
		return "misc"
	}
	return head
}

// openAPIPath 把 hertz 风格路径转成 OpenAPI 风格：/a/:id/b ⇒ /a/{id}/b。
func openAPIPath(path string) string {
	segs := strings.Split(path, "/")
	for i, s := range segs {
		if strings.HasPrefix(s, ":") {
			segs[i] = "{" + strings.TrimPrefix(s, ":") + "}"
		}
	}
	return strings.Join(segs, "/")
}

func groupNameOf(key string) string {
	if n, ok := swaggerGroupNames[key]; ok {
		return n
	}
	return key + " 接口"
}

// BuildSwaggerDocs 由路由元数据生成 OpenAPI 文档。
//
// 返回值：合并文档、按分组的文档、分组清单（按 key 排序，保证输出稳定）。
func BuildSwaggerDocs(metaBytes []byte) (map[string]any, map[string]map[string]any, []swaggerGroup, error) {
	var meta swaggerMeta
	if err := json.Unmarshal(metaBytes, &meta); err != nil {
		return nil, nil, nil, fmt.Errorf("解析路由元数据失败: %w", err)
	}

	pathsAll := map[string]any{}
	pathsByGroup := map[string]map[string]any{}
	seenGroup := map[string]bool{}

	for _, r := range meta.Routes {
		if r.HertzPath == "" || r.HTTPMethod == "" {
			continue
		}
		// ⚠️ 必须只收 /api/ 的**标准方法**：
		//   元数据里还有 SPA 兜底路由 `/*path`（方法 ANY）与 /ping、/k8s-* 等非 API 路径。
		//   把 `/*path` 写进 paths、把 `any` 当方法键，产出的文档不是合法 OpenAPI
		//   ⇒ Swagger UI 解析失败、页面 0 个接口块（2026-12-10 实测踩到）。
		if !strings.HasPrefix(r.HertzPath, "/api/") {
			continue
		}
		method := strings.ToLower(r.HTTPMethod)
		switch method {
		case "delete", "get", "head", "options", "patch", "post", "put":
		default:
			continue
		}
		key := groupOf(r.HertzPath)
		op := map[string]any{
			"tags":        []string{key},
			"summary":     r.Controller + "." + r.JavaMethod,
			"operationId": r.Controller + "_" + r.JavaMethod,
			"responses":   map[string]any{"200": map[string]any{"description": "OK"}},
			"security":    []any{map[string]any{"bearerAuth": []any{}}},
		}
		if params := swaggerParams(r.Fields); len(params) > 0 {
			op["parameters"] = params
		}
		p := openAPIPath(r.HertzPath)

		item, ok := pathsAll[p].(map[string]any)
		if !ok {
			item = map[string]any{}
			pathsAll[p] = item
		}
		item[method] = op

		grp, ok := pathsByGroup[key]
		if !ok {
			grp = map[string]any{}
			pathsByGroup[key] = grp
		}
		gi, ok := grp[p].(map[string]any)
		if !ok {
			gi = map[string]any{}
			grp[p] = gi
		}
		gi[method] = op

		seenGroup[key] = true
	}

	keys := make([]string, 0, len(seenGroup))
	for k := range seenGroup {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	groups := make([]swaggerGroup, 0, len(keys))
	tags := make([]any, 0, len(keys))
	for _, k := range keys {
		groups = append(groups, swaggerGroup{Key: k, Name: groupNameOf(k)})
		tags = append(tags, map[string]any{"name": k, "description": groupNameOf(k)})
	}

	wrap := func(paths map[string]any) map[string]any {
		return map[string]any{
			"openapi": "3.1.0",
			"info": map[string]any{
				"title":       "KuBuddy V4",
				"description": "KuBuddy V4 的接口",
				"version":     "v4.0.0",
			},
			"servers":    []any{map[string]any{"url": "/"}},
			"security":   []any{map[string]any{"bearerAuth": []any{}}},
			"tags":       tags,
			"paths":      paths,
			"components": map[string]any{"securitySchemes": map[string]any{"bearerAuth": map[string]any{"type": "http", "scheme": "bearer"}}},
		}
	}

	all := wrap(pathsAll)
	byGroup := make(map[string]map[string]any, len(pathsByGroup))
	for k, v := range pathsByGroup {
		byGroup[k] = wrap(v)
	}
	return all, byGroup, groups, nil
}

func swaggerParams(fields []swaggerField) []any {
	params := make([]any, 0, len(fields))
	seen := map[string]bool{}
	for _, f := range fields {
		if f.Name == "" || seen[f.Name] {
			continue
		}
		seen[f.Name] = true
		params = append(params, map[string]any{
			"name":     f.Name,
			"in":       "query",
			"required": false,
			"schema":   map[string]any{"type": "string"},
		})
	}
	return params
}

func (s *Services) loadSwagger() {
	swaggerOnce.Do(func() {
		swaggerAllDoc, swaggerByGrp, swaggerGroups, swaggerErr = BuildSwaggerDocs(idl.RoutesMeta)
	})
}

// SwaggerDocs 处理 GET /v3/api-docs 与 GET /v3/api-docs/:group。
func (s *Services) SwaggerDocs(_ context.Context, c *app.RequestContext) {
	s.loadSwagger()
	if swaggerErr != nil {
		c.JSON(http.StatusInternalServerError, map[string]any{"message": swaggerErr.Error()})
		return
	}
	if group := string(c.Param("group")); group != "" && group != "swagger-config" {
		doc, ok := swaggerByGrp[group]
		if !ok {
			c.JSON(http.StatusNotFound, map[string]any{"message": "未找到该分组的接口文档: " + group})
			return
		}
		c.JSON(http.StatusOK, doc)
		return
	}
	c.JSON(http.StatusOK, swaggerAllDoc)
}

// SwaggerConfig 处理 GET /v3/api-docs/swagger-config（Swagger UI 的入口配置）。
func (s *Services) SwaggerConfig(_ context.Context, c *app.RequestContext) {
	s.loadSwagger()
	urls := make([]any, 0, len(swaggerGroups))
	for _, g := range swaggerGroups {
		urls = append(urls, map[string]any{
			"url":  "/v3/api-docs/" + g.Key,
			"name": g.Name,
		})
	}
	// 反代后面用 X-Forwarded-Proto 判断；直连默认 http（与监听方式一致，
	// 服务本身不做 TLS 终止）。
	scheme := "http"
	if string(c.GetHeader("X-Forwarded-Proto")) == "https" {
		scheme = "https"
	}
	host := string(c.Request.Host())
	c.JSON(http.StatusOK, map[string]any{
		"configUrl":         "/v3/api-docs/swagger-config",
		"oauth2RedirectUrl": scheme + "://" + host + "/swagger-ui/oauth2-redirect.html",
		"urls":              urls,
		"validatorUrl":      "",
	})
}
