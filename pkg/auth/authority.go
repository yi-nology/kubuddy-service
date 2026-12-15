package auth

// 权威缓存与踢出判定 —— 复刻原实现
// cn.kuboard.security.KuboardUserAuthorityCacheSupport.getCachedKuboardUserAuthority
// 的 dao 分支语义：
//
//   - staleLoginEnabled = !ConfigLogin.allowMultipleLogins（默认 false ⇒ 开启）
//   - 缓存命中 ⇒ 放行（缓存盾：判定只在缓存重建时跑）
//   - 缓存未命中 ⇒ 查 kb_u_user：
//     · TokenID != null 且 != last_login_token_id ⇒ [StaleLogin]（踢出）
//     · accountExpired()（status != enabled 或 user_expiry_date 已过）⇒ [AccountExpired]
//     · 通过 ⇒ 写入缓存
//
// ⚠ 2026-12-02（ISSUE-119）：缓存的**内容**从「判定通过」这个标记升级成
// **权限规则本身** —— 上游 @Cacheable("KuboardUserAuthority") 缓存的是整个
// KuboardUserAuthority 对象（三张规则表），授权判定读的是**写入时刻的规则**。
// 复刻端此前只缓存判定标记、规则每次重算 ⇒ 权限变更**立即**生效，与上游不一致。
//
// 驱逐点（对齐原 @CacheEvict 位置）：
//   - login-menu 每次调用（LoginServiceMenu 先 evict 再 getKuboardUserAuthority）
//   - diagnostics cache-evict（target=authority/all）
//   - 用户组/角色/用户组绑定/组-角色绑定变更
//     （UserGroupService/GroupRoleService/RoleService/GroupService）
//
// ⚠ **集群删除不在驱逐点**：原版 ClusterService.deleteClusterById 直接删
// kb_u_group_role 行（ClusterService.java:492-494），从不碰权限缓存
// ⇒ 被删掉的权限在缓存过期 / 被驱逐前仍然生效。复刻端照此语义。
//
// 登录**不**驱逐（LoginService 无 @CacheEvict）⇒ 新登录不会立即踢旧会话的
// 缓存盾，与原版一致。

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"gorm.io/gorm"

	"github.com/oekit/concurrency/singleflight"
	"github.com/oekit/pkg/cache"

	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// ErrStaleLogin 对齐原 AccessDeniedException("[StaleLogin] …")。
var ErrStaleLogin = errors.New("[StaleLogin] 您已经在其他窗口登录，当前会话被踢出")

// ErrAccountExpired 对齐原 AccessDeniedException("[AccountExpired] …")。
var ErrAccountExpired = errors.New("[AccountExpired] 您的账号已过期")

// ErrAccountDisabled 对齐原 AccessDeniedException("[AccountDisabled] …")
// （KuboardUserAuthorityCacheSupport.java:96-101 的 webhook 分支）。
var ErrAccountDisabled = errors.New("[AccountDisabled] 您的账号已被禁用")

// UserRowMissingError 对齐原 KbAssert.NotNull(…, UNAUTHORIZED,
// "不能根据用户 ID … 查找到用户信息") ⇒ KuboardException（**不是**
// AccessDeniedException）——渲染点据此分族：
//
//   - [StaleLogin]/[AccountExpired]（AccessDeniedException）⇒
//     CustomAccessDeniedHandler 的 "[" 分支：HTTP 401 + body code 403；
//   - 本错误（KuboardException）⇒ controller 位走 @ExceptionHandler ⇒
//     HTTP 401 + body code 401；chain/filter 位逃逸到容器错误派发 ⇒
//     500 白标（与分析器 KuboardException 同型同位，黄金矩阵已证该族）。
type UserRowMissingError struct{ UserID string }

func (e *UserRowMissingError) Error() string {
	return "不能根据用户 ID " + e.UserID + " 查找到用户信息"
}

// authorityCache 对应 @Cacheable("KuboardUserAuthority")：键 = (userSource, userId)。
//
// 原版是 Caffeine（config/cache/CacheUtil.java:19-25）：expireAfterWrite +
// maximumSize 两道都有。此处不再手写这两道，直接落 oekit/pkg/cache.LocalCache
// ——它与 Caffeine 的两道语义逐项同形：
//
//	ttl / TTL              ≡ expireAfterWrite（写后过期；读命中不刷新）
//	max / MaxSize+FIFO     ≡ maximumSize（按最早写入淘汰，与原实现同序）
//	NoBackgroundSweep      ≡ 读路径惰性删除（不新增常驻清扫协程）
//
// 回源（LoadAuthority）用 oekit/concurrency/singleflight 合并同键并发：
// 缓存刚过期时，一个页面的十几次并发请求只打一次库，而不是十几次（防击穿）。
type authorityCache struct {
	cache *cache.LocalCache[authorityEntry]
	// ttl 是 expireAfterWrite 时长。
	ttl time.Duration
	// max 是容量上限（按最早写入淘汰）。
	max int
	// now 是时间接缝（单测注入假时钟，避免真的睡 30 分钟）。
	now func() time.Time
	// flight 合并同键并发回源（防缓存击穿）。
	flight *singleflight.Flight[*authz.Authority]
}

// newAuthorityCache 构造权威缓存；now 为 nil 时用 time.Now（单测注入假时钟）。
func newAuthorityCache(ttl time.Duration, max int, now func() time.Time) *authorityCache {
	if now == nil {
		now = time.Now
	}
	c := &authorityCache{
		ttl:    ttl,
		max:    max,
		now:    now,
		flight: singleflight.New[*authz.Authority](),
	}
	c.cache = cache.NewLocalCache(cache.LocalConfig[authorityEntry]{
		TTL:               ttl,
		MaxSize:           max,
		Now:               now,
		NoBackgroundSweep: true,
		EvictPolicy:       cache.EvictFIFO,
	})
	return c
}

// authorityEntry 是 @Cacheable("KuboardUserAuthority") 的缓存条目：
// 写入时刻（expireAfterWrite 判定依据）+ 权限内容（三张规则表）。
//
// ⚠ 上游缓存的是**整个权限对象** ⇒ 授权判定读的是写入时刻的规则，而不是
// 当前库的规则；且 cluster 删除（ClusterService.java:492-494 直接删
// kb_u_group_role 行）**不驱逐**这个缓存 ⇒ 被删掉的权限在缓存过期 / 被驱逐前
// **仍然生效**。复刻端此前只缓存「判定通过」这个标记（规则每次重算）
// ⇒ 权限**立即**生效 ⇒ 与上游不一致（ISSUE-119 的收口点）。
type authorityEntry struct {
	written   time.Time
	authority *authz.Authority
}

// authorityCacheTTL / authorityCacheMaxEntries 是**兜底默认**（= 首次启动写库的
// canonical ConfigCache 值：kuboardUserAuthority 30 分钟 / 500 条）。
//
// 运行态参数来自 kb_system_config 的 ConfigCache 行（sysconf.LoadConfigCache），
// 由启动路径调用 ConfigureAuthorityCache 覆盖（对齐上游 CaffeineConfig：
// registerCustomCache 用系统配置值建实例）；行缺失/参数非正时才落这两个默认。
//
// ConfigCacheItem 的字段初始值是 5 分钟 / 200（ConfigCache.java:207-209），
// 与「写库默认值」30 分钟 / 500 不是一回事——这里取后者。
const (
	authorityCacheTTL        = 30 * time.Minute
	authorityCacheMaxEntries = 500
)

// defaultAuthorityCache 是当前生效的缓存实例。用 atomic 换新而不是原地改参数：
// oekit LocalCache 的 TTL / 容量在构造时固定，而上游 CaffeineConfig 在启动与
// ContextRefreshedEvent 时 registerCustomCache 建的是**新实例**（旧条目全丢），
// 换实例与上游语义一致。
var defaultAuthorityCache atomic.Pointer[authorityCache]

func init() {
	defaultAuthorityCache.Store(newAuthorityCache(authorityCacheTTL, authorityCacheMaxEntries, time.Now))
}

// currentAuthorityCache 取当前生效实例（ConfigureAuthorityCache 可能已换过）。
func currentAuthorityCache() *authorityCache { return defaultAuthorityCache.Load() }

// ConfigureAuthorityCache 用 ConfigCache.kuboardUserAuthority 重建权威缓存，
// 对齐上游 CaffeineConfig.initCacheManager 的 registerCustomCache（每次重建都是
// 新实例，旧条目全丢）。复刻端没有 Nacos 刷新事件，由启动路径调用一次。
//
// 非正参数回退默认：oekit LocalCache 的 TTL=0 / MaxSize=0 表示「不限制」，与
// Caffeine 的 0（立即过期 / 不缓存）语义相反 ⇒ sysconf.ConfigCacheItem 把非正值
// 转成 0，在这里兜底成默认值。

// AuthorityCacheParams 返回当前权威缓存的 (ttl, max)（诊断与接线测试用）。
func AuthorityCacheParams() (time.Duration, int) {
	c := currentAuthorityCache()
	return c.ttl, c.max
}

func ConfigureAuthorityCache(ttl time.Duration, maxEntries int) {
	if ttl <= 0 {
		ttl = authorityCacheTTL
	}
	if maxEntries <= 0 {
		maxEntries = authorityCacheMaxEntries
	}
	defaultAuthorityCache.Store(newAuthorityCache(ttl, maxEntries, time.Now))
}

func authKey(source, userID string) string { return source + "\x00" + userID }

// lookup 取缓存条目：条目存在且**未到 expireAfterWrite** 才算命中；
// 已过期 ⇒ 读路径惰性删除并视为未命中（下次走判定后 put 重新写入时刻）。
func (c *authorityCache) lookup(source, userID string) (authorityEntry, bool) {
	entry, err := c.cache.Get(context.Background(), authKey(source, userID))
	if err != nil || entry == nil {
		return authorityEntry{}, false
	}
	return *entry, true
}

// put 写入缓存条目（刷新写入时刻；容量满时按最早写入淘汰，见 newAuthorityCache）。
func (c *authorityCache) put(source, userID string, authority *authz.Authority) {
	_ = c.cache.Set(context.Background(), authKey(source, userID),
		&authorityEntry{written: c.now(), authority: authority})
}

// load 合并同键并发回源（oekit singleflight）：同一时刻只有一个 goroutine
// 真的查库，其余等待并共享同一结果（含错误），过期瞬间不会把库打穿。
func (c *authorityCache) load(source, userID string, fn func() (*authz.Authority, error)) (*authz.Authority, error) {
	key := authKey(source, userID)
	return c.flight.Do(context.Background(), key, func(context.Context) (*authz.Authority, error) {
		return fn()
	})
}

// evict 驱逐单个键（对应上游 @CacheEvict）。
func (c *authorityCache) evict(source, userID string) {
	_ = c.cache.Del(context.Background(), authKey(source, userID))
}

// clear 清空全部条目（diagnostics cache-evict）。
func (c *authorityCache) clear() { c.cache.Clear() }

// GetAuthority 取该用户的权限内容（对齐上游
// KuboardUserAuthorityCacheSupport.getCachedKuboardUserAuthority 的缓存语义）。
//
// 上游 @Cacheable("KuboardUserAuthority") 缓存的是**整个权限对象** ⇒ 授权判定
// 读的是**写入时刻的规则**，而不是当前库的规则。本函数是复刻端的对等物：
//
//   - 命中 ⇒ 直接返回缓存内容（不查库）；
//   - 未命中 / 缓存内容为空 ⇒ 从库里装配（authz.LoadAuthority）并写缓存。
//
// ⚠ 调用点影响面：授权判定改走缓存后，**不经 RBAC 写路径**的库变更
// （典型：cluster 删除直接删 kb_u_group_role 行）在缓存过期 / 被驱逐前不生效
// ⇒ 与上游一致（上游同样不驱逐）。
func GetAuthority(d *gorm.DB, source, userID string) (*authz.Authority, error) {
	if entry, ok := currentAuthorityCache().lookup(source, userID); ok && entry.authority != nil {
		return entry.authority, nil
	}
	a, err := currentAuthorityCache().load(source, userID, func() (*authz.Authority, error) {
		return authz.LoadAuthority(d, userID)
	})
	if err != nil {
		return nil, err
	}
	if a != nil {
		currentAuthorityCache().put(source, userID, a)
	}
	return a, nil
}

// loadAuthorityQuiet 从库里装配权限内容；失败返回 nil（不阻断踢出判定）。
//
// 上游的 @Cacheable 方法体里「装配规则」与「踢出判定」处在同一次缓存写入：
// 缓存未命中 ⇒ 跑判定 + 装配规则 ⇒ 一起写缓存。这里把两者的错误面拆开：
// 装配失败 ⇒ 条目里不带内容但仍放行；GetAuthority 随后会自己再装配一次，
// 仍失败则由调用点渲染 500（与上游「装配抛异常 ⇒ 500」同结局）。
func (c *authorityCache) loadQuiet(source, userID string, d *gorm.DB) *authz.Authority {
	a, err := c.load(source, userID, func() (*authz.Authority, error) {
		return authz.LoadAuthority(d, userID)
	})
	if err != nil {
		return nil
	}
	return a
}

// AuthorityUserRef 是「用户 + 来源」的引用（上游 UserGroupEntity 的
// kb_user_id / kb_user_source 两列）。
//
// ⚠ 列名是 kb_user_id / kb_user_source（不是 user_id / source）：必须显式给
// gorm column 标签，否则 Raw().Scan(&[]) 按列名匹配不到字段 ⇒ 全零值 ⇒
// 收集结果恒空 ⇒ 写路径的权限缓存驱逐静默失效（2026-12-15 批量查询改造时发现）。
type AuthorityUserRef struct {
	UserID string `gorm:"column:kb_user_id"`
	Source string `gorm:"column:kb_user_source"`
}

// AffectedUsersByGroupID 对齐上游 UserGroupMapper.searchForAffectedUserIdsByGroupId：
//
//	SELECT distinct(ug.kb_user_id), ug.kb_user_source FROM kb_u_user_group ug
//	where ug.kb_group_id = #{groupId}
//
// ⚠ 上游这条查询**不带 deleted 过滤**（软删的成员关系也算进受影响用户）⇒ 照抄。
func AffectedUsersByGroupID(d *gorm.DB, groupID string) []AuthorityUserRef {
	return AffectedUsersByGroupIDs(d, groupID)
}

// AffectedUsersByGroupIDs 是 AffectedUsersByGroupID 的批量形态：一条 IN 查询
// 收齐若干组下的受影响用户（与逐个调用后并集语义一致，SQL 面从 N 次降到 1 次）。
func AffectedUsersByGroupIDs(d *gorm.DB, groupIDs ...string) []AuthorityUserRef {
	if len(groupIDs) == 0 {
		return nil
	}
	var rows []AuthorityUserRef
	d.Raw("SELECT DISTINCT kb_user_id, kb_user_source FROM kb_u_user_group "+
		"WHERE kb_group_id IN ?", groupIDs).Scan(&rows)
	return rows
}

// AffectedUsersByRoleID 对齐上游 UserGroupMapper.searchForAffectedUserIdsByRoleId：
//
//	SELECT distinct(ug.kb_user_id), ug.kb_user_source FROM kb_u_group_role gr
//	RIGHT JOIN kb_u_user_group ug on gr.kb_group_id = ug.kb_group_id
//	where gr.kb_role_id = #{roleId}
//
// ⚠ 同样**不带 deleted 过滤** ⇒ 照抄。
func AffectedUsersByRoleID(d *gorm.DB, roleID string) []AuthorityUserRef {
	return AffectedUsersByRoleIDs(d, roleID)
}

// AffectedUsersByRoleIDs 是 AffectedUsersByRoleID 的批量形态（WHERE ... IN ?）。
func AffectedUsersByRoleIDs(d *gorm.DB, roleIDs ...string) []AuthorityUserRef {
	if len(roleIDs) == 0 {
		return nil
	}
	var rows []AuthorityUserRef
	d.Raw("SELECT DISTINCT ug.kb_user_id, ug.kb_user_source FROM kb_u_group_role gr "+
		"JOIN kb_u_user_group ug ON gr.kb_group_id = ug.kb_group_id "+
		"WHERE gr.kb_role_id IN ?", roleIDs).Scan(&rows)
	return rows
}

// EvictAuthorities 逐个驱逐一批用户的权限缓存（上游 evictCachedKuboardUserAuthority
// 的逐用户调用形态）。
func EvictAuthorities(users []AuthorityUserRef) {
	for _, u := range users {
		EvictAuthority(u.Source, u.UserID)
	}
}

// EvictAuthority 驱逐单个用户的权威缓存（对应 evictCachedKuboardUserAuthority）。
func EvictAuthority(source, userID string) {
	currentAuthorityCache().evict(source, userID)
}

// EvictAllAuthority 清空权威缓存（diagnostics cache-evict）。
func EvictAllAuthority() {
	currentAuthorityCache().clear()
}

// AllowMultipleLoginsProvider 返回"是否允许多端登录"。
//
// 对齐原版 KuboardUserAuthorityCacheSupport:91-97：
//
//	boolean staleLoginEnabled = !configLogin.isAllowMultipleLogins();
//	if (staleLoginEnabled && tokenId != null && !tokenId.equals(lastLoginTokenId))
//	    throw new AccessDeniedException("[StaleLogin] 您已经在其他窗口登录，当前会话被踢出");
//
// ⚠️ 2026-11-21 修复：此前 Go 侧**从不读** ConfigLogin.allowMultipleLogins
// ⇒ 管理员把该开关置 true 后，Go 仍会持续把合法旧会话踢掉。
//
// 由 main 在启动时注入（读 ConfigLogin.allowMultipleLogins）。
// 为 nil 时按"不允许多端登录"处理（= 原版默认值，保守）。
var AllowMultipleLoginsProvider func() bool

// SetAllowMultipleLoginsProvider 注入"是否允许多端登录"的配置读取器。
func SetAllowMultipleLoginsProvider(fn func() bool) { AllowMultipleLoginsProvider = fn }

// CheckAuthority 跑踢出/过期/禁用判定（缓存命中时直接放行）。
//
// 对应 getCachedKuboardUserAuthority（KuboardUserAuthorityCacheSupport.java:66-102）：
//
//   - dao 分支：selectById 查不到 ⇒ 按 username 兜底查 webhook 行；仍查不到 ⇒
//     KbAssert 401「不能根据用户 ID … 查找到用户信息」——**不放行**。本仓删除是
//     软删（deleted=1 的行查不到）⇒ 这条分支正是「已删除用户」的常态。
//   - **独立于 dao 分支的 webhook 禁用判定**（原版 :96-101）：userSource == webhook
//     ⇒ selectById(userId)，行存在且 status == disabled ⇒
//     AccessDeniedException("[AccountDisabled] 您的账号已被禁用")。
//     dao→webhook 兜底命中时原版把 userSource/userId 切到 webhook 行 ⇒ 同一段
//     判定落在兜底命中的那行上。oidc 不判（原版同）。
//   - 缓存命中 ⇒ 放行（@Cacheable 的缓存盾：判定只在缓存重建时跑；键 = 入参
//     (userSource, userId)，方法执行前算好 ⇒ 兜底分支仍写原 dao 键）。
func CheckAuthority(d *gorm.DB, u *User) error {
	if u == nil {
		return nil
	}
	if u.Source != SourceDAO {
		// 非 dao 分支：与 dao 分支同款缓存盾（命中即放行）。
		if _, ok := currentAuthorityCache().lookup(u.Source, u.ID); ok {
			return nil
		}
		// 仅 webhook 判账号状态（对齐原版 :96-101 的独立判定段）；oidc 不判。
		if u.Source == SourceWebhook {
			if err := checkWebhookAccountDisabled(d, u.ID); err != nil {
				return err
			}
		}
		currentAuthorityCache().put(u.Source, u.ID, currentAuthorityCache().loadQuiet(u.Source, u.ID, d))
		return nil
	}
	if _, ok := currentAuthorityCache().lookup(u.Source, u.ID); ok {
		return nil
	}
	var row db.TableUser
	if err := d.Where("id = ?", u.ID).First(&row).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			// 「行不存在」之外的其它错误（如 DB 不可达）维持既有保守放行，
			// 本轮只动行不存在分支（评审口径）。
			return nil
		}
		// 兜底查 webhook 行（原版 findWebhookEntityByUsername：把 userId 当
		// username 查 source=webhook —— 原样保留该语义）。
		var webhookRow db.TableUser
		if err := d.Where("username = ? AND source = ?", u.ID, SourceWebhook).
			First(&webhookRow).Error; err != nil {
			return &UserRowMissingError{UserID: u.ID}
		}
		// 兜底命中：原版把 userSource/userId 切到 webhook 行 ⇒ 随后的独立 webhook
		// 判定段（:96-101）落在**这行**上：status == disabled ⇒ 账号禁用。
		// staleLogin / accountExpired 仍不跑（那两段在 dao 行的 else 分支里）。
		if webhookRow.Status == "disabled" {
			return ErrAccountDisabled
		}
		// 放行并写缓存（缓存键仍是原 (dao, userId) —— @Cacheable
		// 的键在方法执行前就按入参算好了）。
		currentAuthorityCache().put(u.Source, u.ID, currentAuthorityCache().loadQuiet(u.Source, u.ID, d))
		return nil
	}
	// StaleLogin：getTokenId() != null && !getTokenId().equals(last_login_token_id)
	// （last_login_token_id 为 NULL 时 equals 为 false ⇒ 踢）
	// ⚠️ allowMultipleLogins=true 时原版 staleLoginEnabled=false ⇒ **不踢**。
	if u.TokenID != "" && (row.LastLoginTokenID == nil || u.TokenID != *row.LastLoginTokenID) {
		if AllowMultipleLoginsProvider == nil || !AllowMultipleLoginsProvider() {
			return ErrStaleLogin
		}
	}
	// accountExpired()：status == null || status != enabled；user_expiry_date 已过
	if row.Status != "enabled" {
		return ErrAccountExpired
	}
	if row.UserExpiryDate != nil && row.UserExpiryDate.Before(time.Now()) {
		return ErrAccountExpired
	}
	currentAuthorityCache().put(u.Source, u.ID, currentAuthorityCache().loadQuiet(u.Source, u.ID, d))
	return nil
}

// CheckMCPAccountStatus 判定 MCP 面（API Key 认证）的账号可用性。
//
// 为什么不能直接复用 CheckAuthority：那条路径是给 HTTP/JWT 用的，包含
// StaleLogin（按 last_login_token_id 踢人）与「用户行缺失即 401」——MCP 没有
// token id 语义，且 API Key 认证阶段（authenticateByAccessKey）已经用
// kb_u_user 行解析出用户 ⇒ 行必然存在；把「缺行」当拒绝反而只会在单测夹具
// 上误伤。
//
// 原版语义：工具方法内的 provider.checkAuthority 走权威缓存 ⇒ dao 分支的
// accountExpired()（status != enabled 或 user_expiry_date 已过）与 webhook
// 分支的 [AccountDisabled] 都会生效。这里只做这两项，不碰缓存（避免把
// 「加载失败」写进缓存）。
func CheckMCPAccountStatus(d *gorm.DB, u *User) error {
	if u == nil || d == nil {
		return nil
	}
	var row db.TableUser
	if err := d.Where("id = ?", u.ID).First(&row).Error; err != nil {
		// 行不存在 / DB 错误：API Key 认证阶段已保证行存在；这里保守放行，
		// 与 CheckAuthority 对 DB 错误的既有口径一致。
		return nil
	}
	if row.Status == "disabled" {
		return ErrAccountDisabled
	}
	if row.Status != "enabled" {
		return ErrAccountExpired
	}
	if row.UserExpiryDate != nil && row.UserExpiryDate.Before(time.Now()) {
		return ErrAccountExpired
	}
	return nil
}

// checkWebhookAccountDisabled 对齐原版**独立于 dao 分支**的 webhook 禁用判定
// （KuboardUserAuthorityCacheSupport.java:96-101）：
//
//	UserEntity webhookEntity = userMapper.selectById(userId);
//	if (webhookEntity != null && KuboardUserStatusEnum.disabled.equals(webhookEntity.getStatus()))
//	    throw new AccessDeniedException("[AccountDisabled] 您的账号已被禁用");
//
// 行不存在（webhookEntity == null）或其它 DB 错误 ⇒ 原版不抛 ⇒ 保守放行。
func checkWebhookAccountDisabled(d *gorm.DB, userID string) error {
	var row db.TableUser
	if err := d.Where("id = ?", userID).First(&row).Error; err != nil {
		// 行不存在 / DB 错误：原版 webhookEntity == null 时不抛 ⇒ 放行。
		return nil
	}
	if row.Status == "disabled" {
		return ErrAccountDisabled
	}
	return nil
}
