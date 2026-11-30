package service

import (
	"gorm.io/gorm"
)

// errClusterNotFound 表示「按 uid 找不到集群」。
//
// 对齐原版 ClusterService.deleteClusterById：集群不存在时
// clusterEntity.getName() 抛 NPE ⇒ 全局异常处理器出 500。
var errClusterNotFound = errClusterNotFoundType{}

// errClusterNotFoundType 是 errClusterNotFound 的哨兵类型。
type errClusterNotFoundType struct{}

func (errClusterNotFoundType) Error() string { return "cluster not found" }

// txRun 在一个事务里执行 fn，返回错误即回滚。
//
// 为什么需要它（2026-11-29 第十一轮盘点的 ISSUE-079 实证）：
//
// 原版 Java 的写方法大量带 @Transactional（43 处），语义是
// 「方法内任何异常 ⇒ 整个方法的写操作全部回滚」。复刻此前没有任何事务
// 边界（grep Transaction( ⇒ 0 命中），于是「先写后抛」的路径会把半截副作用
// 留在库里。
//
// 实证（两侧同请求、同 500 响应，库内结果不同）：
//
//	DELETE /api/cluster.kuboard.cn/v4/cluster?uid=nonexistent-cluster
//	  原版：500 NPE，kb_u_group_role(scope_cluster=nonexistent-cluster) 的行存活
//	        （原版 @Transactional ⇒ NPE ⇒ 回滚）
//	  复刻：500 NPE，同一行 deleted=1（副作用留存）
//
// 且这个副作用能打穿整个授权：uid 为空串时，命中的正是 kuboard 作用域的角色
// 绑定（scope_cluster 为空串）⇒ admin 丢失 kuboard 作用域权限 ⇒ 全站 403。
//
// 语义对齐要点：
//
//   - 回滚只覆盖数据库写；缓存驱逐等进程内副作用不回滚（原版同理——
//     事务管不到 Redis 与本地缓存）。
//
//   - 回滚发生在响应写出之前：原版是「抛异常 ⇒ 事务回滚 ⇒ 全局异常处理器
//     渲染 500」，所以客户端看到的仍是 500，库里没有副作用。
func (s *Services) txRun(fn func(tx *gorm.DB) error) error {
	return s.DB.Transaction(fn)
}

// errUserGroupBindingNotFound 表示「按 uid 找不到用户组绑定」。
//
// 对齐原版 UserGroupService.deleteUserGroupByUid：记录不存在时
// ug.getKbUserId() 抛 NPE ⇒ 全局异常处理器出 500。
var errUserGroupBindingNotFound = errBindingNotFoundType{}

// errGroupRoleBindingNotFound 表示「按 uid 找不到用户组↔角色绑定」。
//
// 对齐原版 GroupRoleService.deleteGroupRoleByUid：记录不存在时
// gr.getKbGroupId() 抛 NPE ⇒ 全局异常处理器出 500。
var errGroupRoleBindingNotFound = errBindingNotFoundType{}

// errBindingNotFoundType 是绑定记录不存在哨兵的类型。
type errBindingNotFoundType struct{}

func (errBindingNotFoundType) Error() string { return "binding not found" }
