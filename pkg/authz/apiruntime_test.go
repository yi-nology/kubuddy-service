package authz

import "testing"

// TestAnalyzeK8sApi 钉住 /api/ 域的 URL 分析口径
// （对齐原版 KuboardUrlAnalyzeUtil.analyzePathPatternAtRuntime 的 /api/ 分支）。
//
// 逐条对应原版语义：
//   - 段数 < 5 ⇒ acceptable=false（免抛）
//   - mcp.kuboard.cn + change-plans ⇒ group=mcp.kuboard.cn / resource=plans，
//     且动词口径与通用分支**不同**（POST 带 uid ⇒ update，不带 ⇒ create）
//   - 资源名 cluster-cache ⇒ group 改写为 cluster.kuboard.cn / verb=list
//   - 通用分支：group=第 3 段、resource=第 5 段（段数 >6 时拼 "/第7段"）、
//     containsUid=段数>5 ⇒ GET 带 uid 是 get、不带是 list
func TestAnalyzeK8sApi(t *testing.T) {
	cases := []struct {
		name        string
		method      string
		path        string
		acceptable  bool
		scopeType   ScopeType
		group       string
		resource    string
		containsUID bool
		verb        Verb
	}{
		{"段数不足", "GET", "/api/zzz", false, ScopeKuboard, "", "", false, ""},
		{"段数不足-四段", "GET", "/api/a/b", false, ScopeKuboard, "", "", false, ""},
		// 恰好 5 段：原版判 length < 5 才置 unacceptable ⇒ 5 段走通用分支
		{"恰好五段-走通用分支", "GET", "/api/a/b/c", true, ScopeKuboard, "a", "c", false, VerbList},
		{"通用-列表", "GET", "/api/auth.kuboard.cn/v4/users", true, ScopeKuboard,
			"auth.kuboard.cn", "users", false, VerbList},
		{"通用-带uid", "GET", "/api/auth.kuboard.cn/v4/users/00000000100", true, ScopeKuboard,
			"auth.kuboard.cn", "users", true, VerbGet},
		{"通用-子资源", "GET", "/api/auth.kuboard.cn/v4/users/00000000100/xxx", true, ScopeKuboard,
			"auth.kuboard.cn", "users/xxx", true, VerbGet},
		{"通用-写", "POST", "/api/auth.kuboard.cn/v4/users", true, ScopeKuboard,
			"auth.kuboard.cn", "users", false, VerbCreate},
		{"通用-改", "PUT", "/api/auth.kuboard.cn/v4/users/00000000100", true, ScopeKuboard,
			"auth.kuboard.cn", "users", true, VerbUpdate},
		{"通用-删", "DELETE", "/api/auth.kuboard.cn/v4/users/00000000100", true, ScopeKuboard,
			"auth.kuboard.cn", "users", true, VerbDelete},
		{"cluster-cache特例", "GET", "/api/cluster.kuboard.cn/v4/cluster-cache", true, ScopeKuboard,
			"cluster.kuboard.cn", "cluster-cache", false, VerbList},
		{"cluster-cache特例-分组被改写", "GET", "/api/other.kuboard.cn/v4/cluster-cache", true, ScopeKuboard,
			"cluster.kuboard.cn", "cluster-cache", false, VerbList},
		{"mcp特例-列表", "GET", "/api/mcp.kuboard.cn/v4/change-plans", true, ScopeKuboard,
			"mcp.kuboard.cn", "plans", false, VerbList},
		{"mcp特例-带uid", "GET", "/api/mcp.kuboard.cn/v4/change-plans/abc", true, ScopeKuboard,
			"mcp.kuboard.cn", "plans", true, VerbGet},
		{"mcp特例-创建", "POST", "/api/mcp.kuboard.cn/v4/change-plans", true, ScopeKuboard,
			"mcp.kuboard.cn", "plans", false, VerbCreate},
		{"mcp特例-带uid更新", "POST", "/api/mcp.kuboard.cn/v4/change-plans/abc", true, ScopeKuboard,
			"mcp.kuboard.cn", "plans", true, VerbUpdate},
		{"mcp特例-删除", "DELETE", "/api/mcp.kuboard.cn/v4/change-plans/abc", true, ScopeKuboard,
			"mcp.kuboard.cn", "plans", true, VerbDelete},
		{"mcp特例-改", "PUT", "/api/mcp.kuboard.cn/v4/change-plans/abc", true, ScopeKuboard,
			"mcp.kuboard.cn", "plans", true, VerbUpdate},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := AnalyzeK8sApi(tc.method, tc.path)
			if err != nil {
				t.Fatalf("AnalyzeK8sApi 返回错误: %v", err)
			}
			if got.Acceptable != tc.acceptable {
				t.Errorf("Acceptable = %v, 期望 %v", got.Acceptable, tc.acceptable)
			}
			if tc.acceptable {
				if got.ScopeType != tc.scopeType {
					t.Errorf("ScopeType = %q, 期望 %q", got.ScopeType, tc.scopeType)
				}
				if got.Group != tc.group {
					t.Errorf("Group = %q, 期望 %q", got.Group, tc.group)
				}
				if got.Resource != tc.resource {
					t.Errorf("Resource = %q, 期望 %q", got.Resource, tc.resource)
				}
				if got.ContainsUID != tc.containsUID {
					t.Errorf("ContainsUID = %v, 期望 %v", got.ContainsUID, tc.containsUID)
				}
				if got.Verb != tc.verb {
					t.Errorf("Verb = %q, 期望 %q", got.Verb, tc.verb)
				}
			}
		})
	}
}

// TestAnalyzeK8sApiUnsupportedMethod 不支持的方法必须走"分析器抛 ⇒ 500 白标"的
// 错误路径（对齐原版 catch (Throwable) 的统一文案）。
func TestAnalyzeK8sApiUnsupportedMethod(t *testing.T) {
	if _, err := AnalyzeK8sApi("OPTIONS", "/api/mcp.kuboard.cn/v4/change-plans"); err == nil {
		t.Fatal("OPTIONS 应返回错误（原版抛 ⇒ 500 白标）")
	}
}

// TestAnalyzeK8sRuntimeApisContainsUID 钉住 apis 分支的 containsUid 口径。
//
// 原版：containsUidxxx = splicedPathx.length > 7（≥8 段即算带 uid）。
// Go 原先判「恰好 8 段」⇒ 9 段以上（deployments/nginx/scale 等子资源）
// 动词在 get/list 间互换 ⇒ 双向误判。
func TestAnalyzeK8sRuntimeApisContainsUID(t *testing.T) {
	cases := []struct {
		name        string
		path        string
		containsUID bool
		verb        Verb
		resource    string
	}{
		{"8段-带uid", "/k8s-api/c/apis/apps/v1/deployments/nginx", true, VerbGet, "deployments"},
		{"9段-子资源也算带uid", "/k8s-api/c/apis/apps/v1/deployments/nginx/scale", true, VerbGet, "deployments"},
		{"10段-子资源也算带uid", "/k8s-api/c/apis/apps/v1/deployments/nginx/scale/x", true, VerbGet, "deployments"},
		{"7段-不带uid", "/k8s-api/c/apis/apps/v1/deployments", false, VerbList, "deployments"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := AnalyzeK8sRuntime("GET", tc.path)
			if err != nil {
				t.Fatalf("AnalyzeK8sRuntime 返回错误: %v", err)
			}
			if got.ContainsUID != tc.containsUID {
				t.Errorf("ContainsUID = %v, 期望 %v", got.ContainsUID, tc.containsUID)
			}
			if got.Verb != tc.verb {
				t.Errorf("Verb = %q, 期望 %q", got.Verb, tc.verb)
			}
			if got.Resource != tc.resource {
				t.Errorf("Resource = %q, 期望 %q", got.Resource, tc.resource)
			}
		})
	}
}

// TestAnalyzeK8sRuntimeApisNamespacesShortPath 段数不足时必须**返回错误**，
// 而不是 panic（原版抛 ArrayIndexOutOfBounds ⇒ 被 catch ⇒ 500 信封）。
func TestAnalyzeK8sRuntimeApisNamespacesShortPath(t *testing.T) {
	for _, p := range []string{
		"/k8s-api/c/apis/apps/v1/namespaces",
		"/k8s-api/c/apis/apps/v1/namespaces/default",
	} {
		if _, err := AnalyzeK8sRuntime("GET", p); err == nil {
			t.Errorf("%s 应返回错误（原版 ⇒ 500），实际 nil", p)
		}
	}
}
