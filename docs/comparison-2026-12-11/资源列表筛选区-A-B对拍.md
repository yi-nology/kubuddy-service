# 资源列表筛选区 A/B 对拍（2026-12-11）

## 0. 结论

- 原版（kuboard v4.3.7.2）筛选区的行为已从**产物反查**钉死为 4 条规则（ProTable 的
  `Grid` + `SearchForm`），复刻按同一口径改完。
- 20 环境 A/B：复刻新代码 vs 原版，`namespaces` / `pods` × 1100/1440/1910/1920
  共 **8 格逐格一致**（收起态项数、开关文案、点开后项数、按钮有无）。
- 改掉 **5 处偏差**；另登记 **2 处遗留**（见 §5）。

## 1. 对照环境

| 角色 | 地址 | 说明 |
|---|---|---|
| 原版（基准） | `http://10.10.10.22:30896` | 官方 `kuboard:v4.3.7.2` 部署，1 个集群 |
| 原版（本机） | `http://127.0.0.1:19082` | docker `kb-orig-real`（同一镜像，链路快，0 集群） |
| 复刻（本轮新代码） | `http://127.0.0.1:5175` | vben dev，代理到现网复刻后端 `10.10.10.22:30893` |
| 复刻（本机） | `http://127.0.0.1:5174` | vben dev，代理本机复刻后端 `:19090` |
| 现网复刻（旧构建） | `http://10.10.10.22:30893` | 前端 `v0.3.1-7ab6efb6`，**不含**本轮改动 |

探针（本轮入库于 `kuboard-web-vben/tools/`）：
`kb_filter_ab.mjs`（A/B 两态快照）、`kb_filter_toggle_probe.mjs`（聚焦开关）、
`kb_sidebar_links.mjs`（侧栏路由）。证据：`evidence/`。

> ⚠️ 本机两侧后端都**强制同一账号单会话**，三方对比必须各自独立后端/库；
> 本轮原版与复刻分属不同部署/库，未互相踢会话。
> ⚠️ 0 集群的本机环境里，原版的「展开」点击**不生效**（页面未取到数据），
> 因此折叠行为以 20 环境（真实集群）为准，本机只作快速回归。

## 2. 原版口径（产物反查）

从 docker 内原版产物反查（`/app/public/assets/js/index.vue_vue_type_script_setup_true_name_ProTable_lang-*.js`、
`index-SI1CU9pZ.js`）：

1. **进入搜索区的列** = ProTable 里
   `columns.filter(c => c.search?.el || c.search?.render)`
   ⇒ 名称（`el:'input'`）恒在；创建时间 / 时区 / 异常负载优先显示只在**缓存族**
   （原版 `u.isCached`）有内容 —— 直连族页搜索区只有「名称」。
2. **收起态可见项数** = `Grid` 的 `cols[断点] − 1`（操作区占第一行最后一格）：
   `cols={xs:1,sm:2,md:2,lg:3,xl:4}`，断点按 `window.innerWidth`
   （xs<768 / sm<992 / md<1200 / lg<1920 / xl≥1920）。
   ⇒ md(992–1199) 露 1 项、lg(1200–1919) 露 2 项、xl(≥1920) 露 3 项。
3. **「展开/合并」按钮出现** ⟺ 搜索列累计 ≥ `searchCol[断点]`
   ⇒ 3 项页：lg 有、xl 无；4 项页：lg/xl 都有。
4. **点「展开」** ⇒ `collapsed=false` ⇒ 全部搜索项可见，按钮文案 展开 ↔ 合并。
   `collapsed` 是组件内状态，**取数刷新不动它**。

## 3. 实测（20 环境，8 格）

| 格子 | 原版 收起 | 复刻 收起 | 原版 点开后 | 复刻 点开后 | 一致 |
|---|---|---|---|---|---|
| 1100 /k8s/api/namespaces | 名称｜展开 | 名称｜展开 | 名称、创建时间、时区｜合并 | 名称、创建时间、时区｜合并 | ✅ |
| 1100 /k8s/api/pods | 名称｜展开 | 名称｜展开 | 名称、创建时间、时区、异常负载优先显示｜合并 | 名称、创建时间、时区、异常负载优先显示｜合并 | ✅ |
| 1440 /k8s/api/namespaces | 名称、创建时间｜展开 | 名称、创建时间｜展开 | 名称、创建时间、时区｜合并 | 名称、创建时间、时区｜合并 | ✅ |
| 1440 /k8s/api/pods | 名称、创建时间｜展开 | 名称、创建时间｜展开 | 名称、创建时间、时区、异常负载优先显示｜合并 | 名称、创建时间、时区、异常负载优先显示｜合并 | ✅ |
| 1910 /k8s/api/namespaces | 名称、创建时间｜展开 | 名称、创建时间｜展开 | 名称、创建时间、时区｜合并 | 名称、创建时间、时区｜合并 | ✅ |
| 1910 /k8s/api/pods | 名称、创建时间｜展开 | 名称、创建时间｜展开 | 名称、创建时间、时区、异常负载优先显示｜合并 | 名称、创建时间、时区、异常负载优先显示｜合并 | ✅ |
| 1920 /k8s/api/namespaces | 名称、创建时间、时区｜无按钮 | 名称、创建时间、时区｜无按钮 | —｜无按钮 | —｜无按钮 | ✅ |
| 1920 /k8s/api/pods | 名称、创建时间、时区｜展开 | 名称、创建时间、时区｜展开 | 名称、创建时间、时区、异常负载优先显示｜合并 | 名称、创建时间、时区、异常负载优先显示｜合并 | ✅ |

名称占位符两侧同为「名称（模糊匹配）」+「开始时间」/「结束时间」（namespaces 属缓存族 UI）。

## 4. 改掉的偏差（前端仓 `kuboard-web-vben`，提交 `5760bea`）

1. **缓存族「时区」「异常负载优先显示」常驻** ⇒ 改按原版折叠口径
   （**推翻**此前记录的「cabbebb 产品口径：缓存族时区常驻」—— 回退点是本条）。
2. **创建时间未纳入折叠序号** ⇒ 原版 md 断点只露「名称」，复刻原先仍露 2 项。
3. **展开态归零挂在「取数上下文变化」** ⇒ 改到「换资源」；原版 `collapsed` 是组件内
   状态，取数刷新不动它。慢链路首屏加载完成得晚会把用户刚点开的「展开」抹掉。
4. **首次取数也无条件归零** ⇒ 首屏加载晚于点击到达时同样抹掉展开态 ⇒ 首次不归零。
5. **`searchCollapse.ts` 的 md 断点 3 → 2** ⇒ 原版 chunk 的 md `cols` 就是 2
   （此前实现与该文件抬头注释自相矛盾），会让 992–1199 视口多露一项。

连带：md 断点修正同样作用于 auth 页与集群页（同一原版规则）。auth/users 本机对拍
`1100 → [编号]`、`1440 → [编号, 用户名]`，两侧项数一致。

## 5. 遗留登记（未修）

| 编号 | 现象 | 证据 | 备注 |
|---|---|---|---|
| L1 | 原版 **events 页**搜索区多一项「失效时间」（`show-delete-time` ⇒ `deleteTime` 列 `search.span=2` + DeleteTimePicker），复刻无对应实现 | 原版 `index-DONro0ie.js` 里 `"show-delete-time":""` | 需补 DeleteTimePicker + 请求参数语义，属另一处改动 |
| L2 | auth/集群页原版有「展开」按钮，复刻侧没有 | 本机对拍 `auth/users`：原版 toggle='展开'，复刻 toggle=None | 本轮只对齐资源列表页筛选区 |

## 6. 复现

```bash
# 原版基准（20 环境）
KB_PASS=<orig> node kuboard-web-vben/tools/kb_filter_ab.mjs \
  --base http://10.10.10.22:30896 --exe '<chrome>' \
  --paths /k8s/api/namespaces,/k8s/api/pods --widths 1100,1440,1910,1920 \
  --out /tmp/ab-orig.json

# 复刻新代码（指向现网后端的 dev 实例）
cd kuboard-web-vben/apps/web-ele && KB_API_TARGET=http://10.10.10.22:30893 \
  node ../../node_modules/vite/bin/vite.js --mode development --port 5175 --strictPort
KB_PASS=<replica> node kuboard-web-vben/tools/kb_filter_ab.mjs \
  --base http://127.0.0.1:5175 --exe '<chrome>' --paths … --out /tmp/ab-mine.json
```

原版产物反查（只读）：

```bash
docker cp kb-orig-real:/app/public/assets/js/index.vue_vue_type_script_setup_true_name_ProTable_lang-*.js /tmp/protable.js
docker cp kb-orig-real:/app/public/assets/js/index-SI1CU9pZ.js /tmp/respage.js
```

## 7. 续修（2026-12-11 下午）：events 页搜索项补齐 + 折叠规则升级

### 7.1 新发现：原版 events 页的搜索项比复刻多 2 项

原版 events 组件（`index-DONro0ie.js`）反查：

- 传 `show-delete-time` ⇒ 搜索区多一项**「失效时间」**（`deleteTime` 列
  `search.span=2` + 原版 `DeleteTimePicker`：存活 / 已失效 单选 + 失效时间区间 +
  「过去一周 / 过去一个月 / 过去三个月 / 过去半年」快捷区间，选「存活」时区间禁用）；
- 类型列带 `search.el='select'`（enum `Normal`/`Warning`）⇒ 搜索区多一项**「类型」**；
- `search.order` 覆盖（name=300 / create-time=2 / delete-time=1）⇒ 项序为
  **失效时间 → 创建时间 → 时区 → 类型 → 名称**（复刻原为 名称 → 创建时间 → 时区）。

### 7.2 折叠规则升级：按**累计 span**，不是按序号计数

原版 Grid 的隐藏下标 = 第一个「累计 span ≥ cols[断点]」的项 ⇒ 跨列项占多格。
实测：events 页 lg 只露「失效时间」（它跨 2 列：3−2=1）、xl 露「失效时间 + 创建时间」。
复刻此前按「序号 < cols−1」计数 ⇒ 对 span=2 的项算错（会多露一项）。
本轮把搜索项模型改成累计 span，项序用 flex `order` 对齐原版 `search.order`。

### 7.3 实现与验证

- 新增 `apps/web-ele/src/views/k8s/resource/components/KbDeleteTimePicker.vue`（按原版
  `DeleteTimePicker` 复刻：单选 + 区间 + 快捷区间 + 禁用态 + tooltip 文案）；
- 参数接线：`aliveType=dead` + `deleteTimeStart/End` + `column1`
  （后端 `biz/service/cluster_cache_list.go:69/93` 已支持：`column_1` 等值、`delete_time` 区间）；
- 资源上下文未就绪时**不渲染任何搜索项**（避免先闪一版「通用资源页」形态）；
- 实测（20 环境，复刻 dev 5175 → 现网后端 30893，四步走）：
  初始 `abnormalWorkloadFirst=true` → 点「已失效」`aliveType=dead` →
  填区间 `deleteTimeStart/End` → 选类型 `column1=Warning`，请求参数逐项对上；
- 折叠态项集与原版一致（1440：失效时间；1920：失效时间 + 创建时间；展开后 5 项齐）。

### 7.4 更正：L2「auth/集群页缺『展开』按钮」是**探针假象**

本轮探针只认 `.search-isOpen` 类，而 auth/集群页的开关用的是别的类名 ⇒ 采不到。
实测两侧 auth/users 工具栏均为 `['查询','重置','展开','新增用户','批量删除用户']`；
项集也一致（1440：编号 + 用户名；1920：编号 + 用户名 + 用户状态）。
**L2 撤销**，不是缺陷。

### 7.5 仍未修（登记）

| 编号 | 现象 | 判定 |
|---|---|---|
| L1 | 原版 events 页多「失效时间」+「类型」两项 | **本轮已修**（见 §7.1–7.3） |
| L3 | 集群列表页：原版默认**收起**（1440 露 2 项 / 1920 露 3 项），复刻按产品要求 6 项常驻 | 有意差异（43 报告 §4.4），改口径需产品拍板 |
| L4 | 主色：原版深藏蓝 vs 复刻亮蓝 | 全局品牌差异，非筛选区问题 |
| L5 | 现网前端仍是旧构建（`v0.3.1-7ab6efb6`），本轮改动只在 dev 实例验过 | 未部署 |
