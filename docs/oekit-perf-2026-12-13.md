# oekit 缓存原语收口与热路径优化（2026-12-13）

依据 oekit 模块矩阵（<https://oekit.github.io/llms.txt>）把仓内手搓的缓存/并发原语
换成 oekit 对应件，并修掉一处真实缺陷。

## 改动面

| # | 位置 | 性质 | 说明 |
|---|---|---|---|
| 1 | `biz/service/cluster_cache2.go` | perf | search 端点逐对 `Count` → 每类型一条 `GROUP BY` 聚合 |
| 2 | `biz/service/cluster_cache2.go` | **bug** | kindMap 清扫误删正命中 |
| 3 | `biz/service/authtime.go` | perf/bug | Kb-Auth-Time 条目 → `oekit/pkg/cache.LocalCache` + singleflight |
| 4 | `biz/service/oidc_impl.go` | bug | OIDC state → `oekit/pkg/cache.LocalCache`（过期回收） |
| 5 | `biz/service/mcp_tools_pod_exec.go` | perf/bug | exec 并发闸 → 互斥锁计数 map，归零删键 |
| 6 | `biz/service/cluster_cache_list.go` | perf | 列表只取本页涉及的集群名 |

## 性能

### search 端点：逐对 Count → 聚合

原实现对每个 (类型 × 集群) 组合各打一次 `Count`：

```
for _, t := range types {            // 约 28 类
    for _, cl := range clusters {      // 约 43 集群
        Count(cluster_id, api_group, resource, name LIKE)
    }
}
```

⇒ 一次搜索 = 28 × 43 = **1204 次 LIKE 全表扫**。

改为每类型一条聚合（`GROUP BY cluster_id`），零命中组合直接跳过取行：

```
for _, t := range types {
    typeTotals := s.searchTypeTotals(clusters, t, keywordLike)  // 1 条
    for _, cl := range clusters {
        total := typeTotals[cl.ID]
        if total == 0 { continue }      // 零命中 ⇒ 无需取行
        ...Find(limit perTypeLimit+1)
    }
}
```

⇒ 一次搜索 = **28 条聚合** + 仅对有命中的组合取行。

**现网 MySQL 8.0.46 实测**（home-k8s 集群数据放大到 20 集群 × 29 类型 = 30240 行）：

| 口径 | 查询数 | 耗时 |
|---|---|---|
| 旧（逐对 Count） | 580 | **4495 ms** |
| 新（每类型聚合） | 29 | **223 ms** |

≈ **20 倍**。

### kindMap 写路径

原实现每次写入都 `Range` 整个 map 数一遍条目（O(n)）判断是否清扫，而写入发生在
**每条兄弟资源**的灌入路径上 ⇒ 一次发现文档（数十个兄弟）触发数十次全表扫描 ⇒
条目上千后写入成本随 n 线性上升（O(n²)）。改为原子计数（O(1)）。

### 其它

- **cluster-cache 列表**：集群名原为无 `WHERE` 全表拉 `kb_cluster`，改为只取本页涉及的集群。
- **Kb-Auth-Time 条目并发重建**：合并（`oekit/concurrency/singleflight`）⇒ 同一用户并发请求不再各自查库重建。
- **exec 并发闸**：改互斥锁 + 计数 map ⇒ 键数不随用户数无界增长（原实现只增不减，每个用过 exec 的用户永久留一条），并去掉每次调用的 `new(int32)` 分配。

## 缺陷修复

### kindMap 清扫会误删正命中

哨兵时间戳与映射值分存在两张 map 里：

```
var kindMapCache      sync.Map  // key -> *kindInfo
var kindMapNotFoundAt sync.Map  // key -> time.Time
```

同一个 key **先落哨兵**（400 缓存）、**后被正命中覆盖**时，旧时间戳仍留在
`kindMapNotFoundAt` ⇒ 清扫按该表删 key ⇒ 把**正命中**一起删掉，与原版
「只清 NOT_FOUND 哨兵、正命中保留」相悖 ⇒ 下次请求又去打 apiserver。

修法：清扫按**当前值**判定哨兵（`info.Resource == "NOT_FOUND"`）；正命中覆盖哨兵时
同步作废旧时间戳。

### 两处无界增长

- **OIDC state**：原实现只在「消费 state」时删 ⇒ 用户发起登录后**放弃回调**
  （关页面 / 超时 / IdP 报错）的 state 永久滞留 ⇒ 内存随登录尝试数无界增长。
- **Kb-Auth-Time 条目**：原实现只在**读取**时判过期 ⇒ 用户登录一次后不再访问，
  其条目永远滞留。

两处换成 `oekit/pkg/cache.LocalCache`（TTL + 后台清扫 + 容量上界）。

state 的「取并删」用同一把锁完成 ⇒ 一次性消费语义不变（先读后删会让两个并发回调
都读到条目；先删后读会让 A 读不到自己发起的 state）。

## 验证

### 仓内

- `make check` 全绿（vet + test + fmt + lint + version-check + diff-gate + gates）
- `go test -race` 全量无竞争
- 新增 6 项单测：
  - `TestKindMapPurgeKeepsPositiveHit`（清扫不误删正命中）
  - `TestKindMapPurgeRemovesSentinel`（清扫确实清哨兵）
  - `TestKindMapSizeTracksEntries`（计数与条目数一致）
  - `TestSearchTypeTotalsMatchesPerClusterCount`（聚合 ≡ 逐集群 Count，真实 SQL 复算）
  - `TestPodExecGateLimitsConcurrency` / `TestPodExecGateReleasesKeyWhenIdle`（闸上限 + 归零删键）
  - `TestOidcStateConsumedOnce`（state 一次性消费）

### 现网（home-k8s，`kubuddy-service` 已换装本版二进制，sha256 双向核对）

- 受影响端点全部 200：`cluster-cache/search`、`cluster-cache`（列表）、
  `cluster-cache/resource-name-to-kind`、`cluster-cache/searchable-types`、`login-menu`
- search 的 7 组 `total` 与**现网 MySQL 直查真值逐项一致**
  （pods 67 / namespaces 12 / events 563 / deployments 41 / statefulsets 2 /
  customresourcedefinitions 65 / services 43）
- 列表项 `clusterName` 正确（home-k8s）
- search 连打 12 次全部 200，Pod 0 重启

现网只有 1 个集群，故 search 的聚合收益在单集群下不明显；20 集群规模的量化对比见上表。

## 未纳入

`biz/service/cluster.go`、`cluster_extra.go`、`cluster_import_secret_error_test.go` 是同仓
其他会话的在途改动（导入路径 400/500 分型，kubuddy#10），与本次无关 ⇒ 按显式路径
未纳入本提交。