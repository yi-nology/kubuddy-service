-- issue #733：集群 NodePort 允许范围（kb_cluster.service_node_port_range）
--
-- 背景：Kuboard 前端 Service 表单曾把 NodePort 硬编码限制在 30000-32767（K8s 默认
-- --service-node-port-range）。管理员通过 --service-node-port-range 自定义了更宽范围
-- （如 1-65535 以便用 80/443）的集群，界面仍按默认值拦截低位端口，且相对 v3 是行为回退。
--
-- K8s 刻意不通过 API 暴露 apiserver flag，无法可靠自动探测实际范围，
-- 因此改为由管理员在集群详情「基本信息」页手动配置本列（空 = 使用默认 30000-32767）。
--
-- 列：service_node_port_range VARCHAR(32) NULL
--   - 格式 "<min>-<max>"（如 "1-65535"、"30000-32767"），由前端解析为 min/max；
--   - NULL / 空 = 使用 K8s 默认 30000-32767（托管集群用户零配置）。
--
-- 兼容性：可空 → 存量行不受影响。
-- 幂等：重复 ADD COLUMN 报 Duplicate column name，在 DdlService.isIdempotentSkip 白名单内。
-- install/1-create-tables.sql 未含此列（与 time_zone / proxy_url 同模式：由本 upgrade 补齐）。

ALTER TABLE `kb_cluster`
  ADD COLUMN `service_node_port_range` varchar(32) DEFAULT NULL;
