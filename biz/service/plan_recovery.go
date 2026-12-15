package service

// 变更计划崩溃恢复 worker（ISSUE-010，对齐原 McpChangePlanRecoveryTask）。
//
// 原 @Scheduled(fixedDelay=60s, initialDelay=60s)：扫描卡死的 APPLYING 计划
//（apply_started_at 早于 now-10min），按 step 终态收敛 plan 状态：
//
//	APPLIED 计数 / FAILED 计数 → failed>0 ⇒ (applied>0 ? PARTIAL_APPLIED : FAILED)
//	                           → 否则 allApplied ⇒ APPLIED，否则 PARTIAL_APPLIED
//	PENDING / DRY_RUN_OK 的 step ⇒ SKIPPED
//
// 配套 log.warn 文案逐字对齐；单实例恒为 leader（原 SchedulerLeaderGate
// 在单实例部署恒真）。

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/oekit/logx"

	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

// planRecoveryStuckThreshold 对齐原 STUCK_THRESHOLD = 10 分钟。
const planRecoveryStuckThreshold = 10 * time.Minute

// StartChangePlanRecoveryWorker 启动崩溃恢复 worker。
//
// 对齐原 @Scheduled(fixedDelayString="60000", initialDelayString="60000")：
// fixedDelay 是「上一轮**结束后**再等 60s」，不是 fixedRate 的背靠背 ticker。
// 旧实现用 Ticker（每 60s 无条件触发）在单轮耗时 >60s 时会与下一轮挤在一起，
// 与原版语义不符；这里改为 等首轮 → 跑 → Sleep → 再跑。
func (s *Services) StartChangePlanRecoveryWorker() {
	// goWorker：挂在 workerCtx 上并计入 workerWG（ISSUE-046 关停顺序）。
	// 原为裸 go func：启动即永生，关停时无停机路径、在飞轮次被拦腰切断。
	s.goWorker(func(ctx context.Context) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(60 * time.Second): // 原 initialDelayString="60000"
		}
		for {
			// 调度 leader 才做崩溃恢复（对齐原版 McpChangePlanRecoveryTask 的
			// SchedulerLeaderGate.isLeader() 前置判断）
			if s.isLeader() {
				s.recoverStuckApplyingPlans()
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(60 * time.Second): // fixedDelay：本轮结束后再等 60s
			}
		}
	})
}

// recoverStuckApplyingPlans 扫描并收敛卡死的 APPLYING 计划（limit 20/轮）。
func (s *Services) recoverStuckApplyingPlans() {
	threshold := time.Now().Add(-planRecoveryStuckThreshold)
	var stuck []db.TableMCPChangePlan
	if err := s.DB.Where("status = ? AND apply_started_at < ?", "APPLYING", threshold).
		Order("apply_started_at ASC").Limit(20).Find(&stuck).Error; err != nil {
		logx.Warn("扫描卡死变更计划失败", "err", err)
		return
	}
	for i := range stuck {
		if err := s.planRecoverOne(&stuck[i]); err != nil {
			logx.Warn("plan recovery failed for planId=" + stuck[i].ID + ": " + err.Error())
		}
	}
}

// planRecoverOne 收敛单个卡死计划（对齐原 recoverOne + failApplyingPlan 的 CAS）。
//
// ⚠️ 顺序与原版不同：原版先改 step 再 failApplyingPlan（无条件日志）；这里把
// plan 级 CAS 提到最前——CAS 未命中（计划已被并发实例带出 APPLYING）时**一行都不改**，
// 避免「恢复任务与正常 apply 并发时把对方刚写的终态 step 覆盖成 SKIPPED」。
// 代价是 CAS 命中到 step 更新之间有一个极短窗口，与原版窗口方向相反，量级相同。
func (s *Services) planRecoverOne(plan *db.TableMCPChangePlan) error {
	var steps []db.TableMCPChangePlanStep
	if err := s.DB.Where("plan_id = ?", plan.ID).Order("seq ASC").Find(&steps).Error; err != nil {
		return err
	}
	applied, failed := 0, 0
	for i := range steps {
		switch steps[i].Status {
		case "APPLIED":
			applied++
		case "FAILED":
			failed++
		}
	}

	final := "PARTIAL_APPLIED"
	switch {
	case failed > 0:
		if applied > 0 {
			final = "PARTIAL_APPLIED"
		} else {
			final = "FAILED"
		}
	case applied == len(steps):
		final = "APPLIED"
	}

	// plan 级 CAS：对齐原版 McpChangePlanMapper.failApplyingPlan 的
	// WHERE id=? AND status='APPLYING'。affected==0 ⇒ 并发状态变更，
	// 本次恢复干净中止（不改写 plan、不改写任何 step）。
	res := s.DB.Model(&db.TableMCPChangePlan{}).
		Where("id = ? AND status = ?", plan.ID, "APPLYING").
		Updates(map[string]any{
			"status":            final,
			"apply_finished_at": time.Now(),
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		logx.Warn(fmt.Sprintf("plan %s 已不在 APPLYING（并发状态变更），跳过恢复", plan.ID))
		return nil
	}

	// 残留非终态步骤一次性收敛（原为逐 step 一条 UPDATE ⇒ N 步 = N 次往返）。
	// 状态护栏仍留在 WHERE status IN ?：plan CAS 已赢，但 step 可能在读取后被
	// 并发写成终态，只更新仍非终态的那些（与逐个按 id 更新语义等价）。
	pendingStepIDs := make([]string, 0, len(steps))
	for i := range steps {
		switch steps[i].Status {
		case "PENDING", "DRY_RUN_OK":
			pendingStepIDs = append(pendingStepIDs, steps[i].ID)
		}
	}
	if len(pendingStepIDs) > 0 {
		if err := s.DB.Model(&db.TableMCPChangePlanStep{}).
			Where("id IN ? AND status IN ?", pendingStepIDs, []string{"PENDING", "DRY_RUN_OK"}).
			Updates(map[string]any{"status": "SKIPPED"}).Error; err != nil {
			logx.Warn("收敛残留步骤失败", "planId", plan.ID, "err", err)
		}
	}

	// 恢复审计（对齐原版 McpAuditAppender.recordPlanRecovered:968-984）：
	// method=MCP/plan_recovered、client_kind=internal、user=system、
	// resp 信封 {planId, applied, failed, status}。仅在 CAS 命中（真的收敛）后写。
	s.mcpPlanAudit(&mcpPlanAuditSpec{
		plan:       plan,
		verb:       "update",
		method:     "MCP/plan_recovered",
		requestURI: "/mcp/change-plans/" + plan.ID,
		status:     http.StatusOK,
		internal:   true,
		reqBody:    orderedmap.New().Put("planId", plan.ID),
		respBody: orderedmap.New().
			Put("planId", plan.ID).
			Put("applied", applied).
			Put("failed", failed).
			Put("status", final),
	})

	// 原版 McpChangePlanRecoveryTask:116：audit 后 publish(plan,"recovered")，
	// 且用的是**重建的 plan（status=finalStatus）**——这里同款 copy，避免把
	// 内存对象的旧状态（APPLYING）推进事件。
	recovered := *plan
	recovered.Status = final
	s.notifyPlanSse(&recovered, "recovered", nil, nil)

	logx.Warn(fmt.Sprintf("plan %s recovered from stuck APPLYING -> %s (applied=%d, failed=%d)",
		plan.ID, final, applied, failed))
	return nil
}
