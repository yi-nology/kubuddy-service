package service

// MCP 审计报文脱敏 —— 移植原版 cn.kuboard.mcp.audit.AuditRedactionFilter
// （v4.3.7.1）。原版在 McpAuditAppender 里对 instance / rawArgs / result 三处
// 调 redact(...) 后才落库；本仓此前把 args/result 原文直接 zlib 进
// kb_audit_event_*，集群 Secret / 凭据会以明文落审计表。
//
// 语义逐条对齐（含它的怪处，都是有意的）：
//   · 只替换**标量**值；Map / List 不替换（原版同款）。
//   · data.* 下只按「敏感键名」判（Secret 的 base64 键名不敏感 ⇒ 不脱敏，原版如此）。
//   · stringData 恒脱敏。
//   · 键名 name：metadata.name / spec.template.metadata.name 放行；
//     容器内 name 放行；.env. 下的 name 脱敏。
//   · serviceAccountName / serviceAccount 走「在 spec 下才脱敏」分支。
//   · 非 JSON 原样返回（原版解析失败即跳过脱敏）。

import (
	"encoding/json"
	"regexp"
	"strings"
)

// auditRedacted 与原版 AuditRedactionFilter.REDACTED 逐字一致。
const auditRedacted = "***REDACTED***"

// auditSensitiveFieldPattern 对应原版 SENSITIVE_FIELD_PATTERN（CASE_INSENSITIVE）。
var auditSensitiveFieldPattern = regexp.MustCompile(`(?i)^(password|passwd|token|apikey|api.?key|secret|secrets?|key|keys|secretkey|tokenvalue|access.?key|access.?secret|credentials?|private.?key|certificate|authorization)$`)

// auditTrustedFieldNames 对应原版 TRUSTED_FIELD_NAMES。
var auditTrustedFieldNames = map[string]bool{
	"labels": true, "annotations": true, "namespace": true, "apiVersion": true,
	"kind": true, "type": true, "app": true, "tier": true, "version": true, "env": true,
}

// mcpAuditRedactJSON 对一段 JSON 报文做脱敏；非 JSON 原样返回。
func mcpAuditRedactJSON(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return raw
	}
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return raw
	}
	out, err := json.Marshal(auditRedactNode(v, ""))
	if err != nil {
		return raw
	}
	return string(out)
}

// auditRedactNode 递归脱敏（对应 AuditRedactionFilter.redactNode）。
func auditRedactNode(node any, path string) any {
	switch n := node.(type) {
	case map[string]any:
		var keys []string
		for k, v := range n {
			child := k
			if path != "" {
				child = path + "." + k
			}
			switch v.(type) {
			case map[string]any, []any:
				n[k] = auditRedactNode(v, child)
			}
			if auditShouldRedactValue(k, child) {
				switch v.(type) {
				case map[string]any, []any:
					// 原版：容器节点不替换
				default:
					keys = append(keys, k)
				}
			}
		}
		for _, k := range keys {
			n[k] = auditRedacted
		}
		return n
	case []any:
		for i := range n {
			n[i] = auditRedactNode(n[i], path+"."+itoaAuditIndex(i))
		}
		return n
	default:
		return node
	}
}

// itoaAuditIndex 只用于拼接路径，与 Java 的 String.valueOf(i) 同形。
func itoaAuditIndex(i int) string {
	if i == 0 {
		return "0"
	}
	var buf [20]byte
	pos := len(buf)
	for i > 0 {
		pos--
		buf[pos] = byte('0' + i%10)
		i /= 10
	}
	return string(buf[pos:])
}

// auditShouldRedactValue 对应 AuditRedactionFilter.shouldRedactValue。
func auditShouldRedactValue(key, fullPath string) bool {
	// ⚠️ 有意偏离上游（唯一一处）：原版只看 stringData **容器本身**要不要替换，
	// 而容器节点一律跳过 ⇒ 它里面的明文密钥（stringData 正是 K8s 放明文 Secret
	// 的地方）会整包进审计表。这里把 stringData 下的每个标量都按敏感处理。
	if strings.Contains("."+fullPath+".", ".stringData.") {
		return true
	}
	if auditTrustedFieldNames[key] {
		return false
	}
	if strings.HasPrefix(fullPath, "data.") {
		return auditSensitiveFieldPattern.MatchString(key)
	}
	if key == "name" {
		if fullPath == "metadata.name" || fullPath == "spec.template.metadata.name" {
			return false
		}
		if strings.Contains(fullPath, ".containers.") || strings.Contains(fullPath, ".initContainers.") {
			return false
		}
		return !strings.Contains(fullPath, ".env.")
	}
	if key == "stringData" {
		return true
	}
	if key == "serviceAccountName" || key == "serviceAccount" {
		return strings.Contains(fullPath, ".spec.") || strings.HasPrefix(fullPath, "spec.")
	}
	if strings.Contains(fullPath, ".imagePullSecrets.") {
		return true
	}
	if strings.Contains(fullPath, ".secretRef.") {
		return true
	}
	if key == "value" && strings.Contains(fullPath, ".env.") {
		return true
	}
	return auditSensitiveFieldPattern.MatchString(key)
}
