// Package idl 仅用于把 IDL 侧的**路由元数据**编进二进制。
//
// 为什么不放在 biz/service 里 go:embed：embed 不允许 `..` 上跳父目录，
// 而元数据属于 IDL 侧（tools/gen_thrift_idl.py 产出），就地声明最贴近真相源。
package idl

import _ "embed"

// RoutesMeta 是 tools/gen_thrift_idl.py 生成的 185 条路由元数据
// （controller / http_method / hertz_path / 方法名 / 查询字段）。
//
// 消费点：biz/service/swagger.go 用它生成 OpenAPI 3.1 文档（原版由 springdoc 反射生成，
// 复刻没有注解体系 ⇒ 以「元数据 → 文档」的等价路径产出）。
//
//go:embed routes.meta.json
var RoutesMeta []byte
