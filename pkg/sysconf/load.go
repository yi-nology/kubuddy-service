package sysconf

// load.go —— 系统配置的统一装载管线（13 条 Load* / Default* 共用一条路径）。
//
// 管线（顺序即语义，逐条对齐原版 Jackson + Java 字段初始化器）：
//
//	1. core/config FillDefaults   —— 把 default tag 当**字段初始化器**填进零值字段
//	   （对齐 Java：private int x = 3; 在反序列化前就已生效）；
//	2. preseed                    —— tag 表达不了的复合默认值（数组/嵌套对象/
//	   原样 JSON 文本，例如 ConfigAudit 的规则集）；
//	3. encoding/json Unmarshal    —— 行值覆盖：显式键（**含显式零值/false**）
//	   胜出，未知键忽略，重复键后者胜（与 Jackson 同形）；
//	4. postSeed                   —— 指针 / 空切片 / 空 map 的默认值，以及
//	   显式 null 的嵌套对象复原（保持原 Load* 的防御语义）。
//
// ⚠️ 为什么不用 core/config.Unmarshal 解码行值（只借它的 FillDefaults）：
//
//   - core 的解码器是 YAML（yaml.v3），字段键按 yaml tag / 小写字段名匹配；
//     系统配置的键是 Jackson 的 camelCase（json tag）⇒ oidcIssuerUri 这类
//     键会整条失配（字段永远拿默认值）。
//   - YAML 与 Jackson 的标量规则不同：1.0 进 int 字段——YAML 报错、Jackson
//     截断为 1；重复键——YAML 报错、Jackson 后者胜；空串的布尔语义也不同。
//     数据库里的值是**历史行**（可能被手工改过），不能假设严格 JSON。
//   ⇒ 解码保持 encoding/json（与 Jackson 逐项同形），core/config 只承担语义
//     中立的那一段：default tag → 字段初始化器。

import (
	"encoding/json"
	"fmt"

	coreconfig "github.com/oekit/core/config"
)

// decodeSystemConfig 按管线的 1→4 步装载；raw 为 nil 表示只要默认值。
func decodeSystemConfig[T any](raw []byte, dst *T, preseed func(*T), postSeed func(*T)) error {
	if err := coreconfig.FillDefaults(dst); err != nil {
		return fmt.Errorf("填充默认值: %w", err)
	}
	if preseed != nil {
		preseed(dst)
	}
	if raw != nil {
		if err := json.Unmarshal(raw, dst); err != nil {
			return err
		}
	}
	if postSeed != nil {
		postSeed(dst)
	}
	return nil
}

// loadSystemConfig 读取配置行并装载到 dst；行不存在返回 (false, nil)。
// 错误文案沿用历史口径（「解析系统配置 <name>: …」），调用方渲染不变。
func loadSystemConfig[T any](s *Store, name string, dst *T, preseed func(*T), postSeed func(*T)) (bool, error) {
	raw, ok, err := s.GetRaw(name)
	if err != nil || !ok {
		return ok, err
	}
	if err := decodeSystemConfig(raw, dst, preseed, postSeed); err != nil {
		return false, fmt.Errorf("解析系统配置 %s: %w", name, err)
	}
	return true, nil
}

// mustDecodeDefaults 装载纯默认值（无行值）。tag 写错属**编程错误**：
// 与 regexp.MustCompile 同口径 fail-fast——单测会在 CI 先炸，生产不会静默降级成
// 「少一半默认值」的响应体。
func mustDecodeDefaults[T any](dst *T, preseed func(*T), postSeed func(*T)) *T {
	if err := decodeSystemConfig(nil, dst, preseed, postSeed); err != nil {
		panic("sysconf: 默认值装载失败: " + err.Error())
	}
	return dst
}
