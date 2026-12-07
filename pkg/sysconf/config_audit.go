package sysconf

import (
	"context"
	"encoding/json"
	"errors"
)

// 审计策略（ConfigAudit）。
//
// 对应原实现的 cn.kuboard.systemconfig.config.ConfigAudit 及其校验逻辑
// （原 SystemConfigController.validateConfigAudit / validateAuditRules）。
//
// ⚠️ verbs 是 Java 的 HashSet<KuboardRoleSpecRuleVerbEnum>，
// 序列化后的数组顺序由 HashMap 桶序决定 ⇒ 默认值用**原样 JSON 文本**保存。

// ConfigAuditActionEnum 是审计动作。
type ConfigAuditActionEnum string

// 审计动作取值。
const (
	ConfigAuditActionBlock ConfigAuditActionEnum = "block"
	ConfigAuditActionPass  ConfigAuditActionEnum = "pass"
)

// ConfigAuditRuleKubuddy 是 scopeType=kuboard 作用域的审计规则。
type ConfigAuditRuleKubuddy struct {
	Action    ConfigAuditActionEnum `json:"action"`
	Verbs     []string              `json:"verbs"`
	APIGroup  string                `json:"apiGroup"`
	Resources []string              `json:"resources"`
}

// ConfigAuditRuleCluster 是集群作用域的审计规则。
type ConfigAuditRuleCluster struct {
	Action   ConfigAuditActionEnum `json:"action"`
	Verbs    []string              `json:"verbs"`
	APIGroup string                `json:"apiGroup"`
	Clusters []string              `json:"clusters"`
}

// ConfigAuditRuleNamespace 是名称空间作用域的审计规则。
type ConfigAuditRuleNamespace struct {
	Action     ConfigAuditActionEnum `json:"action"`
	Verbs      []string              `json:"verbs"`
	APIGroup   string                `json:"apiGroup"`
	Resources  []string              `json:"resources"`
	Cluster    string                `json:"cluster"`
	Namespaces []string              `json:"namespaces"`
}

// ConfigAudit 是审计策略配置。
type ConfigAudit struct {
	EnableDatabaseLogger bool                       `json:"enableDatabaseLogger"`
	EnableFileLogger     bool                       `json:"enableFileLogger"`
	MonthsToReserve      int                        `json:"monthsToReserve"`
	MaxReqBodyLength     int                        `json:"maxReqBodyLength"`
	MaxRespBodyLength    int                        `json:"maxRespBodyLength"`
	KubuddyRules         []ConfigAuditRuleKubuddy   `json:"kuboardRules"`
	ClusterRules         []ConfigAuditRuleCluster   `json:"clusterRules"`
	NamespaceRules       []ConfigAuditRuleNamespace `json:"namespaceRules"`
}

// defaultConfigAudit 是 ConfigAudit 的默认值（原样 JSON 文本）。
const defaultConfigAudit = `{"namespaceRules":[{"action":"pass","verbs":["get","update","create","list"],"apiGroup":"api","resources":["pods/exec"],"cluster":"*"},{"action":"block","verbs":["get","list"],"apiGroup":"*","cluster":"*"}],"clusterRules":[{"action":"block","verbs":["get","list"],"apiGroup":"*","clusters":["*"]}],"kuboardRules":[{"action":"pass","verbs":["delete","create","update"],"apiGroup":"mcp.kuboard.cn","resources":["*"]},{"action":"block","verbs":["get","list"],"apiGroup":"mcp.kuboard.cn","resources":["*"]},{"action":"pass","verbs":["create","get","list","delete","update"],"apiGroup":"config.kuboard.cn","resources":["backup"]},{"action":"block","verbs":["get","list"],"apiGroup":"*"},{"action":"block","verbs":["create"],"apiGroup":"login.kuboard.cn","resources":["login-refresh-token"]},{"action":"pass","verbs":["create","delete"],"apiGroup":"login.kuboard.cn","resources":["mfa-enroll"]},{"action":"block","verbs":["create"],"apiGroup":"login.kuboard.cn","resources":["mfa-verify"]},{"action":"pass","verbs":["create"],"apiGroup":"auth.kuboard.cn","resources":["users"]}],"enableDatabaseLogger":true,"enableFileLogger":false,"monthsToReserve":6,"maxReqBodyLength":4096,"maxRespBodyLength":4096}`

// AuditValidationError 是审计策略校验失败（对应原 KuboardException(BAD_REQUEST, …)）。
type AuditValidationError struct {
	Message string
}

func (e *AuditValidationError) Error() string { return e.Message }

// ValidateConfigAudit 校验审计策略配置。
//
// 对应原 SystemConfigController.validateConfigAudit + validateAuditRules。
// data 必须是 JSON 对象；校验失败返回 *AuditValidationError（消息逐字对齐原版）。
func ValidateConfigAudit(data any) error {
	configData, ok := data.(map[string]any)
	if !ok {
		return &AuditValidationError{Message: "审计策略 data 不能为空"}
	}

	maxReqBodyLength, err := auditIntField(configData, "maxReqBodyLength")
	if err != nil {
		return &AuditValidationError{Message: "maxReqBodyLength 必须在 0 - 65535 之间"}
	}
	if maxReqBodyLength != nil && (*maxReqBodyLength < 0 || *maxReqBodyLength > 65535) {
		return &AuditValidationError{Message: "maxReqBodyLength 必须在 0 - 65535 之间"}
	}

	maxRespBodyLength, err := auditIntField(configData, "maxRespBodyLength")
	if err != nil {
		return &AuditValidationError{Message: "maxRespBodyLength 必须在 0 - 65535 之间"}
	}
	if maxRespBodyLength != nil && (*maxRespBodyLength < 0 || *maxRespBodyLength > 65535) {
		return &AuditValidationError{Message: "maxRespBodyLength 必须在 0 - 65535 之间"}
	}

	monthsToReserve, err := auditIntField(configData, "monthsToReserve")
	if err == nil && monthsToReserve != nil && *monthsToReserve < 0 {
		return &AuditValidationError{Message: "monthsToReserve 不能小于 0"}
	}

	if err := validateAuditRules(configData["kuboardRules"], "kuboard"); err != nil {
		return err
	}
	if err := validateAuditRules(configData["clusterRules"], "cluster"); err != nil {
		return err
	}
	return validateAuditRules(configData["namespaceRules"], "namespace")
}

// validateAuditRules 校验某一类作用域的审计规则列表。
func validateAuditRules(rawRules any, scopeType string) error {
	rules, ok := rawRules.([]any)
	if !ok {
		return &AuditValidationError{Message: scopeType + " 审计规则列表不能为空"}
	}
	for _, rawRule := range rules {
		rule, ok := rawRule.(map[string]any)
		if !ok {
			return &AuditValidationError{Message: scopeType + " 审计规则格式不正确"}
		}
		apiGroup, _ := rule["apiGroup"].(string)
		if apiGroup == "" {
			return &AuditValidationError{Message: scopeType + " 审计规则 apiGroup 不能为空"}
		}
		action, _ := rule["action"].(string)
		if action != string(ConfigAuditActionBlock) && action != string(ConfigAuditActionPass) {
			return &AuditValidationError{Message: scopeType + " 审计规则 action 必须为 block 或 pass"}
		}
		verbs, ok := rule["verbs"].([]any)
		if !ok || len(verbs) == 0 {
			return &AuditValidationError{Message: scopeType + " 审计规则 verbs 不能为空"}
		}
		if apiGroup != "*" {
			resources, ok := rule["resources"].([]any)
			if !ok || len(resources) == 0 {
				return &AuditValidationError{Message: scopeType + " 审计规则 apiGroup 非 * 时 resources 不能为空"}
			}
		}
		switch scopeType {
		case "cluster":
			clusters, ok := rule["clusters"].([]any)
			if !ok || len(clusters) == 0 {
				return &AuditValidationError{Message: "集群审计规则 clusters 不能为空"}
			}
		case "namespace":
			cluster, _ := rule["cluster"].(string)
			if cluster == "" {
				return &AuditValidationError{Message: "名称空间审计规则 cluster 不能为空"}
			}
			if cluster != "*" {
				namespaces, ok := rule["namespaces"].([]any)
				if !ok || len(namespaces) == 0 {
					return &AuditValidationError{Message: "名称空间审计规则 cluster 非 * 时 namespaces 不能为空"}
				}
			}
		}
	}
	return nil
}

// errAuditFieldType 表示审计策略里的整数字段类型不符。
var errAuditFieldType = errors.New("审计策略字段类型不正确")

// auditIntField 取一个整数字段；字段缺失返回 (nil, nil)，类型不符返回错误。
func auditIntField(m map[string]any, key string) (*int, error) {
	v, ok := m[key]
	if !ok || v == nil {
		return nil, nil
	}
	switch t := v.(type) {
	case int:
		return &t, nil
	case int32:
		i := int(t)
		return &i, nil
	case int64:
		i := int(t)
		return &i, nil
	case float64:
		i := int(t)
		return &i, nil
	case json.Number:
		i, err := t.Int64()
		if err != nil {
			return nil, err
		}
		iv := int(i)
		return &iv, nil
	}
	return nil, errAuditFieldType
}

// LoadConfigAudit 读取审计配置（无配置行时回退默认值，模式同 LoadConfigLogin）。
func (s *Store) LoadConfigAudit() *ConfigAudit {
	v, err := s.auditObj.Load().load(context.Background(), "ConfigAudit")
	if err != nil || v == nil {
		return DefaultConfigAudit()
	}
	return v
}

func (s *Store) loadConfigAudit(context.Context) (*ConfigAudit, error) {
	cfg := &ConfigAudit{}
	ok, err := loadSystemConfig(s, "ConfigAudit", cfg, auditPreseed, nil)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	return cfg, nil
}

// auditPreseed 用原样 JSON 文本填复合默认值：规则集是 Java HashSet，序列化顺序
// 由 HashMap 桶序决定 ⇒ 只能用原文，不能用 Go 字面量重建（与 defaultConfigAudit
// 的注释同一口径）。
func auditPreseed(c *ConfigAudit) {
	_ = json.Unmarshal([]byte(defaultConfigAudit), c)
}

// DefaultConfigAudit 返回默认审计配置（对齐原 defaultConfigAudit JSON）。
func DefaultConfigAudit() *ConfigAudit {
	return mustDecodeDefaults(&ConfigAudit{}, auditPreseed, nil)
}
