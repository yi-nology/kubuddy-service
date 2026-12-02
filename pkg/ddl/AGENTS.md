# KuBuddy DDL 目录规范

本文件定义 `kuboard-server/src/main/resources/ddl/{mysql,postgre}/upgrade/` 下
**新增 SQL 脚本应放入的版本子目录**。当版本边界推进时，由人工修改本文件的
「`CURRENT DRIVE DIRECTORY`」字段指向新的目录。

> 维护原因：kuboard-server/AGENTS.md §常见问题.3 规定"新增脚本必须在文件最末"，
> 但 `script-list.yaml` 是**单层平铺**（mysql / postgre 共用同一个 upgrade 列表，
> 见 `cn.kuboard.ddl.DdlService.installDdl` 的 `sqlMode.name()` 前缀拼接），
> 跨多个 DB 的目录命名天然不一致；本文件补充"当前活跃版本目录"约定。

---

## 当前 DRIVE 目录（CURRENT）

**`v4.3.3.0`**（mysql + postgre 双轨）

> 后续新增脚本**默认放入 `v4.3.3.0/`**，直到本字段被人工改为下一个版本目录。

---

## 新增 SQL 脚本的流程

1. **选目录**：默认放入本文件 `CURRENT DRIVE DIRECTORY` 字段指定的版本目录
   - mysql：`kuboard-server/src/main/resources/ddl/mysql/upgrade/<CURRENT>/<table>.sql`
   - postgre：`kuboard-server/src/main/resources/ddl/postgre/upgrade/<CURRENT>/<table>.sql`
   - 若新增 SQL 涉及表结构变更（DDL），mysql 与 postgre **必须各放一份**
   - 若仅是数据修复（INSERT/UPDATE/DELETE 单条记录），可在两个 DB 中重复执行；
     仍建议双轨放置，保证幂等

2. **改 `script-list.yaml`**：在 `upgrade:` 列表末尾追加新脚本路径（不分 DB，
   单层列表由 `DdlService.installDdl` 按 `sqlMode` 自动选目录）

4. **认证（commit message）**：commit 信息按 AGENTS.md 规范写
   `feat(ddl): <变更>` / `fix(ddl): <变更>`，并在 commit body 注明表名
   （参考 kuboard-server/AGENTS.md §常见问题.3）

5. **跨版本切换**：当下一个发布版本到来时，**修改本文件**：
   - 将 `CURRENT DRIVE DIRECTORY` 从当前值改为下一个版本目录（如 `v4.2.4.0`）
   - 在 git commit 中注明"AGENTS.md CURRENT DRIVE DIRECTORY: v4.3.1.0 → v4.4.0.0"
   - 这样所有新增脚本会自动落到新版本目录，老版本目录冻结

---

## 特殊迁移：kb_u_role.rules → role_rules（ISSUE-118）

上游 v4.3.7.1 把 `kb_u_role.rules` 改名 `role_rules`（issue eip-work/kuboard-press#691 ——
`RULES` 是移动云 / 腾讯云 TXSQL 等 MySQL 兼容内核的**保留字**，未加引号的列名让
`CREATE TABLE` 必然 ER 1064 ⇒ **整站起不来**，不是某个功能失效）。

- **建表基线**：`{mysql,postgre}/install/1-create-tables.sql` 的 `kb_u_role` 直接建出
  `role_rules`；`{mysql,postgre}/install/2-init-data.sql` 的种子写 `role_rules`。
- **存量库改名**：上游把改名语句放在 `install/1-create-tables.sql` 末尾，靠
  `DdlService.isIdempotentSkip` 的「改名语句目标列不存在」窄口径白名单跳过
  ER 1054（PG 42703）。
- **复刻端为什么不用那段 SQL**：本仓 DDL 执行器是 `oekit/gormx/migrate`，其幂等
  白名单只有 1050/1060/1061/1062/1091（MySQL）与 42P07/42P01/42701/42710/23505（PG），
  **不含 1054/42703** ⇒ 同一段 SQL 在本仓会把启动直接打断（DDL 出错即 fail-closed）。
- **复刻端做法**：`pkg/ddl/role_rules.go` 的 `migrateRoleRulesColumn` —— 在脚本执行
  **之前**查 `information_schema` 判老列是否还在，在则改名（MySQL `CHANGE COLUMN` /
  PG `RENAME COLUMN`，数据保留），不在则跳过（全新库由建表语句直接建出新列名）。
  语义与上游等价：改名早于种子写入、幂等、数据保留；并发首启时另一副本已改名
  ⇒ 复查目标列已就位即视为成功。

## 已有版本目录（不可变历史区）

以下目录是历史发布版本对应的迁移脚本，**禁止新增或修改其内部文件**：

| 目录 | 含义 |
|---|---|
| `v4.0.0.0-beta.05` ~ `v4.3.0.0` | 已发布版本的迁移脚本 |

> 任何对历史目录文件的修改，都会导致既有用户升级路径断裂；如确需修复历史 DDL bug，
> 应在 `CURRENT DRIVE DIRECTORY` 新增一个修复脚本（不要改原文件）。
