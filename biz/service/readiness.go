package service

// 依赖就绪判定（探针面，19095 独立端口）。
//
// # 为什么不挂在主端口
//
// 主端口的路径集合是**对拍契约**面：/actuator/health 必须 404、/healthz 必须返回
// index.html（biz/service/routes.go 注释）⇒ 新增任何路径都会落进契约闸的
// precheck/spaKind 判定 ⇒ 探针只能落 19095（与既有 /healthz 同款安全落点）。
//
// # 为什么 liveness 静态、readiness 带依赖判定
//
// 依赖故障（DB/Redis 挂）若同时驱动 liveness ⇒ 实例被重启 ⇒ 依赖恢复前无限重启
// （重启风暴），而依赖故障并不需要重启进程来修复 ⇒ liveness 保持静态，
// readiness 才做依赖判定（不可用 ⇒ 不进流量，但进程留着）。

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// readinessTimeout 单次依赖探测的上限（与 Redis 发布命令的 3s 同量级）。
const readinessTimeout = 3 * time.Second

// readinessReport 是 /readyz 的响应体。
//
// Status 取值：ready / not_ready。Checks 逐项给出依赖状态（ok / unreachable /
// missing / error），便于运维直接看出是哪一个依赖把就绪判掉了。
type readinessReport struct {
	Status string            `json:"status"`
	Checks map[string]string `json:"checks"`
}

// dependencyReadiness 逐项探测依赖，返回 (逐项状态, 是否就绪)。
//
// DB 是硬依赖（本服务的状态全在库里）⇒ 不可用即不就绪。
// Redis **只在启用 Redis 通道时**才算依赖：未启用（caffeine / 单实例形态）时
// 它不是依赖，缺它不得把实例判成不就绪 —— 否则单机部署会永远 not_ready。
func (s *Services) dependencyReadiness(ctx context.Context) (map[string]string, bool) {
	checks := map[string]string{}
	ok := true

	dbCtx, cancel := context.WithTimeout(ctx, readinessTimeout)
	defer cancel()
	switch {
	case s.DB == nil:
		checks["database"] = "missing"
		ok = false
	default:
		sqlDB, err := s.DB.DB()
		switch {
		case err != nil:
			checks["database"] = "error"
			ok = false
		case sqlDB.PingContext(dbCtx) != nil:
			checks["database"] = "unreachable"
			ok = false
		default:
			checks["database"] = "ok"
		}
	}

	if s.redisProbe != nil {
		rCtx, rCancel := context.WithTimeout(ctx, readinessTimeout)
		defer rCancel()
		if err := s.redisProbe.Ping(rCtx).Err(); err != nil {
			checks["redis"] = "unreachable"
			ok = false
		} else {
			checks["redis"] = "ok"
		}
	}

	return checks, ok
}

// readinessStatusName 就绪判定的可读名。
func readinessStatusName(ok bool) string {
	if ok {
		return "ready"
	}
	return "not_ready"
}

// handleReadyz 是 /readyz 的处理器（19095 独立端口）。
//
// 200 = 依赖就绪可进流量；503 = 依赖不可用（不进流量，但进程留着 ——
// 依赖恢复后无需重启即自动恢复就绪）。
func (s *Services) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), readinessTimeout)
	defer cancel()
	checks, ok := s.dependencyReadiness(ctx)
	body, err := json.Marshal(readinessReport{Status: readinessStatusName(ok), Checks: checks})
	if err != nil {
		body = []byte(`{"status":"not_ready","checks":{}}`)
		ok = false
	}
	w.Header().Set("Content-Type", "application/json")
	if !ok {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	_, _ = w.Write(body)
}
