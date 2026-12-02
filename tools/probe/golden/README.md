# 819 契约黄金基线（spa-golden-orig）

本目录是**框架层行为契约**（SPA 兜底 / 未知方法 / OPTIONS / 写方法 403-405-404 / MCP 401 / 白标 500 …）
的 819 例黄金样本。采集脚本：`tools/probe/probe_spa_contract.py <base> <out.json>`；
比对脚本：`tools/probe/diff_contract.py <base> --golden <file>`（或 `--files A B`）。

## 文件说明

| 文件 | 说明 |
|---|---|
| `spa-golden-orig.json` | **当前滚动基线**（= v4.3.7.1 健康态快照）；门禁默认比对它 |
| `spa-golden-orig-v4371-20261202.json` | v4.3.7.1 **健康态**快照（与上一行同内容，留版本痕迹） |
| `spa-golden-orig-v4371-damaged-20261202.json` | v4.3.7.1 **受损态**快照，**仅作证据留档，不要用于比对**（见下） |
| `spa-golden-orig-v4330-20261201.json` | v4.3.3.0 快照（历史版本） |
| `spa-golden-orig-20261114-mcp-enabled.json` | 2026-11-14 快照（历史版本） |
| `query_spec.json` | query 语义用例清单（`tools/probe/probe_query_semantics.py` 用） |
| `SHA256SUMS` | 上述快照的校验和 |

## ⚠ 受损态快照为什么存在（ISSUE-119）

`spa-golden-orig-v4371-damaged-20261202.json` 是 2026-12-02 03:24 采集的旧基线。
采集时原版实例的**内置 kuboard 作用域绑定已被探针的破坏性用例物理删除**，且权限缓存
尚未命中过期 ⇒ 原版 admin 在 kuboard 域返回 **403** ⇒ 该基线把「admin 被夺权」固化成了
「期望结果」（819 例里 623 例与健康态不同）。

根因与治理见 `docs/ISSUES.md` 的 ISSUE-119：

- 上游 `KuboardUserAuthorityCacheSupport.getCachedKuboardUserAuthority` 是
  `@Cacheable("KuboardUserAuthority")` ⇒ 缓存**整个权限对象**（TTL 30 分钟 / 容量 500），
  而 `ClusterService.deleteClusterById` 物理删除 `scope_cluster=''` 的绑定时**从不驱逐**该缓存；
- 复刻端已对齐该语义（`pkg/auth/authority.go` 缓存权限对象内容 ＋ 按用户精确驱逐）；
- `tools/diff.sh` 新增「复位内置角色绑定」步骤 ＋ `tools/probe/probe_admin_authorized.py`
  前置闸 ⇒ 采集/比对前两侧状态必然一致。

⇒ **采集金文件前必须先过授权自检**（`probe_admin_authorized.py`），否则会再次采到受损态。
