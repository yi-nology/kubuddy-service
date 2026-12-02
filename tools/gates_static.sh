#!/usr/bin/env bash
# 静态门禁：格式 / vet / lint / 单测 / 台账一致性。
#
# 用途：这些判定**不需要运行中的服务**，可随时跑；
#       与 tools/diff.sh（运行态差分门）互补 —— 后者要两侧服务都在跑。
#
# ⚠️ 2026-11-30：新增「台账索引行 ⇄ 章节状态一致性」一步（变更 #14）——
#   台账有两份状态载体（索引行的状态列 / 章节标题的结论），历史上出现过
#   **只翻章节、没翻索引行** ⇒ 未结条数被多报 ⇒ 现在由机器兜底。
set -uo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"
export PATH="$PATH:$HOME/go/bin:/Users/zhangyi/bin"

rc=0

echo "==> gofmt"
# ⚠️ 不要用「gofmt -l .」：会扫进 public.bak-* 打包产物与写坏的 testdata ⇒ 假红。
fmt_out="$(gofmt -l biz pkg 2>/dev/null)"
if [ -n "$fmt_out" ]; then
  echo "$fmt_out"
  rc=1
else
  echo "OK：gofmt clean"
fi

echo "==> go vet"
go vet ./biz/... ./pkg/... || rc=1

echo "==> golangci-lint"
golangci-lint run --timeout 10m ./biz/... ./pkg/... || rc=1

echo "==> go test"
go test ./biz/... ./pkg/... || rc=1

echo "==> 路由元数据内嵌副本 ⇄ 生成链真相源"
# pkg/routemeta/routes.meta.json 是 go:embed 的副本（契约闸 routemeta.Match 的
# 运行时依据）⇒ 必须与 idl/routes.meta.json 逐字节一致。
# 不一致 ⇒ 契约闸认不出新增路由 ⇒ 真路由落到 SPA/静态兜底 ⇒ 返 404
# （2026-12-02 第十八轮实测：副本 168 条 vs 真相源 185 条 ⇒ 15 条路由全 404）。
if ! cmp -s idl/routes.meta.json pkg/routemeta/routes.meta.json; then
  echo "内嵌副本与真相源不一致 ⇒ 跑 ./tools/gen.sh 刷新" >&2
  rc=1
else
  echo "OK：路由元数据内嵌副本与真相源一致"
fi

echo "==> 台账索引行 ⇄ 章节状态一致性"
python3 tools/check_ledger_index.py || rc=1

exit $rc
