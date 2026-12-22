// Package db 定义 Kuboard 的持久化实体与数据库装配。
//
// 实体严格对齐**最终** schema（install + 32 个 upgrade 脚本的并集，共 20 张表），
// 列名/类型可由 pkg/ddl 下的原始 SQL 脚本逐条核对。
//
// MyBatis-Plus → GORM 的语义映射：
//
//	@TableId              → gorm:"primaryKey"
//	@Version              → gorm:"version"（乐观锁）
//	deleted (TINYINT)     → gorm:"softDelete"（自定义整型软删除）
//	map-underscore-to-camel-case → GORM 默认 NamingStrategy 即为驼峰↔下划线
package db

import (
	"time"
)

// TableSystemConfig 对应 kb_system_config。
type TableSystemConfig struct {
	ID            string    `gorm:"column:id;primaryKey;type:varchar(36)"`
	Name          string    `gorm:"column:name;type:varchar(128);not null;index"`
	Value         string    `gorm:"column:value;type:text;not null"`
	IsCurrent     bool      `gorm:"column:is_current;not null"`
	IsInject      bool      `gorm:"column:is_inject;not null"`
	TargetType    string    `gorm:"column:target_type;type:varchar(64);not null"`
	TargetService string    `gorm:"column:target_service;type:varchar(128);not null"`
	CreateTime    time.Time `gorm:"column:create_time;not null;autoCreateTime"`
	UpdateTime    time.Time `gorm:"column:update_time;not null;autoUpdateTime"`
	ResourceVer   int64     `gorm:"column:resource_version;default:0"`
}

func (TableSystemConfig) TableName() string { return "kb_system_config" }

// TableUser 对应 kb_u_user。
type TableUser struct {
	ID                       string     `gorm:"column:id;primaryKey;type:varchar(36)"`
	Username                 *string    `gorm:"column:username;type:varchar(120);uniqueIndex:kb_u_username_UN"`
	FullName                 *string    `gorm:"column:full_name;type:varchar(120)"`
	Email                    *string    `gorm:"column:email;type:varchar(180)"`
	Source                   string     `gorm:"column:source;type:varchar(20);not null;default:dao;uniqueIndex:kb_u_username_UN"`
	Password                 *string    `gorm:"column:password;type:varchar(120)"`
	Status                   string     `gorm:"column:status;type:varchar(30);not null"`
	PasswordExpiryDate       *time.Time `gorm:"column:password_expiry_date;type:date"`
	PasswordTryCount         int        `gorm:"column:password_try_count;default:0"`
	PasswordTryTime          *time.Time `gorm:"column:password_try_time"`
	PasswordLockCount        *int       `gorm:"column:password_lock_count"`
	PasswordLockTime         *time.Time `gorm:"column:password_lock_time"`
	PasswordModifyHistory    *string    `gorm:"column:password_modify_history;type:text"`
	UserExpiryDate           *time.Time `gorm:"column:user_expiry_date;type:date"`
	LastLoginTokenID         *string    `gorm:"column:last_login_token_id;type:varchar(36)"`
	LastLoginIP              *string    `gorm:"column:last_login_ip;type:varchar(60)"`
	LastLoginTime            *time.Time `gorm:"column:last_login_time"`
	TerminalTheme            *string    `gorm:"column:terminal_theme;type:varchar(5000)"`
	MFASecret                *string    `gorm:"column:mfa_secret;type:varchar(255)"`
	MFABoundAt               *time.Time `gorm:"column:mfa_bound_at"`
	MFARecoveryCodes         *string    `gorm:"column:mfa_recovery_codes;type:text"`
	MFAEmergencyCodes        *string    `gorm:"column:mfa_emergency_codes;type:text"`
	BackupReminderMutedUntil *time.Time `gorm:"column:backup_reminder_muted_until"`
	// SyncDegradedTodoMutedUntil 受限同步待办的静音截止（上游 v4.3.5.0 加列）。
	// 与 SyncFailedTodoMutedUntil **分列**：degraded=「本环境不可能完成」，
	// failed=「这次失败了」，共用一列会让「知道了」互相影响。
	SyncDegradedTodoMutedUntil *time.Time `gorm:"column:sync_degraded_todo_muted_until"`
	// SyncFailedTodoMutedUntil 同步失败待办的静音截止（上游 v4.3.5.0 加列）。
	SyncFailedTodoMutedUntil *time.Time `gorm:"column:sync_failed_todo_muted_until"`
	CreateTime               time.Time  `gorm:"column:create_time;not null;autoCreateTime"`
	UpdateTime               time.Time  `gorm:"column:update_time;not null;autoUpdateTime"`
	ResourceVer              int64      `gorm:"column:resource_version;default:0"`
	Deleted                  SoftDelete `gorm:"column:deleted;softDelete;default:0"`
}

func (TableUser) TableName() string { return "kb_u_user" }

// TableGroup 对应 kb_u_group。
type TableGroup struct {
	ID          string     `gorm:"column:id;primaryKey;type:varchar(36)"`
	Name        string     `gorm:"column:name;type:varchar(120);not null;uniqueIndex"`
	Description string     `gorm:"column:description;type:varchar(500);not null"`
	Status      string     `gorm:"column:status;type:varchar(30);not null"`
	CreateTime  time.Time  `gorm:"column:create_time;not null;autoCreateTime"`
	UpdateTime  time.Time  `gorm:"column:update_time;not null;autoUpdateTime"`
	ResourceVer int64      `gorm:"column:resource_version;default:0"`
	Deleted     SoftDelete `gorm:"column:deleted;softDelete;default:0"`
}

func (TableGroup) TableName() string { return "kb_u_group" }

// TableUserGroup 对应 kb_u_user_group（用户↔用户组）。
type TableUserGroup struct {
	ID           string     `gorm:"column:id;primaryKey;type:varchar(36)"`
	KBUserID     string     `gorm:"column:kb_user_id;type:varchar(36);not null;uniqueIndex:kb_u_user_group_UN"`
	KBUserSource string     `gorm:"column:kb_user_source;type:varchar(36);not null;default:dao"`
	KBGroupID    string     `gorm:"column:kb_group_id;type:varchar(36);not null;uniqueIndex:kb_u_user_group_UN"`
	Status       string     `gorm:"column:status;type:varchar(30);not null"`
	ExpiryDate   *time.Time `gorm:"column:expiry_date;type:date"`
	CreateTime   time.Time  `gorm:"column:create_time;not null;autoCreateTime"`
	UpdateTime   time.Time  `gorm:"column:update_time;not null;autoUpdateTime"`
	ResourceVer  int64      `gorm:"column:resource_version;default:0"`
	Deleted      SoftDelete `gorm:"column:deleted;softDelete;default:0"`
}

func (TableUserGroup) TableName() string { return "kb_u_user_group" }

// TableRole 对应 kb_u_role。role_rules 以 JSON 文本存储。
//
// ⚠ 列名是 role_rules 而不是 rules：上游 v4.3.7.1 已把 kb_u_role.rules 改名
// role_rules（issue eip-work/kuboard-press#691 —— RULES 是移动云/腾讯云 TXSQL 等
// MySQL 兼容内核的保留字，未加引号的列名让 CREATE TABLE 必然 ER 1064 ⇒ 整站起不来）。
// 上游依据 ddl/mysql/install/1-create-tables.sql:82,400-414 与 ddl/AGENTS.md:116。
type TableRole struct {
	ID          string     `gorm:"column:id;primaryKey;type:varchar(36)"`
	Name        string     `gorm:"column:name;type:varchar(120);not null;uniqueIndex"`
	Description string     `gorm:"column:description;type:varchar(500);not null"`
	ScopeType   string     `gorm:"column:scope_type;type:varchar(20);not null"`
	Rules       string     `gorm:"column:role_rules;type:text;not null"`
	CreateTime  time.Time  `gorm:"column:create_time;not null;autoCreateTime"`
	UpdateTime  time.Time  `gorm:"column:update_time;not null;autoUpdateTime"`
	ResourceVer int64      `gorm:"column:resource_version;default:0"`
	Deleted     SoftDelete `gorm:"column:deleted;softDelete;default:0"`
}

func (TableRole) TableName() string { return "kb_u_role" }

// TableGroupRole 对应 kb_u_group_role（用户组↔角色，带作用域）。
type TableGroupRole struct {
	ID        string `gorm:"column:id;primaryKey;type:varchar(36)"`
	KBGroupID string `gorm:"column:kb_group_id;type:varchar(36);not null;uniqueIndex:kb_u_group_role_UN"`
	KBRoleID  string `gorm:"column:kb_role_id;type:varchar(36);not null;uniqueIndex:kb_u_group_role_UN"`
	// ⚠️ default:'' —— 原先写的是 default:;（值成了分号本身），AutoMigrate 出的
	// 列既没拿到空串默认值又 NOT NULL ⇒ sqlite 下零值插入直接约束失败
	//（生产 DDL 走 mysql/postgre 脚本不受影响，但离线测试库会踩）。
	ScopeCluster   string     `gorm:"column:scope_cluster;type:varchar(36);not null;default:'';uniqueIndex:kb_u_group_role_UN"`
	ScopeNamespace string     `gorm:"column:scope_namespace;type:varchar(256);not null;default:'';uniqueIndex:kb_u_group_role_UN"`
	CreateTime     time.Time  `gorm:"column:create_time;not null;autoCreateTime"`
	ResourceVer    int64      `gorm:"column:resource_version;default:0"`
	Deleted        SoftDelete `gorm:"column:deleted;softDelete;default:0"`
}

func (TableGroupRole) TableName() string { return "kb_u_group_role" }

// TableCluster 对应 kb_cluster。
type TableCluster struct {
	ID                          string  `gorm:"column:id;primaryKey;type:varchar(36)"`
	Name                        string  `gorm:"column:name;type:varchar(120);not null;uniqueIndex"`
	Description                 *string `gorm:"column:description;type:varchar(1024)"`
	ImportType                  string  `gorm:"column:import_type;type:varchar(24);not null"`
	ImportSecretInfo            string  `gorm:"column:import_secret_info;type:text;not null"`
	ImportStatus                *string `gorm:"column:import_status;type:varchar(42)"`
	APIServerURL                string  `gorm:"column:api_server_url;type:varchar(512);not null"`
	APIServerSkipVerifyHostname bool    `gorm:"column:api_server_skip_verify_hostname;not null;default:false"`
	APIServerReversePort        *int    `gorm:"column:api_server_reverse_port"`
	ProxyURL                    *string `gorm:"column:proxy_url;type:varchar(300)"`
	TimeZone                    *string `gorm:"column:time_zone;type:varchar(60)"`
	// ServiceNodePortRange 集群的 NodePort 允许范围（"<min>-<max>"，上游 v4.3.7.1 加列）。
	// 空 = 用 K8s 默认 30000-32767。
	ServiceNodePortRange           *string    `gorm:"column:service_node_port_range;type:varchar(32)"`
	CacheK8sVersion                *string    `gorm:"column:cache_k8s_version;type:varchar(1024)"`
	CacheLastUpdateTime            *time.Time `gorm:"column:cache_last_update_time"`
	CacheHealthStatus              *string    `gorm:"column:cache_health_status;type:varchar(42);default:unknown"`
	CacheHealthStatusReason        *string    `gorm:"column:cache_health_status_reason;type:text"`
	CacheHealthStatusLastCheckTime *time.Time `gorm:"column:cache_health_status_last_check_time"`
	CreateTime                     time.Time  `gorm:"column:create_time;not null;autoCreateTime"`
	UpdateTime                     time.Time  `gorm:"column:update_time;not null;autoUpdateTime"`
	ResourceVer                    int64      `gorm:"column:resource_version;default:0"`
	Deleted                        SoftDelete `gorm:"column:deleted;softDelete;default:0"`
}

func (TableCluster) TableName() string { return "kb_cluster" }

// TableClusterSyncTask 对应 kb_cluster_sync_task。
type TableClusterSyncTask struct {
	ID                        string     `gorm:"column:id;primaryKey;type:varchar(128)"`
	ClusterID                 string     `gorm:"column:cluster_id;type:varchar(36);not null;uniqueIndex:kb_cluster_sync_task_UN"`
	K8sAPIGroup               string     `gorm:"column:k8s_api_group;type:varchar(128);not null;uniqueIndex:kb_cluster_sync_task_UN"`
	K8sAPIVersion             string     `gorm:"column:k8s_api_version;type:varchar(512);not null;uniqueIndex:kb_cluster_sync_task_UN"`
	K8sKind                   string     `gorm:"column:k8s_kind;type:varchar(128);not null"`
	K8sResourceName           string     `gorm:"column:k8s_resource_name;type:varchar(128);not null;uniqueIndex:kb_cluster_sync_task_UN"`
	K8sResourceVersion        *string    `gorm:"column:k8s_resource_version;type:varchar(128)"`
	ObjectCount               int64      `gorm:"column:object_count;default:0"`
	FullSyncStatus            string     `gorm:"column:full_sync_status;type:varchar(36);not null"`
	FullSyncStartTime         *time.Time `gorm:"column:full_sync_start_time"`
	FullSyncEndTime           *time.Time `gorm:"column:full_sync_end_time"`
	IncrementalSyncStatus     *string    `gorm:"column:incremental_sync_status;type:varchar(36)"`
	IncrementalSyncStartTime  *time.Time `gorm:"column:incremental_sync_start_time"`
	IncrementalSyncEndTime    *time.Time `gorm:"column:incremental_sync_end_time"`
	IncrementalSyncCycleCount int64      `gorm:"column:incremental_sync_cycle_count;default:0"`
	// 上游 v4.3.5.0 新增的三组列（DDL kb_cluster_sync_task_owner.sql / kb_cluster_sync_task_degraded.sql）：
	//   incremental_sync_owner        varchar(128) —— watch 持有者 instanceId；NULL = 无持有者
	//   incremental_resume_attempts    INT          —— 本卡死周期内已续播次数
	//   sync_degraded                  TINYINT      —— 1 = 本资源处于受限同步
	//   sync_degraded_since            TIMESTAMP    —— 进入受限同步的时刻
	//   sync_degraded_reason           varchar(64)  —— handoff_expired / fullsync_eta_exceeded / manual
	//   sync_degraded_evidence         TEXT         —— JSON 实测证据
	IncrementalSyncOwner      *string    `gorm:"column:incremental_sync_owner;type:varchar(128)"`
	IncrementalResumeAttempts int64      `gorm:"column:incremental_resume_attempts;default:0"`
	SyncDegraded              int64      `gorm:"column:sync_degraded;default:0"`
	SyncDegradedSince         *time.Time `gorm:"column:sync_degraded_since"`
	SyncDegradedReason        *string    `gorm:"column:sync_degraded_reason;type:varchar(64)"`
	SyncDegradedEvidence      *string    `gorm:"column:sync_degraded_evidence;type:text"`
	CreateTime                time.Time  `gorm:"column:create_time;not null;autoCreateTime"`
	ResourceVer               int64      `gorm:"column:resource_version;default:0"`
}

func (TableClusterSyncTask) TableName() string { return "kb_cluster_sync_task" }

// TableClusterSyncTaskLog 对应 kb_cluster_sync_task_log。
type TableClusterSyncTaskLog struct {
	ID                string    `gorm:"column:id;primaryKey;type:varchar(36)"`
	ClusterSyncTaskID string    `gorm:"column:cluster_sync_task_id;type:varchar(128);not null;index"`
	SyncType          string    `gorm:"column:sync_type;type:varchar(36);not null"`
	RequestURL        *string   `gorm:"column:request_url;type:varchar(512)"`
	ResponseCode      *int      `gorm:"column:response_code"`
	Response          *string   `gorm:"column:response;type:text"`
	ExceptionMessage  *string   `gorm:"column:exception_message;type:text"`
	ExceptionStack    *string   `gorm:"column:exception_stack;type:text"`
	CreateTime        time.Time `gorm:"column:create_time;not null;autoCreateTime"`
}

func (TableClusterSyncTaskLog) TableName() string { return "kb_cluster_sync_task_log" }

// TableClusterSyncData 对应 kb_cluster_sync_data（集群对象缓存）。
type TableClusterSyncData struct {
	ID                       string     `gorm:"column:id;primaryKey;type:varchar(64)"`
	ClusterID                string     `gorm:"column:cluster_id;type:varchar(36);not null;index;uniqueIndex:kb_cluster_sync_data_k8s_uid_UN,priority:2"`
	ClusterSyncTaskID        string     `gorm:"column:cluster_sync_task_id;type:varchar(128);not null"`
	FullSyncBatchID          *string    `gorm:"column:full_sync_batch_id;type:varchar(36)"`
	K8sUID                   string     `gorm:"column:k8s_uid;type:varchar(36);not null;uniqueIndex:kb_cluster_sync_data_k8s_uid_UN,priority:1"`
	K8sAPIGroup              string     `gorm:"column:k8s_api_group;type:varchar(128);not null"`
	K8sAPIVersion            string     `gorm:"column:k8s_api_version;type:varchar(512);not null"`
	K8sKind                  string     `gorm:"column:k8s_kind;type:varchar(128);not null"`
	K8sResourceName          string     `gorm:"column:k8s_resource_name;type:varchar(128);not null"`
	K8sNamespace             *string    `gorm:"column:k8s_namespace;type:varchar(128)"`
	ClusterIDAndK8sNamespace string     `gorm:"column:cluster_id_and_k8s_namespace;type:varchar(128);not null"`
	K8sName                  string     `gorm:"column:k8s_name;type:varchar(253);not null;index"`
	K8sResourceVersion       *string    `gorm:"column:k8s_resource_version;type:varchar(48)"`
	K8sResourceVersionNum    *int64     `gorm:"column:k8s_resource_version_num;->"`
	K8sOwnerUID1             *string    `gorm:"column:k8s_owner_uid_1;type:varchar(253)"`
	K8sOwnerUID2             *string    `gorm:"column:k8s_owner_uid_2;type:varchar(36)"`
	K8sOwnerUID3             *string    `gorm:"column:k8s_owner_uid_3;type:varchar(36)"`
	K8sObjectContent         *string    `gorm:"column:k8s_object_content;type:text"`
	K8sCreationTimestamp     *time.Time `gorm:"column:k8s_creation_timestamp"`
	Column1                  *string    `gorm:"column:column_1;type:varchar(128)"`
	Column2                  *string    `gorm:"column:column_2;type:varchar(128)"`
	Column3                  *string    `gorm:"column:column_3;type:varchar(128)"`
	HealthValue              *int       `gorm:"column:health_value"`
	RequestCPUMilli          *int64     `gorm:"column:request_cpu_milli"`
	RequestMemoryByte        *int64     `gorm:"column:request_memory_byte"`
	DeleteTime               *time.Time `gorm:"column:delete_time"`
	CreateTime               time.Time  `gorm:"column:create_time;not null;autoCreateTime"`
}

func (TableClusterSyncData) TableName() string { return "kb_cluster_sync_data" }

// TableMCPChangePlan 对应 kb_mcp_change_plan。
type TableMCPChangePlan struct {
	ID             string  `gorm:"column:id;primaryKey;type:varchar(36)"`
	UserID         string  `gorm:"column:user_id;type:varchar(36);not null;index:kb_mcp_change_plan_user_status_IDX"`
	AgentSessionID *string `gorm:"column:agent_session_id;type:varchar(64)"`
	ClientName     *string `gorm:"column:client_name;type:varchar(64)"`
	// ClientTaskID / TaskTitle 是上游 v4.3.5.0 引入的「任务归属」列
	// （上游 DDL kb_mcp_change_plan_task.sql）：
	//   client_task_id varchar(64)  —— 调用方提供的任务标识（[A-Za-z0-9._-]{1,64}）；NULL = 未声明
	//   task_title     varchar(256) —— 给审批页看的任务名（可选）
	// 两列都可空 ⇒ 历史 plan 不受影响（client_task_id IS NULL 不参与 task 绑定）。
	ClientTaskID *string `gorm:"column:client_task_id;type:varchar(64);index:kb_mcp_change_plan_task_IDX"`
	TaskTitle    *string `gorm:"column:task_title;type:varchar(256)"`

	Description     string     `gorm:"column:description;type:varchar(512);not null;default:''"`
	Status          string     `gorm:"column:status;type:varchar(32);not null;index:kb_mcp_change_plan_user_status_IDX"`
	DangerLevel     *string    `gorm:"column:danger_level;type:varchar(16)"`
	ApprovalToken   *string    `gorm:"column:approval_token;type:varchar(64);uniqueIndex"`
	ApproverUserID  *string    `gorm:"column:approver_user_id;type:varchar(36)"`
	ApprovedAt      *time.Time `gorm:"column:approved_at"`
	ApplyStartedAt  *time.Time `gorm:"column:apply_started_at"`
	ApplyFinishedAt *time.Time `gorm:"column:apply_finished_at"`
	CurrentStepID   *string    `gorm:"column:current_step_id;type:varchar(64)"`
	CreateTime      time.Time  `gorm:"column:create_time;not null;autoCreateTime"`
	ExpiresAt       *time.Time `gorm:"column:expires_at;index:kb_mcp_change_plan_expires_IDX"`
	ResourceVer     int64      `gorm:"column:resource_version;default:0"`
}

func (TableMCPChangePlan) TableName() string { return "kb_mcp_change_plan" }

// TableMCPChangePlanStep 对应 kb_mcp_change_plan_step。
type TableMCPChangePlanStep struct {
	ID                string     `gorm:"column:id;primaryKey;type:varchar(64)"`
	PlanID            string     `gorm:"column:plan_id;type:varchar(36);not null;index:kb_mcp_change_plan_step_plan_IDX"`
	Seq               int        `gorm:"column:seq;not null"`
	ToolName          string     `gorm:"column:tool_name;type:varchar(64);not null"`
	Description       string     `gorm:"column:description;type:varchar(512);not null;default:''"`
	ClusterID         *string    `gorm:"column:cluster_id;type:varchar(36)"`
	Namespace         *string    `gorm:"column:namespace;type:varchar(128)"`
	Resource          *string    `gorm:"column:resource;type:varchar(256)"`
	DangerLevel       *string    `gorm:"column:danger_level;type:varchar(16)"`
	Approved          bool       `gorm:"column:approved;default:true"`
	Status            string     `gorm:"column:status;type:varchar(32);not null"`
	ArgsJSON          *string    `gorm:"column:args_json;type:text"`
	BeforeObjJSON     *string    `gorm:"column:before_obj_json;type:text"`
	AfterObjJSON      *string    `gorm:"column:after_obj_json;type:text"`
	DryRunStatusCode  *int       `gorm:"column:dry_run_status_code"`
	DryRunRespBody    *string    `gorm:"column:dry_run_resp_body;type:text"`
	DryRunUnsupported bool       `gorm:"column:dry_run_unsupported;default:false"`
	ApplyStatusCode   *int       `gorm:"column:apply_status_code"`
	ApplyRespBody     *string    `gorm:"column:apply_resp_body;type:text"`
	ErrorMessage      *string    `gorm:"column:error_message;type:varchar(1024)"`
	DryRunAt          *time.Time `gorm:"column:dry_run_at"`
	AppliedAt         *time.Time `gorm:"column:applied_at"`
	CreateTime        time.Time  `gorm:"column:create_time;not null;autoCreateTime"`
}

func (TableMCPChangePlanStep) TableName() string { return "kb_mcp_change_plan_step" }

// TableMCPPlanEvent 对应 kb_mcp_plan_event。
//
// 上游 v4.3.5.0 新增（DDL kb_mcp_plan_event.sql）：持久化事件日志，
// 让「订阅后新建的计划自动纳入」与「断线重连从游标续拉」成立。
// 游标语义 = "e:<kb_mcp_plan_event.id>"（全局自增，跨实例 / 跨重启有效）；
// event_id 只用于去重，不参与排序。
type TableMCPPlanEvent struct {
	ID           int64     `gorm:"column:id;primaryKey;autoIncrement"`
	EventID      string    `gorm:"column:event_id;type:varchar(40);not null;uniqueIndex:kb_mcp_plan_event_event_UN"`
	UserID       string    `gorm:"column:user_id;type:varchar(36);not null;index:kb_mcp_plan_event_user_IDX"`
	PlanID       string    `gorm:"column:plan_id;type:varchar(36);not null"`
	ClientTaskID *string   `gorm:"column:client_task_id;type:varchar(64);index:kb_mcp_plan_event_user_task_IDX"`
	PlanSeq      int64     `gorm:"column:plan_seq;default:0"`
	Event        string    `gorm:"column:event;type:varchar(32);not null"`
	Status       string    `gorm:"column:status;type:varchar(32);not null"`
	Payload      *string   `gorm:"column:payload;type:mediumtext"`
	CreateTime   time.Time `gorm:"column:create_time;not null;autoCreateTime;index:kb_mcp_plan_event_create_time_IDX"`
}

func (TableMCPPlanEvent) TableName() string { return "kb_mcp_plan_event" }

// TableMCPEventCursor 对应 kb_mcp_event_cursor。
//
// 每用户一行：touched_at 由该用户的计划事件写入在同一事务里刷新，
// 同用户的事件写入靠这行的行锁串行化 ⇒ 「同用户内 id 顺序 = 提交顺序」。
type TableMCPEventCursor struct {
	UserID    string    `gorm:"column:user_id;primaryKey;type:varchar(36)"`
	TouchedAt time.Time `gorm:"column:touched_at;not null;autoCreateTime"`
}

func (TableMCPEventCursor) TableName() string { return "kb_mcp_event_cursor" }

// TableOidcSession 对应 kb_u_oidc_session。
type TableOidcSession struct {
	ID                  string     `gorm:"column:id;primaryKey;type:varchar(36)"`
	UserID              string     `gorm:"column:user_id;type:varchar(36);not null;index:kb_u_oidc_session_user_IDX"`
	IdpIDToken          *string    `gorm:"column:idp_id_token;type:text"`
	IdpRefreshToken     *string    `gorm:"column:idp_refresh_token;type:text"`
	IdpAccessToken      *string    `gorm:"column:idp_access_token;type:text"`
	IdpIDTokenExpiresAt *time.Time `gorm:"column:idp_id_token_expires_at"`
	IdpRefreshExpiresAt *time.Time `gorm:"column:idp_refresh_expires_at"`
	// IdpSub / IdpSid 是 IdP 侧的 subject / session id（上游 v4.3.4.0 加列）。
	// 背通道登出按 (idp_sub, idp_sid) 定位会话 ⇒ 没有这两列就退不干净。
	IdpSub           *string    `gorm:"column:idp_sub;type:varchar(255);index:kb_u_oidc_session_sub_IDX"`
	IdpSid           *string    `gorm:"column:idp_sid;type:varchar(255)"`
	CreatedAt        time.Time  `gorm:"column:created_at;not null;autoCreateTime"`
	LastRefreshAt    *time.Time `gorm:"column:last_refresh_at"`
	RefreshLockUntil *time.Time `gorm:"column:refresh_lock_until"`
}

func (TableOidcSession) TableName() string { return "kb_u_oidc_session" }

// TableInstanceRuntime 对应 kb_instance_runtime（多实例心跳单槽位）。
type TableInstanceRuntime struct {
	ID          string    `gorm:"column:id;primaryKey;type:varchar(36)"`
	OwnerID     string    `gorm:"column:owner_id;type:varchar(64);not null"`
	OwnerHost   string    `gorm:"column:owner_host;type:varchar(256);not null"`
	StartedAt   time.Time `gorm:"column:started_at;not null"`
	HeartbeatAt time.Time `gorm:"column:heartbeat_at;not null"`
	CreateTime  time.Time `gorm:"column:create_time;not null;autoCreateTime"`
	UpdateTime  time.Time `gorm:"column:update_time;not null;autoUpdateTime"`
	ResourceVer int64     `gorm:"column:resource_version;default:0"`
}

func (TableInstanceRuntime) TableName() string { return "kb_instance_runtime" }

// TableBackupRecord 对应 kb_backup_record。
type TableBackupRecord struct {
	ID               string    `gorm:"column:id;primaryKey;type:varchar(36)"`
	ExportTime       time.Time `gorm:"column:export_time;not null;index:kb_backup_record_export_time_IDX"`
	UserID           *string   `gorm:"column:user_id;type:varchar(36)"`
	UserName         *string   `gorm:"column:user_name;type:varchar(120)"`
	Sections         *string   `gorm:"column:sections;type:varchar(1000)"`
	IncludeSensitive bool      `gorm:"column:include_sensitive;default:false"`
	CreateTime       time.Time `gorm:"column:create_time;not null;autoCreateTime"`
	UpdateTime       time.Time `gorm:"column:update_time;not null;autoUpdateTime"`
	ResourceVer      int64     `gorm:"column:resource_version;default:0"`
}

func (TableBackupRecord) TableName() string { return "kb_backup_record" }

// TableUserKeySecret 对应 kb_u_key_secret（用户 API Key）。
type TableUserKeySecret struct {
	ID          string     `gorm:"column:id;primaryKey;type:varchar(36)"`
	KBUserID    string     `gorm:"column:kb_user_id;type:varchar(36);not null"`
	UserSource  string     `gorm:"column:user_source;type:varchar(36);not null"`
	Secret      string     `gorm:"column:secret;type:varchar(255);not null"`
	Description *string    `gorm:"column:description;type:varchar(255)"`
	Status      string     `gorm:"column:status;type:varchar(30);not null"`
	ExpiryDate  *time.Time `gorm:"column:expiry_date;type:date"`
	CreateTime  time.Time  `gorm:"column:create_time;not null;autoCreateTime"`
	UpdateTime  time.Time  `gorm:"column:update_time;not null;autoUpdateTime"`
	ResourceVer int64      `gorm:"column:resource_version;default:0"`
}

func (TableUserKeySecret) TableName() string { return "kb_u_key_secret" }

// TableLicense 对应 kb_license。
type TableLicense struct {
	ID          string     `gorm:"column:id;primaryKey;type:varchar(36)"`
	Name        string     `gorm:"column:name;type:varchar(128);not null"`
	Content     string     `gorm:"column:content;type:text;not null"`
	SignData    *string    `gorm:"column:sign_data;type:text"`
	ValidUntil  *time.Time `gorm:"column:valid_until"`
	CreateTime  time.Time  `gorm:"column:create_time;not null;autoCreateTime"`
	UpdateTime  time.Time  `gorm:"column:update_time;not null;autoUpdateTime"`
	ResourceVer int64      `gorm:"column:resource_version;default:0"`
}

func (TableLicense) TableName() string { return "kb_license" }

// TableHelmChartRepo 对应 kb_helm_chart_repo。
type TableHelmChartRepo struct {
	ID                    string     `gorm:"column:id;primaryKey;type:varchar(36)"`
	Name                  string     `gorm:"column:name;type:varchar(128);not null;uniqueIndex"`
	URL                   string     `gorm:"column:url;type:varchar(512);not null"`
	Username              *string    `gorm:"column:username;type:varchar(128)"`
	Password              *string    `gorm:"column:password;type:varchar(255)"`
	InsecureSkipTLSVerify bool       `gorm:"column:insecure_skip_tls_verify;default:false"`
	PassCredentialsAll    bool       `gorm:"column:pass_credentials_all;default:false"`
	Status                string     `gorm:"column:status;type:varchar(30);not null"`
	LastUpdateTime        *time.Time `gorm:"column:last_update_time"`
	LastError             *string    `gorm:"column:last_error;type:text"`
	ChartCount            int        `gorm:"column:chart_count;default:0"`
	CreateTime            time.Time  `gorm:"column:create_time;not null;autoCreateTime"`
	ResourceVer           int64      `gorm:"column:resource_version;default:0"`
}

func (TableHelmChartRepo) TableName() string { return "kb_helm_chart_repo" }

// TableJwtBlacklist 对应 kb_jwt_blacklist。
type TableJwtBlacklist struct {
	JTI       string    `gorm:"column:jti;primaryKey;type:varchar(64)"`
	UserID    string    `gorm:"column:user_id;type:varchar(36);not null"`
	ExpiresAt time.Time `gorm:"column:expires_at;not null;index"`
	CreatedAt time.Time `gorm:"column:created_at;not null;autoCreateTime"`
}

func (TableJwtBlacklist) TableName() string { return "kb_jwt_blacklist" }

// AllTables 返回全部实体的表名清单（供 DDL/自检使用）。
func AllTables() []string {
	return []string{
		TableSystemConfig{}.TableName(),
		TableUser{}.TableName(),
		TableGroup{}.TableName(),
		TableUserGroup{}.TableName(),
		TableRole{}.TableName(),
		TableGroupRole{}.TableName(),
		TableCluster{}.TableName(),
		TableClusterSyncTask{}.TableName(),
		TableClusterSyncTaskLog{}.TableName(),
		TableClusterSyncData{}.TableName(),
		TableMCPChangePlan{}.TableName(),
		TableMCPChangePlanStep{}.TableName(),
		TableOidcSession{}.TableName(),
		TableInstanceRuntime{}.TableName(),
		TableBackupRecord{}.TableName(),
		TableUserKeySecret{}.TableName(),
		TableLicense{}.TableName(),
		TableHelmChartRepo{}.TableName(),
		TableJwtBlacklist{}.TableName(),
	}
}
