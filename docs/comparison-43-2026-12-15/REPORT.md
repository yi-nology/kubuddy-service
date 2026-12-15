# 43 环境部署 + 回归 + 深度迭代（2026-12-15）

环境：k3s43（`kubectl --context k3s43`，10.60.226.43，三台 aarch64 v1.32.5）。

- 复刻：`http://10.60.226.43:30893`（流式/指标 `:30894`）
- 原版对照：`http://10.60.226.43:30895`

## 0. 结论

- 把 **v0.3.16 + 5190932（ISSUE-121 第 3 项）** 的 KuBuddy 后端与重编前端部署到 43，线上指纹逐字节核对一致；
  部署后 `app_build_info`、`kubuddy_cluster_sync_last_success_timestamp_seconds` 等新指标首次在现网验证到值。
- 现网观测 + 回归中发现并修复 **5 个真实问题**（4 个新登记 ISSUE-153~156 + 关闭历史 ISSUE-101），均带单测：
  - ISSUE-153 集群同步最近成功时间指标恒为 0；
  - ISSUE-154 存量审计月表缺列兜底每条写入双重 DB 往返 + 每事件刷 WARN（性能/日志）；
  - ISSUE-155 受限集群 401/403 同步失败按资源刷两条 WARN（43 单轮 54 条）；
  - ISSUE-156 `app_build_info` 构建元信息恒为 unknown；
  - ISSUE-101 DDL 咨询锁键缺目标库维度。
- 最终版本 43 复测：定向 10 页 **9 PASS / 1 EMPTY（已知）/ 0 FAIL**；启动后日志 WARN 从单轮 54 条降到 2 条
  （其中 1 条为审计缺列首次发现，1 条为慢请求 accesslog）；后端全量单测、前端单测均通过。

## 1. 部署记录

| 项 | 值 |
|---|---|
| 后端版本 | `v0.3.16` + commit `f21a033`（含 5190932 ISSUE-121 第 3 项 + 本轮 4 个修复提交） |
| 首个部署（本轮开始） | HEAD `5190932`，二进制 sha256 `fcaa4d81…`，`version=v0.3.16 commit=""` |
| 最终部署 | 二进制 sha256 `37b247bd2f18012f…`（`-trimpath -tags timetzdata` + 两套版本 ldflags 注入） |
| 前端 | 现仓 HEAD 重建 `build:ele`，`index.html` sha256 `740c7f32b81fee16…`，线上逐字节一致 |
| 投递 | `bash deploy/k3s43/deploy.sh apply` 全绿（整包 cp sha 一致、/ping 200、首页 200） |
| 日志 | `version=v0.3.16 commit=f21a033 buildTime=2026-12-15T07:04:34Z` |
| 指标 | `app_build_info{branch="main",build_time="2026-12-15T07:04:34Z",commit="f21a033",service="kubuddy"} 1` |
| 同步指标 | `kubuddy_cluster_sync_last_success_timestamp_seconds 1.797318532e+09`（随后续同步继续前移） |

## 2. 现网观测发现（43 实测证据）

### 2.1 新指标面「有名字没数据」

部署 v0.3.16 后抓取 `:30894/metrics`：

```
kubuddy_cluster_sync_last_success_timestamp_seconds 0
app_build_info{branch="unknown",build_time="unknown",commit="unknown",service="kubuddy"} 1
```

而 `kubuddy_cluster_sync_clusters{status="ready"} 21`、sync 任务大量 success ⇒ 指标死值。
根因与修复见 ISSUE-153 / ISSUE-156。最终部署后两者均已有正确值（见 §1 表格）。

### 2.2 审计月表缺列每条写入都告警

新 Pod 启动后第一次登录即出现：

```
level=WARN msg=审计月表缺列，已省略该列重试 table=kb_audit_event_202612 column=event_id
```

`kb_audit_event_202612` 建于引入 `event_id` 之前（`SHOW COLUMNS` 确认无该列）⇒ 旧实现每条审计写入
先撞 Unknown column 失败再省略列重试。修复后连续 3 次登录仅首次出现 1 条 WARN，后续静默且登录均 200。

### 2.3 受限集群 403 日志刷屏

升级后一轮全量同步日志统计：**54 条 WARN**（其中 26 条 `资源全量同步失败`），全部来自
`k3s43-restricted`（`a3572cfsc2kg`）的 RBAC 403。修复后同一轮只输出一条：

```
level=INFO msg="集群部分资源无权同步，本轮已跳过（RBAC/凭据）" cluster=a3572cfsc2kg skipped=26 status=403
```

## 3. 测试

### 3.1 自动化测试

- 后端：`go test ./pkg/... ./biz/... ./router/... ./rpcx/... -count=1` 全绿；新增 4 个回归测试文件
  （`obs_metrics_refresh_test.go` / `audit_omit_cache_test.go` / `cluster_sync_denied_log_test.go` / `ddl_lock_key_test.go`）；
- 前端：`pnpm run test:unit` 通过（EXIT=0）；
- 台账：`python3 tools/check_ledger_index.py` OK（99 个可判状态一致）。

### 3.2 43 页面回归

- 全量 266 页巡检本轮跑到 **79 页** 后主动停止：CR 页每页固定等待 ~21s，全量预计还需数小时；
  已跑部分 4 个 FAIL 全是已知「分组节点渲染 404 页」（`/k8s/cluster-resources`、`/k8s/cr/app.k8s.io`、
  `/k8s/cr/chaosblade.io`、`/k8s/cr/clickhouse-keeper.altinity.com`，与 12-14 报告 §4.2 一致），无新 FAIL。
- 最终版本定向 10 页：

```
[✓] /home/index             rows=11  total=-     1242ms
[✓] /k8s/workload           rows=20  total=946   1782ms
[✓] /k8s/api/nodes          rows=40  total=64    1627ms
[✓] /config/health          rows=71  total=-     1370ms
[✓] /cluster/clusters       rows=20  total=23    1319ms
[✓] /auth/users             rows=7   total=1     1234ms
[✓] /audit/event            rows=5   total=5     1227ms
[✓] /k8s/api/pods           rows=40  total=1757  1552ms
[✓] /k8s/config-storage     rows=40  total=1260  1467ms
[·] /helm/releases          rows=0              1259ms（已知：默认 namespace 无 release）
摘要：PASS 9 / EMPTY 1 / FAIL 0
```

## 4. 本轮 Issue 与修复

| Issue | 类型 | 改动 | 验证 |
|---|---|---|---|
| ISSUE-153 | 可观测性 | `refreshRuntimeMetrics` 落 `kubuddy_cluster_sync_last_success_timestamp_seconds` | 单测 + 43 指标非 0 |
| ISSUE-154 | 性能 | 审计缺列 omission 每表缓存（TTL 10m，首见才 WARN，过期自愈） | 单测 + 43 连续登录只 1 条 WARN |
| ISSUE-155 | 运维/日志 | 401/403 同步日志降 Debug + 每轮每集群一条汇总 Info | 单测 + 43 单轮 54 WARN → 1 Info |
| ISSUE-156 | 可观测性 | Makefile/Dockerfile/43 部署文档注入 oekit/core/version 变量 | 43 `app_build_info` 有 commit/branch/build_time |
| ISSUE-101 | 后端正确性 | DDL 咨询锁键加当前库名维度 | 单测；43 新键启动成功 |

提交（kubuddy-service `main`，本地）：`61e8fe0` / `39b8760` / `f00af32` / `f21a033` + 文档提交。
kubuddy 仓：`deploy/k3s43/README.md` 构建命令同步更新。

## 5. 未做 / 边界

- **GitHub 提 issue 未做**：本机 `gh` 未登录且无 `GH_TOKEN`/`GITHUB_TOKEN`，git 凭据也不含可用 token；
  ISSUE-153~156 已按仓内台账口径登记在 `docs/ISSUES.md` 并同步索引；待有凭据后补开 GitHub issue。
- 全量 266 页回归本轮未跑完（79/266，原因见 §3.2）；未对「全量 EMPTY 页用 kubectl 逐页点数」复做。
- 43 环境 ISSUE-142（两个集群凭据 401）与 ISSUE-143（受限 SA 权限）仍未处置（环境侧动作）。
- ISSUE-101 的 TCP 假死会话锁仍依赖服务端 `wait_timeout` / 人工 KILL（客户端无法单方面释放）。
- Nacos 配置中心与 OTLP collector 真实链路仍未验证（沿用 ISSUE-151/152 的未做声明）。
