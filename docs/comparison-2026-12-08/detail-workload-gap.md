# 资源详情页深对（Pods / Deployments / 工作负载）—— 43 环境，2026-12-08 起，2026-12-09 复验

> 触发：12-08 的「逐页逐按钮点击对拍」只覆盖 **50 个列表/配置页**，详情页是空白层。
> 本文记录从「发现差距」到「全部修复 + 同对象复验」的完整过程，**并如实列出刻意不做的残留差异**。
>
> 状态：**D1–D10 与后续同对象复验发现的 N1–N7 均已修复并活体验证**；
> 残留差异见 §5（均为「原版依赖后端能力 / 本仓主动取舍」的刻意差异，不是遗漏）。

## 0. 环境与口径

| 侧 | 入口 | 版本 |
| --- | --- | --- |
| 原版 Kuboard | http://10.60.226.43:30895 | v4.3.7.1 |
| 复刻 KuBuddy | http://10.60.226.43:30893 | 0.3.1（2026-12-09 14:00 最终部署） |

| 项 | 值 |
| --- | --- |
| 视口 | 1440×900，zh-CN |
| 采集器 | `kubuddy-frontend/tools/` 下：`kb_detail_probe.mjs`（整页采样）、`kb_detail_interact_check.mjs`（元信息/事件计数交互）、`kb_events_paging_check.mjs`（分页）、`kb_events_count_check.mjs`（分时观测真实事件数，用于排除「0/0 是回归」）、`kb_batch_exec_check.mjs`（批量执行）、`kb_yaml_save_check.mjs`（YAML 保存，拦截 PUT 不落库）、`kb_terminal_shell_check.mjs`（终端 shell 下拉）、`kb_view_events_check.mjs`（查看事件 / 元信息折叠）、`kb_share_check.mjs`（分享不跳转） |
| **同对象对拍** | 两侧同指 k3s43 的 `alert-platform/alert-platform-api`：原版集群 id `a2mrz71m66f4`，复刻 `a1nexfdjki68`。经 apiserver 确认是**同一对象**（uid `5bd23420-e872-4458-b4e4-3dd7f49282b6`），不是各自列表首行。 |
| 产物 | `docs/evidence/detail-2026-12-08/before/*.json`（修复前）、`after/*`（修复后，含截图与 JSON） |

第一批（12-08 21:1x）两侧抽到的是**各自列表首行**，因此只比结构、不比取值，且发布进度块存在
「健康态是否也渲染」的条件性风险。**这个风险在 12-09 的同对象对拍中已消除**：原版健康态
（2/2 就绪）确实渲染发布进度 + 11 条发布版本历史 + 副本集容器组列表。

## 1. 第一轮差距（D1–D10）—— 全部已修

| 编号 | 级别 | 差距（修复前） | 落点 | 复验 |
| --- | --- | --- | --- | --- |
| D1 | P1 | Deployment 等工作负载详情缺**网络页签** | `detailHelpers.ts` 的 `detailTabsOf`（network 插在 yaml **之前**）、`components/WorkloadNetworkPanel.vue` | 两侧页签均为 详情/网络/YAML/关联资源 |
| D2 | P1 | 缺**发布进度**块 | `workloadStatus.ts`（原版 `workloadStatus.js` 逐字移植）、`components/WorkloadStatusStrip.vue` | 同对象两侧均渲染，指标集逐项一致 |
| D3 | P1 | 缺**发布版本历史**（副本集序列 + 回滚 / 查看副本集 YAML / 删除副本集） | `workloadRelations.ts`、`components/WorkloadRevisions.vue` | 两侧均 11 条，按钮集合一致 |
| D4 | P1 | 缺**副本集与容器组列表**（未就绪/失败 + 节点 + 删除容器组） | `components/WorkloadReplicaSets.vue` | 两侧均渲染 |
| D5 | P1 | 缺**容器级终端**入口（容器行只有「日志」） | `detail.vue` 容器表行内动作 | 有「终端」**分裂下拉**（bash/sh/cmd/powershell），与原版一致 |
| D6 | P2 | 事件区缺「全部事件 / 仅看告警」与「已显示 N 条，共 M 条」 | `detail.vue` 事件块 | 一致（详见 §3 N3/N4） |
| D7 | P2 | 缺「追踪日志」「下载日志」入口 | `detail.vue` 容器行 | 均有（下载日志的实现差异见 §5） |
| D8 | P2 | 缺「编辑 / 创建副本 / CI/CD 集成 / 更多」头部动作 | `detail.vue` 头部动作区 | 一致（另有 YAML 按钮，见 §3 N5） |
| D9 | P3 | 状态条件表单形态差（原版时序行，复刻表格） | `components/PodConditionTimeline.vue` | Pod 详情已改时序行，与原版一致 |
| D10 | 定性 | 复刻 Pod 详情多出「端口代理」 | —— | **定性为形态差，不是自造**：原版端口代理在后端 `proxy-discover` 能力上，复刻保留独立按钮入口，不回退功能 |

## 2. 第二轮（同对象复验）发现的缺陷 —— 全部已修

同对象对拍（两侧同指 `alert-platform-api`）把「结构对得上」推进到「取值与口径也对得上」，
随之暴露 7 处新的口径缺陷：

| 编号 | 缺陷（修复前） | 原版逐字口径 | 修复 |
| --- | --- | --- | --- |
| N1 | 发布进度指标**多一项「已更新」**，且 `current` 标成「最新」、`updated` 标成「已更新」 | `期望 → 就绪 → 可用〔非 STS〕\|当前〔STS〕 → [已调度]〔DaemonSet〕 → 最新(updated) → [不可用]`；Deployment 共 **5 项** | `workloadMetrics` 重写；补指标 tone、tooltip、`#短版本号`、DaemonSet 告警条、「还有 N 项/收起」 |
| N1' | DaemonSet 的 `scheduled` 误用 `desiredNumberScheduled`（恒等于期望） | `status.currentNumberScheduled` | 已改；「N 个节点尚未调度容器组」告警才会出现 |
| N2 | 阶段文案「发布中/发布完成/发布失败/已缩容为 0/未调度」 | `进行中 / 已完成 / 失败 / 已暂停 / 已缩容到 0 / 尚未调度` | `workloadPhaseText` 逐字对齐（补 `paused` 分支） |
| N3 | 事件区一次全取，**无分页** | `pageSize=10` +「已显示 N 条，共 M 条」+「查看更多」；「仅看告警」过滤后为空且仍有未加载页则自动再翻 | `detail.vue` 客户端切片复刻该口径（原版是服务端分页，见 §5） |
| N4 | 事件时间列显示原始 ISO（`2026-12-09T04:07:35Z`） | 相对时间（「7 分钟前」） | 改用 `formatRelativeTime` |
| N5 | 头部缺独立 **YAML** 按钮 | `编辑 / 调整镜像版本 / 重启 / CI/CD 集成 / YAML / 创建副本 / 更多`；点开是**可编辑** YAML 对话框，保存 PUT 回 apiserver | 新增 `components/YamlEditorDialog.vue`（CodeMirror 可编辑 + 保存 PUT） |
| N6 | 「更多细节」默认**展开**且平铺 API 版本/标签/注解 | `K8sMetadata`：默认**收起**；展开后 UID / resourceVersion / generation + 标签块 + 注解块（各默认前 3 条，「展开全部 N 项」） | `detailHelpers.ts` 的 `metaTechRows`/`metaKvEntries` + `detail.vue` 折叠块 |
| N7 | 容器块缺「**批量执行**」 | `BatchExecDialog` + `resolvePods`（ownerRefs → 选择器 → 列同工作负载容器组） | 新增 `batchExec.ts`（原版 `resolvePods` 逐字移植）+ `components/PodBatchExecDialog.vue`（并发/超时/按容器组分页签） |

### 2.1 复验证据（2026-12-09 13:3x–14:0x，活体；14:00 最终构建后重跑了批量执行 / YAML 保存 / 终端下拉 / 分享）

| 项 | 验证方式 | 结果 |
| --- | --- | --- |
| 发布进度指标集 | 同对象整页采样 | 两侧均 `已完成 / 发布进度 2 / 2 / 期望 2 就绪 2 可用 2 最新 2 不可用 0` |
| 更多细节折叠 | `kb_detail_interact_check.mjs` | 默认不出现 UID；展开后出现 UID + 标签 N + 注解 N |
| 事件分页 | `kb_events_paging_check.mjs`（`page.route` 构造 25 条） | 初始 `10/25` + 查看更多 → 点 1 次 `20/25` → 点 2 次 `25/25` 且按钮消失；「仅看告警」= `9/25`（25 条中 Warning 恰 9 条） |
| 事件相对时间 | 整页采样 | `几秒前 / 1 分钟前 / 1 小时前` |
| 头部 YAML | `kb_detail_interact_check.mjs` | 按钮存在；点开弹窗标题「编辑 YAML · <对象名>」，CodeMirror 编辑器 + 保存按钮 |
| 批量执行（成功） | `kb_batch_exec_check.mjs`（实跑 `echo kubuddy-batch-exec-ok`） | 2/2 **成功**，输出 `kubuddy-batch-exec-ok`，不含 Status JSON |
| 批量执行（失败） | 同上，`KB_CMD='ls /definitely-missing-xyz'` | 2/2 **失败**，原因 `command terminated with non-zero exit code…exit code 1`，输出为 stderr |
| 事件空态 | 0 事件对象（alert-platform 的事件已被 TTL 回收） | 档位与「已显示 N 条」工具条**不渲染**，只留「没有与 <名> 关联的事件」 |
| 元信息 finalizers | PVC `argus/argus-data` | 渲染 `Finalizers` + `kubernetes.io/pvc-protection` 标签 |
| YAML 保存 | `kb_yaml_save_check.mjs`（`page.route` 拦截 PUT，**不写入真实对象**） | 发出 `PUT /k8s-api/<cid>/apis/apps/v1/namespaces/alert-platform/deployments/alert-platform-api`，body 为编辑后的 Deployment（含探针注解），保存后弹窗关闭 |
| 终端 shell 下拉 | `kb_terminal_shell_check.mjs` | 下拉项 `bash / sh / cmd / powershell`；点 `sh` ⇒ URL `…/exec?container=api&shell=sh` |
| 「查看事件」 | `kb_view_events_check.mjs`（fuxi/fuxi-artifact，0/1 异常态） | 滚动位置 0→514，事件区 top 514→0 ⇒ 滚到事件区 |
| 「展开或收起元信息」 | 同上（更多 → 展开或收起元信息） | 收起前有「集群」行，收起后消失 |
| 「分享」 | `kb_share_check.mjs` | URL **不变**（不跳转）；43 是 http+IP 非安全上下文 ⇒ 提示降级为「浏览器不允许自动复制，请手动复制地址栏」 |

> 分页验证用 `page.route` 构造数据的原因：43 上同一 uid 的对象事件数最多 9 条（apiserver 的 Event
> TTL 默认 1 小时，历史事件已大量回收），真实数据触不到翻页。构造数据只替换响应体，页面逻辑全真实。

## 3. 单元测试

`kubuddy-frontend/apps/web-ele/src/views/k8s/resource/__tests__/workloadDetail.test.ts` —— **32 passed**
（另 `api/core/__tests__/execstream-base-url.test.ts` 5 例通过，合计 37）。

覆盖：发布状态计算（含 DaemonSet/StatefulSet 分支、失败条件、异常条件）、指标集与顺序与文案、
短版本号、DaemonSet 告警条、副本集版本列表与回滚体、镜像摘要、service 匹配与网络面板排序、
批量执行目标解析、元信息行与 YAML 解析。

⚠️ 原测试断言了**错误的**指标顺序（`desired,ready,available,current,updated,unavailable`）与
错误的阶段文案（「发布中/发布完成/…」），本轮已随代码一并修正为原版口径。

## 4. 复现

```bash
cd kubuddy-frontend
CHROME="$HOME/Library/Caches/ms-playwright/chromium-1255/chrome-mac-arm64/Google Chrome for Testing.app/Contents/MacOS/Google Chrome for Testing"

# 同对象整页采样（两侧同指 k3s43 的 alert-platform-api）
KB_PASS="$(awk -F= '/^KUBUDDY_ADMIN_PASSWORD=/{sub(/^[^=]*=/,"");print}' ~/.kb-local/kubuddy-admin-kb-orig.env)" \
  node tools/kb_detail_probe.mjs --base http://10.60.226.43:30895 --side orig --lists "" \
  --detail-urls "/k8s/a2mrz71m66f4/apps/v1/namespaces/alert-platform/deployments/alert-platform-api" \
  --exe "$CHROME" --out /tmp/parity-orig.json --shots /tmp/parity-shots

KB_PASS="$(awk -F= '/^KUBUDDY_ADMIN_PASSWORD=/{sub(/^[^=]*=/,"");print}' ~/.kb-local/kubuddy-admin.env)" \
  node tools/kb_detail_probe.mjs --base http://10.60.226.43:30893 --side mine --lists "" \
  --detail-urls "/k8s/a1nexfdjki68/apps/v1/namespaces/alert-platform/deployments/alert-platform-api" \
  --exe "$CHROME" --out /tmp/parity-mine.json --shots /tmp/parity-shots

# 交互 / 分页 / 批量执行
node tools/kb_detail_interact_check.mjs http://10.60.226.43:30893 "<详情路径>" "$CHROME" /tmp/shots/mine
node tools/kb_events_paging_check.mjs http://10.60.226.43:30893 "<详情路径>" "$CHROME" /tmp/shots/mine
node tools/kb_batch_exec_check.mjs http://10.60.226.43:30893 "<Pod 详情路径>" "$CHROME" /tmp/shots/pod.png
```

## 5. 刻意保留的差异（不是遗漏）

| 项 | 原版 | 本仓 | 原因 |
| --- | --- | --- | --- |
| 事件分页 | **服务端**分页（`listK8sObjectInCache` 带 `pageNum/pageSize/orderBy`） | 一次取回全部事件，前端按 `pageSize=10` 切片 | 复刻后端没有该缓存分页接口；展示口径（计数文案、查看更多、仅看告警自动补页）已对齐，数据量与排序一致 |
| CI/CD 集成 | 弹窗内需先选 **AccessKey**，再给可执行脚本 | 给同源可执行 curl 脚本，不需要 AccessKey | 复刻无 AccessKey 体系（见 §5 下方说明） |
| 下载日志 | 弹窗可设**时间窗与采样百分比**，后端聚合 | 取当前容器日志流直接存文件 | 复刻后端无时间窗聚合接口 |
| 网络面板写操作 | 原版面板内有「添加 Ingress」「创建 Service」 | 只读关系展示，写操作走复刻既有资源页表单 | 复刻后端没有对应接口 |
| YAML 保存 | 保存前弹「对比 YAML」确认，冲突时走 `compareAsYamlAndSave` | 直接解析 + PUT | 复刻未实现 diff 编辑器；保存路径与目标一致 |
| 「更多」菜单 | 6 项（官方文档 / API 参考 / 删除 / 返回列表 / 展开或收起元信息 / 分享） | 同 6 项 | 一致 |
| 头部**副本数步进器** | `2 / 2 ▲▼`（可直接增减副本） | 无 | 等价能力在列表页的**「批量伸缩」**（勾选工作负载 + 输入目标副本数），本仓未在详情页头部加步进器 |
| 「更多」**数量徽标** | `更多 6`（下拉项计数） | `更多`（无徽标） | 纯视觉，未实现 |
| 发布进度条的「查看事件」 | 只 `emit('view-events')`，已取证 chunk（index.js / Pods / ReplicaSets / PodsItem）里**找不到监听方**；**活体实测原版点击后滚动位置 0→0、事件区 top 267→267 不变 ⇒ 确实无效果** | 接成「滚动到同页事件区」 | 展示增强，已实测确认原版为未接线的 emit |
| Pod 详情「端口代理」 | 原版 Pod 详情正文未见独立入口 | 复刻保留 | 后端 `proxy-discover` 支持的形态差，见 D10 |

## 6. 本轮未覆盖

1. 只对拍了 Deployment 与 Pod 两类详情；**StatefulSet / DaemonSet 的指标集分支（`当前`、`已调度`）有单测覆盖，但没有活体同对象对拍**。
2. 有副作用动作（删除 / 回滚 / 删除副本集 / 批量执行的写命令）**只验证了只读路径**；回滚的 PUT 体由单测覆盖，未在活体触发。批量执行验证用的是一条 `echo` 与一条必然失败的 `ls`（均为只读）。
3. YAML 保存的冲突分支（resourceVersion 冲突后的合并）未实现，也未验证。
4. 43 复刻侧有个凭据失效的集群（`k8s-226-120`，apiserver 回 401），复刻前端与原版**同构地**对任何 401 全局登出 ⇒ 采集须用 `--detail-urls` 直连绕开列表页。这是既有同构行为，非详情页引入。
