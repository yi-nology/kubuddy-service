package sysconf

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
)

// newTestStore 建一个只带内存配置缓存的 Store（测试不落库）。
func newTestStore(t *testing.T, cipherKey, jwtPrivateKey string) *Store {
	t.Helper()
	st := New(nil)
	// 始终写入（哪怕值为空）：命中读缓存 ⇒ 测试不落库。
	// 空值用于覆盖「配置项缺失」的 fail-closed 分支。
	setRawForTest(t, st, "ConfigOidc", `{"cipherKey":"`+cipherKey+`"}`)
	setRawForTest(t, st, "ConfigAuthToken", `{"jwtTokenPrivateKey":"`+jwtPrivateKey+`"}`)
	return st
}

// setRawForTest 直接写读缓存（测试不落库；Store.raw 的 Set 是 oekit cache 接口）。
func setRawForTest(t *testing.T, st *Store, name, value string) {
	t.Helper()
	raw := []byte(value)
	if err := currentReadCache(st).Set(context.Background(), name, &raw); err != nil {
		t.Fatalf("写入测试配置 %s: %v", name, err)
	}
}

// randomKey 生成 32 字节 Base64 密钥（对齐 ConfigOidc.cipherKey 的形态）。
func randomKey(t *testing.T) string {
	t.Helper()
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("rand: %v", err)
	}
	return base64.StdEncoding.EncodeToString(buf)
}

// encryptWithKey 用指定密钥做一次 AES/GCM 加密（构造「别的密钥加密的密文」）。
func encryptWithKey(t *testing.T, key []byte, plain string) string {
	t.Helper()
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatalf("aes: %v", err)
	}
	gcm, err := cipher.NewGCMWithTagSize(block, 16)
	if err != nil {
		t.Fatalf("gcm: %v", err)
	}
	iv := make([]byte, 12)
	if _, err := rand.Read(iv); err != nil {
		t.Fatalf("rand: %v", err)
	}
	sealed := gcm.Seal(nil, iv, []byte(plain), nil)
	combined := append(append([]byte{}, iv...), sealed...)
	return base64.RawURLEncoding.EncodeToString(combined)
}

func TestOidcFieldCipherRoundTrip(t *testing.T) {
	st := newTestStore(t, randomKey(t), "jwt-private")
	c := NewOidcFieldCipher(st)

	ct, err := c.Encrypt("s3cr3t-client-secret")
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if ct == "s3cr3t-client-secret" {
		t.Fatal("密文与明文相同")
	}
	if strings.Contains(ct, "s3cr3t") {
		t.Fatalf("密文里出现明文: %s", ct)
	}
	plain, err := c.Decrypt(ct)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if plain != "s3cr3t-client-secret" {
		t.Fatalf("Decrypt = %q", plain)
	}
}

func TestOidcFieldCipherFormat(t *testing.T) {
	st := newTestStore(t, randomKey(t), "")
	c := NewOidcFieldCipher(st)

	const plain = "0123456789"
	ct, err := c.Encrypt(plain)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(ct)
	if err != nil {
		t.Fatalf("密文不是 base64url(无 padding): %v", err)
	}
	// IV(12) + 密文(len) + tag(16)
	if len(raw) != 12+len(plain)+16 {
		t.Fatalf("密文长度 = %d，期望 %d", len(raw), 12+len(plain)+16)
	}
	if strings.ContainsAny(ct, "=+/") {
		t.Fatalf("密文不是 URL-safe 无 padding: %s", ct)
	}
}

func TestOidcFieldCipherEmptyPassthrough(t *testing.T) {
	st := newTestStore(t, randomKey(t), "")
	c := NewOidcFieldCipher(st)

	ct, err := c.Encrypt("")
	if err != nil || ct != "" {
		t.Fatalf("Encrypt(\"\") = %q, %v", ct, err)
	}
	plain, err := c.Decrypt("")
	if err != nil || plain != "" {
		t.Fatalf("Decrypt(\"\") = %q, %v", plain, err)
	}
}

func TestOidcFieldCipherV1Fallback(t *testing.T) {
	jwtPriv := "legacy-jwt-private-key"
	st := newTestStore(t, randomKey(t), jwtPriv)
	c := NewOidcFieldCipher(st)

	sum := sha256.Sum256([]byte(jwtPriv))
	ct := encryptWithKey(t, sum[:], "old-secret")
	plain, err := c.Decrypt(ct)
	if err != nil {
		t.Fatalf("Decrypt(v1 密文): %v", err)
	}
	if plain != "old-secret" {
		t.Fatalf("Decrypt = %q", plain)
	}
}

func TestOidcFieldCipherMissingKeyFailsClosed(t *testing.T) {
	st := newTestStore(t, "", "")
	c := NewOidcFieldCipher(st)

	if _, err := c.Encrypt("x"); err == nil {
		t.Fatal("cipherKey 缺失时 Encrypt 必须失败")
	}
	if _, err := c.Decrypt("YWJjZGVmZ2hpamtsbW5vcHFyc3R1dnd4eXo"); err == nil {
		t.Fatal("无任何可用密钥时 Decrypt 必须失败")
	}
}

func TestOidcFieldCipherTamperedFails(t *testing.T) {
	st := newTestStore(t, randomKey(t), "")
	c := NewOidcFieldCipher(st)

	ct, err := c.Encrypt("secret")
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	raw, _ := base64.RawURLEncoding.DecodeString(ct)
	raw[len(raw)-1] ^= 0xff
	if _, err := c.Decrypt(base64.RawURLEncoding.EncodeToString(raw)); err == nil {
		t.Fatal("密文被篡改时 Decrypt 必须失败")
	}
}

func TestOidcFieldCipherKeyRotationInvalidatesCache(t *testing.T) {
	key1 := randomKey(t)
	key2 := randomKey(t)
	st := newTestStore(t, key1, "")
	c := NewOidcFieldCipher(st)

	ct, err := c.Encrypt("secret")
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	// 换密钥 + 失效缓存 ⇒ 旧密文解不开（fail-closed，不静默返回垃圾）
	setRawForTest(t, st, "ConfigOidc", `{"cipherKey":"`+key2+`"}`)
	c.InvalidateCachedKeys()
	if _, err := c.Decrypt(ct); err == nil {
		t.Fatal("密钥轮换后旧密文必须解密失败")
	}
}

func TestOidcProviderConfigCipherPrefixSemantics(t *testing.T) {
	st := newTestStore(t, randomKey(t), "")
	c := NewOidcProviderConfigCipher(st)

	// 存量明文：解密原样返回
	plain, err := c.Decrypt("legacy-plaintext")
	if err != nil || plain != "legacy-plaintext" {
		t.Fatalf("Decrypt(存量明文) = %q, %v", plain, err)
	}
	// 加密加前缀
	enc, err := c.Encrypt("secret")
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if !strings.HasPrefix(enc, OidcCipherPrefix) {
		t.Fatalf("密文缺 ENC: 前缀: %s", enc)
	}
	// 幂等：已带前缀的值原样返回
	enc2, err := c.Encrypt(enc)
	if err != nil || enc2 != enc {
		t.Fatalf("Encrypt 幂等失败: %q vs %q (%v)", enc2, enc, err)
	}
	// 解密还原
	back, err := c.Decrypt(enc)
	if err != nil || back != "secret" {
		t.Fatalf("Decrypt = %q, %v", back, err)
	}
}

func TestEncryptOidcClientSecretInJSON(t *testing.T) {
	st := newTestStore(t, randomKey(t), "")
	c := NewOidcProviderConfigCipher(st)

	in := []byte(`{"enableOidc":true,"oidcClientSecret":"top-secret","oidcClientId":"kuboard","nested":{"a":"b,c{d}"}}`)
	out, err := c.EncryptOidcClientSecretInJSON(in)
	if err != nil {
		t.Fatalf("EncryptOidcClientSecretInJSON: %v", err)
	}
	if !strings.Contains(string(out), OidcCipherPrefix) {
		t.Fatalf("输出缺 ENC: 前缀: %s", out)
	}
	if strings.Contains(string(out), "top-secret") {
		t.Fatalf("输出仍含明文: %s", out)
	}
	// 其余字节原样保留（键序 / 嵌套结构 / 其它字段）
	if !strings.HasPrefix(string(out), `{"enableOidc":true,"oidcClientSecret":`) {
		t.Fatalf("键序被改动: %s", out)
	}
	if !strings.Contains(string(out), `"oidcClientId":"kuboard"`) {
		t.Fatalf("其它字段被改动: %s", out)
	}
	if !strings.Contains(string(out), `"nested":{"a":"b,c{d}"}`) {
		t.Fatalf("嵌套值被改动: %s", out)
	}
	// 往返
	back, err := c.EncryptOidcClientSecretInJSON(out)
	if err != nil {
		t.Fatalf("二次加密: %v", err)
	}
	if string(back) != string(out) {
		t.Fatalf("二次加密不幂等:\n%s\n%s", out, back)
	}
}

func TestEncryptOidcClientSecretInJSONNoField(t *testing.T) {
	st := newTestStore(t, randomKey(t), "")
	c := NewOidcProviderConfigCipher(st)

	in := []byte(`{"enableOidc":true,"oidcClientId":"kuboard"}`)
	out, err := c.EncryptOidcClientSecretInJSON(in)
	if err != nil {
		t.Fatalf("EncryptOidcClientSecretInJSON: %v", err)
	}
	if string(out) != string(in) {
		t.Fatalf("字段缺失时应原样返回: %s", out)
	}
}

func TestEncryptOidcClientSecretInJSONNullValue(t *testing.T) {
	st := newTestStore(t, randomKey(t), "")
	c := NewOidcProviderConfigCipher(st)

	in := []byte(`{"oidcClientSecret":null,"enableOidc":true}`)
	out, err := c.EncryptOidcClientSecretInJSON(in)
	if err != nil {
		t.Fatalf("EncryptOidcClientSecretInJSON: %v", err)
	}
	if string(out) != string(in) {
		t.Fatalf("null 值不应被改写: %s", out)
	}
}

func TestJSONTopLevelFieldSpan(t *testing.T) {
	cases := []struct {
		name  string
		data  string
		key   string
		want  string
		found bool
	}{
		{"简单", `{"a":"1","b":"2"}`, "b", `"2"`, true},
		{"首字段", `{"a":"1","b":"2"}`, "a", `"1"`, true},
		{"缺失", `{"a":"1"}`, "b", "", false},
		{"含逗号的大括号", `{"a":"x,y{z}","b":"2"}`, "a", `"x,y{z}"`, true},
		{"嵌套对象", `{"a":{"k":"v"},"b":"2"}`, "a", `{"k":"v"}`, true},
		{"转义引号", `{"a":"he said \"hi\"","b":"2"}`, "a", `"he said \"hi\""`, true},
		{"数字值", `{"a":123,"b":"2"}`, "a", `123`, true},
		{"null 值", `{"a":null,"b":"2"}`, "a", `null`, true},
		{"非对象", `["a"]`, "a", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start, end, ok := jsonTopLevelFieldSpan([]byte(tc.data), tc.key)
			if ok != tc.found {
				t.Fatalf("found = %v，期望 %v", ok, tc.found)
			}
			if !ok {
				return
			}
			if got := tc.data[start:end]; got != tc.want {
				t.Fatalf("span = %q，期望 %q", got, tc.want)
			}
		})
	}
}
