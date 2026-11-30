package test

import (
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/kuboard/kubuddy/pkg/config"
	"github.com/kuboard/kubuddy/pkg/db"
	"github.com/kuboard/kubuddy/pkg/leader"
)

// TestLeaderLease 验证调度 leader 租约（ISSUE-007）的单槽位语义。
//
// 覆盖：A 抢占 ⇒ B 抢不到 ⇒ A 释放 ⇒ B 立即接管 ⇒ 心跳过期后可被接管。
func TestLeaderLease(t *testing.T) {
	cases := []struct {
		name   string
		driver string
		url    string
		mode   config.SQLMode
	}{
		{"mysql", "mysql", "mysql://kuboard:Kuboard123@127.0.0.1:13306/kuboard", config.SQLModeMySQL},
		{"postgres", "postgres", "host=127.0.0.1 port=15432 user=kuboard password=Kuboard123 dbname=kuboard sslmode=disable", config.SQLModePostgre},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{
				SQLMode:    tc.mode,
				DBDriver:   tc.driver,
				DBURL:      "jdbc:" + tc.url,
				DBUser:     "kuboard",
				DBPassword: "Kuboard123",
			}
			d, err := db.New(cfg)
			if err != nil {
				t.Fatalf("连接失败: %v", err)
			}
			// 测试用**独立槽位**，绝不碰运行中服务的 "default" 槽位
			//（上一轮就因为测试清空 default 槽位，把在跑服务的 leader 抢没了）。
			const slot = "e2e-leader"
			resetLeaseSlot(t, d, slot)

			ctx := t.Context()

			a := leader.NewWithSlot(d, "inst-a", "host-a", slot)
			b := leader.NewWithSlot(d, "inst-b", "host-b", slot)

			// ① 空库：A 抢占成功 ⇒ leader
			held, err := a.Start(ctx)
			if err != nil {
				t.Fatalf("A 启动租约失败: %v", err)
			}
			if !held || !a.IsLeader() {
				t.Fatal("A 应抢到单槽位并成为 leader")
			}
			assertLeaseOwner(t, d, slot, "inst-a")

			// ② B 抢不到（TTL 内 A 持有）
			heldB, err := b.Start(ctx)
			if err != nil {
				t.Fatalf("B 启动租约失败: %v", err)
			}
			if heldB || b.IsLeader() {
				t.Fatal("B 不应抢到单槽位")
			}
			assertLeaseOwner(t, d, slot, "inst-a")

			// ③ A 释放 ⇒ B 立即接管（不等 TTL 自然过期）
			if err := a.Release(); err != nil {
				t.Fatalf("A 释放失败: %v", err)
			}
			heldB2, err := b.TryAcquire()
			if err != nil {
				t.Fatalf("B 接管失败: %v", err)
			}
			if !heldB2 || !b.IsLeader() {
				t.Fatal("B 应能接管已释放的槽位")
			}
			assertLeaseOwner(t, d, slot, "inst-b")

			// ④ 心跳过期 ⇒ 可被接管（模拟持有者进程猝死）
			if err := d.Model(&db.TableInstanceRuntime{}).
				Where("id = ?", slot).
				Update("heartbeat_at", time.Now().Add(-2*leader.HeartbeatTTL)).Error; err != nil {
				t.Fatalf("改心跳失败: %v", err)
			}
			c := leader.NewWithSlot(d, "inst-c", "host-c", slot)
			heldC, err := c.TryAcquire()
			if err != nil {
				t.Fatalf("C 接管失败: %v", err)
			}
			if !heldC || !c.IsLeader() {
				t.Fatal("心跳过期后 C 应能接管")
			}
			assertLeaseOwner(t, d, slot, "inst-c")

			// ⑤ 持有者续租 ⇒ 心跳前移
			before := leaseHeartbeat(t, d, slot)
			time.Sleep(1100 * time.Millisecond)
			if _, err := c.TryAcquire(); err != nil {
				t.Fatalf("C 续租失败: %v", err)
			}
			after := leaseHeartbeat(t, d, slot)
			if !after.After(before) {
				t.Fatalf("续租后心跳未前移: before=%v after=%v", before, after)
			}
			_ = c.Release()
			resetLeaseSlot(t, d, slot)
		})
	}
}

// resetLeaseSlot 清空指定槽位（测试隔离；只碰测试自己的槽位）。
func resetLeaseSlot(t *testing.T, d *gorm.DB, slot string) {
	t.Helper()
	if err := d.Exec("DELETE FROM kb_instance_runtime WHERE id = ?", slot).Error; err != nil {
		t.Fatalf("清空单槽位失败: %v", err)
	}
}

// assertLeaseOwner 断言槽位持有者。
func assertLeaseOwner(t *testing.T, d *gorm.DB, slot, owner string) {
	t.Helper()
	var row db.TableInstanceRuntime
	if err := d.Where("id = ?", slot).First(&row).Error; err != nil {
		t.Fatalf("读取单槽位失败: %v", err)
	}
	if row.OwnerID != owner {
		t.Fatalf("槽位持有者 = %q，期望 %q", row.OwnerID, owner)
	}
}

// leaseHeartbeat 读当前心跳时间。
func leaseHeartbeat(t *testing.T, d *gorm.DB, slot string) time.Time {
	t.Helper()
	var row db.TableInstanceRuntime
	if err := d.Where("id = ?", slot).First(&row).Error; err != nil {
		t.Fatalf("读取单槽位失败: %v", err)
	}
	return row.HeartbeatAt
}
