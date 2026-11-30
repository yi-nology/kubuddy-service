package db

import "github.com/oekit/gormx"

// SoftDelete 是整型逻辑删除标记（deleted TINYINT：0=未删 1=已删）。
//
// 实现已上移至 oekit/gormx 的 IntSoftDelete（matrix 决策 U1，gormx v0.11.0 起）；
// 这里保留类型别名，pkg/db 的既有消费方零改动。
// 语义：查询/更新自动带 deleted=0，DELETE 改写 UPDATE deleted=1；
// 按主键删除自建 WHERE IN（支持 db.Delete(&row{ID: x}) 无显式 Where 的形态）。
type SoftDelete = gormx.IntSoftDelete

const (
	// SoftDeleteAlive 未删除。
	SoftDeleteAlive = gormx.IntSoftDeleteAlive
	// SoftDeleteRemoved 已删除。
	SoftDeleteRemoved = gormx.IntSoftDeleteRemoved
)
