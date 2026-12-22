package leader

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oekit/gormx/sqlitedrv"
	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

func TestLeaseRetriesWithoutPromotingOnError(t *testing.T) {
	database, err := sqlitedrv.Open(fmt.Sprintf("file:lease-%d?mode=memory&cache=shared", time.Now().UnixNano()))
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sqlDB.Close() }()
	if err = database.AutoMigrate(&db.TableInstanceRuntime{}); err != nil {
		t.Fatal(err)
	}
	var fail atomic.Bool
	fail.Store(true)
	transient := errors.New("temporary database outage")
	if err = database.Callback().Create().Before("gorm:create").Register("test:lease", func(tx *gorm.DB) {
		if fail.Load() {
			_ = tx.AddError(transient)
		}
	}); err != nil {
		t.Fatal(err)
	}
	a, b := New(database, "a", "a"), New(database, "b", "b")
	a.heartbeatInterval = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if held, err := a.Start(ctx); held || !errors.Is(err, transient) || a.IsLeader() {
		t.Fatalf("first failure: held=%v err=%v", held, err)
	}
	fail.Store(false)
	deadline := time.Now().Add(3 * time.Second)
	for !a.IsLeader() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !a.IsLeader() {
		t.Fatal("heartbeat did not reacquire after recovery")
	}
	if held, err := b.TryAcquire(); err != nil || held {
		t.Fatalf("secondary: held=%v err=%v", held, err)
	}
	fail.Store(true)
	if held, err := b.TryAcquire(); !errors.Is(err, transient) || held {
		t.Fatalf("follower promotion: held=%v err=%v", held, err)
	}
	a.mu.Lock()
	a.validUntil = time.Now().Add(-time.Second)
	a.mu.Unlock()
	if held, err := a.TryAcquire(); held || !errors.Is(err, transient) || a.IsLeader() {
		t.Fatalf("extended expired lease: held=%v err=%v", held, err)
	}
	if err := a.Release(); err != nil {
		t.Fatal(err)
	}
	fail.Store(false)
	if held, err := b.TryAcquire(); err != nil || !held {
		t.Fatalf("takeover failed: held=%v err=%v", held, err)
	}
	if held, err := a.TryAcquire(); held || !errors.Is(err, context.Canceled) {
		t.Fatalf("reacquired after release: held=%v err=%v", held, err)
	}
}
