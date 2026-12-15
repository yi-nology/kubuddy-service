package service

// RBAC 写路径的权限缓存驱逐 —— 对齐上游 @CacheEvict 的位置。
//
// 上游的权限缓存（KuboardUserAuthorityCacheSupport.evictCachedKuboardUserAuthority）
// 在下列写路径上被**逐用户**驱逐：
//
//	UserGroupService  create(137) / delete(350) / update(367)
//	GroupRoleService  create(114) / delete(181)
//	RoleService       delete(180) / update(208)
//	GroupService      delete(192) / update(207)
//	UserService       webhook 用户状态变更(764)
//
// 复刻端此前**只在** login-menu（menu.go:112）与 diagnostics cache-evict
// （diagnostics.go:1419/1424）驱逐 ⇒ 与上游不一致：上游「RBAC 写完即刻生效」，
// 复刻端要等缓存过期（30 分钟）⇒ 本文件补齐。
//
// ⚠ **集群删除不在驱逐点**（上游 ClusterService.deleteClusterById 直接删
// kb_u_group_role 行，从不碰权限缓存）⇒ 复刻端同样不驱逐。
//
// 收集与驱逐**必须分开**：删除类操作要先收集受影响用户、再删、最后驱逐
// （上游 GroupService.deleteGroup.java:187-192 就是这个次序）—— 删完再查
// 就查不到成员了。

import (
	"github.com/yi-nology/kubuddy-service/pkg/auth"
	"github.com/yi-nology/kubuddy-service/pkg/db"
)

// authAffectedGroupUsers 收集某组下全部成员的权限缓存引用。
// 对齐上游 UserGroupMapper.searchForAffectedUserIdsByGroupId。
func (s *Services) authAffectedGroupUsers(groupIDs ...string) []auth.AuthorityUserRef {
	// 一条 IN 查询收齐全部组（原为逐组一次查询）⇒ 批量删除 N 组从 N 次降到 1 次。
	return auth.AffectedUsersByGroupIDs(s.DB, groupIDs...)
}

// authAffectedRoleUsers 收集某角色绑定下全部成员的权限缓存引用。
// 对齐上游 UserGroupMapper.searchForAffectedUserIdsByRoleId。
func (s *Services) authAffectedRoleUsers(roleIDs ...string) []auth.AuthorityUserRef {
	return auth.AffectedUsersByRoleIDs(s.DB, roleIDs...)
}

// authAffectedUserGroupUsers 收集若干「用户-组」绑定行对应的成员引用。
// 对齐上游 UserGroupService.deleteUserGroupByUid：先 selectById 取 kb_user_id /
// kb_user_source（UserGroupService.java:345-347），删除后再驱逐。
func (s *Services) authAffectedUserGroupUsers(bindingIDs ...string) []auth.AuthorityUserRef {
	if len(bindingIDs) == 0 {
		return nil
	}
	// 批量取绑定行（原为逐行 First）：按入参 id 顺序回填，保持驱逐次序与逐个查询时一致。
	var rows []db.TableUserGroup
	if err := s.DB.Where("id IN ?", bindingIDs).Find(&rows).Error; err != nil {
		return nil
	}
	byID := make(map[string]db.TableUserGroup, len(rows))
	for i := range rows {
		byID[rows[i].ID] = rows[i]
	}
	out := make([]auth.AuthorityUserRef, 0, len(bindingIDs))
	for _, id := range bindingIDs {
		if row, ok := byID[id]; ok {
			out = append(out, auth.AuthorityUserRef{UserID: row.KBUserID, Source: row.KBUserSource})
		}
	}
	return out
}

// authAffectedGroupRoleUsers 收集若干「组-角色」绑定行所在组的成员引用。
// 对齐上游 GroupRoleService.deleteGroupRoleByUid：先 selectById 取 kb_group_id
// （GroupRoleService.java:177-179），删除后再驱逐该组下的用户。
func (s *Services) authAffectedGroupRoleUsers(bindingIDs ...string) []auth.AuthorityUserRef {
	if len(bindingIDs) == 0 {
		return nil
	}
	var rows []db.TableGroupRole
	if err := s.DB.Where("id IN ?", bindingIDs).Find(&rows).Error; err != nil {
		return nil
	}
	byID := make(map[string]db.TableGroupRole, len(rows))
	for i := range rows {
		byID[rows[i].ID] = rows[i]
	}
	groupIDs := make([]string, 0, len(bindingIDs))
	for _, id := range bindingIDs {
		if row, ok := byID[id]; ok {
			groupIDs = append(groupIDs, row.KBGroupID)
		}
	}
	return s.authAffectedGroupUsers(groupIDs...)
}

// authEvictUsers 逐个驱逐权限缓存（上游 evictCachedKuboardUserAuthority 的
// 逐用户调用形态）。
func (s *Services) authEvictUsers(users []auth.AuthorityUserRef) {
	auth.EvictAuthorities(users)
}

// authEvictUser 驱逐单个用户的权限缓存。
func (s *Services) authEvictUser(source, userID string) {
	auth.EvictAuthority(source, userID)
}
