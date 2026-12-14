# 审计分表生命周期与对外查询契约（ISSUE-27）

> 面向**平台侧**（fuxi 平台接入第五批）的契约说明。
> 来源 issue：`yi-nology/kubuddy-service#27`（P1 · feat(audit)）。
> 落定时间：2026-12-15。
>
> 本文声明四件事：**月表怎么建**、**跨月写入落哪张表**、**历史表留多久**、
> **事件怎么被平台幂等入库**；并给出对外查询接口与游标翻页的完整契约。

---

## 0. 背景：为什么要给对外接口

审计事件表**按月分表**：`kb_audit_event_<yyyyMM>`（例 `kb_audit_event_202611`）。
平台若按「单一表名」同步，会随月份切换而失效；跨月边界的数据（月初写、月初查）也易漏。

本仓的处理：**物理分表收进服务端**。平台只面对
`GET /audit/events`（**19095 独立端口**）——给时间范围，拿事件流，
不需要知道表名、不需要知道表什么时候存在。

> ⚠️ 为什么落 19095 而不是主端口：主端口的路径集合是 **819 例黄金对拍的契约面**
> （§7.2 / `docs/ISSUES.md`）⇒ 新增对外路由一律落 19095 独立端口
> （既有模式见 `biz/service/logstream_server.go` 的各 `register*Route`）。
> 主端口的审计列表 `GET /api/audit.kuboard.cn/v4/audit-event` **行为完全不变**
> （仍是对拍契约面，仍是 `pageNum/pageSize` + offset 翻页）。

---

## 1. 分表生命周期

### 1.1 表名与月份口径

| 项 | 口径 | 落点 |
|---|---|---|
| 表名 | `kb_audit_event_<yyyyMM>` | `pkg/db/entity_audit.go` 的 `AuditEventTableName` |
| 月份时区 | **Asia/Shanghai**（`auditLocation`） | 同上；与原版 `SimpleDateFormat` 同口径 |
| 归属依据 | 事件的 **`req_time`（请求开始时间）**，不是落库时间 | `biz/service/audit_write.go` 的 `auditInsert` |

### 1.2 创建时机（两条路，都幂等）

| 触发 | 做什么 | 落点 |
|---|---|---|
| **预建**：每小时整点（仅调度 leader）建**当月 + 下月**表 | `CREATE TABLE IF NOT EXISTS` + 索引 | `StartAuditTableWorker` → `ensureAuditTable` |
| **首写触发**：某月第一次有审计写入时按需建表 | 同上 | `auditInsert` → `ensureAuditTable` |

- 进程启动时 `StartAuditTableWorker` 会**立即跑一次**预建 ⇒ 冷启动即可用当月 + 下月表；
- 预建只覆盖「当月 + 下月」⇒ **不预建更远的月份**（避免一次性建一堆空表）；
- 真正兜底的是**首写触发** ⇒ 任何月份只要有事件，表一定存在（不存在就在写入前建好）；
- DDL 幂等：`CREATE TABLE IF NOT EXISTS` + `CREATE INDEX IF NOT EXISTS` ⇒ 重复执行无副作用；
  PG 分支额外补 12 个二级索引与 `(req_time, id)` 复合索引（**只给新建表**，
  存量月表不追索引：PG 上 `CREATE INDEX` 会持锁挡住审计写入，不值得为排序性能冒这个险）。

### 1.3 跨月写入落哪张表

**落 `req_time` 所在的那张月表**，与落库时刻无关。

| 场景 | 落表 |
|---|---|
| 11-30 23:59:59 发起、12-01 00:00:05 落库 | **11 月表**（`kb_audit_event_202611`） |
| 12-01 00:00:00 发起、12-01 00:00:01 落库 | 12 月表 |

⇒ 对平台的含义：**事件归属由事件自身的时间决定**，不会因为「写晚了」而跑到下个月表；
跨月边界的数据只要按 `req_time` 落在查询范围内就能被查到。

### 1.4 保留期

| 项 | 口径 | 落点 |
|---|---|---|
| 配置项 | `ConfigAudit.monthsToReserve`（默认 **6**） | `pkg/sysconf/config_audit.go` |
| 删除窗口 | 每小时（leader）删除 **第 reserve+1 .. reserve+12 个月前**的月表 | `auditDropOldTables` |
| 实际保留 | ≈ **monthsToReserve + 1 个月**（默认 7 个月） | 同上 |
| 更老的表 | 超过 `monthsToReserve + 12`（默认 18）个月的表**不在滚动删除窗口内** ⇒ 需人工清理 | 原版同款行为（照抄） |

- 删除是 `DROP TABLE IF EXISTS` ⇒ 幂等；只删**整月表**，不删单行；
- 删除窗口的月份边界用**系统默认时区**（原版 `LocalDate.now()` 同款）⇒ 非东八区机器上
  边界月可能差一个月；
- 平台侧可查的时间范围因此有上限：本仓对外查询接口按 `monthsToReserve + 2`（默认 8）个月封顶，
  超出直接 **400**（不静默截断——截断会让平台误以为已经拉全）。

---

## 2. 事件 ID：跨月唯一的幂等键

| 项 | 口径 |
|---|---|
| 列 | `event_id varchar(36)`（月表新增列） |
| 取值 | RFC 4122 **v4 UUID**（小写、带连字符、36 字符），写入时现场生成 |
| 生成位置 | `biz/service/audit_write.go` 的 `auditInsert` → `uidgen.UUIDWithHyphen()`（crypto/rand） |
| 跨月唯一 | ID **不含表名、不含时间** ⇒ 事件落在哪张月表都一样；同一事件被反复拉取，ID 不变 |
| 幂等语义 | 平台按 `eventId` 去重入库 ⇒ 重复拉取 / 重放同一时间范围都不会产生重复记录 |

### 2.1 为什么不用主键 `id`

`id` 是雪花口径（`KbUid.generateShortUid`）：同一毫秒内靠序号位区分，
**worker id 位是硬编码常量** ⇒ 多实例部署下两个进程「同毫秒 + 同序号」会撞。
（该撞已会先撞同表主键 ⇒ 审计写入本身就会失败，但对外标识不该继承这个风险。）

### 2.2 存量月表（没有 `event_id` 列）怎么办

月表是**历史累积**的 ⇒ 本仓新增列**不回填历史表**：

- 回填要么 `ALTER TABLE`（openGauss / MySQL 5.7 上 `ADD COLUMN` 会**重写整表**，
  期间阻塞审计写入），要么走逐月手工运维 ⇒ 两条都不做；
- **写入侧兜底**：INSERT 报「列不存在」时，识别出该列并**省略该列重试**
  （`auditInsertWithColumnFallback`）⇒ 缺列只降级字段，**事件本身必须落库**；
- **查询侧兜底**：`eventId` 取不到 `event_id` 时**降级用行主键 `id`**（雪花口径，跨月唯一）。

⇒ **过渡窗口**：升级前已存在的月表（含升级当月表）用 `id` 当事件 ID；
**下个月起新建的月表**全部带 UUID 事件 ID。
平台按 `eventId` 去重时两种取值不会互相冲突（格式不同）。

> 诚实声明：`id` 降级口径下，多实例部署理论上可能出现两条事件 `eventId` 相同
> （同毫秒同序号）。概率极低，且该撞已会先撞同表主键（审计写入会失败并记 warn）。

---

## 3. 对外查询接口

### 3.1 端点与鉴权

| 项 | 值 |
|---|---|
| 端点 | `GET /audit/events` |
| 端口 | **19095**（独立端口；不在 819 例对拍矩阵内） |
| 凭证 | `Authorization: Bearer <JWT>`（人类会话）**或** `Bearer <AK>.<SK>`（机器凭据） |
| 机器凭据开关 | `AUTH_ACCEPT_ACCESS_KEY=1`（与 REST 面**共用同一个开关**，默认关闭） |
| 授权 | 需要 `audit.kuboard.cn` / `audit-event` 的 `list` 权限（与主端口审计列表同一把尺子） |
| 方法 | 仅 `GET`（`OPTIONS` 返回 204，带 CORS 头） |

### 3.2 请求参数

| 参数 | 必填 | 默认 | 说明 |
|---|---|---|---|
| `startTime` | **是** | — | 起始时间（含）。格式：`2026-11-01T00:00:00Z` / 带偏移 / 纳秒精度 / 纯日期 |
| `endTime` | 否 | 当前时刻 | 结束时间（含）。**省略时由游标带回**（见 §4.3） |
| `limit` | 否 | `100` | 单页条数，1 – 1000 |
| `cursor` | 否 | — | 上一页返回的 `nextCursor`（不透明串，原样回传） |
| `userId` / `clientKind` / `clientName` / `accessKeyId` / `clusterId` / `namespace` / `verb` | 否 | — | 过滤条件（AND 关系） |

### 3.3 响应

```json
{
  "items": [
    {
      "eventId": "3f1c2b3a-4d5e-6f70-8192-a3b4c5d6e7f8",
      "id": "0k2m1l9j8h7g",
      "requestId": "e3b0c442-...",
      "reqTime": "2026-11-10T16:00:00.000+08:00",
      "respTime": "2026-11-10T16:00:01.000+08:00",
      "duration": 1000,
      "status": 200,
      "method": "GET",
      "verb": "get",
      "scopeType": "kuboard",
      "apiGroup": "audit.kuboard.cn",
      "resource": "audit-event",
      "clusterId": "",
      "namespace": "",
      "instance": "",
      "uid": "",
      "userId": "u-1",
      "userName": "tester",
      "userSource": "dao",
      "remoteIp": "10.0.0.1",
      "userAgent": "curl/8.0",
      "requestUri": "http://host/api/audit.kuboard.cn/v4/audit-event",
      "clientKind": "platform",
      "clientName": "fuxi",
      "clientVersion": "1.0",
      "sessionId": "",
      "accessKeyId": "ak-1",
      "planId": "",
      "planStepId": ""
    }
  ],
  "nextCursor": "eyJ2IjoxLCJ0Ijoia2JfYXVkaXRfZXZlbnRfMjAyNjExIiwi..."
  "hasMore": true,
  "startTime": "2026-11-01T00:00:00.000+08:00",
  "endTime": "2026-12-31T00:00:00.000+08:00"
}
```

- `items` 永远是数组（空集是 `[]`，不是 `null`）；
- `nextCursor` 是**不透明串**：平台**不要解析**它，原样回传即可；无更多时为空串；
- `hasMore` 表示「当前范围内是否还有未返回的行」；
- **不返回 `req_body` / `resp_body`**：请求/响应体是留痕的体积大头（zlib 后仍可达数 KB），
  对账用不上；平台要原文走主端口的审计详情接口；
  ⚠️ 实现上本接口用 `SELECT *` 取行 ⇒ 库侧仍会读出这两列（显式列清单在存量月表上会因
  缺列报错 ⇒ 只能 `SELECT *`）；若后续要省这一段 IO，得先解决存量月表的缺列问题；
- 时间字段按 Kuboard 统一格式渲染（`Asia/Shanghai` + 毫秒精度）；
- 错误体是 JSON：`{"error": "..."}`（不是 text/plain）⇒ 机器客户端统一按 JSON 解析。

### 3.4 状态码

| 码 | 含义 |
|---|---|
| 200 | 成功（`items` 可能为空） |
| 400 | 参数非法 / 游标非法 / 游标与范围不匹配 / 范围跨月超上限 |
| 401 | 未认证（无令牌 / 令牌无效 / 机器凭据开关未打开） |
| 403 | 已认证但没有审计读权限 |
| 405 | 非 GET |
| 500 | 查询失败（DB 异常） |

---

## 4. 游标翻页契约

### 4.1 排序与 tiebreaker

```
ORDER BY req_time ASC, id ASC
```

- 主排序键 `req_time` **升序**（旧 → 新）：平台按时间顺序对账，水位天然单调；
- tiebreaker 是**主键 `id`**（各表唯一）⇒ 任意两行都有确定先后 ⇒ **全序**；
  与主端口审计列表（`req_time DESC, id ASC`）同款 tiebreaker 口径（见 `docs/paging-semantics.md`）；
- keyset 谓词与排序**同序**：`(req_time > 水位.req_time) OR (req_time = 水位.req_time AND id > 水位.id)`
  ⇒ 并发写入下**不漏不重**（不像 offset 翻页那样位移）。

### 4.2 游标怎么编码

```
base64url(无填充) ← JSON {"v":1,"t":"<月表名>","i":"<行主键>","s":"<范围指纹>","e":"<结束时间>"}
```

| 字段 | 含义 |
|---|---|
| `v` | 载荷版本 |
| `t` | 水位行所在的**物理月表** |
| `i` | 水位行的**主键 id** |
| `s` | **范围指纹**（`startTime`+`endTime`+过滤条件的 sha256 前 16 位十六进制） |
| `e` | 生效的结束时间（RFC3339Nano） |

**为什么载荷里是「表名 + 行 id」而不是时间戳**：水位比较必须用**库里存的那个值**。
若把 `req_time` 编码进游标再解回来，时区/精度口径会与服务端直接读库的值错位
⇒ 比较可能漏行或重行。改成记住「哪张表 + 哪一行」，水位时间由服务端**回库读**
⇒ 比较用的就是库里那个值，与写入侧逐字一致。

> ⚠️ 载荷里带物理表名是**实现细节**，不是对外契约：平台只把整串当不透明串回传。

### 4.3 范围绑定（游标只能在自己产生的范围里用）

- 翻页期间 `startTime` 与**过滤条件必须保持不变**；`endTime` 可以省略（由游标带回）；
- 不一致 ⇒ **400**（`游标与查询范围不匹配`）—— 防止把 A 范围的游标接到 B 范围上，
  产出「看起来正常、实际错乱」的增量；
- `limit` **可以**逐页变（不属于范围指纹）；
- 范围跨月数超过 `monthsToReserve + 2` ⇒ **400**（请按月分段拉）。

### 4.4 越界与空集

| 情况 | 行为 |
|---|---|
| 查询范围内没有事件 | 200 + `items: []` + `nextCursor: ""` + `hasMore: false` |
| 游标指向的月表不在本次范围内 | **400**（`游标指向的月表不在查询范围内`） |
| 游标范围指纹不匹配 | **400** |
| 游标串非法（不是 base64url / 载荷字段缺失 / 版本不符） | **400** |
| 游标已到末尾（再翻一页） | 200 + 空 `items` + 空 `nextCursor` + `hasMore: false` |
| 游标指向的月表已被保留期清理 | 跳过该表，从后续月表继续（不报错） |
| 水位行已消失（正常不会发生：行只随整表删） | 从该表头继续 |

### 4.5 平台侧增量拉取协议（不漏不重）

1. 每轮固定一个 `endTime`（**建议取本轮开始时刻**，留出写入延迟窗口）；
2. `startTime` 取上一轮水位时间；
3. 逐页翻：把 `nextCursor` 原样回传，直到 `hasMore = false`；
4. 入库按 `eventId` 去重 ⇒ 任何一次重放 / 重跑都是幂等的；
5. 下一轮的 `startTime` 取本轮**最后一条**事件的 `reqTime`（配合同范围过滤条件，
   避免边界重复——重复也会被 `eventId` 去重吃掉）。

> **快照口径说明**：审计表没有快照隔离。`req_time` 落在本轮范围内、但**落库晚于**本轮
> 开始的行，可能在本轮翻页过程中才出现（⇒ 下一轮会再拉到，靠 `eventId` 去重即可），
> 也可能落在已翻过的页之后（⇒ 不会漏，下一轮仍会拉到）。
> 建议 `endTime` 取「本轮开始时刻 − 落库延迟窗口」，把这类行交给下一轮。

---

## 5. 落点索引

| 内容 | 落点 |
|---|---|
| 月表命名 / 月份展开 | `pkg/db/entity_audit.go` |
| 事件标识生成 + 缺列兜底写入 | `biz/service/audit_write.go` |
| 对外查询接口 + 游标 | `biz/service/audit_query.go` |
| 路由注册（19095） | `biz/service/logstream_server.go` → `registerAuditQueryRoute` |
| 单测 | `biz/service/audit_query_test.go`、`biz/service/audit_event_id_test.go`、`pkg/db/entity_audit_test.go` |

---

## 6. 与 ISSUE-25（列表排序语义）的关系

- ISSUE-25 声明的是**主端口列表**的全序与「水位 + 遇水位即停」协议（`docs/paging-semantics.md`）；
- ISSUE-27 是**平台侧专用**的对外接口：把分表收进服务端，把 offset 翻页换成 keyset 游标，
  并给出跨月唯一事件 ID；
- 两者不冲突：主端口审计列表的**路径、参数、响应结构、默认值与校验全部不变**
  （对拍契约面不动）。
