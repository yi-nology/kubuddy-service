package routemeta

import (
	"slices"
	"strings"
	"testing"
)

// legacyMatch 是改造前的线性扫描实现（作为等价性 oracle 保留在测试里）。
func legacyMatch(path string) (*Route, bool) {
	if r, ok := byPattern[path]; ok {
		return r, true
	}
	segs := legacySplit(path)
	var best *Route
	var bestSegs []string
	for _, r := range byPattern {
		pat := r.patSegs
		if !legacyMatchSegs(pat, segs) {
			continue
		}
		if best == nil || legacyMoreSpecific(pat, bestSegs) {
			best, bestSegs = r, pat
		}
	}
	if best == nil {
		return nil, false
	}
	return best, true
}

func legacySplit(p string) []string {
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

func legacyMatchSegs(pattern, path []string) bool {
	if len(pattern) > 0 && pattern[len(pattern)-1] == "**" {
		if len(path) < len(pattern)-1 {
			return false
		}
		return legacyMatchSegs(pattern[:len(pattern)-1], path[:len(pattern)-1])
	}
	if len(pattern) != len(path) {
		return false
	}
	for i := range pattern {
		if strings.HasPrefix(pattern[i], "{") && strings.HasSuffix(pattern[i], "}") {
			continue
		}
		if pattern[i] != path[i] {
			return false
		}
	}
	return true
}

func legacyMoreSpecific(a, b []string) bool {
	n := min(len(b), len(a))
	for i := range n {
		if a[i] == b[i] {
			continue
		}
		ra, rb := legacySegRank(a[i]), legacySegRank(b[i])
		if ra != rb {
			return ra > rb
		}
		return a[i] < b[i]
	}
	return len(a) > len(b)
}

func legacySegRank(s string) int {
	if s == "**" {
		return 0
	}
	if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
		return 1
	}
	return 2
}

func populatePattern(pattern string) string {
	segs := strings.Split(strings.Trim(pattern, "/"), "/")
	out := make([]string, 0, len(segs))
	for _, seg := range segs {
		switch {
		case seg == "**":
			// 让 ** 至少匹配一段；另测零段情形（去掉该段）。
			out = append(out, "extra1", "extra2")
		case strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}"):
			out = append(out, "val")
		default:
			out = append(out, seg)
		}
	}
	return "/" + strings.Join(out, "/")
}

func TestMatchMatchesLegacyLinearScan(t *testing.T) {
	paths := []string{
		"/", "/api", "/api/", "/k8s", "/k8s/", "/k8s/x", "/k8s/x/api/v1/pods",
		"/k8s-api/c1", "/k8s-api/c1/", "/k8s-api/c1/api/v1/pods",
		"/auth", "/auth/", "/auth/login", "/auth/a/b/c",
		"/k8s-proxy/c/api/v1/namespaces/ns/pods/p/proxy/80",
		"/k8s-proxy/c/api/v1/namespaces/ns/svc/s:80:http/proxy/foo",
		"/api/auth.kuboard.cn/v4/users/u-123",
		"/api/auth.kuboard.cn/v4/users/u-123/reset-password",
		"/api/auth.kuboard.cn/v4/users/u-123/reset-password/extra",
		"/api/auth.kuboard.cn/v4/users/",
		"/api/auth.kuboard.cn/v4//users//u-123",
		"/api/auth.kuboard.cn/v4/users/u-123/",
		"/api/cluster.kuboard.cn/v4/cluster-cache/cluster/c1",
		"/api/cluster.kuboard.cn/v4/cluster/abc/whatever",
		"/api/does.not.exist/v4/foo",
		"/unknown/a/b",
		"/mcp", "/mcp/sub", "/mcp-subscriptions/sub-1", "/mcp-subscriptions/a/b",
	}
	for p := range byPattern {
		base := populatePattern(p)
		paths = append(paths, p, base, base+"/", base+"/extra", "/"+strings.Trim(base, "/")+"//x")
		// 零段 ** 变体（最后一个 ** 去掉）
		if trimmed, ok := strings.CutSuffix(p, "/**"); ok {
			paths = append(paths, trimmed, populatePattern(trimmed))
		}
	}
	for _, path := range paths {
		got, okGot := Match(path)
		want, okWant := legacyMatch(path)
		if okGot != okWant || got != want {
			t.Fatalf("Match(%q) = (%v,%v), legacy = (%v,%v)", path, got, okGot, want, okWant)
		}
	}
}

func TestMatchSpecificityOrderPreserved(t *testing.T) {
	// /k8s-proxy/c/api/v1/namespaces/ns/pods/p/proxy/80 应优先命中更具体的模式。
	got, ok := Match("/k8s-proxy/c/api/v1/namespaces/ns/pods/p/proxy/80")
	if !ok || got == nil {
		t.Fatalf("未命中 k8s-proxy 路由")
	}
	legacy, ok2 := legacyMatch("/k8s-proxy/c/api/v1/namespaces/ns/pods/p/proxy/80")
	if !ok2 || got != legacy {
		t.Fatalf("具体路由选择不一致: got=%v legacy=%v", got, legacy)
	}
	if !slices.Contains(got.Methods, "GET") {
		t.Fatalf("k8s-proxy GET 方法缺失: %v", got.Methods)
	}
}

func BenchmarkMatchDynamicPath(b *testing.B) {
	const path = "/api/auth.kuboard.cn/v4/users/u-123"
	b.Run("legacy-linear", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			if _, ok := legacyMatch(path); !ok {
				b.Fatal("miss")
			}
		}
	})
	b.Run("trie", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			if _, ok := Match(path); !ok {
				b.Fatal("miss")
			}
		}
	})
}
