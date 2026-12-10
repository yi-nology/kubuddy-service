// Package idl 把 IDL 侧的**路由元数据与结构体定义**编进二进制。
//
// 为什么不放在 biz/service 里 go:embed：embed 不允许 `..` 上跳父目录，
// 而这些文件属于 IDL 侧（tools/gen_thrift_idl.py 产出），就地声明最贴近真相源。
package idl

import (
	"embed"
	_ "embed"
)

// RoutesMeta 是 185 条路由元数据（controller / http_method / hertz_path / java_type / binding …）。
//
// 消费点：biz/service/swagger.go 用它生成 OpenAPI 3.1 文档（原版由 springdoc 反射生成，
// 复刻没有注解体系 ⇒ 以「元数据 → 文档」的等价路径产出）。
//
//go:embed routes.meta.json
var RoutesMeta []byte

// ThriftFS 是全部域级 IDL（14 个文件、353 个 struct）。
//
// 消费点：biz/service/swagger_thrift.go 把它们解析成 OpenAPI 的 components.schemas，
// 让请求/响应体有**真实的字段模型**（而不是只有类型名）。
//
//go:embed *.thrift
var ThriftFS embed.FS
