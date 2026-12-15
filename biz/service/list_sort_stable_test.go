package service

// ISSUE-25（fuxi 平台接入第四批，kubuddy#25）：列表排序补唯一 tiebreaker（全序）
// + 并发写入下的翻页一致性。
//
// 原始问题：变更计划 / 审计列表原先只按时间排序，同值记录的相对次序未定义 ⇒
// 并发写入时 offset 翻页会漏记录 / 重复记录 ⇒ 平台增量同步拿到不一致快照。
//
// 本文件钉住三件事：
//  1. tiebreaker 口径（纯函数层）；
//  2. tiebreaker 真的进了 ORDER BY（SQL 层，DryRun 出实际语句）；
//  3. 列表是**全序**且平台侧「水位 + id 去重」协议在并发写入下**不漏不重**（DB 层）。

import (
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// ── 1. tiebreaker 口径（纯函数层）────────────────────────────────────────────

func TestStableOrderClauses(t *testing.T) {
	cases := []struct {
		name    string
		primary string
		want    []string
	}{
		{"时间倒序补 tiebreaker", "create_time DESC", []string{"create_time DESC", "id ASC"}},
		{"时间升序补 tiebreaker", "create_time ASC", []string{"create_time ASC", "id ASC"}},
		{"名称升序补 tiebreaker", "name ASC", []string{"name ASC", "id ASC"}},
		{"主键本身不重复补", "id", []string{"id"}},
		{"主键带方向不重复补", "id ASC", []string{"id ASC"}},
	}
	for _, tc := range cases {
		if got := stableOrderClauses(tc.primary); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}

// TestAuditSessionSummaryOrderClauses 钉住会话汇总列表的 tiebreaker：
//
// 汇总行按 session_id 聚合 ⇒ 主键 id 不在结果集里（PG 下 ORDER BY id 会报
// 「column id must appear in the GROUP BY clause」）⇒ tiebreaker 用聚合键 session_id
// （每组唯一 ⇒ 仍是全序）。
func TestAuditSessionSummaryOrderClauses(t *testing.T) {
	want := []string{"end_time DESC", "session_id ASC"}
	if got := auditSessionSummaryOrderClauses(); !reflect.DeepEqual(got, want) {
		t.Fatalf("会话汇总排序子句：got %v want %v", got, want)
	}
}

// ── 2. tiebreaker 真的进了 ORDER BY（SQL 层）──────────────────────────────────

// TestOrderStableEmitsTiebreakerInSQL 用 DryRun 出真实语句，钉住「补了 tiebreaker
// 之后 ORDER BY 里真的有 id」——纯函数对了但没落到 SQL 上是最常见的假绿。
func TestOrderStableEmitsTiebreakerInSQL(t *testing.T) {
	d := newExportTestDB(t, &db.TableMCPChangePlan{})
	q := d.Session(&gorm.Session{DryRun: true}).Model(&db.TableMCPChangePlan{}).Where("user_id = ?", "u1")
	q = orderStable(q, "create_time DESC")
	var rows []db.TableMCPChangePlan
	stmt := q.Offset(0).Limit(10).Find(&rows).Statement
	sql := stmt.SQL.String()
	idx := strings.Index(sql, "ORDER BY")
	if idx < 0 {
		t.Fatalf("SQL 里没有 ORDER BY：%s", sql)
	}
	clause := sql[idx:]
	if !strings.Contains(clause, "create_time DESC") {
		t.Errorf("ORDER BY 丢了主排序列：%s", clause)
	}
	if !strings.Contains(clause, "id ASC") {
		t.Errorf("ORDER BY 没有唯一 tiebreaker：%s", clause)
	}
}

// ── 3. 全序 + 并发写入下的翻页一致性（DB 层）──────────────────────────────────

// planKey 是平台侧增量拉取用的排序键（= 服务端的全序键）。
type planKey struct {
	createTime time.Time
	id         string
}

// sameKey 比两个排序键是否同一行（时间按瞬时值比，避免时区/单调时钟干扰）。
func sameKey(a, b planKey) bool { return a.id == b.id && a.createTime.Equal(b.createTime) }

func keyIDs(keys []planKey) []string {
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k.id)
	}
	return out
}

func newStablePlan(t *testing.T, d *gorm.DB, id string, createTime time.Time) {
	t.Helper()
	row := db.TableMCPChangePlan{
		ID: id, UserID: "u1", Status: "CREATED", Description: "", CreateTime: createTime,
	}
	if err := d.Create(&row).Error; err != nil {
		t.Fatalf("插入变更计划 %s 失败: %v", id, err)
	}
}

// pullPlanPage 按服务端的真实 ORDER BY 拉一页（与 listPlans 同一排序口径）。
func pullPlanPage(t *testing.T, d *gorm.DB, userID string, offset, limit int) []planKey {
	t.Helper()
	var rows []db.TableMCPChangePlan
	q := d.Model(&db.TableMCPChangePlan{}).Where("user_id = ?", userID)
	if err := orderStable(q, "create_time DESC").Offset(offset).Limit(limit).Find(&rows).Error; err != nil {
		t.Fatalf("拉取第 %d 页失败: %v", offset, err)
	}
	out := make([]planKey, 0, len(rows))
	for i := range rows {
		out = append(out, planKey{createTime: rows[i].CreateTime, id: rows[i].ID})
	}
	return out
}

// pullPlansIncremental 是平台侧增量拉取协议的**参考实现**（本次交付的语义声明）：
//
//  1. 服务端列表是全序（create_time DESC, id ASC）⇒ 任意两行都有确定先后；
//  2. 客户端记住上次拉到的**最新一行**作为「水位」(create_time, id)；
//  3. 本次从第一页往后翻，遇到水位行即停 ⇒ 停线以上（本轮更新的记录）就是增量；
//  4. 同一 id 只认第一次 ⇒ 翻页途中有并发写入时，offset 位移造成的重复被吃掉。
//
// 只要服务端排序是全序，「水位 + id 去重」就能做到不漏不重：
//
//	· 水位以上的记录（水位之前插入的并发写）一定会被本轮拉到；
//	· 存量记录不会重复进结果（id 去重）。
//
// 返回 (去重后的增量, 服务端实际返回的行数)——后者用于断言「并发写入真的把页挪了」。
func pullPlansIncremental(t *testing.T, d *gorm.DB, userID string, watermark *planKey, pageSize int, afterFirstPage func()) ([]planKey, int) {
	t.Helper()
	var collected []planKey
	seen := map[string]bool{}
	raw := 0
	offset := 0
	firstPage := true
	for {
		page := pullPlanPage(t, d, userID, offset, pageSize)
		if len(page) == 0 {
			break
		}
		for _, row := range page {
			if watermark != nil && sameKey(row, *watermark) {
				return collected, raw
			}
			raw++
			if seen[row.id] {
				continue // 并发写入造成的重复：按 id 去重
			}
			seen[row.id] = true
			collected = append(collected, row)
		}
		offset += pageSize
		if firstPage {
			firstPage = false
			if afterFirstPage != nil {
				afterFirstPage()
			}
		}
	}
	return collected, raw
}

// TestChangePlanListOrderIsTotalOrder 钉住「同 create_time 的行也有确定次序」。
//
// 数据故意**倒序插入** ⇒ 若查询漏了 tiebreaker，同值行的次序会退回插入序（rowid），
// 与全序（id 升序）不一致 ⇒ 这条用例对「漏 tiebreaker」是有牙齿的。
func TestChangePlanListOrderIsTotalOrder(t *testing.T) {
	d := newExportTestDB(t, &db.TableMCPChangePlan{})
	base := time.Date(2026, 12, 14, 2, 0, 0, 0, time.UTC)

	ids := []string{"plan-00", "plan-01", "plan-02", "plan-03", "plan-04", "plan-05"}
	for i, id := range slices.Backward(ids) {
		newStablePlan(t, d, id, base.Add(-time.Duration(i/2)*time.Minute))
	}

	// 全序（create_time DESC, id ASC）：
	//   plan-00/plan-01 同为 base（最新）⇒ 组内 id 升序
	//   plan-02/plan-03 同为 base-1m
	//   plan-04/plan-05 同为 base-2m
	want := []string{"plan-00", "plan-01", "plan-02", "plan-03", "plan-04", "plan-05"}
	got := keyIDs(pullPlanPage(t, d, "u1", 0, 10))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("列表次序不是全序：got %v want %v", got, want)
	}
}

// TestListSortSitesCarryTiebreaker 是「防漏」门禁：扫描 biz/service 下的**生产代码**，
//
// issue 点名的落点里不允许再出现「没有唯一 tiebreaker 的时间排序」——
// 纯函数对了但某个落点忘改，是这类修复最常见的假绿（只测 helper 测不到调用点）。
func TestListSortSitesCarryTiebreaker(t *testing.T) {
	cases := []struct {
		file      string
		forbidden []string
		// mustCall 表示该文件**应当**调用 orderStable（落点在本仓时）。
		// 计划列表的查询核已抽到 rpc_query.go（REST/RPC 共用，issue #14）
		// ⇒ tiebreaker 的落点随之迁到 rpc_query.go；change_plan.go 仍受
		// forbidden 扫描约束（不许再出现没带 tiebreaker 的时间排序）。
		mustCall bool
	}{
		{"change_plan.go", []string{`Order("create_time DESC")`}, false},
		{"rpc_query.go", []string{`Order("create_time DESC")`}, true},
		{"change_plan_task_summary.go", []string{`Order("create_time DESC")`, `Order("create_time ASC")`}, true},
		{"cluster_extra.go", []string{`Order("create_time DESC")`}, true},
		{"audit.go", []string{`Order("req_time DESC")`, `Order("end_time DESC")`}, true},
	}
	for _, tc := range cases {
		content, err := os.ReadFile(tc.file)
		if err != nil {
			t.Fatalf("读取 %s 失败: %v", tc.file, err)
		}
		src := string(content)
		for _, bad := range tc.forbidden {
			if strings.Contains(src, bad) {
				t.Errorf("%s: 仍有没带唯一 tiebreaker 的排序 %s（请改用 orderStable）", tc.file, bad)
			}
		}
		if tc.mustCall && !strings.Contains(src, "orderStable(") {
			t.Errorf("%s: 没有调用 orderStable ⇒ 该落点漏了 tiebreaker", tc.file)
		}
	}
}

// TestPaginationUnderConcurrentWritesNoLossNoDup 钉住并发写入下的翻页一致性：
//
//	· 第 1 轮全量拉取：翻到第 1 页后，另一个 goroutine 并发写入 3 条更新的记录
//	  ⇒ offset 位移 ⇒ 服务端会重复吐行（raw > 12）⇒ 去重后必须**不多不少 12 条**；
//	· 第 2 轮增量拉取：以第 1 轮的最新行为水位 ⇒ 必须**恰好**拿到那 3 条新记录，
//	  一条存量都不能混进来。
//
// 这条用例同时证明：光有 tiebreaker 不够，平台侧必须按「水位 + id 去重」协议拉；
// 而这条协议成立的前提就是服务端排序是全序。
func TestPaginationUnderConcurrentWritesNoLossNoDup(t *testing.T) {
	d := newExportTestDB(t, &db.TableMCPChangePlan{})
	base := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)

	for i := 11; i >= 0; i-- {
		newStablePlan(t, d, fmt.Sprintf("plan-%02d", i), base.Add(-time.Duration(i/2)*time.Minute))
	}

	// 翻页途中并发写入 3 条更新的记录（真正另一个 goroutine 写库）。
	concurrent := func() {
		errCh := make(chan error, 1)
		go func() {
			for i := range 3 {
				row := db.TableMCPChangePlan{
					ID: fmt.Sprintf("new-%02d", i), UserID: "u1", Status: "CREATED",
					Description: "", CreateTime: base.Add(time.Minute),
				}
				if err := d.Create(&row).Error; err != nil {
					errCh <- err
					return
				}
			}
			errCh <- nil
		}()
		if err := <-errCh; err != nil {
			t.Fatalf("并发写入失败: %v", err)
		}
	}

	first, raw := pullPlansIncremental(t, d, "u1", nil, 5, concurrent)
	if raw <= 12 {
		t.Fatalf("并发写入没有把页挪动（raw=%d）⇒ 用例没打到竞态窗口", raw)
	}
	if len(first) != 12 {
		t.Fatalf("首轮拉取拿到 %d 行，want 12：%v", len(first), keyIDs(first))
	}
	seen := map[string]int{}
	for _, k := range first {
		seen[k.id]++
	}
	for i := range 12 {
		id := fmt.Sprintf("plan-%02d", i)
		if seen[id] != 1 {
			t.Errorf("存量行 %s 出现 %d 次，want 1", id, seen[id])
		}
	}

	// 水位 = 首轮拉到的最新一行（列表头）。
	watermark := first[0]
	second, _ := pullPlansIncremental(t, d, "u1", &watermark, 5, nil)
	if len(second) != 3 {
		t.Fatalf("增量拉取拿到 %d 行，want 3：%v", len(second), keyIDs(second))
	}
	for _, k := range second {
		if !strings.HasPrefix(k.id, "new-") {
			t.Errorf("增量拉取混进了存量行 %s", k.id)
		}
	}
}
