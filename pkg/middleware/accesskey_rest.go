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
	"strings"
	"sync/atomic"

	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
)

// accessKeyIDKey 是请求级暂存键：写入已解析出的 access key id。
const accessKeyIDKey = "kb-access-key-id"

// accessKeyRESTFlag 是显式开关（默认关闭；启动时由配置注入覆盖）。
var accessKeyRESTFlag atomic.Bool

// SetAccessKeyRESTEnabled 由启动装配按配置设置机器凭据开关（etc/config.yaml 的
// auth.accept_access_key，环境变量 AUTH_ACCEPT_ACCESS_KEY 经 pkg/config 统一解析）。
func SetAccessKeyRESTEnabled(enabled bool) { accessKeyRESTFlag.Store(enabled) }

// accessKeyRESTEnabled 读显式开关。
func accessKeyRESTEnabled() bool { return accessKeyRESTFlag.Load() }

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
