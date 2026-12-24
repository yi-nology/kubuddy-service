package service

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestKindMapCachedCoalescesConcurrentLoads 钉住 kindMapCached 的单飞语义：
// 同一 key 的在飞回源只执行一次 fn；apiserver 报错时错误共享给全部等待者，
// 而不是「N 个并发请求各自拿锁后逐个重打」（原实现的错误风暴）。
func TestKindMapCachedCoalescesConcurrentLoads(t *testing.T) {
	key := "k|singleflight-test|" + t.Name() + "|" + strconv.FormatInt(time.Now().UnixNano(), 10)

	var calls atomic.Int32
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseAll()

	fn := func() (*kindInfo, error) {
		calls.Add(1)
		started <- struct{}{}
		<-release
		return nil, errors.New("apiserver down")
	}

	const n = 16
	var wg sync.WaitGroup
	errs := make(chan error, n)

	// leader 先进入 fn 并挂起。
	wg.Go(func() {
		_, err := kindMapCached(context.Background(), key, func(context.Context) (*kindInfo, error) { return fn() })
		errs <- err
	})
	<-started

	// 其余并发调用方全部落到同一次在飞调用上。
	for range n - 1 {
		wg.Go(func() {
			_, err := kindMapCached(context.Background(), key, func(context.Context) (*kindInfo, error) { return fn() })
			errs <- err
		})
	}

	// 等等待者登记为同一次在飞调用的 waiter。
	time.Sleep(50 * time.Millisecond)
	if got := calls.Load(); got != 1 {
		releaseAll()
		t.Fatalf("在飞期间 fn 执行了 %d 次, want 1", got)
	}

	releaseAll()
	wg.Wait()
	close(errs)

	for err := range errs {
		if err == nil {
			t.Fatal("回源错误必须共享给每个等待者")
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("并发请求共执行 fn %d 次, want 1（错误不应触发逐个重打）", got)
	}
}
