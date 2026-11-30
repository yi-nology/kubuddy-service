#!/usr/bin/env bash
# 从反编译 Java 源码重新生成 IDL + Hertz 工程。
#
#   ./tools/gen.sh [java-root]
#
# 流程：
#   1) extract_api.py      Java → 路由表 + MCP 工具表（analysis/api-map.json）
#   2) gen_thrift_idl.py   路由表 + DTO → thrift IDL（idl/kubuddy.thrift）
#   3) hz new              thrift IDL → model / handler / router
#   4) go build            编译校验
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
JAVA_ROOT="${1:-$ROOT/../kuboard-v4-source/server/src/main/java}"
OUT="$ROOT/analysis/api-map.json"

export PATH="$PATH:$HOME/go/bin"

cd "$ROOT"
mkdir -p analysis

echo "==> 1/4 抽取路由表与 MCP 工具"
python3 tools/extract_api.py "$JAVA_ROOT" "$OUT"

echo "==> 1.5/4 生成 MCP 工具清单"
# pkg/mcp/tools.go 是 gen_mcp_tools.py 的生成物（含 verb 等 @KuboardToolMeta 元信息）。
# 不接进流水线的话，extract 改了 api-map 而 tools.go 不会跟着变 ⇒
# 「重跑流水线复现提交物」这条门禁对 MCP 工具面是空的。
python3 tools/gen_mcp_tools.py "$OUT" analysis/mcp-tools-schema.json pkg/mcp/tools.go
gofmt -w pkg/mcp/tools.go

echo "==> 2/4 生成 thrift IDL"
python3 tools/gen_thrift_idl.py "$JAVA_ROOT" "$OUT" idl/kubuddy.thrift idl/routes.meta.json

echo "==> 3/4 生成 Hertz 工程"
# hz 的 -f 不会清掉旧 handler 文件（会追加），所以先移除上一轮产物
TRASH="$HOME/.minimax/bin/mavis-trash"
for d in biz/handler/kubuddy model/kubuddy router/kubuddy; do
  [ -e "$d" ] && "$TRASH" -- "$ROOT/$d" >/dev/null
done
for f in router_gen.go router.go router/register.go main.go biz/handler/ping.go; do
  [ -e "$f" ] && "$TRASH" -- "$ROOT/$f" >/dev/null
done

# template=slim：thriftgo 只出结构体，**不生成 Read/Write serdes 与 RPC 脚手架**
# （Client/Processor/Args/Result）。这些对 HTTP 服务全是死代码（hertz 无 thrift codec、
#  全仓零引用），留着会把 github.com/apache/thrift 拖进依赖面 —— 而 thrift v0.14.0
#  起 TProtocol 全面 context 化，与本仓生成物 API 形状对不上 ⇒ 只能钉死 v0.13.0。
# 改用 slim 后 apache/thrift 整个依赖面可删，版本天花板消失。
hz new -f -I idl --idl idl/kubuddy.thrift --service kubuddy \
  --module github.com/yi-nology/kubuddy-service \
  --model_dir model --handler_dir biz/handler --router_dir router \
  --out_dir . --thriftgo 'template=slim'

echo "==> 3.5/4 改写胶水层为统一派发形态"
# hz 生成的 handler 直接返回负载、没有 Kuboard 响应信封，且业务实现写在生成文件里
# 会被下次生成冲掉。这里统一改写成 service.Invoke(ctx, c, "Ctrl.method", &req)，
# 业务实现放在 biz/service（不会被重新生成）。
python3 tools/patch_handlers.py biz/handler/kubuddy/model idl/routes.meta.json

# ⚠️ 2026-11-29 第十一轮：胶水层的**最终形态改写已收敛进 patch_handlers.py**
# （单趟产出）。原先接力式的 fix_bind_error / fix_cd_bind / fix_bind_loose /
# fix_query_params / fix_list_body 五个脚本已被其覆盖 ⇒ 不再调用；
# 它们的形态要求（宽松绑定、CD 与列表体端点不绑结构体、query 语义）
# 现在都由 patch_handlers.py 一次性写全。
#
# 另：query 参数规格表由 tools/gen_query_spec.py 从 Java 源码生成
# ⇒ biz/service/query_spec_gen.go（ISSUE-082/083 的运行时依据）。
python3 tools/gen_query_spec.py
gofmt -w biz/service/query_spec_gen.go

gofmt -w biz/handler/ >/dev/null

echo "==> 3.7/4 修补生成模型字段类型"
# Java Object → thrift string 会让嵌套 JSON 恒绑定失败（见 docs/ISSUES.md
# 「PUT system-config 恒 white500」）⇒ 生成后把 Data 改回 json.RawMessage
python3 tools/patch_model.py
gofmt -w model/ >/dev/null

echo "==> 3.6/4 恢复入口模板"
# hz new 会重新生成 main.go / router.go（会冲掉服务装配与 /mcp 路由），
# 因此真实内容放在 templates/ 下
cp tools/templates/main.go.tmpl main.go
cp tools/templates/router.go.tmpl router.go
gofmt -w main.go >/dev/null

echo "==> 3.8/4 统一导入分组（与 .golangci.yml 的 goimports 同口径）"
# gofmt 不分组；goimports -local 才会把本仓包单独分组。若流水线只跑 gofmt，
# 产物与仓内树会在 import 块上不一致 ⇒ 「重跑流水线」无法复现提交物。
if command -v goimports >/dev/null 2>&1; then
  goimports -local github.com/yi-nology/kubuddy-service -w router.go router/kubuddy biz/handler model/kubuddy
else
  echo "  (未找到 goimports，跳过；装：go install golang.org/x/tools/cmd/goimports@latest)"
fi
gofmt -w router.go router/kubuddy biz/handler model/kubuddy >/dev/null

echo "==> 4/4 编译校验"
go build ./...

echo "OK: $(grep -cE '\.(GET|POST|PUT|DELETE|PATCH)\(' router/kubuddy/model/kubuddy.go) 条路由已注册"
