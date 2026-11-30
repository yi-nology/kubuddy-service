-- CREATE INDEX idx_kb_cluster_sync_data_events ON kb_cluster_sync_data (
--     k8s_api_group, 
--     k8s_resource_name, 
--     cluster_id_and_k8s_namespace, 
--     k8s_owner_uid_1, 
--     delete_time
-- );

CREATE INDEX idx_kb_cluster_sync_data_creation_time ON kb_cluster_sync_data (
    k8s_creation_timestamp DESC
);

CREATE INDEX idx_kb_cluster_cache_health ON kb_cluster (
    cache_health_status
);