package service

import (
	"strings"
	"sync"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

// Kb-Auth-Time 的签名与入站校验（ISSUE-047）。
//
// 对齐原版三处：
//
//   - KuboardUserAuthorityCacheSupport.signCreatedTime：ts#md5(ts+authTimeSalt)
//   - getCachedKuboardUserAuthority 尾部：signedCreatedTime += "#" + md5(权限快照)
//   - KuboardUserAuthorityFactory.getKuboardUserAuthority：入站校验
//     （格式 → 签名 → 快照 hash → 与缓存 createdTime 比较）
//
// 本实现用 authTimeEntry 进程内条目对应原版的权威缓存条目
// （created ↔ KuboardUserAuthority.createdTime、hash ↔ hashString、
// signed ↔ signedCreatedTime），驱逐点与原版一致：菜单请求（先驱逐后重建）
// 与 diagnostics cache-evict。

// authTimeLayout 对齐原版 SimpleDateFormat("yyyy-MM-dd'T'HH:mm:ss.SSSXXX")。
const authTimeLayout = "2006-01-02T15:04:05.000Z07:00"

// 三条拒绝文案逐字对齐 KuboardUserAuthorityFactory（均带 BAD_REQUEST 前缀 ⇒
// CustomAccessDeniedHandler 渲染 HTTP 400 + body code=403）。
const (
	authTimeMsgFormat  = "BAD_REQUEST 请求头中的 Kb-Auth-Time 格式不合法，正确的格式为 2024-02-14T09:30:08.000+08:00#{signData}#{hash}，请使用 /api/auth.kuboard.cn/v4/menu 接口返回的 .authTimeAndSign"
	authTimeMsgSign    = "BAD_REQUEST 请求头中的 Kb-Auth-Time 签名不合法，请刷新页面，或使用 /api/auth.kuboard.cn/v4/menu 接口返回的 .authTimeAndSign"
	authTimeMsgChanged = "BAD_REQUEST 您的授权信息已发生变化，请刷新页面，或重新获取接口请求头中的 Kb-Auth-Time"
)

// authTimeEntry 对应原版权威缓存条目的一次构建结果。
type authTimeEntry struct {
	created time.Time // ms 精度（由 ts 字符串回解析，与入站头同精度 ⇒ 相等比较精确）
	hash    string    // md5(权限快照)
	signed  string    // ts#md5(ts+盐)#hash
}

// authTimeEntryTTL 对齐原版 Caffeine expireAfterWrite 默认 5 分钟
// （config/cache/CacheUtil.java + ConfigCache.expireAfterWrite=5）：
// 过期后下次读取按需重建 ⇒ createdTime/hash 前进，与原版缓存重载同语义
// （规则未变时 hash 相等 ⇒ 旧头仍放行；规则已变 ⇒ 旧头被拒，提示刷新）。
const authTimeEntryTTL = 5 * time.Minute

// authTimeEntryStore userID -> *authTimeEntry（对应 Spring 的 KuboardUserAuthority 缓存）。
var authTimeEntryStore sync.Map

func loadAuthTimeEntry(userID string) *authTimeEntry {
	if v, ok := authTimeEntryStore.Load(userID); ok {
		if e, ok2 := v.(*authTimeEntry); ok2 {
			if time.Since(e.created) < authTimeEntryTTL {
				return e
			}
			// 过期 ⇒ 视作未命中（expireAfterWrite 语义），顺手清掉。
			authTimeEntryStore.Delete(userID)
		}
	}
	return nil
}

func storeAuthTimeEntry(userID string, e *authTimeEntry) {
	authTimeEntryStore.Store(userID, e)
}

// evictAuthTimeEntry 驱逐单用户条目（菜单请求先驱逐后重建，对齐 @CacheEvict）。
func evictAuthTimeEntry(userID string) {
	authTimeEntryStore.Delete(userID)
}

// evictAllAuthTimeEntries 清空全部条目（diagnostics cache-evict）。
func evictAllAuthTimeEntries() {
	authTimeEntryStore.Range(func(k, _ any) bool {
		authTimeEntryStore.Delete(k)
		return true
	})
}

// authorityCacheCreatedAtFor 读取条目构建时刻（diagnostics 展示用；
// 对应原 KuboardUserAuthority.createdTime）。
func authorityCacheCreatedAtFor(userID string) *time.Time {
	if e := loadAuthTimeEntry(userID); e != nil {
		copied := e.created
		return &copied
	}
	return nil
}

// stampAuthTimeEntry 以给定规则构建并存入条目，返回签名值。
// ts 取 signAuthTime 生成的时间戳并回解析成 created ⇒ 条目时刻、响应头 ts、
// 菜单 authTimeAndSign 三者同源（原版三者同为缓存条目的 signedCreatedTime）。
func (s *Services) stampAuthTimeEntry(userID string, rules []*accessRuleOut) string {
	signed := s.signAuthTime(rules)
	parts := strings.SplitN(signed, "#", 3)
	created, err := time.Parse(authTimeLayout, parts[0])
	if err != nil {
		// 理论不可达（signAuthTime 用同一 layout 生成）；兜底取当前时刻。
		created = time.Now()
	}
	storeAuthTimeEntry(userID, &authTimeEntry{created: created, hash: parts[2], signed: signed})
	return signed
}

// buildAuthTimeEntry 现算规则并构建条目（原版缓存未命中时的按需加载）。
func (s *Services) buildAuthTimeEntry(userID, source string) *authTimeEntry {
	rules, err := s.buildAccessRules(userID, source)
	if err != nil {
		return nil
	}
	s.stampAuthTimeEntry(userID, rules)
	return loadAuthTimeEntry(userID)
}

// evaluateAuthTime 是纯判定逻辑（可脱离 DB 单测）：
//
//	缺席/空 ⇒ 放行（调用方已滤）；格式 ⇒ msgFormat；签名 ⇒ msgSign；
//	hash 相等 ⇒ 放行；ts 晚于条目 ⇒ 驱逐重建后放行；相等 ⇒ 放行；更早 ⇒ msgChanged。
//
// reload 对应原版的 evict+getCached（按需重建）；重建失败返回 nil。
func evaluateAuthTime(header, salt string, e *authTimeEntry, reload func() *authTimeEntry) (string, bool) {
	if header == "" {
		return "", true
	}
	spliced := strings.Split(header, "#")
	// 原版 try 块内取 spliced[2]：不足 3 段（或 ts 解析失败）⇒ 同一条格式文案。
	if len(spliced) < 3 {
		return authTimeMsgFormat, false
	}
	created, err := time.Parse(authTimeLayout, spliced[0])
	if err != nil {
		return authTimeMsgFormat, false
	}
	if md5HexString(spliced[0]+salt) != spliced[1] {
		return authTimeMsgSign, false
	}
	if e == nil {
		// 原版此处是缓存按需加载；加载失败原版会抛异常（500 形态）。
		// 本实现放行：不让服务端故障伪装成 400 拒绝客户端，RBAC 仍逐请求判定。
		e = reload()
		if e == nil {
			return "", true
		}
	}
	if spliced[2] == e.hash {
		return "", true // hash 相等 ⇒ 直接放行（原版 trace 分支）
	}
	switch {
	case created.After(e.created):
		// 头比缓存新 ⇒ 原版 evict+reload 后放行（不复检 hash）。
		// 单实例下条目时刻只前进，此分支实际不可达（多节点场景的防御）。
		_ = reload()
		return "", true
	case created.Equal(e.created):
		return "", true
	default:
		return authTimeMsgChanged, false
	}
}

// ValidateAuthTime 是入站 Kb-Auth-Time 校验回调（middleware 注册点）。
func (s *Services) ValidateAuthTime(u *auth.User, header string) (string, bool) {
	if u == nil {
		return "", true // 未认证走 Dummy（原版不校验）；框架层只在已认证时调用
	}
	salt, err := s.Keys.AuthTimeSalt()
	if err != nil {
		salt = "" // 与 signAuthTime 的降级口径一致
	}
	return evaluateAuthTime(header, salt, loadAuthTimeEntry(u.ID), func() *authTimeEntry {
		return s.buildAuthTimeEntry(u.ID, u.Source)
	})
}

// SignAuthTime 是响应头 Kb-Auth-Time 的签名回调（middleware 注册点）。
func (s *Services) SignAuthTime(u *auth.User) string {
	if u == nil {
		return response.NewAuthTime()
	}
	if e := loadAuthTimeEntry(u.ID); e != nil {
		return e.signed
	}
	if e := s.buildAuthTimeEntry(u.ID, u.Source); e != nil {
		return e.signed
	}
	// 规则构建失败（DB 故障）：退回随机形态，避免把服务端故障放大成
	// 后续请求的签名 400；客户端刷新菜单即可自愈。
	return response.NewAuthTime()
}
