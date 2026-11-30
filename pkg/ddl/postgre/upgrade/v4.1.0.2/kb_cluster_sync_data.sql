CREATE TABLE kb_cluster_sync_data_deleted (
  id varchar(64) NOT NULL,
  cluster_id varchar(36) NOT NULL,
  cluster_sync_task_id varchar(128) NOT NULL,
  full_sync_batch_id varchar(36) DEFAULT NULL,
  k8s_uid varchar(36) NOT NULL,
  k8s_api_group varchar(128) NOT NULL,
  k8s_api_version varchar(512) NOT NULL,
  k8s_kind varchar(128) NOT NULL,
  k8s_resource_name varchar(128) NOT NULL,
  k8s_namespace varchar(128) DEFAULT NULL,
  cluster_id_and_k8s_namespace varchar(128) NOT NULL,
  k8s_name varchar(128) NOT NULL,
  k8s_resource_version varchar(48) DEFAULT NULL,
  k8s_owner_uid_1 varchar(36) DEFAULT NULL,
  k8s_owner_uid_2 varchar(36) DEFAULT NULL,
  k8s_owner_uid_3 varchar(36) DEFAULT NULL,
  k8s_object_content TEXT DEFAULT NULL,
  k8s_creation_timestamp TIMESTAMP(3) NULL DEFAULT NULL,
  column_1 varchar(128) DEFAULT NULL,
  column_2 varchar(128) DEFAULT NULL,
  column_3 varchar(128) DEFAULT NULL,
  create_time TIMESTAMP(3) NOT NULL DEFAULT current_timestamp(3),
  delete_time TIMESTAMP(3) NULL DEFAULT NULL,
  PRIMARY KEY (id),
  UNIQUE (k8s_uid, cluster_id)
);

CREATE INDEX kb_cluster_sync_data_cluster_id_idx ON kb_cluster_sync_data_deleted (cluster_id);
CREATE INDEX kb_cluster_sync_data_k8s_xxx_idx ON kb_cluster_sync_data_deleted (k8s_uid, k8s_api_version, k8s_kind);
CREATE INDEX kb_cluster_sync_data_k8s_name_idx ON kb_cluster_sync_data_deleted (k8s_name);
CREATE INDEX idx_kb_cluster_sync_data_creation_time ON kb_cluster_sync_data_deleted (k8s_creation_timestamp DESC);
CREATE INDEX idx_kb_cluster_sync_data_task_id ON kb_cluster_sync_data_deleted (cluster_sync_task_id);
CREATE INDEX idx_kb_cluster_sync_data_namespace ON kb_cluster_sync_data_deleted (cluster_id_and_k8s_namespace);
CREATE INDEX idx_kb_cluster_sync_data_events_2 ON kb_cluster_sync_data_deleted (k8s_api_group, k8s_resource_name, cluster_id_and_k8s_namespace, k8s_owner_uid_1);
CREATE INDEX idx_kb_cluster_sync_data_delete_time ON kb_cluster_sync_data_deleted (delete_time);

CREATE INDEX idx_kb_cluster_sync_data_events_2 ON kb_cluster_sync_data (
    k8s_api_group, 
    k8s_resource_name, 
    cluster_id_and_k8s_namespace, 
    k8s_owner_uid_1
);

DROP INDEX IF EXISTS idx_kb_cluster_sync_data_events;
DROP INDEX IF EXISTS kb_cluster_sync_data_k8s_uid_idx;

INSERT INTO kb_cluster_sync_data_deleted SELECT * FROM kb_cluster_sync_data WHERE delete_time IS NOT NULL;
DELETE FROM kb_cluster_sync_data WHERE delete_time IS NOT NULL;