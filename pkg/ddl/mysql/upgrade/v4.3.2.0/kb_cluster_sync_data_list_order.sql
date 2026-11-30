-- 补齐「列表分页排序」索引：ClusterCacheService.searchByEw 的 orderBy=name 查询
--
-- 查询形态（searchByEw 逐集群 fan-out 后的实际 SQL）：
--   SELECT d.id, d.cluster_id, d.k8s_object_content, c.name, d.delete_time, d.health_value
--   FROM kb_cluster_sync_data d JOIN kb_cluster c ON d.cluster_id = c.id
--   WHERE d.k8s_api_group = ? AND d.k8s_resource_name = ?
--     AND d.cluster_id = ?                      -- 常量，使 JOIN 退化为 const 查表
--     AND c.cache_health_status = 'ready'
--   ORDER BY c.name, d.k8s_namespace, d.k8s_name
--   LIMIT ?, ?
--
-- 缺失该索引时，d.cluster_id 是 JOIN 带来的非常量 ref（kuboard.c.id），
-- 优化器退化为「枚举全表 + filesort」，且把每行 k8s_object_content（MEDIUMTEXT）
-- 一起拖进排序缓冲，最后只保留 20 行。
-- 实测（MariaDB 11.2，约 15 万行 / payload 约 600MB / 3 个集群）：
--   pods 6700ms、deployments 3050ms；r_rows × r_loops 恰等于表总量，即 100% 的行被读过一遍。
-- 补索引后 d 走 range + idx_kbcsd_list_order，Extra 仅 Using where（无 filesort / 无临时表），
-- 实测 0.065s / 0.048s。
--
-- 列顺序的讲究：
--   - 前三列 cluster_id + k8s_api_group + k8s_resource_name 构成等值前缀；
--   - k8s_namespace + k8s_name 紧随其后，使 ORDER BY 可由索引顺序直接满足，
--     从而 LIMIT 能提前终止（这正是全表枚举被消除的原因）；
--   - health_value 放在最后：它只作为过滤列参与，不能打头。
--     若把它提到等值前缀之后（形如 (...cluster_id, health_value, k8s_namespace, k8s_name)），
--     正常桶（未过滤 health_value）就会失去 ORDER BY 的索引有序性，反而退化。
--
-- 不使用前缀索引：实测数据为纯 ASCII（k8s_name 最长 54 字节、cluster_id 12 字节），
-- InnoDB 按实际长度存储，本索引实测约 33MB/15 万行（232 字节每行，含聚簇主键后缀）。
-- 其中主键 id 后缀（49 字节）+ 记录头约占打包体积的 48%，是任何二级索引都无法压缩的下限，
-- 缩短 varchar 列收益为零，且 utf8mb4 的前缀按字节切分会在多字节字符处截断。
--
-- kb_cluster_sync_data_deleted 同样加上：aliveType=dead 的列表查询走完全相同的代码路径
-- （同一套 selectListByEw / fan-out），否则「已删除对象」列表仍是旧的全表枚举路径。
-- PostgreSQL 的索引名在 schema 内全局唯一，故两张表使用不同名字（MySQL 侧亦保持同名一致）。

CREATE INDEX idx_kb_cluster_sync_data_list_order ON kb_cluster_sync_data (
    cluster_id,
    k8s_api_group,
    k8s_resource_name,
    k8s_namespace,
    k8s_name,
    health_value
);

CREATE INDEX idx_kb_cluster_sync_data_list_order_deleted ON kb_cluster_sync_data_deleted (
    cluster_id,
    k8s_api_group,
    k8s_resource_name,
    k8s_namespace,
    k8s_name,
    health_value
);