package service

import (
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// ---- 构造授权集的辅助 ----

func mcpTestAuthority() *authz.Authority {
	return &authz.Authority{
		Kubuddy:   map[string]map[string]bool{},
		Cluster:   map[string]map[string]map[string]bool{},
		Namespace: map[string]map[string]map[string]bool{},
	}
}

func mcpTestAdmin() *authz.Authority {
	a := mcpTestAuthority()
	all := map[string]bool{"list": true, "get": true, "create": true, "update": true, "delete": true}
	a.Kubuddy["*->*"] = all
	a.Cluster["*->*"] = map[string]map[string]bool{"*": all}
	a.Namespace["*->*"] = map[string]map[string]bool{"*->*": all}
	return a
}

func mcpVisibleNames(t *testing.T, cfg *sysconf.ConfigMcp, a *authz.Authority) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, tool := range mcpVisibleTools(cfg, a, nil) {
		out[tool.Name] = true
	}
	return out
}

// TestMcpVisibleTools 钉住 tools/list 的三道过滤（2026-11-21 信息泄露修复）。
//
// 对齐原版 KuboardScopedToolCallbackProvider.getToolCallbacks 已认证分支
// （:162-227）：白名单 → RBAC 裁剪 → 审批门。
// ⚠️ 此前 Go 侧不做 RBAC 裁剪 ⇒ 低权限用户能枚举出自己没有权限的写操作
// 及入参形状。
func TestMcpVisibleTools(t *testing.T) {
	gateOn := &sysconf.ConfigMcp{RequireApprovalForAgentWrites: true}
	gateOff := &sysconf.ConfigMcp{RequireApprovalForAgentWrites: false}

	// v4.3.7.1 口径：工具总数 41（原版 33）。
	//   上游 WriteToolRegistry.java:6-17 ⇒ 写工具 10 个（新增 exec_pod_change）
	//   上游 PlanToolRegistry.java:6-17  ⇒ plan 工具 10 个
	//   上游 PlanToolset.java:107/147/225/328/377/463/647/1016/1061/1344
	//     ⇒ 10 个 plan 工具全部 kuboardSkipRbac=true（原版 :182 短路）
	// 门开 ⇒ 藏 10 个写工具 ⇒ 41 - 10 = 31。
	t.Run("管理员-审批门开-31个工具", func(t *testing.T) {
		got := mcpVisibleNames(t, gateOn, mcpTestAdmin())
		if len(got) != 31 {
			t.Errorf("工具数 = %d, 期望 31（41 - 10 个写工具）", len(got))
		}
		if !got["list_clusters"] || !got["create_plan"] {
			t.Error("管理员应看到读工具与 plan 工具")
		}
		if got["apply_k8s"] || got["delete_k8s"] {
			t.Error("审批门开 ⇒ 写工具不得进 tools/list")
		}
	})

	t.Run("零权限用户-审批门开-只剩skipRbac的plan工具", func(t *testing.T) {
		got := mcpVisibleNames(t, gateOn, mcpTestAuthority())
		// kuboardSkipRbac=true 的 10 个 plan 工具跳过 RBAC（原版 :182 短路）
		if len(got) != 10 {
			t.Errorf("工具数 = %d, 期望 10（仅 plan 工具），实际集合=%v", len(got), got)
		}
		if !got["create_plan"] || !got["finalize_plan"] {
			t.Error("plan 工具（kuboardSkipRbac）对零权限用户也应可见")
		}
		if got["list_clusters"] || got["list_k8s"] || got["get_pod_logs"] {
			t.Error("零权限用户不得看到任何 RBAC 管辖的工具（信息泄露）")
		}
		if got["apply_k8s"] {
			t.Error("零权限用户不得看到写工具")
		}
	})

	t.Run("管理员-审批门关-写工具放出plan工具藏起", func(t *testing.T) {
		got := mcpVisibleNames(t, gateOff, mcpTestAdmin())
		// 门关 ⇒ 藏 10 个 plan 工具 ⇒ 41 - 10 = 31（PlanToolRegistry.java:6-17）。
		if len(got) != 31 {
			t.Errorf("工具数 = %d, 期望 31（41 - 10 个 plan 工具）", len(got))
		}
		if !got["apply_k8s"] || !got["delete_k8s"] || !got["drain_node"] {
			t.Error("审批门关 ⇒ 写工具应放进 tools/list（原版 :213-217 反向）")
		}
		if got["create_plan"] || got["apply_plan"] {
			t.Error("审批门关 ⇒ plan 工具应隐藏")
		}
	})

	t.Run("白名单非空-只保留名单内工具", func(t *testing.T) {
		cfg := &sysconf.ConfigMcp{
			RequireApprovalForAgentWrites: true,
			ToolsWhiteList:                []string{"list_clusters"},
		}
		got := mcpVisibleNames(t, cfg, mcpTestAdmin())
		if len(got) != 1 || !got["list_clusters"] {
			t.Errorf("白名单生效后期望只有 list_clusters，实际=%v", got)
		}
	})

	t.Run("命名空间作用域授权-只放行对应工具", func(t *testing.T) {
		a := mcpTestAuthority()
		// 只授 c1 集群 api/deployments 的 list
		a.Namespace["api->deployments"] = map[string]map[string]bool{
			"c1->*": {"list": true},
		}
		got := mcpVisibleNames(t, gateOn, a)
		if !got["list_k8s"] {
			t.Error("有 api/deployments list 权限 ⇒ list_k8s 应可见")
		}
		if got["list_clusters"] {
			t.Error("kuboard 作用域无授权 ⇒ list_clusters 不应可见")
		}
		if got["get_pod_logs"] {
			t.Error("api/pods 无授权 ⇒ get_pod_logs 不应可见")
		}
	})

	t.Run("动词敏感-只授get则list类工具不可见", func(t *testing.T) {
		a := mcpTestAuthority()
		// kuboard 作用域：cluster.kuboard.cn->cluster 只授 get（不授 list）
		a.Kubuddy["cluster.kuboard.cn->cluster"] = map[string]bool{"get": true}
		got := mcpVisibleNames(t, gateOn, a)
		// list_clusters 的 verb=list ⇒ 不放行；get_workload 等是 namespace 作用域也不放行
		if got["list_clusters"] {
			t.Error("只授 get 动词时 verb=list 的 list_clusters 必须被裁掉")
		}
	})
}
