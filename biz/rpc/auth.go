package rpc

import (
	"context"

	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/rpcx"
)

// caller 是 RPC 面的调用方身份。
//
// 身份载体 = 机器 API Key（AK.SK），与 REST 面同一套凭据表（kb_u_key_secret）
// ⇒ 不引入第二套身份体系（issue #14 判据 4：服务账号而非人类 JWT）。
//
// 凭据经 RPC metadata 传递（x-kubuddy-access-key），解析在 biz/rpc/auth.go。
type caller struct {
	// UserID 是凭据归属的用户 ID（变更计划等资源按它做 owner 校验）。
	UserID string
	// Username 是凭据归属的用户名（仅日志用）。
	Username string
	// Source 是凭据归属用户的来源（dao / oidc / webhook）。
	Source string
}

// resolveCaller 从 RPC metadata 取服务身份并解析成用户。
//
// 缺凭据 / 凭据无效 ⇒ CodeUnauthorized（**不静默放行**）。
// 解析复用 pkg/auth.ResolveAccessKey —— 它是传输无关的（只吃 DB + token 串）。
func resolveCaller(ctx context.Context, db *gorm.DB) (*caller, error) {
	token := rpcx.CallerCredentialFromContext(ctx)
	if token == "" {
		return nil, NewBizError(CodeUnauthorized, "missing service credential")
	}
	u, ok := auth.ResolveAccessKey(db, token)
	if !ok {
		return nil, NewBizError(CodeUnauthorized, "invalid service credential")
	}
	// #111：与 REST/MCP 面同口径跑账号状态闸（禁用/过期/软删用户 ⇒ 401）。
	if err := auth.CheckMCPAccountStatus(db, u); err != nil {
		return nil, NewBizError(CodeUnauthorized, "service credential account is unavailable")
	}
	return &caller{UserID: u.ID, Username: u.Username, Source: u.Source}, nil
}
