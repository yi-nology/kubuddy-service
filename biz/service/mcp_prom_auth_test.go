package service

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// ---------- PromQL 解析器（PromqlResourceParser 移植） ----------

func TestPromqlParseSimpleSelector(t *testing.T) {
	p := promqlParse(`up{namespace="default",pod="nginx-1"}`)
	if p.isAggregationOrFunc {
		t.Error("简单 selector 不应判为聚合")
	}
	if len(p.namespaces) != 1 || p.namespaces[0] != "default" {
		t.Errorf("namespaces = %v, 期望 [default]", p.namespaces)
	}
	if len(p.pods) != 1 || p.pods[0] != "nginx-1" {
		t.Errorf("pods = %v, 期望 [nginx-1]", p.pods)
	}
}

func TestPromqlParseAggregationBroadened(t *testing.T) {
	p := promqlParse(`sum(rate(foo{namespace="ns1"}[5m])) by (pod)`)
	if !p.isAggregationOrFunc {
		t.Fatal("sum(...) 应判为聚合")
	}
	if len(p.aggregateScope.pods) != 1 || p.aggregateScope.pods[0] != "ALL" {
		t.Errorf("by (pod) ⇒ scope.pods = %v, 期望 [ALL]", p.aggregateScope.pods)
	}
	if len(p.aggregateScope.namespaces) != 0 {
		t.Errorf("BROADENED 策略下 base namespaces 不应进入 scope: %v", p.aggregateScope.namespaces)
	}
}

func TestPromqlParseUnparseableConvergesToClusterScope(t *testing.T) {
	// 原版 quirk：metric 名为空且表达式非空 ⇒ 收敛为聚合 + ns=ALL
	p := promqlParse("1 +")
	if !p.isAggregationOrFunc {
		t.Fatal("解析失败应收敛为聚合（原版 converging to cluster-scope）")
	}
	if len(p.aggregateScope.namespaces) != 1 || p.aggregateScope.namespaces[0] != "ALL" {
		t.Errorf("收敛 scope.namespaces = %v, 期望 [ALL]", p.aggregateScope.namespaces)
	}
}

func TestPromqlParseNoopConstructorsNotAggregation(t *testing.T) {
	p := promqlParse("vector(1)")
	if p.isAggregationOrFunc {
		t.Error("vector() 是 noop 构造器，不应判为聚合")
	}
}

func TestPromqlParseWithoutReducesScope(t *testing.T) {
	p := promqlParse(`sum(up{namespace="ns1"}) without (namespace)`)
	if !p.isAggregationOrFunc {
		t.Fatal("应判为聚合")
	}
	if len(p.aggregateScope.namespaces) != 0 {
		t.Errorf("without (namespace) 应清空 base namespaces: %v", p.aggregateScope.namespaces)
	}
}

// ---------- 授权过滤器（K8sResourceAuthorityFilter 移植） ----------

// promTestAuthority 构造：c1 集群 ns1 命名空间 api/pods get + 集群 api/nodes get。
func promTestAuthority() *authz.Authority {
	return &authz.Authority{
		Kubuddy: map[string]map[string]bool{},
		Cluster: map[string]map[string]map[string]bool{
			"api->nodes": {"c1": {"get": true}},
		},
		Namespace: map[string]map[string]map[string]bool{
			"api->pods": {"c1->ns1": {"get": true}},
		},
	}
}

func TestMcpPromCheckAuthoritiesSimple(t *testing.T) {
	a := promTestAuthority()

	p1 := promqlParse(`up{namespace="ns1",pod="x"}`)
	if !mcpPromCheckAuthorities(a, p1, "c1") {
		t.Error("ns1 pods get 有权限 ⇒ 应放行")
	}
	p2 := promqlParse(`up{namespace="ns2",pod="x"}`)
	if mcpPromCheckAuthorities(a, p2, "c1") {
		t.Error("ns2 无 pods get 权限 ⇒ 应拒绝")
	}
	p3 := promqlParse(`up{node="n1"}`)
	if !mcpPromCheckAuthorities(a, p3, "c1") {
		t.Error("集群 nodes get 有权限 ⇒ 应放行")
	}
	p4 := promqlParse("up")
	if !mcpPromCheckAuthorities(a, p4, "c1") {
		t.Error("无资源范围的查询原版放行（nodes 为空 ⇒ true）")
	}
	if !mcpPromCheckAuthorities(a, nil, "c1") {
		t.Error("parsed==nil 原版 checkAuthorities 恒放行")
	}
}

func TestMcpPromCheckAuthoritiesAggregationScopeUnion(t *testing.T) {
	a := promTestAuthority()
	p := promqlParse(`sum(up{namespace="ns1"}) by (namespace)`)
	if len(p.aggregateScope.namespaces) != 1 || p.aggregateScope.namespaces[0] != "ALL" {
		t.Fatalf("by (namespace) ⇒ scope.namespaces = %v, 期望 [ALL]", p.aggregateScope.namespaces)
	}
	if !mcpPromCheckAuthorities(a, p, "c1") {
		t.Error("ns=ALL ⇒ 集群级 nodes get 有权限 ⇒ 应放行")
	}
	if mcpPromCheckAuthorities(a, p, "c2") {
		t.Error("c2 无 nodes get 权限 ⇒ 应拒绝")
	}
}

// ---------- scope 膨胀检查 ----------

func TestMcpPromScopeTooLarge(t *testing.T) {
	sc := &promAggregateScope{}
	for i := range 101 {
		sc.namespaces = append(sc.namespaces, "ns"+string(rune('a'+i%26))+string(rune('a'+i/26)))
	}
	parsed := &promParsedQuery{labels: map[string]string{}, aggregateScope: sc}
	cfg := &sysconf.ConfigMcpPrometheus{ComplexQueryMaxScopeExpansion: 100}
	loc := &serviceLocation{proxyPath: "/api/v1/namespaces/m/services/http:prom:9090/proxy"}

	r := mcpPromScopeTooLarge(parsed, cfg, "c1", loc)
	if r == nil {
		t.Fatal("101 个显式 ns 超过 limit=100 ⇒ 应返回 PROM_SCOPE_TOO_LARGE")
	}
	if !strings.Contains(r.summary, "{namespaces=101}") {
		t.Errorf("summary 应含 Java Map.toString 形态 {namespaces=101}: %s", r.summary)
	}
	if v, _ := r.meta.Get("errorCode"); v != "PROM_SCOPE_TOO_LARGE" {
		t.Errorf("errorCode = %v, 期望 PROM_SCOPE_TOO_LARGE", v)
	}

	sc2 := &promAggregateScope{}
	for range 99 {
		sc2.namespaces = append(sc2.namespaces, "ns")
	}
	if got := mcpPromScopeTooLarge(&promParsedQuery{aggregateScope: sc2}, cfg, "c1", loc); got != nil {
		t.Errorf("99 个未超限 ⇒ 应放行，实际 %+v", got)
	}
	sc3 := &promAggregateScope{namespaces: []string{"ALL"}}
	if got := mcpPromScopeTooLarge(&promParsedQuery{aggregateScope: sc3}, cfg, "c1", loc); got != nil {
		t.Error("ALL 不是显式维度，不应触发膨胀拒绝")
	}
}

// ---------- M7：订阅推送 ----------

func TestMcpBroadcastResourceChangeMatchesURI(t *testing.T) {
	const id = "e2e-mcp-push-sub"
	if !mcpRegisterSubscription(id, "e2e-push-user", "k8s://c1/ns1/Deployment") {
		t.Fatal("登记订阅失败")
	}
	t.Cleanup(func() { unregisterMcpSubscription(id) })

	// 前缀命中 ⇒ 推送
	McpBroadcastResourceChange("k8s://c1/ns1/Deployment/nginx", "MODIFIED", []byte(`{"a":1}`))
	select {
	case data := <-mcpSSERegistry.items[id].push:
		if !strings.Contains(data, `"type":"MODIFIED"`) ||
			!strings.Contains(data, `"uri":"k8s://c1/ns1/Deployment/nginx"`) {
			t.Errorf("事件 JSON 不完整: %s", data)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("前缀命中的订阅应在 2s 内收到事件")
	}

	// 不匹配的 uri ⇒ 不推送
	McpBroadcastResourceChange("k8s://c2/ns1/Deployment/x", "MODIFIED", nil)
	select {
	case data := <-mcpSSERegistry.items[id].push:
		t.Fatalf("uri 不匹配不应收到事件: %s", data)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestMcpSseMatchesURI(t *testing.T) {
	cases := []struct {
		push, sub string
		want      bool
	}{
		{"k8s://c/ns/Deployment/nginx", "k8s://c/ns/Deployment", true},
		{"k8s://c/ns/Deployment", "k8s://c/ns/Deployment", true},
		{"k8s://c/ns/DeploymentX", "k8s://c/ns/Deployment", false},
		{"k8s://c/ns/Deployment", "", false},
		{"", "k8s://c", false},
	}
	for _, tc := range cases {
		if got := mcpSseMatchesURI(tc.push, tc.sub); got != tc.want {
			t.Errorf("mcpSseMatchesURI(%q, %q) = %v, 期望 %v", tc.push, tc.sub, got, tc.want)
		}
	}
}

// ---------- M8：配额读配置 ----------

func TestMcpRegisterSubscriptionQuotaFallback(t *testing.T) {
	// 配置缺省 ⇒ 回落 100（原版字段默认值）
	const owner = "e2e-quota-user"
	t.Cleanup(func() {
		mcpSSERegistry.Lock()
		defer mcpSSERegistry.Unlock()
		for id, e := range mcpSSERegistry.items {
			if e.ownerUserID == owner {
				delete(mcpSSERegistry.items, id)
			}
		}
	})
	for i := range 100 {
		if !mcpRegisterSubscription("e2e-quota-"+strconv.Itoa(i), owner, "k8s://c") {
			t.Fatalf("第 %d 个订阅应成功（配额 100）", i+1)
		}
	}
	if mcpRegisterSubscription("e2e-quota-overflow", owner, "k8s://c") {
		t.Error("第 101 个订阅应被配额拒绝")
	}
}
