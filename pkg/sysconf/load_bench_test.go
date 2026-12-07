package sysconf

import "testing"

// BenchmarkLoadMcp 量「每请求装载一次 MCP 配置」的成本：
// 改造前 = 命中原文缓存后每请求 json.Unmarshal 整份配置；
// 改造后 = 命中对象缓存，直接返回同一指针。
func BenchmarkLoadMcp(b *testing.B) {
	d := newSysconfTestDB(b)
	s := New(d)
	if err := s.Set("ConfigMcp", "t", "t", map[string]any{"rateLimitPerUser": 42}); err != nil {
		b.Fatalf("Set: %v", err)
	}
	if got := s.LoadMcp(); got.RateLimitPerUser != 42 {
		b.Fatalf("warmup: %+v", got)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if s.LoadMcp() == nil {
			b.Fatal("nil")
		}
	}
}
