package mcp

// MCP 协议常量 —— 协议面的**单一真相源**。
//
// ⚠ 这三个常量原先住在 biz/service/mcp.go（服务实现层）。机器可读工具清单
// （pkg/mcp/manifest.go，issue #26）也要用它们 ⇒ 常量必须落在**协议包**里；
// 否则清单与运行时各写一份、必然漂移（判据 1：单一真相，不维护第二份手抄清单）。
const (
	// ProtocolVersion 是 MCP 协议版本（对齐原 Spring AI 的 STREAMABLE 传输）。
	ProtocolVersion = "2025-03-26"

	// ServerName 是 initialize 响应里 serverInfo.name 的取值。
	//
	// 品牌面：KuBuddy 用自己的名字（原版为 kuboard-mcp-server）。
	// 该字段仅用于客户端展示，不参与任何协议断言。
	ServerName = "kubuddy"

	// ServerVersion 是 initialize 响应里 serverInfo.version 的取值。
	ServerVersion = "1.0.0"
)
