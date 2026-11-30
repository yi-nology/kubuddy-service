package service

import "testing"

// simpleGlobMatch 委托 pathx.MatchSimpleGlob（pkg v0.35.0，200 万例 fuzz 0 差异）
// 后的本仓等价性固化——关键反语义 case（与 pathx.MatchGlob 的区别点）必须钉死。

func TestSimpleGlobMatchKeySemantics(t *testing.T) {
	cases := []struct {
		pattern, name string
		want          bool
	}{
		{"*", "anything", true},
		{"*", "", false}, // 空串不匹配（MatchGlob 的关键反语义）
		{"kube-*", "kube-system", true},
		{"kube-*", "other", false},
		{"exact", "exact", true},
		{"exact", "exact2", false},
		{"a*b*c", "axb*c", true},  // 第二颗星起按字面量
		{"a*b*c", "axbyc", false}, // MatchGlob 会 true，反语义点
		{"a?c", "abc", false},     // ? 非通配（MatchGlob 会 true，反语义点）
	}
	for _, c := range cases {
		if got := simpleGlobMatch(c.pattern, c.name); got != c.want {
			t.Fatalf("simpleGlobMatch(%q, %q) = %v, want %v", c.pattern, c.name, got, c.want)
		}
	}
}
