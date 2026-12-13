#!/usr/bin/env bash
# scripts/check-dep-versions.sh —— oekit 依赖版本矩阵门禁（issue #21 判据 3）
#
# 为什么要有这个门禁：oekit 各模块独立发版，本仓用 go.mod 钉住版本。手工升级只改
# go.mod ⇒ 「go.mod 实际版本」与「团队采用组合（tools/oekit-versions.lock）」会悄悄分叉
# ⇒ 上游修复与安全补丁没进来，却没有任何信号。
# ⇒ 本门禁要求两者**逐条一致**，漂移即红。
#
# 判红口径（双向）：
#   · go.mod 有、lock 无 ⇒ 新增 oekit 依赖但没登记进采用组合 ⇒ 红
#   · go.mod 与 lock 版本不一致 ⇒ 漂移 ⇒ 红
#   · lock 有、go.mod 无 ⇒ 采用组合里的模块在 go.mod 里消失（多半是误删依赖）⇒ 红
#
# 「lock 与站点 versions.json 的 latest 差了几拍」**不是漂移**，是采纳节奏问题
# ⇒ 由 scripts/check-dep-latest.sh 单独报（不判红），采纳与否是人工决策。

set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
GOMOD="$ROOT/go.mod"
LOCK="$ROOT/tools/oekit-versions.lock"

[ -f "$GOMOD" ] || { echo "✗ 找不到 go.mod"; exit 2; }
[ -f "$LOCK" ] || { echo "✗ 找不到 $LOCK"; exit 2; }

go_mod_versions() {
  sed -n '/^require (/,/^)/p' "$GOMOD" \
    | grep -E '^[[:space:]]*github\.com/oekit/[A-Za-z0-9._-]+ v[0-9]' \
    | awk '{print $1, $2}' \
    | sort
}

lock_versions() {
  grep -E '^github\.com/oekit/[A-Za-z0-9._-]+ v[0-9]' "$LOCK" \
    | awk '{print $1, $2}' \
    | sort
}

tmp_a="$(mktemp)"
tmp_b="$(mktemp)"
trap 'rm -f "$tmp_a" "$tmp_b"' EXIT
go_mod_versions > "$tmp_a"
lock_versions > "$tmp_b"

fail=0
if ! diff -u "$tmp_b" "$tmp_a" > /dev/null 2>&1; then
  echo "✗ oekit 依赖版本矩阵漂移（lock ⇄ go.mod 不一致）："
  diff -u "$tmp_b" "$tmp_a" | sed 's/^/  /' || true
  echo "  修法：改 go.mod 的 require 版本，或同步更新 tools/oekit-versions.lock"
  echo "        （两者必须同一次提交改齐，否则本门禁红）"
  fail=1
fi

missing="$(comm -23 "$tmp_b" "$tmp_a" | tr '\n' ' ')"
extra="$(comm -13 "$tmp_b" "$tmp_a" | tr '\n' ' ')"
[ -n "$missing" ] && echo "  lock 有而 go.mod 无：$missing"
[ -n "$extra" ] && echo "  go.mod 有而 lock 无：$extra"

if [ "$fail" -eq 0 ]; then
  echo "✓ deps-check: oekit 依赖版本矩阵一致（$(wc -l < "$tmp_a" | tr -d ' ') 个模块）"
fi
exit "$fail"
