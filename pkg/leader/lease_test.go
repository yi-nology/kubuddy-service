package leader

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestNewInstanceIDShape(t *testing.T) {
	id := NewInstanceID(9090)
	parts := strings.Split(id, ":")
	if len(parts) != 3 {
		t.Fatalf("instanceId 形态不对（期望 host:port:suffix）: %s", id)
	}
	if parts[1] != "9090" {
		t.Fatalf("端口不对: %s", id)
	}
	if parts[0] == "" || parts[2] == "" {
		t.Fatalf("主机名或随机后缀为空: %s", id)
	}
	if NewInstanceID(9090) == id {
		t.Fatal("两次生成的 instanceId 应不同")
	}
	// 必须落在 kb_instance_runtime.owner_id 的列宽内（varchar(64)）
	if len(id) > 64 {
		t.Fatalf("instanceId 超长（%d > 64），会写库失败: %s", len(id), id)
	}
}

// TestBuildInstanceIDLongHostname 固化「长主机名也要能落库」。
func TestBuildInstanceIDLongHostname(t *testing.T) {
	long := strings.Repeat("very-long-hostname", 10)
	id := buildInstanceID(long, 19090, "abcdef0123456789")
	if len(id) > 64 {
		t.Fatalf("截断后仍超长（%d > 64）: %s", len(id), id)
	}
	if !strings.HasSuffix(id, ":19090:abcdef0123456789") {
		t.Fatalf("端口或后缀被破坏: %s", id)
	}
	if !strings.HasPrefix(id, "very-long-hostname") {
		t.Fatalf("主机名前缀不对: %s", id)
	}
}

// TestBuildInstanceIDUnicodeHostname 保证多字节主机名不被截成乱码。
func TestBuildInstanceIDUnicodeHostname(t *testing.T) {
	id := buildInstanceID(strings.Repeat("主机", 40), 9090, "abcdef0123456789")
	if len(id) > 64 {
		t.Fatalf("截断后仍超长（%d > 64）: %s", len(id), id)
	}
	if !utf8.ValidString(id) {
		t.Fatalf("截断后不是合法 UTF-8: %q", id)
	}
}

func TestNewOwnerHostShape(t *testing.T) {
	host := NewOwnerHost(9090)
	if !strings.HasSuffix(host, ":9090") {
		t.Fatalf("ownerHost 形态不对: %s", host)
	}
}

func TestHostNameNotEmpty(t *testing.T) {
	if HostName() == "" {
		t.Fatal("主机名不应为空")
	}
}
