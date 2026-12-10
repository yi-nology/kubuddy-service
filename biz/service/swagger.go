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
	// Description 是参数描述（原版来自 @Parameter/@RequestParam(description=…)）
	Description string `json:"description"`
	Name        string `json:"name"`
	JavaType    string `json:"java_type"`
	Binding     string `json:"binding"`
	Required    bool   `json:"required"`
	NotEmpty    bool   `json:"not_empty"`
	Wire        string `json:"wire"`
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
	// RequestBodyType 是单个 @RequestBody 参数的 Java 类型（没有则为空）。
	// 原版 springdoc 的 requestBody 就是对它的 $ref。
	RequestBodyType string `json:"request_body_type"`
	// TagName/TagDesc 来自类级 @Tag(name=…, description=…)：
	// 原版文档按 Controller 分 tag（Login / ClusterCache / …），名字出自这里。
	TagName string `json:"tag_name"`
	TagDesc string `json:"tag_desc"`
	// 方法级注解：@Operation(summary/description)、@Deprecated、@ApiResponse(500)
	Summary     string `json:"summary"`
	Description string `json:"description"`
	Deprecated  bool   `json:"deprecated"`
	Has500      bool   `json:"api_response_500"`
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
// includeRoute 决定一条元数据路由是否进文档。
//
// 必须排除 SPA 兜底与通配转发：/*path、/k8s/*path、/helm/*path、/auth/*path
// 以及 /k8s-proxy/.../proxy/*path —— 它们不是可枚举的接口，写进 paths 会产出
// 虚假路径，且 ANY 方法会直接让 OpenAPI 非法（2026-12-10 实测 UI 0 个接口块）。
//
// 同时要**收录**不属于 /api/ 的真实业务路由：原版文档里有
// /k8s-api/{clusterId}/**、/k8s-download、/k8s-upload、/k8s-proxy/.../proxy-discover、
// /k8s-ws/*、/mcp-subscriptions/*，此前一刀切只收 /api/ 导致文档少 7 条路径。
func includeRoute(hertzPath, method string) bool {
	switch method {
	case "delete", "get", "head", "options", "patch", "post", "put":
	default:
		return false
	}
	switch {
	case strings.HasPrefix(hertzPath, "/api/"):
		return true
	case strings.HasPrefix(hertzPath, "/k8s-api/"),
		strings.HasPrefix(hertzPath, "/k8s-download/"),
		strings.HasPrefix(hertzPath, "/k8s-upload/"),
		strings.HasPrefix(hertzPath, "/k8s-ws/"),
		strings.HasPrefix(hertzPath, "/mcp-subscriptions/"):
		return true
	case strings.HasPrefix(hertzPath, "/k8s-proxy/"):
		// 只收 proxy-discover；/proxy/*path 是通配转发，原版也未收录
		return strings.Contains(hertzPath, "/proxy-discover/")
	}
	return false
}

func groupOf(path string) string {
	if !strings.HasPrefix(path, "/api/") {
		switch {
		case strings.HasPrefix(path, "/k8s-api/"),
			strings.HasPrefix(path, "/k8s-download/"),
			strings.HasPrefix(path, "/k8s-upload/"),
			strings.HasPrefix(path, "/k8s-proxy/"):
			return "k8s"
		case strings.HasPrefix(path, "/k8s-ws/"):
			return "diagnostics"
		case strings.HasPrefix(path, "/mcp-subscriptions/"):
			return "mcp"
		}
		return "misc"
	}
	rest := strings.TrimPrefix(path, "/api/")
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
		switch {
		case strings.HasPrefix(s, ":"):
			segs[i] = "{" + strings.TrimPrefix(s, ":") + "}"
		case s == "*path":
			// Hertz 的通配段在原版 springdoc 里写作 **（/k8s-api/{clusterId}/**）
			segs[i] = "**"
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
	return javaSchemaKnown(javaType, nil)
}

// javaSchemaKnown 在 javaSchema 的基础上，先把类型名解析成 IDL 结构体（命中则给 $ref）。
//
// known 为 nil 时退化成纯类型映射（测试与无 IDL 场景）。
func javaSchemaKnown(javaType string, known map[string]bool) map[string]any {
	if known != nil {
		if name, ok := resolveStructName(javaType, known); ok {
			return map[string]any{"$ref": "#/components/schemas/" + name}
		}
	}
	t := strings.TrimSpace(javaType)
	// 分页包装：原版 springdoc 会把 KuboardPage<T> 实例化成独立具名 schema
	// （KuboardPageKuboardCluster…）并让响应 data 引用它 ⇒ 这里同样给 $ref。
	if body, ok := genericBody(t, "KuboardPage"); ok {
		if name, ok := generatedSchemaName("KubuddyPage", body, known); ok {
			return map[string]any{"$ref": "#/components/schemas/" + name}
		}
		return map[string]any{"type": "object", "description": t}
	}
	if body, ok := genericBody(t, "KuboardContinuePage"); ok {
		if name, ok := generatedSchemaName("KubuddyContinuePage", body, known); ok {
			return map[string]any{"$ref": "#/components/schemas/" + name}
		}
		return map[string]any{"type": "object", "description": t}
	}
	switch t {
	case "":
		return map[string]any{"type": "string"}
	case "int", "Integer", "short", "Short", "int32":
		return map[string]any{"type": "integer", "format": "int32"}
	case "long", "Long", "int64":
		return map[string]any{"type": "integer", "format": "int64"}
	case "double", "Double":
		// 原版 springdoc 对 double/Double 给 {"type":"number","format":"double"}
		return map[string]any{"type": "number", "format": "double"}
	case "float", "Float", "BigDecimal":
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
		return map[string]any{"type": "array", "items": javaSchemaKnown(inner, known)}
	}
	if inner, ok := typeArg(t, "Set"); ok {
		return map[string]any{"type": "array", "items": javaSchemaKnown(inner, known), "uniqueItems": true}
	}
	if _, v, ok := mapArgs(t); ok {
		// Map 的值类型要能表达（原版 springdoc 给 Map<String,Object> 的
		// additionalProperties 是空 schema {}，Map<String,String> 是 {"type":"string"}）
		if v == "" || v == "?" || v == "Object" {
			return map[string]any{"type": "object", "additionalProperties": map[string]any{}}
		}
		return map[string]any{"type": "object", "additionalProperties": javaSchemaKnown(v, known)}
	}
	// 枚举：取值未知，但形态一定是字符串
	if strings.HasSuffix(t, "Enum") {
		return map[string]any{"type": "string", "description": t}
	}
	return map[string]any{"type": "object", "description": t}
}

// generatedSchemaName 生成「由泛型参数派生的具名 schema」的名字，并确认它确实登记过。
func generatedSchemaName(prefix, typeArgIn string, known map[string]bool) (string, bool) {
	if known == nil {
		return "", false
	}
	name := prefix + flattenJavaTypeName(typeArgIn, known)
	if !known[name] {
		return "", false
	}
	return name, true
}

// pageSchema 是分页信封（pkg/response.Page 的 OpenAPI 形态），字段与原版一致。
func pageSchema(items map[string]any) map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"list":     map[string]any{"type": "array", "items": items},
			"pageNum":  map[string]any{"type": "integer", "format": "int64"},
			"pageSize": map[string]any{"type": "integer", "format": "int64"},
			"total":    map[string]any{"type": "integer", "format": "int64"},
		},
		"required": []any{"list", "pageNum", "pageSize", "total"},
	}
}

// continuePageSchema 是续页信封（KuboardContinuePage<T>）：list + continueToken + limit。
func continuePageSchema(items map[string]any) map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"list":          map[string]any{"type": "array", "items": items},
			"continueToken": map[string]any{"type": "string"},
			"limit":         map[string]any{"type": "integer", "format": "int64"},
		},
		"required": []any{"list"},
	}
}

// collectPageSchemas 递归扫描类型串里的分页包装并登记具名 schema。
//
// 必须先于 paths 构建执行：javaSchemaKnown 只有在名字已进 known 时才会给 $ref，
// 否则会退化成 {type:object, description}（文档里等于没有分页结构）。
func collectPageSchemas(typ string, known map[string]bool, out map[string]any, seen map[string]bool) {
	t := strings.TrimSpace(typ)
	i := strings.Index(t, "<")
	if i <= 0 || !strings.HasSuffix(t, ">") {
		return
	}
	outer := strings.TrimSpace(t[:i])
	parts := splitTypeArgs(t[i+1 : len(t)-1])
	switch outer {
	case "KuboardPage":
		if len(parts) != 1 {
			return
		}
		inner := parts[0]
		name := "KubuddyPage" + flattenJavaTypeName(inner, known)
		if !seen[name] {
			seen[name] = true
			known[name] = true
			out[name] = pageSchema(javaSchemaKnown(inner, known))
		}
		collectPageSchemas(inner, known, out, seen)
	case "KuboardContinuePage":
		if len(parts) != 1 {
			return
		}
		inner := parts[0]
		name := "KubuddyContinuePage" + flattenJavaTypeName(inner, known)
		if !seen[name] {
			seen[name] = true
			known[name] = true
			out[name] = continuePageSchema(javaSchemaKnown(inner, known))
		}
		collectPageSchemas(inner, known, out, seen)
	default:
		for _, p := range parts {
			collectPageSchemas(p, known, out, seen)
		}
	}
}

// mapArgs 拆出 Map<K,V> 的 K 与 V。
func mapArgs(t string) (string, string, bool) {
	inner, ok := genericBody(t, "Map")
	if !ok {
		return "", "", false
	}
	parts := splitTypeArgs(inner)
	if len(parts) != 2 {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// genericBody 取出 Outer<...> 的尖括号内容。
func genericBody(t, outer string) (string, bool) {
	prefix := outer + "<"
	if !strings.HasPrefix(t, prefix) || !strings.HasSuffix(t, ">") {
		return "", false
	}
	return strings.TrimSuffix(strings.TrimPrefix(t, prefix), ">"), true
}

// splitTypeArgs 按顶层逗号切分泛型参数（Map<String, List<X>> ⇒ ["String", "List<X>"]）。
func splitTypeArgs(body string) []string {
	var out []string
	depth := 0
	start := 0
	for i, r := range body {
		switch r {
		case '<':
			depth++
		case '>':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(body[start:i]))
				start = i + 1
			}
		}
	}
	out = append(out, strings.TrimSpace(body[start:]))
	return out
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

// responseSchema 由 return_type 生成响应体 schema（无 DTO 上下文时内联信封）。
func responseSchema(returnType string) map[string]any {
	sch, _, _ := responseSchemaNamed(returnType, nil)
	return sch
}

func responseSchemaKnown(returnType string, known map[string]bool) map[string]any {
	sch, _, _ := responseSchemaNamed(returnType, known)
	return sch
}

// envelopeSchema 是本仓统一响应信封（见 pkg/response）。
//
// 字段与原版 springdoc 反射出来的 KuboardResponse 完全一致：
// message / exception / code / data / timestamp / warnings，
// required = [code, data, message, timestamp]。少写 exception、warnings 会让文档
// 比真实响应少字段（本层曾漏过这两个），所以按 pkg/response 的 json tag 逐个钉住。
func envelopeSchema(dataSchema map[string]any) map[string]any {
	if dataSchema == nil {
		dataSchema = map[string]any{}
	}
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"message":   map[string]any{"type": "string"},
			"exception": map[string]any{"type": "string"},
			"code":      map[string]any{"type": "integer", "format": "int32"},
			"data":      dataSchema,
			"timestamp": map[string]any{"type": "string", "format": "date-time"},
			"warnings":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		},
		"required": []any{"code", "data", "message", "timestamp"},
	}
}

// responseSchemaNamed 返回 (响应体 schema, 信封 schema 名, 信封 schema)。
//
// 原版 springdoc 把 KuboardResponse<T> 实例化成一个**具名** components schema
// （KuboardResponseString / KuboardResponseMapStringObject / KuboardResponseKuboardUser…），
// 响应体只放 $ref。这里按同一规则生成 KubuddyResponse<T>（品牌名随仓改），由调用方
// 注册进 components.schemas；known 为 nil（无 DTO 上下文）时退回内联信封，避免产出
// 指向不存在 schema 的 $ref。
func responseSchemaNamed(returnType string, known map[string]bool) (map[string]any, string, map[string]any) {
	t := strings.TrimSpace(returnType)
	if t == "" || t == "void" {
		return nil, "", nil
	}
	// ResponseEntity<T> / Optional<T> 只是外层包装，剥掉不改变响应体形态
	for _, wrapper := range []string{"ResponseEntity", "Optional"} {
		if inner, ok := typeArg(t, wrapper); ok {
			t = strings.TrimSpace(inner)
			if t == "" || t == "void" || t == "Void" {
				return nil, "", nil
			}
		}
	}
	if inner, ok := typeArg(t, "KuboardResponse"); ok {
		wrap := envelopeSchema(responseDataSchema(inner, known))
		if known == nil {
			return wrap, "", nil
		}
		name := "KubuddyResponse" + flattenJavaTypeName(inner, known)
		return map[string]any{"$ref": "#/components/schemas/" + name}, name, wrap
	}
	// 兜底：非信封响应（流 / 字节 / Map 直出）。命中 DTO 时给 $ref
	// （原版同样把 StreamingResponseBody、SseEmitter 引用成组件）。
	if known != nil {
		if sch := javaSchemaKnown(t, known); sch["$ref"] != nil {
			return sch, "", nil
		}
	}
	return map[string]any{"type": "object", "description": t}, "", nil
}

// responseDataSchema 生成信封 data 的 schema（Object / ? / void ⇒ 空 schema，同原版）。
func responseDataSchema(inner string, known map[string]bool) map[string]any {
	switch strings.TrimSpace(inner) {
	case "", "?", "Object", "void", "Void":
		return map[string]any{}
	}
	return javaSchemaKnown(inner, known)
}

// flattenJavaTypeName 把 Java 泛型类型压成 springdoc 的扁平名：
//
//	Map<String, Object>            ⇒ MapStringObject
//	List<HelmChartRepo>            ⇒ ListHelmChartRepo
//	KuboardPage<KuboardCluster>    ⇒ KubuddyPageKubuddyCluster（品牌随仓改）
//
// 名字要与 components.schemas 的 key 对得上，所以 DTO 走 IDL 里的实名。
func flattenJavaTypeName(javaType string, known map[string]bool) string {
	t := strings.TrimSpace(javaType)
	if t == "" || t == "?" {
		return ""
	}
	for _, wrapper := range []string{"ResponseEntity", "Optional"} {
		if inner, ok := typeArg(t, wrapper); ok {
			return flattenJavaTypeName(inner, known)
		}
	}
	if body, ok := genericBody(t, "KuboardResponse"); ok {
		return "KubuddyResponse" + flattenJavaTypeName(body, known)
	}
	if i := strings.Index(t, "<"); i > 0 && strings.HasSuffix(t, ">") {
		var sb strings.Builder
		sb.WriteString(flattenSimpleName(t[:i]))
		for _, part := range splitTypeArgs(t[i+1 : len(t)-1]) {
			sb.WriteString(flattenJavaTypeName(part, known))
		}
		return sb.String()
	}
	if name, ok := resolveStructName(t, known); ok {
		return name
	}
	return flattenSimpleName(t)
}

func flattenSimpleName(name string) string {
	name = strings.TrimSpace(name)
	if i := strings.LastIndex(name, "."); i >= 0 {
		name = name[i+1:]
	}
	if name == "void" {
		return "Void"
	}
	return strings.ReplaceAll(name, "Kuboard", "Kubuddy")
}

// requestBodySchema 由 binding=json 的字段生成请求体 schema。
func requestBodySchema(fields []swaggerField) map[string]any {
	return requestBodySchemaKnown(fields, nil)
}

// requestBodySchemaFor 优先用「单个 @RequestBody 的 DTO」直接 $ref，
// 与原版 springdoc 一致；没有 DTO 类型时才回落到按字段拼 inline schema。
func requestBodySchemaFor(r swaggerRoute, known map[string]bool) map[string]any {
	if known != nil && r.RequestBodyType != "" {
		if name, ok := resolveStructName(r.RequestBodyType, known); ok {
			return map[string]any{"$ref": "#/components/schemas/" + name}
		}
	}
	return requestBodySchemaKnown(r.Fields, known)
}

func requestBodySchemaKnown(fields []swaggerField, known map[string]bool) map[string]any {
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
		sch := javaSchemaKnown(f.JavaType, known)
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
		props[name] = javaSchemaKnown(f.JavaType, known)
	}
	return map[string]any{"type": "object", "properties": props}
}

// BuildSwaggerDocs 由路由元数据生成 OpenAPI 文档（无 DTO 模型）。
func BuildSwaggerDocs(metaBytes []byte) (map[string]any, map[string]map[string]any, []swaggerGroup, error) {
	return BuildSwaggerDocsWithSchemas(metaBytes, nil)
}

// BuildSwaggerDocsWithSchemas 在路由元数据之外，额外把 IDL 结构体展开成
// components.schemas，并让命中类型的参数/请求体/响应落成 $ref（与 springdoc 的 DTO 反射等价）。
func BuildSwaggerDocsWithSchemas(metaBytes []byte, structs map[string]thriftStruct) (map[string]any, map[string]map[string]any, []swaggerGroup, error) {
	var meta swaggerMeta
	if err := json.Unmarshal(metaBytes, &meta); err != nil {
		return nil, nil, nil, fmt.Errorf("解析路由元数据失败: %w", err)
	}

	var known map[string]bool
	var schemas map[string]any
	if len(structs) > 0 {
		// known 与 components.schemas 必须同口径（thriftKnownSet 排除 _req 参数集合），
		// 否则会产生指向不存在 schema 的悬空 $ref。
		known = thriftKnownSet(structs)
		schemas = buildComponentSchemas(structs)
	}

	pathsAll := map[string]any{}
	pathsByGroup := map[string]map[string]any{}
	seenGroup := map[string]bool{}
	// 具名信封（KubuddyResponse<T>）在遍历路由时按需登记，最后并进 components.schemas
	envelopes := map[string]any{}

	// operationId：用 Java 方法名；重名时按 springdoc 规则加 _2/_3…
	// （实测原版两个 Controller 都有 logout ⇒ logout 与 logout_2）
	opIDCount := map[string]int{}

	// 文档内 tag 的顺序与说明（全量文档用 tagOrder；分组文档用 groupTags）
	tagDesc := map[string]string{}
	tagOrder := []string{}
	groupTags := map[string][]string{}

	// 分页包装要先扫一遍类型串：javaSchemaKnown 只在名字已登记时给 $ref，
	// 所以不能等到构建 paths 时再发现。
	if known != nil {
		pageSeen := map[string]bool{}
		for _, r := range meta.Routes {
			collectPageSchemas(r.ReturnType, known, envelopes, pageSeen)
			for _, f := range r.Fields {
				collectPageSchemas(f.JavaType, known, envelopes, pageSeen)
			}
		}
	}

	for _, r := range meta.Routes {
		if r.HertzPath == "" || r.HTTPMethod == "" {
			continue
		}
		method := strings.ToLower(r.HTTPMethod)
		if !includeRoute(r.HertzPath, method) {
			continue
		}

		key := groupOf(r.HertzPath)
		// tag 用 @Tag 的名字（原版 34 个 Controller 名），没有注解时退回 Controller 名。
		// 注意 tag 与 group 是两个维度：group 决定 /v3/api-docs/{group} 这 14 个文档，
		// tag 是文档内的分组标题。
		tagName := r.TagName
		if tagName == "" {
			// 没有 @Tag 时 springdoc 用类名的 kebab-case
			// （McpResourceSubscriptionSseController ⇒ mcp-resource-subscription-sse-controller）
			tagName = kebabCase(r.Controller)
		}
		if tagName == "" {
			tagName = key
		}
		// 只有**显式 @Tag 声明过**的才进 tags 数组：原版对无注解的控制器只在
		// operation 上用 kebab 默认名，并不把它登记到 tags（实测 34 个 vs 35 个用法）
		if r.TagName != "" {
			if _, seen := tagDesc[r.TagName]; !seen {
				tagDesc[r.TagName] = r.TagDesc
				tagOrder = append(tagOrder, r.TagName)
			}
			groupTags[key] = appendUniq(groupTags[key], r.TagName)
		}
		requiredSet := map[string]bool{}
		for _, q := range r.RequiredQuery {
			requiredSet[q] = true
		}
		for _, q := range r.NotEmptyQuery {
			requiredSet[q] = true
		}

		// operationId 用 **Java 方法名**（原版 springdoc 就这样，175 个全局唯一）；
		// summary/description 只在 @Operation 里写过时才输出（原版不是每个操作都有）；
		// 操作级不写 security —— 原版把鉴权放在顶层 security。
		opID := r.JavaMethod
		if opID == "" {
			opID = strings.ToLower(r.HTTPMethod)
		}
		opIDCount[opID]++
		// 原版的冲突编号从 1 开始：logout / logout_1 / logout_2
		if n := opIDCount[opID]; n > 1 {
			opID = fmt.Sprintf("%s_%d", opID, n-1)
		}
		op := map[string]any{
			"tags":        []string{tagName},
			"operationId": opID,
		}
		if r.Summary != "" {
			op["summary"] = r.Summary
		}
		if r.Description != "" {
			op["description"] = r.Description
		}
		if r.Deprecated {
			op["deprecated"] = true
		}
		if params := swaggerParamsKnown(r.Fields, requiredSet, known); len(params) > 0 {
			op["parameters"] = params
		}
		if body := requestBodySchemaFor(r, known); body != nil {
			op["requestBody"] = map[string]any{
				"required": true,
				"content":  map[string]any{"application/json": map[string]any{"schema": body}},
			}
		}
		if respSchema, wrapName, wrapSchema := responseSchemaNamed(r.ReturnType, known); respSchema != nil {
			if wrapName != "" {
				envelopes[wrapName] = wrapSchema
			}
			op["responses"] = map[string]any{
				"200": map[string]any{
					"description": "OK",
					"content":     swaggerContent(respSchema, wrapName != ""),
				},
			}
		} else {
			op["responses"] = map[string]any{"200": map[string]any{"description": "OK"}}
		}
		if r.Has500 {
			// 原版 @ApiResponse(responseCode="500") 的形态：文案固定 + 裸信封 $ref
			if resps, ok := op["responses"].(map[string]any); ok {
				resps["500"] = map[string]any{
					"description": "返回码不等于200，查看失败",
					"content": swaggerContent(
						map[string]any{"$ref": "#/components/schemas/KubuddyResponse"}, true),
				}
			}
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
	for _, k := range keys {
		groups = append(groups, swaggerGroup{Key: k, Name: groupNameOf(k)})
	}

	// 文档内 tag 项（原版 34 个 Controller 名 + @Tag 的中文说明）。
	// 注意 tag 与 group 是两层：group 决定 /v3/api-docs/{group} 的 14 个文档，
	// 其显示名仍是中文（swagger-config 的 urls[].name）；tag 是文档内的分组标题。
	tagItems := func(names []string) []any {
		out := make([]any, 0, len(names))
		for _, n := range names {
			it := map[string]any{"name": n}
			if d := tagDesc[n]; d != "" {
				it["description"] = d
			}
			out = append(out, it)
		}
		return out
	}

	wrap := func(paths map[string]any, names []string) map[string]any {
		return map[string]any{
			"openapi": "3.1.0",
			"info": map[string]any{
				"title":       "KuBuddy V4",
				"description": "KuBuddy V4 的接口",
				"version":     "v4.0.0",
			},
			"servers":  []any{map[string]any{"url": "/"}},
			"security": []any{map[string]any{"bearerAuth": []any{}}},
			"tags":     tagItems(names),
			"paths":    paths,
			"components": func() map[string]any {
				comps := map[string]any{
					"securitySchemes": map[string]any{
						"bearerAuth": map[string]any{
							"type": "http", "scheme": "bearer", "bearerFormat": "JWT",
						},
						// 原版还声明了 AccessKey 认证（请求头 Kb-Access-Key）
						"apiKeyAuth": map[string]any{
							"type": "apiKey", "name": "Kb-Access-Key", "in": "header",
						},
					},
				}
				if len(schemas) > 0 {
					comps["schemas"] = schemas
				}
				return comps
			}(),
		}
	}

	// 信封 schema 并入 components.schemas。IDL 里若已有同名 DTO 则以 IDL 为准
	// （理论上不会重名：IDL 只有 Kubuddy* 业务结构体，没有 KubuddyResponse*）。
	if schemas != nil {
		for name, sch := range envelopes {
			if _, exists := schemas[name]; !exists {
				schemas[name] = sch
			}
		}
		// 只保留「从 paths 可达」的 schema：原版 springdoc 的输出就是闭包封闭的
		// （284 个全部可达）。IDL 里会混进泛型基类（KubuddyPage/KubuddyObject）与
		// 从未被引用的类（CdRequest），不过滤就比原版多。
		// 请求体现在都是 $ref，所以不存在「内联 DTO 被误裁」的问题。
		schemas = pruneSchemasToClosure(schemas, pathsAll)
	}

	tagOrder = sortTagsByOrder(tagOrder)
	for k, v := range groupTags {
		groupTags[k] = sortTagsByOrder(v)
	}

	all := wrap(pathsAll, tagOrder)
	byGroup := make(map[string]map[string]any, len(pathsByGroup))
	for k, v := range pathsByGroup {
		byGroup[k] = wrap(v, groupTags[k])
	}
	return all, byGroup, groups, nil
}

// pruneSchemasToClosure 只留下从 paths 的 $ref 出发、递归可达的 schema。
//
// 递归是必须的：DTO 常作为另一个 DTO 的字段出现（KubuddyRole.status → KubuddyStatusString）。
func pruneSchemasToClosure(schemas map[string]any, paths map[string]any) map[string]any {
	refsOf := func(v any, out map[string]bool) {
		var walk func(any)
		walk = func(x any) {
			switch t := x.(type) {
			case map[string]any:
				if r, ok := t["$ref"].(string); ok && strings.HasPrefix(r, "#/components/schemas/") {
					out[strings.TrimPrefix(r, "#/components/schemas/")] = true
				}
				for _, vv := range t {
					walk(vv)
				}
			case []any:
				for _, vv := range t {
					walk(vv)
				}
			}
		}
		walk(v)
	}

	keep := map[string]bool{}
	queue := []string{}
	seed := map[string]bool{}
	refsOf(paths, seed)
	for n := range seed {
		queue = append(queue, n)
	}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		if keep[n] {
			continue
		}
		sch, ok := schemas[n]
		if !ok {
			continue
		}
		keep[n] = true
		next := map[string]bool{}
		refsOf(sch, next)
		for m := range next {
			if !keep[m] {
				queue = append(queue, m)
			}
		}
	}
	out := make(map[string]any, len(keep))
	for n := range keep {
		out[n] = schemas[n]
	}
	return out
}

// swaggerTagOrder 是文档内 tag 的**展示顺序**，取自原版 /v3/api-docs 实测。
//
// 为什么需要显式排一次：springdoc 的 tags 顺序由 Spring 容器的扫描/注册顺序决定，
// 反编译源码里没有这个信息，无法推导（原版既不是字母序、也不是路径出现序）。
// 未列出的 tag（将来新增的 Controller）按出现顺序排在末尾。
var swaggerTagOrder = []string{
	"Login",
	"K8sResource",
	"PodDebugContainer",
	"ClusterCache",
	"AuthorityOption",
	"AuditEvent",
	"Anonymous",
	"Group",
	"容器文件上传",
	"License",
	"LoginMfa",
	"K8sCapability",
	"UserGroup",
	"LoginUserKeySecret",
	"容器文件下载",
	"Cluster",
	"Helm",
	"ClusterKubernetesApiProxy",
	"NodeShell",
	"CdApi",
	"ClusterCacheExport",
	"OIDC Back-Channel Logout",
	"OIDC",
	"ClusterKuboardProxy",
	"SystemConfig",
	"Role",
	"Diagnostics",
	"GroupRole",
	"Backup",
	"User",
	"HelmMarket",
	"ListK8sNodes",
	"OIDC Silent Refresh",
	"ChangePlan",
}

// sortTagsByOrder 按 swaggerTagOrder 排序（未列出的保持原相对顺序、排在后面）。
func sortTagsByOrder(names []string) []string {
	idx := make(map[string]int, len(swaggerTagOrder))
	for i, n := range swaggerTagOrder {
		idx[n] = i
	}
	out := append([]string(nil), names...)
	sort.SliceStable(out, func(i, j int) bool {
		ai, ok1 := idx[out[i]]
		bi, ok2 := idx[out[j]]
		switch {
		case ok1 && ok2:
			return ai < bi
		case ok1:
			return true
		case ok2:
			return false
		}
		return false
	})
	return out
}

// kebabCase 把驼峰类名转成 kebab-case（springdoc 对无 @Tag 控制器的默认 tag 名）。
func kebabCase(s string) string {
	var b strings.Builder
	for i, r := range s {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r + 32)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// appendUniq 保序追加（不存在时才加）。
func appendUniq(list []string, v string) []string {
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}

// swaggerContent 还原原版 springdoc 的 content 形态（实测）：
//
//   - 信封响应（KuboardResponse<T>）⇒ 两种 charset 写法各一份，内容相同
//     （"application/json;charset=UTF-8" 与 "application/json; charset=UTF-8"）
//   - 其余（流 / 字节 / Map 直出）  ⇒ "*/*"
//
// 统一写 application/json 时，按原版契约取文档的客户端会匹配不到。
func swaggerContent(schema map[string]any, isEnvelope bool) map[string]any {
	body := map[string]any{"schema": schema}
	if !isEnvelope {
		return map[string]any{"*/*": body}
	}
	return map[string]any{
		"application/json;charset=UTF-8":  body,
		"application/json; charset=UTF-8": body,
	}
}

// swaggerParams 把字段清单转成 OpenAPI 参数数组（query / path / header）。
//
// json 绑定不进参数（它属于 requestBody）；同一 in+name 只保留一次。
func swaggerParams(fields []swaggerField, required map[string]bool) []any {
	return swaggerParamsKnown(fields, required, nil)
}

func swaggerParamsKnown(fields []swaggerField, required map[string]bool, known map[string]bool) []any {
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
			"schema": javaSchemaKnown(f.JavaType, known),
		}
		if f.Description != "" {
			p["description"] = f.Description
		}
		// in=path 必填是 OpenAPI 的硬性要求
		p["required"] = in == "path" || required[name] || f.NotEmpty || f.Required
		params = append(params, p)
	}
	return params
}

func (s *Services) loadSwagger() {
	swaggerOnce.Do(func() {
		// 结构体解析失败不阻断文档：退化成「只有类型名」的版本，并把原因记在日志外
		// （swaggerErr 仅用于元数据解析失败——那意味着整个文档不可用）。
		structs, _, err := ParseThriftStructs(idl.ThriftFS)
		if err != nil {
			structs = nil
		}
		swaggerAllDoc, swaggerByGrp, swaggerGroups, swaggerErr = BuildSwaggerDocsWithSchemas(idl.RoutesMeta, structs)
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
