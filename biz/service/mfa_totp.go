package service

// TOTP（RFC 6238）工具 —— 移植原版 cn.kuboard.auth.mfa.TotpUtils。
//
// 原版只用 JDK 标准库（Mac/SecretKeySpec）实现，无第三方依赖；
// Go 侧同样只用标准库（crypto/hmac + crypto/sha1 + encoding/base32）。
//
// 关键参数（与原版一致）：
//   - secret 长度 10 字节 ⇒ Base32 编码后 16 字符
//   - 时间步长 30 秒、6 位数字、HMAC-SHA1
//   - 校验窗口 window=1 ⇒ 允许 ±2 个时间步（stepRange=window*2 ⇒ 共 5 个候选，
//     与原版 TotpUtils.verifyCode 的 stepRange = window * 2 一致）

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/binary"
	"fmt"
	"regexp"
	"strings"
)

const (
	mfaSecretBytes = 10
	mfaTimeStep    = 30
	mfaCodeDigits  = 6
	mfaTimeStepMs  = mfaTimeStep * 1000
)

// mfaBase32Alphabet 与原版 BASE32_ALPHABET 一致。
const mfaBase32Alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"

// mfaCodeRe 校验 6 位数字（原版 `code.matches("\\d{6}")`）。
var mfaCodeRe = regexp.MustCompile(`^\d{6}$`)

// mfaGenerateSecret 生成 10 字节随机 secret 并 Base32 编码。
func mfaGenerateSecret() (string, error) {
	b := make([]byte, mfaSecretBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return mfaBase32Encode(b), nil
}

// mfaGenerateOtpauthUri 生成 otpauth 链接（与原版字符串拼接逐字一致）。
func mfaGenerateOtpauthUri(username, secret, issuer string) string {
	return "otpauth://totp/" + issuer + ":" + username +
		"?secret=" + secret + "&issuer=" + issuer + "&algorithm=SHA1&digits=6&period=30"
}

// mfaVerifyCode 校验 TOTP 码。
//
// stepRange = window*2 ⇒ window=1 时允许当前时间步 ±2（共 5 个候选），
// 与原版 TotpUtils.verifyCode（TotpUtils.java:84-92）逐字一致。
func mfaVerifyCode(secret, code string, timeMillis int64, window int) bool {
	if secret == "" || code == "" || !mfaCodeRe.MatchString(code) || window < 0 {
		return false
	}
	key, err := mfaDecodeSecret(secret)
	if err != nil {
		return false
	}
	timeCounter := timeMillis / mfaTimeStepMs
	stepRange := int64(window) * 2
	for i := -stepRange; i <= stepRange; i++ {
		if mfaTruncate(mfaHMACSHA1(key, timeCounter+i)) == code {
			return true
		}
	}
	return false
}

// mfaDecodeSecret 还原 secret 字节（原版 decodeSecret）。
//
// 原版：若字符串是合法 Base32（只含 A-Z 与 2-7 且非空）⇒ Base32 解码；
// 否则按 ASCII 字节原样使用。
func mfaDecodeSecret(secret string) ([]byte, error) {
	if mfaIsValidBase32(secret) {
		return mfaBase32Decode(secret)
	}
	return []byte(secret), nil
}

// mfaIsValidBase32 对齐原版 isValidBase32。
func mfaIsValidBase32(s string) bool {
	for i := range len(s) {
		c := s[i]
		if (c < 'A' || c > 'Z') && (c < '2' || c > '7') {
			return false
		}
	}
	return len(s) > 0
}

// mfaHMACSHA1 计算 HMAC-SHA1。
func mfaHMACSHA1(key []byte, timeCounter int64) []byte {
	data := make([]byte, 8)
	binary.BigEndian.PutUint64(data, uint64(timeCounter))
	mac := hmac.New(sha1.New, key)
	mac.Write(data)
	return mac.Sum(nil)
}

// mfaTruncate 动态截断取 6 位（原版 truncate）。
func mfaTruncate(hash []byte) string {
	offset := int(hash[len(hash)-1] & 0x0f)
	binary := (int(hash[offset]&0x7f) << 24) |
		(int(hash[offset+1]&0xff) << 16) |
		(int(hash[offset+2]&0xff) << 8) |
		int(hash[offset+3]&0xff)
	mod := 1
	for range mfaCodeDigits {
		mod *= 10
	}
	return fmt.Sprintf("%0*d", mfaCodeDigits, binary%mod)
}

// mfaBase32Encode 对齐原版 base32Encode（无 padding）。
func mfaBase32Encode(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.Grow((len(data)*8 + 4) / 5)
	buffer := 0
	bitsRemaining := 0
	for idx := 0; idx < len(data) || bitsRemaining > 0; bitsRemaining -= 5 {
		if bitsRemaining < 5 {
			if idx < len(data) {
				buffer = buffer<<8 | int(data[idx]&0xff)
				idx++
				bitsRemaining += 8
			} else {
				buffer <<= 5 - bitsRemaining
				bitsRemaining = 5
			}
		}
		index := (buffer >> (bitsRemaining - 5)) & 31
		sb.WriteByte(mfaBase32Alphabet[index])
	}
	return sb.String()
}

// mfaBase32Decode 对齐原版 base32Decode。
//
// 原版清洗规则：跳过 '=' 与 ' '；小写字母转大写（`c - ' '` 是 ASCII 空格，即 +32 的反运算，
// 恰好把 a-z 映射到 A-Z）；其余字符按 Base32 值解析，非法字符抛 IllegalArgumentException。
func mfaBase32Decode(s string) ([]byte, error) {
	if s == "" {
		return []byte{}, nil
	}
	var cleaned strings.Builder
	for i := range len(s) {
		c := s[i]
		if c == '=' || c == ' ' {
			continue
		}
		if c >= 'a' && c <= 'z' {
			c -= ' ' // 'a'(97) - 32 = 'A'(65)
		}
		cleaned.WriteByte(c)
	}
	cs := cleaned.String()
	result := make([]byte, len(cs)*5/8)
	buffer := 0
	bitsRemaining := 0
	outIdx := 0
	for i := range len(cs) {
		v := mfaBase32CharToValue(cs[i])
		if v < 0 {
			return nil, fmt.Errorf("Invalid Base32 character: %c", cs[i])
		}
		buffer = buffer<<5 | v
		bitsRemaining += 5
		if bitsRemaining >= 8 {
			result[outIdx] = byte((buffer >> (bitsRemaining - 8)) & 0xff)
			outIdx++
			bitsRemaining -= 8
		}
	}
	return result[:outIdx], nil
}

// mfaBase32CharToValue 对齐原版 base32CharToValue（非法返回 -1）。
func mfaBase32CharToValue(c byte) int {
	switch {
	case c >= 'A' && c <= 'Z':
		return int(c - 'A')
	case c >= '2' && c <= '7':
		return int(c-'2') + 26
	}
	return -1
}
