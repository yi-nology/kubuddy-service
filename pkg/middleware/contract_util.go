package middleware

import (
	"encoding/json"
	"strconv"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
)

// parseToken 优先按 JWT 解析，失败回退 API Key。
func parseToken(keys *auth.KeyManager, token string) (*auth.Claims, error) {
	ks, err := keys.Keys()
	if err != nil {
		return nil, err
	}
	return ks.Parse(token)
}

func mustJSON(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		return `""`
	}
	return string(b)
}

func itoa(n int) string { return strconv.Itoa(n) }
