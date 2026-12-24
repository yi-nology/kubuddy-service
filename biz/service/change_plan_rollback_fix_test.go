package service

// 回滚步骤错误文案局部化回归（#120）：并发回滚不得互相串写错误原因。

import (
	"fmt"
	"sync"
	"testing"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// TestPlanRollbackStepErrorIsLocalized 钉住 #120：
// 错误文案是 planRollbackStep 的返回值，不再是包级共享变量。
// 并发调用时每个 goroutine 只能拿到自己 step 的失败原因（-race 下亦应无竞争）。
func TestPlanRollbackStepErrorIsLocalized(t *testing.T) {
	const n = 32
	var wg sync.WaitGroup
	msgs := make([]string, n)
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			st := &db.TableMCPChangePlanStep{ID: fmt.Sprintf("s-%d", i)}
			ok, rejected, msg := planRollbackStep(st, `{"metadata":{}}`)
			if ok || rejected {
				msgs[i] = fmt.Sprintf("unexpected ok=%v rejected=%v", ok, rejected)
				return
			}
			msgs[i] = msg
		}(i)
	}
	wg.Wait()
	for i, msg := range msgs {
		want := fmt.Sprintf("step s-%d has no clusterId", i)
		if msg != want {
			t.Errorf("goroutine %d errMsg = %q, want %q", i, msg, want)
		}
	}
}

// TestPlanRollbackStepRejectsUnparsableBeforeObj 钉住错误文案仍走返回值。
func TestPlanRollbackStepRejectsUnparsableBeforeObj(t *testing.T) {
	st := &db.TableMCPChangePlanStep{ID: "step-bad"}
	ok, rejected, msg := planRollbackStep(st, "{not-json")
	if ok || rejected {
		t.Fatalf("ok=%v rejected=%v, want false/false", ok, rejected)
	}
	if msg == "" {
		t.Fatal("解析失败应返回非空错误文案")
	}
}
