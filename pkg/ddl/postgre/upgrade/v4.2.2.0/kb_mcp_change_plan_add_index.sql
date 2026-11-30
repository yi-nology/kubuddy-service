-- mcp-plan-ga-fix：为 change-plan 列表页增加复合索引（user_id + status + create_time）。
-- listPlans 按 userId 过滤 + status 过滤 + create_time 倒序分页，之前仅有 (user_id, status) 索引，
-- 大量终态 plan 时倒序分页走文件排序，数据量大时性能退化。

CREATE INDEX kb_mcp_change_plan_user_status_ctime_IDX
  ON kb_mcp_change_plan (user_id, status, create_time);
