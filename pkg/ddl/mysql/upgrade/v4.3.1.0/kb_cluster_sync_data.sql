-- 优化 pod-count-on-nodes 查询（ClusterCacheService.podCountOnNodes）
-- 查询形态：SELECT column_1, count(id) FROM kb_cluster_sync_data
--   WHERE cluster_id = ? AND k8s_api_group = '' AND k8s_resource_name = 'pods'
--   GROUP BY column_1
-- 加覆盖索引前：无匹配索引，优化器走全表扫描 + 临时表 / filesort
-- （14 万行 / 6.9 万 pods 时单次 2.7~3s，集群越大越慢）
-- 加索引后：WHERE 三个等值走索引前缀，GROUP BY column_1 由索引末列直接服务，
-- count(id) 用二级索引内嵌主键，全程 index-only scan（实测约 0.12s，快约 20 倍）
CREATE INDEX idx_kb_cluster_sync_data_pod_count ON kb_cluster_sync_data (
    cluster_id,
    k8s_api_group,
    k8s_resource_name,
    column_1
);
