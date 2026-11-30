package auth

import (
	"crypto"
	"crypto/hmac"

	"github.com/oekit/pkg/webhook"
)

// hmacSHA256Hex 走 oekit pkg/webhook.SignHMAC（与 webhook 客户端同源的发端实现，
// 无前缀 ⇒ 裸小写 hex，与原手写实现逐字节一致）。
//
// 前置条件：secret 必须非空——SignHex 的唯一调用面（k8s_proxy）salt 取自
// AuthTimeSalt()，空值返 error 且调用方 500 早退；SignHMAC 对空 secret fail-fast panic。
func hmacSHA256Hex(data, secret string) string {
	return webhook.SignHMAC([]byte(secret), crypto.SHA256, []byte(data))
}

func constantTimeEqualsHex(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return hmac.Equal([]byte(a), []byte(b))
}
