package service

// MCP plan 事件落库 / 读取 / 清理 / 等待者配额
// （对应上游 cn.kuboard.mcp.plan.event 包 + PlanWaitSubscriptionManager 的配额面）。
//
// 上游真相源（只读，/Users/zhangyi/kuboard/work/latest-image/server-src）：
//
//   - PlanEventVisibility.java:8-25    —— 可见性规则（不落库 / 流可见）；
//   - PlanEventLogService.java:60-96   —— append 的重试与退避；
//   - PlanEventLogService.java:120-160 —— appendOnce 的事务边界与字段装配；
//   - PlanEventLogService.java:170-196 —— lockUserCursor / insertCursorIdempotent；
//   - PlanEventLogService.java:198-278 —— buildPayload 的截断与退化；
//   - PlanEventLogService.java:290-350 —— list 的过滤 / 分页 / nextCursor；
//   - PlanEventLogService.java:352-364 —— hasEventsAfter；
//   - PlanEventLogService.java:366-397 —— purgeBefore；
//   - PlanEventLogService.java:399-427 —— parseCursor 的报错文案；
//   - PlanEventLogService.java:429-470 —— toEventView；
//   - PlanEventLogService.java:472-491 —— filterWrapper / isTruncatedBefore；
//   - PlanEventMapper.java:19-33      —— 游标行的 touch / insert / count；
//   - McpPlanEventCleanupTask.java:38-95 —— 清理调度、leader 门与保留期；
//   - PlanWaitSubscriptionManager.java:36-41,255-300 —— 等待者配额与回放缓冲。
//
// ⚠️ 与上游的**有意差异**（逐条）：
//
//  1. buildPayload 的 step.error 截断：上游把 steps 拷成新 List<Map> 后再改
//     error（PlanEventLogService.java:214-224），当 steps.size() <= 50 时那份拷贝
//     **不会写回 payload** ⇒ 上游实际丢掉了 error 截断（只留下 payloadTruncated=true）。
//     复刻端按**意图**实现（error 真被截断），详见 planEventBuildPayload 的注释。
//  2. 游标行锁：上游 touchCursor 用同一个 now（:171）；MySQL 下「值未变化」会报
//     0 affected rows ⇒ 复刻端每次尝试把时间戳推进 1ms，避免把「拿到行锁」
//     误判成「没拿到」。
//  3. plan_seq：上游由内存缓冲的 seq +1 估算（PlanEventLogListener.java:46-57，
//     只统计 agent 可见事件）；复刻端按**已落库**事件的 MAX(plan_seq)+1 估算
//     （含 created）⇒ 数值可能与上游不同，但「每 plan 单调 + replay/latestSeq 配对」
//     的语义一致。
//  4. 等待：上游是内存 latch + Redis 扇出；复刻端是**轮询 DB**（无 Redis 客户端），
//     但等待者配额（每用户 2 / 全局 32）与 busy 语义逐条对齐。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/oekit/logx"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

const (
	// planEventMaxSteps 是单条事件里保留的 step 数上限（上游 MAX_STEPS = 50）。
	planEventMaxSteps = 50
	// planEventMaxTextChars 是 step.error / summary 的字符数上限
	//（上游 MAX_TEXT_CHARS = 1024）。
	planEventMaxTextChars = 1024
	// planEventDefaultMaxPayloadBytes 是 payload 字节上限的缺省值
	//（上游 DEFAULT_MAX_PAYLOAD_BYTES = 16384）。
	planEventDefaultMaxPayloadBytes = 16384
	// planEventMaxListLimit 是单次拉取条数上限（上游 MAX_LIST_LIMIT = 200）。
	planEventMaxListLimit = 200
	// planEventMaxAppendAttempts 是落库的最大尝试次数（上游 MAX_APPEND_ATTEMPTS = 4）。
	planEventMaxAppendAttempts = 4
	// planEventCursorLockAttempts 是游标行锁的最大尝试次数（上游 lockUserCursor 的 3 次）。
	planEventCursorLockAttempts = 3
	// planEventReplayBufferSize 是每 plan 的回放缓冲上限
	//（上游 PlanWaitSubscriptionManager.BUFFER_SIZE = 50）。
	planEventReplayBufferSize = 50
	// planEventMaxWaitersPerUser 是每用户的等待者上限
	//（上游 MAX_WAITERS_PER_USER = 2）。
	planEventMaxWaitersPerUser = 2
	// planEventMaxWaitersGlobal 是全局等待者上限（上游 MAX_WAITERS_GLOBAL = 32）。
	planEventMaxWaitersGlobal = 32
	// planEventCleanupBatchSize 是清理单批行数（上游 BATCH_SIZE = 1000）。
	planEventCleanupBatchSize = 1000
	// planEventCleanupMaxBatches 是清理单轮最大批数（上游 MAX_BATCHES_PER_RUN = 50）。
	planEventCleanupMaxBatches = 50
	// planEventCleanupInterval 是清理轮次间隔（上游 fixedDelayString="3600000"）。
	planEventCleanupInterval = time.Hour
	// planEventCleanupInitialDelay 是清理首轮延迟（上游 initialDelayString="300000"）。
	planEventCleanupInitialDelay = 5 * time.Minute
	// planEventDefaultRetentionDays 是事件保留天数缺省值（上游 McpPlanEventCleanupTask）。
	planEventDefaultRetentionDays = 7
	// planEventMaxRetentionDays 是事件保留天数上限（上游取值范围 [1,30]）。
	planEventMaxRetentionDays = 30
	// planEventApplyProgressEvent 是高频进度事件名
	//（上游 PlanEventVisibility / filterWrapper 的 "apply_progress"）。
	planEventApplyProgressEvent = "apply_progress"
)

// planEventNeverPersisted 是**永不落库**的事件名
// （上游 PlanEventVisibility.java:8 的 NEVER_PERSISTED）。
var planEventNeverPersisted = map[string]bool{
	"step_accepted": true,
	"deleted":       true,
}

// planEventIsPersisted 判定事件是否落库
// （上游 PlanEventVisibility.isPersisted，:13-15）。
func planEventIsPersisted(event string) bool {
	return event != "" && !planEventNeverPersisted[event]
}

// planEventIsVisibleInStream 判定事件在流里是否可见
// （上游 PlanEventVisibility.isVisibleInStream，:17-19）。
func planEventIsVisibleInStream(event string, includeApplyProgress bool) bool {
	if !planEventIsPersisted(event) {
		return false
	}
	return includeApplyProgress || event != planEventApplyProgressEvent
}

// ---------- 保序 JSON 容器（对齐上游 LinkedHashMap） ----------

// planEventKV 是保序键值容器（对齐上游 LinkedHashMap + Jackson NON_NULL）。
//
// 为什么不用 map[string]any：Go 的 encoding/json 对 map **按 key 排序**输出，
// 而上游是插入序（响应要逐字节可比对）。另需支持「删键」（payload 退化路径）。
type planEventKV struct {
	keys []string
	vals map[string]any
}

// newPlanEventKV 创建空容器。
func newPlanEventKV() *planEventKV {
	return &planEventKV{vals: map[string]any{}}
}

// Put 写入键值；nil（含 typed nil）**跳过**（对齐 Jackson NON_NULL）。
func (p *planEventKV) Put(key string, value any) {
	if value == nil {
		return
	}
	if !p.isNilValue(value) {
		if _, ok := p.vals[key]; !ok {
			p.keys = append(p.keys, key)
		}
		p.vals[key] = value
	}
}

// PutIfAbsent 写入键值；键不存在或值为 nil 时写入
// （对齐 LinkedHashMap.putIfAbsent）。
func (p *planEventKV) PutIfAbsent(key string, value any) {
	if cur, ok := p.vals[key]; ok && cur != nil {
		return
	}
	p.Put(key, value)
}

// Get 取值。
func (p *planEventKV) Get(key string) (any, bool) {
	v, ok := p.vals[key]
	return v, ok
}

// Remove 删键（保持其余键的相对次序）。
func (p *planEventKV) Remove(key string) {
	if _, ok := p.vals[key]; !ok {
		return
	}
	delete(p.vals, key)
	for i, k := range p.keys {
		if k == key {
			p.keys = append(p.keys[:i], p.keys[i+1:]...)
			break
		}
	}
}

// Keys 返回键序列（插入序）。
func (p *planEventKV) Keys() []string {
	return p.keys
}

// isNilValue 判定值是否为「null」（nil 指针 / nil map / nil slice / nil 接口）。
func (p *planEventKV) isNilValue(value any) bool {
	switch v := value.(type) {
	case nil:
		return true
	case *planEventKV:
		return v == nil
	case []any:
		return v == nil
	case []*planEventKV:
		return v == nil
	}
	return false
}

// MarshalJSON 按插入序序列化（不转义 HTML，对齐 Jackson 默认）。
func (p *planEventKV) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range p.keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		key, err := planEventJSONMarshal(k)
		if err != nil {
			return nil, err
		}
		buf.Write(key)
		buf.WriteByte(':')
		val, err := planEventJSONMarshal(p.vals[k])
		if err != nil {
			return nil, err
		}
		buf.Write(val)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// planEventJSONMarshal 序列化（关闭 HTML 转义，对齐 Jackson）。
func planEventJSONMarshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	b := buf.Bytes()
	if n := len(b); n > 0 && b[n-1] == '\n' {
		b = b[:n-1]
	}
	return b, nil
}

// planEventDecodePayload 解析落库的 payload JSON，保持键的插入序。
func planEventDecodePayload(data string) (*planEventKV, error) {
	dec := json.NewDecoder(strings.NewReader(data))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return nil, errors.New("payload is not a JSON object")
	}
	out := newPlanEventKV()
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, errors.New("invalid payload key")
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		val, err := planEventDecodeJSONValue(raw)
		if err != nil {
			return nil, err
		}
		out.Put(key, val)
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	return out, nil
}

// planEventDecodeJSONValue 解一个 JSON 值（数字保持 json.Number，不丢精度）。
func planEventDecodeJSONValue(raw json.RawMessage) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return nil, err
	}
	return val, nil
}

// planEventKVToMap 把保序容器转成 orderedmap（工具返回体用）。
func planEventKVToMap(kv *planEventKV) *orderedmap.Map {
	out := orderedmap.New()
	for _, k := range kv.Keys() {
		v, _ := kv.Get(k)
		out.Put(k, v)
	}
	return out
}

// ---------- 落库 ----------

// planEventLogAppend 落库一条事件（上游 PlanEventLogService.append，:60-96）。
//
// 不可见事件（step_accepted / deleted）直接返回 false，不碰 DB。
func planEventLogAppend(ev *planEvent) bool {
	if ev == nil || !planEventIsPersisted(ev.Event) {
		return false
	}
	for attempt := 1; attempt <= planEventMaxAppendAttempts; attempt++ {
		ok, err := planEventLogAppendOnce(ev)
		if err == nil {
			return ok
		}
		if !planEventIsLockConflict(err) {
			logx.Warn("落库 plan 事件失败", "event", ev.Event, "planId", ev.PlanID, "err", err)
			return false
		}
		if attempt == planEventMaxAppendAttempts {
			logx.Warn("plan 事件落库多次尝试仍失败（锁竞争）",
				"attempts", attempt, "event", ev.Event, "planId", ev.PlanID, "err", err)
			return false
		}
		// 上游退避 20 * attempt 毫秒（PlanEventLogService.java:80）。
		time.Sleep(time.Duration(20*attempt) * time.Millisecond)
	}
	return false
}

// planEventLogAppendOnce 在一个事务里落库
// （上游 PlanEventLogService.appendOnce，:120-160）。
//
// 事务内先锁该用户的游标行、再插事件行 ⇒ 同用户内 id 顺序 = 提交顺序。
func planEventLogAppendOnce(ev *planEvent) (bool, error) {
	if ev.UserID == nil || *ev.UserID == "" {
		// 上游：无 userId ⇒ 不落库（PlanEventLogService.java:139-145）。
		logx.Warn("plan 事件缺 userId，不落库", "event", ev.Event, "planId", ev.PlanID)
		return false, nil
	}
	userID := *ev.UserID
	written := false
	err := Current().DB.Transaction(func(tx *gorm.DB) error {
		if err := planEventLockUserCursor(tx, userID); err != nil {
			return err
		}
		payload, _ := planEventBuildPayload(ev, planEventMaxPayloadBytes())
		seq, err := planEventNextPlanSeq(tx, ev.PlanID)
		if err != nil {
			return err
		}
		entity := &db.TableMCPPlanEvent{
			EventID:      ev.EventID,
			UserID:       userID,
			PlanID:       ev.PlanID,
			ClientTaskID: ev.TaskID,
			PlanSeq:      seq,
			Event:        ev.Event,
			Status:       planEventStatusOrUnknown(ev.Status),
			Payload:      &payload,
			CreateTime:   ev.OccurredAt,
		}
		if err := tx.Create(entity).Error; err != nil {
			return err
		}
		written = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return written, nil
}

// planEventStatusOrUnknown 取状态，缺省 "UNKNOWN"
// （上游 PlanEventLogService.java:143）。
func planEventStatusOrUnknown(status *string) string {
	if status == nil || *status == "" {
		return "UNKNOWN"
	}
	return *status
}

// planEventLockUserCursor 锁住该用户的游标行
// （上游 PlanEventLogService.lockUserCursor，:170-183）。
//
// count == 0 ⇒ 幂等插入（主键冲突 ⇒ 视为失败但不中断，touch 仍能拿到行锁）；
// touchCursor 影响行数 > 0 ⇒ 拿到行锁。
func planEventLockUserCursor(tx *gorm.DB, userID string) error {
	now := time.Now()
	for attempt := range planEventCursorLockAttempts {
		var count int64
		if err := tx.Table(db.TableMCPEventCursor{}.TableName()).
			Where("user_id = ?", userID).Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			// 幂等插入（上游 insertCursorIdempotent，:185-209）：
			// 主键冲突 ⇒ 回滚、视为失败；这里用 ON CONFLICT DO NOTHING 等价实现。
			err := tx.Clauses(clause.OnConflict{DoNothing: true}).
				Create(&db.TableMCPEventCursor{UserID: userID, TouchedAt: now}).Error
			if err != nil && !planEventIsDuplicateKey(err) {
				return err
			}
		}
		// ⚠️ 上游 3 次尝试用同一个 now；MySQL 下「值未变化」会返回 0 affected rows
		//   ⇒ 会把「已拿到行锁」误判成「没拿到」。这里每次尝试把时间戳推进 1ms。
		touched := now.Add(time.Duration(attempt) * time.Millisecond)
		res := tx.Exec("UPDATE "+db.TableMCPEventCursor{}.TableName()+
			" SET touched_at = ? WHERE user_id = ?", touched, userID)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected > 0 {
			return nil
		}
	}
	return fmt.Errorf("failed to lock event cursor row for userId=%s", userID)
}

// planEventNextPlanSeq 取该 plan 的下一个事件序号
// （上游 PlanEventLogListener.estimatePlanSeq：latestSeq + 1）。
func planEventNextPlanSeq(tx *gorm.DB, planID string) (int64, error) {
	// ⚠️ 必须是**当前读**（P2，2026-12-07 审计）：
	//
	//	MySQL 默认 REPEATABLE READ 下，事务内的普通 SELECT 读的是事务开始时的
	//	一致性快照；而 planEventLockUserCursor 先 COUNT 再 UPDATE 拿锁——UPDATE
	//	取的只是行锁，**不推进 read view**。于是「先 COUNT 后取 MAX(plan_seq)」
	//	在并发追加时会让两个事务算出同一个 seq，而 DDL 没有
	//	(plan_id, plan_seq) 唯一约束 ⇒ 静默落库 ⇒ 重连按 plan_seq > since 回放
	//	会永久跳过同 seq 的那条事件。
	//
	// 加 FOR UPDATE 让这条 SELECT 变成当前读（看到最新已提交行），
	// 同时锁住取到的那一行。SQLite（离线测试库）不支持 FOR UPDATE，按方言跳过。
	//
	// 彻底修法仍是给 (plan_id, plan_seq) 加唯一约束并让冲突走 append 重试；
	// 那属 DDL 面变更（需与上游对拍），留待专项。
	q := "SELECT plan_seq FROM " + db.TableMCPPlanEvent{}.TableName() +
		" WHERE plan_id = ? ORDER BY plan_seq DESC LIMIT 1"
	switch tx.Name() {
	case "mysql", "postgres":
		q += " FOR UPDATE"
	}
	var seqs []int64
	if err := tx.Raw(q, planID).Scan(&seqs).Error; err != nil {
		return 0, err
	}
	if len(seqs) == 0 {
		return 1, nil
	}
	return seqs[0] + 1, nil
}

// planEventBuildPayload 构造落库 payload
// （上游 PlanEventLogService.buildPayload，:198-278）。
//
// 截断顺序：steps > 50 ⇒ 只留前 50；step.error > 1024 字符 ⇒ 截断；
// summary > 1024 字符 ⇒ 截断；任一截断 ⇒ payloadTruncated=true。
// 超字节上限时的退化顺序：去掉 steps ⇒ 再去掉 summary ⇒ 最后退化为 minimal。
//
// ⚠️ 与上游的**有意差异**：上游把 steps 拷成新 List<Map> 后再改 error
// （:214-224），当 steps.size() <= 50 时那份拷贝**不会写回 payload**
// ⇒ 上游实际丢掉了 error 截断。复刻端按意图实现（error 真被截断）。
func planEventBuildPayload(ev *planEvent, maxBytes int) (string, bool) {
	payload := planEventToStreamPayload(ev)
	truncated := false
	max := maxBytes
	if max <= 0 {
		max = planEventDefaultMaxPayloadBytes
	}
	if rawSteps, ok := payload.Get("steps"); ok {
		if list, isList := rawSteps.([]*planEventKV); isList {
			if len(list) > planEventMaxSteps {
				list = list[:planEventMaxSteps]
				payload.Put("steps", list)
				truncated = true
			}
			for _, step := range list {
				errVal, has := step.Get("error")
				if !has {
					continue
				}
				text, isText := errVal.(string)
				if !isText {
					continue
				}
				if planEventUTF16Len(text) > planEventMaxTextChars {
					step.Put("error", planEventCut(text, planEventMaxTextChars))
					truncated = true
				}
			}
		}
	}
	if rawSummary, ok := payload.Get("summary"); ok {
		if text, isText := rawSummary.(string); isText &&
			planEventUTF16Len(text) > planEventMaxTextChars {
			payload.Put("summary", planEventCut(text, planEventMaxTextChars))
			truncated = true
		}
	}
	if truncated {
		payload.Put("payloadTruncated", true)
	}
	encoded, err := payload.MarshalJSON()
	if err == nil && len(encoded) <= max {
		return string(encoded), truncated
	}
	// 退化 1：去掉 steps（上游 :252-258）。
	payload.Remove("steps")
	payload.Put("payloadTruncated", true)
	truncated = true
	encoded, err = payload.MarshalJSON()
	if err == nil && len(encoded) <= max {
		return string(encoded), truncated
	}
	// 退化 2：去掉 summary（上游 :259-265）。
	payload.Remove("summary")
	encoded, err = payload.MarshalJSON()
	if err == nil && len(encoded) <= max {
		return string(encoded), truncated
	}
	// 退化 3：minimal（上游 :266-277）。
	minimal := newPlanEventKV()
	minimal.Put("eventId", ev.EventID)
	minimal.Put("event", ev.Event)
	minimal.Put("planId", ev.PlanID)
	if ev.TaskID != nil {
		minimal.Put("taskId", *ev.TaskID)
	}
	if ev.Status != nil {
		minimal.Put("status", *ev.Status)
	}
	minimal.Put("payloadTruncated", true)
	minimalJSON, err := minimal.MarshalJSON()
	if err != nil {
		return "{}", truncated
	}
	return string(minimalJSON), truncated
}

// ---------- 读取 ----------

// planEventLogList 拉一页事件（上游 PlanEventLogService.list，:290-350）。
//
// 返回 (events, nextCursor, hasMore, truncatedBefore, err)。
func planEventLogList(userID, cursor string, limit int, taskID string,
	planIDs []string, includeApplyProgress bool) ([]any, string, bool, bool, error) {
	if userID == "" {
		return nil, "", false, false, errors.New("userId is required")
	}
	effectiveLimit := min(max(limit, 1), planEventMaxListLimit)
	cursorID, err := planEventLogParseCursor(cursor)
	if err != nil {
		return nil, "", false, false, err
	}
	query := planEventLogQuery(Current().DB, userID, taskID, planIDs, includeApplyProgress)
	if cursorID > 0 {
		query = query.Where("id > ?", cursorID)
	}
	var rows []db.TableMCPPlanEvent
	if err := query.Order("id ASC").Limit(effectiveLimit + 1).Find(&rows).Error; err != nil {
		return nil, "", false, false, err
	}
	hasMore := len(rows) > effectiveLimit
	page := rows
	if hasMore {
		page = rows[:effectiveLimit]
	}
	events := make([]any, 0, len(page))
	for i := range page {
		events = append(events, planEventKVToMap(planEventLogToEventView(page[i])))
	}
	nextCursor := "e:0"
	switch {
	case len(page) > 0:
		nextCursor = "e:" + strconv.FormatInt(page[len(page)-1].ID, 10)
	case cursorID > 0:
		nextCursor = "e:" + strconv.FormatInt(cursorID, 10)
	}
	truncatedBefore := planEventLogTruncatedBefore(userID, cursorID)
	return events, nextCursor, hasMore, truncatedBefore, nil
}

// planEventLogQuery 构造过滤条件
// （上游 PlanEventLogService.filterWrapper，:472-491）。
func planEventLogQuery(database *gorm.DB, userID, taskID string,
	planIDs []string, includeApplyProgress bool) *gorm.DB {
	query := database.Model(&db.TableMCPPlanEvent{}).Where("user_id = ?", userID)
	if taskID != "" {
		query = query.Where("client_task_id = ?", taskID)
	}
	if len(planIDs) > 0 {
		query = query.Where("plan_id IN ?", planIDs)
	}
	if !includeApplyProgress {
		query = query.Where("event <> ?", planEventApplyProgressEvent)
	}
	return query
}

// planEventLogTruncatedBefore 判定游标是否已滑出保留窗口
// （上游 PlanEventLogService.isTruncatedBefore，:493-502）。
func planEventLogTruncatedBefore(userID string, cursorID int64) bool {
	if cursorID <= 0 {
		return false
	}
	var count int64
	if err := Current().DB.Model(&db.TableMCPPlanEvent{}).
		Where("user_id = ? AND id <= ?", userID, cursorID).Count(&count).Error; err != nil {
		return true
	}
	return count == 0
}

// planEventLogHasEventsAfter 判定游标之后是否还有事件
// （上游 PlanEventLogService.hasEventsAfter，:352-364）。
func planEventLogHasEventsAfter(userID, cursor, taskID string, includeApplyProgress bool) bool {
	if userID == "" {
		return false
	}
	cursorID, err := planEventLogParseCursor(cursor)
	if err != nil {
		return false
	}
	query := planEventLogQuery(Current().DB, userID, taskID, nil, includeApplyProgress).
		Where("id > ?", cursorID)
	var count int64
	if err := query.Count(&count).Error; err != nil {
		return false
	}
	return count > 0
}

// planEventLogHasWakeEventAfter 判定游标之后是否还有「对 agent 可见」的事件。
//
// 上游的等待由内存 latch 唤醒，只统计 agent 可见事件
// （ChangePlanEventBus.isAgentVisibleEvent：created / step_accepted / deleted 不算）；
// 复刻端是轮询 DB ⇒ 用同样的口径判定「有新事件」。
func planEventLogHasWakeEventAfter(userID, cursor, taskID string, includeApplyProgress bool) bool {
	if userID == "" {
		return false
	}
	cursorID, err := planEventLogParseCursor(cursor)
	if err != nil {
		return false
	}
	ignored := make([]string, 0, len(planEventAgentIgnoredEvents))
	for name := range planEventAgentIgnoredEvents {
		ignored = append(ignored, name)
	}
	query := planEventLogQuery(Current().DB, userID, taskID, nil, includeApplyProgress).
		Where("id > ?", cursorID).
		Where("event NOT IN ?", ignored)
	var count int64
	if err := query.Count(&count).Error; err != nil {
		return false
	}
	return count > 0
}

// planEventLogParseCursor 解析游标
// （上游 PlanEventLogService.parseCursor，:399-427）。
//
// 游标形态 = "e:<kb_mcp_plan_event.id>"；空串 ⇒ 0；非法 ⇒ 报错（文案逐字对齐上游）。
func planEventLogParseCursor(cursor string) (int64, error) {
	trimmed := strings.TrimSpace(cursor)
	if trimmed == "" {
		return 0, nil
	}
	if !strings.HasPrefix(trimmed, "e:") {
		return 0, fmt.Errorf("invalid cursor '%s': expected 'e:<id>'", cursor)
	}
	digits := trimmed[2:]
	if digits == "" {
		return 0, fmt.Errorf("invalid cursor '%s': missing event id", cursor)
	}
	id, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid cursor '%s': event id must be a number", cursor)
	}
	if id < 0 {
		return 0, fmt.Errorf("invalid cursor '%s': negative event id", cursor)
	}
	return id, nil
}

// planEventLogToEventView 构造单条事件的视图
// （上游 PlanEventLogService.toEventView，:429-470）。
func planEventLogToEventView(row db.TableMCPPlanEvent) *planEventKV {
	view := newPlanEventKV()
	view.Put("cursor", "e:"+strconv.FormatInt(row.ID, 10))
	if row.Payload != nil && *row.Payload != "" {
		payload, err := planEventDecodePayload(*row.Payload)
		if err != nil {
			logx.Warn("解析 plan 事件 payload 失败", "id", row.ID, "err", err)
		} else {
			for _, key := range payload.Keys() {
				value, _ := payload.Get(key)
				view.Put(key, value)
			}
		}
	}
	view.PutIfAbsent("eventId", row.EventID)
	view.PutIfAbsent("event", row.Event)
	view.PutIfAbsent("planId", row.PlanID)
	if row.ClientTaskID != nil {
		view.PutIfAbsent("taskId", *row.ClientTaskID)
	}
	view.PutIfAbsent("status", row.Status)
	view.PutIfAbsent("planSeq", row.PlanSeq)
	view.PutIfAbsent("occurredAt", planEventISOInstant(row.CreateTime))
	return view
}

// planEventLogLatestSeq 取该 plan 的最新事件序号
// （等价上游 PlanWaitSubscriptionManager.latestSeq）。
func planEventLogLatestSeq(planID string) int64 {
	if planID == "" {
		return 0
	}
	var row struct {
		MaxSeq int64 `gorm:"column:max_seq"`
	}
	sql := "SELECT COALESCE(MAX(plan_seq), 0) AS max_seq FROM " +
		db.TableMCPPlanEvent{}.TableName() + " WHERE plan_id = ?"
	if err := Current().DB.Raw(sql, planID).Scan(&row).Error; err != nil {
		return 0
	}
	return row.MaxSeq
}

// planEventLogReplay 回放该 plan 在 sinceSeq 之后的事件
// （等价上游 PlanWaitSubscriptionManager.replay，:377-397；缓冲上限 50 条）。
func planEventLogReplay(planID string, sinceSeq int64) []any {
	if planID == "" {
		return []any{}
	}
	var rows []db.TableMCPPlanEvent
	if err := Current().DB.Where("plan_id = ? AND plan_seq > ?", planID, sinceSeq).
		Order("plan_seq ASC").Limit(planEventReplayBufferSize).Find(&rows).Error; err != nil {
		return []any{}
	}
	out := make([]any, 0, len(rows))
	for i := range rows {
		out = append(out, planEventKVToMap(planEventLogToWireView(rows[i])))
	}
	return out
}

// planEventLogToWireView 构造回放载荷
// （等价上游 PlanEvent.toWirePayload：planEvent=true + seq + 流载荷）。
func planEventLogToWireView(row db.TableMCPPlanEvent) *planEventKV {
	view := newPlanEventKV()
	view.Put("planEvent", true)
	view.Put("seq", row.PlanSeq)
	if row.Payload != nil && *row.Payload != "" {
		payload, err := planEventDecodePayload(*row.Payload)
		if err != nil {
			return view
		}
		for _, key := range payload.Keys() {
			value, _ := payload.Get(key)
			view.Put(key, value)
		}
	}
	return view
}

// ---------- 清理 ----------

// planEventLogPurgeBefore 分批删除 create_time 早于 before 的行
// （上游 PlanEventLogService.purgeBefore，:366-397）。
func planEventLogPurgeBefore(before time.Time, batchSize int) int {
	if batchSize <= 0 {
		return 0
	}
	var rows []db.TableMCPPlanEvent
	if err := Current().DB.Where("create_time < ?", before).
		Order("id ASC").Limit(batchSize).Find(&rows).Error; err != nil {
		return 0
	}
	if len(rows) == 0 {
		return 0
	}
	ids := make([]int64, 0, len(rows))
	for i := range rows {
		ids = append(ids, rows[i].ID)
	}
	res := Current().DB.Where("id IN ?", ids).Delete(&db.TableMCPPlanEvent{})
	if res.Error != nil {
		logx.Warn("清理过期 plan 事件失败", "err", res.Error)
		return 0
	}
	return int(res.RowsAffected)
}

// planEventLogCountRows 统计事件总行数（上游 PlanEventLogService.countRows）。
func planEventLogCountRows() int64 {
	var count int64
	if err := Current().DB.Model(&db.TableMCPPlanEvent{}).Count(&count).Error; err != nil {
		return -1
	}
	return count
}

// planEventRetentionDays 取保留天数
// （上游 McpPlanEventCleanupTask.retentionDays，:87-103：只有 [1,30] 才采纳）。
func planEventRetentionDays() int {
	cfg := Current().Conf.LoadMcp()
	if cfg == nil {
		return planEventDefaultRetentionDays
	}
	days := cfg.PlanEventRetentionDays
	if days >= 1 && days <= planEventMaxRetentionDays {
		return days
	}
	return planEventDefaultRetentionDays
}

// planEventMaxPayloadBytes 取 payload 字节上限
// （上游 PlanEventLogService.maxPayloadBytes，:504-519：只有 > 0 才采纳，缺省 16384）。
func planEventMaxPayloadBytes() int {
	cfg := Current().Conf.LoadMcp()
	if cfg == nil {
		return planEventDefaultMaxPayloadBytes
	}
	if cfg.PlanEventMaxPayloadBytes > 0 {
		return cfg.PlanEventMaxPayloadBytes
	}
	return planEventDefaultMaxPayloadBytes
}

// StartPlanEventCleanupWorker 启动 plan 事件清理 worker。
//
// 对齐上游 @Scheduled(fixedDelayString="3600000", initialDelayString="300000")
// （McpPlanEventCleanupTask.java:43-44）：先等首轮、跑一轮、再等下一轮
// （fixedDelay = 上一轮**结束后**再等 1 小时）。
//
// ⚠️ 多实例：上游有 SchedulerLeaderGate 前置判断；复刻端复用本仓的 leader 租约
// （Services.isLeader ⇒ pkg/leader 的 kb_instance_runtime 单槽位），
// 非 leader 实例跳过清理。
func (s *Services) StartPlanEventCleanupWorker() {
	s.goWorker(func(ctx context.Context) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(planEventCleanupInitialDelay):
		}
		for {
			if s.isLeader() {
				s.planEventCleanupRun()
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(planEventCleanupInterval):
			}
		}
	})
}

// planEventCleanupRun 跑一轮清理（上游 McpPlanEventCleanupTask.purgeBefore，:69-84）。
func (s *Services) planEventCleanupRun() {
	retention := planEventRetentionDays()
	before := time.Now().Add(-time.Duration(retention) * 24 * time.Hour)
	total := 0
	for range planEventCleanupMaxBatches {
		deleted := planEventLogPurgeBefore(before, planEventCleanupBatchSize)
		total += deleted
		if deleted < planEventCleanupBatchSize {
			break
		}
	}
	// 上游同一轮里还会刷新 kb_mcp_plan_event_rows 指标（:55-61）；
	// 复刻端没有该指标面，改成把剩余行数写进日志。
	remaining := planEventLogCountRows()
	if total > 0 || remaining >= 0 {
		logx.Info("plan 事件清理完成",
			"deleted", total, "remaining", remaining, "retentionDays", retention)
	}
}

// ---------- 等待者配额 ----------

var (
	planEventWaiterMu    sync.Mutex
	planEventWaiterUsers = map[string]int{}
	planEventWaiterTotal int
)

// planEventWaiterAcquire 申请等待者配额
// （上游 PlanWaitSubscriptionManager.registerScope，:255-270）。
//
// 每用户最多 2 个、全局最多 32 个；超额 ⇒ false（工具侧回 busy=true）。
func planEventWaiterAcquire(userID string) bool {
	planEventWaiterMu.Lock()
	defer planEventWaiterMu.Unlock()
	if planEventWaiterTotal >= planEventMaxWaitersGlobal {
		return false
	}
	if planEventWaiterUsers[userID] >= planEventMaxWaitersPerUser {
		return false
	}
	planEventWaiterUsers[userID]++
	planEventWaiterTotal++
	return true
}

// planEventWaiterRelease 归还等待者配额
// （上游 PlanWaitSubscriptionManager.unregisterScope，:272-278）。
func planEventWaiterRelease(userID string) {
	planEventWaiterMu.Lock()
	defer planEventWaiterMu.Unlock()
	if planEventWaiterUsers[userID] <= 0 {
		return
	}
	planEventWaiterUsers[userID]--
	planEventWaiterTotal--
	if planEventWaiterUsers[userID] == 0 {
		delete(planEventWaiterUsers, userID)
	}
}

// planEventWaiterCount 取当前等待者数（每用户 / 全局）。
func planEventWaiterCount(userID string) (int, int) {
	planEventWaiterMu.Lock()
	defer planEventWaiterMu.Unlock()
	return planEventWaiterUsers[userID], planEventWaiterTotal
}

// ---------- 杂项 ----------

// planEventIsDuplicateKey 判定是否主键冲突（上游 DuplicateKeyException）。
func planEventIsDuplicateKey(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "duplicate") || strings.Contains(msg, "unique constraint")
}

// planEventIsLockConflict 判定是否锁冲突
// （上游 PessimisticLockingFailureException：MySQL 1205 / PG 55P03）。
func planEventIsLockConflict(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{
		"lock wait timeout", "deadlock", "database is locked",
		"database table is locked", "55p03", "lock timeout",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

// planEventUTF16Len 返回字符串的 UTF-16 码元数（对齐 Java String.length()）。
func planEventUTF16Len(s string) int {
	return len(utf16.Encode([]rune(s)))
}

// planEventCut 截断字符串（对齐上游 PlanEventLogService.cut，:285-287）。
func planEventCut(s string, max int) string {
	units := utf16.Encode([]rune(s))
	if len(units) <= max {
		return s
	}
	return string(utf16.Decode(units[:max])) + "...[truncated]"
}

// planEventISOInstant 输出 ISO-8601 时刻
// （对齐上游 DateTimeFormatter.ISO_INSTANT：0 / 3 / 6 / 9 位小数 + Z）。
func planEventISOInstant(t time.Time) string {
	utc := t.UTC()
	base := utc.Format("2006-01-02T15:04:05")
	ns := utc.Nanosecond()
	if ns == 0 {
		return base + "Z"
	}
	frac := strconv.FormatInt(int64(ns), 10)
	frac = strings.Repeat("0", 9-len(frac)) + frac
	switch {
	case ns%1e6 == 0:
		return base + "." + frac[:3] + "Z"
	case ns%1e3 == 0:
		return base + "." + frac[:6] + "Z"
	default:
		return base + "." + frac + "Z"
	}
}
