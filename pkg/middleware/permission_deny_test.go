package middleware

// 403「权限不足」响应体形态的对拍钉测（43 集群对拍差异 D-9）。
//
// 参照物：43 上活着的原版（kb-orig，登录页版本号 v4.3.7.1，2026-12-05 重建后的构建）。
// 原版活体实测（2026-12-07 16:24，POST /api/cluster.kuboard.cn/v4/cluster，匿名）：
//
//	HTTP/1.1 403
//	Content-Type: application/json;charset=utf-8
//	Content-Length: 384
//	{"message":"你的账号没有执行此操作的权限。需要「Kuboard 作用域」的 cluster.kuboard.cn / cluster / create 权限，请联系管理员在「认证管理 → 角色」中为你的角色添加。",
//	 "code":403,
//	 "data":{"required":{"scopeType":"kuboard","apiGroup":"cluster.kuboard.cn","resource":"cluster","verb":"create"}},
//	 "timestamp":"2026-12-07T16:24:31.544+08:00"}
//
// 复刻端把「Kuboard 作用域」换成本产品名「KuBuddy 作用域」（品牌口径差异，不算缺陷）。
//
// 变异验证：把 contract.go 里 /api/ 分支的 renderPermissionDenied(...) 换回旧的
// 「用户[X]没有权限对接口分组[…]…」渲染（或让 permissionDeniedMessage 返回旧文案）
// ⇒ 本用例必红。

import (
	"regexp"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
)

// denyCtx 造一个「匿名写请求」上下文。
func denyCtx(method, path string) *app.RequestContext {
	c := app.NewContext(0)
	c.Request.SetMethod(method)
	c.Request.SetRequestURI(path)
	return c
}

// TestPermissionDeniedBodyShape 钉住 403 权限不足的响应体形态（文案 + data.required + 键序）。
func TestPermissionDeniedBodyShape(t *testing.T) {
	cases := []struct {
		method, path, group, resource, verb string
	}{
		{"POST", "/api/cluster.kuboard.cn/v4/cluster", "cluster.kuboard.cn", "cluster", "create"},
		{"PUT", "/api/cluster.kuboard.cn/v4/cluster", "cluster.kuboard.cn", "cluster", "update"},
		{"PATCH", "/api/cluster.kuboard.cn/v4/cluster", "cluster.kuboard.cn", "cluster", "update"},
		{"DELETE", "/api/cluster.kuboard.cn/v4/cluster", "cluster.kuboard.cn", "cluster", "delete"},
		{"POST", "/api/login.kuboard.cn/v4/user-key-secret", "login.kuboard.cn", "user-key-secret", "create"},
		{"POST", "/api/zzz.kuboard.cn/v4/x", "zzz.kuboard.cn", "x", "create"},
	}
	for _, tc := range cases {
		c := denyCtx(tc.method, tc.path)
		deniedRender(c, tc.path, tc.method, "")

		if got := c.Response.StatusCode(); got != 403 {
			t.Fatalf("%s %s ⇒ status=%d，期望 403", tc.method, tc.path, got)
		}
		if ct := string(c.Response.Header.Peek("Content-Type")); ct != "application/json;charset=utf-8" {
			t.Fatalf("%s %s ⇒ CT=%q", tc.method, tc.path, ct)
		}
		body := string(c.Response.Body())

		wantMsg := "你的账号没有执行此操作的权限。需要「KuBuddy 作用域」的 " +
			tc.group + " / " + tc.resource + " / " + tc.verb +
			" 权限，请联系管理员在「认证管理 → 角色」中为你的角色添加。"
		if !strings.Contains(body, `"message":"`+wantMsg+`"`) {
			t.Fatalf("%s %s ⇒ 文案不符，body=%s", tc.method, tc.path, body)
		}
		// data.required：字段集与键序逐字对齐原版。
		wantData := `"data":{"required":{"scopeType":"kuboard","apiGroup":"` + tc.group +
			`","resource":"` + tc.resource + `","verb":"` + tc.verb + `"}}`
		if !strings.Contains(body, wantData) {
			t.Fatalf("%s %s ⇒ data.required 不符，body=%s", tc.method, tc.path, body)
		}
		// 键序：message → code → data → timestamp（KuboardResponse 声明序）。
		mi := strings.Index(body, `"message"`)
		ci := strings.Index(body, `"code"`)
		di := strings.Index(body, `"data"`)
		ti := strings.Index(body, `"timestamp"`)
		if mi >= ci || ci >= di || di >= ti {
			t.Fatalf("%s %s ⇒ 键序不符 message=%d code=%d data=%d timestamp=%d（body=%s）",
				tc.method, tc.path, mi, ci, di, ti, body)
		}
		// 旧文案必须消失（否则说明还留着 12-05 之前的形态）。
		if strings.Contains(body, "没有权限对接口分组") || strings.Contains(body, "没有权限对集群") {
			t.Fatalf("%s %s ⇒ 仍带旧文案，body=%s", tc.method, tc.path, body)
		}
	}
}

// TestPermissionDeniedNoUsername 权限提示不再带用户名（匿名与登录用户同形态）。
func TestPermissionDeniedNoUsername(t *testing.T) {
	const p = "/api/cluster.kuboard.cn/v4/cluster"
	anon := denyCtx("POST", p)
	deniedRender(anon, p, "POST", "")
	named := denyCtx("POST", p)
	deniedRender(named, p, "POST", "zhangyi")

	// timestamp 每次渲染取当前时间（毫秒级），两次渲染必然可能相差 1ms ⇒
	// 比较前归一化，否则该用例在毫秒边界上随机失败（CI 抖动源）。
	stripTs := regexp.MustCompile(`"timestamp":"[^"]*"`)
	norm := func(raw []byte) string {
		return stripTs.ReplaceAllString(string(raw), `"timestamp":""`)
	}
	if a, b := norm(anon.Response.Body()), norm(named.Response.Body()); a != b {
		t.Fatalf("匿名与具名请求的 403 体应一致：\n%s\n%s", a, b)
	}
	if strings.Contains(string(anon.Response.Body()), "unkownUser") {
		t.Fatalf("权限提示不应带用户名：%s", string(anon.Response.Body()))
	}
}

// TestPermissionDeniedMessageUnit 钉住文案模板本身（含品牌口径的展示名）。
func TestPermissionDeniedMessageUnit(t *testing.T) {
	got := permissionDeniedMessage("kuboard", "cluster.kuboard.cn", "cluster", "create", "", "")
	want := "你的账号没有执行此操作的权限。需要「KuBuddy 作用域」的 cluster.kuboard.cn / cluster / create 权限，请联系管理员在「认证管理 → 角色」中为你的角色添加。"
	if got != want {
		t.Fatalf("文案不符：\n got=%s\nwant=%s", got, want)
	}
}

// TestPermissionDeniedClusterNamespaceScopes 钉住 cluster / namespace 两种作用域的
// 403 新形态（2026-12-17 43 原版 30895 活体实测样本；文案与 data.required 均逐字对齐，
// 核心组 apiGroup 原版写作 "api"、非核心组写实际 group）。
func TestPermissionDeniedClusterNamespaceScopes(t *testing.T) {
	const cid = "a2mrz71m66f4"
	cases := []struct {
		method, path, wantMsg, wantData string
	}{
		{
			"POST", "/k8s-api/" + cid + "/api/v1/nodes",
			"你的账号没有执行此操作的权限。需要「集群（" + cid + "）作用域」的 api / nodes / create 权限，请联系管理员在「认证管理 → 角色」中为你的角色添加。",
			`"data":{"required":{"scopeType":"cluster","apiGroup":"api","resource":"nodes","verb":"create","cluster":"` + cid + `"}}`,
		},
		{
			"PATCH", "/k8s-api/" + cid + "/api/v1/nodes",
			"你的账号没有执行此操作的权限。需要「集群（" + cid + "）作用域」的 api / nodes / update 权限，请联系管理员在「认证管理 → 角色」中为你的角色添加。",
			`"data":{"required":{"scopeType":"cluster","apiGroup":"api","resource":"nodes","verb":"update","cluster":"` + cid + `"}}`,
		},
		{
			"DELETE", "/k8s-api/" + cid + "/api/v1/nodes/ubuntu-2404-k3s-master01",
			"你的账号没有执行此操作的权限。需要「集群（" + cid + "）作用域」的 api / nodes / delete 权限，请联系管理员在「认证管理 → 角色」中为你的角色添加。",
			`"data":{"required":{"scopeType":"cluster","apiGroup":"api","resource":"nodes","verb":"delete","cluster":"` + cid + `"}}`,
		},
		{
			"POST", "/k8s-api/" + cid + "/apis/rbac.authorization.k8s.io/v1/clusterroles",
			"你的账号没有执行此操作的权限。需要「集群（" + cid + "）作用域」的 rbac.authorization.k8s.io / clusterroles / create 权限，请联系管理员在「认证管理 → 角色」中为你的角色添加。",
			`"data":{"required":{"scopeType":"cluster","apiGroup":"rbac.authorization.k8s.io","resource":"clusterroles","verb":"create","cluster":"` + cid + `"}}`,
		},
		{
			"POST", "/k8s-api/" + cid + "/api/v1/namespaces/kuboard/pods",
			"你的账号没有执行此操作的权限。需要「名称空间（" + cid + " / kuboard）作用域」的 api / pods / create 权限，请联系管理员在「认证管理 → 角色」中为你的角色添加。",
			`"data":{"required":{"scopeType":"namespace","apiGroup":"api","resource":"pods","verb":"create","cluster":"` + cid + `","namespace":"kuboard"}}`,
		},
		{
			"PUT", "/k8s-api/" + cid + "/apis/apps/v1/namespaces/kuboard/deployments",
			"你的账号没有执行此操作的权限。需要「名称空间（" + cid + " / kuboard）作用域」的 apps / deployments / update 权限，请联系管理员在「认证管理 → 角色」中为你的角色添加。",
			`"data":{"required":{"scopeType":"namespace","apiGroup":"apps","resource":"deployments","verb":"update","cluster":"` + cid + `","namespace":"kuboard"}}`,
		},
		{
			"DELETE", "/k8s-api/" + cid + "/api/v1/namespaces/kuboard/pods/mypod",
			"你的账号没有执行此操作的权限。需要「名称空间（" + cid + " / kuboard）作用域」的 api / pods / delete 权限，请联系管理员在「认证管理 → 角色」中为你的角色添加。",
			`"data":{"required":{"scopeType":"namespace","apiGroup":"api","resource":"pods","verb":"delete","cluster":"` + cid + `","namespace":"kuboard"}}`,
		},
		{
			"POST", "/k8s-proxy/" + cid + "/apis/apps/v1/namespaces/kuboard/deployments",
			"你的账号没有执行此操作的权限。需要「名称空间（" + cid + " / kuboard）作用域」的 apps / deployments / create 权限，请联系管理员在「认证管理 → 角色」中为你的角色添加。",
			`"data":{"required":{"scopeType":"namespace","apiGroup":"apps","resource":"deployments","verb":"create","cluster":"` + cid + `","namespace":"kuboard"}}`,
		},
	}
	for _, tc := range cases {
		c := denyCtx(tc.method, tc.path)
		deniedRender(c, tc.path, tc.method, "")
		if got := c.Response.StatusCode(); got != 403 {
			t.Fatalf("%s %s ⇒ status=%d，期望 403", tc.method, tc.path, got)
		}
		if ct := string(c.Response.Header.Peek("Content-Type")); ct != "application/json;charset=utf-8" {
			t.Fatalf("%s %s ⇒ CT=%q", tc.method, tc.path, ct)
		}
		body := string(c.Response.Body())
		if !strings.Contains(body, `"message":"`+tc.wantMsg+`"`) {
			t.Fatalf("%s %s ⇒ 文案不符，body=%s", tc.method, tc.path, body)
		}
		if !strings.Contains(body, tc.wantData) {
			t.Fatalf("%s %s ⇒ data.required 不符，want=%s body=%s", tc.method, tc.path, tc.wantData, body)
		}
		if strings.Contains(body, "没有权限对集群") || strings.Contains(body, "没有权限对接口分组") || strings.Contains(body, "unkownUser") {
			t.Fatalf("%s %s ⇒ 仍带旧文案/用户名，body=%s", tc.method, tc.path, body)
		}
	}
}
