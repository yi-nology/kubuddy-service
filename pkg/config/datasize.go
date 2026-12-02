package config

import (
	"fmt"
	"strconv"
	"strings"
)

// ParseDataSizeBytes 解析 Spring 的 DataSize 字面量（对齐上游
// DiagnosticsService.parseMaxHttpRequestHeaderSize 用的
// org.springframework.util.unit.DataSize.parse）。
//
// 上游语义（Spring DataSize）：
//
//   - 纯数字 ⇒ 字节数（"32768" ⇒ 32768）；
//   - 可选 1~2 位字母后缀（大小写不敏感）：B/K/M/G/T/P 与 KB/MB/GB/TB/PB 等价；
//   - 单位按 1024 进位（KB=1024、MB=1024²、GB=1024³、TB=1024⁴、PB=1024⁵）；
//   - 数字为空 / 非法 / 后缀不认识 ⇒ 抛 IllegalArgumentException
//     ⇒ 上游记 warn 并把该字段置 null（诊断快照里 maxRequestHeaderBytes 缺席）。
func ParseDataSizeBytes(s string) (int64, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return 0, fmt.Errorf("不是一个合法的数据大小: %s", s)
	}
	i := 0
	if trimmed[i] == '+' || trimmed[i] == '-' {
		i++
	}
	digitStart := i
	for i < len(trimmed) && trimmed[i] >= '0' && trimmed[i] <= '9' {
		i++
	}
	if digitStart == i {
		return 0, fmt.Errorf("不是一个合法的数据大小: %s", s)
	}
	num, err := strconv.ParseInt(trimmed[:i], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("不是一个合法的数据大小: %s", s)
	}
	mult, ok := dataSizeSuffix(trimmed[i:])
	if !ok {
		return 0, fmt.Errorf("未知的数据大小单位: %s", s)
	}
	return num * mult, nil
}

// dataSizeSuffix 把后缀映射成字节倍数。
func dataSizeSuffix(suffix string) (int64, bool) {
	switch strings.ToUpper(suffix) {
	case "", "B":
		return 1, true
	case "K", "KB":
		return 1024, true
	case "M", "MB":
		return 1024 * 1024, true
	case "G", "GB":
		return 1024 * 1024 * 1024, true
	case "T", "TB":
		return 1024 * 1024 * 1024 * 1024, true
	case "P", "PB":
		return 1024 * 1024 * 1024 * 1024 * 1024, true
	}
	return 0, false
}
