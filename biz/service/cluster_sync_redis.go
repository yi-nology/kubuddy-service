package service

import (
	"context"
	"fmt"

	"github.com/oekit/logx"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// Redis 的发布频道跨逻辑库共享，频道内只传任务 ID。接收方按自己的库重新确认目标。
func (s *Services) temporarySyncChannel() string {
	return fmt.Sprintf("kubuddy:%d:cluster:temporary-sync", s.redisProbe.Options().DB)
}

// 写请求可落到任意副本，轮询资源的即时刷新由当前调度实例处理。
// 转发失败时仍有周期同步补齐，不能让收到请求的副本越过租约直接写缓存。
func (s *Services) forwardTemporarySync(ctx context.Context, id string) {
	if s.redisProbe == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, redisCmdTimeout)
	defer cancel()
	if err := s.redisProbe.Publish(ctx, s.temporarySyncChannel(), id).Err(); err != nil {
		logx.Warn("通知调度实例刷新资源缓存失败", "task", id, "err", err)
	}
}

func (s *Services) listenTemporarySync(ctx context.Context) {
	sub := s.redisProbe.Subscribe(ctx, s.temporarySyncChannel())
	defer func() { _ = sub.Close() }()
	ch := sub.Channel()
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			if !s.isLeader() || msg.Payload == "" {
				continue
			}
			var task db.TableClusterSyncTask
			if err := s.DB.WithContext(ctx).Where("id = ?", msg.Payload).First(&task).Error; err != nil {
				logx.Debug("跳过无效的临时同步任务", "err", err)
				continue
			}
			cr := s.cachedResourceConfig(task.K8sAPIGroup, task.K8sResourceName)
			if cr != nil && cr.SyncType == "polling" {
				s.goWorker(func(context.Context) { s.incrementalSyncOnce(task.ClusterID, task.ID, cr) })
			}
		}
	}
}
