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
//	GET /swagger-ui/index.html       静态页（随前端 public 打包，见 apps/web-ele/public/swagger-ui）
//	GET /v3/api-docs                 合并后的 OpenAPI 3.1 文档
//	GET /v3/api-docs/swagger-config  分组配置（urls 指向各分组文档）
//
// 原版由 springdoc 反射注解生成；复刻没有注解体系，改由 **IDL 路由元数据**生成
// （idl/routes.meta.json，185 条，tools/gen_thrift_idl.py 产出）。元数据里带了
// java_type / binding(query|path|header|json) / required_query / return_type，
// 足以把「参数类型、必填性、请求体、响应信封」都表达出来。
//
// ⚠️ 路径口径（实测，别按印象改）：原版的 Swagger UI 在 /swagger-ui/index.html，
// **/swagger/index.html 在原版同样是 404**。

type swaggerField struct {
	Name     string `json:"name"`
	JavaType string `json:"java_type"`
	Binding  string `json:"binding"`
	Required bool   `json:"required"`
	NotEmpty bool   `json:"not_empty"`
	Wire     string `json:"wire"`
}

type swaggerRoute struct {
	Controller    string         `json:"controller"`
	JavaMethod    string         `json:"java_method"`
	HTTPMethod    string         `json:"http_method"`
	HertzPath     string         `json:"hertz_path"`
	Fields        []swaggerField `json:"fields"`
	RequiredQuery []string       `json:"required_query"`
	NotEmptyQuery []string       `json:"not_empty_query"`
	ReturnType    string         `json:"return_type"`
}

type swaggerMeta struct {
	Routes []swaggerRoute `json:"routes"`
}

// swaggerGroup 是 swagger-config 里的一项（分组文档）。
type swaggerGroup struct {
	// Key 是分组标识（域名首段，如 cluster）——出现在 /v3/api-docs/{key}。
	Key string
	// Name 是 Swagger UI 下拉里显示的名字（对齐原版「…接口」的写法）。
	Name string
}

var swaggerGroupNames = map[string]string{
	"anonymous":    "匿名接口",
	"audit":        "审计接口",
	"auth":         "权限管理接口",
	"backup":       "备份接口",
	"cd":           "持续交付接口",
	"cluster":      "集群管理接口",
	"config":       "系统配置接口",
	"diagnostics":  "平台诊断接口",
	"health":       "平台健康接口",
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
	if rest == path {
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

// javaSchema 把 Java 类型映射成 JSON Schema（只表达**能确定**的部分）。
//
// 刻意不猜 DTO 的内部字段：元数据里没有成员定义，编造 properties 会让文档撒谎。
// 未知类型退化成 {"type":"object","description":<原类型名>}，提示调用方看源码。
func javaSchema(javaType string) map[string]any {
	t := strings.TrimSpace(javaType)
	switch t {
	case "":
		return map[string]any{"type": "string"}
	case "int", "Integer", "short", "Short", "int32":
		return map[string]any{"type": "integer", "format": "int32"}
	case "long", "Long", "int64":
		return map[string]any{"type": "integer", "format": "int64"}
	case "double", "Double", "float", "Float", "BigDecimal":
		return map[string]any{"type": "number"}
	case "boolean", "Boolean":
		return map[string]any{"type": "boolean"}
	case "Date", "LocalDateTime", "Timestamp":
		return map[string]any{"type": "string", "format": "date-time"}
	case "byte[]":
		return map[string]any{"type": "string", "format": "byte"}
	case "String", "string", "char", "Character", "UUID":
		return map[string]any{"type": "string"}
	}
	if inner, ok := typeArg(t, "List"); ok {
		return map[string]any{"type": "array", "items": javaSchema(inner)}
	}
	if inner, ok := typeArg(t, "Set"); ok {
		return map[string]any{"type": "array", "items": javaSchema(inner), "uniqueItems": true}
	}
	if _, ok := typeArg(t, "Map"); ok {
		return map[string]any{"type": "object", "additionalProperties": true}
	}
	// 枚举：取值未知，但形态一定是字符串
	if strings.HasSuffix(t, "Enum") {
		return map[string]any{"type": "string", "description": t}
	}
	return map[string]any{"type": "object", "description": t}
}

// typeArg 解析 List<X> / Set<X> / Map<K,V> 的首个类型参数。
func typeArg(t, outer string) (string, bool) {
	prefix := outer + "<"
	if !strings.HasPrefix(t, prefix) || !strings.HasSuffix(t, ">") {
		return "", false
	}
	inner := strings.TrimSuffix(strings.TrimPrefix(t, prefix), ">")
	if outer == "Map" {
		k, _, _ := strings.Cut(inner, ",")
		return strings.TrimSpace(k), true
	}
	return strings.TrimSpace(inner), true
}

// responseSchema 由 return_type 生成响应体 schema。
//
// 本仓所有接口都走统一信封 {message, code, data, timestamp}（见 pkg/response），
// 原版 springdoc 也是按 KuboardResponse<T> 生成同形结构 ⇒ 这里按信封展开并带上 data 类型。
func responseSchema(returnType string) map[string]any {
	t := strings.TrimSpace(returnType)
	if t == "" || t == "void" {
		return nil
	}
	envelope := func(dataSchema map[string]any) map[string]any {
		props := map[string]any{
			"code":      map[string]any{"type": "integer", "format": "int32"},
			"message":   map[string]any{"type": "string"},
			"timestamp": map[string]any{"type": "string"},
		}
		if dataSchema != nil {
			props["data"] = dataSchema
		}
		return map[string]any{"type": "object", "properties": props}
	}
	if inner, ok := typeArg(t, "KuboardResponse"); ok {
		return envelope(javaSchema(inner))
	}
	// 兜底：以类型名提示，不编造成员
	return map[string]any{"type": "object", "description": t}
}

// requestBodySchema 由 binding=json 的字段生成请求体 schema。
func requestBodySchema(fields []swaggerField) map[string]any {
	jsonFields := make([]swaggerField, 0, len(fields))
	for _, f := range fields {
		if f.Binding == "json" {
			jsonFields = append(jsonFields, f)
		}
	}
	if len(jsonFields) == 0 {
		return nil
	}
	// 单个 @RequestBody 参数（绝大多数情况）：直接用它自身的类型
	if len(jsonFields) == 1 {
		f := jsonFields[0]
		sch := javaSchema(f.JavaType)
		if _, ok := sch["type"]; !ok {
			sch["type"] = "object"
		}
		return sch
	}
	props := map[string]any{}
	for _, f := range jsonFields {
		name := f.Wire
		if name == "" {
			name = f.Name
		}
		props[name] = javaSchema(f.JavaType)
	}
	return map[string]any{"type": "object", "properties": props}
}

// BuildSwaggerDocs 由路由元数据生成 OpenAPI 文档。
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
		// ⚠️ 只收 /api/ 的**标准方法**：元数据里还有 SPA 兜底路由 /*path（方法 ANY）
		//   与 /ping、/k8s-* 等非 API 路径；写进 paths 会产出非法 OpenAPI
		//   ⇒ Swagger UI 解析失败（2026-12-10 实测踩到）。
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
		requiredSet := map[string]bool{}
		for _, q := range r.RequiredQuery {
			requiredSet[q] = true
		}
		for _, q := range r.NotEmptyQuery {
			requiredSet[q] = true
		}

		op := map[string]any{
			"tags":        []string{key},
			"summary":     r.Controller + "." + r.JavaMethod,
			"operationId": r.Controller + "_" + r.JavaMethod,
			"security":    []any{map[string]any{"bearerAuth": []any{}}},
		}
		if params := swaggerParams(r.Fields, requiredSet); len(params) > 0 {
			op["parameters"] = params
		}
		if body := requestBodySchema(r.Fields); body != nil {
			op["requestBody"] = map[string]any{
				"required": true,
				"content":  map[string]any{"application/json": map[string]any{"schema": body}},
			}
		}
		if respSchema := responseSchema(r.ReturnType); respSchema != nil {
			op["responses"] = map[string]any{
				"200": map[string]any{
					"description": "OK",
					"content":     map[string]any{"application/json": map[string]any{"schema": respSchema}},
				},
			}
		} else {
			op["responses"] = map[string]any{"200": map[string]any{"description": "OK"}}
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

// swaggerParams 把字段清单转成 OpenAPI 参数数组（query / path / header）。
//
// json 绑定不进参数（它属于 requestBody）；同一 in+name 只保留一次。
func swaggerParams(fields []swaggerField, required map[string]bool) []any {
	params := make([]any, 0, len(fields))
	seen := map[string]bool{}
	for _, f := range fields {
		var in string
		switch f.Binding {
		case "query":
			in = "query"
		case "path":
			in = "path"
		case "header":
			in = "header"
		default:
			continue
		}
		name := f.Wire
		if name == "" {
			name = f.Name
		}
		if name == "" || seen[in+"|"+name] {
			continue
		}
		seen[in+"|"+name] = true
		p := map[string]any{
			"name":   name,
			"in":     in,
			"schema": javaSchema(f.JavaType),
		}
		// in=path 必填是 OpenAPI 的硬性要求
		p["required"] = in == "path" || required[name] || f.NotEmpty || f.Required
		params = append(params, p)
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
