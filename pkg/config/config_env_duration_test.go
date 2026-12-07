package config

import (
	"testing"
	"time"
)

// TestEnvOverridesDurations 钉住两个时长型配置项可经环境变量调参。
//
// 背景（2026-12-07 审计）：同结构体里 DBMaxOpen/DBMaxIdle/DBPassword 都有 env tag，
// 唯独 RequestIdle / DBMaxLife 没有 ⇒ 容器化部署想缩短连接寿命（云 LB / PGBouncer
// 后面）或调长长连接空闲超时，只能改 conf/config.yaml 或重新编译，与其余 DB 参数
// 的运维口径不一致。默认值不变 ⇒ 不设 env 时行为与此前完全一致。
func TestEnvOverridesDurations(t *testing.T) {
	t.Setenv("KUBOARD_REQUEST_IDLE", "90s")
	t.Setenv("DB_MAX_LIFETIME", "15m")

	c, err := Load("")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if c.RequestIdle != 90*time.Second {
		t.Errorf("RequestIdle = %v, 期望 90s", c.RequestIdle)
	}
	if c.DBMaxLife != 15*time.Minute {
		t.Errorf("DBMaxLife = %v, 期望 15m", c.DBMaxLife)
	}
}

// TestDurationsDefaultUnchanged 钉住不设 env 时默认值不变（30m / 1h），
// 避免「加了 env tag 顺手改了默认值」这种无声行为漂移。
func TestDurationsDefaultUnchanged(t *testing.T) {
	c, err := Load("")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if c.RequestIdle != 30*time.Minute {
		t.Errorf("RequestIdle 默认值 = %v, 期望 30m", c.RequestIdle)
	}
	if c.DBMaxLife != time.Hour {
		t.Errorf("DBMaxLife 默认值 = %v, 期望 1h", c.DBMaxLife)
	}
}

// TestInvalidDurationEnvFallsBack 钉住非法 env 值不阻断启动
// （Load 走 WithLenientEnv：对齐 Spring ${ENV:default} 的宽松回退）。
func TestInvalidDurationEnvFallsBack(t *testing.T) {
	t.Setenv("KUBOARD_REQUEST_IDLE", "not-a-duration")
	c, err := Load("")
	if err != nil {
		t.Fatalf("非法 env 不应让 Load 失败: %v", err)
	}
	if c.RequestIdle != 30*time.Minute {
		t.Errorf("非法 env 应回退默认 30m, 实际 %v", c.RequestIdle)
	}
}
