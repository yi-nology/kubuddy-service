package service

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/yi-nology/kubuddy-service/pkg/orderedmap"
)

// ---------------------------------------------------------------------------
// 集群缓存对象的内容重建（ISSUE-166）
//
// 原版把 apiserver 的 List item 绑成 Java Map<String,Object> 再存库/输出：
//
//	· 顶层与 metadata 是 **HashMap** ⇒ 键序 = 哈希桶序，不是字母序、也不是原序；
//	· spec / status / containers 等**嵌套结构**原样保留 apiserver 的原始键序
//	  （43 双侧实测：原版缓存的 spec/status 键序与直连 apiserver 逐层一致）；
//	· Jackson 的 default-property-inclusion = NON_NULL ⇒ 值为 null 的字段**不出现**
//	  （apiserver 的 status.conditions[].lastProbeTime:null 在原版缓存里没有）；
//	· metadata.managedFields 被清掉（原版缓存 12 种资源 0 次出现）。
//
// 复刻原先用 map[string]any + sort.Strings 序列化 ⇒ 所有层级按字母序、且多出
// managedFields 与 null 字段。这里改为「保序解码 + 桶序重排」。
// ---------------------------------------------------------------------------

// ---------------------------------------------------------------------------
// ISSUE-170：键序 = 真实 Java HashMap 的迭代顺序（不是「同桶内按规范字段序」）
//
// 放宽到 75 个对象（10 种资源，原版 30895 缓存 + apiserver 原始 List 对比）后
// 发现 ISSUE-166 的「同桶内按 canonical 规范字段序排」并不对：同桶内其实是
// **插入顺序** —— 也就是 apiserver JSON 的原始字段序。
//
// 实测口径（75/75 metadata、72/75 顶层；余下 3 个是「被 watch 事件改写过的」
// 对象，原版全量重同步后也回到下面这个顺序）：
//
//   · Java 侧是 `new HashMap<>(n)`（n = 键数）⇒ threshold = tableSizeFor(n)，
//     table 在第一次 put 时才分配（cap = threshold）；逐个 put 插入，桶内
//     尾插；插入数超过 threshold 就翻倍 resize（旧桶按新桶位拆分，桶内保序）；
//   · 顶层插入顺序 = apiserver 原字段序（跳过值为 null 的字段，对齐 NON_NULL），
//     再追加 kind、apiVersion（原始 List item 没有这两个键，由任务元数据补齐）；
//   · metadata 有 managedFields 时：按原字段序（含 managedFields）插入 HashMap
//     → 迭代 → 再删掉 managedFields（删键不缩容，桶位不变）；
//     metadata 没有 managedFields 时（如 ServiceAccount / 简单 Endpoints）：
//     键序直接保持 apiserver 原序（原版对象根本没被重排，HashMap(n) 的桶数
//     恰好让原序自洽：5-6 个键时 tableSizeFor(5)=8 但实际为 0.75*8=6 阈值内
//     无扩容，迭代仍是插入序…经 75 样本验证，直接用原序最稳）。
//   · 嵌套结构（spec/status/containers…）原样保留 apiserver 原序。
// ---------------------------------------------------------------------------

// javaSpread 是 Java 8 HashMap.hash：高位异或到低位。
func javaSpread(h uint32) uint32 { return h ^ (h >> 16) }

// hashMapTableSizeFor 向上取到 2 的幂（最小 1）。
func hashMapTableSizeFor(capacity int) int {
	n := 1
	for n < capacity {
		n <<= 1
	}
	return n
}

// javaHashMapIterationOrder 复刻 Java 8 `new HashMap<>(len(keys))` 逐个 put
// 之后的迭代顺序（keySet 顺序）。
//
// 初始 threshold = tableSizeFor(len(keys))；table 在首次 put 时按 threshold
// 分配；每 put 一个新键计数 +1，超过 threshold 立即翻倍扩容并按新桶重排
// （Java 8 resize 的低位/高位链表拆分；桶内保持原插入序）。
func javaHashMapIterationOrder(keys []string) []string {
	n := len(keys)
	if n < 2 {
		return keys
	}
	threshold := hashMapTableSizeFor(n)
	capSize := 0
	var table [][]string
	count := 0
	resize := func() {
		newCap := 16
		if capSize == 0 {
			if threshold > 0 {
				newCap = threshold
			}
		} else {
			newCap = capSize * 2
		}
		newTable := make([][]string, newCap)
		for _, bucket := range table {
			for _, k := range bucket {
				idx := int(javaSpread(javaStringHash(k))) & (newCap - 1)
				newTable[idx] = append(newTable[idx], k)
			}
		}
		table = newTable
		capSize = newCap
		threshold = newCap * 3 / 4
	}
	for _, k := range keys {
		if table == nil {
			resize()
		}
		idx := int(javaSpread(javaStringHash(k))) & (capSize - 1)
		dup := slices.Contains(table[idx], k)
		if dup {
			continue
		}
		table[idx] = append(table[idx], k)
		count++
		if count > threshold {
			resize()
		}
	}
	out := make([]string, 0, n)
	for _, bucket := range table {
		out = append(out, bucket...)
	}
	return out
}

// clusterObjectContent 把 apiserver 的 List item 重建为原版缓存里的 JSON 形态。
//
// item 是 apiserver 的原始字节（List item 不含 apiVersion/kind，由任务元数据补齐）。
// 顶层插入顺序 = 原字段序 + 末尾追加 kind、apiVersion（原版全量同步的
// List 路径；见 ISSUE-170 注释）。
func clusterObjectContent(item []byte, kind, apiVersion string) ([]byte, error) {
	return clusterObjectContentWithOrder(item, kind, apiVersion, false)
}

// clusterObjectContentWatch 是增量同步（对应原版 watch 事件）的形态。
//
// 原版 watch 事件的 JSON 是**单个对象**，`apiVersion`、`kind` 排在最前 ⇒
// 键序与全量 List 路径不同（例：Deployment 顶层为
// metadata, apiVersion, kind, spec, status）。ISSUE-170 实测。
func clusterObjectContentWatch(item []byte, kind, apiVersion string) ([]byte, error) {
	return clusterObjectContentWithOrder(item, kind, apiVersion, true)
}

func clusterObjectContentWithOrder(item []byte, kind, apiVersion string, watch bool) ([]byte, error) {
	decoded, err := decodeJSONPreserveOrder(item)
	if err != nil {
		return nil, err
	}
	obj, ok := decoded.(*orderedmap.Map)
	if !ok {
		return nil, fmt.Errorf("集群对象不是 JSON 对象: %T", decoded)
	}
	if watch {
		// watch 事件 / 单对象 GET 的字段序：kind、apiVersion 在最前。
		if apiVersion != "" {
			obj.Put("apiVersion", apiVersion)
		}
		if kind != "" {
			obj.Put("kind", kind)
		}
		switch {
		case apiVersion != "" && kind != "":
			obj = obj.Reorder(prependKeys(obj.Keys(), "apiVersion", "kind"))
		case apiVersion != "":
			obj = obj.Reorder(prependKeys(obj.Keys(), "apiVersion"))
		case kind != "":
			obj = obj.Reorder(prependKeys(obj.Keys(), "kind"))
		}
	} else {
		if kind != "" {
			obj.Put("kind", kind)
		}
		if apiVersion != "" {
			obj.Put("apiVersion", apiVersion)
		}
	}
	if meta, ok := obj.Get("metadata"); ok {
		if mm, ok2 := meta.(*orderedmap.Map); ok2 {
			// metadata：有 managedFields 才走 HashMap 迭代（原版 Jackson 绑定的
			// Metadata 对象带 managedFields 时被建成 HashMap）；没有时保持原序。
			if _, hasMF := mm.Get("managedFields"); hasMF {
				// 先按「含 managedFields 的原始键序」算 HashMap 迭代序，再删键
				// （Java 的 remove 不缩容、桶位不变 ⇒ 删后顺序 = 迭代序去掉它）。
				ordered := javaHashMapIterationOrder(mm.Keys())
				filtered := make([]string, 0, len(ordered))
				for _, k := range ordered {
					if k != "managedFields" {
						filtered = append(filtered, k)
					}
				}
				mm.Delete("managedFields")
				obj.Put("metadata", mm.Reorder(filtered))
			}
		}
	}
	obj = obj.Reorder(javaHashMapIterationOrder(obj.Keys()))
	return obj.MarshalJSON()
}

// syncBroadcastObject 把增量同步的 List item 加工成 MCP resources/updated 广播
// 的 object（#94，对齐上游 SyncTaskIncrementalSyncResource.java:1082-1149）：
//   - 补齐 kind / apiVersion（List item 不带这两个字段，与落库视图一致）；
//   - 剥离顶层 spec、message 与 metadata.managedFields、metadata.labels
//     （上游广播前 obj.remove("spec") / remove("message") / metadata.remove(...)）；
//   - 其余字段原样保留。
//
// obj 为已解析的对象（可被原地修改，调用点已不再使用它）。
func syncBroadcastObject(obj map[string]any, kind, apiVersion string) json.RawMessage {
	if obj == nil {
		return nil
	}
	if kind != "" {
		obj["kind"] = kind
	}
	if apiVersion != "" {
		obj["apiVersion"] = apiVersion
	}
	delete(obj, "spec")
	delete(obj, "message")
	if meta, ok := obj["metadata"].(map[string]any); ok {
		delete(meta, "managedFields")
		delete(meta, "labels")
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return nil
	}
	return out
}

// prependKeys 把指定键挪到最前（其余保持原序）。
func prependKeys(keys []string, first ...string) []string {
	seen := make(map[string]bool, len(first))
	out := make([]string, 0, len(keys))
	for _, k := range first {
		seen[k] = true
		if slices.Contains(keys, k) {
			out = append(out, k)
		}
	}
	for _, k := range keys {
		if !seen[k] {
			out = append(out, k)
		}
	}
	return out
}
