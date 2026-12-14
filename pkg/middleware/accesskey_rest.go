package middleware

// REST 面机器凭据（<AK>.<SK>）接线。
//
// # 为什么默认关闭
//
// 原版对拍契约里「AK.SK 打普通 API 一律 401 Malformed」是**黄金事实**
// （819 例黄金矩阵的一部分）⇒ 默认开关关闭 ⇒ 默认配置下行为逐字节不变
// （开关打开前，解析失败路径与原来完全同一条）。
//
// # 为什么只放行读方法
//
// 平台侧的诉求是「集群/资源查询」⇒ 机器凭据只放行 GET/HEAD，
// 写路径仍必须人类 JWT ⇒ 最小暴露面：机器凭据拿不到写能力。
//
// # 为什么复用 auth.ResolveAccessKey
//
// 现成实现（pkg/auth/accesskey.go）：AK 走 id 索引 + SK 常量时间比较 +
// 过期校验 + status=active；语义与 MCP 面的 authenticateByAccessKey 同款
// ⇒ 过期/吊销的 AK 在这里同样被拒。

import (
	"net/http"
	"os"
	"strings"

	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
)

// accessKeyRESTEnv 是显式开关的环境变量名。
const accessKeyRESTEnv = "AUTH_ACCEPT_ACCESS_KEY"

// accessKeyIDKey 是请求级暂存键：写入已解析出的 access key id。
const accessKeyIDKey = "kb-access-key-id"

// accessKeyRESTEnabled 读显式开关（1/true/yes/on）。
func accessKeyRESTEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(accessKeyRESTEnv))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// AccessKeyRESTEnabled 导出机器凭据开关的判定。
//
// 用途：审计查询对外接口（19095 独立端口，ISSUE-27）与 REST 面共用同一个开关
// ⇒ 全仓只有一处「机器凭据是否可用」的口径，不会出现两套。
func AccessKeyRESTEnabled() bool { return accessKeyRESTEnabled() }

// accessKeyRESTAllowedMethod 机器凭据只放行读方法。
func accessKeyRESTAllowedMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead:
		return true
	}
	return false
}

// accessKeyRESTAllowedPath 机器凭据只放行「资源查询」面。
//
// /api/login.kuboard.cn/v4/** 是人类登录域（其响应形态由登录域矩阵逐格对齐，
// 不接受机器凭据）；其余 /api/ 与 /k8s-api/ 是资源面。
func accessKeyRESTAllowedPath(path string) bool {
	if strings.HasPrefix(path, "/api/login.kuboard.cn/v4/") {
		return false
	}
	return strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/k8s-api/")
}

// resolveAccessKeyUser 用 <AK>.<SK> 解析机器凭据，返回 (用户, access key id, 命中)。
func resolveAccessKeyUser(d *gorm.DB, token string) (*auth.User, string, bool) {
	if d == nil || token == "" {
		return nil, "", false
	}
	// 令牌必须含点号：<AK>.<SK> 是两段，JWT 是三段 —— 形状不符直接不认。
	if !strings.Contains(token, ".") {
		return nil, "", false
	}
	u, ok := auth.ResolveAccessKey(d, token)
	if !ok || u == nil {
		return nil, "", false
	}
	akID := token
	if i := strings.IndexByte(token, '.'); i > 0 {
		akID = token[:i]
	}
	return u, akID, true
}
