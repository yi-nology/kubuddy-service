package service

// 调度 leader 租约的服务侧入口（ISSUE-007）。
//
// 原版对应物：
//
//   - cn.kuboard.config.SchedulerLeaderGate：isLeader() 抽象；
//   - cn.kuboard.config.SingleInstanceSchedulerLeader：单实例（caffeine）恒真；
//   - cn.kuboard.config.SchedulerLeaderLease：Redis 模式下的 leader 租约；
//   - cn.kuboard.config.MultiInstanceDetector：kb_instance_runtime 单槽位抢占。
//
// 本仓没有 Redis 客户端 ⇒ leader 租约落在 kb_instance_runtime 单槽位上
// （详见 pkg/leader 的包注释）。

import (
	"context"

	"github.com/oekit/logx"
)

// StartLeaderLease 抢占调度 leader 单槽位并启动心跳。
//
// 调用点：main.go 在建表/自愈之后、启动各后台 worker 之前。
func (s *Services) StartLeaderLease() {
	if s.Leader == nil {
		return
	}
	if _, err := s.Leader.Start(context.Background()); err != nil {
		// fail-open：DB 异常时按 leader 处理（对齐原版 DataAccessException 分支）
		logx.Warn("调度 leader 租约启动异常（fail-open 按 leader 处理）", "err", err)
	}
}

// instanceID 返回本实例标识（对齐原 SchedulerLeaderGate.currentInstanceId()）。
//
// 未挂租约（Leader == nil）⇒ 空串，对齐原版接口默认实现返回 null
// （cn/kuboard/config/SchedulerLeaderGate.java:6-8）。
func (s *Services) instanceID() string {
	if s.Leader == nil {
		return ""
	}
	return s.Leader.InstanceID()
}

// ReleaseLeaderLease 释放调度 leader 单槽位（优雅关闭时调用）。
//
// 把心跳写成过期值 ⇒ 另一实例可立即接管，不必等 TTL 自然过期
// （对齐原版 MultiInstanceDetector.stop → release）。
func (s *Services) ReleaseLeaderLease() error {
	if s.Leader == nil {
		return nil
	}
	if err := s.Leader.Release(); err != nil {
		return err
	}
	logx.Info("已释放调度 leader 单槽位，instanceId=" + s.Leader.InstanceID())
	return nil
}
