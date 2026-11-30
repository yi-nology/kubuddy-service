package service

// ISSUE-046 关停顺序的 worker 停机接缝单测。
//
// 钉住的具体行为：
//   - goWorker 起的 goroutine 收到的 ctx 在 StopWorkers 时被取消
//   - StopWorkers 等在飞 worker 真正返回后才返回（有界等待，不是只发信号）
//   - StopWorkers 之后再 goWorker 一律拒绝（返回 false），避免 WaitGroup
//     「counter 归零、Wait 进行中又 Add」的未定义窗口
//   - 重复调用幂等
//   - 未挂 Cfg（结构体字面量直构）时 retentionDays 回落 30

import (
	"context"
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/config"
)

// TestGoWorkerContextCancelledByStopWorkers 钉住：StopWorkers 取消 ctx 且
// **等 worker 真退出**后才返回（退出信号先于返回可见）。
func TestGoWorkerContextCancelledByStopWorkers(t *testing.T) {
	s := &Services{}
	started := make(chan struct{})
	exited := make(chan struct{})

	if !s.goWorker(func(ctx context.Context) {
		close(started)
		<-ctx.Done()
		close(exited)
	}) {
		t.Fatal("首个 goWorker 应当启动成功")
	}
	<-started

	if err := s.StopWorkers(context.Background()); err != nil {
		t.Fatalf("StopWorkers 返回错误: %v", err)
	}

	select {
	case <-exited:
	default:
		t.Fatal("StopWorkers 返回时 worker 尚未退出（说明只发了信号、没有等待）")
	}
}

// TestGoWorkerRejectedAfterStopWorkers 钉住：关停之后不再接受新 worker，
// 保证 WaitGroup 不出现「已归零又被 Add」的竞态窗口。
func TestGoWorkerRejectedAfterStopWorkers(t *testing.T) {
	s := &Services{}
	if err := s.StopWorkers(context.Background()); err != nil {
		t.Fatalf("StopWorkers 返回错误: %v", err)
	}
	if s.goWorker(func(context.Context) {}) {
		t.Fatal("关停后 goWorker 应当拒绝启动（返回 false）")
	}
}

// TestStopWorkersIdempotentAndBounded 钉住：对「等 ctx 才退出」的 worker
// 能在预算内把它带出来（不会卡死），且重复调用幂等。
func TestStopWorkersIdempotentAndBounded(t *testing.T) {
	s := &Services{}
	s.goWorker(func(ctx context.Context) { <-ctx.Done() })

	done := make(chan error, 1)
	go func() { done <- s.StopWorkers(context.Background()) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("StopWorkers 返回错误: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("StopWorkers 超过 5s 未返回（停机路径卡死）")
	}

	if err := s.StopWorkers(context.Background()); err != nil {
		t.Fatalf("重复 StopWorkers 应当幂等，实际返回错误: %v", err)
	}
}

// TestSyncDeletedCleanupRetentionDays 钉住 retentionDays 的取值收敛：
// 未挂 Cfg / 未配置 / 非正数一律回落原版默认 30，合法值原样生效。
func TestSyncDeletedCleanupRetentionDays(t *testing.T) {
	cases := []struct {
		name string
		cfg  *config.Config
		want int
	}{
		{"未挂 Cfg（结构体字面量直构）", nil, 30},
		{"未配置（零值）", &config.Config{}, 30},
		{"非法负数", &config.Config{SyncDeletedDataTTLDays: -1}, 30},
		{"配置成 7 天", &config.Config{SyncDeletedDataTTLDays: 7}, 7},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := &Services{Cfg: c.cfg}
			if got := s.syncDeletedCleanupRetentionDays(); got != c.want {
				t.Fatalf("got %d, want %d", got, c.want)
			}
		})
	}
}
