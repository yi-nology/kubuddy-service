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

// BenchmarkLoadConfigAudit 量审计配置的每请求装载成本：审计写入路径（audit_write.go）
// 每个事件都调一次 LoadConfigAudit；对象缓存命中时应为 0 分配。
func BenchmarkLoadConfigAudit(b *testing.B) {
	d := newSysconfTestDB(b)
	s := New(d)
	if err := s.Set("ConfigAudit", "t", "t", map[string]any{"monthsToReserve": 6}); err != nil {
		b.Fatalf("Set: %v", err)
	}
	if got := s.LoadConfigAudit(); got == nil || got.MonthsToReserve != 6 {
		b.Fatalf("warmup: %+v", got)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if s.LoadConfigAudit() == nil {
			b.Fatal("nil")
		}
	}
}

// BenchmarkLoadConfigLogin 量登录配置的每请求装载成本：限流中间件（ratelimit.go）
// 每个 login/OIDC 请求都调一次 LoadConfigLogin；对象缓存命中时应为 0 分配。
func BenchmarkLoadConfigLogin(b *testing.B) {
	d := newSysconfTestDB(b)
	s := New(d)
	if err := s.Set("ConfigLogin", "t", "t", map[string]any{"sessionTimeoutInMinutes": 30}); err != nil {
		b.Fatalf("Set: %v", err)
	}
	if got := s.LoadConfigLogin(); got == nil || got.SessionTimeoutInMinutes != 30 {
		b.Fatalf("warmup: %+v", got)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if s.LoadConfigLogin() == nil {
			b.Fatal("nil")
		}
	}
}
