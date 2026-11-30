package service

import "testing"

// TestAuthRoleRulesVerbsValid 钉住角色规则动词的枚举校验
// （对齐 KuboardRoleSpecRuleVerbEnum 的 @JsonCreator：
// 常量 get/list/create/update/delete + 别名 apply/patch→update、
// deletecollection→delete；非法值 Jackson 反序列化阶段 ⇒ 400）。
func TestAuthRoleRulesVerbsValid(t *testing.T) {
	cases := []struct {
		name  string
		rules any
		want  bool
	}{
		{"合法八值", []any{map[string]any{
			"apiGroup": "x", "resource": "y",
			"verbs": []any{"get", "list", "create", "update", "delete", "apply", "patch", "deletecollection"},
		}}, true},
		{"非法动词", []any{map[string]any{
			"apiGroup": "x", "resource": "y", "verbs": []any{"impersonate"},
		}}, false},
		{"大写非法（valueOf 大小写敏感）", []any{map[string]any{
			"apiGroup": "x", "resource": "y", "verbs": []any{"GET"},
		}}, false},
		{"verbs 为 null-交构建器丢弃", []any{map[string]any{
			"apiGroup": "x", "resource": "y", "verbs": nil,
		}}, true},
		{"verbs 缺失-交构建器丢弃", []any{map[string]any{
			"apiGroup": "x", "resource": "y",
		}}, true},
		{"verbs 非数组", []any{map[string]any{
			"apiGroup": "x", "resource": "y", "verbs": "list",
		}}, false},
		{"rules 非数组", map[string]any{"a": 1}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := map[string]any{"spec": map[string]any{"rules": tc.rules}}
			if got := authRoleRulesVerbsValid(body); got != tc.want {
				t.Errorf("authRoleRulesVerbsValid = %v, 期望 %v", got, tc.want)
			}
		})
	}
}

// TestAuthorizeMenuItemsUsesListVerb 钉住菜单授权**恒用 list** 判定
// （对齐原版 LoginServiceMenu.populateApiResource:103-111：
// builder 的 verb 恒 null ⇒ 兜底 list，不读菜单项自带的 get/update/create）。
// 此前 Go 读 item.Auth.Verb ⇒ 只有 list 权限的用户会丢掉详情/编辑/新增子菜单。
func TestAuthorizeMenuItemsUsesListVerb(t *testing.T) {
	ev := newMenuAuthority([]*accessRuleOut{
		{
			ScopeType: "kuboard",
			Rules: []accessRuleItem{
				{APIGroup: "g", Resource: "r", Verbs: []string{"list"}},
			},
		},
	})
	// 菜单项自带 verb=get（详情子菜单的形态），但用户只有 list 权限
	items := []*menuNodeOut{
		{
			Path: "/x/detail",
			Auth: &menuAuthOut{ScopeType: "kuboard", APIGroup: "g", Resource: "r", Verb: "get"},
		},
		{
			Path: "/y",
			Auth: &menuAuthOut{ScopeType: "kuboard", APIGroup: "g", Resource: "other", Verb: "list"},
		},
	}
	got := authorizeMenuItemsOn(items, ev)
	if len(got) != 1 || got[0].Path != "/x/detail" {
		paths := make([]string, 0, len(got))
		for _, n := range got {
			paths = append(paths, n.Path)
		}
		t.Errorf("保留节点 = %v, 期望只保留 /x/detail（恒 list 判定）", paths)
	}
}
