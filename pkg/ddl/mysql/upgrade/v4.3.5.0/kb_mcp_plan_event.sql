-- issue #696 P2：持久化事件日志 + 每用户游标（kb_mcp_plan_event / kb_mcp_event_cursor）
--
-- 为什么需要（而不是只有进程内回放缓冲）：
--   1) 「订阅后新建的计划自动纳入」—— 不能预枚举 planId；
--   2) 断线重连要能从游标续拉（跨重启 / 跨实例）；
--   3) 每 plan 50 条缓冲只够单计划短时重连。
--
-- 游标语义：cursor = "e:<kb_mcp_plan_event.id>"（全局自增，跨实例 / 跨重启有效）。
-- event_id（UUID）只用于去重，不参与排序 —— 重复投递只影响去重，不影响游标推进。
--
-- 顺序保证：同用户的事件写入由 kb_mcp_event_cursor 的行锁串行化
--   （append 在同一事务里先 UPDATE 该用户行、再 INSERT 事件），因此
--   「同用户内 id 顺序 = 提交顺序」，游标不会跳过迟到提交的低 id。不同用户之间交错不影响
--   （所有查询恒带 user_id）。
--
-- 容量控制：
--   · payload ≤ ConfigMcp.planEventMaxPayloadBytes（默认 16KB，超出截断并标 payloadTruncated）；
--   · 保留期 ConfigMcp.planEventRetentionDays（默认 7 天），由 McpPlanEventCleanupTask 每小时
--     分批删除（leader-gated）；create_time 索引专供该清理使用。
--
-- 幂等：建表 IF NOT EXISTS；重复 CREATE INDEX 报 ER 1061（Duplicate key name），
-- 在 DdlService.isIdempotentSkip 白名单内。

CREATE TABLE
  IF NOT EXISTS `kb_mcp_plan_event` (
    id BIGINT NOT NULL AUTO_INCREMENT,
    event_id varchar(40) NOT NULL,
    user_id varchar(36) NOT NULL,
    plan_id varchar(36) NOT NULL,
    client_task_id varchar(64) NULL,
    plan_seq BIGINT DEFAULT 0,
    event varchar(32) NOT NULL,
    status varchar(32) NOT NULL,
    payload MEDIUMTEXT,
    create_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    CONSTRAINT kb_mcp_plan_event_PK PRIMARY KEY (id),
    CONSTRAINT kb_mcp_plan_event_event_UN UNIQUE KEY (event_id)
  );

CREATE INDEX kb_mcp_plan_event_user_IDX ON kb_mcp_plan_event (user_id, id);
CREATE INDEX kb_mcp_plan_event_user_task_IDX ON kb_mcp_plan_event (user_id, client_task_id, id);
CREATE INDEX kb_mcp_plan_event_create_time_IDX ON kb_mcp_plan_event (create_time);

CREATE TABLE
  IF NOT EXISTS `kb_mcp_event_cursor` (
    user_id varchar(36) NOT NULL,
    touched_at TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    CONSTRAINT kb_mcp_event_cursor_PK PRIMARY KEY (user_id)
  );
