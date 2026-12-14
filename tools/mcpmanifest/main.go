// Command mcpmanifest 生成机器可读 MCP 工具清单（issue #26）。
//
// 用法：
//
//	go run ./tools/mcpmanifest -out docs/mcp-tools.json
//
// 无 -out 时写 stdout。
//
// ⚠ 清单**不是手抄的**：它由 pkg/mcp 的运行时注册表现算 ⇒ 与 tools/list 逐字段一致。
// 改了工具没重生成 ⇒ pkg/mcp 里的 TestManifestMatchesCommittedFile 判红。
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/yi-nology/kubuddy-service/pkg/mcp"
)

func main() {
	out := flag.String("out", "", "输出文件路径（空 = 写 stdout）")
	flag.Parse()

	data, err := mcp.MarshalManifest()
	if err != nil {
		fmt.Fprintf(os.Stderr, "生成机器可读工具清单失败: %v\n", err)
		os.Exit(1)
	}
	if *out == "" {
		if _, err := os.Stdout.Write(data); err != nil {
			fmt.Fprintf(os.Stderr, "写 stdout 失败: %v\n", err)
			os.Exit(1)
		}
		return
	}
	if err := os.WriteFile(*out, data, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "写清单文件 %s 失败: %v\n", *out, err)
		os.Exit(1)
	}
	fmt.Printf("已生成机器可读工具清单 %s（%d 个工具）\n", *out, len(mcp.Tools)+len(mcp.PlanOnlyTools))
}
