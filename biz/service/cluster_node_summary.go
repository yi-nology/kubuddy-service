// 节点聚合与节点筛选原语。
//
// 本文件承载两件事：
//
//  1. GET /api/cluster.kuboard.cn/v4/cluster-cache/node-summary
//     （对齐原 cn/kuboard/cluster/cache/NodeSummaryService.java，
//     控制器入口 ClusterCacheController.java:374-380）
//
//  2. **节点筛选原语**（labelSelector / taintSelector / nodeStatus 的解析与匹配）
//     —— 对齐原 cn/kuboard/cluster/cache/filter/LabelSelector.java、
//     TaintSelector.java、NodeStatusFilter.java。
//     这三个原语被 cluster_cache_export.go（导出 nodes 时的过滤）
//     与本文件的**节点池规则匹配**共用，故放在节点域文件里。
//
// ⚠️ 反编译不确定点：上游 NodeSummaryService 依赖 NodePoolDefinitionService，
//
//	而后者读系统配置项 ConfigNodePools（cn/kuboard/systemconfig/config/
//	ConfigNodePools.java）。复刻端**没有**该配置项的写入面（kb_system_config
//	里只有本仓已实现的配置类），但 sysconf.Store 是通用 KV 读口，
//	故此处按「配置名 = 类简单名」的既有约定直读 ConfigNodePools：
//	读不到 ⇒ 按上游 EMPTY_CONFIG 语义（不配置自定义池）。
package service

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/oekit/concurrency/singleflight"
	"github.com/oekit/logx"
	"github.com/oekit/pkg/cache"

	"github.com/yi-nology/kubuddy-service/model/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// init 注册节点聚合路由。
func init() {
	Register("ClusterCacheController.nodeSummary", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().nodeSummary(ctx, c, req)
	})
}

// ---------------------------------------------------------------------------
// 节点聚合（node-summary）
// ---------------------------------------------------------------------------

// nodeSummaryTotals 是 KuboardNodeSummaryTotals 的 Go 形态。
//
// 字段序对齐原 KuboardNodeSummaryTotals 的声明序（Jackson 按声明序序列化）：
// nodeCount / readyCount / cordonedCount / allocatableCpuMilli /
// allocatableMemoryByte / allocatablePods。
type nodeSummaryTotals struct {
	NodeCount             int64 `json:"nodeCount"`
	ReadyCount            int64 `json:"readyCount"`
	CordonedCount         int64 `json:"cordonedCount"`
	AllocatableCPUMilli   int64 `json:"allocatableCpuMilli"`
	AllocatableMemoryByte int64 `json:"allocatableMemoryByte"`
	AllocatablePods       int64 `json:"allocatablePods"`
}

// nodeSlimOut 是 KuboardNodeSlim 的 Go 形态。
//
// 字段序对齐原 KuboardNodeSlim 的声明序；可空字段用指针 + omitempty
// （原版 Jackson 全局 NON_NULL ⇒ null 字段不出现；空集合仍出现）。
type nodeSlimOut struct {
	Name                  string            `json:"name"`
	RoleLabels            map[string]string `json:"roleLabels"`
	Taints                []map[string]any  `json:"taints"`
	Unschedulable         bool              `json:"unschedulable"`
	Ready                 bool              `json:"ready"`
	Cordoned              bool              `json:"cordoned"`
	AllocatableCPUMilli   int64             `json:"allocatableCpuMilli"`
	AllocatableMemoryByte int64             `json:"allocatableMemoryByte"`
	AllocatablePods       int64             `json:"allocatablePods"`
	InternalIP            *string           `json:"internalIp,omitempty"`
	InstanceType          *string           `json:"instanceType,omitempty"`
	CreationTimestamp     *string           `json:"creationTimestamp,omitempty"`
	DeletionTimestamp     *string           `json:"deletionTimestamp,omitempty"`
	PoolID                *string           `json:"poolId,omitempty"`
	PoolName              *string           `json:"poolName,omitempty"`
}

// nodeSummaryOut 是 KuboardNodeSummary 的 Go 形态。
//
// ⚠️ nodes 的「缺席」语义：原版 result.setNodes(includeNodes ? cached.nodes() : null)
// ⇒ includeNodes=false 时 nodes 为 null ⇒ Jackson NON_NULL ⇒ **字段不出现**；
// includeNodes=true 且无节点时是**空数组**（不是 null）。
type nodeSummaryOut struct {
	Cached  bool               `json:"cached"`
	Summary *nodeSummaryTotals `json:"summary"`
	// Nodes 用**指针**承载：omitempty 对空切片也会吞掉字段，
	// 而上游 includeNodes=true 且无节点时是**空数组**（不是缺席）。
	Nodes             *[]*nodeSlimOut `json:"nodes,omitempty"`
	NodePoolGroupID   *string         `json:"nodePoolGroupId,omitempty"`
	NodePoolGroupName *string         `json:"nodePoolGroupName,omitempty"`
}

// nodeSummaryEntry 是 15s 摘要缓存里的一条（对齐原 Caffeine summaryCache）。
//
// ⚠ 原实现的条目上带 expireAt 字段，但**全仓从未给它赋过值** ⇒ 读路径的
// `now.Before(e.expireAt)`（对零值时间）恒为 false ⇒ 缓存**从未命中过**，
// 每个 node-summary 请求都全量重算（查集群行 + 拉全部节点行 + 逐行解析 JSON）。
// 过期判定现在归 oekit LocalCache 的 TTL（构造时写死 15s），条目自身不再带过期时刻。
type nodeSummaryEntry struct {
	cached bool
	totals *nodeSummaryTotals
	nodes  []*nodeSlimOut
}

// nodeSummaryCache 是进程内的节点摘要缓存。
//
// 对齐原 NodeSummaryService.summaryCache（Caffeine，expireAfterWrite=15s，
// maximumSize=64）。上游缓存键只有 clusterId（不含 includeNodes），
// 故 includeNodes 只是「取不取 nodes 字段」，不参与缓存键。
//
// 用 oekit/pkg/cache.LocalCache 承载，两道约束与上游 Caffeine 逐项同形：
//
//   - TTL     ≡ expireAfterWrite（写后 15s 过期）；
//   - MaxSize ≡ maximumSize（64 条上限 ⇒ 条目数有界）。
//
// 原实现是手搓 map，两处偏离上游：
//  1. **无容量上界** ⇒ 条目数随集群数无界增长（上游 maximumSize=64）；
//  2. **过期条目永不回收** ⇒ 只有再次命中同一 key 才判过期，
//     没再访问的集群条目永久滞留（内存只增不减）。
//
// LocalCache 的后台清扫会回收没人再访问的过期条目 ⇒ 内存有界。
var nodeSummaryCache = cache.NewLocalCache[nodeSummaryEntry](cache.LocalConfig[nodeSummaryEntry]{
	TTL:         nodeSummaryCacheTTL,
	MaxSize:     nodeSummaryCacheMaxEntries,
	EvictPolicy: cache.EvictFIFO,
	// 时钟接缝：单测注入假时钟确定性驱动 TTL 边界（不 sleep、不 flake）。
	Now: func() time.Time { return nodeSummaryNow() },
})

// nodeSummaryNow 是缓存的时钟（测试可替换；缺省 time.Now）。
var nodeSummaryNow = time.Now

const (
	// nodeSummaryCacheTTL 对齐上游 Caffeine expireAfterWrite=15s。
	nodeSummaryCacheTTL = 15 * time.Second
	// nodeSummaryCacheMaxEntries 对齐上游 Caffeine maximumSize=64。
	nodeSummaryCacheMaxEntries = 64
)

// nodeSummaryFlight 合并同集群的并发摘要计算（oekit singleflight）。
//
// 为什么需要：摘要计算要查集群行 + 拉全部节点行 + 逐行解析 JSON（大集群几百节点）。
// 同一集群的并发请求（前端首屏并发拉多个接口）在缓存未命中时**各算一遍**。
// 合并后只有一次 ⇒ 与权威缓存（pkg/auth/authority.go）同款处理。
var nodeSummaryFlight = singleflight.New[nodeSummaryEntry]()

// nodeSummary 实现 GET /api/cluster.kuboard.cn/v4/cluster-cache/node-summary。
//
// 对齐原 NodeSummaryService.summarize（NodeSummaryService.java:74-92）：
//  1. checkListAuthority：cluster 作用域 / group="" / resource="nodes" /
//     verb=list 的授权判定；不过 ⇒ 403「当前用户 {userName} 没有权限查询集群
//     {clusterId} 的 api/nodes」（NodeSummaryService.java:94-111）；
//  2. 取 15s 摘要缓存；
//  3. cached=摘要命中缓存态、summary=汇总、nodes=includeNodes 时才带；
//  4. 节点池分组（nodePoolGroupId/nodePoolGroupName）来自 ConfigNodePools。
func (s *Services) nodeSummary(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.ClusterCacheControllerNodeSummaryReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}
	u := auth.FromContext(ctx)
	if u == nil {
		response.Fail(c, http.StatusUnauthorized, "未登录或登录已过期")
		return
	}
	authority, err := auth.GetAuthority(s.DB, u.Source, u.ID)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	// checkListAuthority：group 为空串 ⇒ 规则键按 "api" 查（与原版一致）。
	if !authority.Evaluate(&authz.ApiResource{
		Acceptable: true,
		ScopeType:  authz.ScopeCluster,
		Group:      "",
		Resource:   "nodes",
		Verb:       authz.VerbList,
		Cluster:    r.ClusterId,
	}) {
		response.Fail(c, http.StatusForbidden,
			"当前用户 "+u.Username+" 没有权限查询集群 "+r.ClusterId+" 的 api/nodes")
		return
	}

	entry := s.nodeSummaryCached(r.ClusterId)
	out := &nodeSummaryOut{
		Cached:  entry.cached,
		Summary: entry.totals,
	}
	if r.IncludeNodes {
		nodes := entry.nodes
		out.Nodes = &nodes
	}
	if g := s.resolveNodePoolGroup(r.ClusterId); g != nil {
		id, name := g.id, g.name
		out.NodePoolGroupID = &id
		out.NodePoolGroupName = &name
	}
	response.OK(c, out)
}

// nodeSummaryCached 取 15s 缓存的节点摘要（未命中则现场计算）。
//
// 命中判定交给 LocalCache 的 TTL（写后 15s 过期，读命中不刷新）；
// 未命中 ⇒ 并发同键合并为一次计算（singleflight）。
func (s *Services) nodeSummaryCached(clusterID string) nodeSummaryEntry {
	if e, err := nodeSummaryCache.Get(context.Background(), clusterID); err == nil && e != nil {
		return *e
	}
	e, err := nodeSummaryFlight.Do(context.Background(), clusterID, func(context.Context) (nodeSummaryEntry, error) {
		// 双检：等锁期间兄弟可能已经算好并写入。
		if cached, cerr := nodeSummaryCache.Get(context.Background(), clusterID); cerr == nil && cached != nil {
			return *cached, nil
		}
		computed := s.computeNodeSummary(clusterID)
		_ = nodeSummaryCache.Set(context.Background(), clusterID, &computed)
		return computed, nil
	})
	if err != nil {
		// 计算失败 ⇒ 回落到「未缓存」形态（与原实现 compute 失败返回 notCached 同口径）。
		return nodeSummaryEntry{cached: false, totals: &nodeSummaryTotals{}, nodes: []*nodeSlimOut{}}
	}
	return e
}

// computeNodeSummary 对齐原 NodeSummaryService.compute（:113-152）。
//
// 踩坑点：
//   - 集群不存在 / cache_health_status != "ready" / 没有节点缓存行
//     ⇒ cached=false、summary 全零、nodes 空列表（**不是** null）。
//   - 单行 JSON 解析失败 ⇒ **跳过该行**（原版 catch 后 continue），
//     不影响其它行；整体 cached 仍为 true。
//   - 带 deletionTimestamp 的节点**不计入**汇总计数（但仍出现在 nodes 列表里）。
func (s *Services) computeNodeSummary(clusterID string) nodeSummaryEntry {
	notCached := nodeSummaryEntry{
		cached: false,
		totals: &nodeSummaryTotals{},
		nodes:  []*nodeSlimOut{},
	}
	var clusterRow db.TableCluster
	if err := s.DB.Where("id = ?", clusterID).First(&clusterRow).Error; err != nil {
		return notCached
	}
	if clusterRow.CacheHealthStatus == nil || *clusterRow.CacheHealthStatus != "ready" {
		return notCached
	}
	// 原版 selectNodeContents：
	//   SELECT k8s_name, k8s_object_content FROM kb_cluster_sync_data
	//   WHERE cluster_id = ? AND k8s_api_group = '' AND k8s_resource_name = 'nodes'
	type nodeContentRow struct {
		K8sName          string  `gorm:"column:k8s_name"`
		K8sObjectContent *string `gorm:"column:k8s_object_content"`
	}
	var rows []nodeContentRow
	if err := s.DB.Table("kb_cluster_sync_data").
		Select("k8s_name, k8s_object_content").
		Where("cluster_id = ? AND k8s_api_group = ? AND k8s_resource_name = ?", clusterID, "", "nodes").
		Find(&rows).Error; err != nil {
		return notCached
	}
	if len(rows) == 0 {
		return notCached
	}

	rules := s.compileNodePoolRules(clusterID)
	inputs := make([]nodeSlimInput, 0, len(rows))
	for i := range rows {
		if rows[i].K8sObjectContent == nil {
			continue
		}
		var node map[string]any
		if err := json.Unmarshal([]byte(*rows[i].K8sObjectContent), &node); err != nil || node == nil {
			logx.Warn("node-summary 跳过无法解析的节点行",
				"cluster", clusterID, "name", rows[i].K8sName, "err", err)
			continue
		}
		var pool *nodePoolMatch
		labels := nodeStringMap(node, "metadata.labels")
		for j := range rules {
			if rules[j].selector.matches(labels) {
				pool = &nodePoolMatch{id: rules[j].poolID, name: rules[j].poolName}
				break
			}
		}
		inputs = append(inputs, nodeSlimInput{node: node, pool: pool})
	}
	totals, slims := buildNodeSlims(inputs)
	return nodeSummaryEntry{cached: true, totals: totals, nodes: slims}
}

// nodeSlimInput 是构造 slim 投影所需的输入（节点对象 + 已解析的池归属）。
type nodeSlimInput struct {
	node map[string]any
	pool *nodePoolMatch
}

// buildNodeSlims 把节点对象投影成 slim 列表并汇总。
//
// 对齐原 NodeSummaryService.toSlim 的累加段（NodeSummaryService.java:172-215）：
// 只有 **无 deletionTimestamp** 的节点计入 nodeCount / allocatable 汇总 /
// readyCount / cordonedCount。
func buildNodeSlims(inputs []nodeSlimInput) (*nodeSummaryTotals, []*nodeSlimOut) {
	totals := &nodeSummaryTotals{}
	slims := make([]*nodeSlimOut, 0, len(inputs))
	for i := range inputs {
		slim := buildNodeSlim(inputs[i].node, inputs[i].pool)
		slims = append(slims, slim)
		if slim.DeletionTimestamp != nil && *slim.DeletionTimestamp != "" {
			continue
		}
		totals.NodeCount++
		totals.AllocatableCPUMilli += slim.AllocatableCPUMilli
		totals.AllocatableMemoryByte += slim.AllocatableMemoryByte
		totals.AllocatablePods += slim.AllocatablePods
		if slim.Ready {
			totals.ReadyCount++
		}
		if slim.Cordoned {
			totals.CordonedCount++
		}
	}
	return totals, slims
}

// buildNodeSlim 投影单个节点（对齐原 NodeSummaryService.toSlim:159-215）。
func buildNodeSlim(node map[string]any, pool *nodePoolMatch) *nodeSlimOut {
	labels := nodeStringMap(node, "metadata.labels")
	slim := &nodeSlimOut{
		Name:          nodeString(node, "metadata.name"),
		RoleLabels:    nodeRoleLabels(labels),
		Taints:        nodeTaints(node),
		Unschedulable: nodeBool(node, "spec.unschedulable", false),
		Ready:         nodeReady(node),
	}
	slim.Cordoned = nodeCordoned(node, slim.Unschedulable, slim.Taints)

	cpu := nodeString(node, "status.allocatable.cpu")
	memory := nodeString(node, "status.allocatable.memory")
	pods := nodeString(node, "status.allocatable.pods")
	slim.AllocatableCPUMilli = parseCPUMillicores(cpu)
	slim.AllocatableMemoryByte = parseMemoryBytes(memory)
	slim.AllocatablePods = parseQuantityLong(pods)

	if ip := nodeInternalIP(node); ip != "" {
		slim.InternalIP = &ip
	}
	if v, ok := labels["node.kubernetes.io/instance-type"]; ok {
		slim.InstanceType = &v
	}
	if v, ok := nodeOptionalString(node, "metadata.creationTimestamp"); ok {
		slim.CreationTimestamp = &v
	}
	if v, ok := nodeOptionalString(node, "metadata.deletionTimestamp"); ok {
		slim.DeletionTimestamp = &v
	}
	if pool != nil {
		id, name := pool.id, pool.name
		slim.PoolID = &id
		slim.PoolName = &name
	}
	return slim
}

// nodeRoleLabels 抽取角色标签（对齐原 extractRoleLabels）。
//
// 保留 node-role.kubernetes.io/ 前缀标签与 node.kubernetes.io/master。
func nodeRoleLabels(labels map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range labels {
		if strings.HasPrefix(k, "node-role.kubernetes.io/") || k == "node.kubernetes.io/master" {
			out[k] = v
		}
	}
	return out
}

// nodeTaints 抽取 taint 列表（对齐原 extractTaints：只保留 map 型元素）。
func nodeTaints(node map[string]any) []map[string]any {
	out := []map[string]any{}
	raw, ok := jsonPathValue(node, "spec.taints")
	if !ok || raw == nil {
		return out
	}
	list, ok := raw.([]any)
	if !ok {
		return out
	}
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		cp := map[string]any{}
		maps.Copy(cp, m)
		out = append(out, cp)
	}
	return out
}

// nodeReady 判定就绪（对齐原 isReady：status.conditions 里 type=Ready 且 status=True）。
func nodeReady(node map[string]any) bool {
	for _, item := range nodeConditions(node) {
		if t, _ := item["type"].(string); t == "Ready" {
			s, _ := item["status"].(string)
			return s == "True"
		}
	}
	return false
}

// nodeCordoned 判定封禁（对齐原 isCordoned）：
// spec.unschedulable=true ⇒ 封禁；否则 taint
// node.kubernetes.io/unschedulable:NoSchedule ⇒ 封禁；否则 condition
// SchedulingDisabled=True ⇒ 封禁。
func nodeCordoned(node map[string]any, unschedulable bool, taints []map[string]any) bool {
	if unschedulable {
		return true
	}
	for _, taint := range taints {
		k, _ := taint["key"].(string)
		e, _ := taint["effect"].(string)
		if k == "node.kubernetes.io/unschedulable" && e == "NoSchedule" {
			return true
		}
	}
	for _, cond := range nodeConditions(node) {
		t, _ := cond["type"].(string)
		s, _ := cond["status"].(string)
		if t == "SchedulingDisabled" && s == "True" {
			return true
		}
	}
	return false
}

// nodeConditions 取 status.conditions 列表。
func nodeConditions(node map[string]any) []map[string]any {
	out := []map[string]any{}
	raw, ok := jsonPathValue(node, "status.conditions")
	if !ok || raw == nil {
		return out
	}
	list, ok := raw.([]any)
	if !ok {
		return out
	}
	for _, item := range list {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// nodeInternalIP 取首个 InternalIP（对齐原 extractInternalIp）。
func nodeInternalIP(node map[string]any) string {
	raw, ok := jsonPathValue(node, "status.addresses")
	if !ok || raw == nil {
		return ""
	}
	list, ok := raw.([]any)
	if !ok {
		return ""
	}
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		t, _ := m["type"].(string)
		if t != "InternalIP" {
			continue
		}
		if v, ok := m["address"].(string); ok {
			return v
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// 节点池（ConfigNodePools）
// ---------------------------------------------------------------------------

// nodePoolsConfig 是 ConfigNodePools 的 Go 形态（只读）。
type nodePoolsConfig struct {
	Groups []nodePoolGroupConfig `json:"groups"`
}

// nodePoolGroupConfig 是一套池配置。
type nodePoolGroupConfig struct {
	ID         string               `json:"id"`
	Name       string               `json:"name"`
	ClusterIDs []string             `json:"clusterIds"`
	Rules      []nodePoolRuleConfig `json:"rules"`
}

// nodePoolRuleConfig 是一条池规则。
type nodePoolRuleConfig struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Selector string `json:"selector"`
}

// nodePoolGroupInfo 是分组信息（对齐原 NodePoolDefinitionService.GroupInfo）。
type nodePoolGroupInfo struct {
	id   string
	name string
}

// nodePoolMatch 是池归属（对齐原 NodePoolDefinitionService.PoolMatch）。
type nodePoolMatch struct {
	id   string
	name string
}

// compiledPoolRule 是编译后的池规则（对齐原 CompiledRule）。
type compiledPoolRule struct {
	poolID   string
	poolName string
	selector *labelSelector
}

// nodePoolConfigName 是上游系统配置项名（= 配置类简单名）。
const nodePoolConfigName = "ConfigNodePools"

// loadNodePoolsConfig 读 ConfigNodePools；读不到/读失败 ⇒ 按未配置处理。
//
// 对齐原 NodePoolDefinitionService.loadConfig：异常 ⇒ warn + EMPTY_CONFIG。
func (s *Services) loadNodePoolsConfig() nodePoolsConfig {
	var cfg nodePoolsConfig
	if s.Conf == nil {
		return cfg
	}
	if _, err := s.Conf.Get(nodePoolConfigName, &cfg); err != nil {
		logx.Warn("node-pools: 读取分池配置失败，按未配置处理", "err", err)
		return nodePoolsConfig{}
	}
	return cfg
}

// resolveNodePoolGroup 找集群所属的池配置套（对齐原 resolveGroup：取**首个**命中的套）。
func (s *Services) resolveNodePoolGroup(clusterID string) *nodePoolGroupInfo {
	if clusterID == "" {
		return nil
	}
	cfg := s.loadNodePoolsConfig()
	for i := range cfg.Groups {
		g := &cfg.Groups[i]
		if slices.Contains(g.ClusterIDs, clusterID) {
			return &nodePoolGroupInfo{id: g.ID, name: g.Name}
		}
	}
	return nil
}

// compileNodePoolRules 编译集群的池规则（对齐原 compileForCluster）。
//
// 踩坑点：
//   - 规则缺 name 或 selector 为空 ⇒ **跳过该规则**（原版只 warn）；
//   - selector 非法 ⇒ **跳过该规则**（原版 catch KuboardException 后 warn）；
//   - 多套配置都含该集群时，规则按「套序 → 套内规则序」串起来，
//     **首条命中即返回**（原版 resolvePool 的 findFirst 语义）。
func (s *Services) compileNodePoolRules(clusterID string) []compiledPoolRule {
	if clusterID == "" {
		return nil
	}
	cfg := s.loadNodePoolsConfig()
	out := []compiledPoolRule{}
	for gi := range cfg.Groups {
		g := &cfg.Groups[gi]
		if !containsString(g.ClusterIDs, clusterID) {
			continue
		}
		for ri := range g.Rules {
			rule := &g.Rules[ri]
			name := strings.TrimSpace(rule.Name)
			if name == "" {
				continue
			}
			selector := strings.TrimSpace(rule.Selector)
			if selector == "" {
				continue
			}
			parsed, err := parseLabelSelector(selector)
			if err != nil {
				logx.Warn("node-pools: 池规则 selector 非法，已跳过",
					"group", g.Name, "rule", name, "selector", selector, "err", err)
				continue
			}
			out = append(out, compiledPoolRule{poolID: "custom:" + name, poolName: name, selector: parsed})
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// 节点筛选原语（label / taint / nodeStatus）
// ---------------------------------------------------------------------------

// labelSelectorOp 是标签选择器的操作符（对齐原 LabelSelector.Op）。
type labelSelectorOp int

const (
	labelOpExists labelSelectorOp = iota
	labelOpNotExists
	labelOpEquals
	labelOpNotEquals
	labelOpIn
	labelOpNotIn
)

// labelRequirement 是一条标签要求（对齐原 LabelSelector.Requirement）。
type labelRequirement struct {
	op     labelSelectorOp
	key    string
	values []string
}

// labelSelector 是标签选择器（对齐原 LabelSelector）。
type labelSelector struct {
	requirements []labelRequirement
}

// labelKeyPattern / labelValuePattern 对齐原 LabelSelector 的两条正则。
var (
	labelKeyPattern   = regexp.MustCompile(`^[A-Za-z0-9]([-A-Za-z0-9_./]*[A-Za-z0-9])?$`)
	labelValuePattern = regexp.MustCompile(`^([A-Za-z0-9]([-A-Za-z0-9_.]*[A-Za-z0-9])?)?$`)
)

// parseLabelSelector 解析标签选择器（对齐原 LabelSelector.parse）。
//
// 支持：key、!key、key=value、key!=value、key in (a,b)、key notin (a,b)，多条件逗号分隔（AND）。
func parseLabelSelector(selector string) (*labelSelector, error) {
	out := &labelSelector{}
	if strings.TrimSpace(selector) == "" {
		return out, nil
	}
	index := 0
	length := len(selector)
	for {
		index = skipSpaces(selector, index)
		if index >= length {
			if len(out.requirements) == 0 {
				return &labelSelector{}, nil
			}
			return nil, labelSelectorInvalid(selector, "表达式以逗号结尾")
		}
		var req labelRequirement
		if selector[index] == '!' {
			index = skipSpaces(selector, index+1)
			key, next, err := readLabelKey(selector, index, index)
			if err != nil {
				return nil, err
			}
			index = next
			validated, err := validateLabelKey(selector, key)
			if err != nil {
				return nil, err
			}
			req = labelRequirement{op: labelOpNotExists, key: validated}
		} else {
			key, next, err := readLabelKey(selector, index, index)
			if err != nil {
				return nil, err
			}
			validated, err := validateLabelKey(selector, key)
			if err != nil {
				return nil, err
			}
			index = skipSpaces(selector, next)
			req, index, err = readLabelRequirement(selector, index, validated)
			if err != nil {
				return nil, err
			}
		}
		out.requirements = append(out.requirements, req)

		index = skipSpaces(selector, index)
		if index >= length {
			return out, nil
		}
		if selector[index] != ',' {
			return nil, labelSelectorInvalid(selector,
				"位置 "+strconv.Itoa(index)+" 处应为逗号或表达式结束")
		}
		index++
	}
}

// readLabelRequirement 解析「key 之后」的操作符部分（对齐原 readRequirement）。
func readLabelRequirement(selector string, index int, key string) (labelRequirement, int, error) {
	if index >= len(selector) {
		return labelRequirement{op: labelOpExists, key: key}, index, nil
	}
	next := selector[index]
	switch next {
	case ',':
		return labelRequirement{op: labelOpExists, key: key}, index, nil
	case '!':
		if !strings.HasPrefix(selector[index:], "!=") {
			return labelRequirement{}, index, labelSelectorInvalid(selector,
				"位置 "+strconv.Itoa(index)+" 处应为 '!='")
		}
		cursor := skipSpaces(selector, index+2)
		value, next, err := readLabelValue(selector, cursor, index)
		if err != nil {
			return labelRequirement{}, index, err
		}
		validated, err := validateLabelValue(selector, value)
		if err != nil {
			return labelRequirement{}, index, err
		}
		return labelRequirement{op: labelOpNotEquals, key: key, values: []string{validated}}, next, nil
	case '=':
		start := index + 1
		if strings.HasPrefix(selector[index:], "==") {
			start = index + 2
		}
		cursor := skipSpaces(selector, start)
		value, next, err := readLabelValue(selector, cursor, index)
		if err != nil {
			return labelRequirement{}, index, err
		}
		validated, err := validateLabelValue(selector, value)
		if err != nil {
			return labelRequirement{}, index, err
		}
		return labelRequirement{op: labelOpEquals, key: key, values: []string{validated}}, next, nil
	default:
		notIn := strings.HasPrefix(selector[index:], "notin")
		in := strings.HasPrefix(selector[index:], "in")
		if !notIn && !in {
			return labelRequirement{}, index, labelSelectorInvalid(selector,
				"位置 "+strconv.Itoa(index)+" 处存在无法识别的操作符")
		}
		keywordLen := 2
		if notIn {
			keywordLen = 5
		}
		after := index + keywordLen
		if after < len(selector) && selector[after] != ' ' && selector[after] != '\t' &&
			selector[after] != '\n' && selector[after] != '\r' && selector[after] != '(' {
			return labelRequirement{}, index, labelSelectorInvalid(selector,
				"位置 "+strconv.Itoa(index)+" 处的操作符后应紧跟空格或 '('")
		}
		cursor := skipSpaces(selector, after)
		values, next, err := readLabelValueSet(selector, cursor, index)
		if err != nil {
			return labelRequirement{}, index, err
		}
		op := labelOpIn
		if notIn {
			op = labelOpNotIn
		}
		return labelRequirement{op: op, key: key, values: values}, next, nil
	}
}

// readLabelKey 读出一个 label key（对齐原 readKey）。
func readLabelKey(selector string, start, errorAt int) (string, int, error) {
	index := start
	for ; index < len(selector); index++ {
		ch := selector[index]
		if ch == ',' || ch == '!' || ch == '=' || ch == ' ' || ch == '\t' ||
			ch == '\n' || ch == '\r' || ch == '(' || ch == ')' {
			break
		}
	}
	if index == start {
		return "", start, labelSelectorInvalid(selector, "位置 "+strconv.Itoa(errorAt)+" 处缺少 label key")
	}
	return selector[start:index], index, nil
}

// readLabelValue 读出一个 label value（对齐原 readValue）。
func readLabelValue(selector string, start, errorAt int) (string, int, error) {
	index := start
	for ; index < len(selector); index++ {
		ch := selector[index]
		if ch == ',' || ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' {
			break
		}
	}
	value := strings.TrimSpace(selector[start:index])
	if strings.ContainsAny(value, "()") {
		return "", index, labelSelectorInvalid(selector, "位置 "+strconv.Itoa(errorAt)+" 处的值包含非法字符")
	}
	return value, index, nil
}

// readLabelValueSet 读出 (a,b) 形式的值集合（对齐原 readValueSet）。
func readLabelValueSet(selector string, start, errorAt int) ([]string, int, error) {
	if start >= len(selector) || selector[start] != '(' {
		return nil, start, labelSelectorInvalid(selector, "位置 "+strconv.Itoa(errorAt)+" 处的集合缺少 '('")
	}
	close := strings.IndexByte(selector[start:], ')')
	if close < 0 {
		return nil, start, labelSelectorInvalid(selector, "位置 "+strconv.Itoa(errorAt)+" 处的集合缺少 ')'")
	}
	close += start
	values := []string{}
	for part := range strings.SplitSeq(selector[start+1:close], ",") {
		value := strings.TrimSpace(part)
		if value == "" {
			return nil, start, labelSelectorInvalid(selector, "位置 "+strconv.Itoa(errorAt)+" 处的集合包含空值")
		}
		validated, err := validateLabelValue(selector, value)
		if err != nil {
			return nil, start, err
		}
		values = append(values, validated)
	}
	return values, close + 1, nil
}

// validateLabelKey 校验 label key（对齐原 validateKey）。
func validateLabelKey(selector, key string) (string, error) {
	if !labelKeyPattern.MatchString(key) {
		return "", labelSelectorInvalid(selector, "非法 label key: '"+key+"'")
	}
	return key, nil
}

// validateLabelValue 校验 label value（对齐原 validateValue）。
func validateLabelValue(selector, value string) (string, error) {
	if !labelValuePattern.MatchString(value) {
		return "", labelSelectorInvalid(selector, "非法 label value: '"+value+"'")
	}
	return value, nil
}

// labelSelectorInvalid 构造与原版逐字一致的错误文案。
func labelSelectorInvalid(selector, reason string) error {
	return newKBError(http.StatusBadRequest,
		"非法的 labelSelector '"+selector+"'："+reason+
			"（支持 key、!key、key=value、key!=value、key in (a,b)、key notin (a,b)）")
}

// matches 判定标签集合是否满足全部要求（对齐原 LabelSelector.matches）。
func (l *labelSelector) matches(labels map[string]string) bool {
	for i := range l.requirements {
		if !l.requirements[i].matches(labels) {
			return false
		}
	}
	return true
}

// matches 判定单条要求（对齐原 Requirement.matches）。
func (r *labelRequirement) matches(labels map[string]string) bool {
	value, present := labels[r.key]
	switch r.op {
	case labelOpExists:
		return present
	case labelOpNotExists:
		return !present
	case labelOpEquals:
		return present && value == r.values[0]
	case labelOpNotEquals:
		return !present || value != r.values[0]
	case labelOpIn:
		return present && containsString(r.values, value)
	case labelOpNotIn:
		return !present || !containsString(r.values, value)
	}
	return false
}

// taintRequirement 是一条 taint 要求（对齐原 TaintSelector.Requirement）。
type taintRequirement struct {
	key    string
	value  *string
	effect *string
}

// taintSelector 是 taint 选择器（对齐原 TaintSelector）。
type taintSelector struct {
	requirements []taintRequirement
}

// taintEffects 是允许的 effect 集合（对齐原 TaintSelector.EFFECTS）。
var taintEffects = []string{"NoSchedule", "PreferNoSchedule", "NoExecute"}

// parseTaintSelector 解析 taint 选择器（对齐原 TaintSelector.parse）。
//
// 支持 key、key=value、key:effect、key=value:effect；多条件用 ';' 分隔（AND）。
func parseTaintSelector(selector string) (*taintSelector, error) {
	out := &taintSelector{}
	if strings.TrimSpace(selector) == "" {
		return out, nil
	}
	for raw := range strings.SplitSeq(selector, ";") {
		part := strings.TrimSpace(raw)
		if part == "" {
			return nil, taintSelectorInvalid(selector, "存在空的条件")
		}
		req, err := parseTaintRequirement(selector, part)
		if err != nil {
			return nil, err
		}
		out.requirements = append(out.requirements, req)
	}
	return out, nil
}

// parseTaintRequirement 解析单条 taint 条件（对齐原 parseRequirement）。
func parseTaintRequirement(selector, part string) (taintRequirement, error) {
	body := part
	var effect *string
	if bodyRaw, effectRaw, ok := strings.Cut(part, ":"); ok {
		e := strings.TrimSpace(effectRaw)
		if !containsString(taintEffects, e) {
			return taintRequirement{}, taintSelectorInvalid(selector,
				"非法 effect '"+e+"'（允许 NoSchedule / PreferNoSchedule / NoExecute）")
		}
		effect = &e
		body = strings.TrimSpace(bodyRaw)
	}
	key := body
	var value *string
	if equals := strings.IndexByte(body, '='); equals >= 0 {
		key = strings.TrimSpace(body[:equals])
		v := strings.TrimSpace(body[equals+1:])
		if !labelValuePattern.MatchString(v) {
			return taintRequirement{}, taintSelectorInvalid(selector, "非法 taint value '"+v+"'")
		}
		value = &v
	}
	if !labelKeyPattern.MatchString(key) {
		return taintRequirement{}, taintSelectorInvalid(selector, "非法 taint key '"+key+"'")
	}
	return taintRequirement{key: key, value: value, effect: effect}, nil
}

// taintSelectorInvalid 构造与原版逐字一致的错误文案。
func taintSelectorInvalid(selector, reason string) error {
	return newKBError(http.StatusBadRequest,
		"非法的 taintSelector '"+selector+"'："+reason+
			"（支持 key、key=value、key:effect、key=value:effect，多个条件用 ';' 分隔）")
}

// matches 判定 taint 列表是否满足全部条件（对齐原 TaintSelector.matches）。
//
// 语义：**同一条件必须由同一条 taint 满足**（原版对每条要求独立找一条 taint）。
func (t *taintSelector) matches(taints []map[string]any) bool {
	if len(t.requirements) == 0 {
		return true
	}
	for i := range t.requirements {
		if !slices.ContainsFunc(taints, func(taint map[string]any) bool {
			return t.requirements[i].matches(taint)
		}) {
			return false
		}
	}
	return true
}

// matches 判定单条 taint（对齐原 Requirement.matches）。
func (r *taintRequirement) matches(taint map[string]any) bool {
	if taint == nil {
		return false
	}
	k, _ := taint["key"].(string)
	if k != r.key {
		return false
	}
	if r.value != nil {
		v, _ := taint["value"].(string)
		if v != *r.value {
			return false
		}
	}
	if r.effect != nil {
		e, _ := taint["effect"].(string)
		if e != *r.effect {
			return false
		}
	}
	return true
}

// nodeStatusFilter 是节点状态筛选（对齐原 NodeStatusFilter）。
type nodeStatusFilter int

const (
	nodeStatusNone nodeStatusFilter = iota
	nodeStatusReady
	nodeStatusNotReady
	nodeStatusCordoned
	nodeStatusSchedulable
)

// parseNodeStatusFilter 解析节点状态筛选（对齐原 NodeStatusFilter.parse）。
func parseNodeStatusFilter(value string) (nodeStatusFilter, error) {
	if strings.TrimSpace(value) == "" {
		return nodeStatusNone, nil
	}
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "ready":
		return nodeStatusReady, nil
	case "notready":
		return nodeStatusNotReady, nil
	case "cordoned":
		return nodeStatusCordoned, nil
	case "schedulable":
		return nodeStatusSchedulable, nil
	}
	return nodeStatusNone, newKBError(http.StatusBadRequest,
		"非法的 nodeStatus '"+value+"'（允许 ready / notready / cordoned / schedulable）")
}

// matches 判定就绪/封禁组合（对齐原 NodeStatusFilter.matches）。
func (f nodeStatusFilter) matches(ready, cordoned bool) bool {
	switch f {
	case nodeStatusReady:
		return ready
	case nodeStatusNotReady:
		return !ready
	case nodeStatusCordoned:
		return cordoned
	case nodeStatusSchedulable:
		return !cordoned
	}
	return true
}

// ---------------------------------------------------------------------------
// 数量与 JSON 取值辅助
// ---------------------------------------------------------------------------

// parseCPUMillicores 把 CPU 数量串转成毫核（对齐原 KbQuantityUtil.parseCpuToMillicores）。
//
// 支持 n（纳核）/ u（微核）/ m（毫核）/ k（千核）与裸数字；解析失败 ⇒ 0。
func parseCPUMillicores(cpu string) int64 {
	cores := parseCPUCores(cpu)
	if cores <= 0 {
		return 0
	}
	return int64(math.Round(cores * 1000))
}

// parseCPUCores 把 CPU 数量串转成核数（对齐原 KbQuantityUtil.parseCpuToCores）。
func parseCPUCores(cpu string) float64 {
	if cpu == "" {
		return 0
	}
	var cores float64
	switch {
	case strings.HasSuffix(cpu, "n"):
		cores = parseFloatOrZero(cpu[:len(cpu)-1]) / 1e9
	case strings.HasSuffix(cpu, "u"):
		cores = parseFloatOrZero(cpu[:len(cpu)-1]) / 1e6
	case strings.HasSuffix(cpu, "m"):
		cores = parseFloatOrZero(cpu[:len(cpu)-1]) / 1000
	case strings.HasSuffix(cpu, "k"):
		cores = parseFloatOrZero(cpu[:len(cpu)-1]) * 1000
	default:
		cores = parseFloatOrZero(cpu)
	}
	if cores < 0 {
		return 0
	}
	return cores
}

// parseMemoryBytes 把内存数量串转成字节（对齐原 KbQuantityUtil.parseMemoryToBytes）。
//
// 支持 Ki/Mi/Gi/Ti/Pi/Ei（二进制）与 k/K/M/G/T/P/E（十进制）与裸数字；
// 解析失败 ⇒ 0（负数也 ⇒ 0）。
func parseMemoryBytes(mem string) int64 {
	if mem == "" {
		return 0
	}
	multiplier := 1.0
	number := mem
	binary := []string{"Ki", "Mi", "Gi", "Ti", "Pi", "Ei"}
	for i, suffix := range binary {
		if strings.HasSuffix(mem, suffix) {
			multiplier = float64(int64(1) << (10 * (i + 1)))
			number = mem[:len(mem)-len(suffix)]
			break
		}
	}
	if number == mem {
		decimal := []string{"k", "M", "G", "T", "P", "E"}
		values := []float64{1000, 1e6, 1e9, 1e12, 1e15, 1e18}
		for i, suffix := range decimal {
			if strings.HasSuffix(mem, suffix) {
				multiplier = values[i]
				number = mem[:len(mem)-1]
				break
			}
		}
	}
	if number == mem {
		// 裸数字：原版走 Long.parseLong（非整数串 ⇒ NumberFormatException ⇒ 0）。
		v, err := strconv.ParseInt(strings.TrimSpace(mem), 10, 64)
		if err != nil {
			return 0
		}
		if v < 0 {
			return 0
		}
		return v
	}
	value := parseFloatOrZero(number)
	if value < 0 {
		return 0
	}
	return int64(value * multiplier)
}

// parseQuantityLong 解析纯数字数量串（对齐原 NodeSummaryService.parseLong）。
func parseQuantityLong(value string) int64 {
	if value == "" {
		return 0
	}
	v, err := strconv.ParseFloat(value, 64)
	if err != nil {
		logx.Warn("node-summary failed to parse pods quantity", "value", value)
		return 0
	}
	return int64(v)
}

// parseFloatOrZero 解析浮点数，失败 ⇒ 0（对齐原版 catch NumberFormatException 的行为）。
func parseFloatOrZero(raw string) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil {
		return 0
	}
	return v
}

// jsonPathValue 按 "a.b.c" 取嵌套值（对齐原 KbSpelWrapper 的点路径取值）。
func jsonPathValue(obj map[string]any, path string) (any, bool) {
	if obj == nil || path == "" {
		return nil, false
	}
	var cur any = obj
	for seg := range strings.SplitSeq(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		v, exists := m[seg]
		if !exists {
			return nil, false
		}
		cur = v
	}
	return cur, true
}

// jsonPathString 按点路径取字符串值（对齐原 parseWithDefault(path, String.class, null)）。
func jsonPathString(obj map[string]any, path string) (string, bool) {
	v, ok := jsonPathValue(obj, path)
	if !ok || v == nil {
		return "", false
	}
	switch t := v.(type) {
	case string:
		return t, true
	case bool:
		return strconv.FormatBool(t), true
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64), true
	case json.Number:
		return t.String(), true
	}
	return "", false
}

// nodeString 取字符串值（缺失 ⇒ 空串）。
func nodeString(node map[string]any, path string) string {
	v, _ := jsonPathString(node, path)
	return v
}

// nodeOptionalString 取字符串值（缺失/非标量 ⇒ 不存在）。
func nodeOptionalString(node map[string]any, path string) (string, bool) {
	return jsonPathString(node, path)
}

// nodeBool 取布尔值（缺失/非布尔 ⇒ 默认值）。
func nodeBool(node map[string]any, path string, def bool) bool {
	v, ok := jsonPathValue(node, path)
	if !ok || v == nil {
		return def
	}
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return t == "true"
	}
	return def
}

// nodeStringMap 取「对象 → map[string]string」（对齐原 readLabels）。
func nodeStringMap(node map[string]any, path string) map[string]string {
	out := map[string]string{}
	v, ok := jsonPathValue(node, path)
	if !ok || v == nil {
		return out
	}
	m, ok := v.(map[string]any)
	if !ok {
		return out
	}
	for k, raw := range m {
		if raw == nil {
			out[k] = ""
			continue
		}
		switch t := raw.(type) {
		case string:
			out[k] = t
		case bool:
			out[k] = strconv.FormatBool(t)
		case float64:
			out[k] = strconv.FormatFloat(t, 'f', -1, 64)
		default:
			out[k] = fmt.Sprint(t)
		}
	}
	return out
}

// skipSpaces 跳过空白（对齐原 LabelSelector.skipSpaces）。
func skipSpaces(s string, index int) int {
	for index < len(s) {
		switch s[index] {
		case ' ', '\t', '\n', '\r', '\f', '\v':
			index++
		default:
			return index
		}
	}
	return index
}

// sortedKeys 返回 map 的有序键集（对齐上游 TreeMap 遍历序）。
func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
