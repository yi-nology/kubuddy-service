package cluster

// 驱逐函数单测（ISSUE-007 缓存广播的本地半边）。
//
// 钉住的核心性质：指纹以 clusterID + "\x00" 开头 ⇒ 按前缀驱逐**不会误伤**
// ID 互为前缀的另一个集群（"abc" 与 "abcdef" 只差一个 \x00 分隔符）。

import (
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// cachedKeys 返回当前缓存的全部指纹（测试专用，不导出到生产面）。
func cachedKeys() []string {
	var keys []string
	clientCache.Range(func(k, _ any) bool {
		keys = append(keys, k.(string))
		return true
	})
	return keys
}

func buildForTest(t *testing.T, id, url string) {
	t.Helper()
	row := &db.TableCluster{
		ID:               id,
		Name:             id,
		APIServerURL:     url,
		ImportType:       ImportTypeToken,
		ImportSecretInfo: "tok",
	}
	if _, err := BuildClient(row); err != nil {
		t.Fatalf("BuildClient(%s) 失败: %v", id, err)
	}
}

func TestEvictDoesNotHitPrefixSibling(t *testing.T) {
	buildForTest(t, "abc", "https://10.9.9.1:6443")
	buildForTest(t, "abcdef", "https://10.9.9.2:6443")

	if n := Evict("abc"); n != 1 {
		t.Fatalf("Evict(abc) = %d, want 1", n)
	}

	// 关键断言：前缀兄弟 abcdef 的条目必须还在（\x00 分隔符把前缀截住了）。
	if got := Cached("abcdef"); got != 1 {
		t.Fatalf("Evict(abc) 误伤前缀兄弟集群 abcdef：剩余 %d, want 1", got)
	}
}

func TestEvictRemovesAllConfigShapesOfSameCluster(t *testing.T) {
	// 同一集群、不同配置 ⇒ 多条指纹（改配置生成新条目）；驱逐必须一次清干净。
	buildForTest(t, "multi", "https://10.8.8.1:6443")
	buildForTest(t, "multi", "https://10.8.8.2:6443")

	if got := Cached("multi"); got < 2 {
		t.Fatalf("前置失败：Cached(multi) = %d, want >= 2（同集群多配置形态）", got)
	}
	if n := Evict("multi"); n < 2 {
		t.Fatalf("Evict(multi) = %d, want >= 2", n)
	}
	if got := Cached("multi"); got != 0 {
		t.Fatalf("驱逐后仍有该集群条目: %d", got)
	}
}

func TestEvictEmptyClusterIDIsNoop(t *testing.T) {
	before := len(cachedKeys())
	if n := Evict(""); n != 0 {
		t.Fatalf("Evict(空 clusterID) = %d, want 0", n)
	}
	if len(cachedKeys()) != before {
		t.Fatal("空 clusterID 不应改动缓存")
	}
}
