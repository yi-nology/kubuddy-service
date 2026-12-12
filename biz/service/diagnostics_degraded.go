package service

// ---------------------------------------------------------------------------
// 诊断页「受限同步（degraded）」富化 —— 对齐上游 KuboardSyncDegradedInfoAdvisor。
//
// 上游真相源：
//   - cn/kuboard/diagnostics/DiagnosticsService.java:657-664
//     （buildClusters 里 advisor.of(task, fsyncWatchCacheWindowSeconds) ⇒
//       setDegradedInfo(degradedInfo) / setDegraded(degradedInfo != null) /
//       degradedSince = degradedInfo.getSince() / degradedReason = degradedInfo.getReason()）
//   - cn/kuboard/cluster/model/KuboardSyncDegradedInfoAdvisor.java:22-120
//     （of(task, cacheWindowSeconds) 的判据与 of(true, …) 的字段装配）
//   - cn/kuboard/cluster/task/SyncFeasibility.java:184-186
//     （projectedFullSyncMillis）
//   - cn/kuboard/cluster/model/KuboardSyncDegradedAdvice.java:1-46
//     （advice 的字段序：code / level / actionPath / params）
//   - cn/kuboard/cluster/model/KuboardSyncDegradedInfo.java:6-22
//     （degradedInfo 的字段序）
//
// ⚠️ 判据只有一条：task.sync_degraded != null && != 0 ⇒ 受限同步。
//   上游 advisor.of(task, …) 在 sync_degraded 为空或 0 时返回 null ⇒
//   degradedInfo 为 null ⇒ Jackson NON_NULL ⇒ **字段不出现**；
//   而 degraded 是 (degradedInfo != null) 的布尔 ⇒ **恒出现**（false 也输出）。
//
// ⚠️ 旧库（没有 sync_degraded 列）时上游同样得到 null ⇒ degraded=false；
//   复刻端用同一条判据（列不存在 ⇒ 零值 0 ⇒ 非受限），语义同构。
// ---------------------------------------------------------------------------

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"

	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

// diagSyncConfigPath 是上游 advice 的配置页路径（KuboardSyncDegradedAdvice.SYNC_CONFIG_PATH）。
const diagSyncConfigPath = "/config/systemconfigs?tab=00000000200"

// diagSyncDegradedInfo 复刻 KuboardSyncDegradedInfoAdvisor.of(task, cacheWindowSeconds)。
//
// 非受限同步（sync_degraded 为空或 0）⇒ 返回 nil（对齐上游 degradedInfo 为 null ⇒ 字段不出现）；
// 受限同步 ⇒ 返回按上游字段序装配的 degradedInfo 对象。
func diagSyncDegradedInfo(t *db.TableClusterSyncTask, cacheWindowSeconds int) *orderedmap.Map {
	if t == nil || t.SyncDegraded == 0 {
		return nil
	}
	ev := diagParseDegradedEvidence(t.SyncDegradedEvidence)

	count := t.ObjectCount
	if count <= 0 {
		count = diagEvidenceLong(ev, "objectCount")
	}

	item := newOrderedMap().Put("degraded", true)
	putStr(item, "reason", t.SyncDegradedReason)
	putAny(item, "since", instantPtrFormat(dbInstantPtr(t.SyncDegradedSince)))
	item.Put("objectCount", count)

	// fullSyncCount / longestStableMillis 只在证据里有值时输出（上游是包装类型 ⇒ null 不出现）。
	if v, ok := diagEvidenceInt(ev, "fullSyncCount"); ok {
		item.Put("fullSyncCount", v)
	}
	longestStable, hasLongestStable := diagEvidenceLongOK(ev, "longestStableMillis")
	if hasLongestStable {
		if longestStable < 0 {
			longestStable = 0
		}
		item.Put("longestStableMillis", longestStable)
	}

	lastFullSyncMillis, hasLastFullSync := diagEvidenceLongOK(ev, "lastFullSyncMillis")
	projected, hasProjected := diagEvidenceLongOK(ev, "projectedMillis")
	rowsPerSecond, hasRPS := diagEvidenceDoubleOK(ev, "throughputPerSecond")
	if !hasRPS && count > 0 && hasLastFullSync && lastFullSyncMillis > 0 {
		rowsPerSecond = float64(count) * 1000.0 / float64(lastFullSyncMillis)
		hasRPS = true
	}
	if !hasProjected {
		if v := diagProjectedFullSyncMillis(count, rowsPerSecond, hasRPS); v != nil {
			projected = *v
			hasProjected = true
		}
	}
	fullSyncMillis := int64(0)
	if hasLastFullSync && lastFullSyncMillis > 0 {
		fullSyncMillis = lastFullSyncMillis
	} else if hasProjected {
		fullSyncMillis = projected
	}

	// ⚠️ 字段序对齐上游 KuboardSyncDegradedInfo 的声明序：
	// degraded / reason / since / objectCount / fullSyncCount / longestStableMillis /
	// fullSyncMillis / cacheWindowSeconds / projectedMillis / fullSyncMinutes /
	// longestStableMinutes / advices
	item.Put("fullSyncMillis", fullSyncMillis)
	// cacheWindowSeconds：配置优先，为 0 时回落到证据里的 cacheWindowMillis。
	window := cacheWindowSeconds
	if window <= 0 {
		window = int(math.Round(float64(diagEvidenceLong(ev, "cacheWindowMillis")) / 1000.0))
	}
	item.Put("cacheWindowSeconds", window)
	if hasProjected {
		item.Put("projectedMillis", projected)
	}
	if m, ok := diagRoundMinutes(fullSyncMillis); ok {
		item.Put("fullSyncMinutes", m)
	}
	if hasLongestStable {
		if m, ok := diagRoundMinutes(longestStable); ok {
			item.Put("longestStableMinutes", m)
		}
	}

	item.Put("advices", diagSyncDegradedAdvices(
		count, fullSyncMillis, window, rowsPerSecond, hasRPS, t.K8sAPIGroup, t.K8sResourceName,
	))
	return item
}

// diagProjectedFullSyncMillis 复刻 SyncFeasibility.projectedFullSyncMillis。
func diagProjectedFullSyncMillis(count int64, rowsPerSecond float64, hasRPS bool) *int64 {
	if count <= 0 || !hasRPS || rowsPerSecond <= 0 {
		return nil
	}
	v := int64(math.Round(float64(count) * 1000.0 / rowsPerSecond))
	return &v
}

// diagRoundMinutes 复刻上游 roundMinutes：毫秒 → 分钟（保留 1 位小数），<=0 ⇒ null。
func diagRoundMinutes(millis int64) (float64, bool) {
	if millis <= 0 {
		return 0, false
	}
	return math.Round(float64(millis)/6000.0) / 10.0, true
}

// diagSyncDegradedAdvices 复刻 KuboardSyncDegradedInfoAdvisor.buildAdvices。
//
// 三条 advice 的顺序与上游一致：switchToNocache（必有）→ raiseDbCapacity → switchToPolling。
func diagSyncDegradedAdvices(
	count int64,
	fullSyncMillis int64,
	window int,
	rowsPerSecond float64,
	hasRPS bool,
	apiGroup string,
	resource string,
) []any {
	out := []any{}

	nocache := newOrderedMap().
		Put("code", "switchToNocache").
		Put("level", "recommended").
		Put("actionPath", diagSyncConfigPath)
	nocache.Put("params", newOrderedMap().
		Put("apiGroup", apiGroup).
		Put("resource", resource))
	out = append(out, nocache)

	if hasRPS && rowsPerSecond > 0 && count > 0 && window > 0 {
		requiredRps := int64(math.Ceil(float64(count) / float64(window)))
		if requiredRps < 1 {
			requiredRps = 1
		}
		capacity := newOrderedMap().
			Put("code", "raiseDbCapacity").
			Put("level", "optional")
		capacity.Put("params", newOrderedMap().
			Put("rowsPerSecond", int64(math.Round(rowsPerSecond))).
			Put("requiredRps", requiredRps).
			Put("objectCount", count).
			Put("cacheWindowSeconds", int64(window)))
		out = append(out, capacity)
	}

	if count > 0 && fullSyncMillis > 0 {
		suggested := int64(math.Ceil(float64(fullSyncMillis) * 2.0 / 60000.0))
		if suggested < 5 {
			suggested = 5
		}
		polling := newOrderedMap().
			Put("code", "switchToPolling").
			Put("level", "optional").
			Put("actionPath", diagSyncConfigPath)
		minutes, _ := diagRoundMinutes(fullSyncMillis)
		polling.Put("params", newOrderedMap().
			Put("suggestedIntervalMinutes", suggested).
			Put("fullSyncMinutes", minutes).
			Put("apiGroup", apiGroup).
			Put("resource", resource))
		out = append(out, polling)
	}

	return out
}

// diagParseDegradedEvidence 复刻上游 parseEvidence：把 sync_degraded_evidence 的
// JSON 文本解析成键值表；解析失败 ⇒ 空表（按无证据处理）。
func diagParseDegradedEvidence(raw *string) map[string]any {
	out := map[string]any{}
	if raw == nil {
		return out
	}
	text := strings.TrimSpace(*raw)
	if text == "" {
		return out
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		return out
	}
	for k, v := range parsed {
		out[k] = v
	}
	return out
}

// diagEvidenceLongOK 复刻上游 nullableLong：Number 或可解析的 String 才算数。
func diagEvidenceLongOK(ev map[string]any, key string) (int64, bool) {
	v, ok := ev[key]
	if !ok || v == nil {
		return 0, false
	}
	switch t := v.(type) {
	case float64:
		return int64(t), true
	case int64:
		return t, true
	case int:
		return int64(t), true
	case json.Number:
		n, err := t.Int64()
		if err != nil {
			return 0, false
		}
		return n, true
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(t), 10, 64)
		if err != nil {
			return 0, false
		}
		return n, true
	default:
		return 0, false
	}
}

// diagEvidenceLong 复刻上游 longValue：取不到 ⇒ 0。
func diagEvidenceLong(ev map[string]any, key string) int64 {
	v, _ := diagEvidenceLongOK(ev, key)
	return v
}

// diagEvidenceInt 复刻上游 intValue：Number 或可解析的 String 才算数。
func diagEvidenceInt(ev map[string]any, key string) (int32, bool) {
	v, ok := diagEvidenceLongOK(ev, key)
	if !ok {
		return 0, false
	}
	return int32(v), true
}

// diagEvidenceDoubleOK 复刻上游 nullableDouble：Number 或可解析的 String 才算数。
func diagEvidenceDoubleOK(ev map[string]any, key string) (float64, bool) {
	v, ok := ev[key]
	if !ok || v == nil {
		return 0, false
	}
	switch t := v.(type) {
	case float64:
		return t, true
	case int64:
		return float64(t), true
	case int:
		return float64(t), true
	case json.Number:
		f, err := t.Float64()
		if err != nil {
			return 0, false
		}
		return f, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		if err != nil {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}
