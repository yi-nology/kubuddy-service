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
//   - 元数据里每条 /api/ 标准方法路由都要进文档（不静默丢接口）；
//   - 路径必须转成 OpenAPI 形态（:id ⇒ {id}）；
//   - 参数要带**类型与必填性**（Swagger UI 的输入框与「Try it out」都依赖它）；
//   - json 绑定进 requestBody、不进 parameters；
//   - 分组文档只含本组路径、分组顺序稳定。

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

	want := map[string]bool{}
	for _, r := range meta.Routes {
		m := strings.ToLower(r.HTTPMethod)
		// 与实现共用 includeRoute：测试若自带一份过滤条件，两边漂移就查不出
		// 「接口被静默丢弃」（/api/ 与非 /api/ 的真实路由都要覆盖）。
		if !includeRoute(r.HertzPath, m) {
			continue
		}
		want[openAPIPath(r.HertzPath)+" "+m] = true
	}
	if ops != len(want) {
		t.Fatalf("操作数 %d ≠ 期望 %d（有 /api/ 接口被静默丢弃或重复）", ops, len(want))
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
	validMethods := map[string]bool{
		"delete": true, "get": true, "head": true, "options": true,
		"patch": true, "post": true, "put": true,
	}
	paths := all["paths"].(map[string]any)
	for p, item := range paths {
		if strings.Contains(p, ":") {
			t.Fatalf("路径未转换（仍是 hertz 的 :param 形态）: %s", p)
		}
		// 真实业务路由（/api/ 与 /k8s-*、/mcp-subscriptions/*）可以进文档，
		// 但 SPA 兜底与通配转发不行 —— 那不是可枚举接口，且 ANY 方法会让文档非法。
		if !includeRoute(strings.ReplaceAll(p, "{", ":"), "get") {
			if !strings.HasPrefix(p, "/api/") && !strings.HasPrefix(p, "/k8s-") && !strings.HasPrefix(p, "/mcp-subscriptions/") {
				t.Fatalf("Spa 兜底/无关路径混入文档: %s", p)
			}
		}
		if strings.Contains(p, "*") {
			// 唯一允许的通配是 /k8s-api/{clusterId}/**（原版同形）
			if p != "/k8s-api/{clusterId}/**" {
				t.Fatalf("通配路径混入文档: %s", p)
			}
		}
		for m := range item.(map[string]any) {
			if !validMethods[m] {
				t.Fatalf("非法 HTTP 方法键 %q（路径 %s）—— Swagger UI 会解析失败", m, p)
			}
		}
	}
}

// 参数必须带类型与必填性 —— 否则 Swagger UI 里全是 string 输入框、且不知道哪个必填。
func TestSwaggerParametersCarryTypesAndRequired(t *testing.T) {
	meta := decodeMeta(t)
	all, _, _, err := BuildSwaggerDocs(idl.RoutesMeta)
	if err != nil {
		t.Fatal(err)
	}
	paths := all["paths"].(map[string]any)

	// 以 audit-event 列表为例：pageNum 是 int（非必填）、startTime 在 required_query 里（必填）
	var target map[string]any
	var src swaggerRoute
	for _, r := range meta.Routes {
		if r.HertzPath == "/api/audit.kuboard.cn/v4/audit-event" && strings.EqualFold(r.HTTPMethod, "GET") {
			src = r
			target, _ = paths["/api/audit.kuboard.cn/v4/audit-event"].(map[string]any)
			break
		}
	}
	if target == nil {
		t.Fatal("找不到 audit-event 列表接口，元数据可能变了")
	}
	op := target["get"].(map[string]any)
	params, _ := op["parameters"].([]any)
	if len(params) == 0 {
		t.Fatal("列表接口没有 parameters，文档不可用")
	}
	seen := map[string]map[string]any{}
	for _, p := range params {
		pm := p.(map[string]any)
		seen[pm["name"].(string)] = pm
	}
	pageNum, ok := seen["pageNum"]
	if !ok {
		t.Fatalf("缺少 pageNum 参数（现有 %v）", keysOf(seen))
	}
	if sch := pageNum["schema"].(map[string]any); sch["type"] != "integer" {
		t.Fatalf("pageNum 类型应为 integer，实际 %v", sch["type"])
	}
	if pageNum["required"] == true {
		t.Fatal("pageNum 不应是必填")
	}
	if strings.Contains(strings.Join(src.RequiredQuery, ","), "startTime") {
		st, ok := seen["startTime"]
		if !ok {
			t.Fatal("required_query 里的 startTime 没进 parameters")
		}
		if st["required"] != true {
			t.Fatal("startTime 应标记为 required")
		}
	}
}

// json 绑定进 requestBody，不能混进 parameters（否则 Swagger UI 会出现错误的查询框）。
func TestSwaggerJSONBindingGoesToRequestBody(t *testing.T) {
	all, _, _, err := BuildSwaggerDocs(idl.RoutesMeta)
	if err != nil {
		t.Fatal(err)
	}
	paths := all["paths"].(map[string]any)
	item, ok := paths["/api/health.kuboard.cn/v4/diagnostics/actions"].(map[string]any)
	if !ok {
		t.Skip("该接口不在元数据里")
	}
	op := item["post"].(map[string]any)
	if _, ok := op["requestBody"]; !ok {
		t.Fatal("带 @RequestBody 的 POST 没有 requestBody")
	}
	if params, ok := op["parameters"].([]any); ok {
		for _, p := range params {
			if p.(map[string]any)["name"] == "body" {
				t.Fatal("json 绑定的 body 混进了 parameters")
			}
		}
	}
}

// operationId 必须全局唯一（OpenAPI 硬性要求），且用 Java 方法名（对齐原版 springdoc）。
func TestSwaggerOperationIDsUnique(t *testing.T) {
	all, _, _, err := BuildSwaggerDocs(idl.RoutesMeta)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for path, item := range all["paths"].(map[string]any) {
		for m, opx := range item.(map[string]any) {
			op, _ := opx.(map[string]any)
			oid, _ := op["operationId"].(string)
			if oid == "" {
				t.Fatalf("%s %s 缺 operationId", m, path)
			}
			if prev, ok := seen[oid]; ok {
				t.Fatalf("operationId %q 重复（%s 与 %s）", oid, prev, path)
			}
			seen[oid] = path
		}
	}
	if len(seen) < 100 {
		t.Fatalf("operationId 只有 %d 个，接口没收全", len(seen))
	}
}

func TestSwaggerResponseUsesEnvelope(t *testing.T) {
	sch := responseSchema("KuboardResponse<String>")
	if sch == nil {
		t.Fatal("KuboardResponse 应生成 schema")
	}
	props, _ := sch["properties"].(map[string]any)
	// 信封字段必须与 pkg/response 的 json tag 全量对齐：曾漏掉 exception / warnings，
	// 文档比真实响应少字段（原版 springdoc 反射出来是 6 个字段）。
	for _, k := range []string{"code", "data", "message", "timestamp", "exception", "warnings"} {
		if _, ok := props[k]; !ok {
			t.Fatalf("信封缺少字段 %s", k)
		}
	}
	req, _ := sch["required"].([]any)
	if len(req) != 4 {
		t.Fatalf("信封 required 应有 4 项（code/data/message/timestamp），实际 %v", req)
	}
	if data := props["data"].(map[string]any); data["type"] != "string" {
		t.Fatalf("data 类型应来自泛型参数，实际 %v", data["type"])
	}
	if responseSchema("void") != nil {
		t.Fatal("void 不应产出响应体")
	}
}

func TestJavaSchemaMapping(t *testing.T) {
	cases := map[string]string{
		"String":              "string",
		"int":                 "integer",
		"Integer":             "integer",
		"boolean":             "boolean",
		"Date":                "string",
		"byte[]":              "string",
		"List<String>":        "array",
		"Set<String>":         "array",
		"Map<String, Object>": "object",
		"KuboardUserSpec":     "object",
		"WorkloadKindEnum":    "string",
	}
	for in, want := range cases {
		if got := javaSchema(in)["type"]; got != want {
			t.Fatalf("javaSchema(%q).type = %v, 期望 %v", in, got, want)
		}
	}
	if items, ok := javaSchema("List<int>")["items"].(map[string]any); !ok || items["type"] != "integer" {
		t.Fatal("List<int> 的元素类型没递归映射")
	}
}

func TestBuildSwaggerGroupDocsAreFiltered(t *testing.T) {
	_, byGroup, groups, err := BuildSwaggerDocs(idl.RoutesMeta)
	if err != nil {
		t.Fatal(err)
	}
	// 分组文档（/v3/api-docs/{group}）按**域**过滤；文档内 tag 是 Controller 名
	// （@Tag），与 group key 不是一回事 —— 所以这里校验「路径归属该组」，
	// 并顺带保证 tags 非空且都在该分组自己的 tags 声明里。
	for _, g := range groups {
		doc := byGroup[g.Key]
		declared := map[string]bool{}
		for _, tAny := range doc["tags"].([]any) {
			if tn, ok := tAny.(map[string]any)["name"].(string); ok {
				declared[tn] = true
			}
		}
		paths := doc["paths"].(map[string]any)
		for p, item := range paths {
			if groupOf(strings.ReplaceAll(p, "{", ":")) != g.Key {
				t.Fatalf("分组 %s 的文档里混入了别组路径: %s", g.Key, p)
			}
			for _, opAny := range item.(map[string]any) {
				op := opAny.(map[string]any)
				tags, _ := op["tags"].([]string)
				if len(tags) != 1 {
					t.Fatalf("%s 的操作 tags 应恰好 1 个: %v", p, tags)
				}
				if len(declared) > 0 && !declared[tags[0]] && !strings.Contains(tags[0], "-") {
					t.Fatalf("分组 %s 的操作 tag %q 未在文档 tags 里声明", g.Key, tags[0])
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

func keysOf(m map[string]map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
