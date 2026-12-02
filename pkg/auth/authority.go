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
	"errors"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/pkg/authz"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// ErrStaleLogin 对齐原 AccessDeniedException("[StaleLogin] …")。
var ErrStaleLogin = errors.New("[StaleLogin] 您已经在其他窗口登录，当前会话被踢出")

// ErrAccountExpired 对齐原 AccessDeniedException("[AccountExpired] …")。
var ErrAccountExpired = errors.New("[AccountExpired] 您的账号已过期")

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
// 原版是 Caffeine（config/cache/CacheUtil.java:19-25）：
// expireAfterWrite + maximumSize 两道都有 ⇒ Go 补齐同款三件套。
// 此前是裸 map 永不过期：权限判定被永久缓存盾挡住，用户状态/删除要等进程重启。
type authorityCache struct {
	mu sync.Mutex
	// m 记录每条键的缓存条目（写入时刻 + 权限内容）。
	m map[string]authorityEntry
	// ttl 是 expireAfterWrite 时长。
	ttl time.Duration
	// max 是容量上限（超过先清过期、再按最早写入淘汰）。
	max int
	// now 是时间接缝（单测注入假时钟，避免真的睡 5 分钟）。
	now func() time.Time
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

// authorityCacheTTL 对齐原版**实际生效**的 expireAfterWrite。
//
// 上游 ConfigCacheItem 字段默认 5 分钟（systemconfig/config/ConfigCache.java:209；
// CacheUtil 按 TimeUnit.MINUTES 生效），但运行态取的是**系统配置值**：
// kb_system_config 的 ConfigCache 行里 kuboardUserAuthority.expireAfterWrite = 30
// （实测原版库与复刻端库同值；maximumSize 同为 500）⇒ 取 30 分钟，与原版一致。
//
// ⚠️ Go 侧没有 ConfigCache 加载器（sysconf 只有 login/audit/oidc/menu 四个
// LoadConfig*）⇒ 取常量并在此记档；等配置面接上 LoadConfigCache 后改为读配置值。
const authorityCacheTTL = 30 * time.Minute

// authorityCacheMaxEntries 容量上限（防无界增长）。
//
// 对齐上游**实际生效**的 maximumSize = 500（kb_system_config 的 ConfigCache 行；
// 字段默认 200，见 systemconfig/config/ConfigCache.java:208）。
// 上限触发时按最早写入淘汰（淘汰是正确但昂贵的判定重建）。
const authorityCacheMaxEntries = 500

var defaultAuthorityCache = &authorityCache{
	m:   map[string]authorityEntry{},
	ttl: authorityCacheTTL,
	max: authorityCacheMaxEntries,
	now: time.Now,
}

func authKey(source, userID string) string { return source + "\x00" + userID }

// lookup 取缓存条目：条目存在且**未到 expireAfterWrite** 才算命中；
// 已过期 ⇒ 就地删除并视为未命中（下次走判定后 put 重新写入时刻）。
func (c *authorityCache) lookup(source, userID string) (authorityEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := authKey(source, userID)
	entry, ok := c.m[key]
	if !ok {
		return authorityEntry{}, false
	}
	if c.now().Sub(entry.written) >= c.ttl {
		delete(c.m, key)
		return authorityEntry{}, false
	}
	return entry, true
}

// put 写入缓存条目：先保证容量（清过期 → 仍超限则按最早写入淘汰），再刷新写入时刻。
func (c *authorityCache) put(source, userID string, authority *authz.Authority) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.max > 0 && len(c.m) >= c.max {
		c.evictLocked()
	}
	c.m[authKey(source, userID)] = authorityEntry{written: c.now(), authority: authority}
}

// evictLocked 容量淘汰（锁内调用）：先清全部过期条目，仍 >= max 则反复删除
// 写入时刻最早的条目，直到腾出位置。
func (c *authorityCache) evictLocked() {
	now := c.now()
	for k, entry := range c.m {
		if now.Sub(entry.written) >= c.ttl {
			delete(c.m, k)
		}
	}
	for c.max > 0 && len(c.m) >= c.max {
		var oldestKey string
		var oldest time.Time
		first := true
		for k, entry := range c.m {
			// 平票（同写入时刻）按键字典序兜底：t.Before 是严格小于，时间戳
			// 相同时「最早」会退化成 map 随机遍历序 ⇒ 淘汰结果不确定
			//（冻结时钟的单测必现；生产低分辨率时钟窗口内也可能同刻）。
			if first || entry.written.Before(oldest) ||
				(entry.written.Equal(oldest) && k < oldestKey) {
				oldestKey, oldest, first = k, entry.written, false
			}
		}
		if first {
			return
		}
		delete(c.m, oldestKey)
	}
}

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
	if entry, ok := defaultAuthorityCache.lookup(source, userID); ok && entry.authority != nil {
		return entry.authority, nil
	}
	a, err := authz.LoadAuthority(d, userID)
	if err != nil {
		return nil, err
	}
	defaultAuthorityCache.put(source, userID, a)
	return a, nil
}

// loadAuthorityQuiet 从库里装配权限内容；失败返回 nil（不阻断踢出判定）。
//
// 上游的 @Cacheable 方法体里「装配规则」与「踢出判定」处在同一次缓存写入：
// 缓存未命中 ⇒ 跑判定 + 装配规则 ⇒ 一起写缓存。这里把两者的错误面拆开：
// 装配失败 ⇒ 条目里不带内容但仍放行；GetAuthority 随后会自己再装配一次，
// 仍失败则由调用点渲染 500（与上游「装配抛异常 ⇒ 500」同结局）。
func loadAuthorityQuiet(d *gorm.DB, userID string) *authz.Authority {
	a, err := authz.LoadAuthority(d, userID)
	if err != nil {
		return nil
	}
	return a
}

// AuthorityUserRef 是「用户 + 来源」的引用（上游 UserGroupEntity 的
// kb_user_id / kb_user_source 两列）。
type AuthorityUserRef struct {
	UserID string
	Source string
}

// AffectedUsersByGroupID 对齐上游 UserGroupMapper.searchForAffectedUserIdsByGroupId：
//
//	SELECT distinct(ug.kb_user_id), ug.kb_user_source FROM kb_u_user_group ug
//	where ug.kb_group_id = #{groupId}
//
// ⚠ 上游这条查询**不带 deleted 过滤**（软删的成员关系也算进受影响用户）⇒ 照抄。
func AffectedUsersByGroupID(d *gorm.DB, groupID string) []AuthorityUserRef {
	var rows []AuthorityUserRef
	d.Raw("SELECT DISTINCT kb_user_id, kb_user_source FROM kb_u_user_group "+
		"WHERE kb_group_id = ?", groupID).Scan(&rows)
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
	var rows []AuthorityUserRef
	d.Raw("SELECT DISTINCT ug.kb_user_id, ug.kb_user_source FROM kb_u_group_role gr "+
		"JOIN kb_u_user_group ug ON gr.kb_group_id = ug.kb_group_id "+
		"WHERE gr.kb_role_id = ?", roleID).Scan(&rows)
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
	defaultAuthorityCache.mu.Lock()
	defer defaultAuthorityCache.mu.Unlock()
	delete(defaultAuthorityCache.m, authKey(source, userID))
}

// EvictAllAuthority 清空权威缓存（diagnostics cache-evict）。
func EvictAllAuthority() {
	defaultAuthorityCache.mu.Lock()
	defer defaultAuthorityCache.mu.Unlock()
	defaultAuthorityCache.m = map[string]authorityEntry{}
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

// CheckAuthority 跑踢出/过期判定（缓存命中时直接放行）。
//
// 对应 getCachedKuboardUserAuthority 的 dao 分支；非 dao（oidc/webhook）不检查。
//
// 查不到 dao 行时对齐原版（KuboardUserAuthorityCacheSupport.java:76-86）：
// 先按 username=userId 兜底查 webhook 行，仍查不到 ⇒ KbAssert 401
// 「不能根据用户 ID … 查找到用户信息」——**不放行**。本仓删除是软删
// （deleted=1 的行查不到）⇒ 这条分支正是「已删除用户」的常态，
// 此前直接 return nil 等于给被删用户发了永久绿灯。
func CheckAuthority(d *gorm.DB, u *User) error {
	if u == nil {
		return nil
	}
	if u.Source != SourceDAO {
		defaultAuthorityCache.put(u.Source, u.ID, loadAuthorityQuiet(d, u.ID))
		return nil
	}
	if _, ok := defaultAuthorityCache.lookup(u.Source, u.ID); ok {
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
		// 兜底命中：原版此后切到 webhook 身份评估规则，**不再跑**
		// staleLogin / accountExpired 判定（那两段在 dao 行的 else 分支里）
		// ⇒ 这里同样放行并写缓存（缓存键仍是原 (dao, userId) —— @Cacheable
		// 的键在方法执行前就按入参算好了）。
		defaultAuthorityCache.put(u.Source, u.ID, loadAuthorityQuiet(d, u.ID))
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
	defaultAuthorityCache.put(u.Source, u.ID, loadAuthorityQuiet(d, u.ID))
	return nil
}
