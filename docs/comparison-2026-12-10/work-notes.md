# 20 环境「最新版本 ↔ 原版」逐页对拍与对齐改造（2026-12-10）

## 0. 结论

- **最新版本**（kuboard-web-vben 前端 + kubuddy-service 后端）已编译并部署到 **20 环境**
  （home-k8s，集群 apiserver `10.10.10.20:6443`，应用入口 NodePort `http://10.10.10.22:30893`）。
- **原版**（Java Kuboard 官方镜像 `swr.cn-east-2.myhuaweicloud.com/kuboard/kuboard:v4`，
  同集群对照实例 NodePort `http://10.10.10.22:30896`）**不是**之前报告里的 v4.3.7.2：
  活体 bundle 里的版本常量是 **v4.3.7.1**（`grep -o '"v4[^"]*"' index-BKoGh5c-.js`）。
- 两侧**各自独立后端 + 独立库**（同一账号单会话会互踢，对比必须隔离）。
- 对拍范围：**86 个非 CRD 路由**逐页语义指纹（列/单元格/行内动作/分页/工具栏）+ 原版 152 页结构采集。
- 本轮定位并修复 **14 类真实口径差异**（见 §3），全部有原版活体 DOM 或原版产物字典作为规格，
  并用 **12 条单测**（`resourceRowParity.test.ts`，真实对象夹具）锁住。

## 1. 部署事实

| 项 | 值 |
|---|---|
| 前端产物 | `kuboard-web-vben/apps/web-ele/dist`（`pnpm build` EXIT=0） |
| 后端二进制 | `kubuddy-service` → linux/arm64 静态（含 `-tags timetzdata`），**本轮未投递** |
| 投递通道 | `deploy/k8s-home/deploy_vben.sh`（1MB 分块 + 逐块 sha256），`CTX=prod-home` 直连 |
| 线上校验 | `/app/public/index.html` 的 sha256 == 本地 `dist/index.html`；`/ping` → pong |

后端未投递的理由：`kubuddy-service` 自上次线上构建（12-09 12:50）之后的提交**只有 docs/**
（`8e2158e` / `76396d7` / `2a97fac` 全是文档），运行行为不变；而本机→集群通道实测只有 ~28KB/s
（1MB 分块一次 36s），76MB 二进制要 ~45min。脚本新增 `SKIP_BACKEND=1` 只发前端。

### 本轮修掉的两个「部署脚本自己踩的坑」

1. `timeout 120 k cp ...` —— `k` 是 shell 函数，`timeout` 只能执行外部程序 ⇒ 每次秒失败
   （`failed to run command 'k'`）。必须展开成 `timeout 120 bash k.sh ...`。
2. 3MB 分块会被通道**静默截断**（本地 3145728 字节到 Pod 只剩 1671168，而 `kubectl cp` 返回成功）
   ⇒ 分块必须 ≤1MB，且每块逐块 sha256 对账（脚本已按此加固）。

## 2. 对拍方法学（含两个工具侧修正）

- 采集：`tools/kb_ab_capture.mjs`（Playwright，逐列/逐行/行内动作/分页数值），
  `tools/kb_probe_page.mjs`（本次新增，单页 DOM 取证：列文本 + 单元格 HTML + 固定列克隆计数）。
- 比对：`tools/kb_ab_diff.mjs`（按**列标签**建索引比值，不按位置）。
- 原版规格的权威来源有两个：① **活体 DOM**（20 环境 :30896）；② **原版前端产物**
  （`kuboard-v4.3.7.1-source/frontend/dist/assets/js/*`，911 个 chunk，含各页的 zh 字典）。

### 工具侧修正（否则全是假差异）

1. **vxe 固定列克隆**：vxe 会把 fixed 列**再渲染一整份表**（`.vxe-table--fixed-left-wrapper`），
   采集器把两份都数了 ⇒ 复刻侧行数普遍是原版的 2 倍（nodes 14 vs 7、pods 40 vs 20）。
   已排除克隆副本，行数/表头/分页文案恢复可比。
2. **单会话互踢**：两侧都强制同一账号单会话；对比过程中任何一次登录都会把对方的采集会话踢掉
   （表现为原版页面采到登录页 ⇒ 整页差异）。⇒ 采集期间不得再登录任一侧。

## 3. 已定位并修复的差异（14 类）

| # | 差异 | 原版（活体） | 修复前（复刻） | 修复后 |
|---|---|---|---|---|
| 1 | 相对时间口径 | 「3 个月前」 | 「2 个月前」 | 统一走 dayjs `fromNow`（原版同实现） |
| 2 | 集群列表「导入方式」列 | 9 列（含该列） | 8 列（按旧实测删掉） | 恢复该列 |
| 3 | 节点内部 IP | IPv4 + IPv6 两个地址 | 只显示 IPv4 | 列出全部 InternalIP（仍不含 Hostname） |
| 4 | PVC 状态 | 「已绑定」（tag） | 「Bound」 | 中文 phase（按原版 zh 字典） |
| 5 | PVC 容量 | 「5Gi → 5Gi」 | 「5Gi」 | 请求容量 → 实际容量 |
| 6 | Service 端口 | 「8080→http/TCP」「5432→5432/TCP [30543]」 | 「8080/TCP」 | 端口→目标端口/协议 + NodePort |
| 7 | Ingress 入口地址 | 「-」 | 空 | 空值兜底「-」 |
| 8 | Ingress 路径→后端 | 「/ → pigeonbox-frontend:http」 | 「/ → pigeonbox-frontend」 | 带端口名；>3 条记「还有 N 条」 |
| 9 | NetworkPolicy 策略类型 | 「出站」 | 「Egress」 | 中文 |
| 10 | NetworkPolicy 选择器 | 「a · b」 | 「a, b=」 | 「 · 」分隔 |
| 11 | ConfigMap/Secret 不可修改 | 「可以修改」 | 「否」 | 「可以修改 / 不可修改」 |
| 12 | ConfigMap/Secret 大小 | 「570 B」「2.8 KB」 | 「427 B」「2.1 KiB」 | base64 原文长度 + 十进制单位 |
| 13 | Role 权限范围 | 「applications, applicationsets, appprojects +4」 | 「命名空间」 | 规则资源去重排序取前 3 + 「+N」 |
| 14 | RoleBinding 绑定角色/主体数 | 「Role argocd-application-controller」/「1」 | 空 / 「0」 | roleRef、subjects 在**顶层**（此前只读 spec ⇒ 永远空） |
| 15 | DaemonSet / Deployment 就绪 | 「3/3」/「0/1」 | 「0/0」/「0/0」 | DaemonSet 用 numberReady/desiredNumberScheduled |
| 16 | CRD Kind / 作用范围 / 状态 | 「AccessControlPolicy」/「集群级」/「已建立」 | 「CustomResourceDefinition」/「Cluster」/空 | spec.names.kind + 中文 + Established 条件 |
| 17 | ServiceAccount 引用 Secret | 「0」/「0」 | 空 | 显示个数 |

其中 1/4/5/12/13/14/15/16 都属于**取值层错误**（不是样式问题）：读错字段位置、阈值口径不同、
单位/基数不同 ⇒ 页面上的数字和文字与原版不一致，用户一眼能看出。

## 4. 仍未收口的差异（本轮未做，需后续）

| # | 差异 | 说明 |
|---|---|---|
| A | HPA「状态」列 | 原版「正常」vs 复刻「已到上限」：原版按 conditions 判定，复刻按 currentReplicas/maxReplicas 推算 |
| B | Secret「类型」列 | 原版未知类型渲染成 `typeUnknown <type>`（i18n key 兜底），复刻只给原始类型 |
| C | 节点页工具栏 | 原版有「添加筛选」+ 紧凑资源占用（CPU0% 内存0% 容器组24%），复刻没有，且多一个「批量打标签」 |
| D | 标签形态 | 原版多处用 el-tag / KbStatusPill（PVC 状态、策略类型、CRD 状态…），复刻多为纯文本 |
| E | 行展开内容 | 复刻展开态多出「存活对象」「时区」等字段 |
| F | 原版特有交互 | 集群列表的「列设置/搜索」圆钮、空态圆形图标、筛选区响应式 |

## 5. 复现命令

```bash
# 差分台（两侧同集群、独立后端）
node tools/kb_ab_capture.mjs --base http://10.10.10.22:30896 --side orig \
  --out /tmp/ab-orig.json --paths "$(cat /tmp/abpaths.txt)" --no-pageropts \
  --exe '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'
node tools/kb_ab_capture.mjs --base http://10.10.10.22:30893 --side mine \
  --out /tmp/ab-mine.json --paths "$(cat /tmp/abpaths.txt)" --no-pageropts \
  --exe '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'
node tools/kb_ab_diff.mjs --orig /tmp/ab-orig.json --mine /tmp/ab-mine.json \
  --md /tmp/ab-report.md --json /tmp/ab-report.json

# 单页 DOM 取证（本次新增）
node tools/kb_probe_page.mjs --base http://10.10.10.22:30896 \
  --paths /k8s/api/nodes,/k8s/api/persistentvolumeclaims --wait 30000

# 部署（直连 context；后端未变时只发前端）
SKIP_BACKEND=1 CHUNK_SIZE=1m CTX=prod-home bash deploy/k8s-home/deploy_vben.sh apply
```

⚠️ 采集期间**不要**再登录任一侧（单会话互踢会把对方采集打断）。
