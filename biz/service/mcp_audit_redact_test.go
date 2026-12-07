package service

// MCP 审计脱敏的钉测（移植原版 AuditRedactionFilter）。
//
// 断言口径：**具体字段**被替换成 ***REDACTED***，以及原版刻意放行的字段
// （labels / annotations / metadata.name / 容器 name）不被误脱敏。

import (
	"encoding/json"
	"strings"
	"testing"
)

func redacted(t *testing.T, in string) map[string]any {
	t.Helper()
	out := mcpAuditRedactJSON(in)
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatalf("脱敏结果不是合法 JSON: %v (%s)", err, out)
	}
	return m
}

func TestAuditRedactSensitiveNames(t *testing.T) {
	m := redacted(t, `{
		"password": "p@ss",
		"token": "abc",
		"apiKey": "k1",
		"api-key": "k2",
		"secret": "s",
		"Authorization": "Bearer x",
		"privateKey": "-----BEGIN",
		"stringData": {"foo": "bar"},
		"kwargs": "not-sensitive"
	}`)

	for _, k := range []string{"password", "token", "apiKey", "api-key", "secret", "Authorization", "privateKey"} {
		if m[k] != auditRedacted {
			t.Errorf("%s 未被脱敏: %v", k, m[k])
		}
	}
	// stringData 是容器，本身不替换（原版同款），但它的**每个标量**都必须被脱敏
	// ——这是我们对上游的一处有意偏离（上游会把明文 Secret 漏进审计表）。
	if sd := m["stringData"].(map[string]any); sd["foo"] != auditRedacted {
		t.Errorf("stringData 的子字段应脱敏，实到 %v", sd["foo"])
	}
	if m["kwargs"] != "not-sensitive" {
		t.Errorf("非敏感键被误脱敏: %v", m["kwargs"])
	}
}

func TestAuditRedactTrustedFieldsKept(t *testing.T) {
	m := redacted(t, `{
		"apiVersion": "apps/v1",
		"kind": "Deployment",
		"metadata": {"name": "web", "namespace": "prod", "labels": {"app": "web"}},
		"spec": {
			"template": {
				"metadata": {"name": "web-pod"},
				"spec": {
					"serviceAccountName": "default",
					"containers": [{"name": "web", "image": "nginx", "env": [{"name": "SECRET_NAME", "value": "v"}]}]
				}
			}
		}
	}`)

	metadata := m["metadata"].(map[string]any)
	if metadata["name"] != "web" {
		t.Errorf("metadata.name 应放行，实到 %v", metadata["name"])
	}
	if metadata["namespace"] != "prod" {
		t.Errorf("namespace 应放行，实到 %v", metadata["namespace"])
	}
	if metadata["labels"].(map[string]any)["app"] != "web" {
		t.Error("labels 应放行")
	}

	spec := m["spec"].(map[string]any)["template"].(map[string]any)
	if spec["metadata"].(map[string]any)["name"] != "web-pod" {
		t.Error("spec.template.metadata.name 应放行")
	}
	podSpec := spec["spec"].(map[string]any)
	// 原版规则：serviceAccountName 在 spec 路径下**要脱敏**（语义上它不是凭据，
	// 但原版如此，照抄以保持审计面一致）。
	if podSpec["serviceAccountName"] != auditRedacted {
		t.Errorf("serviceAccountName 在 spec 下应脱敏，实到 %v", podSpec["serviceAccountName"])
	}
	container := podSpec["containers"].([]any)[0].(map[string]any)
	if container["name"] != "web" {
		t.Errorf("容器 name 应放行，实到 %v", container["name"])
	}
	env := container["env"].([]any)[0].(map[string]any)
	if env["value"] != auditRedacted {
		t.Errorf(".env. 下的 value 应脱敏，实到 %v", env["value"])
	}
	// 原版的三元式让「在 containers 下」优先于「在 .env. 下」⇒ 这里放行，照抄。
	if env["name"] != "SECRET_NAME" {
		t.Errorf("容器内 .env. 的 name 原版放行，实到 %v", env["name"])
	}
}

func TestAuditRedactNestedSecretRefAndImagePullSecrets(t *testing.T) {
	m := redacted(t, `{
		"spec": {
			"imagePullSecrets": [{"name": "regcred"}],
			"volumes": [{"secret": {"secretName": "tls"}}]
		}
	}`)
	spec := m["spec"].(map[string]any)
	ip := spec["imagePullSecrets"].([]any)[0].(map[string]any)
	if ip["name"] != auditRedacted {
		t.Errorf(".imagePullSecrets. 下的 name 应脱敏，实到 %v", ip["name"])
	}
}

func TestAuditRedactNonJSONPassthrough(t *testing.T) {
	in := "not json at all: password=hunter2"
	if got := mcpAuditRedactJSON(in); got != in {
		t.Errorf("非 JSON 应原样返回，实到 %q", got)
	}
	if got := mcpAuditRedactJSON(""); got != "" {
		t.Errorf("空串应原样返回，实到 %q", got)
	}
	// 脱敏后不得残留明文
	if out := mcpAuditRedactJSON(`{"secret":"hunter2"}`); strings.Contains(out, "hunter2") {
		t.Errorf("脱敏后仍残留明文: %s", out)
	}
}
