package service

import (
	"encoding/json"
	"testing"
)

// TestDecodeJSONPreserveOrderKeepsKeyOrder 钉住「键序 = 输入顺序」。
//
// 上游真相源：cn/kuboard/cluster/cache/MetricsServerController.java:270-306
// （proxy 原样透传；Jackson 绑定 Map<String,Object> ⇒ LinkedHashMap 保序）。
// 反例（修复前）：json.Unmarshal 到 any 后键序变成字母序
// apiVersion→items→kind→metadata。
func TestDecodeJSONPreserveOrderKeepsKeyOrder(t *testing.T) {
	in := `{"apiVersion":"v1","kind":"NodeList","metadata":{"resourceVersion":"1"},"items":[]}`
	assertRoundTrip(t, in)
}

// TestDecodeJSONPreserveOrderNesting 钉住嵌套对象/数组/标量与数字字面量。
func TestDecodeJSONPreserveOrderNesting(t *testing.T) {
	for _, in := range []string{
		`{"z":1,"a":2}`,
		`{"m":[{"y":1,"x":2},3.25,"s",true,null]}`,
		`{"big":12345678901234567890}`,
		`{"nested":{"c":1,"b":{"z":9,"y":8},"a":[]}}`,
		`[]`,
		`{}`,
		`"str"`,
		`null`,
		`123`,
	} {
		assertRoundTrip(t, in)
	}
}

// TestDecodeJSONPreserveOrderBadJSON 坏 JSON 必须报错（不能静默成空对象）。
func TestDecodeJSONPreserveOrderBadJSON(t *testing.T) {
	for _, in := range []string{"not-json", `{"a":`, ""} {
		if _, err := decodeJSONPreserveOrder([]byte(in)); err == nil {
			t.Fatalf("期望报错，实得成功: %q", in)
		}
	}
}

// assertRoundTrip 断言「解析 → 序列化」逐字节还原输入。
func assertRoundTrip(t *testing.T, in string) {
	t.Helper()
	v, err := decodeJSONPreserveOrder([]byte(in))
	if err != nil {
		t.Fatalf("解析失败 %s: %v", in, err)
	}
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("序列化失败 %s: %v", in, err)
	}
	if string(out) != in {
		t.Fatalf("往返不一致\nwant: %s\n got: %s", in, out)
	}
}
