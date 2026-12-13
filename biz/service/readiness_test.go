package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestDependencyReadiness 钉住就绪判定的依赖口径：
//
//	DB 是硬依赖 ⇒ 不可用即不就绪；
//	Redis 只在启用 Redis 通道时才算依赖 ⇒ 未启用时不得出现 redis 项
//	（否则单机部署会永远 not_ready）。
func TestDependencyReadiness(t *testing.T) {
	t.Run("无 DB 句柄-不就绪", func(t *testing.T) {
		s := &Services{}
		checks, ok := s.dependencyReadiness(context.Background())
		if ok {
			t.Fatal("无 DB 句柄时不得判就绪")
		}
		if checks["database"] != "missing" {
			t.Fatalf("database=%q, want missing", checks["database"])
		}
		if _, has := checks["redis"]; has {
			t.Fatalf("未启用 Redis 通道时不得出现 redis 项: %v", checks)
		}
	})

	t.Run("DB 可用-就绪", func(t *testing.T) {
		d := newFixTestDB(t)
		s := &Services{DB: d}
		checks, ok := s.dependencyReadiness(context.Background())
		if !ok {
			t.Fatalf("DB 可用时应就绪，checks=%v", checks)
		}
		if checks["database"] != "ok" {
			t.Fatalf("database=%q, want ok", checks["database"])
		}
		if _, has := checks["redis"]; has {
			t.Fatalf("未启用 Redis 通道时不得出现 redis 项: %v", checks)
		}
	})
}

// TestHandleReadyz 钉住 /readyz 的对外形态：就绪 200、不可用 503、非读方法 405。
func TestHandleReadyz(t *testing.T) {
	d := newFixTestDB(t)

	t.Run("就绪-200", func(t *testing.T) {
		s := &Services{DB: d}
		rec := httptest.NewRecorder()
		s.handleReadyz(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("状态码=%d, want 200", rec.Code)
		}
		var body readinessReport
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("响应体不是 JSON: %v (%s)", err, rec.Body.String())
		}
		if body.Status != "ready" {
			t.Fatalf("status=%q, want ready", body.Status)
		}
		if body.Checks["database"] != "ok" {
			t.Fatalf("checks=%v", body.Checks)
		}
	})

	t.Run("依赖不可用-503", func(t *testing.T) {
		s := &Services{}
		rec := httptest.NewRecorder()
		s.handleReadyz(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("状态码=%d, want 503", rec.Code)
		}
		var body readinessReport
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("响应体不是 JSON: %v", err)
		}
		if body.Status != "not_ready" {
			t.Fatalf("status=%q, want not_ready", body.Status)
		}
	})

	t.Run("非读方法-405", func(t *testing.T) {
		s := &Services{DB: d}
		rec := httptest.NewRecorder()
		s.handleReadyz(rec, httptest.NewRequest(http.MethodPost, "/readyz", nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("状态码=%d, want 405", rec.Code)
		}
	})
}
