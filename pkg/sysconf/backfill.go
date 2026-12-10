package sysconf

// 系统配置默认值回填（幂等迁移）。
//
// 背景（2026-12-10，43 环境实测）：kb_system_config 的行是「首次启动写库」那一刻
// 的默认值快照。此后代码里的默认值不断长出新键（4.3.5.0 起的 degrade* /
// fsyncWatch* / isyncReconcile* 系列，以及 cacheResources 里的 nodes），而
// GetOrCreate 的语义是「有行就保留、只补缺失」——**已有行永远不会被补上新键**。
//
// 可复现后果：
//   · GET /api/config.kuboard.cn/v4/system-config/00000000200 只回 11 个键
//     （原版 4.3.7.x 回 43 个）⇒ 配置页看不到、改不了这些开关；
//   · 备份快照 spec.systemConfigs[].data 跟着丢字段；
//   · 诊断/能力门按 cacheResources 判定同步类型时看不到 nodes。
//
// 这里做一次**只补缺失**的回填：
//
//  1. 存储里已有的键（含用户改过的值）一律不动，且**按原文透传**——不整体
//     反序列化再编码，避免把用户手工写过的 JSON（含顺序、空白、精度）洗一遍；
//  2. 只追加「默认值里有、存储里没有」的顶层键，追加顺序 = 默认值的声明顺序；
//  3. cacheResources 是数组，按 (apiGroup, resource) 判重：缺哪项就插回它在
//     默认清单里的位置（nodes 是第 3 项，与 syncTypeOf 的展示顺序一致）；
//  4. 检测不到缺键 ⇒ 不写库 ⇒ 每次启动重复执行都是空操作。

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// backfillTargets 登记「有完整默认 JSON、且存量行可能落后于代码」的配置项。
//
// 目前只有 ConfigClusterSync：v4.3.5.0 ~ v4.3.7.1 之间它的默认键从 11 个长到 45 个
// （degrade*/fsyncWatch*/isyncReconcile* 与 cacheResources.nodes）。
// 其余配置项的键集合自首版起未变，无需登记。
var backfillTargets = []struct {
	Name    string
	Default string
}{
	{"ConfigClusterSync", defaultConfigClusterSync},
}

// BackfillChange 记录一次回填的结果（启动日志与测试断言用）。
type BackfillChange struct {
	Name            string
	AddedKeys       []string
	AddedCacheItems []string // cacheResources 里补回的条目，形如 "nodes"
}

// changed 报告本次是否真的改写了行。
func (c BackfillChange) changed() bool {
	return len(c.AddedKeys) > 0 || len(c.AddedCacheItems) > 0
}

// BackfillConfigDefaults 把缺失的默认键补进已有配置行。
//
// 返回**实际发生改写**的条目；行不存在或无需补齐时返回空切片。
// 失败不阻断启动的语义由调用方决定（main 里只告警）。
func BackfillConfigDefaults(d *gorm.DB) ([]BackfillChange, error) {
	if d == nil {
		return nil, nil
	}
	var out []BackfillChange
	for _, t := range backfillTargets {
		var row db.TableSystemConfig
		// 多版本行并存时取当前生效那条（is_current=1 排前面）。
		err := d.Where("name = ?", t.Name).Order("is_current DESC").Limit(1).Find(&row).Error
		if err != nil {
			return out, fmt.Errorf("读取系统配置 %s: %w", t.Name, err)
		}
		if row.ID == "" {
			// 行不存在：GetOrCreate 首次启动会按**完整默认值**建行，这里无事可做。
			continue
		}
		merged, change, err := mergeMissingConfigKeys(row.Value, t.Default)
		if err != nil {
			return out, fmt.Errorf("合并系统配置 %s: %w", t.Name, err)
		}
		if !change.changed() {
			continue
		}
		if merged != row.Value {
			if err := d.Model(&db.TableSystemConfig{}).Where("id = ?", row.ID).
				Update("value", merged).Error; err != nil {
				return out, fmt.Errorf("回填系统配置 %s: %w", t.Name, err)
			}
		}
		change.Name = t.Name
		out = append(out, change)
	}
	return out, nil
}

// jsonKV 是保序 JSON 对象的一项：值保留原始字节。
type jsonKV struct {
	Key string
	Raw json.RawMessage
}

// mergeMissingConfigKeys 只补缺失键，返回合并后的 JSON 与变更清单。
func mergeMissingConfigKeys(stored, defaults string) (string, BackfillChange, error) {
	var change BackfillChange
	storedKVs, err := parseOrderedObject([]byte(stored))
	if err != nil {
		return "", change, fmt.Errorf("解析存储值: %w", err)
	}
	defaultKVs, err := parseOrderedObject([]byte(defaults))
	if err != nil {
		return "", change, fmt.Errorf("解析默认值: %w", err)
	}
	index := make(map[string]int, len(storedKVs))
	for i, kv := range storedKVs {
		index[kv.Key] = i
	}
	for _, kv := range defaultKVs {
		pos, ok := index[kv.Key]
		if !ok {
			// 缺键：按默认值的声明顺序追加到末尾，值用默认值原文。
			storedKVs = append(storedKVs, kv)
			index[kv.Key] = len(storedKVs) - 1
			change.AddedKeys = append(change.AddedKeys, kv.Key)
			continue
		}
		// cacheResources：元素级补齐（只加缺的，不动已有条目）。
		if kv.Key == "cacheResources" {
			merged, added, err := mergeCacheResourceItems(storedKVs[pos].Raw, kv.Raw)
			if err != nil {
				return "", change, fmt.Errorf("合并 cacheResources: %w", err)
			}
			if len(added) > 0 {
				storedKVs[pos].Raw = merged
				change.AddedCacheItems = added
			}
		}
	}
	if !change.changed() {
		return stored, change, nil
	}
	return string(encodeObject(storedKVs)), change, nil
}

// mergeCacheResourceItems 按 (apiGroup, resource) 判重，把默认清单里缺失的条目
// 插回**它在默认清单中的位置**（保持与原版一致的展示顺序）。
func mergeCacheResourceItems(storedRaw, defaultRaw json.RawMessage) (json.RawMessage, []string, error) {
	var storedItems, defaultItems []json.RawMessage
	if err := json.Unmarshal(storedRaw, &storedItems); err != nil {
		// 存储值不是数组（历史手工写坏）：不猜语义，原样保留。
		return storedRaw, nil, nil
	}
	if err := json.Unmarshal(defaultRaw, &defaultItems); err != nil {
		return nil, nil, fmt.Errorf("默认 cacheResources 不是数组: %w", err)
	}
	present := make(map[string]bool, len(storedItems))
	for _, item := range storedItems {
		key, ok := cacheItemKey(item)
		if ok {
			present[key] = true
		}
	}
	var added []string
	for i, item := range defaultItems {
		key, ok := cacheItemKey(item)
		if !ok || present[key] {
			continue
		}
		at := min(i, len(storedItems))
		storedItems = append(storedItems, nil)
		copy(storedItems[at+1:], storedItems[at:])
		storedItems[at] = item
		present[key] = true
		added = append(added, key)
	}
	if len(added) == 0 {
		return storedRaw, nil, nil
	}
	return encodeArray(storedItems), added, nil
}

// cacheItemKey 返回 "apiGroup/resource"（缺失字段时 ok=false，跳过该条目）。
func cacheItemKey(raw json.RawMessage) (string, bool) {
	var item struct {
		APIGroup string `json:"apiGroup"`
		Resource string `json:"resource"`
	}
	if err := json.Unmarshal(raw, &item); err != nil || item.Resource == "" {
		return "", false
	}
	return item.APIGroup + "/" + item.Resource, true
}

// parseOrderedObject 按出现顺序解析 JSON 对象，值保留原始字节（不做反序列化-再编码）。
func parseOrderedObject(data []byte) ([]jsonKV, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, errors.New("不是 JSON 对象")
	}
	var out []jsonKV
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := kt.(string)
		if !ok {
			return nil, errors.New("键不是字符串")
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		out = append(out, jsonKV{Key: key, Raw: raw})
	}
	if _, err := dec.Token(); err != nil { // 消费 '}'
		return nil, err
	}
	return out, nil
}

// encodeObject 把保序键值对写回 JSON 对象文本（值按原文拼贴）。
func encodeObject(kvs []jsonKV) []byte {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, kv := range kvs {
		if i > 0 {
			buf.WriteByte(',')
		}
		kb, _ := json.Marshal(kv.Key)
		buf.Write(kb)
		buf.WriteByte(':')
		buf.Write(kv.Raw)
	}
	buf.WriteByte('}')
	return buf.Bytes()
}

// encodeArray 把原始数组元素拼回 JSON 数组文本。
func encodeArray(items []json.RawMessage) json.RawMessage {
	var buf bytes.Buffer
	buf.WriteByte('[')
	for i, item := range items {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.Write(item)
	}
	buf.WriteByte(']')
	return buf.Bytes()
}
