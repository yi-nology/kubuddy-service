package service

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// 本文件对齐原版集群缓存同步里的三个计算器：
//
//	HealthValueCalculator —— 健康值（0 正常 / 1 异常）
//	PodStatusCalculator   —— Pod 展示状态
//	PodRequestCalculator  —— Pod 资源请求量（CPU millicores / 内存字节）
//
// 以及它们依赖的 KbQuantityUtil（CPU/内存数量解析）。
//
// 落库口径见 SyncTaskFullSyncResource.buildDataEntity：
//
//	events                    → column_1 = type
//	customresourcedefinitions → column_1 = spec.scope, column_2 = status.storedVersions(JSON)
//	pods                      → column_1 = spec.nodeName, column_2 = status.podIP,
//	                            column_3 = Pod 状态, request_cpu_milli / request_memory_byte
//	所有 kind                 → health_value = 健康值

// mcpHealthValue 对齐原 HealthValueCalculator.calculateHealthValue。
//
// 返回 0 = 正常，1 = 异常，2 = 滚动发布进行中；不认识的 kind 一律 0。
//
// ⚠️ 2 是新口径（原版 v4.3.7.3 实测，v4.3.7.1 源码只有 0/1）：
//
//	Deployment 且 spec.paused !== true、
//	Progressing=True && reason=ReplicaSetUpdated（k8s 正在滚动）、
//	且 availableReplicas >= spec.replicas（滚动中新旧副本都够用）⇒ 2。
//	若可用数不足 / Progressing=False / Available=False ⇒ 仍按 1（异常）。
func mcpHealthValue(kind string, obj map[string]any) int {
	if obj == nil || kind == "" {
		return 0
	}
	switch kind {
	case "Deployment":
		if _, ok := mcpMapField(obj, "status"); !ok {
			return 0
		}
		if v, ok := mcpField(obj, "spec.paused"); ok {
			if b, ok2 := v.(bool); ok2 && b {
				return 0
			}
		}
		replicas := mcpIntField(obj, "spec.replicas", 1)
		if replicas <= 0 {
			return 0
		}
		if mcpDeploymentConditionIs(obj, "Progressing", "False") ||
			mcpDeploymentConditionIs(obj, "Available", "False") {
			return 1
		}
		available := mcpIntField(obj, "status.availableReplicas", 0)
		if available < replicas {
			return 1
		}
		if mcpDeploymentProgressingReplicaSetUpdated(obj) {
			return 2
		}
		return 0
	case "StatefulSet":
		if _, ok := mcpMapField(obj, "status"); !ok {
			return 0
		}
		ready := mcpIntField(obj, "status.readyReplicas", 0)
		replicas := mcpIntField(obj, "spec.replicas", 1)
		if ready >= replicas {
			return 0
		}
		return 1
	case "DaemonSet":
		if _, ok := mcpMapField(obj, "status"); !ok {
			return 0
		}
		numberReady := mcpIntField(obj, "status.numberReady", 0)
		desired := mcpIntField(obj, "status.desiredNumberScheduled", 1)
		if numberReady >= desired {
			return 0
		}
		return 1
	case "Pod":
		if _, ok := mcpMapField(obj, "status"); !ok {
			return 0
		}
		phase := mcpStringField(obj, "status.phase", "Unknown")
		if phase == "Running" || phase == "Succeeded" {
			return 0
		}
		return 1
	case "Job":
		if _, ok := mcpMapField(obj, "status"); !ok {
			return 0
		}
		succeeded := mcpIntField(obj, "status.succeeded", 0)
		failed := mcpIntField(obj, "status.failed", 0)
		completions := mcpIntField(obj, "spec.completions", 1)
		if failed > 0 {
			return 1
		}
		if succeeded >= completions {
			return 0
		}
		return 1
	case "CronJob":
		if _, ok := mcpMapField(obj, "status"); !ok {
			return 0
		}
		lastSchedule, ok := mcpField(obj, "status.lastScheduleTime")
		if !ok || lastSchedule == nil {
			return 0
		}
		lastSuccessful, ok := mcpField(obj, "status.lastSuccessfulTime")
		if !ok || lastSuccessful == nil {
			return 1
		}
		return 0
	}
	return 0
}

// mcpDeploymentConditionIs 判断 status.conditions 里 type=<type> 的 status 是否等于 want。
func mcpDeploymentConditionIs(obj map[string]any, condType, want string) bool {
	status, ok := mcpMapField(obj, "status")
	if !ok {
		return false
	}
	list, ok := status["conditions"].([]any)
	if !ok {
		return false
	}
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if t, _ := m["type"].(string); t != condType {
			continue
		}
		if s, _ := m["status"].(string); s == want {
			return true
		}
	}
	return false
}

// mcpDeploymentProgressingReplicaSetUpdated 判断 Progressing=True 且
// reason=ReplicaSetUpdated（k8s 正在滚动发布）。
func mcpDeploymentProgressingReplicaSetUpdated(obj map[string]any) bool {
	status, ok := mcpMapField(obj, "status")
	if !ok {
		return false
	}
	list, ok := status["conditions"].([]any)
	if !ok {
		return false
	}
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if t, _ := m["type"].(string); t != "Progressing" {
			continue
		}
		s, _ := m["status"].(string)
		r, _ := m["reason"].(string)
		return s == "True" && r == "ReplicaSetUpdated"
	}
	return false
}

// mcpPodStatus 对齐原 PodStatusCalculator.calculate。
func mcpPodStatus(obj map[string]any) string {
	if obj == nil {
		return "NotReady"
	}
	if v, ok := mcpField(obj, "metadata.deletionTimestamp"); ok && v != nil {
		return "Terminating"
	}
	status, ok := mcpMapField(obj, "status")
	if !ok {
		return "NotReady"
	}
	phase, _ := status["phase"].(string)
	switch phase {
	case "Pending":
		return "Pending"
	case "Failed":
		return "Failed"
	case "Succeeded":
		return "Succeeded"
	case "Running":
		if mcpPodReady(status) {
			return "Ready"
		}
		return "NotReady"
	}
	return "NotReady"
}

// mcpPodReady 判断 Pod 是否 Ready（conditions 里存在 type=Ready 且 status=True）。
func mcpPodReady(status map[string]any) bool {
	conditions, ok := status["conditions"].([]any)
	if !ok {
		return false
	}
	for _, item := range conditions {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if t, _ := m["type"].(string); t == "Ready" {
			if s, _ := m["status"].(string); s == "True" {
				return true
			}
		}
	}
	return false
}

// mcpPodRequest 对齐原 PodRequestCalculator.calculate。
//
// ok=false 表示原版返回 null（Pod 已 Failed / Succeeded ⇒ 不计请求量）。
func mcpPodRequest(obj map[string]any) (cpuMilli int64, memByte int64, ok bool) {
	if obj == nil {
		return 0, 0, false
	}
	status, _ := mcpMapField(obj, "status")
	phase, _ := status["phase"].(string)
	if phase == "Failed" || phase == "Succeeded" {
		return 0, 0, false
	}
	spec, hasSpec := mcpMapField(obj, "spec")
	if !hasSpec {
		return 0, 0, true
	}
	containersCPU, containersMem := mcpSumContainerRequests(spec["containers"])
	initCPU, initMem := mcpMaxContainerRequests(spec["initContainers"])
	cpuMilli = containersCPU + maxInt64(initCPU, 0) + mcpOverheadCPU(spec["overhead"])
	memByte = containersMem + maxInt64(initMem, 0) + mcpOverheadMemory(spec["overhead"])
	return maxInt64(cpuMilli, 0), maxInt64(memByte, 0), true
}

// mcpSumContainerRequests 累加所有容器的 requests。
func mcpSumContainerRequests(v any) (int64, int64) {
	var cpu, mem int64
	for _, item := range mcpAsList(v) {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		requests := mcpRequestsOf(m)
		if requests == nil {
			continue
		}
		cpu += mcpParseCPUMilli(mcpQuantityString(requests["cpu"]))
		mem += mcpParseMemoryBytes(mcpQuantityString(requests["memory"]))
	}
	return cpu, mem
}

// mcpMaxContainerRequests 取所有容器 requests 的逐项最大值（initContainers 用）。
func mcpMaxContainerRequests(v any) (int64, int64) {
	var cpu, mem int64
	for _, item := range mcpAsList(v) {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		requests := mcpRequestsOf(m)
		if requests == nil {
			continue
		}
		cpu = maxInt64(cpu, mcpParseCPUMilli(mcpQuantityString(requests["cpu"])))
		mem = maxInt64(mem, mcpParseMemoryBytes(mcpQuantityString(requests["memory"])))
	}
	return cpu, mem
}

// mcpRequestsOf 取容器的 resources.requests。
func mcpRequestsOf(container map[string]any) map[string]any {
	resources, ok := container["resources"].(map[string]any)
	if !ok {
		return nil
	}
	requests, ok := resources["requests"].(map[string]any)
	if !ok {
		return nil
	}
	return requests
}

// mcpOverheadCPU 取 Pod overhead 的 CPU millicores。
func mcpOverheadCPU(v any) int64 {
	m, ok := v.(map[string]any)
	if !ok {
		return 0
	}
	return mcpParseCPUMilli(mcpQuantityString(m["cpu"]))
}

// mcpOverheadMemory 取 Pod overhead 的内存字节。
func mcpOverheadMemory(v any) int64 {
	m, ok := v.(map[string]any)
	if !ok {
		return 0
	}
	return mcpParseMemoryBytes(mcpQuantityString(m["memory"]))
}

// mcpAsList 把值当数组用；不是数组则返回空。
func mcpAsList(v any) []any {
	if l, ok := v.([]any); ok {
		return l
	}
	return nil
}

// mcpParseCPUToCores 对齐原 KbQuantityUtil.parseCpuToCores。
func mcpParseCPUToCores(cpu string) float64 {
	if cpu == "" {
		return 0
	}
	var cores float64
	switch {
	case strings.HasSuffix(cpu, "n"):
		v, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimSuffix(cpu, "n")), 64)
		if err != nil {
			return 0
		}
		cores = v / 1.0e9
	case strings.HasSuffix(cpu, "u"):
		v, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimSuffix(cpu, "u")), 64)
		if err != nil {
			return 0
		}
		cores = v / 1000000.0
	case strings.HasSuffix(cpu, "m"):
		v, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimSuffix(cpu, "m")), 64)
		if err != nil {
			return 0
		}
		cores = v / 1000.0
	case strings.HasSuffix(cpu, "k"):
		v, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimSuffix(cpu, "k")), 64)
		if err != nil {
			return 0
		}
		cores = v * 1000.0
	default:
		v, err := strconv.ParseFloat(strings.TrimSpace(cpu), 64)
		if err != nil {
			return 0
		}
		cores = v
	}
	if cores < 0 {
		return 0
	}
	return cores
}

// mcpParseCPUMilli 对齐原 KbQuantityUtil.parseCpuToMillicores。
func mcpParseCPUMilli(cpu string) int64 {
	cores := mcpParseCPUToCores(cpu)
	if cores <= 0 {
		return 0
	}
	return int64(math.Round(cores * 1000.0))
}

// mcpParseMemoryBytes 对齐原 KbQuantityUtil.parseMemoryToBytes。
func mcpParseMemoryBytes(mem string) int64 {
	if mem == "" {
		return 0
	}
	var bytes int64
	switch {
	case strings.HasSuffix(mem, "Ki"):
		bytes = int64(mcpParseFloat(mem, 2) * 1024.0)
	case strings.HasSuffix(mem, "Mi"):
		bytes = int64(mcpParseFloat(mem, 2) * 1048576.0)
	case strings.HasSuffix(mem, "Gi"):
		bytes = int64(mcpParseFloat(mem, 2) * 1073741824.0)
	case strings.HasSuffix(mem, "Ti"):
		bytes = int64(mcpParseFloat(mem, 2) * 1099511627776.0)
	case strings.HasSuffix(mem, "Pi"):
		bytes = int64(mcpParseFloat(mem, 2) * 1125899906842624.0)
	case strings.HasSuffix(mem, "Ei"):
		bytes = int64(mcpParseFloat(mem, 2) * 1152921504606846976.0)
	case strings.HasSuffix(mem, "k"), strings.HasSuffix(mem, "K"):
		bytes = int64(mcpParseFloat(mem, 1) * 1000.0)
	case strings.HasSuffix(mem, "M"):
		bytes = int64(mcpParseFloat(mem, 1) * 1000000.0)
	case strings.HasSuffix(mem, "G"):
		bytes = int64(mcpParseFloat(mem, 1) * 1.0e9)
	case strings.HasSuffix(mem, "T"):
		bytes = int64(mcpParseFloat(mem, 1) * 1.0e12)
	case strings.HasSuffix(mem, "P"):
		bytes = int64(mcpParseFloat(mem, 1) * 1.0e15)
	case strings.HasSuffix(mem, "E"):
		bytes = int64(mcpParseFloat(mem, 1) * 1.0e18)
	default:
		// 原版用 Long.parseLong：只接受整数写法，带小数点会抛异常 ⇒ 返回 0
		v, err := strconv.ParseInt(strings.TrimSpace(mem), 10, 64)
		if err != nil {
			return 0
		}
		bytes = v
	}
	if bytes < 0 {
		return 0
	}
	return bytes
}

// mcpParseFloat 解析去掉 n 个尾缀后的数字；失败返回 0。
func mcpParseFloat(s string, suffixLen int) float64 {
	if len(s) < suffixLen {
		return 0
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(s[:len(s)-suffixLen]), 64)
	if err != nil {
		return 0
	}
	return v
}

// mcpQuantityString 把 JSON 里的数量值转成字符串（对齐 Java String.valueOf）。
func mcpQuantityString(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case bool:
		return strconv.FormatBool(t)
	case float64:
		// Jackson 会把整数解成 Integer/Long ⇒ "1" 而不是 "1.0"
		if t == math.Trunc(t) && math.Abs(t) < 1e15 {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case json.Number:
		return t.String()
	}
	return fmt.Sprintf("%v", v)
}

// mcpField 按 "a.b.c" 取嵌套字段；任一层缺失返回 (nil,false)。
func mcpField(obj map[string]any, path string) (any, bool) {
	parts := strings.Split(path, ".")
	var cur any = obj
	for _, p := range parts {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		v, exists := m[p]
		if !exists {
			return nil, false
		}
		cur = v
	}
	return cur, true
}

// mcpMapField 取嵌套 map 字段。
func mcpMapField(obj map[string]any, path string) (map[string]any, bool) {
	v, ok := mcpField(obj, path)
	if !ok {
		return nil, false
	}
	m, ok := v.(map[string]any)
	return m, ok
}

// mcpStringField 取嵌套字符串字段。
func mcpStringField(obj map[string]any, path, def string) string {
	v, ok := mcpField(obj, path)
	if !ok || v == nil {
		return def
	}
	s, ok := v.(string)
	if !ok {
		return def
	}
	return s
}

// mcpIntField 取嵌套整数字段。
func mcpIntField(obj map[string]any, path string, def int) int {
	v, ok := mcpField(obj, path)
	if !ok || v == nil {
		return def
	}
	switch t := v.(type) {
	case float64:
		return int(t)
	case int:
		return t
	case int64:
		return int(t)
	case json.Number:
		i, err := t.Int64()
		if err != nil {
			return def
		}
		return int(i)
	case string:
		i, err := strconv.Atoi(t)
		if err != nil {
			return def
		}
		return i
	}
	return def
}

// mcpStoredVersionsJSON 取 CRD 的 status.storedVersions 并序列化成 JSON 文本。
//
// 对齐原：List<String> temp = parseWithDefault("status.storedVersions", List.class, null);
// column_2 = writeObjectAsString(temp) —— 缺失时写字符串 "null"（不是 SQL NULL）。
func mcpStoredVersionsJSON(obj map[string]any) string {
	v, ok := mcpField(obj, "status.storedVersions")
	if !ok || v == nil {
		return "null"
	}
	list, ok := v.([]any)
	if !ok {
		return "null"
	}
	parts := make([]string, 0, len(list))
	for _, item := range list {
		parts = append(parts, strconv.Quote(mcpQuantityString(item)))
	}
	return "[" + strings.Join(parts, ",") + "]"
}

// maxInt64 取较大值。
func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
