CREATE TABLE
  IF NOT EXISTS `kb_system_config` (
    id varchar(36) NOT NULL,
    name varchar(128) NOT NULL,
    value TEXT NOT NULL,
    is_current TINYINT NOT NULL,
    is_inject TINYINT NOT NULL,
    target_type varchar(64) NOT NULL,
    target_service varchar(128) NOT NULL,
    create_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    update_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    resource_version BIGINT DEFAULT 0,
    CONSTRAINT kb_system_config_PK PRIMARY KEY (id),
    INDEX kb_system_config_name_IDX (name)
  );

CREATE TABLE
  IF NOT EXISTS `kb_u_user` (
    id varchar(36) NOT NULL,
    username varchar(120) NULL,
    full_name varchar(120) NULL,
    email varchar(180) NULL,
    source VARCHAR(20) NOT NULL DEFAULT 'dao',
    password varchar(120) NULL,
    status varchar(30) NOT NULL,
    password_expiry_date DATE,
    password_try_count INT DEFAULT 0,
    password_try_time TIMESTAMP(3),
    user_expiry_date DATE,
    last_login_token_id varchar(36),
    last_login_time TIMESTAMP(3) DEFAULT "1970-01-10 00:00:00",
    last_login_ip varchar(60),
    create_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    update_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    mfa_secret VARCHAR(255) NULL,
    mfa_bound_at TIMESTAMP(3) NULL,
    mfa_recovery_codes TEXT NULL,
    mfa_emergency_codes TEXT NULL,
    resource_version BIGINT DEFAULT 0,
    deleted TINYINT DEFAULT 0,
    CONSTRAINT kb_u_user_PK PRIMARY KEY (id),
    CONSTRAINT kb_u_username_UN UNIQUE KEY (source, username)
  );

CREATE TABLE
  IF NOT EXISTS `kb_u_group` (
    id varchar(36) NOT NULL,
    name varchar(120) NOT NULL,
    description varchar(500) NOT NULL,
    status varchar(30) NOT NULL,
    create_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    update_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    resource_version BIGINT DEFAULT 0,
    deleted TINYINT DEFAULT 0,
    CONSTRAINT kb_u_group_PK PRIMARY KEY (id),
    CONSTRAINT kb_u_group_name_UN UNIQUE KEY (name)
  );

CREATE TABLE
  IF NOT EXISTS `kb_u_user_group` (
    id varchar(36) NOT NULL,
    kb_user_id varchar(36) NOT NULL,
    kb_user_source varchar(36) DEFAULT "dao" NOT NULL,
    kb_group_id varchar(36) NOT NULL,
    status varchar(30) NOT NULL,
    expiry_date DATE,
    create_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    update_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    resource_version BIGINT DEFAULT 0,
    deleted TINYINT DEFAULT 0,
    CONSTRAINT kb_u_user_group_PK PRIMARY KEY (id),
    CONSTRAINT kb_u_user_group_UN UNIQUE Key (kb_user_id, kb_group_id)
  );

CREATE TABLE
  IF NOT EXISTS `kb_u_role` (
    id varchar(36) NOT NULL,
    name varchar(120) NOT NULL,
    description varchar(500) NOT NULL,
    scope_type varchar(20) NOT NULL,
    role_rules TEXT NOT NULL,
    create_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    update_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    resource_version BIGINT DEFAULT 0,
    deleted TINYINT DEFAULT 0,
    CONSTRAINT kb_u_role_PK PRIMARY KEY (id),
    CONSTRAINT kb_u_role_UN UNIQUE Key (name)
  );

CREATE TABLE
  IF NOT EXISTS `kb_u_group_role` (
    id varchar(36) NOT NULL,
    kb_group_id varchar(36) NOT NULL,
    kb_role_id varchar(36) NOT NULL,
    scope_cluster varchar(36) DEFAULT "" NOT NULL,
    scope_namespace varchar(256) DEFAULT "" NOT NULL,
    create_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    resource_version BIGINT DEFAULT 0,
    deleted TINYINT DEFAULT 0,
    CONSTRAINT kb_u_group_role_PK PRIMARY KEY (id),
    CONSTRAINT kb_u_group_role_UN UNIQUE Key (
      kb_role_id,
      kb_group_id,
      scope_cluster,
      scope_namespace
    )
  );

CREATE TABLE
  IF NOT EXISTS `kb_cluster` (
    id varchar(36) NOT NULL,
    name varchar(120) NOT NULL,
    description varchar(1024),
    import_type varchar(24) NOT NULL,
    import_secret_info TEXT NOT NULL,
    import_status varchar(42),
    api_server_url varchar(512) NOT NULL,
    api_server_skip_verify_hostname boolean NOT NULL DEFAULT false,
    api_server_reverse_port INT,
    cache_k8s_version varchar(1024),
    cache_last_update_time TIMESTAMP(3),
    cache_health_status varchar(42) DEFAULT "unknown",
    cache_health_status_reason MEDIUMTEXT,
    cache_health_status_last_check_time TIMESTAMP(3) DEFAULT "1970-01-10 00:00:00",
    create_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    update_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    deleted TINYINT DEFAULT 0,
    resource_version BIGINT DEFAULT 0,
    CONSTRAINT cluster_PK PRIMARY KEY (id),
    CONSTRAINT cluster_UN UNIQUE KEY (name)
  );

CREATE TABLE
  IF NOT EXISTS `kb_cluster_sync_task` (
    id varchar(128) NOT NULL,
    cluster_id varchar(36) NOT NULL,
    k8s_api_group varchar(128) NOT NULL,
    k8s_api_version varchar(512) NOT NULL,
    k8s_kind varchar(128) NOT NULL,
    k8s_resource_name varchar(128) NOT NULL,
    k8s_resource_version varchar(128),
    object_count BIGINT DEFAULT 0,
    full_sync_status varchar(36) NOT NULL,
    full_sync_start_time TIMESTAMP(3) DEFAULT "1970-01-10 00:00:00",
    full_sync_end_time TIMESTAMP(3) DEFAULT "1970-01-10 00:00:00",
    incremental_sync_status varchar(36),
    incremental_sync_start_time TIMESTAMP(3) DEFAULT "1970-01-10 00:00:00",
    incremental_sync_end_time TIMESTAMP(3) DEFAULT "1970-01-10 00:00:00",
    incremental_sync_cycle_count BIGINT DEFAULT 0,
    create_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    resource_version BIGINT DEFAULT 0,
    CONSTRAINT kb_cluster_sync_task_PK PRIMARY KEY (id),
    CONSTRAINT kb_cluster_sync_task_UN UNIQUE KEY (cluster_id, k8s_api_version, k8s_resource_name)
  );

CREATE TABLE
  IF NOT EXISTS `kb_cluster_sync_task_log` (
    id varchar(36) NOT NULL,
    cluster_sync_task_id varchar(128) NOT NULL,
    sync_type varchar(36) NOT NULL,
    request_url varchar(512),
    response_code INT,
    response TEXT,
    exception_message TEXT,
    exception_stack TEXT,
    create_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    CONSTRAINT kb_cluster_sync_task_log_PK PRIMARY KEY (id),
    KEY `kb_cluster_sync_task_log_task_id_IDX` (`cluster_sync_task_id`) USING HASH
  );

CREATE TABLE
  IF NOT EXISTS `kb_cluster_sync_data` (
    id varchar(64) NOT NULL,
    cluster_id varchar(36) NOT NULL,
    cluster_sync_task_id varchar(128) NOT NULL,
    full_sync_batch_id varchar(36),
    k8s_uid varchar(36) NOT NULL,
    k8s_api_group varchar(128) NOT NULL,
    k8s_api_version varchar(512) NOT NULL,
    k8s_kind varchar(128) NOT NULL,
    k8s_resource_name varchar(128) NOT NULL,
    k8s_namespace varchar(128),
    cluster_id_and_k8s_namespace varchar(128) NOT NULL,
    k8s_name varchar(128) NOT NULL,
    k8s_resource_version varchar(48),
    k8s_owner_uid_1 varchar(36),
    k8s_owner_uid_2 varchar(36),
    k8s_owner_uid_3 varchar(36),
    k8s_object_content MEDIUMTEXT,
    k8s_creation_timestamp TIMESTAMP(3),
    column_1 varchar(128),
    column_2 varchar(128),
    column_3 varchar(128),
    create_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    CONSTRAINT kb_cluster_sync_data_PK PRIMARY KEY (id),
    CONSTRAINT kb_cluster_sync_data_k8s_uid_UN UNIQUE KEY (k8s_uid, cluster_id),
    KEY `kb_cluster_sync_data_cluster_id_IDX` (`cluster_id`) USING HASH,
    KEY `kb_cluster_sync_data_k8s_uid_IDX` (`k8s_uid`) USING HASH,
    KEY `kb_cluster_sync_data_k8s_xxx_IDX` (`k8s_uid`, `k8s_api_version`, `k8s_kind`) USING HASH,
    KEY `kb_cluster_sync_data_k8s_name_IDX` (`k8s_name`) USING BTREE
  );

CREATE TABLE
  IF NOT EXISTS `kb_mcp_change_plan` (
    id varchar(36) NOT NULL,
    user_id varchar(36) NOT NULL,
    agent_session_id varchar(64),
    client_name varchar(64),
    description varchar(512) NOT NULL DEFAULT '',
    status varchar(32) NOT NULL,
    danger_level varchar(16),
    approval_token varchar(64),
    approver_user_id varchar(36),
    approved_at TIMESTAMP(3) DEFAULT "1970-01-10 00:00:00",
    apply_started_at TIMESTAMP(3) DEFAULT "1970-01-10 00:00:00",
    apply_finished_at TIMESTAMP(3) DEFAULT "1970-01-10 00:00:00",
    current_step_id varchar(64),
    create_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    expires_at TIMESTAMP(3) DEFAULT "1970-01-10 00:00:00",
    resource_version BIGINT DEFAULT 0,
    CONSTRAINT kb_mcp_change_plan_PK PRIMARY KEY (id),
    CONSTRAINT kb_mcp_change_plan_token_UN UNIQUE KEY (approval_token)
  );
CREATE INDEX kb_mcp_change_plan_user_status_IDX ON kb_mcp_change_plan (user_id, status);
CREATE INDEX kb_mcp_change_plan_expires_IDX ON kb_mcp_change_plan (expires_at);

CREATE TABLE
  IF NOT EXISTS `kb_mcp_change_plan_step` (
    id varchar(64) NOT NULL,
    plan_id varchar(36) NOT NULL,
    seq INT NOT NULL,
    tool_name varchar(64) NOT NULL,
    description varchar(512) NOT NULL DEFAULT '',
    cluster_id varchar(36),
    namespace varchar(128),
    resource varchar(256),
    danger_level varchar(16),
    approved TINYINT DEFAULT 1,
    status varchar(32) NOT NULL,
    args_json MEDIUMTEXT,
    before_obj_json MEDIUMTEXT,
    after_obj_json MEDIUMTEXT,
    dry_run_status_code INT,
    dry_run_resp_body MEDIUMTEXT,
    dry_run_unsupported TINYINT DEFAULT 0,
    apply_status_code INT,
    apply_resp_body MEDIUMTEXT,
    error_message varchar(1024),
    dry_run_at TIMESTAMP(3) NULL,
    -- 必须显式 NULL：MySQL 5.7 默认 explicit_defaults_for_timestamp=0 时，表内**第一个**
    -- 没写 DEFAULT 的 TIMESTAMP 列会被隐式改成 `NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE
    -- CURRENT_TIMESTAMP`；紧跟其后的裸 TIMESTAMP(3) 列就变成「第二个自动更新列」，
    -- 建表报 ERROR 1067 Invalid default value。显式 NULL 可避开这条隐式规则。
    applied_at TIMESTAMP(3) NULL,
    create_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    CONSTRAINT kb_mcp_change_plan_step_PK PRIMARY KEY (id),
    KEY kb_mcp_change_plan_step_plan_IDX (plan_id)
  );

CREATE TABLE
  IF NOT EXISTS `kb_u_oidc_session` (
    id VARCHAR(36) NOT NULL,
    user_id VARCHAR(36) NOT NULL,
    idp_id_token TEXT,
    idp_refresh_token TEXT,
    idp_access_token TEXT,
    idp_id_token_expires_at TIMESTAMP(3),
    idp_refresh_expires_at TIMESTAMP(3) NULL,
    -- 同上：MySQL 5.7 explicit_defaults_for_timestamp=0 下不能有第二个裸 TIMESTAMP(3)
    created_at TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    last_refresh_at TIMESTAMP(3) NULL,
    refresh_lock_until TIMESTAMP(3) NULL,
    CONSTRAINT kb_u_oidc_session_PK PRIMARY KEY (id)
  );
CREATE INDEX kb_u_oidc_session_user_IDX ON kb_u_oidc_session (user_id);

-- kb_instance_runtime: 多实例检测单槽位（P1-1 修复）。全表一行（id='default'），
-- Caffeine 模式下启动时 UPDATE 抢占：0 行 = 已有别的实例在心跳 TTL 内。
-- MySQL / PostgreSQL / OpenGauss 共用同一 schema（DdlService 按 sqlMode 选目录）。
CREATE TABLE
  IF NOT EXISTS `kb_instance_runtime` (
    id varchar(36) NOT NULL,
    owner_id varchar(64) NOT NULL,
    owner_host varchar(256) NOT NULL,
    started_at TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    heartbeat_at TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    create_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    update_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    resource_version BIGINT DEFAULT 0,
    CONSTRAINT kb_instance_runtime_PK PRIMARY KEY (id)
  );
-- kb_backup_record: 配置导出快照的记录表。
-- 每次 GET /api/config.kuboard.cn/v4/backup 成功生成快照后落一行，
-- 作为「上次配置备份时间」的 SSOT（供待办提醒 / 平台健康诊断共用）。
CREATE TABLE
  IF NOT EXISTS `kb_backup_record` (
    id varchar(36) NOT NULL,
    export_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    user_id varchar(36) NULL,
    user_name varchar(120) NULL,
    sections varchar(1000) NULL,
    include_sensitive TINYINT DEFAULT 0,
    create_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    update_time TIMESTAMP(3) DEFAULT current_timestamp(3) NOT NULL,
    resource_version BIGINT DEFAULT 0,
    CONSTRAINT kb_backup_record_PK PRIMARY KEY (id)
  );
CREATE INDEX kb_backup_record_export_time_IDX ON kb_backup_record (export_time);
