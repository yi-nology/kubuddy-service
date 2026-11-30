package auth

import (
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"strings"
	"sync"
	"testing"
	"time"
)

// 等价性基线：签发表面换 kitx/jwt 后，本文件固化既有行为必须全绿。

// 包级共享测试密钥对：RSA-2048 生成 + PEM 往返约百毫秒级，每测试各生成一次
// 曾令全套测试 8s+；KeyPair 在 Issue/Parse 路径上只读，共享安全。
var (
	testKPOnce sync.Once
	testKP     *KeyPair
)

func sharedTestKeyPair(t *testing.T) *KeyPair {
	t.Helper()
	testKPOnce.Do(func() {
		privPEM, pubPEM, err := GenerateKeyPair(2048)
		if err != nil {
			t.Fatalf("GenerateKeyPair() error = %v", err)
		}
		if !strings.Contains(privPEM, "-----BEGIN RSA PRIVATE KEY-----") {
			t.Fatalf("private PEM type = RSA PRIVATE KEY required: %q", privPEM[:40])
		}
		if !strings.Contains(pubPEM, "-----BEGIN PUBLIC KEY-----") {
			t.Fatalf("public PEM type = PUBLIC KEY required: %q", pubPEM[:40])
		}
		priv, err := ParsePrivateKey(privPEM)
		if err != nil {
			t.Fatalf("ParsePrivateKey() error = %v", err)
		}
		pub, err := ParsePublicKey(pubPEM)
		if err != nil {
			t.Fatalf("ParsePublicKey() error = %v", err)
		}
		testKP = &KeyPair{Private: priv, Public: pub}
	})
	return testKP
}

func newTestKeyPair(t *testing.T) *KeyPair {
	t.Helper()
	return sharedTestKeyPair(t)
}

// Issue → Parse 全链路：claims 集合、omitempty 条件、header 形态。
func TestIssueParseRoundTrip(t *testing.T) {
	kp := newTestKeyPair(t)
	token, err := kp.Issue("user-1", "alice", "dao", "jti-abc", true, time.Hour, time.Now())
	if err != nil {
		t.Fatalf("Issue() error = %v", err)
	}
	claims, err := kp.Parse(token)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if claims.Issuer != Issuer {
		t.Fatalf("Issuer = %q, want %q", claims.Issuer, Issuer)
	}
	if claims.Subject != "user-1" || claims.ID != "jti-abc" {
		t.Fatalf("Subject/ID = %q/%q, want user-1/jti-abc", claims.Subject, claims.ID)
	}
	if claims.Username != "alice" || claims.Source != "dao" || !claims.MFAVerified {
		t.Fatalf("un/source/mfa = %q/%q/%v", claims.Username, claims.Source, claims.MFAVerified)
	}
	want := 60*time.Minute + TokenTTLBuffer
	got := claims.ExpiresAt.Sub(claims.IssuedAt.Time)
	if got != want {
		t.Fatalf("exp-iat = %v, want %v (sessionTimeout + TokenTTLBuffer)", got, want)
	}
	// header 只含 {"alg":"RS256"}（Nimbus 形态）——委托 kitx 的核心契约，
	// 此处逐键断言而非只数段数。
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("token parts = %d, want 3", len(parts))
	}
	hdr, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatalf("decode header: %v", err)
	}
	var hdrMap map[string]any
	if err := json.Unmarshal(hdr, &hdrMap); err != nil {
		t.Fatalf("unmarshal header: %v", err)
	}
	if len(hdrMap) != 1 || hdrMap["alg"] != "RS256" {
		t.Fatalf("header = %v, want only {\"alg\":\"RS256\"}", hdrMap)
	}
}

// omitempty 条件：空 username/source 不进 payload；mfaVerified=false 不进 payload。
func TestIssueOmitsEmptyOptionals(t *testing.T) {
	kp := newTestKeyPair(t)
	token, err := kp.Issue("user-2", "", "", "jti-2", false, time.Minute, time.Now())
	if err != nil {
		t.Fatalf("Issue() error = %v", err)
	}
	claims, err := kp.Parse(token)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if claims.Username != "" || claims.Source != "" || claims.MFAVerified {
		t.Fatalf("absent optional claims must parse to zero values, got un=%q source=%q mfa=%v",
			claims.Username, claims.Source, claims.MFAVerified)
	}
}

// TTL 防护边界（kitx v0.4.2 #65 的委托层形态）：
// Issue 的 TTL 选项 = sessionTimeout + TokenTTLBuffer，缓冲常量恒正 ⇒
// WithTTL(0) 的 panic 保护在委托层不可达（上游防护已被常量吸收，sysconf 层
// 若真发生零值透传， panic 会在 kitx Sign 内炸出、经 Issue 传导给调用方）。
// 此处固化真正属于本层的两条边界：
//
//	① TokenTTLBuffer 常量恒正（这是「恒正」的源头契约）；
//	② 负 sessionTimeout（构造已过期令牌的测试场景）被上游明确放行（doc：负值不拦）。
func TestIssueTTLGuardBoundaries(t *testing.T) {
	if TokenTTLBuffer <= 0 {
		t.Fatalf("TokenTTLBuffer must stay positive, got %v", TokenTTLBuffer)
	}

	// 边界②：负 sessionTimeout（构造已过期令牌的测试场景）——上游 doc 明示负值放行。
	kp := newTestKeyPair(t)
	tok, err := kp.Issue("u", "", "", "j", false, -time.Hour, time.Now())
	if err != nil {
		t.Fatalf("Issue() with negative sessionTimeout must succeed (kitx: 负值不拦), got %v", err)
	}
	if _, err := kp.Parse(tok); err == nil {
		t.Fatal("negative-sessionTimeout token must be expired at Parse")
	}
}

// 显式签发时刻（kitx v0.4.2 #64）：WithIssuedAt 注入后 iat 精确等于传入值——
// 委托不再是「观测等价」的口头前提。用未来时刻避免过期干扰断言。
func TestIssueHonorsExplicitNow(t *testing.T) {
	kp := newTestKeyPair(t)
	now := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	token, err := kp.Issue("u", "", "", "j", false, time.Hour, now)
	if err != nil {
		t.Fatalf("Issue() error = %v", err)
	}
	claims, err := kp.Parse(token)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if !claims.IssuedAt.Equal(now) {
		t.Fatalf("iat = %v, want %v (explicit WithIssuedAt)", claims.IssuedAt.Time, now)
	}
	// exp = iat + sessionTimeout + TokenTTLBuffer（同钟源验证）
	want := now.Add(time.Hour + TokenTTLBuffer)
	if !claims.ExpiresAt.Equal(want) {
		t.Fatalf("exp = %v, want %v (iat + sessionTimeout + buffer)", claims.ExpiresAt.Time, want)
	}
}

// PEM 私钥错误文案逐字保留（响应/日志可见）。
func TestParsePrivateKeyErrorTexts(t *testing.T) {
	if _, err := ParsePrivateKey("not a pem"); err == nil || err.Error() != "私钥不是合法的 PEM" {
		t.Fatalf("error = %v, want 私钥不是合法的 PEM", err)
	}
}

// ParsePublicKey 的证书接受能力保留（原实现支持证书公钥）。
// 复用共享密钥对自签（自签只需私钥），不再单独生成。
func TestParsePublicKeyAcceptsCert(t *testing.T) {
	key := sharedTestKeyPair(t).Private
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	certPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	pub, err := ParsePublicKey(certPEM)
	if err != nil {
		t.Fatalf("ParsePublicKey(cert) error = %v", err)
	}
	if pub.N.Cmp(key.N) != 0 {
		t.Fatal("cert public key mismatch")
	}
}
