package service

import (
	"fmt"
	"sort"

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

// javaHashMapTopCanonical 是顶层键的**桶内插入次序**（未知键排最后）。
// 与前端 detailYaml.ts 的 JAVA_HASH_CANONICAL_TOP 同源（Kubernetes 对象规范字段序，
// kind/apiVersion 在 List item 里是后补的 ⇒ 排最后）。
var javaHashMapTopCanonical = []string{
	"metadata",
	"spec",
	"data",
	"binaryData",
	"status",
	"immutable",
	"type",
	"stringData",
	"secrets",
	"imagePullSecrets",
	"automountServiceAccountToken",
	"rules",
	"roleRef",
	"subjects",
	"items",
	"template",
	"parameters",
	"webhooks",
	"replicas",
	"selector",
	"strategy",
	"minReadySeconds",
	"revisionHistoryLimit",
	"paused",
	"progressDeadlineSeconds",
	"suspend",
	"jobTemplate",
	"schedule",
	"concurrencyPolicy",
	"startingDeadlineSeconds",
	"successfulJobsHistoryLimit",
	"failedJobsHistoryLimit",
	"kind",
	"apiVersion",
}

// javaHashMapMetadataCanonical 是 metadata 键的桶内插入次序。
var javaHashMapMetadataCanonical = []string{
	"name",
	"generateName",
	"namespace",
	"selfLink",
	"uid",
	"resourceVersion",
	"generation",
	"creationTimestamp",
	"deletionTimestamp",
	"deletionGracePeriodSeconds",
	"labels",
	"annotations",
	"ownerReferences",
	"finalizers",
	"managedFields",
}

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

// javaHashMapKeyOrder 按 Java HashMap 的桶序重排一组键。
//
// 桶数 = tableSizeFor(size*4/3+1)（HashMap(Map) 构造时的扩容口径）；
// 同一桶内按 canonical 的次序，canonical 里没有的键按原位置排在其后。
func javaHashMapKeyOrder(keys, canonical []string) []string {
	if len(keys) < 2 {
		return keys
	}
	capSize := hashMapTableSizeFor(len(keys)*4/3 + 1)
	rank := func(k string) int {
		for i, c := range canonical {
			if c == k {
				return i
			}
		}
		return len(canonical)
	}
	pos := make(map[string]int, len(keys))
	for i, k := range keys {
		pos[k] = i
	}
	out := make([]string, len(keys))
	copy(out, keys)
	sort.SliceStable(out, func(i, j int) bool {
		bi := javaSpread(javaStringHash(out[i])) & uint32(capSize-1)
		bj := javaSpread(javaStringHash(out[j])) & uint32(capSize-1)
		if bi != bj {
			return bi < bj
		}
		ri, rj := rank(out[i]), rank(out[j])
		if ri != rj {
			return ri < rj
		}
		return pos[out[i]] < pos[out[j]]
	})
	return out
}

// clusterObjectContent 把 apiserver 的 List item 重建为原版缓存里的 JSON 形态。
//
// item 是 apiserver 的原始字节（List item 不含 apiVersion/kind，由任务元数据补齐）。
func clusterObjectContent(item []byte, kind, apiVersion string) ([]byte, error) {
	decoded, err := decodeJSONPreserveOrder(item)
	if err != nil {
		return nil, err
	}
	obj, ok := decoded.(*orderedmap.Map)
	if !ok {
		return nil, fmt.Errorf("集群对象不是 JSON 对象: %T", decoded)
	}
	if kind != "" {
		obj.Put("kind", kind)
	}
	if apiVersion != "" {
		obj.Put("apiVersion", apiVersion)
	}
	if meta, ok := obj.Get("metadata"); ok {
		if mm, ok2 := meta.(*orderedmap.Map); ok2 {
			mm.Delete("managedFields")
			obj.Put("metadata", mm.Reorder(javaHashMapKeyOrder(mm.Keys(), javaHashMapMetadataCanonical)))
		}
	}
	obj = obj.Reorder(javaHashMapKeyOrder(obj.Keys(), javaHashMapTopCanonical))
	return obj.MarshalJSON()
}
