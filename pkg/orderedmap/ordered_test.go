package orderedmap

import (
	"bytes"
	"encoding/json"
	"testing"
)

func legacyMarshalNoEscape(v any) ([]byte, error) {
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

func legacyMarshal(m *Map) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range m.keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		kb, err := legacyMarshalNoEscape(k)
		if err != nil {
			return nil, err
		}
		buf.Write(kb)
		buf.WriteByte(':')
		vb, err := legacyMarshalNoEscape(m.vals[k])
		if err != nil {
			return nil, err
		}
		buf.Write(vb)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func sampleOrderedMap() *Map {
	nested := New().
		Put("name", "web").
		Put("image", "nginx:1.27").
		Put("ready", true).
		Put("restarts", int64(0)).
		Put("ratio", 0.75).
		Put("rawNum", json.Number("1234567890123456789")).
		Put("quoted", "a\"b\\c\n\t\x01<>&").
		Put("unicode", "中文 \u2028 \u2029 \U0001F600").
		Put("badutf8", "bad\xffbyte")
	env := New().
		Put("name", "APP_MODE").
		Put("value", "prod")
	obj := New().
		Put("apiVersion", "v1").
		Put("kind", "Pod").
		Put("metadata", New().Put("name", "pod-1").Put("labels", New().Put("app", "web"))).
		Put("containers", []any{nested, New().Put("name", "sidecar")}).
		Put("env", []*Map{env, nil}).
		Put("unknownMap", map[string]any{"b": 2, "a": 1}).
		Put("numbers", []any{int(1), int32(2), uint64(3), float32(1.5), json.Number("1e6")}).
		Put("notEscaped", ">=1.21").
		PutKeep("explicitNull", nil)
	// Put 省略 typed nil；PutKeep 保留 nil。
	obj.Put("nilPtr", (*string)(nil))
	obj.Put("nilSlice", []any(nil))
	var nilMap *Map
	obj.Put("nilMap", nilMap)
	return obj
}

func TestMarshalJSONMatchesLegacy(t *testing.T) {
	cases := []struct {
		name string
		m    *Map
	}{
		{"empty", New()},
		{"sample", sampleOrderedMap()},
		{"nestedOnly", New().Put("a", New().Put("b", New().Put("c", "d")))},
		{"nulInArray", New().Put("arr", []any{"x", nil, true, json.Number("7")})},
		{"escapeChars", New().Put("s", "\"\\/\b\f\n\r\t\x00\x1f\u2028\u2029")},
		{"chinese", New().Put("s", "你好，世界")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.m.MarshalJSON()
			if err != nil {
				t.Fatalf("MarshalJSON 失败: %v", err)
			}
			want, err := legacyMarshal(tc.m)
			if err != nil {
				t.Fatalf("legacyMarshal 失败: %v", err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("输出与旧实现不逐字节一致\n got=%s\nwant=%s", got, want)
			}
			// 外层 json.Marshal 仍应成功（HTML 转义由外层 encoder 决定，不比较字节）。
			if _, err := json.Marshal(tc.m); err != nil {
				t.Fatalf("json.Marshal 失败: %v", err)
			}
		})
	}
}

func TestMarshalInvalidJSONNumberErrors(t *testing.T) {
	m := New().Put("n", json.Number("not-a-number"))
	if _, err := m.MarshalJSON(); err == nil {
		t.Fatalf("非法 json.Number 应返回错误")
	}
}

func TestPutSkipsTypedNilAndPutKeepKeepsNil(t *testing.T) {
	var s *string
	var slice []any
	m := New().Put("a", s).Put("b", slice).PutKeep("c", nil)
	b, err := m.MarshalJSON()
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	if string(b) != "{\"c\":null}" {
		t.Fatalf("序列化结果 = %s, want {\"c\":null}", b)
	}
}

func BenchmarkMapMarshalNested(b *testing.B) {
	m := sampleOrderedMap()
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := m.MarshalJSON(); err != nil {
			b.Fatal(err)
		}
	}
}
