# 列表排序与增量拉取语义（ISSUE-25）

> 面向**平台侧**（fuxi 平台接入第四批）的契约说明。
> 来源 issue：`yi-nology/kubuddy-service#25`（P1 · fix(paging)）。
> 落定时间：2026-12-14。

## 1. 背景

变更计划与审计是**持续写入**的数据。列表原先只按时间排序：

```
ORDER BY create_time DESC      -- 变更计划
ORDER BY req_time DESC         -- 审计
```

同值记录的相对次序由数据库决定（**未定义**）⇒ 并发写入下用 offset 翻页会出现：

1. **漏记录**：第 2 页查询时前面插进了新记录，offset 位移把一条旧记录挤到已翻过的区间；
2. **重复记录**：同一条记录在两页都出现；
3. 同秒创建的多条记录相对次序不定 ⇒ 同步到平台的顺序不确定。

## 2. 服务端保证：列表是**全序**

所有列表排序都追加**唯一 tiebreaker**（主键 `id`，各表唯一）⇒ 任意两行都有确定先后。

| 列表 | ORDER BY | 落点 |
|---|---|---|
| 变更计划列表 `GET /api/mcp.kuboard.cn/v4/change-plans` | `create_time DESC, id ASC` | `biz/service/change_plan.go` |
| 变更计划汇总（内部，limit 200） | `create_time DESC, id ASC` | `biz/service/change_plan_task_summary.go` |
| 近期终态计划（内部，limit 100） | `create_time DESC, id ASC` | `biz/service/change_plan_task_summary.go` |
| 活跃计划（内部，limit 50） | `create_time ASC, id ASC` | `biz/service/change_plan_task_summary.go` |
| 审计事件列表 `GET /api/audit.kuboard.cn/v4/audit-event` | `req_time DESC, id ASC`（白名单排序时 `<列> <方向>, id ASC`） | `biz/service/audit.go` |
| 审计修订历史 | `req_time DESC, id ASC` | `biz/service/audit.go` |
| 审计会话汇总（按 `session_id` 聚合） | `end_time DESC, session_id ASC` | `biz/service/audit.go` |
| 集群同步任务日志 | `create_time DESC, id ASC` | `biz/service/cluster_extra.go` |

- **tiebreaker 方向固定 `id ASC`**：与本仓既有口径（ISSUE-138 白名单命中路径）一致；
  tiebreaker 的职责是「唯一化」而不是「排序偏好」，方向不影响全序性。
- **会话汇总用 `session_id`**：汇总行按 `session_id` 聚合 ⇒ 主键 `id` 不在结果集里
  （PG 下 `ORDER BY id` 会报「must appear in the GROUP BY clause」）⇒ 用聚合键兜底，
  每组唯一 ⇒ 仍是全序。
- **统一实现**：`biz/service/list_sort.go` 的 `orderStable(q, primary)` /
  `stableOrderClauses(primary)`；缺省排序路径（`listSortOrder`）同样带 tiebreaker。

## 3. 平台侧增量拉取协议（不漏不重）

**前提**：服务端列表是全序（§2）。

1. 客户端记住**上次拉到的最新一行**作为水位 `(create_time, id)`；
2. 本次从第 1 页往后翻，**遇到水位行即停** ⇒ 停线以上（本轮新增 / 更新）就是增量；
3. 同一 `id` 只认第一次 ⇒ 翻页途中有并发写入时 offset 位移造成的重复被吃掉；
4. 拉完一页即按 `pageSize` 继续，直到命中水位行或列表耗尽。

**为什么这样不漏**：全序下，水位以上的记录一定排在水位之前 ⇒ 翻页必然经过它们；
并发写入的新记录时间戳更新 ⇒ 落在水位之前 ⇒ 下一轮一定拉到。
**为什么这样不重**：同一 `id` 去重；水位本身不会被重复计入。

**参考实现**（仓内可执行契约，`biz/service/list_sort_stable_test.go` 的
`pullPlansIncremental`）：拉取协议逐行照做即可。

## 4. 边界（明确不做的事）

- **offset 翻页在并发写入下不保证快照一致**：两页之间的数据集是活的；
  上面的协议保证的是「不漏不重」，不是「快照一致」。需要快照一致请在客户端侧
  按水位收敛窗口。
- **本轮不新增对外 REST 参数 / 路由**：主端口的路径与参数集合是**对拍契约面**
  （README §7.2 首段），而 819 例黄金对拍在外部环境执行（本仓无对拍执行器）
  ⇒ 无法在本轮核验「新增 query 参数」是否破坏契约面。issue #25 的判据允许
  「游标翻页接口**或**语义声明」⇒ 本轮走语义声明路线：
  **对外参数、响应结构、`pageNum/pageSize` 默认值（1/10）与 `pageSize ≤ 100`
  校验全部不变**。
- **索引是性能项，不是正确性项**：全序由 ORDER BY 保证，与索引无关。

## 5. 索引落点

| 表 | 索引 | 何时生效 |
|---|---|---|
| `kb_mcp_change_plan` | `(user_id, create_time, id)` | DDL 脚本 `kb_list_sort_tiebreaker_idx.sql`（mysql/postgre 双轨） |
| `kb_mcp_change_plan` | `(user_id, status, create_time, id)` | 同上 |
| `kb_cluster_sync_task_log` | `(cluster_sync_task_id, create_time, id)` | 同上 |
| `kb_audit_event_YYYYMM` | `(req_time, id)` | **仅新建月表**（运行时建表时建；存量月表不做阻塞式索引重建，靠 `req_time` 单列索引 + 主键 tie-breaker 兜底） |

## 6. 验证

- `biz/service/list_sort_stable_test.go`：
  `TestStableOrderClauses` / `TestAuditSessionSummaryOrderClauses`（口径）、
  `TestOrderStableEmitsTiebreakerInSQL`（SQL 真带 tiebreaker）、
  `TestChangePlanListOrderIsTotalOrder`（同值行也是全序）、
  `TestPaginationUnderConcurrentWritesNoLossNoDup`（并发写入下不漏不重）、
  `TestListSortSitesCarryTiebreaker`（防漏：源码扫描，点名落点不许退回裸 `Order()`）。
- **变异自证**（2026-12-14）：把 helper 的 tiebreaker 去掉 ⇒
  `TestChangePlanListOrderIsTotalOrder` 转红且实测同值行次序退回插入序
  `[plan-01 plan-00 plan-03 plan-02 plan-05 plan-04]`；把某个落点退回裸
  `Order("create_time DESC")` ⇒ `TestListSortSitesCarryTiebreaker` 转红。
  ⇒ 判据有牙齿，不是恒绿。
- **未做**：819 例黄金对拍在外部环境执行，本仓无对拍执行器 ⇒ 本轮**未**核验
  对拍面零漂移（见 `docs/security/vuln-baseline.md`）。
