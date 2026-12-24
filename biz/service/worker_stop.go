package service

// 后台 worker 停机接缝（ISSUE-046 关停顺序）。
//
// 背景：5 个调度 worker（健康检查 / 集群同步 / 审计月表 / deleted-data 清理 /
// 计划恢复）此前都是「启动即永生」的裸 goroutine——关停时没有停机路径，
// 进程退出会把在飞轮次拦腰切断。本文件提供统一的 可停 ctx + WaitGroup 登记，
// main.go 把 StopWorkers 挂为 pre-close 钩子①，构成：
//
//	先停 worker → 释放租约（钩子②）→ 关 HTTP（closeAll 资源）
//
// 与原版的关系（取证结论，详见 docs/ISSUES.md ISSUE-046 回写）：原版两枚租约
// bean 均为 SmartLifecycle 且 phase=Integer.MAX_VALUE，Spring 关停按 phase
// 从大到小执行 ⇒ 原版实际次序是「释放租约 → 关 HTTP → destroyBeans 停
// @Scheduled worker」。Go 把 worker 停止提到租约释放之前（严格于原版）：
// 租约移交与 HTTP 关闭时本实例已无在飞轮次；且 Go 的 leader 门控在
// Release 后即为 false，原版「worker 在 HTTP 关闭期间继续跑」的窗口
// 在 Go 没有对应物。无论哪种次序，「先释放租约后关服务」都成立。

import (
	"context"
	"time"

	"github.com/oekit/concurrency/async"
	"github.com/oekit/logx"
)

// workerDrainTimeout 是 StopWorkers 等待 worker 退出的上限。
//
// pre-close 钩子跑在 close 阶段（总预算 = WithShutdownTimeout 30s），
// 留 20s 给后续的释放租约与关闭 HTTP。
const workerDrainTimeout = 10 * time.Second

// workerContext 返回 worker 停机 context（懒初始化、幂等）。
//
// 懒初始化的原因：单测常以结构体字面量直接构造 Services（不经 New），
// 零值 sync.Once 在此兜底建出 ctx，避免后续 <-ctx.Done() 调到 nil 接口。
func (s *Services) workerContext() context.Context {
	s.workerOnce.Do(func() {
		ctx, cancel := context.WithCancel(context.Background())
		s.workerCtx = ctx
		s.workerCancel = cancel
	})
	return s.workerCtx
}

// goWorker 启动一个可停止的后台 worker，返回是否真的启动。
//
// fn 收到的 ctx 在 StopWorkers 时取消；goroutine 计入 workerWG，由
// StopWorkers 有界等待。panic 隔离沿用 async.GoSafe（原各 Start*Worker
// 的裸 go func / async.GoSafe 语义不变）。
//
// 登记与「关停置位」共用 workerMu：StopWorkers 先置 workerStopping 再
// Wait，其后的 goWorker 一律拒绝（返回 false）——保证 WaitGroup 不出现
// 「counter 归零、Wait 运行中又 Add」的未定义窗口（sync.WaitGroup 纪律），
// 关停窗口内动态派生的循环（集群增量同步）也不会刚起就没人等。
func (s *Services) goWorker(fn func(ctx context.Context)) bool {
	ctx := s.workerContext()
	s.workerMu.Lock()
	if s.workerStopping {
		s.workerMu.Unlock()
		return false
	}
	s.workerWG.Add(1)
	s.workerMu.Unlock()
	async.GoSafe(func() {
		defer s.workerWG.Done()
		fn(ctx)
	})
	return true
}

// StopWorkers 取消全部 worker 的 ctx 并有界等待其退出。
//
// 作为 main.go 的 pre-close 钩子①执行（先于 leader-lease 释放、先于
// closeAll 关闭 HTTP）。到点未退出只告警、不改退出码：对齐原版
// （@Scheduled 执行器销毁不等待在飞任务），本仓的界内等待已严于原版；
// 慢轮次（如多集群健康检查一轮超过预算）不应把整个关停打成失败退出。
func (s *Services) StopWorkers(ctx context.Context) error {
	s.workerContext()
	s.workerMu.Lock()
	s.workerStopping = true
	s.workerMu.Unlock()
	s.workerCancel()

	done := make(chan struct{})
	go func() {
		s.workerWG.Wait()
		close(done)
	}()
	timer := time.NewTimer(workerDrainTimeout)
	defer timer.Stop()
	select {
	case <-done:
		logx.Info("后台 worker 已全部退出")
	case <-ctx.Done():
		logx.Warn("后台 worker 排空被关停预算中止", "err", ctx.Err())
	case <-timer.C:
		logx.Warn("后台 worker 排空超时，放弃等待", "timeout", workerDrainTimeout.String())
	}

	// 19095 独立端口收尾：worker 已停 ⇒ 不再有新事件发布；StopLogStreamServer 会
	// 断开 hijacked WS（exec / plan SSE / probe，发 1001 关闭帧后关 socket）并取消
	// 在飞日志流的上游 ctx，再短等 Shutdown（#97：此前只 Shutdown，既不取消长流
	// 也不管理 hijacked 连接，客户端仍被硬切成 1006）。
	// 预算取 worker 排空预算的一半以内，避免与后续 closeAll 抢总预算。
	shutdownCtx, cancelShutdown := context.WithTimeout(ctx, 5*time.Second)
	_ = s.StopLogStreamServer(shutdownCtx)
	cancelShutdown()

	// Redis 通道收尾：worker 已停（不再有新事件发布），此刻断开订阅不会
	// 丢在飞事件；再晚就要等 closeAll 关 HTTP，窗口反而更长。
	if s.redisClose != nil {
		closeFn := s.redisClose
		s.redisClose = nil // 幂等：重复 StopWorkers 不二次 Close
		closeFn()
	}
	return nil
}
