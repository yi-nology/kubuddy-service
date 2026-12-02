#!/usr/bin/env bash
# 从反编译 Java 源码重新生成 IDL + Hertz 工程。
#
#   ./tools/gen.sh [java-root]
#
# 流程：
#   1) extract_api.py      Java → 路由表 + MCP 工具表（analysis/api-map.json）
#   2) gen_thrift_idl.py   路由表 + DTO → thrift IDL（idl/<域>.thrift）
#   3) hz new / hz update  thrift IDL → model / handler / router（每域一个 Go 包）
#   4) patch_* 改写胶水层 + migrate 迁移手写代码 + go build 编译校验
#
# ⚠️ **IDL 拆分维度 = 上游 Java 包第 3 段**（cn.kuboard.<域>.*）：
#    一个域 = 一个 IDL 文件 = 一个 Go 包（model/<域>、biz/handler/<域>、
#    router/<域>）。跨域引用走 thrift include + Go import，类型只存在一份。
#
# ⚠️ **文件名 = 包名**：IDL 里没有 namespace 行 ⇒ thriftgo 用**文件名**派生
#    Go 包名 ⇒ auth.thrift ⇒ package auth。改文件名就是改包名。
#
# ⚠️ **唯一真相源是生成物**：
#    「某个类型属于哪个域」由 tools/dommap.py 读 model/<域>/<域>.go 得出，
#    不靠手抄 thriftgo 的命名规则，也不靠「目录名 == 域」的间接推断。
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

echo "==> 2/4 生成 thrift IDL（按域拆成多个文件）"
# 第三个参数是**输出目录**（不是文件）⇒ 写出 idl/<域>.thrift，
# 并清掉上一轮的旧文件（含拆分前的单体 idl/kubuddy.thrift）。
python3 tools/gen_thrift_idl.py "$JAVA_ROOT" "$OUT" idl idl/routes.meta.json

# 域清单 = IDL 文件名（= 生成物的一一对应）
IDLS=()
DOMAINS=()
for f in idl/*.thrift; do
  [ -e "$f" ] || continue
  IDLS+=("$f")
  DOMAINS+=("$(basename "$f" .thrift)")
done
if [ "${#IDLS[@]}" -eq 0 ]; then
  echo "没有可用的 IDL（idl/*.thrift 为空）" >&2
  exit 1
fi
echo "  IDL ${#IDLS[@]} 个：$(basename "${IDLS[0]}") … $(basename "${IDLS[$(( ${#IDLS[@]} - 1 ))]}")"

echo "==> 3/4 生成 Hertz 工程"
# hz 的 -f 不会清掉旧 handler 文件（会追加），所以先移除上一轮产物。
# 目录名 = 域名；此外还要清掉历史命名（kubuddy_<域>）留下的目录。
TRASH="$HOME/.minimax/bin/mavis-trash"
for d in "${DOMAINS[@]}"; do
  for p in "model/$d" "biz/handler/$d" "router/$d"; do
    [ -e "$p" ] && "$TRASH" -- "$ROOT/$p" >/dev/null
  done
done
for p in model/kubuddy* biz/handler/kubuddy* router/kubuddy*; do
  [ -e "$p" ] && "$TRASH" -- "$ROOT/$p" >/dev/null
done
for f in router_gen.go router.go router/register.go main.go biz/handler/ping.go; do
  [ -e "$f" ] && "$TRASH" -- "$ROOT/$f" >/dev/null
done

# hz 的 thriftgo 插件**一次只吃一个 IDL**（传多个会报
# "require exactly 1 argument for the IDL parameter"）⇒ 首个用 hz new（建工程骨架），
# 其余逐个 hz update 并入；hz update 会把各域的 router 包合并进 router/register.go。
#
# hz new 会**覆盖仓内 .gitignore**（换成 hz 自带模板）⇒ 留副本，退出时还原。
GITIGNORE_BAK="$(mktemp)"
cp .gitignore "$GITIGNORE_BAK"
restore_gitignore() {
  if [ -f "$GITIGNORE_BAK" ]; then
    cp "$GITIGNORE_BAK" .gitignore
    rm -f "$GITIGNORE_BAK"
  fi
}
trap restore_gitignore EXIT

# template=slim：thriftgo 只出结构体，**不生成 Read/Write serdes 与 RPC 脚手架**
# （Client/Processor/Args/Result）。这些对 HTTP 服务全是死代码（hertz 无 thrift codec、
#  全仓零引用），留着会把 github.com/apache/thrift 拖进依赖面 —— 而 thrift v0.14.0
#  起 TProtocol 全面 context 化，与本仓生成物 API 形状对不上 ⇒ 只能钉死 v0.13.0。
# 改用 slim 后 apache/thrift 整个依赖面可删，版本天花板消失。
hz new -f -I idl --idl "${IDLS[0]}" --service kubuddy --sort_router \
  --module github.com/yi-nology/kubuddy-service \
  --model_dir model --handler_dir biz/handler --router_dir router \
  --out_dir . --thriftgo 'template=slim'

for f in "${IDLS[@]:1}"; do
  hz update --idl "$f" --sort_router \
    --module github.com/yi-nology/kubuddy-service \
    --model_dir model --handler_dir biz/handler \
    --out_dir . --thriftgo 'template=slim'
done

echo "==> 3.5/4 改写胶水层为统一派发形态"
# hz 生成的 handler 直接返回负载、没有 Kuboard 响应信封，且业务实现写在生成文件里
# 会被下次生成冲掉。这里统一改写成 service.Invoke(ctx, c, "Ctrl.method", &req)，
# 业务实现放在 biz/service（不会被重新生成）。
#
# ⚠️ 2026-11-29 第十一轮：胶水层的**最终形态改写已收敛进 patch_handlers.py**
# （单趟产出）。原先接力式的 fix_bind_error / fix_cd_bind / fix_bind_loose /
# fix_query_params / fix_list_body 五个脚本已被其覆盖 ⇒ 不再调用；
# 它们的形态要求（宽松绑定、CD 与列表体端点不绑结构体、query 语义）
# 现在都由 patch_handlers.py 一次性写全。
#
# 另：query 参数规格表由 tools/gen_query_spec.py 从 Java 源码生成
# ⇒ biz/service/query_spec_gen.go（ISSUE-082/083 的运行时依据）。
for d in "${DOMAINS[@]}"; do
  [ -d "biz/handler/$d" ] || continue
  python3 tools/patch_handlers.py "biz/handler/$d" idl/routes.meta.json
done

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

echo "==> 3.9/4 迁移手写代码的限定符（按域拆包）"
# 拆包后手写代码不能再用统一的 model. 前缀 ⇒ 按类型实际所属的域分别引用。
# 幂等：已迁完的文件再跑一次是空操作。
python3 tools/migrate_model_imports.py

echo "==> 3.95/4 迁移后的文件必须仍是合法 Go"
# 迁移脚本改的是 import 行 —— 漏一个引号就是 "missing import path"，
# goimports 会报、go build 会挂。这里提前用 gofmt 兜一层，报错点更贴近病灶。
BAD="$(gofmt -l biz pkg 2>&1 || true)"
if [ -n "$BAD" ]; then
  echo "这些文件不是合法 Go 语法（迁移引号/括号错一个就会这样）：" >&2
  echo "$BAD" >&2
  exit 1
fi

echo "==> 3.8/4 统一导入分组（与 .golangci.yml 的 goimports 同口径）"
# gofmt 不分组；goimports -local 才会把本仓包单独分组。若流水线只跑 gofmt，
# 产物与仓内树会在 import 块上不一致 ⇒ 「重跑流水线」无法复现提交物。
GOFMT_PATHS=(router.go biz pkg)
for d in "${DOMAINS[@]}"; do
  for p in "model/$d" "biz/handler/$d" "router/$d"; do
    # 有的域没有控制器（如 model 域只有结构体）⇒ 对应目录不存在，跳过
    [ -e "$p" ] && GOFMT_PATHS+=("$p")
  done
done
if command -v goimports >/dev/null 2>&1; then
  goimports -local github.com/yi-nology/kubuddy-service -w "${GOFMT_PATHS[@]}"
else
  echo "  (未找到 goimports，跳过；装：go install golang.org/x/tools/cmd/goimports@latest)"
fi
gofmt -w "${GOFMT_PATHS[@]}" >/dev/null

echo "==> 3.96/4 刷新路由元数据内嵌副本（契约闸的运行时依据）"
# ⚠ pkg/routemeta/routes.meta.json 是 idl/routes.meta.json 的**内嵌副本**（go:embed）
# ⇒ 生成链必须每次刷新，否则契约闸的 routemeta.Match 认不出新增/变更路由
# ⇒ 请求落到 SPA/静态兜底 ⇒ **真路由返 404**。
#
# 实测（2026-12-02 第十八轮）：副本冻结在 2026-12-01（168 条）而真相源已是
# 185 条 ⇒ 15 条上游新路由在副本里缺失（含 login-sync-failed/*、
# cluster-cache/label-keys、cluster/{uid}/certificates …）。
# 补这一步前，副本与真相源的漂移没有任何门禁能发现 ⇒ 同时加 gates_static.sh 的
# 「内嵌副本 ⇄ 真相源逐字节一致」门禁。
cp idl/routes.meta.json pkg/routemeta/routes.meta.json

echo "==> 4/4 编译校验"
go build ./...

ROUTES="$(cat router/*/*.go | grep -cE '\.(GET|POST|PUT|DELETE|PATCH)\(')"
echo "OK: ${ROUTES} 条路由已注册"
